package main

import (
	"runtime"
	"strings"
	"testing"
)

func TestTimerSchedulerThousandScopeTimeoutsBoundedThreads(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX timer thread test requires Unix")
	}
	src := `package main

import "std/context"
import "std/sync"

func main(os OS) i64 {
    sp := os.spawn()
    clk := os.clock()
    io := os.io()
    root := context.CtxWithCancel()

    // 1. 1,000 sequential WithScopeTimeout calls with long deadlines that complete immediately:
    //    must share the single monotonic timer thread (never spawn 1,000 threads) and cancel cleanly!
    var i i64 = 0
    for i < 1000 {
        got := sync.WithScopeTimeout[i64](sp, clk, root, 60000, func(sc sync.TaskScope) i64 {
            return i + 1
        })
        assert(got == i + 1, "sequential WithScopeTimeout result")
        i++
    }

    // 2. Actual timeout expiry: short 30ms deadline cancels ctx and wakes blocked worker promptly
    var t0 i64 = clk.now_ms()
    expired := sync.WithScopeTimeout[bool](sp, clk, root, 30, func(sc sync.TaskScope) bool {
        _, _ = chan_recv(context.CtxDone(sc.Ctx()))
        return context.CtxIsDoneClock(sc.Ctx(), clk)
    })
    assert(expired, "short WithScopeTimeout expired and canceled context")
    assert(clk.now_ms() - t0 < 2000, "short timeout woke promptly")

    // 2b. Child task spawned in WithScopeTimeout whose body returns immediately must be canceled & joined cleanly
    child_exited := make(Mutex[bool], false)
    _ = sync.WithScopeTimeout[i64](sp, clk, root, 5000, func(sc sync.TaskScope) i64 {
        _ = sync.ScopeSpawn[i64](sc, func(c context.Context) i64 {
            _, _ = chan_recv(context.CtxDone(c))
            mutex_set(child_exited, true)
            return 0
        })
        return 1
    })
    assert(mutex_get(child_exited), "child task canceled and joined before timer_cancel and CtxPrune")

    // 3. 4 concurrent workers each running 25 WithScopeTimeout calls (100 concurrent scopes)
    var tids []i64 = make([]i64, 0)
    var w i64 = 0
    for w < 4 {
        wid := w
        tid := sp.run(func() i64 {
            var k i64 = 0
            var acc i64 = 0
            for k < 25 {
                v := sync.WithScopeTimeout[i64](sp, clk, root, 30000, func(sc sync.TaskScope) i64 {
                    return wid + k
                })
                acc = acc + v
                k++
            }
            return acc
        })
        push(mut tids, tid)
        w++
    }
    var j i64 = 0
    for j < len(tids) {
        _ = sp.join(tids[j])
        j++
    }

    // 4. Verify bounded OS timer thread count: strictly 1 shared timer thread across all 1,101 scopes!
    assert(clk.timer_thread_starts() == 1, "exactly 1 shared timer thread started across 1,101 scopes")

    _ = io.println("TIMER_1000_SCOPES_OK")
    return 0
}
`
	t.Run("ASan_UBSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
		if got != "TIMER_1000_SCOPES_OK" {
			t.Fatalf("ASan+UBSan: want TIMER_1000_SCOPES_OK, got %q", got)
		}
	})
	t.Run("TSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeTSanCCWrapper(t))
		if got != "TIMER_1000_SCOPES_OK" {
			t.Fatalf("TSan: want TIMER_1000_SCOPES_OK, got %q", got)
		}
	})
}

func TestTimerSchedulerCancelVsFireRaceTSan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX timer thread test requires Unix")
	}
	src := `package main

func main(os OS) i64 {
    clk := os.clock()
    io := os.io()

    // Schedule 200 short 0-3ms timers and race timer_cancel against firing.
    // Invariant: once timer_cancel(id) returns, the callback for id MUST NOT run afterward.
    var i i64 = 0
    for i < 200 {
        state := make(Mutex[i64], 0) // 0=initial, 1=fired, 2=canceled_barrier_passed
        delay := i % 4
        tid := clk.timer_schedule(delay, func() i64 {
            with mut s := state {
                assert(s == 0, "timer callback MUST NOT execute after timer_cancel returned!")
                s = 1
            }
            return 0
        })
        if (i % 3) == 0 {
            _ = clk.sleep_ms(1)
        }
        canceled := clk.timer_cancel(tid)
        with mut s := state {
            if canceled == 1 {
                assert(s == 0, "if timer_cancel returned 1, callback must not have run")
            }
            s = 2
        }
        i++
    }

    // Also verify a pending timer wakes a channel receive without false-positive deadlock!
    ch := make(Chan[i64], 1)
    _ = clk.timer_schedule(15, func() i64 {
        _ = chan_send(ch, 99)
        return 0
    })
    v, ok := chan_recv(ch)
    assert(ok && v == 99, "pending timer woke chan_recv without false deadlock")

    // Verify self-cancellation from inside a timer callback does not deadlock!
    done := make(Chan[i64], 1)
    id_box := make(Mutex[i64], 0)
    self_id := clk.timer_schedule(10, func() i64 {
        my_id := mutex_get(id_box)
        if my_id > 0 {
            _ = clk.timer_cancel(my_id)
        }
        _ = chan_send(done, 1)
        return 0
    })
    mutex_set(id_box, self_id)
    dv, dok := chan_recv(done)
    assert(dok && dv == 1, "self-cancel inside timer callback completed cleanly")

    _ = io.println("TIMER_RACE_OK")
    return 0
}
`
	t.Run("ASan_UBSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
		if got != "TIMER_RACE_OK" {
			t.Fatalf("ASan+UBSan: want TIMER_RACE_OK, got %q", got)
		}
	})
	t.Run("TSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeTSanCCWrapper(t))
		if got != "TIMER_RACE_OK" {
			t.Fatalf("TSan: want TIMER_RACE_OK, got %q", got)
		}
	})
}

func TestTimerSchedulerRejectsNonSendAndImpure(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantCode string
	}{
		{
			name: "nonsend_ref_capture_rejected_E112",
			src: `package main
type Box struct { v i64 }
func main(os OS) i64 {
    clk := os.clock()
    r := new(Box{v: 1})
    _ = clk.timer_schedule(10, func() i64 { return r.v })
    return 0
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "pure_func_cannot_schedule_timer_E106",
			src: `package main
pure func bad(clk Clock) i64 {
    return clk.timer_schedule(10, func() i64 { return 0 })
}
func main(os OS) i64 {
    return bad(os.clock())
}
`,
			wantCode: "E106_IMPURE_EFFECT",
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

	// CP3c C3: after a no-op pending timer fires and aion_threads_running drops to 0,
	// a blocked chan_recv on main must still be caught by the deadlock detector.
	if runtime.GOOS != "windows" {
		t.Run("noop_timer_still_detects_deadlock", func(t *testing.T) {
			deadlockSrc := `package main
func main(os OS) i64 {
    clk := os.clock()
    ch := make(Chan[i64], 1)
    _ = clk.timer_schedule(20, func() i64 { return 0 })
    v, _ := chan_recv(ch)
    return v
}
`
			out, errs, code := runM86Aion(t, deadlockSrc)
			if code == 0 || !strings.Contains(strings.ToLower(out+errs), "deadlock") {
				t.Fatalf("expected deadlock after no-op timer fired, got exit %d:\n%s%s", code, out, errs)
			}
		})
	}
}
