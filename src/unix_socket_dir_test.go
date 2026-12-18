package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Unix sockets need a writable Dir: names resolve inside it, symlinks are not followed,
// and only a socket file is ever replaced.
func TestCapNetUnixSocketsStayInDir(t *testing.T) {
	out, td := buildRunFdRace(t, "unix_dir", `package main
func main(o OS) i64 {
    io := o.io()
    n := o.net()
    d := o.dir("ROOT/scratch")
    _ = d.write_str("reg.txt", "keep-me")
    _ = io.println("REG=" + i64_to_str(n.unix_listen(d, "reg.txt")))
    _ = io.println("LINK=" + i64_to_str(n.unix_listen(d, "link")) + "," + i64_to_str(n.unix_connect(d, "link")))
    _ = io.println("MISSING=" + i64_to_str(n.unix_connect(d, "nope.sock")))
    ln := n.unix_listen(d, "srv.sock")
    cli := n.unix_connect(d, "srv.sock")
    acc := n.accept_timeout(ln, 2000)
    _ = n.write(cli, "ping-unix")
    _ = io.println("ECHO=" + bytes_to_str(n.read_bytes(acc, 64)))
    _ = n.close(acc)
    _ = n.close(cli)
    _ = n.close(ln)
    ln2 := n.unix_listen(d, "srv.sock")
    _ = io.println("RELISTEN=" + i64_to_str(ln2))
    _ = n.close(ln2)
    return 0
}
`, func(td string) {
		if err := os.Symlink(filepath.Join(td, "victim", "secret.txt"), filepath.Join(td, "scratch", "link")); err != nil {
			t.Fatal(err)
		}
	})
	for _, want := range []string{"REG=-1", "LINK=-1,-1", "MISSING=-1", "ECHO=ping-unix"} {
		if !strings.Contains(out, want) {
			t.Fatalf("want %q in output:\n%s", want, out)
		}
	}
	if strings.Contains(out, "RELISTEN=-1") || !strings.Contains(out, "RELISTEN=") {
		t.Fatalf("a stale socket must be replaced by a new listener:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(td, "scratch", "reg.txt")); string(b) != "keep-me" {
		t.Fatalf("unix_listen removed a regular file: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(td, "victim", "secret.txt")); string(b) != "TOPSECRET-VICTIM" {
		t.Fatalf("unix_listen followed a symlink out of the Dir: %q", b)
	}

	for name, path := range map[string]string{"dotdot": "../victim/secret.txt", "absolute": "ROOT/victim/secret.txt"} {
		out, td := buildRunFdRace(t, "unix_"+name, `package main
func main(o OS) i64 {
    n := o.net()
    d := o.dir("ROOT/scratch")
    _ = n.unix_listen(d, "`+path+`")
    return 0
}
`, nil)
		if !strings.Contains(out, "capability violation") {
			t.Fatalf("%s: unix_listen outside the Dir must trap:\n%s", name, out)
		}
		if b, _ := os.ReadFile(filepath.Join(td, "victim", "secret.txt")); string(b) != "TOPSECRET-VICTIM" {
			t.Fatalf("%s: file outside the Dir was replaced: %q", name, b)
		}
	}
}
