package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A channel made without room is Go's: a send ends only when its value is taken.
func TestChannelWithoutRoom(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"send_waits_for_the_receiver", `func main() {
    c := make(Chan[i64])
    done := make(Chan[i64], 1)
    t := thread_spawn(func() i64 {
        _ = chan_send(c, 5)
        return chan_send(done, 1)
    })
    sleep_ms(100)
    print_i64(chan_len(done))
    print_i64(chan_recv(c))
    _ = thread_join(t)
    print_i64(chan_len(done))
}`, "051"},
		{"one_channel_both_ways", `func main() {
    c := make(Chan[i64], 0)
    a := thread_spawn(func() i64 {
        var i i64 = 0
        for i < 500 {
            x := chan_recv(c)
            _ = chan_send(c, x * 2)
            i++
        }
        return 0
    })
    var i i64 = 0
    var sum i64 = 0
    for i < 500 {
        _ = chan_send(c, i)
        sum += chan_recv(c)
        i++
    }
    print_i64(sum)
    _ = thread_join(a)
}`, "249500"},
		{"select_and_many_senders", `func fill(c Chan[i64]) i64 {
    var i i64 = 0
    for i < 200 {
        _ = chan_send(c, i)
        i++
    }
    return 0
}
func main() {
    d := make(Chan[i64])
    e := make(Chan[i64])
    p := thread_spawn(func() i64 { return fill(d) })
    q := thread_spawn(func() i64 { return fill(d) })
    r := thread_spawn(func() i64 { return fill(e) })
    var s i64 = 0
    var i i64 = 0
    for i < 600 {
        if chan_select(-1, d, e) == 0 { s += chan_recv(d) } else { s += chan_recv(e) }
        i++
    }
    print_i64(s)
    _ = thread_join(p)
    _ = thread_join(q)
    _ = thread_join(r)
    print_i64(chan_recv_timeout(d, 20))
}`, "597000"},
		{"try_send_needs_a_waiting_receiver", `func main() {
    c := make(Chan[str])
    got := make(Chan[str], 2)
    print_i64(chan_try_send(c, "x"))
    t := thread_spawn(func() i64 {
        _ = chan_send(got, chan_recv(c))
        return chan_send(got, chan_recv(c))
    })
    for chan_try_send(c, "a" + "b") == 0 { sleep_ms(1) }
    print_i64(chan_len(c))
    _ = chan_send(c, "c" + "d")
    _ = thread_join(t)
    print_str(chan_recv(got) + chan_recv(got))
}`, "00abcd"},
	} {
		t.Run(c.name, func(t *testing.T) { runsWith(t, c.src, c.want) })
	}
}

// Nobody can ever wake the only thread, so the program stops, as in Go. Go refuses a room below 0 too.
func TestChannelStops(t *testing.T) {
	for name, c := range map[string][2]string{
		"send":                       {"c := make(Chan[i64])\n    _ = chan_send(c, 1)", "deadlock: a channel waits and no other thread runs"},
		"close under a waiting send": {"c := make(Chan[str])\n    t := thread_spawn(func() i64 { return chan_send(c, \"lost\" + \"!\") })\n    sleep_ms(100)\n    _ = chan_close(c)\n    _ = thread_join(t)", "send on closed channel"},
		"receive":                    {"c := make(Chan[i64], 3)\n    _ = chan_recv(c)", "deadlock: a channel waits and no other thread runs"},
		"select":                     {"c := make(Chan[i64])\n    _ = chan_select(-1, c)", "deadlock: a channel waits and no other thread runs"},
		"last thread ends":           {"c := make(Chan[i64])\n    _ = thread_spawn(func() i64 {\n        sleep_ms(300)\n        return chan_try_send(c, 1) * 0\n    })\n    _ = chan_recv(c) + chan_recv(c)", "deadlock: a channel waits and no other thread runs"},
		"negative":                   {"c := make(Chan[i64], -1)\n    _ = c", "negative channel capacity"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "p.ao"), []byte("func main() {\n    "+c[0]+"\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, errOut, code := runAionc(t, dir, "run", "p.ao"); code == 0 || !strings.Contains(errOut, c[1]) {
			t.Errorf("%s: want %q, got exit %d %q %q", name, c[1], code, out, errOut)
		}
	}
}

// One program may make channels with and without room; Viper asks for a size that is not negative.
func TestViperChannelRoom(t *testing.T) {
	needLiveSilicon(t)
	const f = "func f(n i64) i64\n %s\n{\n a := make(Chan[i64])\n b := make(Chan[i64], n)\n _ = chan_try_send(a, n)\n _ = chan_try_send(b, n)\n return 1\n}\nfunc main() i64 { return 0 }\n"
	if _, d, log := runLiveSiliconSrc(t, "room.ao", fmt.Sprintf(f, "requires n >= 0\n ensures result == 1")); d != nil {
		t.Errorf("a size that is not negative: %v\n%s", d, log)
	}
	if _, d, _ := runLiveSiliconSrc(t, "minus.ao", fmt.Sprintf(f, "")); d == nil || !strings.Contains(d.Message, "n >= 0") {
		t.Errorf("a size that may be negative: %v", d)
	}
}
