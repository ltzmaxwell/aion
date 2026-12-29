package main

import (
	"aionc/internal/cruntime"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNetPollerMultiClientAndNonBlocking(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix domain socket poller test requires Unix")
	}
	sockDir := t.TempDir()
	escapedDir := strings.ReplaceAll(sockDir, "\\", "\\\\")

	src := `package main

import "std/errors"
import "std/net"

func run_multi(n Net, d Dir, sp Spawn, io IO) Result[Unit, errors.Error] {
    // 1. Create Unix listener + Poller
    var lfd i64 = n.unix_listen(d, "poll.sock")
    assert(lfd > 0, "unix_listen succeeded")
    assert(n.set_nonblocking(lfd, true) == 0, "set_nonblocking on listener")
    // Non-blocking try_accept with no client must return 0 (WouldBlock / EAGAIN), not block!
    assert(n.try_accept(lfd) == 0, "empty non-blocking try_accept returns WouldBlock (0)")

    poller := net.PollerNew(n)?
    poller.Add(lfd, net.POLL_READ)?

    // 2. Create 3 full-duplex socket pairs; register server ends in Poller (non-blocking)
    //    and spawn 3 concurrent client threads writing & reading echoes.
    var ctids []i64 = make([]i64, 0)
    var ci i64 = 0
    for ci < 3 {
        idx := ci
        pair := net.SocketPair(n)?
        sfd := pair[0]
        cfd := pair[1]
        assert(n.set_nonblocking(sfd, true) == 0, "server fd nonblocking")
        // Verify empty non-blocking TryReadFd returns WouldBlock without blocking!
        tr0 := net.TryReadFd(n, sfd, 64)
        assert(tr0.WouldBlock && !tr0.EOF, "empty non-blocking TryReadFd returns WouldBlock")
        poller.Add(sfd, net.POLL_READ)?
        tid := sp.run(func() i64 {
            msg := "msg-" + i64_to_str(idx)
            wn := n.write(cfd, msg)
            assert(wn == len(msg), "client wrote full msg")
            resp := n.read(cfd, 64)
            assert(resp == "echo:" + msg, "client received echo")
            _ = n.close(cfd)
            return 1
        })
        push(mut ctids, tid)
        ci++
    }

    // 3. Single event-loop thread reads all 3 ready server sockets via non-blocking TryReadFd, echoes back
    var echoed i64 = 0
    var loops i64 = 0
    for echoed < 3 && loops < 200 {
        loops++
        evs := poller.Wait(16, 100)?
        var ei i64 = 0
        for ei < len(evs) {
            ev := evs[ei]
            if ev.Fd > 0 && ev.Fd != lfd {
                tr := net.TryReadFd(n, ev.Fd, 64)
                if !tr.WouldBlock && !tr.EOF && len(tr.Data) > 0 {
                    reply := str_to_bytes("echo:" + bytes_to_str(tr.Data))
                    tw := net.TryWriteFd(n, ev.Fd, reply)
                    assert(!tw.WouldBlock && tw.N == len(reply), "echo write succeeded")
                    // Exercise Mod + Del cleanly
                    poller.Mod(ev.Fd, net.POLL_READ | net.POLL_WRITE)?
                    poller.Del(ev.Fd)?
                    _ = n.close(ev.Fd)
                    echoed++
                }
            }
            ei++
        }
    }
    assert(echoed == 3, "all 3 clients echoed via poller")

    var j i64 = 0
    for j < len(ctids) {
        assert(sp.join(ctids[j]) == 1, "client joined cleanly")
        j++
    }
    _ = n.close(lfd)
    poller.Close()?
    _ = io.println("POLLER_MULTI_OK")
    return Result[Unit, errors.Error].Ok(Unit{})
}

func main(os OS) i64 {
    match run_multi(os.net(), os.dir("` + escapedDir + `"), os.spawn(), os.io()) {
        Ok(_) => { return 0 }
        Err(e) => {
            assert(false, "run_multi failed: " + e.Msg)
            return 1
        }
    }
}
`
	t.Run("ASan_UBSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
		if got != "POLLER_MULTI_OK" {
			t.Fatalf("ASan+UBSan: want POLLER_MULTI_OK, got %q", got)
		}
	})
	t.Run("TSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeTSanCCWrapper(t))
		if got != "POLLER_MULTI_OK" {
			t.Fatalf("TSan: want POLLER_MULTI_OK, got %q", got)
		}
	})
}

func TestNetPollerCrossThreadWake(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("poller test requires Unix")
	}
	src := `package main

import "std/errors"
import "std/net"

func run_wake(n Net, clk Clock, sp Spawn, io IO) Result[Unit, errors.Error] {
    poller := net.PollerNew(n)?
    started := make(Chan[i64], 1)
    tid := sp.run(func() i64 {
        _ = chan_send(started, 1)
        var t0 i64 = clk.now_ms()
        match poller.Wait(8, 5000) {
            Ok(evs) => {
                var elapsed i64 = clk.now_ms() - t0
                assert(elapsed < 3000, "Wait woke promptly instead of timing out")
                var saw_wake bool = false
                var i i64 = 0
                for i < len(evs) {
                    if (evs[i].Events & net.POLL_WAKE) != 0 {
                        saw_wake = true
                    }
                    i++
                }
                assert(saw_wake, "Wait observed POLL_WAKE event")
            }
            Err(e) => { assert(false, "Wait failed: " + e.Msg) }
        }
        return 1
    })

    _, _ = chan_recv(started)
    _ = clk.sleep_ms(30)
    poller.Wake()?
    assert(sp.join(tid) == 1, "waiter thread exited cleanly")
    poller.Close()?
    _ = io.println("POLLER_WAKE_OK")
    return Result[Unit, errors.Error].Ok(Unit{})
}

func main(os OS) i64 {
    match run_wake(os.net(), os.clock(), os.spawn(), os.io()) {
        Ok(_) => { return 0 }
        Err(e) => {
            assert(false, "run_wake failed: " + e.Msg)
            return 1
        }
    }
}
`
	t.Run("ASan_UBSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
		if got != "POLLER_WAKE_OK" {
			t.Fatalf("ASan+UBSan: want POLLER_WAKE_OK, got %q", got)
		}
	})
	t.Run("TSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeTSanCCWrapper(t))
		if got != "POLLER_WAKE_OK" {
			t.Fatalf("TSan: want POLLER_WAKE_OK, got %q", got)
		}
	})
}

func TestNetPollerStaleFdReuseAndHandleSafety(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("poller test requires Unix")
	}

	src := `package main

import "std/errors"
import "std/net"

func run_reuse(n Net, io IO) Result[Unit, errors.Error] {
    poller := net.PollerNew(n)?

    // Open pair #1, register s1 in poller, then close s1 WITHOUT calling Del
    p1 := net.SocketPair(n)?
    s1 := p1[0]
    c1 := p1[1]
    poller.Add(s1, net.POLL_READ)?
    _ = n.close(s1)
    _ = n.close(c1)

    // Immediately open pair #2 (OS & generational table reuse slot/fd with bumped generation)
    p2 := net.SocketPair(n)?
    s2 := p2[0]
    c2 := p2[1]
    assert(s2 != s1, "generational handle changed on reuse")
    _ = n.write(c2, "fresh-data")

    // Wait: even if OS kqueue/epoll had any stale notification for old fd, revalidation MUST NOT deliver s1!
    evs1 := poller.Wait(16, 40)?
    var i i64 = 0
    for i < len(evs1) {
        assert(evs1[i].Fd != s1, "stale closed handle s1 must NEVER be delivered")
        i++
    }

    // Register s2 explicitly and confirm s2 IS delivered cleanly
    poller.Add(s2, net.POLL_READ)?
    var saw_s2 bool = false
    evs2 := poller.Wait(16, 200)?
    var k i64 = 0
    for k < len(evs2) {
        if evs2[k].Fd == s2 {
            saw_s2 = true
        }
        assert(evs2[k].Fd != s1, "s1 still never delivered")
        k++
    }
    assert(saw_s2, "live s2 delivered cleanly")

    _ = n.close(s2)
    _ = n.close(c2)
    poller.Close()?
    _ = io.println("POLLER_REUSE_SAFE_OK")
    return Result[Unit, errors.Error].Ok(Unit{})
}

func main(os OS) i64 {
    match run_reuse(os.net(), os.io()) {
        Ok(_) => { return 0 }
        Err(e) => {
            assert(false, "run_reuse failed: " + e.Msg)
            return 1
        }
    }
}
`
	got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
	if got != "POLLER_REUSE_SAFE_OK" {
		t.Fatalf("want POLLER_REUSE_SAFE_OK, got %q", got)
	}

	// Forged poller handle must trap cleanly
	forgedSrc := `package main
func main(os OS) i64 {
    n := os.net()
    _ = n.poller_wake(123456)
    return 0
}
`
	out, errs, code := runM86Aion(t, forgedSrc)
	if code == 0 || !strings.Contains(out+errs, "invalid or closed poller handle") {
		t.Fatalf("forged poller handle must trap, got exit %d:\n%s%s", code, out, errs)
	}
}

func TestNetPollerSandboxAndCapabilityGuards(t *testing.T) {
	// 1. Verify Linux seccomp allowlist includes epoll + eventfd2 + FIONBIO under AION_SANDBOX_ALLOW_NET
	for _, sym := range []string{"__NR_epoll_create1", "__NR_epoll_ctl", "__NR_epoll_pwait", "__NR_eventfd2", "FIONBIO"} {
		if !strings.Contains(cruntime.SandboxOS, sym) {
			t.Fatalf("expected cruntime.SandboxOS to whitelist %s", sym)
		}
	}

	// 2. Pure function cannot call PollerNew (E106_IMPURE_EFFECT)
	pureSrc := `package main
import "std/net"
pure func bad(n Net) i64 {
    _ = net.PollerNew(n)
    return 0
}
func main(os OS) i64 {
    return bad(os.net())
}
`
	out, errs, code := runM86Aion(t, pureSrc)
	if code == 0 || !strings.Contains(out+errs, "E106_IMPURE_EFFECT") {
		t.Fatalf("expected E106_IMPURE_EFFECT, got exit %d:\n%s%s", code, out, errs)
	}

	// 3. Sandbox mode without AION_SANDBOX_ALLOW_NET must fail closed on poller_new()
	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	cPath := filepath.Join(dir, "main.c")
	binPath := filepath.Join(dir, "main")
	sandboxSrc := `package main
func main(os OS) i64 {
    n := os.net()
    _ = n.poller_new()
    return 0
}
`
	f, pdiag := parseFile("sandbox_poller.ao", sandboxSrc)
	if pdiag != nil {
		t.Fatalf("parseFile failed: %s", pdiag.Message)
	}
	if cdiag := checkFile(f); cdiag != nil {
		t.Fatalf("checkFile failed: %s (%s)", cdiag.ErrorCode, cdiag.Message)
	}
	cout, cerr := genC(f)
	if cerr != nil {
		t.Fatalf("genC failed: %v", cerr)
	}
	if err := os.WriteFile(cPath, []byte(cout), 0o600); err != nil {
		t.Fatal(err)
	}
	cc := exec.Command("cc", "-std=c11", "-DAION_SANDBOX_MODE", cPath, "-o", binPath, "-lpthread", "-lm")
	if b, err := cc.CombinedOutput(); err != nil {
		t.Fatalf("cc sandbox binary failed: %v\n%s", err, string(b))
	}
	runOut, runErr := exec.Command(binPath).CombinedOutput()
	if runErr == nil || !strings.Contains(string(runOut), "sandbox violation: net capability denied") {
		t.Fatalf("expected sandbox violation on poller_new without ALLOW_NET, got err=%v out=%q", runErr, string(runOut))
	}
}

func TestNetPollerConcurrentCloseMultipleWaiters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("poller test requires Unix")
	}
	// Exercises CP3b C1/C2/C3: closing a Poller while 2 threads block in Wait(-1)
	// and a 3rd thread rapidly opens/closes socketpairs must wake BOTH waiters cleanly
	// with zero fd-reuse corruption, zero TSan races, and zero leaks.
	src := `package main

import "std/errors"
import "std/net"

func run_close_race(n Net, clk Clock, sp Spawn, io IO) Result[Unit, errors.Error] {
    var round i64 = 0
    for round < 10 {
        poller := net.PollerNew(n)?
        ready := make(Chan[i64], 2)
        t1 := sp.run(func() i64 {
            _ = chan_send(ready, 1)
            _ = poller.Wait(8, -1)
            return 1
        })
        t2 := sp.run(func() i64 {
            _ = chan_send(ready, 1)
            _ = poller.Wait(8, -1)
            return 1
        })
        churn_stop := make(Chan[i64], 1)
        t3 := sp.run(func() i64 {
            var k i64 = 0
            for k < 20 {
                if chan_select(0, churn_stop) == 0 {
                    break
                }
                match net.SocketPair(n) {
                    Ok(pair) => {
                        _ = n.close(pair[0])
                        _ = n.close(pair[1])
                    }
                    Err(_) => {}
                }
                k++
            }
            return 1
        })
        _, _ = chan_recv(ready)
        _, _ = chan_recv(ready)
        _ = clk.sleep_ms(10)
        poller.Close()?
        assert(sp.join(t1) == 1, "waiter 1 exited on close")
        assert(sp.join(t2) == 1, "waiter 2 exited on close")
        _ = chan_close(churn_stop)
        assert(sp.join(t3) == 1, "churn thread exited")
        round++
    }
    _ = io.println("POLLER_CLOSE_MULTI_OK")
    return Result[Unit, errors.Error].Ok(Unit{})
}

func main(os OS) i64 {
    match run_close_race(os.net(), os.clock(), os.spawn(), os.io()) {
        Ok(_) => { return 0 }
        Err(e) => {
            assert(false, "run_close_race failed: " + e.Msg)
            return 1
        }
    }
}
`
	t.Run("ASan_UBSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
		if got != "POLLER_CLOSE_MULTI_OK" {
			t.Fatalf("ASan+UBSan: want POLLER_CLOSE_MULTI_OK, got %q", got)
		}
	})
	t.Run("TSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeTSanCCWrapper(t))
		if got != "POLLER_CLOSE_MULTI_OK" {
			t.Fatalf("TSan: want POLLER_CLOSE_MULTI_OK, got %q", got)
		}
	})
}
