package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dirEscapeFixture makes root/inside (the Dir root) and root/outside/secret_sub/secret.txt.
func dirEscapeFixture(t *testing.T) (inside, outside string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inside = filepath.Join(root, "inside")
	outside = filepath.Join(root, "outside")
	if err := os.MkdirAll(filepath.Join(outside, "secret_sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret_sub", "secret.txt"), []byte("TOPSECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	return inside, outside
}

// A Dir made by d.sub() before the folder exists must not later follow a symlink
// planted on the way (audit item 12): reads, writes and mkdir_all stay under d.
func TestDirSubMissingFolderNoSymlinkEscape(t *testing.T) {
	ops := map[string]string{
		"read":  `io.println("READ=" + s.read_str("secret.txt"))`,
		"write": `io.println("W=" + i64_to_str(s.write_str("pwn.txt", "x")))`,
		"mkdir": `io.println("M=" + i64_to_str(s.mkdir_all("made")))`,
		"list":  `io.println("L=" + i64_to_str(len(s.list())))`,
	}
	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			inside, outside := dirEscapeFixture(t)
			src := fmt.Sprintf(`package main
func main(os OS) i64 {
    io := os.io()
    ex := os.exec()
    d := os.dir(%q)
    s := d.sub("deferred/secret_sub")
    var a []str = make([]str, 0)
    a = append(a, "-s")
    a = append(a, %q)
    a = append(a, %q)
    _ = ex.run_capture("/bin/ln", a)
    %s
    return 0
}
`, inside, outside, filepath.Join(inside, "deferred"), op)
			out, errOut, _ := buildRunHere(t, src)
			if strings.Contains(out, "TOPSECRET") {
				t.Fatalf("Dir escape: read a file outside the root: %q", out)
			}
			for _, p := range []string{"pwn.txt", "made"} {
				if _, err := os.Lstat(filepath.Join(outside, "secret_sub", p)); err == nil {
					t.Fatalf("Dir escape: created %s outside the root (stdout=%q stderr=%q)", p, out, errOut)
				}
			}
			if !strings.Contains(errOut, "symlink escapes Dir root") {
				t.Fatalf("want a symlink trap, got stdout=%q stderr=%q", out, errOut)
			}
		})
	}
}

// d.sub() on a folder that does not exist yet starts working once the folder is made,
// also inside the sandbox where there is no path-based fallback.
func TestDirSubMissingFolderUsableAfterCreate(t *testing.T) {
	src := `package main
func main(os OS) i64 {
    io := os.io()
    d := os.dir(".")
    s := d.sub("later/inner")
    t := s.sub("deep/er")
    io.println("before=" + i64_to_str(s.write_str("f.txt", "x")))
    assert(d.mkdir_all("later/inner") == 0)
    assert(s.write_str("f.txt", "ok-s") == 0)
    assert(t.mkdir_all(".") == 0)
    assert(t.write_str("g.txt", "ok-t") == 0)
    io.println(d.read_str("later/inner/f.txt") + "," + d.read_str("later/inner/deep/er/g.txt"))
    return 0
}
`
	root := t.TempDir()
	p := defaultSandboxPolicy()
	if err := p.applyAllowCaps("io,dir-rw"); err != nil {
		t.Fatal(err)
	}
	p.DirRoot = root
	res := runSandboxSnippet(t, src, p)
	if !res.OK || res.Leaks != 0 || !strings.Contains(res.Stdout, "before=-1") || !strings.Contains(res.Stdout, "ok-s,ok-t") {
		t.Fatalf("sandboxed lazy d.sub: %+v", res)
	}
	got, err := os.ReadFile(filepath.Join(root, "later", "inner", "deep", "er", "g.txt"))
	if err != nil || string(got) != "ok-t" {
		t.Fatalf("file not under the Dir root: %q %v", got, err)
	}
}
