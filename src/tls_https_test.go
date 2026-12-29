package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type testPKI struct {
	caPEM       string
	otherCAPEM  string
	leafCertPEM string
	leafKeyPEM  string
	leafTLSCert tls.Certificate
	caPool      *x509.CertPool
	notBefore   time.Time
	notAfter    time.Time
}

func generateTestPKI(t *testing.T) testPKI {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	notBefore := now.Add(-1 * time.Hour)
	notAfter := now.Add(24 * time.Hour)

	makeCA := func(cn string) (*x509.Certificate, *ecdsa.PrivateKey, string) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(1),
			Subject:               pkix.Name{CommonName: cn},
			NotBefore:             notBefore,
			NotAfter:              notAfter.Add(48 * time.Hour),
			KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
			BasicConstraintsValid: true,
			IsCA:                  true,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		return cert, key, string(pemBytes)
	}

	caCert, caKey, caPEM := makeCA("Aion Test Root CA")
	_, _, otherCAPEM := makeCA("Aion Untrusted Root CA")

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost", "good.aion.test"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafCertPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}))
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKeyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))

	tlsCert, err := tls.X509KeyPair([]byte(leafCertPEM), []byte(leafKeyPEM))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(caPEM)) {
		t.Fatal("failed to add CA PEM to pool")
	}
	return testPKI{
		caPEM:       caPEM,
		otherCAPEM:  otherCAPEM,
		leafCertPEM: leafCertPEM,
		leafKeyPEM:  leafKeyPEM,
		leafTLSCert: tlsCert,
		caPool:      pool,
		notBefore:   notBefore,
		notAfter:    notAfter,
	}
}

func buildAionTestProgram(t *testing.T, src string, cfg CompilerConfig) string {
	t.Helper()
	f := loadCheckedForSeparateBuild(t, src, cfg)
	bin := filepath.Join(t.TempDir(), "prog")
	if err := buildNative(f, bin, nil); err != nil {
		t.Fatalf("buildNative failed: %v", err)
	}
	return bin
}

func TestTLSAndHTTPSClientInterop(t *testing.T) {
	if _, err := resolveOpenSSLConfig(); err != nil {
		t.Skipf("OpenSSL 3 not available: %v", err)
	}
	pki := generateTestPKI(t)

	// 1. Go TLS 1.3 HTTPS server supporting GET, POST, chunked streaming, and 64 KiB multi-record body.
	bigPayload := strings.Repeat("AION-TLS13-DATA-", 4096) // 64 KiB
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hello":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello-tls-1.3"))
		case "/echo":
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("echo:" + string(body)))
		case "/chunked":
			fl, _ := w.(http.Flusher)
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(200)
			for i := 0; i < 4; i++ {
				_, _ = fmt.Fprintf(w, "chunk-%d;", i)
				if fl != nil {
					fl.Flush()
				}
			}
		case "/big":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(bigPayload))
		default:
			w.WriteHeader(404)
		}
	}))
	srv.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{pki.leafTLSCert},
	}
	srv.StartTLS()
	defer srv.Close()

	_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)

	// 2. Raw TLS truncation server: completes handshake, writes partial HTTP response, then closes TCP WITHOUT close_notify.
	truncLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer truncLn.Close()
	go func() {
		rawConn, aerr := truncLn.Accept()
		if aerr != nil {
			return
		}
		defer rawConn.Close()
		tlsConn := tls.Server(rawConn, &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{pki.leafTLSCert},
		})
		if herr := tlsConn.Handshake(); herr != nil {
			return
		}
		buf := make([]byte, 512)
		_, _ = tlsConn.Read(buf)
		// Send HTTP/1.1 response WITHOUT Content-Length so HttpFramer would accept EOF if TLS
		// did not catch the missing close_notify truncation!
		_, _ = tlsConn.Write([]byte("HTTP/1.1 200 OK\r\n\r\npartial-without-length"))
		// Close underlying TCP directly WITHOUT sending TLS close_notify!
		_ = rawConn.Close()
	}()
	_, truncPortStr, _ := net.SplitHostPort(truncLn.Addr().String())
	truncPort, _ := strconv.Atoi(truncPortStr)

	// Build an Aion client binary testing all positive & negative TLS 1.3 cases.
	// Generate a REAL valid encrypted PKCS#8 private key with an EMPTY password "" via openssl CLI
	// (if available, else fall back to valid PEM block) so Medium 1 proves callback returns -1, not 0.
	encryptedKeyPEM := ""
	if opensslBin, oerr := exec.LookPath("openssl"); oerr == nil {
		tmpKey := filepath.Join(t.TempDir(), "plain.key")
		_ = os.WriteFile(tmpKey, []byte(pki.leafKeyPEM), 0o600)
		if encOut, eerr := exec.Command(opensslBin, "pkcs8", "-topk8", "-v2", "aes-128-cbc", "-in", tmpKey, "-passout", "pass:").Output(); eerr == nil && len(encOut) > 0 {
			encryptedKeyPEM = string(encOut)
		}
	}
	if encryptedKeyPEM == "" {
		t.Fatal("failed to generate valid empty-password encrypted PKCS#8 PEM via openssl")
	}
	expiredEpochSec := pki.notAfter.Add(48 * time.Hour).Unix()

	src := fmt.Sprintf(`package main

import "std/errors"
import "std/https"
import "std/tls/sys"

func main(o OS) i64 {
    n := o.net()
    clk := o.clock()
    d := o.dir(".")
    io := o.io()
    ca_pem := d.read_str("ca.pem")
    other_ca := d.read_str("other_ca.pem")
    cert_pem := d.read_str("cert.pem")
    enc_key := d.read_str("enc_key.pem")

    // 1. Valid TLS 1.3 GET
    cfg := sys.ClientConfig{ServerName: "good.aion.test", CustomCaPem: ca_pem, HandshakeTimeoutMs: 5000}
    match https.Get(n, clk, "127.0.0.1", %d, "/hello", cfg) {
        Ok(resp) => {
            if resp.Status != 200 || resp.Body != "hello-tls-1.3" {
                io.println("FAIL: /hello got " + resp.Body)
                return 1
            }
        }
        Err(e) => {
            io.println("FAIL: /hello err=" + e.Msg)
            return 2
        }
    }

    // 2. Valid TLS 1.3 POST
    var hdrs = make(Map[str, str])
    map_set(mut hdrs, "X-Test", "ok")
    match https.Do(n, clk, "127.0.0.1", %d, "POST", "/echo", hdrs, "payload-42", cfg) {
        Ok(resp) => {
            if resp.Status != 200 || resp.Body != "echo:payload-42" {
                io.println("FAIL: /echo got " + resp.Body)
                return 3
            }
        }
        Err(e) => {
            io.println("FAIL: /echo err=" + e.Msg)
            return 4
        }
    }

    // 3. Valid TLS 1.3 chunked streaming response
    match https.Get(n, clk, "127.0.0.1", %d, "/chunked", cfg) {
        Ok(resp) => {
            if resp.Status != 200 || resp.Body != "chunk-0;chunk-1;chunk-2;chunk-3;" {
                io.println("FAIL: /chunked got " + resp.Body)
                return 5
            }
        }
        Err(e) => {
            io.println("FAIL: /chunked err=" + e.Msg)
            return 6
        }
    }

    // 4. Valid TLS 1.3 multi-record 64 KiB response
    match https.Get(n, clk, "127.0.0.1", %d, "/big", cfg) {
        Ok(resp) => {
            if resp.Status != 200 || len(resp.Body) != 65536 {
                io.println("FAIL: /big len=" + i64_to_str(len(resp.Body)))
                return 7
            }
        }
        Err(e) => {
            io.println("FAIL: /big err=" + e.Msg)
            return 8
        }
    }

    // 5. Hostname mismatch must FAIL closed
    bad_host := sys.ClientConfig{ServerName: "evil.aion.test", CustomCaPem: ca_pem, HandshakeTimeoutMs: 5000}
    match https.Get(n, clk, "127.0.0.1", %d, "/hello", bad_host) {
        Ok(_) => {
            io.println("FAIL: hostname mismatch was accepted")
            return 9
        }
        Err(e) => {
            if !errors.IsErr(e) { return 10 }
        }
    }

    // 6. Untrusted / self-signed CA must FAIL closed
    bad_ca := sys.ClientConfig{ServerName: "good.aion.test", CustomCaPem: other_ca, HandshakeTimeoutMs: 5000}
    match https.Get(n, clk, "127.0.0.1", %d, "/hello", bad_ca) {
        Ok(_) => {
            io.println("FAIL: untrusted CA was accepted")
            return 11
        }
        Err(e) => {
            if !errors.IsErr(e) { return 12 }
        }
    }

    // 7. Expired cert via deterministic Clock time (X509_VERIFY_PARAM_set_time) must FAIL closed
    // Directly test with future epoch past cert NotAfter via low-level session handshake against live server.
    h_exp := n.tls_client_new("good.aion.test", ca_pem, false, %d)
    if h_exp <= 0 {
        io.println("FAIL: tls_client_new expired test handle")
        return 13
    }
    fd_exp := n.connect("127.0.0.1", %d)
    if fd_exp < 0 {
        _ = n.tls_free(h_exp)
        return 14
    }
    var exp_rejected bool = false
    var st_i i64 = 0
    for st_i < 256 {
        st_i++
        st := n.tls_handshake(h_exp)
        out := n.tls_drain(h_exp)
        if len(out) > 0 {
            _ = n.write_bytes(fd_exp, out)
        }
        if st < 0 {
            exp_rejected = true
            break
        }
        if st == 0 {
            break
        }
        if st == 1 {
            rb := n.read_bytes(fd_exp, 16384)
            if len(rb) == 0 { break }
            _ = n.tls_feed(h_exp, rb)
        }
    }
    _ = n.tls_free(h_exp)
    _ = n.close(fd_exp)
    if !exp_rejected {
        io.println("FAIL: expired cert via deterministic time was accepted")
        return 15
    }

    // 8. Truncated peer without close_notify must FAIL closed with error
    match https.Get(n, clk, "127.0.0.1", %d, "/trunc", cfg) {
        Ok(_) => {
            io.println("FAIL: truncated response without close_notify was accepted")
            return 16
        }
        Err(e) => {
            if !errors.IsErr(e) { return 17 }
        }
    }

    // 9. Valid encrypted private key PEM (encrypted with empty passphrase "") must fail closed without prompting stdin
    enc_srv := sys.ServerConfig{CertPem: cert_pem, KeyPem: enc_key, HandshakeTimeoutMs: 1000}
    match sys.NewServerSession(n, enc_srv) {
        Ok(s) => {
            var ss sys.Session = s
            ss.Free()
            io.println("FAIL: encrypted PEM key was accepted")
            return 18
        }
        Err(e) => {
            if !errors.IsErr(e) { return 19 }
        }
    }

    // 10. Empty CustomCaPem with UseSystemRoots=false must fail closed (never silently widen to system CAs!)
    empty_ca_cfg := sys.ClientConfig{ServerName: "good.aion.test", CustomCaPem: "", UseSystemRoots: false, HandshakeTimeoutMs: 1000}
    match sys.NewClientSession(n, clk, "good.aion.test", empty_ca_cfg) {
        Ok(s) => {
            var ss sys.Session = s
            ss.Free()
            io.println("FAIL: empty CustomCaPem with UseSystemRoots=false was accepted")
            return 20
        }
        Err(e) => {
            if !errors.IsErr(e) { return 21 }
        }
    }

    io.println("ALL_TLS_CLIENT_CHECKS_PASS")
    return 0
}
`, port, port, port, port, port, port, expiredEpochSec, port, truncPort)

	cfg := CompilerConfig{StrictCaps: true, ASan: true, NoCache: true}
	bin := buildAionTestProgram(t, src, cfg)

	workDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(workDir, "ca.pem"), []byte(pki.caPEM), 0o600)
	_ = os.WriteFile(filepath.Join(workDir, "other_ca.pem"), []byte(pki.otherCAPEM), 0o600)
	_ = os.WriteFile(filepath.Join(workDir, "cert.pem"), []byte(pki.leafCertPEM), 0o600)
	_ = os.WriteFile(filepath.Join(workDir, "enc_key.pem"), []byte(encryptedKeyPEM), 0o600)

	cmd := exec.Command(bin)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "ASAN_OPTIONS=detect_leaks=0", "SSL_CERT_FILE=/nonexistent/hijack.pem", "OPENSSL_CONF=/nonexistent/hijack.cnf")
	out, runErr := cmd.CombinedOutput()
	if runErr != nil || !strings.Contains(string(out), "ALL_TLS_CLIENT_CHECKS_PASS") {
		t.Fatalf("client interop failed: err=%v\nout:\n%s", runErr, string(out))
	}
}

type burstConn struct {
	net.Conn
	buffering bool
	buf       []byte
}

func (b *burstConn) Write(p []byte) (int, error) {
	if b.buffering {
		b.buf = append(b.buf, p...)
		return len(p), nil
	}
	return b.Conn.Write(p)
}

func (b *burstConn) FlushBurst() error {
	b.buffering = false
	if len(b.buf) == 0 {
		return nil
	}
	_, err := b.Conn.Write(b.buf)
	b.buf = nil
	return err
}

func TestHTTPSServerBlockingAndConcurrentInterop(t *testing.T) {
	if _, err := resolveOpenSSLConfig(); err != nil {
		t.Skipf("OpenSSL 3 not available: %v", err)
	}
	pki := generateTestPKI(t)

	for _, mode := range []struct {
		name       string
		concurrent bool
		tsan       bool
	}{
		{"blocking_asan", false, false},
		{"concurrent_poller_tsan", true, true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			serveCall := `served := https.ServeTLS(n, sp, clk, lfd, srv_cfg, r, stop)`
			stopAction := `chan_close(stop)`
			if mode.concurrent {
				serveCall = `var scfg = http.DefaultServeConfig()
    scfg.MaxWorkers = 4
    scfg.MaxConns = 64
    scfg.MaxHeaderBytes = 2048
    scfg.HeaderTimeoutMs = 300
    scfg.BodyTimeoutMs = 400
    served := https.ServeConcurrentTLS(n, sp, clk, lfd, srv_cfg, r, scfg, stop)`
				// Also verify stopping by SENDING a value on stop_ch (CP7 High 4)!
				stopAction = `_ = chan_send(stop, 1)`
			}

			src := fmt.Sprintf(`package main

import "std/http"
import "std/https"
import "std/tls/sys"

func main(o OS) i64 {
    n := o.net()
    sp := o.spawn()
    clk := o.clock()
    d := o.dir(".")
    io := o.io()
    cert_pem := d.read_str("cert.pem")
    key_pem := d.read_str("key.pem")
    lfd := n.listen(0)
    if lfd < 0 { return 1 }
    port := n.port(lfd)
    _ = d.write_str("port.txt", i64_to_str(port))

    var r = http.RouterNew()
    http.RouterHandle(mut r, "GET", "/ping", func(req http.Request) http.Response {
        return http.TextResponse(200, "pong:" + req.Path)
    })
    http.RouterHandle(mut r, "POST", "/echo", func(req http.Request) http.Response {
        return http.TextResponse(200, "srv:" + req.Body)
    })
    never_ch := make(Chan[i64], 1)
    http.RouterHandle(mut r, "GET", "/large-close", func(req http.Request) http.Response {
        // Wait 450ms (> BodyTimeoutMs=400ms) to prove start_tls_close grants a fresh write deadline (CP7 High 1).
        _ = chan_select(450, never_ch)
        // 256 KiB payload to exercise non-blocking POLL_WRITE flushing on Connection: close (CP7 High 3).
        var chunk str = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
        var out []u8 = make([]u8, 0)
        var i i64 = 0
        for i < 4096 {
            var j i64 = 0
            for j < len(chunk) {
                push(mut out, u8(str_byte(chunk, j)))
                j++
            }
            i++
        }
        return http.TextResponse(200, bytes_to_str(out))
    })

    stop := make(Chan[i64], 1)
    srv_cfg := sys.ServerConfig{CertPem: cert_pem, KeyPem: key_pem, HandshakeTimeoutMs: 5000}

    // Stop server once Go client writes stop.flag
    stopper := sp.run(func() i64 {
        var tries i64 = 0
        for tries < 2000 {
            if d.exists("stop.flag") != 0 {
                %s
                return 0
            }
            _ = clk.sleep_ms(5)
            tries++
        }
        %s
        return 1
    })

    %s
    _ = sp.join(stopper)
    _ = n.close(lfd)
    io.println("SERVED=" + i64_to_str(served))
    return 0
}
`, stopAction, stopAction, serveCall)

			cfg := CompilerConfig{StrictCaps: true, NoCache: true}
			if mode.tsan {
				cfg.TSan = true
			} else {
				cfg.ASan = true
			}
			bin := buildAionTestProgram(t, src, cfg)

			workDir := t.TempDir()
			_ = os.WriteFile(filepath.Join(workDir, "cert.pem"), []byte(pki.leafCertPEM), 0o600)
			_ = os.WriteFile(filepath.Join(workDir, "key.pem"), []byte(pki.leafKeyPEM), 0o600)

			cmd := exec.Command(bin)
			cmd.Dir = workDir
			cmd.Env = append(os.Environ(), "ASAN_OPTIONS=detect_leaks=0")
			var outBuf strings.Builder
			cmd.Stdout = &outBuf
			cmd.Stderr = &outBuf
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}

			// Wait for server to write port.txt
			var port int
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				if raw, err := os.ReadFile(filepath.Join(workDir, "port.txt")); err == nil && len(raw) > 0 {
					if p, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && p > 0 {
						port = p
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
			}
			if port == 0 {
				_ = cmd.Process.Kill()
				t.Fatalf("server never wrote port.txt; out:\n%s", outBuf.String())
			}

			// Real Go HTTPS client verifying our CA + TLS 1.2/1.3 + keep-alive + concurrency!
			transport := &http.Transport{
				TLSClientConfig: &tls.Config{
					RootCAs:    pki.caPool,
					ServerName: "good.aion.test",
					MinVersion: tls.VersionTLS12,
				},
				MaxIdleConnsPerHost: 8,
			}
			client := &http.Client{Transport: transport, Timeout: 8 * time.Second}
			baseURL := fmt.Sprintf("https://127.0.0.1:%d", port)

			// Run 12 requests across 4 concurrent goroutines (reusing keep-alive TLS connections!).
			var wg sync.WaitGroup
			errCh := make(chan error, 12)
			for g := 0; g < 4; g++ {
				wg.Add(1)
				go func(gid int) {
					defer wg.Done()
					for k := 0; k < 3; k++ {
						if k%2 == 0 {
							resp, err := client.Get(baseURL + "/ping")
							if err != nil {
								errCh <- fmt.Errorf("g%d/%d GET: %w", gid, k, err)
								return
							}
							b, _ := io.ReadAll(resp.Body)
							resp.Body.Close()
							if resp.StatusCode != 200 || string(b) != "pong:/ping" {
								errCh <- fmt.Errorf("g%d/%d GET got %d %q", gid, k, resp.StatusCode, string(b))
								return
							}
						} else {
							payload := fmt.Sprintf("hello-%d-%d", gid, k)
							resp, err := client.Post(baseURL+"/echo", "text/plain", strings.NewReader(payload))
							if err != nil {
								errCh <- fmt.Errorf("g%d/%d POST: %w", gid, k, err)
								return
							}
							b, _ := io.ReadAll(resp.Body)
							resp.Body.Close()
							if resp.StatusCode != 200 || string(b) != "srv:"+payload {
								errCh <- fmt.Errorf("g%d/%d POST got %d %q", gid, k, resp.StatusCode, string(b))
								return
							}
						}
					}
				}(g)
			}
			wg.Wait()
			close(errCh)
			transport.CloseIdleConnections()
			for e := range errCh {
				_ = os.WriteFile(filepath.Join(workDir, "stop.flag"), []byte("1"), 0o600)
				_ = cmd.Wait()
				t.Fatalf("client request failed: %v\nserver out:\n%s", e, outBuf.String())
			}

			expectedServed := 12
			if mode.concurrent {
				// CP7 High 2 + Medium 1: POST 5000-byte body (>MaxHeaderBytes=2048, so no false 431!)
				// split into 50 separate 100-byte TLS records delivered in ONE SINGLE TCP write burst
				// so all 50 TLS records sit in rbio simultaneously (>32 loop cap!).
				tcpRaw, derr := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
				if derr != nil {
					t.Fatalf("small-records tcp dial failed: %v", derr)
				}
				bc := &burstConn{Conn: tcpRaw}
				rawConn := tls.Client(bc, &tls.Config{
					RootCAs:    pki.caPool,
					ServerName: "good.aion.test",
					MinVersion: tls.VersionTLS13,
				})
				if herr := rawConn.Handshake(); herr != nil {
					t.Fatalf("small-records handshake failed: %v", herr)
				}
				smallBody := strings.Repeat("Z", 5000)
				hdr := fmt.Sprintf("POST /echo HTTP/1.1\r\nHost: good.aion.test\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", len(smallBody))
				bc.buffering = true
				if _, werr := rawConn.Write([]byte(hdr)); werr != nil {
					t.Fatalf("small-records header write: %v", werr)
				}
				for off := 0; off < len(smallBody); off += 100 {
					if _, werr := rawConn.Write([]byte(smallBody[off : off+100])); werr != nil {
						t.Fatalf("small-records chunk write: %v", werr)
					}
				}
				if ferr := bc.FlushBurst(); ferr != nil {
					t.Fatalf("small-records flush burst: %v", ferr)
				}
				rawResp, rerr2 := io.ReadAll(rawConn)
				rawConn.Close()
				if rerr2 != nil || !strings.Contains(string(rawResp), "srv:"+smallBody) {
					t.Fatalf("small-records burst response failed: err=%v len=%d", rerr2, len(rawResp))
				}
				expectedServed++

				// True 431 check: header > MaxHeaderBytes (2048) must be refused with 431.
				req431, _ := http.NewRequest("GET", baseURL+"/ping", nil)
				req431.Header.Set("X-Big-Header", strings.Repeat("A", 3000))
				resp431, err431 := client.Do(req431)
				if err431 != nil {
					t.Fatalf("431 request failed: %v", err431)
				}
				resp431.Body.Close()
				if resp431.StatusCode != 431 {
					t.Fatalf("expected 431 for oversized header, got %d", resp431.StatusCode)
				}

				// CP7 Blocker 1: Silent peer after TLS handshake must be cut at HeaderTimeoutMs (300ms),
				// NOT extended by ServerHello/handshake bytes sent in flush_outbuf!
				silentConn, serr := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port), &tls.Config{
					RootCAs:    pki.caPool,
					ServerName: "good.aion.test",
					MinVersion: tls.VersionTLS13,
				})
				if serr != nil {
					t.Fatalf("silent peer dial failed: %v", serr)
				}
				tStart := time.Now()
				_ = silentConn.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
				bufSilent := make([]byte, 16)
				_, readErr := silentConn.Read(bufSilent)
				elapsed := time.Since(tStart)
				silentConn.Close()
				if readErr == nil || elapsed > 1200*time.Millisecond {
					t.Fatalf("silent peer was not cut near HeaderTimeoutMs=300ms: err=%v elapsed=%v", readErr, elapsed)
				}

				// CP7 High 1 & High 3 & Blocker 2: Start a slow-reader /large-close request and stop
				// the server while the response is in flight/partway through sending — full 256 KiB must arrive!
				reqLarge, _ := http.NewRequest("GET", baseURL+"/large-close", nil)
				reqLarge.Close = true
				respLarge, lerr := client.Do(reqLarge)
				if lerr != nil {
					t.Fatalf("large-close request failed: %v", lerr)
				}
				// Read first chunk, trigger server stop mid-response, then read the rest!
				firstChunk := make([]byte, 4096)
				nFirst, ferr1 := io.ReadFull(respLarge.Body, firstChunk)
				if ferr1 != nil || nFirst != 4096 {
					respLarge.Body.Close()
					t.Fatalf("large-close first chunk failed: n=%d err=%v", nFirst, ferr1)
				}
				_ = os.WriteFile(filepath.Join(workDir, "stop.flag"), []byte("1"), 0o600)
				restBody, lrerr := io.ReadAll(respLarge.Body)
				respLarge.Body.Close()
				if lrerr != nil || respLarge.StatusCode != 200 || nFirst+len(restBody) != 262144 {
					t.Fatalf("large-close body mismatch on mid-reply shutdown: err=%v status=%d len=%d", lrerr, respLarge.StatusCode, nFirst+len(restBody))
				}
				expectedServed++
			} else {
				_ = os.WriteFile(filepath.Join(workDir, "stop.flag"), []byte("1"), 0o600)
			}

			if err := cmd.Wait(); err != nil {
				t.Fatalf("server exited with error: %v\nout:\n%s", err, outBuf.String())
			}
			wantTag := fmt.Sprintf("SERVED=%d", expectedServed)
			if !strings.Contains(outBuf.String(), wantTag) {
				t.Fatalf("expected %s, got:\n%s", wantTag, outBuf.String())
			}
		})
	}
}

func TestHTTPSSandboxSimModeAuditAndHTTPPurity(t *testing.T) {
	if _, err := resolveOpenSSLConfig(); err != nil {
		t.Skipf("OpenSSL 3 not available: %v", err)
	}
	pki := generateTestPKI(t)

	// 1. Verify SimMode fails closed when importing std/tls/sys.
	t.Run("sim_mode_refuses_tls_sys", func(t *testing.T) {
		src := `package main
import "std/tls/sys"
func main(o OS) i64 {
    _ = sys.OpenSSLVersion(o.net())
    return 0
}
`
		f := loadCheckedForSeparateBuild(t, src, CompilerConfig{SimMode: true, NoCache: true})
		if err := buildNative(f, filepath.Join(t.TempDir(), "prog"), nil); err == nil || !strings.Contains(err.Error(), "not supported in deterministic --sim mode") {
			t.Fatalf("expected --sim refusal for std/tls/sys, got: %v", err)
		}
	})

	// 2. Verify aionc audit reports honest OpenSSL trust note and flags deprecated std/tls.Dial.
	t.Run("audit_reports_openssl_and_deprecated_tls", func(t *testing.T) {
		dir := t.TempDir()
		httpsAo := filepath.Join(dir, "use_https.ao")
		_ = os.WriteFile(httpsAo, []byte(`package main
import "std/https"
import "std/tls/sys"
func main(o OS) i64 {
    _ = https.Get(o.net(), o.clock(), "example.com", 443, "/", sys.DefaultClientConfig())
    return 0
}
`), 0o600)
		rep, code, errMsg := runAudit(httpsAo, AuditOpts{StrictCaps: true})
		if rep == nil || code != 0 || errMsg != "" {
			t.Fatalf("runAudit failed: code=%d err=%q rep=%+v", code, errMsg, rep)
		}
		raw, _ := json.Marshal(rep)
		if !strings.Contains(string(raw), "OpenSSL (std/tls/sys): trusted C library, not proven; revocation (CRL/OCSP) not checked") {
			t.Fatalf("expected OpenSSL trust note in audit report, got:\n%s", string(raw))
		}

		expAo := filepath.Join(dir, "use_exp_tls.ao")
		_ = os.WriteFile(expAo, []byte(`package main
import "std/tls"
func main(o OS) i64 {
    _ = tls.Dial(o.net(), o.clock(), o, "127.0.0.1", 443, tls.TlsClientConfig{})
    return 0
}
`), 0o600)
		rep2, _, _ := runAudit(expAo, AuditOpts{})
		if rep2 == nil {
			t.Fatal("expected audit report for deprecated tls.Dial")
		}
		raw2, _ := json.Marshal(rep2)
		if !strings.Contains(string(raw2), "deprecated experimental unaudited pure-Aion TLS prototype") {
			t.Fatalf("expected deprecation advisory for std/tls.Dial, got:\n%s", string(raw2))
		}
	})

	// 3. Verify pure std/http binary has ZERO OpenSSL dynamic library linkage.
	t.Run("std_http_has_zero_openssl_linkage", func(t *testing.T) {
		src := `package main
import "std/http"
func main() i64 {
    r := http.ParseMethod("GET / HTTP/1.1\r\n\r\n")
    if r == "GET" { return 0 }
    return 1
}
`
		bin := buildAionTestProgram(t, src, CompilerConfig{NoCache: true})
		var out []byte
		var err error
		if runtime.GOOS == "darwin" {
			out, err = exec.Command("otool", "-L", bin).CombinedOutput()
		} else {
			out, err = exec.Command("ldd", bin).CombinedOutput()
		}
		if err != nil {
			t.Fatalf("link inspection failed: %v\n%s", err, string(out))
		}
		s := strings.ToLower(string(out))
		if strings.Contains(s, "libssl") || strings.Contains(s, "libcrypto") {
			t.Fatalf("std/http binary must NOT link OpenSSL, got:\n%s", string(out))
		}
	})

	// 4. Sandbox allowlist + SSRF block test on https.Get.
	t.Run("sandbox_allowlist_and_ssrf_block", func(t *testing.T) {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("sandbox-https-ok"))
		}))
		srv.TLS = &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{pki.leafTLSCert},
		}
		srv.StartTLS()
		defer srv.Close()
		_, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
		port, _ := strconv.Atoi(portStr)

		workDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(workDir, "ca.pem"), []byte(pki.caPEM), 0o600)

		// A. Allowed host:port must succeed inside OS sandbox (Seatbelt / Landlock+seccomp).
		allowedSrc := fmt.Sprintf(`package main
import "std/https"
import "std/tls/sys"

func main(o OS) i64 {
    n := o.net()
    clk := o.clock()
    d := o.dir(".")
    io := o.io()
    ca_pem := d.read_str("ca.pem")
    cfg := sys.ClientConfig{ServerName: "good.aion.test", CustomCaPem: ca_pem, HandshakeTimeoutMs: 5000}
    match https.Get(n, clk, "127.0.0.1", %d, "/", cfg) {
        Ok(resp) => {
            if resp.Body != "sandbox-https-ok" { return 1 }
            io.println("SANDBOX_HTTPS_ALLOWED_OK")
            return 0
        }
        Err(e) => {
            io.println("ALLOWED_ERR=" + e.Msg)
            return 2
        }
    }
}
`, port)

		aoAllowed := filepath.Join(workDir, "sb_https_ok.ao")
		_ = os.WriteFile(aoAllowed, []byte(allowedSrc), 0o600)

		pol := defaultSandboxPolicy()
		pol.AllowNet = true
		pol.AllowClock = true
		pol.AllowDirRO = true
		pol.DirRoot = workDir
		pol.NetAllow = []string{fmt.Sprintf("127.0.0.1:%d", port)}
		pol.TimeoutMs = 15000

		res := executeSandboxed(aoAllowed, pol, nil, nil)
		if !res.OK || res.ExitCode != 0 || !strings.Contains(res.Stdout, "SANDBOX_HTTPS_ALLOWED_OK") {
			t.Fatalf("sandbox allowed HTTPS failed: ok=%v exit=%d stdout=%q stderr=%q res=%+v", res.OK, res.ExitCode, res.Stdout, res.Stderr, res)
		}

		// B. Disallowed internal SSRF target (169.254.169.254:443) must fail closed with sandbox violation!
		ssrfSrc := `package main
import "std/https"
import "std/tls/sys"

func main(o OS) i64 {
    n := o.net()
    clk := o.clock()
    d := o.dir(".")
    ca_pem := d.read_str("ca.pem")
    cfg := sys.ClientConfig{ServerName: "good.aion.test", CustomCaPem: ca_pem, HandshakeTimeoutMs: 5000}
    _ = https.Get(n, clk, "169.254.169.254", 443, "/latest/meta-data/", cfg)
    return 0
}
`
		aoSSRF := filepath.Join(workDir, "sb_https_ssrf.ao")
		_ = os.WriteFile(aoSSRF, []byte(ssrfSrc), 0o600)
		resSSRF := executeSandboxed(aoSSRF, pol, nil, nil)
		if resSSRF.OK || !strings.Contains(resSSRF.Stderr, "sandbox violation: net destination denied") {
			t.Fatalf("expected sandbox SSRF block, got ok=%v exit=%d stdout=%q stderr=%q", resSSRF.OK, resSSRF.ExitCode, resSSRF.Stdout, resSSRF.Stderr)
		}
	})

	// 5. CP7 High 1: Cross-thread close while owner thread calls TLS read/pending/handshake (refcounted delayed free under TSan).
	t.Run("cross_thread_close_no_uaf_tsan", func(t *testing.T) {
		src := `package main
import "std/tls/sys"

func main(o OS) i64 {
    n := o.net()
    sp := o.spawn()
    clk := o.clock()
    d := o.dir(".")
    io := o.io()
    ca_pem := d.read_str("ca.pem")
    cfg := sys.ClientConfig{ServerName: "good.aion.test", CustomCaPem: ca_pem, UseSystemRoots: false, HandshakeTimeoutMs: 5000}

    var iter i64 = 0
    for iter < 16 {
        iter++
        match sys.NewClientSession(n, clk, "good.aion.test", cfg) {
            Ok(sess) => {
                h := sess.Handle()
                tid := sp.run(func() i64 {
                    // Non-owner thread attempts read (must be rejected safely) and frees handle concurrently.
                    _ = n.tls_read(h, 64)
                    _ = n.tls_free(h)
                    return 0
                })
                var k i64 = 0
                for k < 32 {
                    _ = n.tls_pending(h)
                    _ = n.tls_handshake(h)
                    _ = n.tls_read(h, 64)
                    k++
                }
                _ = sp.join(tid)
                _ = n.tls_free(h)
            }
            Err(_) => { return 1 }
        }
    }
    io.println("CROSS_THREAD_CLOSE_PASS")
    return 0
}
`
		bin := buildAionTestProgram(t, src, CompilerConfig{StrictCaps: true, TSan: true, NoCache: true})
		wd := t.TempDir()
		_ = os.WriteFile(filepath.Join(wd, "ca.pem"), []byte(pki.caPEM), 0o600)
		cmd := exec.Command(bin)
		cmd.Dir = wd
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "CROSS_THREAD_CLOSE_PASS") {
			t.Fatalf("cross_thread_close_no_uaf_tsan failed: err=%v\nout:\n%s", err, string(out))
		}
	})

	// 6. CP7 Medium 7: Separate compilation (DevBuild + cache enabled) with std/tls/sys & std/https.
	t.Run("separate_build_with_tls_cache", func(t *testing.T) {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("sep-tls-ok"))
		}))
		srv.TLS = &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{pki.leafTLSCert},
		}
		srv.StartTLS()
		defer srv.Close()
		_, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
		port, _ := strconv.Atoi(portStr)

		src := fmt.Sprintf(`package main
import "std/https"
import "std/tls/sys"

func main(o OS) i64 {
    n := o.net()
    clk := o.clock()
    d := o.dir(".")
    io := o.io()
    ca_pem := d.read_str("ca.pem")
    cfg := sys.ClientConfig{ServerName: "good.aion.test", CustomCaPem: ca_pem, UseSystemRoots: false, HandshakeTimeoutMs: 5000}
    match https.Get(n, clk, "127.0.0.1", %d, "/", cfg) {
        Ok(resp) => {
            if resp.Body == "sep-tls-ok" {
                io.println("SEP_TLS_OK")
                return 0
            }
            return 1
        }
        Err(e) => {
            io.println("ERR=" + e.Msg)
            return 2
        }
    }
}
`, port)
		t.Setenv("AION_CACHE_DIR", t.TempDir())
		// DevBuild: true + NoCache: false exercises Track 4A-lite separate .o compilation WITH OpenSSL!
		bin := buildAionTestProgram(t, src, CompilerConfig{StrictCaps: true, DevBuild: true, NoCache: false})
		wd := t.TempDir()
		_ = os.WriteFile(filepath.Join(wd, "ca.pem"), []byte(pki.caPEM), 0o600)
		cmd := exec.Command(bin)
		cmd.Dir = wd
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "SEP_TLS_OK") {
			t.Fatalf("separate_build_with_tls_cache failed: err=%v\nout:\n%s", err, string(out))
		}
	})
}
