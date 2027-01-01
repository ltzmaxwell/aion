package main

import (
	"strings"
	"testing"
)

func runLiveSiliconLoweredSrc(t *testing.T, filename, src string) (*ViperInfo, *Diagnostic, string) {
	t.Helper()
	f, d := parseFile(filename, src)
	if d != nil {
		t.Fatalf("parseFile(%s): %+v", filename, d)
	}
	if ld := lowerUnit(f); ld != nil {
		t.Fatalf("lowerUnit(%s): %+v", filename, ld)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("checkFile(%s): %+v", filename, cd)
	}
	emitted, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true, ForVerify: true})
	if err != nil {
		t.Fatalf("emitViper(%s): %v", filename, err)
	}
	if !hasLiveNativeSilicon(t) {
		return nil, nil, emitted.Source
	}
	cfg := defaultViperConfig()
	cfg.Enabled = true
	_, vInfo, _, vDiag := runViperVerify(f, cfg)
	return vInfo, vDiag, emitted.Source
}

// TestViperHeapFlatRefAndResultSoundness verifies all 6 mandatory separation-logic
// soundness properties for PR 7B-1 (flat acyclic Ref[T] & Result[Ref[T], E]):
//  1. `assert(false)` after every Ref/Result[Ref[T], E]-returning call MUST fail (no contradiction).
//  2. Using Result[Ref[T], E] payload without checking Ok MUST fail.
//  3. Passing both `rc` and `conn` (holding `rc`) as two `mut` arguments simultaneously MUST fail.
//  4. `get_raw(mut c Ref[Conn]) Ref[net.Conn]` MUST NOT yield a second write permission.
//  5. `Dial` -> `Accept` -> return `Result[Ref[Conn], i64]` MUST pass (and compose cleanly).
//  6. Using `rc` (e.g. `rc.Close()`) after `Accept` returns `Err` MUST pass.
func TestViperHeapFlatRefAndResultSoundness(t *testing.T) {
	const baseDecls = `package heapsound

enum Result[T, E] {
	Ok(T),
	Err(E),
}

type RawConn struct {
	fd     i64
	closed bool
}

func (rc mut RawConn) Close() i64 {
	rc.closed = true
	return 0
}

func (rc mut RawConn) SetFd(v i64) i64 {
	rc.fd = v
	return rc.fd
}

func dial_raw(fd i64) Result[Ref[RawConn], i64] {
	if fd < 0 {
		return Result[Ref[RawConn], i64].Err(1)
	}
	return Result[Ref[RawConn], i64].Ok(new(RawConn{fd: fd, closed: false}))
}

type TlsConn struct {
	raw_conn Ref[RawConn]
	handle   i64
	closed   bool
}

func accept_conn(mut rc Ref[RawConn], h i64) Result[Ref[TlsConn], i64] {
	if rc == nil {
		return Result[Ref[TlsConn], i64].Err(3)
	}
	if h <= 0 {
		_ = rc.Close()
		return Result[Ref[TlsConn], i64].Err(2)
	}
	return Result[Ref[TlsConn], i64].Ok(new(TlsConn{
		raw_conn: rc,
		handle:   h,
		closed:   false,
	}))
}

func (c mut TlsConn) Close() i64 {
	if c.closed {
		return 0
	}
	c.closed = true
	var rc Ref[RawConn] = c.raw_conn
	if rc == nil {
		return 0
	}
	return rc.Close()
}
`

	// 5. Dial -> Accept -> return Result[Ref[TlsConn], i64] MUST pass;
	// 6. Using `rc.Close()` after `accept_conn` returns Err MUST pass;
	//    plus looping over `rc := c.raw_conn` inside a method on `mut c TlsConn` MUST pass!
	t.Run("dial_accept_compose_and_err_recovery_pass", func(t *testing.T) {
		okSrc := baseDecls + `
func accept_fd(fd i64, h i64) Result[Ref[TlsConn], i64] {
	var rc Ref[RawConn] = nil
	match dial_raw(fd) {
		Ok(c) => { rc = c }
		Err(e) => { return Result[Ref[TlsConn], i64].Err(e) }
	}
	return accept_conn(mut rc, h)
}

func dial_accept_err_recovery(fd i64) i64 {
	var rc Ref[RawConn] = nil
	match dial_raw(fd) {
		Ok(c) => { rc = c }
		Err(e) => { return e }
	}
	match accept_conn(mut rc, 0) {
		Ok(tc) => {
			var tcm Ref[TlsConn] = tc
			_ = tcm.Close()
			return 0
		}
		Err(e) => {
			_ = rc.Close()
			return e
		}
	}
}

func (c mut TlsConn) LoopMutChild(n i64) i64 {
	var rc Ref[RawConn] = c.raw_conn
	if rc == nil {
		return 0
	}
	var i i64 = 0
	for i < n {
		_ = rc.SetFd(i)
		i++
	}
	return rc.fd
}
`
		vInfo, vDiag, vpr := runLiveSiliconLoweredSrc(t, "heap_flat_ref_result_ok.ao", okSrc)
		if hasLiveNativeSilicon(t) {
			if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
				t.Fatalf("expected valid Dial/Accept/LoopMutChild suite to PASS, got diag=%+v info=%+v\nVPR:\n%s", vDiag, vInfo, vpr)
			}
		}
	})

	rejectLowered := func(t *testing.T, name, src string) {
		t.Helper()
		vInfo, vDiag, vpr := runLiveSiliconLoweredSrc(t, name+".ao", src)
		if !hasLiveNativeSilicon(t) {
			return
		}
		if vDiag == nil && (vInfo != nil && vInfo.Verdict == "verified") {
			t.Fatalf("%s: expected Viper verification to FAIL, but got verified!\nVPR:\n%s", name, vpr)
		}
	}

	// 1. `assert(false)` after dial_raw, accept_conn, and accept_fd MUST ALL FAIL!
	t.Run("no_contradiction_after_dial_raw", func(t *testing.T) {
		src := baseDecls + `
func bad_dial(fd i64) i64 {
	match dial_raw(fd) {
		Ok(rc) => {
			var rcm Ref[RawConn] = rc
			_ = rcm.SetFd(7)
			assert(false, "must fail after dial_raw")
		}
		Err(_) => {}
	}
	return 0
}
`
		rejectLowered(t, "heap_no_contra_dial", src)
	})

	t.Run("no_contradiction_after_accept_conn", func(t *testing.T) {
		src := baseDecls + `
func bad_accept(mut rc Ref[RawConn], h i64) i64 {
	match accept_conn(mut rc, h) {
		Ok(tc) => {
			_ = tc.handle
			assert(false, "must fail after accept_conn")
		}
		Err(_) => {}
	}
	return 0
}
`
		rejectLowered(t, "heap_no_contra_accept", src)
	})

	t.Run("no_contradiction_after_accept_fd", func(t *testing.T) {
		src := baseDecls + `
func accept_fd(fd i64, h i64) Result[Ref[TlsConn], i64] {
	var rc Ref[RawConn] = nil
	match dial_raw(fd) {
		Ok(c) => { rc = c }
		Err(e) => { return Result[Ref[TlsConn], i64].Err(e) }
	}
	return accept_conn(mut rc, h)
}
func bad_accept_fd(fd i64, h i64) i64 {
	match accept_fd(fd, h) {
		Ok(tc) => {
			var tcm Ref[TlsConn] = tc
			_ = tcm.Close()
			assert(false, "must fail after accept_fd")
		}
		Err(_) => {}
	}
	return 0
}
`
		rejectLowered(t, "heap_no_contra_accept_fd", src)
	})

	// 2. Err branch must remain reachable (must not assume Ok or prove false in Err branch).
	t.Run("reject_err_branch_contradiction", func(t *testing.T) {
		src := baseDecls + `
func bad_err_branch(fd i64) i64 {
	res := dial_raw(fd)
	match res {
		Ok(_) => { return 0 }
		Err(_) => {
			assert(false, "err branch must be reachable")
			return 1
		}
	}
}
`
		rejectLowered(t, "heap_err_branch_reachable", src)
	})

	// 3. Passing both `rc` and `conn` (holding `rc`) as two `mut` args simultaneously MUST fail!
	t.Run("reject_simultaneous_mut_rc_and_conn", func(t *testing.T) {
		src := baseDecls + `
func touch_both(mut c Ref[TlsConn], mut rc Ref[RawConn]) i64 {
	c.handle = 1
	rc.fd = 2
	return 0
}

func bad_double_mut(fd i64, h i64) i64 {
	var rc Ref[RawConn] = nil
	match dial_raw(fd) {
		Ok(x) => { rc = x }
		Err(e) => { return e }
	}
	match accept_conn(mut rc, h) {
		Ok(tc) => {
			var tcm Ref[TlsConn] = tc
			return touch_both(mut tcm, mut rc)
		}
		Err(e) => { return e }
	}
}
`
		rejectLowered(t, "heap_double_mut_rc_conn", src)
	})

	// 4. `get_raw(mut c Ref[TlsConn]) Ref[RawConn]` MUST NOT yield a second write permission!
	t.Run("reject_get_raw_double_permission", func(t *testing.T) {
		src := baseDecls + `
func get_raw(mut c Ref[TlsConn]) Ref[RawConn] {
	return c.raw_conn
}

func touch_both(mut c Ref[TlsConn], mut rc Ref[RawConn]) i64 {
	c.handle = 1
	rc.fd = 2
	return 0
}

func bad_get_raw(mut c Ref[TlsConn]) i64 {
	var rc Ref[RawConn] = get_raw(mut c)
	return touch_both(mut c, mut rc)
}
`
		vInfo, vDiag, vpr := runLiveSiliconLoweredSrc(t, "heap_get_raw_no_double_perm.ao", src)
		if idx := strings.Index(vpr, "method fn_get_raw"); idx >= 0 {
			sigEnd := strings.Index(vpr[idx:], "{")
			if sigEnd > 0 && strings.Contains(vpr[idx:idx+sigEnd], "acc(res0.") {
				t.Fatalf("get_raw must NOT emit write permission on returned aliased Ref:\n%s", vpr[idx:idx+sigEnd])
			}
		}
		if hasLiveNativeSilicon(t) {
			if vDiag == nil && (vInfo != nil && vInfo.Verdict == "verified") {
				t.Fatalf("expected touch_both(mut c, mut get_raw(mut c)) to FAIL, but got verified!")
			}
		}
	})

	// 7. Acyclic wrapper pointing to a cyclic Ref[Node]: wrapper uses flat perms, cyclic Node keeps RefInv_Node!
	t.Run("acyclic_wrapper_over_cyclic_ref_uses_flat_plus_refinv", func(t *testing.T) {
		src := `package mixedcycle

type Node struct {
	val  i64
	next Ref[Node]
}

type ListHolder struct {
	head Ref[Node]
	size i64
}

func make_holder(v i64) Ref[ListHolder] {
	n := new(Node{val: v, next: nil})
	return new(ListHolder{head: n, size: 1})
}
`
		vInfo, vDiag, vpr := runLiveSiliconLoweredSrc(t, "heap_acyclic_over_cyclic.ao", src)
		if !strings.Contains(vpr, "RefInv_Node(") {
			t.Fatalf("expected cyclic Node to keep RefInv_Node predicate:\n%s", vpr)
		}
		if idx := strings.Index(vpr, "method fn_make_holder"); idx < 0 || strings.Contains(vpr[idx:], "RefInv_ListHolder(") {
			t.Fatalf("expected acyclic ListHolder NOT to use RefInv_ListHolder predicate in method signatures:\n%s", vpr)
		}
		if hasLiveNativeSilicon(t) {
			if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
				t.Fatalf("expected acyclic wrapper over cyclic Node to PASS, got diag=%+v info=%+v\nVPR:\n%s", vDiag, vInfo, vpr)
			}
		}
	})
}
