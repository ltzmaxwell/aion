//go:build unix

package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestViperDaemonHelper is not a test: it is the fake server, or one check that needs it.
func TestViperDaemonHelper(t *testing.T) {
	switch os.Getenv("AION_FAKE_DAEMON") {
	case "server":
		for i, a := range os.Args {
			if a == "--port" {
				time.Sleep(300 * time.Millisecond)
				ln, err := net.Listen("tcp", "127.0.0.1:"+os.Args[i+1])
				if err != nil {
					t.Fatal(err)
				}
				time.AfterFunc(time.Minute, func() { _ = ln.Close() })
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					_ = c.Close()
				}
			}
		}
	case "check":
		st, err := ensureViperDaemonRunning(ViperConfig{NoSandbox: true})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("server %d\n", st.PID)
	}
}

// Checks that start together must share one server; the others would never be stopped.
func TestViperDaemonStartedOnce(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	java, starts := filepath.Join(dir, "java"), filepath.Join(dir, "starts")
	for name, text := range map[string]string{
		java: fmt.Sprintf("#!/bin/sh\n[ \"$1\" = -version ] && { echo fake; exit 0; }\necho x >> '%s'\n"+
			"AION_FAKE_DAEMON=server exec '%s' -test.run 'TestViperDaemonHelper$' -- \"$@\"\n", starts, self),
		filepath.Join(dir, "viperserver.jar"): "",
		filepath.Join(dir, "z3"):              "#!/bin/sh\necho Z3 version 4.13.0\n",
	} {
		if err := os.WriteFile(name, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{"AION_SOLVER_DIR": dir, "AION_JAVA": java,
		"AION_VIPER_JAR": filepath.Join(dir, "viperserver.jar"), "AION_Z3": filepath.Join(dir, "z3")} {
		t.Setenv(k, v)
	}
	defer func() { _ = stopViperDaemon() }()
	said := make([]string, 5)
	var wg sync.WaitGroup
	for i := range said {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cmd := exec.Command(self, "-test.run", "TestViperDaemonHelper$")
			cmd.Env = append(os.Environ(), "AION_FAKE_DAEMON=check")
			out, _ := cmd.CombinedOutput()
			said[i] = strings.SplitN(string(out), "\n", 2)[0]
		}(i)
	}
	wg.Wait()
	for _, s := range said {
		if s != said[0] || !strings.HasPrefix(s, "server ") {
			t.Errorf("the checks use different servers: %q", said)
			break
		}
	}
	if b, _ := os.ReadFile(starts); string(b) != "x\n" {
		t.Errorf("%d servers were started, want 1", strings.Count(string(b), "x"))
	}
}

// A server stopped mid-job reports some failures and no overall result: that is no answer.
func TestViperDaemonCutOffAnswer(t *testing.T) {
	cut := `{"msg_type":"verification_result","msg_body":{"kind":"for_entity","status":"failure","details":{"result":{"errors":[{"text":"Assert might fail. (unit.vpr@3.1)"}]}}}}` + "\n"
	if _, _, _, err := parseViperServerEventStream(cut, "unit.vpr", "silicon"); err == nil {
		t.Fatal("a cut-off answer was taken as a list of failures")
	}
}
