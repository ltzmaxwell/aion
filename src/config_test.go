package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestConfigIsolationAndCacheSalt(t *testing.T) {
	f1 := &File{Path: "a.ao"}
	f1.setCfg(CompilerConfig{NoProofOpt: false, DevBuild: true})
	f2 := *f1 // shallow copy
	f2.mutateCfg(func(c *CompilerConfig) {
		c.NoProofOpt = true
		c.ForceAtomicRC = true
	})
	if f1.cfg().NoProofOpt || f1.cfg().ForceAtomicRC {
		t.Fatalf("mutateCfg mutated shallow copy's config: %+v", f1.cfg())
	}
	if !f2.cfg().NoProofOpt || !f2.cfg().ForceAtomicRC {
		t.Fatalf("mutateCfg did not update target: %+v", f2.cfg())
	}
	if f1.cfg().CacheSalt() == f2.cfg().CacheSalt() {
		t.Fatalf("CacheSalt collided for distinct configs: %q", f1.cfg().CacheSalt())
	}
}

func TestConfigConcurrentGenCFlagsRaceFree(t *testing.T) {
	dir := t.TempDir()
	libDir := filepath.Join(dir, "lib")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "aion.mod"), []byte("module example.com/cfgtest\naion 0.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	libSrc := `package lib

func SafeAdd(a i64, b i64) i64
	requires a >= 0 && a <= 100 && b >= 0 && b <= 100
	ensures result == a + b
{
	return a + b
}
`
	mainSrc := `package main

import "example.com/cfgtest/lib"

func localAdd(a i64, b i64) i64
	requires a >= 0 && a <= 100 && b >= 0 && b <= 100
{
	return a + b
}

func main() i64 {
	return lib.SafeAdd(10, 20) + localAdd(1, 2)
}
`
	if err := os.WriteFile(filepath.Join(libDir, "lib.ao"), []byte(libSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	configs := []struct {
		name           string
		cfg            CompilerConfig
		wantPre        string
		forbidPre      string
		wantBody       string
		wantElidedZero bool
	}{
		{"default", CompilerConfig{NoCache: true}, "#define AION_SINGLE_THREADED 1", "#define AION_RC_STATS 1", "", false},
		{"atomic_rc", CompilerConfig{NoCache: true, ForceAtomicRC: true}, "", "#define AION_SINGLE_THREADED 1", "aion_main", false},
		{"rc_stats", CompilerConfig{NoCache: true, RCStats: true}, "#define AION_RC_STATS 1", "", "", false},
		{"debug_lines", CompilerConfig{NoCache: true, DebugInfo: true}, "", "", "#line ", false},
		{"no_proof_opt", CompilerConfig{NoCache: true, NoProofOpt: true}, "", "", "aion_add_i64(", true},
	}

	var wg sync.WaitGroup
	errs := make(chan string, len(configs))
	for _, tc := range configs {
		tc := tc
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := withCompilerConfig(context.Background(), tc.cfg)
			certs, clean, d, err := autoProveDepsKeyed(ctx, mainPath, nil, "", nil, nil, nil)
			if clean != nil {
				defer clean()
			}
			if err != nil || d != nil {
				errs <- tc.name + ": autoProveDepsKeyed failed"
				return
			}
			u, d, err := loadUnit(mainPath, certs)
			if err != nil || d != nil {
				errs <- tc.name + ": loadUnit failed"
				return
			}
			u.File.setCfg(tc.cfg)
			if d := checkAndLower(u.File); d != nil {
				errs <- tc.name + ": checkAndLower failed: " + d.Message
				return
			}
			if _, d := proveFile(u.File); d != nil {
				errs <- tc.name + ": proveFile failed: " + d.Message
				return
			}
			pre, body, err := genCSplit(u.File)
			if err != nil {
				errs <- tc.name + ": genCSplit failed: " + err.Error()
				return
			}
			if tc.wantPre != "" && !strings.Contains(pre, tc.wantPre) {
				errs <- tc.name + ": prelude missing " + tc.wantPre
				return
			}
			if tc.forbidPre != "" && strings.Contains(pre, tc.forbidPre) {
				errs <- tc.name + ": prelude contains forbidden " + tc.forbidPre
				return
			}
			if tc.wantBody != "" && !strings.Contains(body, tc.wantBody) {
				errs <- tc.name + ": body missing " + tc.wantBody
				return
			}
			elided := u.File.Elisions.SummaryStats().OverflowElided
			if tc.wantElidedZero && elided != 0 {
				errs <- tc.name + ": expected 0 overflow elisions under NoProofOpt"
				return
			}
			if !tc.wantElidedZero && elided == 0 {
				errs <- tc.name + ": expected >0 overflow elisions under default proof-opt"
				return
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}
