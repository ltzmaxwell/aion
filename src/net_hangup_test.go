package main

import (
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
	if strings.Contains(out, "alive 1048576") || strings.Contains(out, "alive 65536") {
		t.Fatalf("write to a closed peer reported full success: %q", out)
	}
}
