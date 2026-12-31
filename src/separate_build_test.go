package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func loadCheckedForSeparateBuild(t *testing.T, src string, cfg CompilerConfig) *File {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	certs, clean, d, err := autoProveDepsKeyed(withCompilerConfig(context.Background(), cfg), p, nil, "", nil, nil, nil)
	if err != nil || d != nil {
		t.Fatalf("autoProveDepsKeyed: err=%v diag=%+v", err, d)
	}
	t.Cleanup(clean)
	u, ld, err := loadUnitTrusted(p, certs, nil, DepTrust{})
	if err != nil || ld != nil {
		t.Fatalf("loadUnitTrusted: err=%v diag=%+v", err, ld)
	}
	u.File.SetCfg(cfg)
	if cd := checkAndLower(u.File); cd != nil {
		t.Fatalf("checkAndLower: %+v", cd)
	}
	if _, _, pd := proveFileCtxWithCache(context.Background(), u.File, nil, false); pd != nil {
		t.Fatalf("proveFile: %+v", pd)
	}
	return u.File
}

// definedSymbolsViaNm returns all non-undefined, non-text symbols defined in objPath.
func definedSymbolsViaNm(t *testing.T, objPath string) map[string]string {
	t.Helper()
	nmBin, err := exec.LookPath("nm")
	if err != nil {
		t.Skipf("nm not available: %v", err)
	}
	out, err := exec.Command(nmBin, objPath).CombinedOutput()
	if err != nil {
		t.Fatalf("nm %s failed: %v\n%s", objPath, err, string(out))
	}
	defs := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		flds := strings.Fields(line)
		if len(flds) < 2 {
			continue
		}
		var kind, name string
		if len(flds) >= 3 {
			kind = flds[1]
			name = flds[2]
		} else {
			kind = flds[0]
			name = flds[1]
		}
		if kind == "U" || kind == "u" {
			continue
		}
		// Strip macOS leading underscore for portable symbol comparison.
		name = strings.TrimPrefix(name, "_")
		defs[name] = kind
	}
	return defs
}

func TestSeparateBuildNmNoDuplicateRuntimeGlobals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("separate .o nm check is POSIX-only")
	}
	src := `package main
import "std/http"
import "std/net"
import "std/encoding/json"
import "std/time"

func main(o OS) i64 {
	_ = o
	_ = http.StatusText(200)
	_ = net.ParseIP("127.0.0.1")
	_ = time.NowMs(o.clock())
	match json.Parse("{\"k\": 7}") {
	Ok(_) => { return 0 }
	Err(_) => { return 1 }
	}
}
`
	cfg := CompilerConfig{DevBuild: true}
	f := loadCheckedForSeparateBuild(t, src, cfg)
	cc, err := findCCompiler()
	if err != nil {
		t.Skipf("no C compiler: %v", err)
	}
	storeRoot := t.TempDir()
	outBin := filepath.Join(t.TempDir(), "app")
	flags := []string{"-O0", "-std=c11", "-ffp-contract=off"}
	if strings.Contains(filepath.Base(cc), "clang") {
		flags = append(flags, "-Wno-parentheses-equality")
	}
	var linkFlags []string
	if runtime.GOOS != "darwin" {
		linkFlags = append(linkFlags, "-lm", "-lpthread")
	}

	t.Setenv("AION_KEEP_USER_OBJ", "1")
	used, stats, err := buildNativeSeparate(context.Background(), f, outBin, nil, cc, flags, linkFlags, storeRoot)
	if err != nil {
		t.Fatalf("buildNativeSeparate failed: %v", err)
	}
	if !used || stats == nil || len(stats.StdObjs) == 0 {
		t.Fatalf("expected separate build to produce std .o objects, got used=%v stats=%+v", used, stats)
	}

	// 1. Verify runtime_<profile>.o defines the authoritative runtime globals and profile stamp.
	rtDefs := definedSymbolsViaNm(t, stats.RuntimeObj)
	for _, mustExist := range []string{
		"aion_live_allocs",
		"aion_live_bytes",
		"aion_net_fd_tab",
		"aion_poller_tab",
		"aion_timer_mu",
		"aion_ht_mutex",
		"aion_profile_" + stats.ProfileHash,
	} {
		if _, ok := rtDefs[mustExist]; !ok {
			t.Fatalf("runtime object %s missing expected global symbol %q", stats.RuntimeObj, mustExist)
		}
	}

	// 2. CP0 Guard: ZERO non-runtime.o object files may define ANY mutable runtime global.
	forbiddenPrefixes := []string{
		"aion_cur_arena",
		"aion_live_allocs",
		"aion_live_bytes",
		"aion_stat_rc_",
		"aion_threads_running",
		"aion_drop_active",
		"aion_drop_fast",
		"aion_drop_q",
		"aion_drop_len",
		"aion_drop_cap",
		"aion_stack_guard",
		"aion_trace_stack",
		"aion_trace_depth",
		"aion_cover_flush_hook",
		"aion_argc",
		"aion_argv",
		"aion_sig_shutdown_flag",
		"aion_dir_id_seq",
		"aion_write_atomic_seq",
		"aion_dir_fd_tab",
		"aion_dir_fd_mu",
		"aion_dir_fd_live",
		"aion_exec_child_fds",
		"aion_net_fd_tab",
		"aion_net_fd_mu",
		"aion_poller_tab",
		"aion_poller_mu",
		"aion_chan_rr_cursor",
		"aion_ht_mutex",
		"aion_ht_chan",
		"aion_ht_thread",
		"aion_threads_unjoined",
		"aion_timer_",
		"aion_gpu_det_mode",
	}
	nonRuntimeObjs := append(append([]string{}, stats.StdObjs...), stats.UserObj)
	for _, obj := range nonRuntimeObjs {
		defs := definedSymbolsViaNm(t, obj)
		for sym, kind := range defs {
			// Skip pure text functions (t/T).
			if kind == "t" || kind == "T" {
				continue
			}
			for _, fp := range forbiddenPrefixes {
				if sym == fp || strings.HasPrefix(sym, fp) {
					t.Fatalf("non-runtime object %s defines mutable runtime global %q (kind=%s)", filepath.Base(obj), sym, kind)
				}
			}
		}
	}

	// Verify linked binary runs cleanly with 0 leaks.
	if out, err := exec.Command(outBin).CombinedOutput(); err != nil {
		t.Fatalf("linked binary failed: %v\n%s", err, string(out))
	}
}

func TestSeparateBuildMismatchedProfileLinkFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only linker check")
	}
	src := `package main
import "std/strings"
func main() i64 {
	if strings.Contains("hello world", "world") { return 0 }
	return 1
}
`
	cc, err := findCCompiler()
	if err != nil {
		t.Skipf("no C compiler: %v", err)
	}
	storeRoot := t.TempDir()
	flags := []string{"-O0", "-std=c11", "-ffp-contract=off"}
	if strings.Contains(filepath.Base(cc), "clang") {
		flags = append(flags, "-Wno-parentheses-equality")
	}
	var linkFlags []string
	if runtime.GOOS != "darwin" {
		linkFlags = append(linkFlags, "-lm", "-lpthread")
	}

	// Build profile 1 (single-threaded) and profile 2 (forced atomic RC).
	f1 := loadCheckedForSeparateBuild(t, src, CompilerConfig{DevBuild: true, ForceAtomicRC: false})
	used1, st1, err := buildNativeSeparate(context.Background(), f1, filepath.Join(t.TempDir(), "b1"), nil, cc, flags, linkFlags, storeRoot)
	if err != nil || !used1 {
		t.Fatalf("profile 1 build failed: used=%v err=%v", used1, err)
	}
	f2 := loadCheckedForSeparateBuild(t, src, CompilerConfig{DevBuild: true, ForceAtomicRC: true})
	used2, st2, err := buildNativeSeparate(context.Background(), f2, filepath.Join(t.TempDir(), "b2"), nil, cc, flags, linkFlags, storeRoot)
	if err != nil || !used2 {
		t.Fatalf("profile 2 build failed: used=%v err=%v", used2, err)
	}
	if st1.ProfileHash == st2.ProfileHash {
		t.Fatalf("expected distinct profile hashes for single-threaded vs atomic-RC, both got %q", st1.ProfileHash)
	}

	// Intentionally link runtime_<p1>.o with std objects from profile p2: MUST be a hard link error!
	badBin := filepath.Join(t.TempDir(), "bad_mix")
	mixArgs := append([]string{}, flags...)
	mixArgs = append(mixArgs, st1.RuntimeObj)
	mixArgs = append(mixArgs, st2.StdObjs...)
	mixArgs = append(mixArgs, linkFlags...)
	mixArgs = append(mixArgs, "-o", badBin)
	out, lerr := exec.Command(cc, mixArgs...).CombinedOutput()
	if lerr == nil {
		t.Fatalf("expected hard link error when mixing runtime profile %s with std objs from %s", st1.ProfileHash, st2.ProfileHash)
	}
	if !strings.Contains(string(out), "aion_profile_"+st2.ProfileHash) {
		t.Fatalf("expected missing profile stamp symbol aion_profile_%s in linker error, got:\n%s", st2.ProfileHash, string(out))
	}
}

func TestSeparateBuildSharedRuntimeMultiTUAndIncrementalSpeedup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only multi-TU runtime test")
	}
	baseSrc := `package main
import "std/http"
import "std/net"
import "std/encoding/json"
import "std/sync"
import "std/time"
import "std/context"

func main(o OS) i64 {
	// 1. Arena allocation across user + stdlib.
	region r {
		_ = http.StatusText(200)
		_ = http.ParseRequest("GET /hello HTTP/1.1\r\nHost: localhost\r\n\r\n")
		_ = net.ParseIP("127.0.0.1")
		match json.Parse("{\"v\": 42}") {
		Ok(_) => {}
		Err(_) => { return 1 }
		}
	}
	// 2. Poller + TCP loopback across std/net and main (verifies shared aion_net_fd_tab + aion_poller_tab).
	ln_res := net.Listen(o.net(), 0)
	match ln_res {
	Err(_) => { return 2 }
	Ok(ln_v) => {
		var ln = ln_v
		port := ln.BoundPort()
		p_res := net.PollerNew(o.net())
		match p_res {
		Err(_) => {
			_ = ln.Close()
			return 3
		}
		Ok(p) => {
			_ = p.Add(ln.Fd(), net.POLL_READ)
			c_res := net.Dial(o.net(), "127.0.0.1", port)
			match c_res {
			Err(_) => {
				_ = p.Close()
				_ = ln.Close()
				return 4
			}
			Ok(cli_v) => {
				var cli = cli_v
				match p.Wait(8, 500) {
				Ok(evs) => { assert(len(evs) >= 1, "poller event") }
				Err(_) => {
					_ = cli.Close()
					_ = p.Close()
					_ = ln.Close()
					return 6
				}
				}
				a_res := ln.AcceptTimeout(500)
				match a_res {
				Ok(srv_v) => {
					var srv = srv_v
					_ = srv.Close()
				}
				Err(_) => {
					_ = cli.Close()
					_ = p.Close()
					_ = ln.Close()
					return 5
				}
				}
				_ = cli.Close()
			}
			}
			_ = p.Close()
		}
		}
		_ = ln.Close()
	}
	}
	// 3. Shared timer scheduler across std/sync + std/context + main.
	root := context.CtxBackground()
	r_to := sync.WithScopeTimeout[i64](o.spawn(), o.clock(), root, 2000, func(sc sync.TaskScope) i64 {
		_ = sc
		_ = time.NowMs(o.clock())
		return 77
	})
	assert(r_to == 77, "scope timeout result")
	io_h := o.io()
	_ = io_h.println(i64_to_str(r_to))
	return 0
}
`
	cc, err := findCCompiler()
	if err != nil {
		t.Skipf("no C compiler: %v", err)
	}
	storeRoot := t.TempDir()
	flags := []string{"-O0", "-std=c11", "-ffp-contract=off"}
	if strings.Contains(filepath.Base(cc), "clang") {
		flags = append(flags, "-Wno-parentheses-equality")
	}
	var linkFlags []string
	if runtime.GOOS != "darwin" {
		linkFlags = append(linkFlags, "-lm", "-lpthread")
	}

	// Cold build: populates runtime_<profile>.o + per-std .o cache.
	f1 := loadCheckedForSeparateBuild(t, baseSrc, CompilerConfig{DevBuild: true})
	bin1 := filepath.Join(t.TempDir(), "multi1")
	t0 := time.Now()
	used1, st1, err := buildNativeSeparate(context.Background(), f1, bin1, nil, cc, flags, linkFlags, storeRoot)
	coldDur := time.Since(t0)
	if err != nil || !used1 {
		t.Fatalf("cold separate build failed: used=%v err=%v", used1, err)
	}
	if st1.RuntimeCacheHit || st1.StdCacheMisses < 3 {
		t.Fatalf("expected cold misses on first build, got stats=%+v", st1)
	}
	out1, err := exec.Command(bin1).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out1)) != "77" {
		t.Fatalf("cold multi-TU binary failed: err=%v out=%q", err, string(out1))
	}

	// 1-line edit in main.ao: MUST hit runtime.o AND ALL std/*.o caches!
	editedSrc := strings.Replace(baseSrc, "return 77", "return 88", 1)
	editedSrc = strings.Replace(editedSrc, "r_to == 77", "r_to == 88", 1)
	f2 := loadCheckedForSeparateBuild(t, editedSrc, CompilerConfig{DevBuild: true})
	bin2 := filepath.Join(t.TempDir(), "multi2")
	t1 := time.Now()
	used2, st2, err := buildNativeSeparate(context.Background(), f2, bin2, nil, cc, flags, linkFlags, storeRoot)
	warmDur := time.Since(t1)
	if err != nil || !used2 {
		t.Fatalf("warm separate build failed: used=%v err=%v", used2, err)
	}
	if !st2.RuntimeCacheHit || st2.StdCacheMisses != 0 || st2.StdCacheHits < 3 {
		t.Fatalf("expected 100%% runtime + std cache hits on 1-line main.ao edit, got stats=%+v", st2)
	}
	out2, err := exec.Command(bin2).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out2)) != "88" {
		t.Fatalf("warm multi-TU binary failed: err=%v out=%q", err, string(out2))
	}
	t.Logf("Track 4A-lite incremental 1-line edit rebuild: cold=%dms (misses=%d) -> warm=%dms (hits=%d, misses=%d)",
		coldDur.Milliseconds(), st1.StdCacheMisses, warmDur.Milliseconds(), st2.StdCacheHits, st2.StdCacheMisses)
}

func TestSeparateBuildCP6Regressions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only separate build regression tests")
	}
	cc, err := findCCompiler()
	if err != nil {
		t.Skipf("no C compiler: %v", err)
	}
	flags := []string{"-O0", "-std=c11", "-ffp-contract=off"}
	if strings.Contains(filepath.Base(cc), "clang") {
		flags = append(flags, "-Wno-parentheses-equality")
	}
	var linkFlags []string
	if runtime.GOOS != "darwin" {
		linkFlags = append(linkFlags, "-lm", "-lpthread")
	}

	// Regression #2: User Map[str, Ref[Node]] must NOT leak into std/*.o or shift std/*.o cache keys!
	t.Run("user_map_ref_node_no_leak", func(t *testing.T) {
		storeRoot := t.TempDir()
		srcPlain := `package main
import "std/strings"
func main() i64 {
	if strings.Contains("abcdef", "cd") { return 0 }
	return 1
}
`
		srcWithUserMap := `package main
import "std/strings"
type Node struct { v i64 }
type Reg struct { m Map[str, Ref[Node]] }
func main() i64 {
	var r = Reg{m: make(Map[str, Ref[Node]])}
	_ = map_set(mut r.m, "k", new(Node{v: 42}))
	if strings.Contains("abcdef", "cd") && map_get(r.m, "k").v == 42 { return 0 }
	return 1
}
`
		f1 := loadCheckedForSeparateBuild(t, srcPlain, CompilerConfig{DevBuild: true})
		bin1 := filepath.Join(t.TempDir(), "b1")
		used1, st1, err := buildNativeSeparate(context.Background(), f1, bin1, nil, cc, flags, linkFlags, storeRoot)
		if err != nil || !used1 {
			t.Fatalf("plain build failed: used=%v err=%v", used1, err)
		}
		f2 := loadCheckedForSeparateBuild(t, srcWithUserMap, CompilerConfig{DevBuild: true})
		bin2 := filepath.Join(t.TempDir(), "b2")
		used2, st2, err := buildNativeSeparate(context.Background(), f2, bin2, nil, cc, flags, linkFlags, storeRoot)
		if err != nil || !used2 {
			t.Fatalf("user Map[str, Ref[Node]] build failed: used=%v err=%v", used2, err)
		}
		if st2.StdCacheMisses != 0 || st2.StdCacheHits != len(st1.StdObjs) {
			t.Fatalf("user types leaked into std .o hash! st1=%+v st2=%+v", st1, st2)
		}
		if out, err := exec.Command(bin2).CombinedOutput(); err != nil {
			t.Fatalf("bin2 failed: %v\n%s", err, string(out))
		}
	})

	// Regression #3: extern "C" function used as first-class function value alongside std/*.o.
	t.Run("extern_c_fn_value", func(t *testing.T) {
		storeRoot := t.TempDir()
		src := `package main
import "std/strings"
extern "C" func labs(x i64) i64
func apply(f func(i64) i64, x i64) i64 { return f(x) }
func main() i64 {
	f := labs
	if strings.Contains("ok", "o") && apply(f, -9) == 9 { return 0 }
	return 1
}
`
		f := loadCheckedForSeparateBuild(t, src, CompilerConfig{DevBuild: true})
		bin := filepath.Join(t.TempDir(), "extfn")
		used, _, err := buildNativeSeparate(context.Background(), f, bin, nil, cc, flags, linkFlags, storeRoot)
		if err != nil || !used {
			t.Fatalf("extern C fn value build failed: used=%v err=%v", used, err)
		}
		if out, err := exec.Command(bin).CombinedOutput(); err != nil {
			t.Fatalf("extfn run failed: %v\n%s", err, string(out))
		}
	})

	// Regression #1: Parallel separate builds with different profiles in the same storeRoot never collide.
	t.Run("parallel_same_pkg_distinct_profiles", func(t *testing.T) {
		storeRoot := t.TempDir()
		srcA := `package main
import "std/strings"
func main() i64 {
	if strings.HasPrefix("alpha", "al") { return 0 }
	return 1
}
`
		srcB := `package main
import "std/strings"
func main() i64 {
	if strings.HasSuffix("omega", "ga") { return 0 }
	return 1
}
`
		fA := loadCheckedForSeparateBuild(t, srcA, CompilerConfig{DevBuild: true, ForceAtomicRC: false})
		fB := loadCheckedForSeparateBuild(t, srcB, CompilerConfig{DevBuild: true, ForceAtomicRC: true})
		binA := filepath.Join(t.TempDir(), "pA")
		binB := filepath.Join(t.TempDir(), "pB")
		errCh := make(chan error, 2)
		go func() {
			_, _, e := buildNativeSeparate(context.Background(), fA, binA, nil, cc, flags, linkFlags, storeRoot)
			errCh <- e
		}()
		go func() {
			_, _, e := buildNativeSeparate(context.Background(), fB, binB, nil, cc, flags, linkFlags, storeRoot)
			errCh <- e
		}()
		for i := 0; i < 2; i++ {
			if e := <-errCh; e != nil {
				t.Fatalf("parallel separate build failed: %v", e)
			}
		}
		if out, err := exec.Command(binA).CombinedOutput(); err != nil {
			t.Fatalf("binA failed: %v\n%s", err, string(out))
		}
		if out, err := exec.Command(binB).CombinedOutput(); err != nil {
			t.Fatalf("binB failed: %v\n%s", err, string(out))
		}
	})

	// Regression #4: Std interface upcasting to a user interface falls back safely to single-file.
	t.Run("std_iface_upcast_to_user_iface_fallback", func(t *testing.T) {
		storeRoot := t.TempDir()
		src := `package main
import "std/io"
import "std/errors"
type UserAny interface {}
type Dummy struct { n i64 }
func (d mut Dummy) Close() Result[Unit, errors.Error] {
	d.n = 1
	return Result[Unit, errors.Error].Ok(Unit{})
}
func main() i64 {
	var r = new(Dummy{n: 0})
	var c io.Closer = r
	var a UserAny = c
	_ = a
	return 0
}
`
		f := loadCheckedForSeparateBuild(t, src, CompilerConfig{DevBuild: true})
		bin := filepath.Join(t.TempDir(), "upcast_fb")
		used, _, err := buildNativeSeparate(context.Background(), f, bin, nil, cc, flags, linkFlags, storeRoot)
		if err != nil {
			t.Fatalf("unexpected error on fallback check: %v", err)
		}
		if used {
			t.Fatalf("expected fallback to single-file when std/io.Closer upcasts to user interface UserAny")
		}
		if err := buildNative(f, bin, nil); err != nil {
			t.Fatalf("single-file fallback buildNative failed: %v", err)
		}
		if out, err := exec.Command(bin).CombinedOutput(); err != nil {
			t.Fatalf("fallback binary failed: %v\n%s", err, string(out))
		}
	})

	// 5. Non-std imported package implementing a std interface (io.Writer) with Ref[Node]
	// must NEVER leak its methods/types into std_io's .o TU or change std_io's cache key.
	t.Run("imported_pkg_impl_std_iface_ref_node_no_leak", func(t *testing.T) {
		proj := t.TempDir()
		libDir := filepath.Join(proj, "mylib")
		if err := os.MkdirAll(libDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeLib := func(delta int) {
			libSrc := fmt.Sprintf(`package mylib
import "std/errors"
import "std/io"

type Node struct {
    v i64
}

func touch(n Ref[Node]) i64 {
    return n.v + %d
}

type Sink struct {
    n Ref[Node]
    total i64
}

func NewSink(v i64) Ref[Sink] {
    return new(Sink{n: new(Node{v: v}), total: 0})
}

func (s mut Sink) Write(data []u8) io.WriteResult {
    s.total = s.total + len(data) + touch(s.n)
    return io.WriteResult{N: len(data), Err: errors.OK()}
}
`, delta)
			if err := os.WriteFile(filepath.Join(libDir, "mylib.ao"), []byte(libSrc), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		mainSrc := `package main
import "std/io"
import "./mylib"

func main() i64 {
    var s Ref[mylib.Sink] = mylib.NewSink(10)
    var w io.Writer = s
    match io.WriteString(w, "hello") {
        Ok(n) => {
            if n != 5 {
                return 1
            }
        }
        Err(_) => {
            return 2
        }
    }
    return 0
}
`
		mainPath := filepath.Join(proj, "main.ao")
		if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
			t.Fatal(err)
		}

		store := t.TempDir()
		buildOnce := func(delta int, binName string) string {
			writeLib(delta)
			cfg := CompilerConfig{DevBuild: true}
			certs, clean, d, err := autoProveDepsKeyed(withCompilerConfig(context.Background(), cfg), mainPath, nil, "", nil, nil, nil)
			if err != nil || d != nil {
				t.Fatalf("autoProveDepsKeyed: err=%v diag=%+v", err, d)
			}
			defer clean()
			u, ld, err := loadUnitTrusted(mainPath, certs, nil, DepTrust{})
			if err != nil || ld != nil {
				t.Fatalf("loadUnitTrusted: err=%v diag=%+v", err, ld)
			}
			u.File.SetCfg(cfg)
			if cd := checkAndLower(u.File); cd != nil {
				t.Fatalf("checkAndLower: %+v", cd)
			}
			if _, _, pd := proveFileCtxWithCache(context.Background(), u.File, nil, false); pd != nil {
				t.Fatalf("proveFile: %+v", pd)
			}
			bin := filepath.Join(t.TempDir(), binName)
			used, stats, serr := buildNativeSeparate(context.Background(), u.File, bin, nil, cc, flags, linkFlags, store)
			if serr != nil || !used {
				t.Fatalf("buildNativeSeparate(delta=%d) failed: used=%v err=%v", delta, used, serr)
			}
			if out, rerr := exec.Command(bin).CombinedOutput(); rerr != nil {
				t.Fatalf("run(delta=%d) failed: %v\n%s", delta, rerr, string(out))
			}
			for _, obj := range stats.StdObjs {
				if strings.Contains(filepath.Base(obj), "std_io_") {
					return obj
				}
			}
			t.Fatalf("expected std_io object in StdObjs: %v", stats.StdObjs)
			return ""
		}

		ioObj1 := buildOnce(1, "p1")
		ioObj2 := buildOnce(2, "p2")
		if ioObj1 != ioObj2 {
			t.Fatalf("std_io cache key changed when mylib changed: %s vs %s", ioObj1, ioObj2)
		}
	})

	// 6. Std generic instantiated with a user type (`sync.RwLock[Ref[Node]].Write`) shares a
	// std File path AND a method name `.Write` with `io.Writer`; it must NOT leak into `std_io_*.o`.
	t.Run("std_generic_with_user_type_method_collision_no_leak", func(t *testing.T) {
		store := t.TempDir()
		buildCase := func(extraField string, binName string) string {
			src := fmt.Sprintf(`package main
import "std/bytes"
import "std/io"
import "std/sync"

type Node struct {
    v i64
    %s
}

func main() i64 {
    var rw = sync.RwLockNew[Node](Node{v: 42})
    rw.Write(Node{v: 99})
    var b Ref[bytes.Buffer] = bytes.NewBuffer(make([]u8, 0))
    var w io.Writer = b
    match io.WriteString(w, "hello") {
        Ok(n) => {
            if n != 5 { return 1 }
        }
        Err(_) => { return 2 }
    }
    var got Node = rw.Read()
    if got.v != 99 { return 3 }
    return 0
}
`, extraField)
			f := loadCheckedForSeparateBuild(t, src, CompilerConfig{DevBuild: true})
			bin := filepath.Join(t.TempDir(), binName)
			used, stats, serr := buildNativeSeparate(context.Background(), f, bin, nil, cc, flags, linkFlags, store)
			if serr != nil || !used {
				t.Fatalf("buildNativeSeparate(%s) failed: used=%v err=%v", binName, used, serr)
			}
			if out, rerr := exec.Command(bin).CombinedOutput(); rerr != nil {
				t.Fatalf("run(%s) failed: %v\n%s", binName, rerr, string(out))
			}
			for _, obj := range stats.StdObjs {
				if strings.Contains(filepath.Base(obj), "std_io_") {
					return obj
				}
			}
			t.Fatalf("expected std_io object in StdObjs: %v", stats.StdObjs)
			return ""
		}

		ioObj1 := buildCase("", "p1")
		ioObj2 := buildCase("extra i64", "p2")
		if ioObj1 != ioObj2 {
			t.Fatalf("std_io cache key changed when Node gained a field: %s vs %s", ioObj1, ioObj2)
		}
	})
}
