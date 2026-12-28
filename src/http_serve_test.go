package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const serveProgram = `package main

import "std/http"

func ask(net Net, port i64) i64 {
    r, ok := http.Get(net, "127.0.0.1", port, "/")
    if ok { return r.Status }
    return 0
}

func say(out IO, what str, good bool) {
    if good { out.println(what + ": ok") } else { out.println(what + ": BAD") }
}

func main(os OS) i64 {
    out := os.io()
    net := os.net()
    sp := os.spawn()
    clk := os.clock()
    _ = clk.now_ms()
    lfd := net.listen(0)
    port := net.port(lfd)
    hits := make(Mutex[i64], 0)
    slow := make(Chan[i64], 1)
    never := make(Chan[i64], 1)
    var r = http.RouterNew()
    http.RouterHandle(mut r, "GET", "/", func(_ http.Request) http.Response {
        with mut n := hits { n += 1 }
        return http.TextResponse(200, "hello")
    })
    http.RouterHandle(mut r, "GET", "/slow", func(_ http.Request) http.Response {
        _ = chan_send(slow, 1)
        _ = chan_select(700, never)
        return http.TextResponse(200, "late")
    })
    stop := make(Chan[i64], 1)
    server := sp.run(func() i64 { return SERVE })
    BODY
    return 0
}
`

const stopQuickly = `
    a := net.connect("127.0.0.1", port)
    b := net.connect("127.0.0.1", port)
    _ = net.write(b, "GET / HT")
    _ = clk.sleep_ms(300)
    start := clk.now_ms()
    chan_close(stop)
    n := sp.join(server)
    took := clk.now_ms() - start
    say(out, "served", n == WANT)
    say(out, "stops while visitors are silent", took < 4000)
    _ = net.close(a)
    _ = net.close(b)
    _ = net.close(lfd)
`

// serveCase runs its own aionc: the strict mode is one setting for the whole test program.
func serveCase(t *testing.T, serve, body, want string) {
	t.Helper()
	dir := t.TempDir()
	src := strings.NewReplacer("SERVE", serve, "BODY", body).Replace(serveProgram)
	if err := os.WriteFile(filepath.Join(dir, "main.ao"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errs, code := runAionc(t, dir, "run", "--strict-caps", "main.ao")
	if code != 0 || strings.Contains(out, "BAD") || strings.Count(out, ": ok") != strings.Count(body, "say(") {
		t.Errorf("%s: exit %d\n%s%s", want, code, out, errs)
	}
}

// Visitors that connect and say nothing neither keep others out nor delay stopping.
func TestServeWithSilentVisitors(t *testing.T) {
	t.Parallel()
	serveCase(t, "http.Serve(net, sp, lfd, r, stop)", `
    var quiet = []i64{}
    for len(quiet) < 20 { quiet = append(quiet, net.connect("127.0.0.1", port)) }
    begin := clk.now_ms()
    var ts = []i64{}
    for len(ts) < 8 {
        ts = append(ts, sp.run(func() i64 {
            var good = 0
            var j = 0
            for j < 25 {
                if ask(net, port) == 200 { good++ }
                j++
            }
            return good
        }))
    }
    var good = 0
    for _, th := range ts { good += sp.join(th) }
    say(out, "all answered", good == 200 && mutex_get(hits) == 200)
    say(out, "without waiting", clk.now_ms() - begin < 8000)
    for _, q := range quiet { _ = net.close(q) }
`+strings.Replace(stopQuickly, "WANT", "200", 1), "Serve")
}

// More silent visitors than there are threads: the others wait, and stopping still works.
func TestServeWhenFull(t *testing.T) {
	t.Parallel()
	serveCase(t, "http.Serve(net, sp, lfd, r, stop)", `
    var quiet = []i64{}
    for len(quiet) < 104 { quiet = append(quiet, net.connect("127.0.0.1", port)) }
    _ = clk.sleep_ms(500)
    late := sp.run(func() i64 { return ask(net, port) })
    _ = clk.sleep_ms(200)
    say(out, "waits", mutex_get(hits) == 0)
    for _, q := range quiet { _ = net.close(q) }
    say(out, "then answered", sp.join(late) == 200)
`+strings.Replace(stopQuickly, "WANT", "1", 1), "Serve, full")
}

// An answer that is being made when the server stops is still sent.
func TestServeFinishesWhatItBegan(t *testing.T) {
	t.Parallel()
	serveCase(t, "http.Serve(net, sp, lfd, r, stop)", `
    c := sp.run(func() i64 {
        a, ok := http.Get(net, "127.0.0.1", port, "/slow")
        if ok && a.Body == "late" { return 1 }
        return 0
    })
    _, _ = chan_recv(slow)
    chan_close(stop)
    say(out, "sent", sp.join(c) == 1)
    say(out, "served", sp.join(server) == 1)
    _ = net.close(lfd)
`, "Serve, busy")
}

func TestServeUntilStopsQuickly(t *testing.T) {
	t.Parallel()
	serveCase(t, "http.ServeUntil(net, lfd, r, stop)",
		"\n    say(out, \"answers\", ask(net, port) == 200)\n"+strings.Replace(stopQuickly, "WANT", "1", 1), "ServeUntil")
}
