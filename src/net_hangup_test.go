package main

import (
	"os"
	"strings"
	"testing"
)

// A peer that hangs up must give the writer an error, not kill it with SIGPIPE.
func TestNetWriteAfterPeerClosed(t *testing.T) {
	src := `func main(os OS) i64 {
    var net Net = os.net()
    var io IO = os.io()
    var clk Clock = os.clock()
    lfd := net.listen(0)
    cfd := net.connect("127.0.0.1", net.port(lfd))
    sfd := net.accept_timeout(lfd, 2000)
    net.close(cfd)
    clk.sleep_ms(50)
    var big str = "x"
    var i i64 = 0
    for i < 16 {
        big = big + big
        i++
    }
    var last i64 = 0
    i = 0
    for i < 50 {
        last = net.write(sfd, big)
        i++
    }
    io.println("alive " + i64_to_str(last))
    return 0
}
`
	out, rc := buildAndRunA2(t, "net_hangup", src)
	if rc != 0 || !strings.Contains(out, "alive ") {
		t.Fatalf("writer did not survive the hang-up: rc=%d out=%q", rc, out)
	}
	if !strings.Contains(out, "alive -1") {
		t.Fatalf("write to a closed peer did not report an error: %q", out)
	}
}

// A child that exits without reading its input must not kill the caller with SIGPIPE.
func TestExecInputToChildThatExits(t *testing.T) {
	src := `func main(os OS) i64 {
    var io IO = os.io()
    ex := os.exec()
    var big str = "x"
    var i i64 = 0
    for i < 20 {
        big = big + big
        i++
    }
    var args []str = make([]str, 0)
    _ = ex.run_capture_in("true", args, big)
    io.println("alive")
    return 0
}
`
	out, rc := buildAndRunA2(t, "exec_hangup", src)
	if rc != 0 || !strings.Contains(out, "alive") {
		t.Fatalf("caller did not survive the child exiting: rc=%d out=%q", rc, out)
	}
}

// Two threads feeding children at once: one child exits early, the other reads late.
func TestExecInputConcurrentChildren(t *testing.T) {
	src, err := os.ReadFile("testdata/execrace.ao")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		out, rc := buildAndRunA2(t, "exec_race", string(src))
		if rc != 0 || !strings.Contains(out, "alive after two concurrent execs") {
			t.Fatalf("run %d: rc=%d out=%q", i, rc, out)
		}
	}
}
