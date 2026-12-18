package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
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

func TestB3KeygenNeverOverwritesOrFollows(t *testing.T) {
	dir := t.TempDir()
	prefix := filepath.Join(dir, "k")
	privPath, pubPath, pubHex, err := generateCertKeypair(prefix)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(privPath); st.Mode().Perm() != 0o600 {
		t.Errorf("private key mode %v, want 0600", st.Mode().Perm())
	}
	before, _ := os.ReadFile(privPath)
	if _, _, _, err := generateCertKeypair(prefix); err == nil {
		t.Fatal("second keygen overwrote the keypair")
	}
	if after, _ := os.ReadFile(privPath); !bytes.Equal(before, after) {
		t.Fatal("private key changed")
	}
	if got, _ := os.ReadFile(pubPath); strings.TrimSpace(string(got)) != pubHex {
		t.Fatal("public key changed")
	}

	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, link, target string }{
		{"key symlink", "s1.key", victim},
		{"dangling key symlink", "s2.key", filepath.Join(dir, "created-through-link")},
		{"pub symlink only", "s3.pub", victim},
	} {
		if err := os.Symlink(c.target, filepath.Join(dir, c.link)); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, strings.TrimSuffix(strings.TrimSuffix(c.link, ".key"), ".pub"))
		if _, _, _, err := generateCertKeypair(p); err == nil {
			t.Errorf("%s: keygen wrote through a symlink", c.name)
		}
		if _, err := os.Lstat(p + ".key"); c.link == "s3.pub" && err == nil {
			t.Errorf("%s: left a private key behind", c.name)
		}
	}
	if got, _ := os.ReadFile(victim); string(got) != "keep" {
		t.Errorf("symlink target changed to %q", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, "created-through-link")); err == nil {
		t.Error("dangling symlink target was created")
	}
}

func TestB3PrivateKeyHalvesMustMatch(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(nil)
	if _, err := loadEd25519PrivateKey(hex.EncodeToString(priv)); err != nil {
		t.Fatalf("good 64-byte key: %v", err)
	}
	if _, err := loadEd25519PrivateKey(hex.EncodeToString(priv.Seed())); err != nil {
		t.Fatalf("seed: %v", err)
	}
	otherPub, _, _ := ed25519.GenerateKey(nil)
	bad := append(append([]byte{}, priv.Seed()...), otherPub...)
	if _, err := loadEd25519PrivateKey(hex.EncodeToString(bad)); err == nil {
		t.Fatal("accepted a 64-byte key whose public half is not its seed's")
	}
	flip := append([]byte{}, priv...)
	flip[63] ^= 1
	p := filepath.Join(t.TempDir(), "flip.key")
	_ = os.WriteFile(p, []byte(hex.EncodeToString(flip)), 0o600)
	if _, err := loadEd25519PrivateKey(p); err == nil {
		t.Fatal("accepted a key file with one public-half bit flipped")
	}
}

func TestB3EmitCertDoesNotFollowSymlink(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.ao"), []byte(leanClampSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "a.cert.json")); err != nil {
		t.Fatal(err)
	}
	if _, e, code := runAionc(t, dir, "check", "--emit-cert", "a.cert.json", "a.ao"); code != 0 {
		t.Fatalf("check --emit-cert: %d %s", code, e)
	}
	if got, _ := os.ReadFile(victim); string(got) != "keep" {
		t.Fatalf("emit-cert wrote through the symlink: %q", got)
	}
	var c Cert
	raw, _ := os.ReadFile(filepath.Join(dir, "a.cert.json"))
	if err := json.Unmarshal(raw, &c); err != nil || c.CertHash == "" {
		t.Fatalf("emitted cert: %v %s", err, raw)
	}
	if st, _ := os.Lstat(filepath.Join(dir, "a.cert.json")); st.Mode()&os.ModeSymlink != 0 {
		t.Fatal("cert path is still a symlink")
	}
}

func TestB3MinObligationsCountsVerifiedCert(t *testing.T) {
	f := r3File(t, leanClampSrc)
	u := &Unit{File: f, FileHash: "sha256:" + strings.Repeat("0", 64)}
	obs, _ := proveFile(f)
	p := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(p, makeCertWithTier2(u, obs, nil, nil), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := verifyCertSnapshot(u, obs, p, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Obligations) != len(obs) || len(obs) == 0 {
		t.Fatalf("verified cert has %d obligations, want %d", len(c.Obligations), len(obs))
	}
	raw, _ := os.ReadFile(p)
	tampered := bytes.Replace(raw, []byte(`"status": "proven"`), []byte(`"status": "unknown"`), 1)
	_ = os.WriteFile(p, tampered, 0o644)
	if _, err := verifyCertSnapshot(u, obs, p, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{}); err == nil {
		t.Fatal("tampered cert verified")
	}
}

func TestB3MinObligationsSingleRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.ao"), []byte(leanClampSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, e, code := runAionc(t, dir, "check", "--emit-cert", "real.json", "a.ao"); code != 0 {
		t.Fatalf("check --emit-cert: %d %s", code, e)
	}
	real, _ := os.ReadFile(filepath.Join(dir, "real.json"))
	ob := `{"fn":"x","kind":"ensures","status":"proven"}`
	fake := []byte(`{"obligations":[` + strings.TrimSuffix(strings.Repeat(ob+",", 50), ",") + `]}`)
	fifo := filepath.Join(dir, "c.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan struct{})
	go func() {
		for i, data := range [][]byte{real, fake} {
			if i > 0 {
				time.Sleep(300 * time.Millisecond) // let the first reader see EOF
			}
			for {
				fh, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
				if err == nil {
					_, _ = fh.Write(data)
					_ = fh.Close()
					break
				}
				select {
				case <-done:
					return
				case <-time.After(20 * time.Millisecond):
				}
			}
		}
	}()
	_, e, code := runAionc(t, dir, "verify-cert", "--min-obligations", "50", "a.ao", "c.json")
	close(done)
	if code == 0 || !strings.Contains(e, "E308_CERT_VACUOUS") {
		t.Fatalf("verify-cert counted unverified bytes: exit %d, %s", code, e)
	}
}
