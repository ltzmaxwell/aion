//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const fakeOOM = `{"msg_type":"verification_result","msg_body":{"kind":"overall","status":"failure","details":{"result":{"errors":[{"text":"java.lang.OutOfMemoryError: Java heap space"}]}}}}` + "\n"
const fakeProven = `{"msg_type":"verification_result","msg_body":{"kind":"overall","status":"success","details":{}}}` + "\n"

// TestViperRestartHelper is not a test: it is the fake server. The first AION_FAKE_BAD servers are
// out of memory; like the real one, they then ignore SIGTERM. A "slow" job waits for the file "go".
func TestViperRestartHelper(t *testing.T) {
	dir := os.Getenv("AION_FAKE_DIR")
	if dir == "" {
		return
	}
	starts, _ := os.ReadFile(filepath.Join(dir, "starts"))
	n := strings.Count(string(starts), "x")
	bad, _ := strconv.Atoi(os.Getenv("AION_FAKE_BAD"))
	if n <= bad {
		signal.Ignore(syscall.SIGTERM)
	}
	_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("pid%d", n)), []byte(strconv.Itoa(os.Getpid())), 0o600)
	time.AfterFunc(time.Minute, func() { os.Exit(0) })
	hung := make(chan struct{})
	http.HandleFunc("/", func(http.ResponseWriter, *http.Request) {
		select {
		case <-hung:
			select {}
		default:
		}
	})
	slow := false
	http.HandleFunc("/verify", func(w http.ResponseWriter, r *http.Request) {
		var body [4096]byte
		k, _ := r.Body.Read(body[:])
		slow = strings.Contains(string(body[:k]), "slow.vpr")
		id := 1
		if slow {
			id = 2
		}
		fmt.Fprintf(w, `{"ast_id":1,"id":%d}`, id)
	})
	http.HandleFunc("/verify/2", func(w http.ResponseWriter, r *http.Request) {
		_ = os.WriteFile(filepath.Join(dir, "slow-running"), nil, 0o600)
		waitFor(t, "go", func() bool { _, err := os.Stat(filepath.Join(dir, "go")); return err == nil })
		fmt.Fprint(w, fakeProven)
	})
	http.HandleFunc("/verify/1", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case n > bad:
			fmt.Fprint(w, fakeProven)
		case os.Getenv("AION_FAKE_HOW") == "cut-off":
			w.Header().Set("Content-Length", "500")
			fmt.Fprint(w, `{"msg_type":`)
		case os.Getenv("AION_FAKE_HOW") == "hang":
			close(hung)
			select {}
		default:
			fmt.Fprint(w, fakeOOM)
		}
	})
	for i, a := range os.Args {
		if a == "--port" {
			t.Fatal(http.ListenAndServe("127.0.0.1:"+os.Args[i+1], nil))
		}
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for: %s", what)
		}
	}
}

// fakeViperServers makes the solver use fake servers, of which the first bad ones are out of memory.
func fakeViperServers(t *testing.T, bad int, how string) (dir string, cfg ViperConfig) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	java, jar, z3 := filepath.Join(dir, "java"), filepath.Join(dir, "viperserver.jar"), filepath.Join(dir, "z3")
	for name, text := range map[string]string{
		java: fmt.Sprintf("#!/bin/sh\n[ \"$1\" = -version ] && { echo fake; exit 0; }\n"+
			"case \" $* \" in *' --port '*) ;; *) echo one-shot run; exit 1;; esac\necho x >> '%s/starts'\n"+
			"AION_FAKE_DIR='%s' AION_FAKE_BAD=%d AION_FAKE_HOW='%s' exec '%s' -test.run 'TestViperRestartHelper$' -- \"$@\"\n",
			dir, dir, bad, how, self),
		jar: "",
		z3:  "#!/bin/sh\necho Z3 version 4.13.0\n",
	} {
		if err := os.WriteFile(name, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{"AION_SOLVER_DIR": dir, "AION_JAVA": java, "AION_VIPER_JAR": jar, "AION_Z3": z3} {
		t.Setenv(k, v)
	}
	t.Cleanup(func() {
		_ = stopViperDaemon()
		for n := 1; n <= serverStarts(dir); n++ {
			_ = syscall.Kill(fakePID(dir, n), syscall.SIGKILL)
		}
	})
	cfg = defaultViperConfig()
	cfg.NoSandbox, cfg.Incremental, cfg.Vacuity = true, false, false
	return dir, cfg
}

func serverStarts(dir string) int {
	b, _ := os.ReadFile(filepath.Join(dir, "starts"))
	return strings.Count(string(b), "x")
}

func fakePID(dir string, n int) int {
	b, _ := os.ReadFile(filepath.Join(dir, fmt.Sprintf("pid%d", n)))
	pid, err := strconv.Atoi(string(b))
	if err != nil {
		return 1 << 30 // no such process
	}
	return pid
}

func fakeJob(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("method m() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A server out of memory is replaced and the job runs again on the new one.
func TestViperServerOutOfMemoryIsReplaced(t *testing.T) {
	for _, how := range []string{"answer", "cut-off"} {
		t.Run(how, func(t *testing.T) {
			dir, cfg := fakeViperServers(t, 1, how)
			out, errS, code, crashed, err := runViperBackend(fakeJob(t, dir, "unit.vpr"), "silicon", cfg)
			if err != nil || crashed || !viperBackendSucceeded(out, errS, code) {
				t.Fatalf("the job was not run again on a new server: crashed=%v code=%d err=%v out=%q", crashed, code, err, out)
			}
			if n := serverStarts(dir); n != 2 {
				t.Errorf("%d servers were started, want 2", n)
			}
			waitFor(t, "the first server to be gone", func() bool { return !viperProcessAlive(fakePID(dir, 1)) })
		})
	}
}

// Replacing a server must not cut off a job that another check still has on it.
func TestViperServerReplacedKeepsOtherJobs(t *testing.T) {
	dir, cfg := fakeViperServers(t, 1, "answer")
	slowJob := fakeJob(t, dir, "slow.vpr")
	slow := make(chan error, 1)
	go func() {
		out, errS, code, err := execViperBackendReal(slowJob, "silicon", cfg)
		if err == nil && !viperBackendSucceeded(out, errS, code) {
			err = fmt.Errorf("answer %q", out)
		}
		slow <- err
	}()
	waitFor(t, "the slow job to run", func() bool { _, err := os.Stat(filepath.Join(dir, "slow-running")); return err == nil })

	out, errS, code, _, err := runViperBackend(fakeJob(t, dir, "unit.vpr"), "silicon", cfg)
	if err != nil || !viperBackendSucceeded(out, errS, code) {
		t.Fatalf("the job was not run again on a new server: code=%d err=%v out=%q", code, err, out)
	}
	if !viperProcessAlive(fakePID(dir, 1)) {
		t.Fatal("the first server was stopped while another check used it")
	}
	if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-slow; err != nil {
		t.Fatalf("the other check lost its job: %v", err)
	}
	if n := serverStarts(dir); n != 2 {
		t.Errorf("%d servers were started, want 2", n)
	}
	waitFor(t, "the first server to be gone", func() bool { return !viperProcessAlive(fakePID(dir, 1)) })
}

// A caller's short deadline replaces a server that hangs, not one that is only slow.
func TestViperServerDeadline(t *testing.T) {
	for job, want := range map[string]int{"unit.vpr": 2, "slow.vpr": 1} {
		t.Run(job, func(t *testing.T) {
			dir, cfg := fakeViperServers(t, 1, "hang")
			st, err := ensureViperDaemonRunning(cfg) // its start must not use up the deadline
			if err != nil {
				t.Fatal(err)
			}
			leaveViperDaemon(st, false)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			short := cfg
			short.Ctx = ctx
			if _, _, _, err := execViperBackendReal(fakeJob(t, dir, job), "silicon", short); err == nil {
				t.Fatal("the job had no time to finish")
			}
			if st, err = ensureViperDaemonRunning(cfg); err != nil {
				t.Fatal(err)
			}
			leaveViperDaemon(st, false)
			if n := serverStarts(dir); n != want {
				t.Errorf("%d servers were started, want %d", n, want)
			}
		})
	}
}

// Out of memory followed by a time-out is still a crash, not a failed proof.
func TestViperOutOfMemoryThenTimeout(t *testing.T) {
	orig := viperExecFn
	defer func() { viperExecFn = orig }()
	runs := 0
	viperExecFn = func(string, string, ViperConfig) (string, string, int, error) {
		runs++
		return "", "java.lang.OutOfMemoryError: Java heap space", 1, fmt.Errorf("viper silicon timed out")
	}
	if _, _, _, crashed, err := runViperBackend("unit.vpr", "silicon", ViperConfig{}); !crashed || err != nil || runs != 2 {
		t.Errorf("crashed=%v err=%v runs=%d", crashed, err, runs)
	}
}

// When the new server runs out of memory too, the check says so: neither proven nor a failed proof.
func TestViperOutOfMemoryIsNoVerdict(t *testing.T) {
	dir, cfg := fakeViperServers(t, 99, "answer")
	f, d := parseFile("c.ao", "package c\nfunc f(x i64) i64 requires x > 0 ensures result > 0 { return x }\n")
	if d == nil {
		d = checkFile(f)
	}
	if d != nil {
		t.Fatal(d)
	}
	_, info, _, d := runViperVerify(f, cfg)
	if d == nil || d.ErrorCode != "E311_VIPER_CRASHED" || !strings.Contains(d.Message, "OutOfMemoryError") || strings.Contains(d.Message, "verification failed") {
		t.Errorf("got %+v", d)
	}
	if info == nil || info.Verdict != "crashed" || len(info.VerifiedFns) > 0 || len(info.Diagnostics) > 0 {
		t.Errorf("got info %+v", info)
	}
	if n := serverStarts(dir); n != 2 {
		t.Errorf("%d servers were started, want 2", n)
	}
}

// Out of memory on one function outweighs whatever the overall result says.
func TestViperOutOfMemoryInOneFunction(t *testing.T) {
	entity := strings.Replace(fakeOOM, `"overall"`, `"for_entity"`, 1)
	failed := strings.Replace(fakeOOM, "java.lang.OutOfMemoryError: Java heap space", "Assert might fail. (unit.vpr@3.1)", 1)
	for _, overall := range []string{fakeProven, failed} {
		out, errS, code, err := parseViperServerEventStream(entity+overall, "unit.vpr", "silicon")
		if err != nil || viperBackendSucceeded(out, errS, code) || !strings.Contains(out, "OutOfMemoryError") {
			t.Errorf("code=%d err=%v out=%q", code, err, out)
		}
	}
}
