package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hideLean(t *testing.T) {
	t.Helper()
	empty := t.TempDir()
	t.Setenv("AION_LEAN", "")
	t.Setenv("AION_SOLVER_DIR", empty)
	t.Setenv("HOME", empty)
	t.Setenv("PATH", empty)
	if bin, _ := findLeanBinary(""); bin != "" {
		t.Skipf("cannot hide Lean at %s", bin)
	}
}

func forgedLeanManifest(t *testing.T, src string) (*File, string) {
	t.Helper()
	f := r3File(t, src)
	out := filepath.Join(t.TempDir(), "m.lean")
	sum, err := exportLeanFileWithOptions(f, out, true)
	if err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := markLeanProved(out, text); err != nil {
		t.Fatal(err)
	}
	return f, sum.ManifestPath
}

func TestB3LeanManifestCannotAttestItself(t *testing.T) {
	f, man := forgedLeanManifest(t, leanClampSrc)

	t.Run("no lean installed", func(t *testing.T) {
		hideLean(t)
		info, err := leanPremisesFor(man, f)
		if err != nil || info.CheckedByLean {
			t.Fatalf("forged manifest without Lean: %+v, %v; want CheckedByLean=false", info, err)
		}
	})

	// A "lean" that answers --version but rejects every file.
	t.Run("lean rejects", func(t *testing.T) {
		hideLean(t)
		fake := filepath.Join(t.TempDir(), "lean")
		script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'Lean (version 4.0.0)'; exit 0; fi\necho 'error: rejected'; exit 1\n"
		if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AION_LEAN", fake)
		if info, err := leanPremisesFor(man, f); err == nil || info != nil {
			t.Fatalf("manifest Lean rejects: %+v, %v; want an error", info, err)
		}
	})

	// The Lean file on disk is irrelevant: the run checks the text regenerated from the source.
	t.Run("disk file swapped", func(t *testing.T) {
		hideLean(t)
		var doc leanManifest
		raw, _ := os.ReadFile(man)
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(doc.LeanFile, []byte("theorem t : True := trivial\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		seen := filepath.Join(t.TempDir(), "seen.lean")
		fake := filepath.Join(t.TempDir(), "lean")
		script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'Lean (version 4.0.0)'; exit 0; fi\n/bin/cp \"$1\" " + seen + "\nexit 1\n"
		if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AION_LEAN", fake)
		_, _ = leanPremisesFor(man, f)
		got, err := os.ReadFile(seen)
		if err != nil || !strings.Contains(string(got), "theorem") || strings.Contains(string(got), "theorem t : True") {
			t.Fatalf("Lean was shown %q (%v); want the regenerated export", got, err)
		}
	})
}

func TestB3LeanManifestFalsePromiseRealLean(t *testing.T) {
	if bin, _ := findLeanBinary(""); bin == "" {
		t.Skip("Lean 4 not installed")
	}
	f, man := forgedLeanManifest(t, leanClampSrc)
	if info, err := leanPremisesFor(man, f); err != nil || !info.CheckedByLean {
		t.Fatalf("true promise: %+v, %v", info, err)
	}
	src := strings.Replace(leanClampSrc, "ensures result >= 1", "ensures result >= 1 && result < 100", 1)
	f2, man2 := forgedLeanManifest(t, src)
	info, err := leanPremisesFor(man2, f2)
	if err != nil {
		t.Logf("refused: %v", err)
	}
	if err == nil && info.CheckedByLean {
		var doc leanManifest
		raw, _ := os.ReadFile(man2)
		_ = json.Unmarshal(raw, &doc)
		t.Fatalf("manifest %+v counted as checked", doc)
	}
}

func TestB3CertHashIgnoresLeanManifestPath(t *testing.T) {
	mk := func(path string, checked bool) string {
		pi := &ProverInfo{Viper: &ViperInfo{Lean: &ViperLeanInfo{ManifestPath: path, PremiseCount: 1, CheckedByLean: checked}}}
		return buildCertFull("sha256:00", "p", nil, nil, nil, pi).CertHash
	}
	if a, b := mk("/home/a/x.lean-manifest.json", true), mk("/tmp/b/y.json", true); a != b {
		t.Errorf("CertHash depends on the manifest path: %s vs %s", a, b)
	}
	if a, b := mk("/x", true), mk("/x", false); a == b {
		t.Errorf("CertHash ignores checked_by_lean")
	}
}
