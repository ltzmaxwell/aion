package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestHTTPClientTimeout verifies std/http DoRequestTimeout / GetTimeout:
// 1. fast responder (with Content-Length and with close-delimited body) -> ok=true;
// 2. negative timeout_ms -> ok=false immediately;
// 3. silent server holding socket open -> ok=false promptly;
// 4. close-delimited partial body ("half-") stalling past timeout -> ok=false (never truncated ok=true);
// 5. slow-drip server sending 1 byte every 45ms -> ok=false under shared total deadline;
// 6. framed response truncated by TCP RST (SO_LINGER=0) -> ok=false;
// 7. large 8 MiB POST to never-reading peer and slow-reading peer (2048 B/85ms) -> ok=false within deadline;
// 8. early framed 413 reply on large POST whose write stops mid-way -> ok=true, status 413.
func TestHTTPClientTimeout(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	neverLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer neverLn.Close()
	neverPort := neverLn.Addr().(*net.TCPAddr).Port

	go func() {
		for {
			c, err := neverLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				time.Sleep(1500 * time.Millisecond)
			}(c)
		}
	}()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 512)
				n, _ := conn.Read(buf)
				req := string(buf[:n])
				switch {
				case strings.Contains(req, "GET /fast "):
					_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"))
				case strings.Contains(req, "GET /eof-ok "):
					_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nConnection: close\r\n\r\ncomplete"))
				case strings.Contains(req, "GET /half "):
					_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\n\r\nhalf-"))
					time.Sleep(600 * time.Millisecond)
					_, _ = conn.Write([]byte("rest"))
				case strings.Contains(req, "GET /drip "):
					_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 20\r\n\r\n"))
					for i := 0; i < 20; i++ {
						time.Sleep(45 * time.Millisecond)
						if _, err := conn.Write([]byte("x")); err != nil {
							return
						}
					}
				case strings.Contains(req, "GET /rst-cl "):
					_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 20\r\n\r\nhalf-"))
					time.Sleep(25 * time.Millisecond)
					if tc, ok := conn.(*net.TCPConn); ok {
						_ = tc.SetLinger(0)
					}
				case strings.Contains(req, "POST /slow-read "):
					drain := make([]byte, 2048)
					for i := 0; i < 300; i++ {
						time.Sleep(85 * time.Millisecond)
						if _, err := conn.Read(drain); err != nil {
							return
						}
					}
				case strings.Contains(req, "POST /early-413 "):
					_, _ = conn.Write([]byte("HTTP/1.1 413 Payload Too Large\r\nContent-Length: 9\r\nConnection: close\r\n\r\ntoo large"))
					drain := make([]byte, 64*1024)
					for i := 0; i < 4; i++ {
						_, _ = conn.Read(drain)
					}
				default:
					time.Sleep(1500 * time.Millisecond)
				}
			}(c)
		}
	}()

	dir := t.TempDir()
	prog := `package main

import "std/http"

func main(os OS) i64 {
    net := os.net()
    out := os.io()
    clk := os.clock()
    r1, ok1 := http.GetTimeout(net, clk, "127.0.0.1", ` + strconv.Itoa(port) + `, "/fast", 2000)
    if !ok1 || r1.Status != 200 || r1.Body != "ok" {
        out.println("fast_bad")
        return 1
    }
    _, ok_neg := http.GetTimeout(net, clk, "127.0.0.1", ` + strconv.Itoa(port) + `, "/fast", -1)
    if ok_neg {
        out.println("neg_timeout_ok")
        return 2
    }
    r_eof, ok_eof := http.GetTimeout(net, clk, "127.0.0.1", ` + strconv.Itoa(port) + `, "/eof-ok", 2000)
    if !ok_eof || r_eof.Body != "complete" {
        out.println("eof_ok_bad")
        return 3
    }
    t0 := clk.now_ms()
    _, ok2 := http.GetTimeout(net, clk, "127.0.0.1", ` + strconv.Itoa(port) + `, "/slow", 120)
    if ok2 || clk.now_ms() - t0 >= 1000 {
        out.println("slow_bad")
        return 4
    }
    // Close-delimited partial body stalling past timeout must return false, never ok=true with "half-"
    r3, ok3 := http.GetTimeout(net, clk, "127.0.0.1", ` + strconv.Itoa(port) + `, "/half", 120)
    if ok3 {
        out.println("half_truncated_ok:" + r3.Body)
        return 5
    }
    // Slow-drip server (1 byte / 45ms, 900ms total) must fail under 180ms total deadline
    t1 := clk.now_ms()
    _, ok4 := http.GetTimeout(net, clk, "127.0.0.1", ` + strconv.Itoa(port) + `, "/drip", 180)
    if ok4 || clk.now_ms() - t1 >= 700 {
        out.println("drip_bad")
        return 6
    }
    // Framed response truncated by TCP RST must return false
    _, ok_rst := http.GetTimeout(net, clk, "127.0.0.1", ` + strconv.Itoa(port) + `, "/rst-cl", 2000)
    if ok_rst {
        out.println("rst_cl_ok")
        return 7
    }
    // Large 8 MiB POST to never-reading peer and slow-reading peer must fail within deadline
    var big []u8 = make([]u8, 8388608)
    var i i64 = 0
    for i < len(big) {
        big[i] = u8(120)
        i++
    }
    big_body := bytes_to_str(big)
    t2 := clk.now_ms()
    _, ok5 := http.DoRequestTimeout(net, clk, "127.0.0.1", ` + strconv.Itoa(neverPort) + `, "POST", "/", make(Map[str, str]), big_body, 180)
    if ok5 || clk.now_ms() - t2 >= 900 {
        out.println("never_read_post_bad")
        return 8
    }
    t3 := clk.now_ms()
    _, ok6 := http.DoRequestTimeout(net, clk, "127.0.0.1", ` + strconv.Itoa(port) + `, "POST", "/slow-read", make(Map[str, str]), big_body, 200)
    if ok6 || clk.now_ms() - t3 >= 500 {
        out.println("slow_read_post_bad")
        return 9
    }
    // Early 413 server answer on a large POST whose write stops mid-way must still be returned
    r413, ok413 := http.DoRequestTimeout(net, clk, "127.0.0.1", ` + strconv.Itoa(port) + `, "POST", "/early-413", make(Map[str, str]), big_body, 2000)
    if !ok413 || r413.Status != 413 || r413.Body != "too large" {
        out.println("early_413_bad")
        return 10
    }
    out.println("timeout_ok")
    return 0
}
`
	p := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(p, []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := runAionc(t, dir, "build", p, "-o", "bin"); code != 0 {
		t.Fatalf("build failed: %s%s", out, errs)
	}
	out, err := exec.Command(filepath.Join(dir, "bin")).CombinedOutput()
	if err != nil {
		t.Fatalf("run failed: %v\noutput: %s", err, out)
	}
	if strings.TrimSpace(string(out)) != "timeout_ok" {
		t.Fatalf("unexpected output: %q", string(out))
	}
}

// TestHTTPClientTimeoutSIGTERM verifies that trapped SIGTERM arriving during a
// timed close-delimited read neither turns a healthy peer into a truncated body
// nor causes aion_net_poll_in to end early and turn a stalled peer into ok=true.
func TestHTTPClientTimeoutSIGTERM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SIGTERM test")
	}
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	sent := make(chan string, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 256)
				n, _ := conn.Read(buf)
				req := string(buf[:n])
				_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\n\r\nhalf-"))
				if strings.Contains(req, "GET /stall ") {
					sent <- "stall"
					time.Sleep(700 * time.Millisecond)
				} else {
					sent <- "ok"
					time.Sleep(250 * time.Millisecond)
					_, _ = conn.Write([]byte("rest"))
				}
			}(c)
		}
	}()

	runCase := func(name, path string, timeoutMS int, sigDelay time.Duration, wantOut string) {
		t.Helper()
		dir := t.TempDir()
		prog := `package main

import "std/http"

func main(os OS) i64 {
    _ = os.trap_shutdown()
    out := os.io()
    r, ok := http.GetTimeout(os.net(), os.clock(), "127.0.0.1", ` + strconv.Itoa(port) + `, "` + path + `", ` + strconv.Itoa(timeoutMS) + `)
    if ok {
        out.println("ok:" + r.Body)
        return 0
    }
    out.println("failed")
    return 0
}
`
		p := filepath.Join(dir, "main.ao")
		if err := os.WriteFile(p, []byte(prog), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, errs, code := runAionc(t, dir, "build", p, "-o", "bin"); code != 0 {
			t.Fatalf("%s: build failed: %s%s", name, out, errs)
		}
		cmd := exec.Command(filepath.Join(dir, "bin"))
		var buf strings.Builder
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		<-sent
		time.Sleep(sigDelay)
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Fatalf("%s: child failed: %v\noutput: %s", name, err, buf.String())
		}
		if strings.TrimSpace(buf.String()) != wantOut {
			t.Fatalf("%s: got %q want %q", name, strings.TrimSpace(buf.String()), wantOut)
		}
	}

	runCase("healthy_sigterm", "/ok", 5000, 60*time.Millisecond, "ok:half-rest")
	runCase("stall_300ms_sigterm", "/stall", 300, 30*time.Millisecond, "failed")
	runCase("stall_80ms_sigterm", "/stall", 80, 20*time.Millisecond, "failed")
}

// TestNetZeroAndMaxTimeouts runs under ASan+UBSan to verify:
// 1. timeout_ms == 0 polls once for queued TCP, UDP, and Unix connections/datagrams;
// 2. INT64_MAX accept_timeout/set_timeout/read_bytes and oversized Content-Length in Net.read do not overflow;
// 3. Two threads sharing a UDP socket or Unix listener under timeout never block past the timeout.
func TestNetZeroAndMaxTimeouts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX socket test")
	}
	wrapper := makeSanitizerCCWrapper(t)
	dir := t.TempDir()
	prog := `package main

func main(os OS) i64 {
    n := os.net()
    clk := os.clock()
    sp := os.spawn()
    out := os.io()

    // 1. TCP accept_timeout(l, 0) accepts an already-queued connection
    l := n.listen(0)
    c := n.connect("127.0.0.1", n.port(l))
    clk.sleep_ms(30)
    s := n.accept_timeout(l, 0)
    if s < 0 {
        out.println("tcp_zero_missed")
        return 1
    }
    // Also exercise INT64_MAX set_timeout + read_bytes (must not overflow under UBSan)
    _ = n.set_timeout(s, 9223372036854775807)
    _ = n.write(c, "hi")
    got := bytes_to_str(n.read_bytes(s, 16))
    if got != "hi" {
        out.println("tcp_max_read_bad:" + got)
        return 2
    }
    // Exercise Net.read with Content-Length: INT64_MAX (must not overflow hdr_end + cl)
    _ = n.set_timeout(s, 150)
    _ = n.write(c, "GET / HTTP/1.1\r\nContent-Length: 9223372036854775807\r\n\r\n")
    _ = n.close(c)
    raw := n.read(s, 1024)
    if len(raw) == 0 {
        out.println("tcp_cl_overflow_bad")
        return 3
    }
    _ = n.close(s)
    // Also exercise INT64_MAX accept_timeout with queued peer
    c2 := n.connect("127.0.0.1", n.port(l))
    clk.sleep_ms(20)
    s2 := n.accept_timeout(l, 9223372036854775807)
    if s2 < 0 {
        out.println("tcp_max_accept_bad")
        return 4
    }
    _ = n.close(s2)
    _ = n.close(c2)
    // Exercise Net.read with negative Content-Length while peer stays open (must return right after headers)
    c_neg := n.connect("127.0.0.1", n.port(l))
    s_neg := n.accept_timeout(l, 2000)
    _ = n.write(c_neg, "GET / HTTP/1.1\r\nContent-Length: -5\r\n\r\n")
    t_neg := clk.now_ms()
    raw_neg := n.read(s_neg, 1024)
    if len(raw_neg) == 0 || clk.now_ms() - t_neg >= 500 {
        out.println("tcp_neg_cl_bad")
        return 11
    }
    _ = n.close(s_neg)
    _ = n.close(c_neg)
    _ = n.close(l)

    // 2. UDP udp_recv_from(u, 64, 0) receives an already-queued datagram
    u1 := n.udp_bind(0)
    u2 := n.udp_bind(0)
    _ = n.udp_send_to(u2, "127.0.0.1", n.port(u1), str_to_bytes("ping"))
    clk.sleep_ms(30)
    pkt := n.udp_recv_from(u1, 64, 0)
    if len(pkt) < 3 || pkt[2] != "ping" {
        out.println("udp_zero_missed")
        return 5
    }
    // Repeated two-thread contention on shared UDP socket must never hang past timeout
    p1 := n.port(u1)
    var r i64 = 0
    for r < 5 {
        a := sp.run(func() i64 { return len(n.udp_recv_from(u1, 64, 400)) })
        b := sp.run(func() i64 { return len(n.udp_recv_from(u1, 64, 400)) })
        clk.sleep_ms(20)
        _ = n.udp_send_to(u2, "127.0.0.1", p1, str_to_bytes("x"))
        if sp.join(a) + sp.join(b) != 3 {
            out.println("udp_race_bad")
            return 6
        }
        r++
    }
    // Net.shutdown wakes a blocked unbounded udp_recv_from promptly
    t_ushut := clk.now_ms()
    ush := sp.run(func() i64 { return len(n.udp_recv_from(u1, 64, -1)) })
    clk.sleep_ms(30)
    _ = n.shutdown(u1)
    if sp.join(ush) != 0 || clk.now_ms() - t_ushut >= 1000 {
        out.println("udp_shutdown_bad")
        return 9
    }
    _ = n.close(u1)
    _ = n.close(u2)

    // 3. Unix listener accept_timeout(ul, 0) + repeated two-thread contention + shutdown wakeup
    d := os.dir("` + dir + `")
    ul := n.unix_listen(d, "z.sock")
    uc := n.unix_connect(d, "z.sock")
    clk.sleep_ms(30)
    us := n.accept_timeout(ul, 0)
    if us < 0 {
        out.println("unix_zero_missed")
        return 7
    }
    _ = n.close(us)
    _ = n.close(uc)
    r = 0
    for r < 5 {
        a := sp.run(func() i64 { return n.accept_timeout(ul, 400) })
        b := sp.run(func() i64 { return n.accept_timeout(ul, 400) })
        clk.sleep_ms(20)
        c3 := n.unix_connect(d, "z.sock")
        fa := sp.join(a)
        fb := sp.join(b)
        var got_cnt i64 = 0
        if fa >= 0 {
            got_cnt++
            _ = n.close(fa)
        }
        if fb >= 0 {
            got_cnt++
            _ = n.close(fb)
        }
        _ = n.close(c3)
        if got_cnt != 1 {
            out.println("unix_race_bad")
            return 8
        }
        r++
    }
    t_xshut := clk.now_ms()
    xsh := sp.run(func() i64 { return n.accept_timeout(ul, 20000) })
    clk.sleep_ms(30)
    _ = n.shutdown(ul)
    if sp.join(xsh) >= 0 || clk.now_ms() - t_xshut >= 1000 {
        out.println("unix_shutdown_bad")
        return 10
    }
    _ = n.close(ul)

    out.println("zero_max_ok")
    return 0
}
`
	p := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(p, []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runAionUnderSanitizer(t, wrapper, p)
	if err != nil {
		t.Fatalf("sanitized run failed: %v\noutput: %s", err, out)
	}
	if strings.TrimSpace(out) != "zero_max_ok" {
		t.Fatalf("unexpected output: %q", out)
	}
}

// TestHTTPClientTimeoutSimMax verifies that DoRequestTimeout with INT64_MAX works
// under `aionc sim` without signed deadline overflow.
func TestHTTPClientTimeoutSimMax(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX simulator test")
	}
	t.Parallel()
	dir := t.TempDir()
	prog := `package main

import "std/http"

func main(os OS) i64 {
    n := os.net()
    clk := os.clock()
    sp := os.spawn()
    out := os.io()
    l := n.listen(0)
    port := n.port(l)
    srv := sp.run(func() i64 {
        fd := n.accept_timeout(l, 9223372036854775807)
        if fd < 0 { return 1 }
        _ = n.read_bytes(fd, 1024)
        _ = n.write(fd, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
        _ = n.close(fd)
        return 0
    })
    r, ok := http.GetTimeout(n, clk, "127.0.0.1", port, "/", 9223372036854775807)
    _ = sp.join(srv)
    _ = n.close(l)
    if !ok || r.Status != 200 || r.Body != "ok" {
        out.println("sim_max_bad")
        return 1
    }
    // Advance virtual clock to INT64_MAX, then exercise wall_ms and a socket write (must not overflow)
    clk.sleep_ms(9223372036854775807)
    _ = clk.wall_ms()
    l2 := n.listen(0)
    p2 := n.port(l2)
    s2 := sp.run(func() i64 {
        fd := n.accept_timeout(l2, 1000)
        if fd >= 0 { _ = n.close(fd) }
        return 0
    })
    c2 := n.connect("127.0.0.1", p2)
    if c2 >= 0 {
        _ = n.write(c2, "x")
        _ = n.close(c2)
    }
    _ = sp.join(s2)
    _ = n.close(l2)
    out.println("sim_max_ok")
    return 0
}
`
	p := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(p, []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errs, code := runAionc(t, dir, "sim", p)
	if code != 0 || !strings.Contains(out, "sim_max_ok") {
		t.Fatalf("sim failed (code %d): out=%q err=%q", code, out, errs)
	}
}
