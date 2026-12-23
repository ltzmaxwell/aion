package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Clock.wall_ms() is Unix time (CLOCK_REALTIME), unlike now_ms() which only measures intervals.
func TestClockWallMs(t *testing.T) {
	src := `package main
func main(os OS) i64 {
    io := os.io()
    clk := os.clock()
    io.println(i64_to_str(clk.wall_ms()))
    return 0
}
`
	out, errOut, code := buildRunHere(t, src)
	if code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	v, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		t.Fatalf("parse %q: %v", out, err)
	}
	if d := time.Now().UnixMilli() - v; d < -60000 || d > 60000 {
		t.Fatalf("wall_ms=%d is not current Unix time (off by %d ms)", v, d)
	}
}

// tls.Dial checks certificate dates against Unix time: a certificate valid
// 2025..2030 is accepted (uptime-based time made every real certificate "not yet valid").
func TestTLSDialChecksValidityWithWallClock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix only")
	}
	const seed = "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"
	// Low-level server: tls.Accept trips a Ref borrow check of its own, unrelated to dates.
	server := fmt.Sprintf(`package main
import "std/tls"
import "std/crypto"
import "std/errors"
func read_exact(n Net, c i64, want i64) []u8 {
    var out []u8 = make([]u8, 0)
    for len(out) < want {
        b := n.read_bytes(c, want - len(out))
        if len(b) == 0 {
            return out
        }
        var i i64 = 0
        for i < len(b) {
            push(mut out, b[i])
            i++
        }
    }
    return out
}
func read_record(n Net, c i64) []u8 {
    var hdr []u8 = read_exact(n, c, 5)
    if len(hdr) < 5 {
        return hdr
    }
    var body []u8 = read_exact(n, c, i64(hdr[3]) * 256 + i64(hdr[4]))
    var i i64 = 0
    for i < len(body) {
        push(mut hdr, body[i])
        i++
    }
    return hdr
}
func main(os OS) i64 {
    io := os.io()
    n := os.net()
    cert := crypto.X509SelfSignedEd25519(%q, "aion.local", "aion.local", 1735689600, 1893456000)
    cfg := tls.NewTlsServerConfig(cert, %q, 0)
    l := n.listen(0)
    io.println("PORT=" + i64_to_str(n.port(l)))
    c := n.accept_timeout(l, 20000)
    if c < 0 {
        return 1
    }
    _ = n.set_timeout(c, 20000)
    var sst tls.TlsServerState = tls.TlsServerState{}
    var sflight []u8 = make([]u8, 0)
    match tls.TLSServerProcessClientHello(cfg, read_record(n, c), os.csprng_bytes(32), os.csprng_bytes(32)) {
        Ok(res) => {
            sst = res.State
            sflight = res.Flight
        }
        Err(_) => { return 2 }
    }
    _ = n.write_bytes(c, sflight)
    match tls.TLSServerFinish(sst, read_record(n, c)) {
        Ok(_) => {}
        Err(_) => { return 3 }
    }
    return 0
}
`, seed, seed)
	client := fmt.Sprintf(`package main
import "std/tls"
import "std/crypto"
func main(os OS) i64 {
    io := os.io()
    var args []str = os.args()
    port := str_to_i64(args[len(args) - 1])
    root_pub := crypto.HexToBytes(crypto.DerivePubkey(%q))
    cfg := tls.NewTlsClientConfig("aion.local", tls.TLS_AES_128_GCM_SHA256, root_pub)
    match tls.Dial(os.net(), os.clock(), os, "127.0.0.1", port, cfg) {
        Ok(_) => {}
        Err(err) => {
            io.println("DIAL_ERR=" + err.Error())
            return 1
        }
    }
    io.println("DIAL_OK")
    return 0
}
`, seed)
	sbin := buildAionBin(t, server)
	cbin := buildAionBin(t, client)
	scmd := exec.Command(sbin)
	var serr strings.Builder
	scmd.Stderr = &serr
	sout, err := scmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := scmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = scmd.Process.Kill(); _ = scmd.Wait() }()
	line, err := bufio.NewReader(sout).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "PORT=") {
		t.Fatalf("server did not report a port: %q %v", line, err)
	}
	port := strings.TrimSpace(strings.TrimPrefix(line, "PORT="))
	cout, cerr := exec.Command(cbin, port).CombinedOutput()
	if cerr != nil || !strings.Contains(string(cout), "DIAL_OK") {
		_ = scmd.Wait()
		t.Fatalf("tls.Dial with a currently valid certificate failed: %v %q (server: %v %q)", cerr, cout, scmd.ProcessState, serr.String())
	}
}

func buildAionBin(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "prog.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	certs, cleanup, d, err := autoProveDeps(path, nil)
	if err != nil || d != nil {
		t.Fatalf("prove deps: %v %+v", err, d)
	}
	t.Cleanup(cleanup)
	u, d, err := loadUnit(path, certs)
	if err == nil && d == nil {
		d = checkFile(u.File)
	}
	if err != nil || d != nil {
		t.Fatalf("load and check: %v %+v", err, d)
	}
	bin := filepath.Join(dir, "prog")
	if err := buildNative(u.File, bin, nil); err != nil {
		t.Fatalf("build failed: %s", clip(err.Error(), 900))
	}
	return bin
}
