package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aionc/internal/viperrun"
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
	if !strings.Contains(sbDaemon, `(allow network-bind (local ip "localhost:60000"))`) || strings.Contains(sbDaemon, "localhost:*") {
		t.Fatalf("daemon profile must allow only its own localhost port:\n%s", sbDaemon)
	}
	if strings.Contains(sbDaemon, `"*:`) {
		t.Fatalf("daemon profile must NEVER allow external wildcard network:\n%s", sbDaemon)
	}
}

func writeTestZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	defer zw.Close()
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
}

// Phase 23 Gate: Native Boogie discovery, zip-slip protection, Seatbelt/ViperServer Carbon wiring,
// and live zero-Docker dual-backend (`silicon+carbon`) positive + negative verification.
func TestViperNativeCarbonAndDualBackend(t *testing.T) {
	// 1. Official Boogie & Lean 4 download URL resolution
	uMacArm, err := boogieDownloadURL("darwin", "arm64")
	if err != nil || !strings.HasSuffix(uMacArm, "/boogie-osx-arm.zip") {
		t.Fatalf("unexpected darwin/arm64 Boogie URL: %q err=%v", uMacArm, err)
	}
	uMacX64, err := boogieDownloadURL("darwin", "amd64")
	if err != nil || !strings.HasSuffix(uMacX64, "/boogie-osx.zip") {
		t.Fatalf("unexpected darwin/amd64 Boogie URL: %q err=%v", uMacX64, err)
	}
	uLinux, err := boogieDownloadURL("linux", "amd64")
	if err != nil || !strings.HasSuffix(uLinux, "/boogie-linux.zip") {
		t.Fatalf("unexpected linux/amd64 Boogie URL: %q err=%v", uLinux, err)
	}
	if _, err := boogieDownloadURL("windows", "amd64"); err == nil {
		t.Fatalf("expected error on unsupported auto-Boogie OS")
	}
	uLean, err := lean4DownloadURL("darwin", "arm64", "4.16.0")
	if err != nil || !strings.Contains(uLean, "lean-4.16.0-darwin_aarch64.zip") {
		t.Fatalf("unexpected Lean 4 URL: %q err=%v", uLean, err)
	}

	// 2. Pure-Go zip extraction with executable bit + strict zip-slip rejection
	tmp := t.TempDir()
	goodZip := filepath.Join(tmp, "good.zip")
	writeTestZip(t, goodZip, map[string]string{
		"binaries-osx-arm/Boogie": "#!/bin/sh\necho boogie\n",
	})
	outDir := filepath.Join(tmp, "boogie_out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := extractZipSafe(goodZip, outDir, false); err != nil {
		t.Fatalf("extractZipSafe(good): %v", err)
	}
	boogieBin := filepath.Join(outDir, "binaries-osx-arm", "Boogie")
	st, err := os.Stat(boogieBin)
	if err != nil || st.Mode()&0o111 == 0 {
		t.Fatalf("expected executable Boogie binary at %s: err=%v mode=%v", boogieBin, err, st)
	}
	if got := findViperBoogie(boogieBin); got != boogieBin {
		t.Fatalf("findViperBoogie(%s) = %q", boogieBin, got)
	}

	evilZip := filepath.Join(tmp, "evil.zip")
	writeTestZip(t, evilZip, map[string]string{
		"../../escaped.txt": "pwn",
	})
	if err := extractZipSafe(evilZip, outDir, false); err == nil {
		t.Fatalf("expected zip-slip path traversal archive to be rejected")
	}

	// 3. Seatbelt profile with Boogie allows Boogie dir read/exec and ZERO external network
	fakeJava := filepath.Join(tmp, "jre", "bin", "java")
	fakeJar := filepath.Join(tmp, "solver", "viperserver.jar")
	fakeZ3 := filepath.Join(tmp, "z3", "z3")
	scratch := filepath.Join(tmp, "scratch")
	for _, p := range []string{fakeJava, fakeJar, fakeZ3} {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("x"), 0o755)
	}
	_ = os.MkdirAll(scratch, 0o755)
	sb, err := buildViperSolverSeatbeltProfileWithBoogie(fakeJava, fakeJar, fakeZ3, boogieBin, scratch, 0)
	if err != nil {
		t.Fatalf("buildViperSolverSeatbeltProfileWithBoogie: %v", err)
	}
	if sb != "" {
		if !strings.Contains(sb, "binaries-osx-arm") {
			t.Fatalf("Seatbelt profile missing Boogie directory subpath:\n%s", sb)
		}
		if strings.Contains(sb, "network-") {
			t.Fatalf("one-shot Carbon Seatbelt profile must NOT allow network rules:\n%s", sb)
		}
	}

	// 4. ViperServer HTTP client passes `--boogieExe=...` for Carbon
	origClient := viperrun.SetDaemonHTTPClient(nil)
	defer func() { viperrun.SetDaemonHTTPClient(origClient) }()
	gotCarbonArg := ""
	viperrun.SetDaemonHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			resp := func(code int, body string) *http.Response {
				return &http.Response{
					StatusCode: code,
					Body:       io.NopCloser(strings.NewReader(body)),
					Header:     make(http.Header),
				}
			}
			switch {
			case r.Method == "POST" && r.URL.Path == "/verify":
				var req struct {
					Arg string `json:"arg"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				gotCarbonArg = req.Arg
				return resp(http.StatusOK, `{"ast_id":1,"id":9}`), nil
			case r.Method == "GET" && r.URL.Path == "/verify/9":
				return resp(http.StatusOK,
					`{"msg_type":"verification_result","msg_body":{"kind":"overall","status":"success","verifier":"carbon","details":{"time":31}}}`+"\n"), nil
			case r.Method == "GET" && r.URL.Path == "/discard/9":
				return resp(http.StatusOK, `{}`), nil
			default:
				return resp(http.StatusNotFound, `not found`), nil
			}
		}),
	})
	out, _, code, err := queryViperServerHTTPWithBoogie("http://127.0.0.1:65432", "/tmp/unit.vpr", "carbon", "/opt/homebrew/bin/z3", boogieBin)
	if err != nil || code != 0 || !strings.Contains(out, "found 0 errors") {
		t.Fatalf("queryViperServerHTTPWithBoogie(carbon): code=%d err=%v out=%q", code, err, out)
	}
	if !strings.Contains(gotCarbonArg, "carbon") || !strings.Contains(gotCarbonArg, "--boogieExe="+boogieBin) {
		t.Fatalf("expected carbon + --boogieExe in ViperServer request, got %q", gotCarbonArg)
	}
	viperrun.SetDaemonHTTPClient(origClient)

	// 5. LIVE zero-Docker dual-backend (`silicon+carbon`) positive + negative soundness check
	if testing.Short() {
		t.Skip(noLiveSilicon())
	}
	cfg := defaultViperConfig()
	if _, _, _, _, ok := viperHasNativeCarbon(cfg); !ok {
		t.Skip("native zero-Docker Carbon (Boogie) not installed; skipping live dual-backend test")
	}

	goodSrc := `package dual_ok

func clamp_pos(x i64, hi i64) i64
    requires hi >= 0 && hi <= 1000000
    ensures result >= 0 && result <= hi
{
    if x <= 0 {
        return 0
    }
    if x > hi {
        return hi
    }
    return x
}
`
	fGood, d := parseFile("dual_ok.ao", goodSrc)
	if d != nil {
		t.Fatalf("parseFile(good): %+v", d)
	}
	if cd := checkFile(fGood); cd != nil {
		t.Fatalf("checkFile(good): %+v", cd)
	}
	dualCfg := defaultViperConfig()
	dualCfg.Enabled = true
	dualCfg.Backend = "both"
	_, info, _, vdiag := runViperVerify(fGood, dualCfg)
	if vdiag != nil {
		t.Fatalf("live zero-Docker silicon+carbon verification failed on valid program: %+v", vdiag)
	}
	if info == nil || info.Backend != "silicon+carbon" || info.Verdict != "verified" {
		t.Fatalf("expected silicon+carbon verified, got %+v", info)
	}

	// Negative soundness check: false postcondition MUST be rejected on BOTH Silicon AND Carbon!
	badSrc := `package dual_bad

func broken_clamp(x i64, hi i64) i64
    requires hi >= 0 && hi <= 1000000
    ensures result > 0 && result <= hi
{
    if x <= 0 {
        return 0
    }
    if x > hi {
        return hi
    }
    return x
}
`
	fBad, d := parseFile("dual_bad.ao", badSrc)
	if d != nil {
		t.Fatalf("parseFile(bad): %+v", d)
	}
	if cd := checkFile(fBad); cd != nil {
		t.Fatalf("checkFile(bad): %+v", cd)
	}
	for _, be := range []string{"silicon", "carbon"} {
		bc := defaultViperConfig()
		bc.Enabled = true
		bc.Backend = be
		_, _, _, bd := runViperVerify(fBad, bc)
		if bd == nil || bd.ErrorCode != "E311_VIPER_FAILED" {
			t.Fatalf("expected backend %s to reject false postcondition with E311_VIPER_FAILED, got %+v", be, bd)
		}
	}
}
