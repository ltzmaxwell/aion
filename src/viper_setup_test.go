package main

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestViperSetupAdoptiumURLAndTarGzSafeExtract(t *testing.T) {
	u1, err := adoptiumJREURL("darwin", "arm64")
	if err != nil || !strings.Contains(u1, "/mac/aarch64/jre/") {
		t.Fatalf("unexpected darwin/arm64 URL: %q err=%v", u1, err)
	}
	u2, err := adoptiumJREURL("linux", "amd64")
	if err != nil || !strings.Contains(u2, "/linux/x64/jre/") {
		t.Fatalf("unexpected linux/amd64 URL: %q err=%v", u2, err)
	}
	if _, err := adoptiumJREURL("windows", "amd64"); err == nil {
		t.Fatalf("expected error on unsupported auto-JRE OS")
	}

	// Build a tiny valid tar.gz and verify strip-1 extraction works cleanly
	tmp := t.TempDir()
	goodTgz := filepath.Join(tmp, "good.tar.gz")
	writeTestTarGz(t, goodTgz, map[string]string{
		"jdk-21/bin/java": "#!/bin/sh\necho ok\n",
		"jdk-21/release":  "JAVA_VERSION=\"21\"\n",
	})
	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := extractTarGzStrip1(goodTgz, outDir); err != nil {
		t.Fatalf("extractTarGzStrip1(good): %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "bin", "java")); err != nil {
		t.Fatalf("expected extracted bin/java: %v", err)
	}

	// Path-traversal archive MUST be rejected!
	evilTgz := filepath.Join(tmp, "evil.tar.gz")
	writeTestTarGz(t, evilTgz, map[string]string{
		"jdk-21/../../pwned.txt": "bad",
	})
	if err := extractTarGzStrip1(evilTgz, outDir); err == nil {
		t.Fatalf("expected path-traversal tar.gz to be rejected")
	}
}

func writeTestTarGz(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	defer gw.Close()
	tw := tar.NewWriter(gw)
	defer tw.Close()
	for name, body := range files {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(body)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestViperSolverSeatbeltProfileIsolation(t *testing.T) {
	tmp := t.TempDir()
	fakeJava := filepath.Join(tmp, "jre", "bin", "java")
	fakeJar := filepath.Join(tmp, "solver", "viperserver.jar")
	fakeZ3 := filepath.Join(tmp, "z3", "z3")
	scratch := filepath.Join(tmp, "scratch")
	for _, p := range []string{fakeJava, fakeJar, fakeZ3} {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("x"), 0o755)
	}
	_ = os.MkdirAll(scratch, 0o755)

	// 1. One-shot profile (allowLoopbackPort=0): ZERO network rules allowed!
	sbNoNet, err := buildViperSolverSeatbeltProfile(fakeJava, fakeJar, fakeZ3, scratch, 0)
	if err != nil {
		t.Fatalf("buildViperSolverSeatbeltProfile(0): %v", err)
	}
	if sbNoNet == "" {
		t.Skip("non-unix build")
	}
	if !strings.Contains(sbNoNet, "(deny default)") {
		t.Fatalf("profile missing (deny default):\n%s", sbNoNet)
	}
	if strings.Contains(sbNoNet, "network-") {
		t.Fatalf("one-shot profile must NOT allow any network rules:\n%s", sbNoNet)
	}
	if strings.Contains(sbNoNet, "allow file-write*\n  (subpath \"/\")") {
		t.Fatalf("profile must never allow root writes")
	}

	// 2. Daemon profile (allowLoopbackPort=60000): strictly localhost loopback only!
	sbDaemon, err := buildViperSolverSeatbeltProfile(fakeJava, fakeJar, fakeZ3, scratch, 60000)
	if err != nil {
		t.Fatalf("buildViperSolverSeatbeltProfile(60000): %v", err)
	}
	if !strings.Contains(sbDaemon, `(allow network-bind (local ip "localhost:*"))`) {
		t.Fatalf("daemon profile missing localhost bind:\n%s", sbDaemon)
	}
	if strings.Contains(sbDaemon, `"*:`) {
		t.Fatalf("daemon profile must NEVER allow external wildcard network:\n%s", sbDaemon)
	}
}
