package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func runM86Aion(t *testing.T, src string, extraArgs ...string) (string, string, int) {
	t.Helper()
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"run", "--strict-caps"}, extraArgs...)
	args = append(args, mainPath)
	return runAionc(t, dir, args...)
}

func runM86AionSan(t *testing.T, src string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("ASan/UBSan wrapper requires Unix clang")
	}
	ccSan, err := filepath.Abs(filepath.Join("..", "scripts", "cc_san.sh"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CC", ccSan)
	t.Setenv("ASAN_OPTIONS", "detect_leaks=0")
	t.Setenv("UBSAN_OPTIONS", "print_stacktrace=1:halt_on_error=1")
	out, errs, code := runM86Aion(t, src)
	if code != 0 {
		t.Fatalf("ASan+UBSan run failed (exit %d):\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
	return strings.TrimSpace(out)
}

func TestM86StructuredConcurrencyWithScopeAndErrGroup(t *testing.T) {
	src := `package main

import "std/context"
import "std/errors"
import "std/sync"

func early_exit_unread_str(sp Spawn, parent context.Context) Result[str, errors.Error] {
    return sync.WithScope[Result[str, errors.Error]](sp, parent, func(sc sync.TaskScope) Result[str, errors.Error] {
        h := sync.ScopeSpawn[str](sc, func(c context.Context) str {
            return "heap-allocated-unread-payload-" + i64_to_str(42)
        })?
        _ = h
        return Result[str, errors.Error].Err(errors.Invalid("early-bail"))
    })
}

func main(os OS) i64 {
    sp := os.spawn()
    clk := os.clock()
    io := os.io()
    root := context.CtxWithCancel()

    // 1. WithScope + double-Await returns Err + escaped TaskScope refuses spawn
    sc_dead := sync.WithScope[sync.TaskScope](sp, root, func(sc sync.TaskScope) sync.TaskScope {
        return sc
    })
    assert(sc_dead.IsClosed(), "escaped scope must be closed")
    match sync.ScopeSpawn[i64](sc_dead, func(c context.Context) i64 { return 1 }) {
        Ok(_) => { assert(false, "spawn on closed scope must fail") }
        Err(_) => {}
    }
    res1 := sync.WithScope[Result[str, errors.Error]](sp, root, func(sc sync.TaskScope) Result[str, errors.Error] {
        h := sync.ScopeSpawn[str](sc, func(c context.Context) str {
            return "ok-value"
        })?
        v := h.Await()?
        match h.Await() {
            Ok(_) => { assert(false, "second Await must fail") }
            Err(_) => {}
        }
        return Result[str, errors.Error].Ok(v)
    })
    match res1 {
        Ok(s) => { assert(s == "ok-value", "res1") }
        Err(_) => { assert(false, "res1 err") }
    }

    // 2. Early ? return with unread str result -> 0 leaks, root pruned
    match early_exit_unread_str(sp, root) {
        Ok(_) => { assert(false, "expected early-bail") }
        Err(e) => { assert(e.Msg == "early-bail", "early-bail msg") }
    }
    assert(context.CtxNodeCount(root) == 1, "root table pruned")

    // 3. WithErrGroup[str] preserves deterministic submission order
    res3 := sync.WithErrGroup[str](sp, root, func(g sync.ErrGroup[str]) Result[Unit, errors.Error] {
        sync.ErrGroupGo[str](g, func(c context.Context) Result[str, errors.Error] {
            clk.sleep_ms(15)
            return Result[str, errors.Error].Ok("slow-first")
        })?
        sync.ErrGroupGo[str](g, func(c context.Context) Result[str, errors.Error] {
            return Result[str, errors.Error].Ok("fast-second")
        })?
        return Result[Unit, errors.Error].Ok(Unit{})
    })
    match res3 {
        Ok(xs) => { assert(len(xs) == 2 && xs[0] == "slow-first" && xs[1] == "fast-second", "order") }
        Err(_) => { assert(false, "res3 failed") }
    }

    // 4. Fail-fast ErrGroup: failure wakes blocked sibling & root-cause error wins
    started := make(Chan[i64], 1)
    res4 := sync.WithErrGroup[i64](sp, root, func(g sync.ErrGroup[i64]) Result[Unit, errors.Error] {
        sync.ErrGroupGo[i64](g, func(c context.Context) Result[i64, errors.Error] {
            _ = chan_send(started, 1)
            never := make(Chan[i64], 1)
            _ = chan_select(3000, context.CtxDone(c), never)
            return Result[i64, errors.Error].Err(errors.Invalid("canceled-sibling"))
        })?
        sync.ErrGroupGo[i64](g, func(c context.Context) Result[i64, errors.Error] {
            _, _ = chan_recv(started)
            return Result[i64, errors.Error].Err(errors.Invalid("root-cause-boom"))
        })?
        return Result[Unit, errors.Error].Ok(Unit{})
    })
    match res4 {
        Ok(_) => { assert(false, "res4 must fail") }
        Err(e) => { assert(e.Msg == "root-cause-boom", "first error wins") }
    }

    // 5. ErrGroup setup error cancels & joins already-spawned workers cleanly
    started2 := make(Chan[i64], 1)
    res5 := sync.WithErrGroup[i64](sp, root, func(g sync.ErrGroup[i64]) Result[Unit, errors.Error] {
        sync.ErrGroupGo[i64](g, func(c context.Context) Result[i64, errors.Error] {
            _ = chan_send(started2, 1)
            never := make(Chan[i64], 1)
            _ = chan_select(3000, context.CtxDone(c), never)
            return Result[i64, errors.Error].Ok(0)
        })?
        _, _ = chan_recv(started2)
        return Result[Unit, errors.Error].Err(errors.Invalid("setup-abort"))
    })
    match res5 {
        Ok(_) => { assert(false, "res5 must fail") }
        Err(e) => { assert(e.Msg == "setup-abort", "setup err returned") }
    }

    // 6. WithErrGroupTimeout actively cancels a worker blocked on chan_select(-1, CtxDone(c), never)
    res6 := sync.WithErrGroupTimeout[i64](sp, clk, root, 25, func(g sync.ErrGroup[i64]) Result[Unit, errors.Error] {
        sync.ErrGroupGo[i64](g, func(c context.Context) Result[i64, errors.Error] {
            never := make(Chan[i64], 1)
            idx := chan_select(-1, context.CtxDone(c), never)
            assert(idx == 0, "timeout watchdog woke blocked worker")
            return Result[i64, errors.Error].Err(errors.Timeout("worker timed out"))
        })?
        return Result[Unit, errors.Error].Ok(Unit{})
    })
    match res6 {
        Ok(_) => { assert(false, "res6 must time out") }
        Err(e) => { assert(errors.IsCode(e, errors.ERR_TIMEOUT), "timeout error propagated") }
    }
    assert(context.CtxNodeCount(root) == 1, "root table pruned after WithErrGroupTimeout")

    // 7. 5000 short-lived scoped children leave root table empty (node count == 1)
    var i i64 = 0
    for i < 5000 {
        v := context.WithChildCancel[i64](root, func(c context.Context) i64 {
            return 1
        })
        assert(v == 1, "scoped child")
        i++
    }
    assert(context.CtxNodeCount(root) == 1, "5000 children pruned")

    io.println("STRUCTURED_OK")
    return 0
}
`
	if got := runM86AionSan(t, src); got != "STRUCTURED_OK" {
		t.Fatalf("want STRUCTURED_OK, got %q", got)
	}
}

func TestM86CapSharedFSParitySystemAndMemFS(t *testing.T) {
	workDir := t.TempDir()
	// Create a symlink escape target inside workDir for SystemFS O_NOFOLLOW verification.
	if runtime.GOOS != "windows" {
		_ = os.Symlink("/etc/hosts", filepath.Join(workDir, "evil_link.txt"))
	}
	escapedDir := strings.ReplaceAll(workDir, `\`, `\\`)
	src := `package main

import "std/cap"
import "std/errors"

func run_shared_fs_contract(f cap.FSCap) Result[Unit, errors.Error] {
    cap.WriteStr(f, "./alpha.txt", "hello-cap")?
    assert(f.Exists("alpha.txt"), "alpha exists")
    got := cap.ReadStr(f, "./alpha.txt")?
    assert(got == "hello-cap", "read back alpha")

    cap.WriteStr(f, "beta.txt", "second")?
    // Nested path auto-creates parent dirs identically in SystemFS and MemFS
    cap.WriteStr(f, "nested/sub/item.txt", "deep-val")?
    got_deep := cap.ReadStr(f, "nested/sub/item.txt")?
    assert(got_deep == "deep-val", "nested write+read parity")
    entries := f.ListDir(".")?
    var found_alpha bool = false
    var found_beta bool = false
    var i i64 = 0
    for i < len(entries) {
        if entries[i] == "alpha.txt" { found_alpha = true }
        if entries[i] == "beta.txt" { found_beta = true }
        i++
    }
    assert(found_alpha && found_beta, "ListDir contains both files")

    f.Remove("alpha.txt")?
    assert(!f.Exists("alpha.txt"), "alpha removed")
    match f.Remove("alpha.txt") {
        Ok(_) => { assert(false, "second remove must fail") }
        Err(_) => {}
    }

    // Identical path confinement rejection on both SystemFS and MemFS
    match f.ReadBytes("") {
        Ok(_) => { assert(false, "empty path") }
        Err(_) => {}
    }
    match f.ReadBytes("/etc/passwd") {
        Ok(_) => { assert(false, "abs path") }
        Err(_) => {}
    }
    match f.ReadBytes("../escape.txt") {
        Ok(_) => { assert(false, ".. path") }
        Err(_) => {}
    }
    match f.WriteBytes("sub/../escape.txt", str_to_bytes("x")) {
        Ok(_) => { assert(false, "nested ..") }
        Err(_) => {}
    }
    match f.ReadBytes("a\\b.txt") {
        Ok(_) => { assert(false, "backslash rejected on both") }
        Err(_) => {}
    }
    return Result[Unit, errors.Error].Ok(Unit{})
}

func use_all_system_caps(clk cap.ClockCap, rng cap.RandCap, io cap.IOCap) i64 {
    t0 := clk.NowMs()
    assert(t0 >= 0, "now >= 0")
    clk.SleepMs(0)
    r := rng.Range(10, 20)
    assert(r >= 10 && r < 20, "range bounds")
    io.Println("SYS_CAPS_OK")
    return r
}

func main(os OS) i64 {
    // 1. Run identical FSCap contract suite against MemFS AND real SystemFS
    mfs := cap.MemFSNew()
    match run_shared_fs_contract(mfs) {
        Ok(_) => {}
        Err(e) => { assert(false, "MemFS failed: " + e.Msg) }
    }

    sfs := cap.SystemFSNew(os.dir("` + escapedDir + `"))
    match run_shared_fs_contract(sfs) {
        Ok(_) => {}
        Err(e) => { assert(false, "SystemFS failed: " + e.Msg) }
    }

    // 2. SystemClock / SystemRand / SystemIO satisfy contracted interfaces cleanly (0 leaks)
    _ = use_all_system_caps(
        cap.SystemClockNew(os.clock()),
        cap.SystemRandNew(os.rand_seeded(99)),
        cap.SystemIONew(os.io()),
    )
    return 0
}
`
	if got := runM86AionSan(t, src); got != "SYS_CAPS_OK" {
		t.Fatalf("want SYS_CAPS_OK, got %q", got)
	}

	// 3. Symlink escape on SystemFS must fail closed at runtime via kernel O_NOFOLLOW confinement.
	if runtime.GOOS != "windows" {
		symSrc := `package main
import "std/cap"
func main(os OS) i64 {
    sfs := cap.SystemFSNew(os.dir("` + escapedDir + `"))
    match sfs.ReadBytes("evil_link.txt") {
        Ok(_) => { return 0 }
        Err(_) => { return 2 }
    }
}
`
		out, errs, code := runM86Aion(t, symSrc)
		if code == 0 {
			t.Fatalf("symlink escape must fail closed, got exit 0:\n%s%s", out, errs)
		}
		if code != 2 && !strings.Contains(out+errs, "symlink") && !strings.Contains(out+errs, "capability violation") {
			t.Fatalf("unexpected symlink escape failure (exit %d):\n%s%s", code, out, errs)
		}
	}
}

func TestM86CapSecurityBoundaries(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantCode string
	}{
		{
			name: "pure func cannot call ClockCap interface",
			src: `package main
import "std/cap"
pure func bad(c cap.ClockCap) i64 {
    return c.NowMs()
}
func main(os OS) i64 {
    return bad(cap.FakeClockNew(0))
}
`,
			wantCode: "E106_IMPURE_EFFECT",
		},
		{
			name: "non-Send interface is !Send across Spawn",
			src: `package main
type NonSendClock interface {
    NowMs() i64
}
type DummyClock struct { v i64 }
func (d DummyClock) NowMs() i64 { return d.v }
func launch(sp Spawn, c NonSendClock) i64 {
    return sp.run(func() i64 { return c.NowMs() })
}
func main(os OS) i64 {
    sp := os.spawn()
    tid := launch(sp, DummyClock{v: 0})
    return sp.join(tid)
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "cannot forge SystemClock without OS Clock ticket",
			src: `package main
import "std/cap"
func main(os OS) i64 {
    var s cap.SystemClock = cap.SystemClock{}
    return s.NowMs()
}
`,
			wantCode: "E107_CAPABILITY_FORGE",
		},
		{
			name: "cannot smuggle capability closure into WithChildCancel",
			src: `package main
import "std/context"
func main(os OS) i64 {
    io := os.io()
    root := context.CtxWithCancel()
    return context.WithChildCancel[i64](root, func(c context.Context) i64 {
        io.println("smuggled")
        return 0
    })
}
`,
			wantCode: "E107_CAPABILITY_MISSING",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, errs, code := runM86Aion(t, tc.src)
			all := out + errs
			if code == 0 || !strings.Contains(all, tc.wantCode) {
				t.Fatalf("want %s (nonzero exit), got exit %d:\n%s", tc.wantCode, code, all)
			}
		})
	}

	// Positive control: WithChildCancelEnv explicitly carries capability authority and passes --strict-caps.
	okSrc := `package main
import "std/cap"
import "std/context"
func main(os OS) i64 {
    io := os.io()
    root := context.CtxWithCancel()
    fc := cap.FakeClockNew(5)
    sp := os.spawn()
    // Concrete FakeClock and polymorphic Send ClockCap both cross Spawn cleanly!
    tid := sp.run(func() i64 { return fc.Advance(10) })
    got := sp.join(tid)
    assert(got == 15, "FakeClock is Send")
    var clkIface cap.ClockCap = fc
    tid2 := sp.run(func() i64 { return clkIface.NowMs() })
    assert(sp.join(tid2) == 15, "ClockCap interface is Send")
    res := context.WithChildCancelEnv[IO, i64](root, io, func(c context.Context, out IO) i64 {
        out.println("ENV_CAP_OK")
        return 0
    })
    return res
}
`
	out, errs, code := runM86Aion(t, okSrc)
	if code != 0 || strings.TrimSpace(out) != "ENV_CAP_OK" {
		t.Fatalf("positive control failed (exit %d):\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
}

func TestM86ViperCapBehavioralSubtypingEmitted(t *testing.T) {
	capDir := filepath.Join("stdlib", "cap")
	certs, clean, d, err := autoProveDeps(capDir, nil)
	if err != nil {
		t.Fatalf("autoProveDeps: %v", err)
	}
	if d != nil {
		t.Fatalf("autoProveDeps diag: %s: %s", d.ErrorCode, d.Message)
	}
	t.Cleanup(clean)

	u, d, err := loadUnit(capDir, certs)
	if err != nil {
		t.Fatalf("loadUnit: %v", err)
	}
	if d != nil {
		t.Fatalf("loadUnit diag: %s: %s", d.ErrorCode, d.Message)
	}
	if d := checkAndLowerCaps(u.File, false); d != nil {
		t.Fatalf("checkAndLowerCaps: %s: %s", d.ErrorCode, d.Message)
	}
	vprSrc, err := emitViper(u.File)
	if err != nil {
		t.Fatalf("emitViper: %v", err)
	}
	wantMethods := []string{
		"__iface_refines_ClockCap_SystemClock_NowMs",
		"__iface_refines_ClockCap_FakeClock_NowMs",
		"__iface_refines_ClockCap_SystemClock_SleepMs",
		"__iface_refines_ClockCap_FakeClock_SleepMs",
		"__iface_refines_RandCap_SystemRand_Range",
		"__iface_refines_RandCap_FakeRand_Range",
	}
	for _, want := range wantMethods {
		if !strings.Contains(vprSrc, want) {
			t.Errorf("missing Viper Liskov refinement method %q in std/cap VPR output", want)
		}
	}
}
