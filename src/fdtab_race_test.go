package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// buildRunFdRace builds src (with ROOT replaced by a temp dir holding scratch/ and
// victim/secret.txt; setup may add more) and returns the program's output and the dir.
func buildRunFdRace(t *testing.T, name, src string, setup ...func(td string)) (string, string) {
	t.Helper()
	td := t.TempDir()
	for _, d := range []string{"scratch", "victim"} {
		if err := os.MkdirAll(filepath.Join(td, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(td, "scratch", "s.txt"), []byte("scratch-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(td, "victim", "secret.txt"), []byte("TOPSECRET-VICTIM"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, f := range setup {
		if f != nil {
			f(td)
		}
	}
	src = strings.ReplaceAll(src, "ROOT", td)
	aoPath := filepath.Join(td, name+".ao")
	binPath := filepath.Join(td, name+"_bin")
	if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(aoPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit(%s): err=%v diag=%+v", name, err, diag)
	}
	if cd := checkFileEx(u.File, false); cd != nil {
		t.Fatalf("checkFile(%s): %+v", name, cd)
	}
	if err := buildNative(u.File, binPath, nil); err != nil {
		t.Fatalf("buildNative(%s): %v", name, err)
	}
	out, _ := exec.Command(binPath).CombinedOutput()
	return string(out), td
}

// A handle closed by one thread while another is inside fd_read/read_bytes must never
// let the in-flight call reach a file opened afterwards through another Dir.
func TestCapFdTableCloseRaceNoHijack(t *testing.T) {
	cases := map[string]string{
		"dir_to_dir": `package main
func main(o OS) i64 {
    io := o.io()
    clk := o.clock()
    sp := o.spawn()
    scratch := o.dir("ROOT/scratch")
    victim := o.dir("ROOT/victim")
    h := scratch.open("s.txt", 0)
    tid := sp.run(func() i64 {
        got := scratch.fd_read(h, 300000000)
        _ = io.println("GOT=" + bytes_to_str(got))
        return 0
    })
    _ = clk.sleep_ms(20)
    _ = scratch.fd_close(h)
    v := victim.open("secret.txt", 0)
    _ = sp.join(tid)
    _ = victim.fd_close(v)
    return 0
}
`,
		"net_to_dir": `package main
func main(o OS) i64 {
    io := o.io()
    clk := o.clock()
    sp := o.spawn()
    n := o.net()
    victim := o.dir("ROOT/victim")
    scratch := o.dir("ROOT/scratch")
    h0 := scratch.open("s.txt", 0)
    ln := n.listen(0)
    cli := n.connect("127.0.0.1", n.port(ln))
    acc := n.accept_timeout(ln, 2000)
    _ = n.write(cli, "net-data")
    tid := sp.run(func() i64 {
        got := n.read_bytes(acc, 300000000)
        _ = io.println("GOT=" + bytes_to_str(got))
        return 0
    })
    _ = clk.sleep_ms(20)
    _ = scratch.fd_close(h0)
    _ = n.close(acc)
    v := victim.open("secret.txt", 0)
    _ = sp.join(tid)
    _ = victim.fd_close(v)
    _ = n.close(cli)
    _ = n.close(ln)
    return 0
}
`,
		// Net.read loops over read(); a close while it blocks must not retarget later reads.
		"net_read_loop": `package main
func main(o OS) i64 {
    io := o.io()
    clk := o.clock()
    sp := o.spawn()
    n := o.net()
    victim := o.dir("ROOT/victim")
    scratch := o.dir("ROOT/scratch")
    h0 := scratch.open("s.txt", 0)
    ln := n.listen(0)
    cli := n.connect("127.0.0.1", n.port(ln))
    acc := n.accept_timeout(ln, 2000)
    _ = n.write(cli, "GET /")
    tid := sp.run(func() i64 {
        got := n.read(acc, 4096)
        _ = io.println("GOT=" + got)
        return 0
    })
    _ = clk.sleep_ms(50)
    _ = scratch.fd_close(h0)
    _ = n.close(acc)
    v := victim.open("secret.txt", 0)
    _ = n.write(cli, " x")
    _ = sp.join(tid)
    _ = victim.fd_close(v)
    _ = n.close(cli)
    _ = n.close(ln)
    return 0
}
`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			out, _ := buildRunFdRace(t, name, src)
			t.Logf("%s: %s", name, out)
			if strings.Contains(out, "TOPSECRET") {
				t.Fatalf("in-flight read on a closed handle disclosed a file of another Dir:\n%s", out)
			}
		})
	}
}

// Handles left open on a Dir are closed when the Dir is dropped, so the table does not fill.
func TestCapDirDropReclaimsFdSlots(t *testing.T) {
	out, _ := buildRunFdRace(t, "dir_drop", `package main
func leak(d Dir) i64 {
    s := d.sub("scratch")
    return s.open("s.txt", 0)
}
func main(o OS) i64 {
    io := o.io()
    d := o.dir("ROOT")
    var i i64 = 0
    for i < 1500 {
        if leak(d) < 0 {
            _ = io.println("TABLE FULL at " + i64_to_str(i))
            return 1
        }
        i = i + 1
    }
    _ = io.println("OK")
    return 0
}
`)
	if !strings.Contains(out, "OK") {
		t.Fatalf("Dir drop did not reclaim its fd slots:\n%s", out)
	}
}

// Ports outside 0..65535 are refused instead of wrapping onto another port.
func TestCapNetListenPortBounds(t *testing.T) {
	out, _ := buildRunFdRace(t, "port_bounds", `package main
func main(o OS) i64 {
    io := o.io()
    n := o.net()
    _ = io.println("L=" + i64_to_str(n.listen(65536)) + "," + i64_to_str(n.listen(-1)) + "," + i64_to_str(n.listen(4294967296)))
    _ = io.println("U=" + i64_to_str(n.udp_bind(65536)) + "," + i64_to_str(n.udp_bind(-5)))
    return 0
}
`)
	if !strings.Contains(out, "L=-1,-1,-1") || !strings.Contains(out, "U=-1,-1") {
		t.Fatalf("out-of-range ports must be refused:\n%s", out)
	}
}

// Concurrent write_atomic calls on one file each use their own temp file, so every
// call succeeds and the result is one whole payload, never a mix.
func TestCapDirWriteAtomicConcurrent(t *testing.T) {
	out, _ := buildRunFdRace(t, "write_atomic", `package main
func fill(c str) str {
    var s str = c
    var i i64 = 0
    for i < 20 {
        s = s + s
        i = i + 1
    }
    return s
}
func writer(d Dir, c str) i64 {
    data := str_to_bytes(fill(c))
    var bad i64 = 0
    var i i64 = 0
    for i < 30 {
        if d.write_atomic("f.bin", data) != 0 {
            bad = bad + 1
        }
        i = i + 1
    }
    return bad
}
func main(o OS) i64 {
    io := o.io()
    sp := o.spawn()
    d := o.dir("ROOT/scratch")
    ta := sp.run(func() i64 { return writer(d, "A") })
    tb := sp.run(func() i64 { return writer(d, "B") })
    bad := sp.join(ta) + sp.join(tb)
    got := d.read_str("f.bin")
    if got != fill("A") && got != fill("B") {
        _ = io.println("MIXED")
    }
    _ = io.println("BAD=" + i64_to_str(bad))
    return 0
}
`)
	if strings.Contains(out, "MIXED") || !strings.Contains(out, "BAD=0") {
		t.Fatalf("concurrent write_atomic shared a temp file:\n%s", out)
	}
}

// Closing a listener wakes a thread waiting in accept_timeout instead of leaving it to time out.
func TestCapNetCloseWakesAccept(t *testing.T) {
	start := time.Now()
	out, _ := buildRunFdRace(t, "close_wakes_accept", `package main
func main(o OS) i64 {
    io := o.io()
    clk := o.clock()
    sp := o.spawn()
    n := o.net()
    ln := n.listen(0)
    tid := sp.run(func() i64 {
        _ = io.println("ACCEPT=" + i64_to_str(n.accept_timeout(ln, 20000)))
        return 0
    })
    _ = clk.sleep_ms(100)
    _ = n.close(ln)
    _ = sp.join(tid)
    return 0
}
`)
	if !strings.Contains(out, "ACCEPT=-1") || time.Since(start) > 15*time.Second {
		t.Fatalf("close did not wake accept_timeout (%v):\n%s", time.Since(start), out)
	}
}
