package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Adding an import must not silently replace another package's type.
func TestTypeNameClashRefused(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, src string) string {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("aa/aa.ao", "package aa\n\ntype Limits struct {\n\thi i64\n}\n\nfunc one() i64 {\n\treturn 1\n}\n")
	write("bb/bb.ao", "package bb\n\ntype Limits struct {\n\tlo i64\n\thi i64\n}\n\nfunc two() i64 {\n\treturn 2\n}\n")
	m := write("main.ao", "package main\n\nimport \"./aa\"\nimport \"./bb\"\n\nfunc main() i64 {\n\treturn aa.one() + bb.two()\n}\n")
	certs, cleanup, d, err := autoProveDeps(m, nil)
	if err != nil || d != nil {
		t.Fatalf("certs: %v %v", err, d)
	}
	defer cleanup()
	_, d, err = loadUnit(m, certs)
	if err != nil {
		t.Fatal(err)
	}
	if d == nil || d.ErrorCode != "E312_TYPE_NAME_CLASH" {
		t.Fatalf("got %v, want E312_TYPE_NAME_CLASH", d)
	}
}
