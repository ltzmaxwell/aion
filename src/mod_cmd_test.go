package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionAndModInitVerify(t *testing.T) {
	if rc := runVersionCLI([]string{"--json"}); rc != 0 {
		t.Fatalf("runVersionCLI(--json) returned %d", rc)
	}
	if rc := runVersionCLI(nil); rc != 0 {
		t.Fatalf("runVersionCLI() returned %d", rc)
	}

	dir := t.TempDir()
	if rc := runModInit("example.com/demo", dir); rc != 0 {
		t.Fatalf("runModInit failed: %d", rc)
	}
	// Second init in same dir must fail
	if rc := runModInit("example.com/demo", dir); rc == 0 {
		t.Fatalf("expected second runModInit to fail")
	}
	mod, ok := findAionMod(dir)
	if !ok {
		t.Fatalf("findAionMod did not find created aion.mod")
	}
	if mod.Module != "example.com/demo" || !mod.StrictCaps || !mod.AutoCerts {
		t.Fatalf("unexpected parsed AionMod: %+v", mod)
	}

	// Create a local dependency package + main.ao importing it
	depDir := filepath.Join(dir, "mathlib")
	if err := os.MkdirAll(depDir, 0o755); err != nil {
		t.Fatal(err)
	}
	depSrc := `package mathlib

func add_pos(a i64, b i64) i64
    requires a >= 0 && a <= 1000 && b >= 0 && b <= 1000
    ensures result == a + b && result >= 0
{
    return a + b
}
`
	if err := os.WriteFile(filepath.Join(depDir, "mathlib.ao"), []byte(depSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	mainSrc := `package main

import "./mathlib"

func main(o OS) i64 {
    out := o.io()
    _ = out.println(i64_to_str(mathlib.add_pos(20, 22)))
    return 0
}
`
	mainPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Verify graph + mod verify succeed
	if rc := printModGraph(mainPath); rc != 0 {
		t.Fatalf("printModGraph failed: %d", rc)
	}
	if rc := runModVerify(mainPath); rc != 0 {
		t.Fatalf("runModVerify failed: %d", rc)
	}

	// Populate cert cache via autoProveDepsWithCache, then tamper cached cert -> mod verify MUST fail!
	cacheDir := filepath.Join(dir, ".aion", "certs")
	_, clean, d, err := autoProveDepsWithCache(mainPath, nil, cacheDir)
	if err != nil || d != nil {
		t.Fatalf("autoProveDepsWithCache: err=%v diag=%+v", err, d)
	}
	clean()

	if rc := runModVerify(mainPath); rc != 0 {
		t.Fatalf("runModVerify with valid cache failed: %d", rc)
	}

	certs, _ := filepath.Glob(filepath.Join(cacheDir, "*.cert.json"))
	if len(certs) == 0 {
		t.Fatalf("expected cached cert under %s", cacheDir)
	}
	raw, _ := os.ReadFile(certs[0])
	tampered := strings.Replace(string(raw), `"proven"`, `"forged"`, 1)
	if err := os.WriteFile(certs[0], []byte(tampered), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc := runModVerify(mainPath); rc == 0 {
		t.Fatalf("expected runModVerify to reject tampered cached cert")
	}
}
