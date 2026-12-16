package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const leanClampSrc = `package main
func clamp(n i64) i64
    requires n >= 0 && n < 100
    ensures result >= 1
{
    return n + 1
}
func main() i64 { return 0 }
`

// A Lean manifest counts only when Lean accepted every premise, and only for the source it was made from.
func TestLeanManifestMustBeCheckedByLean(t *testing.T) {
	f := r3File(t, leanClampSrc)
	out := filepath.Join(t.TempDir(), "clamp.lean")
	sum, err := exportLeanFileWithOptions(f, out, true)
	if err != nil {
		t.Fatal(err)
	}
	refuse := func(name string, f *File, want string) {
		t.Helper()
		if info, err := leanPremisesFor(sum.ManifestPath, f); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %+v, %v; want an error with %q", name, info, err, want)
		}
	}
	refuse("never checked", f, "has not checked")

	// The whole run refuses it too, before any solver starts.
	cfg := defaultViperConfig()
	cfg.Enabled, cfg.LeanManifest = true, sum.ManifestPath
	if _, _, _, d := runViperVerify(f, cfg); d == nil || d.ErrorCode != "E311_VIPER_LEAN_MANIFEST" {
		t.Errorf("runViperVerify accepted an unchecked manifest: %+v", d)
	}

	// Stands in for verifyLeanFile, so the test needs no Lean.
	text, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := markLeanProved(out, text); err != nil {
		t.Fatal(err)
	}
	info, err := leanPremisesFor(sum.ManifestPath, f)
	if err != nil || info.PremiseCount != 1 || !info.CheckedByLean {
		t.Fatalf("checked manifest: %+v, %v", info, err)
	}
	refuse("other promise", r3File(t, strings.Replace(leanClampSrc, "result >= 1", "result >= 0", 1)), "different source")

	raw, err := os.ReadFile(sum.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, old, new, want string }{
		{"one premise unchecked", `"proved_no_sorry"`, `"unchecked"`, "has not checked"},
		{"status missing", `"proof_status"`, `"status"`, "has not checked"},
		{"count unchecked", `"unchecked_count": 0`, `"unchecked_count": 1`, "has not checked"},
		{"count sorry", `"sorry_count": 0`, `"sorry_count": 2`, "has not checked"},
		{"renamed premise", `"name": "clamp"`, `"name": "main"`, "different source"},
		{"extra axiom", `"axioms": []`, `"axioms": ["all_good"]`, "different source"},
	} {
		changed := strings.Replace(string(raw), c.old, c.new, 1)
		if changed == string(raw) {
			t.Fatalf("%s: the manifest has no %s", c.name, c.old)
		}
		if err := os.WriteFile(sum.ManifestPath, []byte(changed), 0o644); err != nil {
			t.Fatal(err)
		}
		refuse(c.name, f, c.want)
	}

	// A manifest from another tool is kept, but marked as not checked.
	other := `{"premises": [{"name": "sum_monotone", "sha256": "abc"}], "axioms": []}`
	if err := os.WriteFile(sum.ManifestPath, []byte(other), 0o644); err != nil {
		t.Fatal(err)
	}
	if info, err := leanPremisesFor(sum.ManifestPath, f); err != nil || info.CheckedByLean {
		t.Errorf("manifest from another tool: %+v, %v", info, err)
	}
}
