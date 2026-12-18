//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const confinementTestSrc = "package main\nfunc add(a i64, b i64) i64\n    requires a >= 0 && a <= 10 && b >= 0 && b <= 10\n    ensures result == a + b\n{\n    return a + b\n}\n"

func writeExec(t *testing.T, path, script string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// fakeSolverStack points the native solver lookup at fake java/z3 that leave a mark when run,
// and puts a docker on PATH whose daemon is down. It returns the mark's path.
func fakeSolverStack(t *testing.T, jarName string) (dir, mark string) {
	dir = t.TempDir()
	mark = filepath.Join(dir, "solver-ran")
	writeExec(t, filepath.Join(dir, "java"), fmt.Sprintf("#!/bin/sh\n[ \"$1\" = -version ] && { echo 'openjdk version \"17\"'; exit 0; }\n"+
		"touch '%s'\necho 'Silicon finished verification successfully in 0.1s.'\n", mark))
	writeExec(t, filepath.Join(dir, "z3"), "#!/bin/sh\necho Z3 version 4.13.0\n")
	writeExec(t, filepath.Join(dir, "docker"), "#!/bin/sh\nexit 1\n")
	if err := os.WriteFile(filepath.Join(dir, jarName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"AION_SOLVER_DIR": filepath.Join(dir, "solver"), "AION_JAVA": filepath.Join(dir, "java"),
		"AION_VIPER_JAR": filepath.Join(dir, jarName), "AION_Z3": filepath.Join(dir, "z3"), "AION_BOOGIE": "",
		"AION_CACHE_DIR": filepath.Join(dir, "cache"), "PATH": dir + ":" + os.Getenv("PATH")} {
		t.Setenv(k, v)
	}
	return dir, mark
}

// The Seatbelt profile lets the solver write only its own scratch dir, look up only listed
// Mach services, and use only the daemon's own loopback port.
func TestViperSeatbeltProfileScratchOnly(t *testing.T) {
	base := t.TempDir()
	java := filepath.Join(base, "jre", "bin", "java")
	if err := os.MkdirAll(filepath.Dir(java), 0o755); err != nil {
		t.Fatal(err)
	}
	writeExec(t, java, "#!/bin/sh\n")
	jar := filepath.Join(base, "viperserver.jar")
	writeExec(t, jar, "")
	scratch, other := t.TempDir(), t.TempDir()
	prof, err := buildViperSolverSeatbeltProfile(java, jar, "", scratch, 41234)
	if err != nil {
		t.Fatal(err)
	}
	tmp, _ := canonicalSandboxPath(os.TempDir())
	for _, bad := range []string{`(subpath "/private/tmp")`, fmt.Sprintf("(subpath %q)", tmp), "(allow mach-lookup)\n", `localhost:*`} {
		if strings.Contains(prof, bad) {
			t.Errorf("profile contains %s", bad)
		}
	}
	if !strings.Contains(prof, `(local ip "localhost:41234")`) {
		t.Errorf("profile does not limit loopback to the daemon port:\n%s", prof)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	if _, ok := viperOSSandboxAvailable(); !ok {
		t.Skip("Seatbelt cannot be applied here")
	}
	sb := filepath.Join(scratch, "p.sb")
	if err := os.WriteFile(sb, []byte(prof), 0o600); err != nil {
		t.Fatal(err)
	}
	scratch, _ = canonicalSandboxPath(scratch) // the profile names real paths, not the /var link
	other, _ = canonicalSandboxPath(other)
	write := func(path string) error {
		return exec.Command("/usr/bin/sandbox-exec", "-f", sb, "/bin/sh", "-c", `echo x > "$1"`, "sh", path).Run()
	}
	if err := write(filepath.Join(scratch, "ok")); err != nil {
		t.Fatalf("write inside scratch refused: %v", err)
	}
	if err := write(filepath.Join(other, "escape")); err == nil {
		t.Fatal("solver wrote outside its scratch dir")
	}
}

// Seatbelt is applied with /usr/bin/sandbox-exec, never with one found on PATH.
func TestViperSandboxExecNotFromPath(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	dir := t.TempDir()
	mark := filepath.Join(dir, "fake-ran")
	writeExec(t, filepath.Join(dir, "sandbox-exec"), fmt.Sprintf("#!/bin/sh\ntouch '%s'\nexit 0\n", mark))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	viperOSSandboxAvailable()
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("a sandbox-exec found on PATH was run")
	}
}

// mcp-sandbox never runs the solver as a plain host process: without Seatbelt or a hardened
// Docker container it refuses.
func TestMCPViperFailsClosedWithoutConfinement(t *testing.T) {
	_, mark := fakeSolverStack(t, "silicon.jar")
	t.Setenv("AION_VIPER_NO_SANDBOX", "1")
	res := runMCPViperVerify(confinementTestSrc, "", "silicon", false, 0, defaultSandboxPolicy())
	if _, err := os.Stat(mark); err == nil {
		t.Fatalf("solver ran without OS confinement: %v", res)
	}
	if res["ok"] == true {
		t.Fatalf("verification reported without a solver run: %v", res)
	}
}

// ViperServer has no authentication; mcp-sandbox sends no job to a server that runs without Seatbelt.
func TestMCPViperRefusesUnconfinedDaemon(t *testing.T) {
	dir, _ := fakeSolverStack(t, "viperserver.jar")
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	defer srv.Close()
	var port int
	fmt.Sscanf(srv.URL, "http://127.0.0.1:%d", &port)
	javaBin, jarPath, z3Bin, ok := viperHasNativeSilicon(defaultViperConfig())
	if !ok {
		t.Fatal("fake solver stack not found")
	}
	st := fmt.Sprintf(`{"pid":%d,"port":%d,"jar_path":%q,"java_bin":%q,"z3_path":%q,"boogie_path":%q,"profile_version":%d,"confinement":"unix-pgid","scratch_dir":%q}`,
		os.Getpid(), port, jarPath, javaBin, z3Bin, findViperBoogie(""), viperDaemonProfileVersion, dir)
	if err := os.MkdirAll(viperSolverDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(viperDaemonStatePath(), []byte(st), 0o600); err != nil {
		t.Fatal(err)
	}
	runMCPViperVerify(confinementTestSrc, "", "silicon", false, 0, defaultSandboxPolicy())
	if n := posts.Load(); n != 0 {
		t.Fatalf("%d job(s) sent to a ViperServer that runs without OS confinement", n)
	}
}

// Untrusted MCP input neither reads nor fills the shared Viper result cache.
func TestMCPViperNoSharedResultCache(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("AION_CACHE_DIR", cache)
	origExec := viperExecFn
	defer func() { viperExecFn = origExec }()
	var calls atomic.Int32
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		calls.Add(1)
		raw, _ := os.ReadFile(vprPath)
		if strings.HasSuffix(vprPath, "vacuity.vpr") {
			var errs []string
			for i, ln := range strings.Split(string(raw), "\n") {
				if strings.Contains(ln, "assert false") {
					errs = append(errs, fmt.Sprintf("  [0] Assert might fail. Assertion false might not hold. (vacuity.vpr@%d.3)", i+1))
				}
			}
			return strings.Join(errs, "\n"), "", 1, nil
		}
		return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
	}
	for i := 0; i < 2; i++ {
		before := calls.Load()
		res := runMCPViperVerify(confinementTestSrc, "", "silicon", false, 0, defaultSandboxPolicy())
		if res["ok"] != true {
			t.Fatalf("run %d: %v", i, res)
		}
		if calls.Load() == before {
			t.Fatalf("run %d answered from the result cache", i)
		}
	}
	if ents, _ := os.ReadDir(filepath.Join(cache, "viper")); len(ents) > 0 {
		t.Fatalf("MCP run wrote %d cache file(s)", len(ents))
	}
}

// The daemon's state dir, which says which local port to trust, is private to the user.
func TestViperDaemonStateDirPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "solver")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AION_SOLVER_DIR", dir)
	lockViperDaemon()()
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("solver state dir mode %v, want 0700", st.Mode().Perm())
	}
}

// fakeDocker installs a docker whose runs print a Silicon success line (or sleep when asked)
// and logs each call. It returns the log path.
func fakeDocker(t *testing.T, runSleeps bool) string {
	dir := t.TempDir()
	logf := filepath.Join(dir, "calls")
	run := "echo 'Silicon finished verification successfully in 0.1s.'"
	if runSleeps {
		run = "exec sleep 30"
	}
	writeExec(t, filepath.Join(dir, "docker"), fmt.Sprintf(`#!/bin/sh
echo "$*" >> '%s'
case "$1" in
info) echo 29.0 ;;
inspect) exit 1 ;;
rm) exit 0 ;;
run) case "$*" in *"sleep infinity"*) echo id ;; *) %s ;; esac ;;
exec) case "$*" in *"cat >"*) cat > /dev/null ;; *) %s ;; esac ;;
esac
`, logf, run, run))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return logf
}

// Every solver container runs without network, with a read-only root, no capabilities,
// and bounded processes and memory.
func TestViperDockerContainersHardened(t *testing.T) {
	logf := fakeDocker(t, false)
	vpr := filepath.Join(t.TempDir(), "unit.vpr")
	if err := os.WriteFile(vpr, []byte("method m() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		backend string
		warm    bool
	}{{"silicon", false}, {"carbon", false}, {"silicon", true}} {
		cfg := defaultViperConfig()
		cfg.ForceDocker, cfg.Warm = true, c.warm
		if _, _, code, err := execViperBackendReal(vpr, c.backend, cfg); err != nil || code != 0 {
			t.Fatalf("%s warm=%v: code=%d err=%v", c.backend, c.warm, code, err)
		}
	}
	raw, _ := os.ReadFile(logf)
	runs := 0
	for _, ln := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(ln, "run ") {
			continue
		}
		runs++
		for _, flag := range []string{"--network=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=", "--memory="} {
			if !strings.Contains(ln, flag) {
				t.Errorf("container started without %s: %s", flag, ln)
			}
		}
	}
	if runs != 3 {
		t.Fatalf("want 3 container starts, got %d:\n%s", runs, raw)
	}
}

// Cancelling a Docker solver run removes its container: killing the docker client alone
// would leave the container running.
func TestViperDockerCancelRemovesContainer(t *testing.T) {
	logf := fakeDocker(t, true)
	vpr := filepath.Join(t.TempDir(), "unit.vpr")
	if err := os.WriteFile(vpr, []byte("method m() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { // cancel once the container has started
		for ctx.Err() == nil {
			if raw, _ := os.ReadFile(logf); strings.Contains(string(raw), "\nrun ") {
				cancel()
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	cfg := defaultViperConfig()
	cfg.ForceDocker, cfg.Warm, cfg.Ctx = true, false, ctx
	t0 := time.Now()
	_, _, _, err := execViperBackendReal(vpr, "silicon", cfg)
	if d := time.Since(t0); d > 10*time.Second {
		t.Fatalf("cancelled Docker run took %v", d)
	}
	if err == nil {
		t.Fatal("cancelled Docker run reported success")
	}
	raw, _ := os.ReadFile(logf)
	var name string
	for _, ln := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(ln); len(f) > 3 && f[0] == "run" && f[2] == "--name" {
			name = f[3]
		}
	}
	if name == "" || !strings.Contains(string(raw), "rm -f "+name) {
		t.Fatalf("container not removed after cancel:\n%s", raw)
	}
}
