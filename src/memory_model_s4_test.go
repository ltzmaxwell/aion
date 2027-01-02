package main

import (
	"runtime"
	"testing"
)

// TestMemoryModelHappensBeforeTSan exercises the core cross-thread happens-before edges
// specified in SPEC.md §5.9 under both ASan+UBSan and TSan (see also timer_scheduler_test.go
// for the high-contention cancel-vs-fire timer race under TSan):
//  1. Spawn.run -> worker start and worker completion -> Spawn.join
//  2. Unbuffered Chan[T] handover (receive happens before send completes)
//  3. Buffered Chan[T] send -> receive, capacity bound (k-th recv -> (k+cap)-th send), and close -> drained receive
//  4. Mutex[T] unlock -> lock total order under multi-thread contention
//  5. Atomic Perceus RC + CoW detachment & final destruction across threads
//  6. Clock.timer_schedule -> fire and timer_cancel barrier
func TestMemoryModelHappensBeforeTSan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX thread sanitizer test requires Unix")
	}
	src := `package main

func main(os OS) i64 {
    sp := os.spawn()
    clk := os.clock()
    io := os.io()

    // 1. Spawn.run / Spawn.join + Atomic RC CoW detachment & final destruction across 4 workers
    var shared []i64 = make([]i64, 64)
    var k i64 = 0
    for k < 64 {
        shared[k] = k + 1
        k++
    }
    var tids []i64 = make([]i64, 0)
    var w i64 = 0
    for w < 4 {
        wid := w
        snap := shared
        tid := sp.run(func() i64 {
            // Detaches via CoW using atomic aion_rc_is_unique (ACQUIRE) + aion_rc_dec (ACQ_REL)
            var local []i64 = snap
            local[0] = local[0] + wid * 100
            return local[0] + local[63]
        })
        push(mut tids, tid)
        w++
    }
    var join_sum i64 = 0
    var j i64 = 0
    for j < len(tids) {
        join_sum = join_sum + sp.join(tids[j])
        j++
    }
    // Original shared slice must be untouched by worker CoW detachments.
    assert(shared[0] == 1 && shared[63] == 64, "parent slice untouched after worker CoW")
    // 4*(1+64) + (0+100+200+300) = 260 + 600 = 860
    assert(join_sum == 860, "spawn/join sum mismatch")

    // 2. Unbuffered Chan[T] handover: receive happens before send returns
    sync_ch := make(Chan[str], 0)
    pre_recv_flag := make(Mutex[i64], 0)
    sender := sp.run(func() i64 {
        _ = chan_send(sync_ch, "handover-" + "payload")
        // Unbuffered receive MUST happen before chan_send returns, so pre_recv_flag
        // written by main before chan_recv MUST already be 5 here.
        seen := mutex_get(pre_recv_flag)
        assert(seen == 5, "unbuffered handover: receive must happen before send returns")
        return seen
    })
    _ = clk.sleep_ms(20)
    _ = mutex_set(pre_recv_flag, 5)
    msg, ok := chan_recv(sync_ch)
    assert(ok && msg == "handover-payload", "unbuffered handover payload")
    assert(sp.join(sender) == 5, "sender observed pre-recv state after unbuffered handover")

    // 3. Buffered Chan[T] capacity bound (cap=2: 1st recv -> 3rd send completes),
    //    send -> recv, and close -> drained recv
    buf_ch := make(Chan[i64], 2)
    sent3 := make(Mutex[i64], 0)
    prod := sp.run(func() i64 {
        _ = chan_send(buf_ch, 1)
        _ = chan_send(buf_ch, 2)
        // Buffer is full (cap == 2); 3rd send MUST block until main performs the 1st receive.
        _ = chan_send(buf_ch, 3)
        _ = mutex_set(sent3, 1)
        var i i64 = 4
        for i <= 20 {
            _ = chan_send(buf_ch, i)
            i++
        }
        chan_close(buf_ch)
        return 0
    })
    _ = clk.sleep_ms(20)
    assert(mutex_get(sent3) == 0, "3rd send on cap=2 channel must block before 1st receive")
    var total i64 = 0
    for true {
        v, more := chan_recv(buf_ch)
        if !more {
            break
        }
        total = total + v
    }
    assert(sp.join(prod) == 0, "producer join")
    assert(mutex_get(sent3) == 1, "3rd send completed after 1st receive")
    assert(total == 210, "buffered channel drained sum 1..20")

    // 4. Mutex[T] total acquisition order under 4-thread contention (4 * 250 = 1000)
    counter := make(Mutex[i64], 0)
    var mtids []i64 = make([]i64, 0)
    var mw i64 = 0
    for mw < 4 {
        tid := sp.run(func() i64 {
            var c i64 = 0
            for c < 250 {
                with mut n := counter {
                    n = n + 1
                }
                c++
            }
            return 0
        })
        push(mut mtids, tid)
        mw++
    }
    var mj i64 = 0
    for mj < len(mtids) {
        _ = sp.join(mtids[mj])
        mj++
    }
    assert(mutex_get(counter) == 1000, "mutex total order counter")

    // 5. Monotonic timer schedule -> fire and cancel barrier
    t_ch := make(Chan[i64], 1)
    _ = clk.timer_schedule(10, func() i64 {
        _ = chan_send(t_ch, 77)
        return 0
    })
    tv, tok := chan_recv(t_ch)
    assert(tok && tv == 77, "timer schedule -> fire edge")

    canceled_id := clk.timer_schedule(5000, func() i64 { return 0 })
    assert(clk.timer_cancel(canceled_id) == 1, "long timer canceled before firing")
    assert(clk.timer_cancel(canceled_id) == 0, "second cancel returns 0 without running callback")

    _ = io.println("MEM_MODEL_S4_OK")
    return 0
}
`
	t.Run("ASan_UBSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
		if got != "MEM_MODEL_S4_OK" {
			t.Fatalf("ASan+UBSan: want MEM_MODEL_S4_OK, got %q", got)
		}
	})
	t.Run("TSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeTSanCCWrapper(t))
		if got != "MEM_MODEL_S4_OK" {
			t.Fatalf("TSan: want MEM_MODEL_S4_OK, got %q", got)
		}
	})
}
