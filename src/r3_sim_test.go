package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const simHead = "package main\n\nfunc main(os OS) i64 {\n\tio := os.io()\n"

func simOut(t *testing.T, src string, args ...string) string {
	t.Helper()
	dir := writeTree(t, map[string]string{"p.ao": src})
	out, errOut, code := runAionc(t, dir, append([]string{"sim"}, append(args, "p.ao")...)...)
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	return out[strings.Index(out, "\n")+1:]
}

// The simulated directory must answer like the real one: the same program prints the same text.
func TestSimDirMatchesRealRun(t *testing.T) {
	src := simHead + `	d := os.dir("data")
	_ = d.mkdir_all("sub")
	_ = d.write_str("a", "hello")
	io.println(i64_to_str(d.rename("a", "a-much-longer-name.txt")) + i64_to_str(d.exists("a")) + i64_to_str(d.exists("a-much-longer-name.txt")))
	io.println(d.read_str("a-much-longer-name.txt"))
	io.println(i64_to_str(d.rename("a-much-longer-name.txt", "b")) + d.read_str("b"))
	_ = d.write_str("c", "other")
	io.println(i64_to_str(d.rename("b", "c")) + d.read_str("c") + i64_to_str(d.exists("b")))
	io.println(i64_to_str(d.rename("c", "c")) + d.read_str("c"))
	io.println(i64_to_str(d.rename("c", "sub/deeper-name")) + d.read_str("sub/deeper-name"))
	io.println(i64_to_str(d.remove("sub/deeper-name")) + i64_to_str(d.exists("sub/deeper-name")))
	return 0
}
`
	dir := writeTree(t, map[string]string{"p.ao": src, "data/.keep": ""})
	real, errOut, code := runAionc(t, dir, "run", "p.ao")
	if code != 0 {
		t.Fatalf("run: %d %s", code, errOut)
	}
	if got := simOut(t, src); got != real {
		t.Errorf("sim differs\nreal:\n%s\nsim:\n%s", real, got)
	}
}

func simTCP(writer, reader string) string {
	return simHead + `	net := os.net()
	sp := os.spawn()
	lfd := net.listen(0)
	port := net.port(lfd)
	srv := sp.run(func() i64 {
		c := net.accept_timeout(lfd, 5000)
` + writer + `
		_ = net.close(c)
		return 0
	})
	fd := net.connect("127.0.0.1", port)
` + reader + `
	_ = net.close(fd)
	_ = sp.join(srv)
	_ = net.close(lfd)
	return 0
}
`
}

const simReadAll = `	var got str = ""
	var more bool = true
	for more {
		s := net.read(fd, %d)
		if len(s) == 0 { more = false } else { got = got + s }
	}
	io.println(got)`

// Without a requested fault a connection delivers every byte, once and in order.
func TestSimConnectionKeepsBytes(t *testing.T) {
	count := `		var i i64 = 0
		for i < %d {
			_ = net.write(c, i64_to_str(i) + ",")
			i++
		}`
	numbers := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "%d,", i)
		}
		return b.String() + "\n"
	}
	// 6000 writes with no reader in between is more than any fixed queue held.
	for _, n := range []int{8, 300, 6000} {
		src := simTCP(fmt.Sprintf(count, n), "\tclk := os.clock()\n\t_ = clk.sleep_ms(400)\n"+fmt.Sprintf(simReadAll, 100))
		for _, seed := range []string{"1", "7"} {
			if got := simOut(t, src, "--seed", seed, "--delay-ms", "1..40"); got != numbers(n) {
				t.Errorf("%d writes, seed %s: got %.200q", n, seed, got)
			}
		}
	}
	if got := simOut(t, simTCP(`		_ = net.write(c, "hello world")`, "\ta := net.read(fd, 5)\n\tb := net.read(fd, 100)\n\tio.println(\"[\" + a + \"][\" + b + \"]\")")); got != "[hello][ world]\n" {
		t.Errorf("a short read lost bytes: %q", got)
	}
	if got := simOut(t, simTCP(`		_ = net.write(c, "hello world")`, fmt.Sprintf(simReadAll, 1))); got != "hello world\n" {
		t.Errorf("one byte at a time: %q", got)
	}
}

func TestSimRefusesBadOptions(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"p.ao":       simHead + "\tio.println(\"ran\")\n\treturn 0\n}\n",
		"words.json": "not a fault file",
		"list.json":  `{"events":[{"seq":1,"tick":7}]}`,
		"ok.json":    `{"seqs":[0, 3], "events":[{"seq":0,"tick":1021,"target":"port:20000"}]}`,
	})
	bad := []struct {
		args []string
		want string
	}{
		{[]string{"p.ao", "--drop-bp", "100"}, "unknown option \"--drop-bp\""},
		{[]string{"--sed=1", "p.ao"}, "unknown option \"--sed=1\""},
		{[]string{"p.ao", "extra.ao"}, "unexpected argument \"extra.ao\""},
		{[]string{"p.ao", "--seed"}, "\"--seed\" needs a value"},
		{[]string{"p.ao", "--fault-file"}, "\"--fault-file\" needs a value"},
		{[]string{"p.ao", "--fault-file", "missing.json"}, "missing.json"},
		{[]string{"p.ao", "--fault-file", "words.json"}, "words.json"},
		{[]string{"p.ao", "--fault-file", "list.json"}, "seqs"},
	}
	for _, tc := range bad {
		out, errOut, code := runAionc(t, dir, append([]string{"sim"}, tc.args...)...)
		if code != 2 || !strings.Contains(errOut, tc.want) || strings.Contains(out, "PASS") {
			t.Errorf("sim %v: exit %d, want 2 with %q\n%s%s", tc.args, code, tc.want, out, errOut)
		}
	}
	if out, errOut, code := runAionc(t, dir, "sim", "--fault-file", "ok.json", "p.ao", "--", "--any", "thing"); code != 0 {
		t.Errorf("good options: exit %d\n%s%s", code, out, errOut)
	}
}

// A fault file asks for the listed faults only: ticks and port numbers in it are not fault numbers.
func TestSimFaultFileIsExact(t *testing.T) {
	src := simTCP(`		var i i64 = 0
		for i < 40 {
			_ = net.write(c, i64_to_str(i) + ",")
			i++
		}`, fmt.Sprintf(simReadAll, 100))
	dir := writeTree(t, map[string]string{"p.ao": src,
		"f.json": `{"seqs":[2], "events":[{"seq":2,"tick":5,"kind":"packet_drop","target":"port:9"}]}`})
	out, errOut, code := runAionc(t, dir, "sim", "--drop-bps", "10000", "--fault-file", "f.json", "p.ao")
	if code != 0 || !strings.Contains(out, "\n0,1,3,4,5,6,7,8,9,10,") {
		t.Errorf("exit %d: only write number 2 may be lost\n%s%s", code, out, errOut)
	}
}

func TestSimReportsUnwritableShrinkFile(t *testing.T) {
	dir := writeTree(t, map[string]string{"p.ao": simHead + "\t_ = io\n\treturn 3\n}\n"})
	bad := filepath.Join(dir, "no", "such", "dir.json")
	_, errOut, code := runAionc(t, dir, "sim", "--shrink", "--shrink-out", bad, "p.ao")
	if _, err := os.Stat(bad); err == nil || code == 0 || !strings.Contains(errOut, "dir.json") {
		t.Errorf("exit %d, want a message about the file that could not be written\n%s", code, errOut)
	}
}
