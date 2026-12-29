package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestM2TcpNetBuiltinsEndToEnd(t *testing.T) {
	src := `package main

func main() i64 {
	// Invalid inputs fail closed
	assert(tcp_listen_addr("", 0) == -1)
	assert(tcp_listen_addr("not-an-ip", 0) == -1)
	assert(tcp_listen_addr("127.0.0.1", -1) == -1)
	assert(tcp_listen_addr("127.0.0.1", 65536) == -1)
	assert(tcp_connect_timeout("", 80, 100) == -1)
	assert(tcp_connect_timeout("127.0.0.1", 0, 100) == -1)
	assert(tcp_shutdown(-1) == -1)
	assert(tcp_shutdown(0) == -1)

	// Listen on 0.0.0.0 (wildcard) and 127.0.0.1 (explicit loopback) and localhost
	l_any := tcp_listen_addr("0.0.0.0", 0)
	assert(l_any > 0)
	p_any := tcp_port(l_any)
	assert(p_any > 0)

	l_lo := tcp_listen_addr("127.0.0.1", 0)
	assert(l_lo > 0)
	p_lo := tcp_port(l_lo)
	assert(p_lo > 0)
	_ = tcp_close(l_lo)

	l_lh := tcp_listen_addr("localhost", 0)
	assert(l_lh > 0)
	_ = tcp_close(l_lh)

	// Connect via tcp_connect_timeout to 0.0.0.0 listener and inspect peer addr
	cfd := tcp_connect_timeout("127.0.0.1", p_any, 2000)
	assert(cfd > 0)
	sfd := tcp_accept_timeout(l_any, 2000)
	assert(sfd > 0)
	assert(tcp_peer_addr(sfd) == "127.0.0.1")
	assert(tcp_peer_addr(cfd) == "127.0.0.1")

	// Verify tcp_shutdown wakes a blocked reader thread cleanly without trapping
	done := make(Chan[i64], 1)
	tid := thread_spawn(func() i64 {
		s := tcp_read(sfd, 64)
		_ = chan_try_send(done, len(s))
		return 1
	})
	_ = sleep_ms(60)
	assert(tcp_shutdown(sfd) == 0)
	nread, ok := chan_recv_timeout(done, 2000)
	assert(ok)
	assert(nread == 0)
	assert(thread_join(tid) == 1)

	// Verify write after shutdown returns -1 cleanly without SIGPIPE
	assert(tcp_write(sfd, "after-shutdown") == -1)

	// Single-owner close after reader exited, and subsequent shutdown is non-trapping
	_ = tcp_close(sfd)
	assert(tcp_shutdown(sfd) == -1)
	_ = tcp_close(cfd)

	// Plain tcp_accept with late-arriving client and two threads accepting concurrently on one listener
	got := make(Chan[i64], 2)
	a1 := thread_spawn(func() i64 {
		af := tcp_accept(l_any)
		assert(af > 0)
		assert(tcp_peer_addr(af) == "127.0.0.1")
		_ = tcp_close(af)
		_ = chan_try_send(got, 1)
		return 1
	})
	a2 := thread_spawn(func() i64 {
		af := tcp_accept(l_any)
		assert(af > 0)
		assert(tcp_peer_addr(af) == "127.0.0.1")
		_ = tcp_close(af)
		_ = chan_try_send(got, 1)
		return 1
	})
	_ = sleep_ms(80)
	c1 := tcp_connect_timeout("127.0.0.1", p_any, 2000)
	assert(c1 > 0)
	_ = sleep_ms(60)
	c2 := tcp_connect_timeout("127.0.0.1", p_any, 2000)
	assert(c2 > 0)
	g1, ok1 := chan_recv_timeout(got, 2000)
	g2, ok2 := chan_recv_timeout(got, 2000)
	assert(ok1 && ok2 && g1 == 1 && g2 == 1)
	assert(thread_join(a1) == 1)
	assert(thread_join(a2) == 1)
	_ = tcp_close(c1)
	_ = tcp_close(c2)
	_ = tcp_close(l_any)

	// Closed port fails fast cleanly
	assert(tcp_connect_timeout("127.0.0.1", p_lo, 500) == -1)
	assert(tcp_connect_timeout("127.0.0.1", p_lo, 0) == -1)

	print_str("M2_NET_BUILTINS_OK\n")
	return 0
}
`
	f, diag := parseFile("m2_net_builtins.ao", src)
	if diag != nil {
		t.Fatalf("parseFile failed: %s", diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile failed: %s (%s)", diag.ErrorCode, diag.Message)
	}
	tmpBin := filepath.Join(t.TempDir(), "m2_net_builtins")
	if err := buildNative(f, tmpBin, nil); err != nil {
		t.Fatalf("buildNative failed: %v", err)
	}
	out, err := exec.Command(tmpBin).CombinedOutput()
	if err != nil {
		t.Fatalf("m2_net_builtins failed: %v\noutput:\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "M2_NET_BUILTINS_OK") {
		t.Fatalf("missing M2_NET_BUILTINS_OK:\n%s", string(out))
	}
}

func TestM2SandboxForbidsNonLoopbackListen(t *testing.T) {
	src := `package main

func main(os OS) i64 {
	net := os.net()
	fd := net.listen_addr("0.0.0.0", 0)
	return fd
}
`
	f, diag := parseFile("m2_sb_nonloop.ao", src)
	if diag != nil {
		t.Fatalf("parseFile failed: %s", diag.Message)
	}
	pol := defaultSandboxPolicy()
	pol.AllowNet = true
	pol.AllowNetListen = true
	f.Sandbox = pol
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile failed: %s (%s)", diag.ErrorCode, diag.Message)
	}
	tmpBin := filepath.Join(t.TempDir(), "m2_sb_nonloop")
	if err := buildNative(f, tmpBin, nil); err != nil {
		t.Fatalf("buildNative failed: %v", err)
	}
	out, err := exec.Command(tmpBin).CombinedOutput()
	if err == nil {
		t.Fatalf("expected sandbox non-loopback listen to fail, got exit 0:\n%s", string(out))
	}
	if !strings.Contains(string(out), "non-loopback net listen denied") {
		t.Fatalf("expected non-loopback sandbox violation message, got:\n%s", string(out))
	}
}
