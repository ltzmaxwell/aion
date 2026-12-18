//go:build unix

package main

import (
	"strings"
	"testing"
)

// Threads that never finish: the sandbox stops the program at its thread or memory limit.
const manyThreadsProgram = `package main
func main(os OS) i64 {
    sp := os.spawn()
    io := os.io()
    ch := make(Chan[i64], 1)
    var i i64 = 0
    for i < 200
        invariant i >= 0 && i <= 200
    {
        h := sp.run(func() i64 {
            v := chan_recv(ch)
            return v
        })
        _ = h
        i = i + 1
    }
    io.println("all started")
    return 0
}
`

func TestSandboxThreadLimits(t *testing.T) {
	for _, c := range []struct {
		name string
		mem  int64
		want string
	}{
		{"count", 4 << 30, "more than 64 threads"},
		{"stacks counted as memory", 32 << 20, "memory limit exceeded"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := defaultSandboxPolicy()
			_ = p.applyAllowCaps("io,spawn")
			p.MaxMemBytes = c.mem
			res := runSandboxSnippet(t, manyThreadsProgram, p)
			if res.OK || strings.Contains(res.Stdout, "all started") || !strings.Contains(res.Stderr, c.want) {
				t.Fatalf("want a stop with %q, got %+v", c.want, res)
			}
		})
	}
}
