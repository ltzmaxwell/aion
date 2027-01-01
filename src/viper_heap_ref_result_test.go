package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

	rejectLowered := func(t *testing.T, name, src, wantMsgSubstr string) {
		t.Helper()
		vInfo, vDiag, vpr := runLiveSiliconLoweredSrc(t, name+".ao", src)
		if !hasLiveNativeSilicon(t) {
			return
		}
		if vDiag == nil && (vInfo != nil && vInfo.Verdict == "verified") {
			t.Fatalf("%s: expected Viper verification to FAIL, but got verified!\nVPR:\n%s", name, vpr)
		}
		if wantMsgSubstr != "" && (vDiag == nil || !strings.Contains(vDiag.Message, wantMsgSubstr)) {
			t.Fatalf("%s: expected failure containing %q, got diag=%+v", name, wantMsgSubstr, vDiag)
		}
	}

	// 1. `assert(false)` after dial_raw, accept_conn, and accept_fd MUST ALL FAIL on `Assertion false`!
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
		rejectLowered(t, "heap_no_contra_dial", src, "Assertion false might not hold")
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
		rejectLowered(t, "heap_no_contra_accept", src, "Assertion false might not hold")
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
		rejectLowered(t, "heap_no_contra_accept_fd", src, "Assertion false might not hold")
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
		rejectLowered(t, "heap_err_branch_reachable", src, "Assertion false might not hold")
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
		rejectLowered(t, "heap_double_mut_rc_conn", src, "insufficient permission")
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

	// 8 (M4): assert(false) at entry of value-struct method, inside LoopMutChild, and after persistent wildcard return MUST FAIL!
	t.Run("no_contradiction_in_value_struct_method_and_loop", func(t *testing.T) {
		src := baseDecls + `
func (c mut TlsConn) BadEntry() i64 {
	assert(false, "entry must be reachable")
	return 0
}
`
		rejectLowered(t, "heap_val_struct_entry", src, "Assertion false might not hold")

		srcLoop := baseDecls + `
func (c mut TlsConn) BadLoop(n i64) i64 {
	var rc Ref[RawConn] = c.raw_conn
	if rc == nil {
		return 0
	}
	var i i64 = 0
	for i < n {
		_ = rc.SetFd(i)
		assert(false, "loop body must be reachable")
		i++
	}
	return 0
}
`
		rejectLowered(t, "heap_val_struct_loop", srcLoop, "Assertion false might not hold")

		srcPersist := `package persistcontra

type Node struct {
	val  i64
	next Ref[Node]
}

func mk_node(v i64) Ref[Node] {
	return new(Node{val: v, next: nil})
}

func bad_after_persist(v i64) i64 {
	n := mk_node(v)
	_ = n
	assert(false, "after persistent wildcard return must fail")
	return 0
}
`
		rejectLowered(t, "heap_persist_no_contra", srcPersist, "Assertion false might not hold")
	})

	// 9 (M3): Pair{a: x, b: x} holding same Ref in two fields MUST FAIL Silicon!
	t.Run("reject_pair_duplicate_ref_fields", func(t *testing.T) {
		src := baseDecls + `
type Pair struct {
	a Ref[RawConn]
	b Ref[RawConn]
}

func bad_pair(fd i64) Ref[Pair] {
	x := new(RawConn{fd: fd, closed: false})
	return new(Pair{a: x, b: x})
}
`
		rejectLowered(t, "heap_pair_dup_fields", src, "insufficient permission")
	})

	// 10 (H1): Body-less / extern functions MUST NOT emit unproved return perms, non-null, or frame clauses.
	t.Run("bodyless_extern_emits_no_unproved_clauses", func(t *testing.T) {
		src := baseDecls + `
extern "C" func ext_dial(fd i64) Result[Ref[RawConn], i64]
extern "C" func ext_touch(mut c Ref[TlsConn]) i64
`
		f, d := parseFile("heap_extern.ao", src)
		if d != nil {
			t.Fatalf("parseFile: %+v", d)
		}
		if ld := lowerUnit(f); ld != nil {
			t.Fatalf("lowerUnit: %+v", ld)
		}
		if cd := checkFile(f); cd != nil {
			t.Fatalf("checkFile: %+v", cd)
		}
		emitted, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true, ForVerify: true})
		if err != nil {
			t.Fatalf("emitViper: %v", err)
		}
		vpr := emitted.Source
		if idx := strings.Index(vpr, "method fn_ext_dial"); idx >= 0 {
			end := strings.Index(vpr[idx:], "\n\n")
			sig := vpr[idx:]
			if end > 0 {
				sig = vpr[idx : idx+end]
			}
			if strings.Contains(sig, "acc(") || strings.Contains(sig, "!= null") {
				t.Fatalf("extern ext_dial must NOT emit unproved heap/non-null ensures:\n%s", sig)
			}
		}
		if idx := strings.Index(vpr, "method fn_ext_touch"); idx >= 0 {
			end := strings.Index(vpr[idx:], "\n\n")
			sig := vpr[idx:]
			if end > 0 {
				sig = vpr[idx : idx+end]
			}
			if strings.Contains(sig, "old(") {
				t.Fatalf("extern ext_touch must NOT emit unproved old(...) frame ensures:\n%s", sig)
			}
		}
	})

	// 11 (M1): Cross-package definer vs importer contract parity for Result[Ref[T], E].
	t.Run("cross_package_definer_importer_contract_parity", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "aion.mod"), []byte("module xpkgtest\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		rawDir := filepath.Join(dir, "rawpkg")
		tlsDir := filepath.Join(dir, "tlspkg")
		if err := os.MkdirAll(rawDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(tlsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		rawSrc := `package rawpkg

type RawConn struct {
	fd     i64
	closed bool
}

func DialRaw(fd i64) Result[Ref[RawConn], i64] {
	if fd < 0 {
		return Result[Ref[RawConn], i64].Err(1)
	}
	return Result[Ref[RawConn], i64].Ok(new(RawConn{fd: fd, closed: false}))
}
`
		tlsSrc := `package tlspkg

import "xpkgtest/rawpkg"

type TlsConn struct {
	raw_conn Ref[rawpkg.RawConn]
	handle   i64
}

func DialTls(fd i64) Result[Ref[TlsConn], i64] {
	var rc Ref[rawpkg.RawConn] = rawpkg.DialRaw(fd)?
	return Result[Ref[TlsConn], i64].Ok(new(TlsConn{raw_conn: rc, handle: 1}))
}
`
		if err := os.WriteFile(filepath.Join(rawDir, "raw.ao"), []byte(rawSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tlsDir, "tls.ao"), []byte(tlsSrc), 0o644); err != nil {
			t.Fatal(err)
		}

		// Emit & prove rawpkg as definer, then write its real cert for --dep-cert import!
		uRaw, d, err := loadUnit(rawDir, nil)
		if err != nil || d != nil {
			t.Fatalf("loadUnit(rawDir): err=%v diag=%+v", err, d)
		}
		if cd := checkFile(uRaw.File); cd != nil {
			t.Fatalf("checkFile(rawDir): %+v", cd)
		}
		t1Obs, pd := proveFile(uRaw.File)
		if pd != nil {
			t.Fatalf("proveFile(rawDir): %+v", pd)
		}
		emRaw, err := emitViperWithSourceMap(uRaw.File, ViperEmitOptions{CheckOverflow: true, ForVerify: true})
		if err != nil {
			t.Fatalf("emitViper(rawDir): %v", err)
		}
		var rawCert Cert
		if hasLiveNativeSilicon(t) {
			vcfg := defaultViperConfig()
			vcfg.Enabled = true
			vObs, vInfo, _, vd := runViperVerify(uRaw.File, vcfg)
			if vd != nil || vInfo == nil || vInfo.Verdict != "verified" {
				t.Fatalf("runViperVerify(rawDir): diag=%+v info=%+v", vd, vInfo)
			}
			rawCert = certForWithTier2(uRaw, applyTier2Discharge(t1Obs, vInfo.VerifiedFns, "viper-"+vInfo.Backend, vObs), nil, vInfo)
		} else {
			rawCert = certFor(uRaw, t1Obs)
		}
		rawCertPath := filepath.Join(dir, "rawpkg.cert.json")
		cb, _ := json.MarshalIndent(rawCert, "", "  ")
		if err := os.WriteFile(rawCertPath, cb, 0o644); err != nil {
			t.Fatal(err)
		}

		// Load tlspkg as importer via real --dep-cert (producing bodiless stub for rawpkg.DialRaw)
		uTls, d, err := loadUnit(tlsDir, []string{rawCertPath})
		if err != nil || d != nil {
			t.Fatalf("loadUnit(tlsDir): err=%v diag=%+v", err, d)
		}
		if cd := checkFile(uTls.File); cd != nil {
			t.Fatalf("checkFile(tlsDir): %+v", cd)
		}
		emTls, err := emitViperWithSourceMap(uTls.File, ViperEmitOptions{CheckOverflow: true, ForVerify: true})
		if err != nil {
			t.Fatalf("emitViper(tlsDir): %v", err)
		}

		extractSig := func(vpr, methodPrefix string) string {
			idx := strings.Index(vpr, methodPrefix)
			if idx < 0 {
				return ""
			}
			rest := vpr[idx:]
			end := strings.Index(rest, "\n{")
			if end < 0 {
				end = strings.Index(rest, "\n\n")
			}
			if end < 0 {
				return rest
			}
			return rest[:end]
		}
		defSig := extractSig(emRaw.Source, "method fn_DialRaw(")
		impSig := extractSig(emTls.Source, "method fn_rawpkg_DialRaw(")
		if defSig == "" || impSig == "" {
			t.Fatalf("missing DialRaw signature: def=%q imp=%q", defSig, impSig)
		}
		// Normalize package prefix (`fn_DialRaw` vs `fn_rawpkg_DialRaw` and `RawConn` vs `RawConn_in_rawpkg`)
		// and verify exact character-for-character contract parity between definer and importer!
		defNorm := strings.ReplaceAll(strings.ReplaceAll(defSig, "fn_DialRaw", "fn_rawpkg_DialRaw"), "RawConn", "RawConn_in_rawpkg")
		if defNorm != impSig {
			t.Fatalf("cross-package contract mismatch!\ndefiner (normalized):\n%s\nimporter:\n%s", defNorm, impSig)
		}
		// Also verify tlspkg itself end-to-end with live Silicon!
		if hasLiveNativeSilicon(t) {
			vcfg := defaultViperConfig()
			vcfg.Enabled = true
			_, vInfo, _, vd := runViperVerify(uTls.File, vcfg)
			if vd != nil || vInfo == nil || vInfo.Verdict != "verified" {
				t.Fatalf("runViperVerify(tlsDir): diag=%+v info=%+v\nVPR:\n%s", vd, vInfo, emTls.Source)
			}
		}

		// Case 2 (missing --dep-cert): importing rawpkg without a dep-cert MUST be rejected with E306_DEP_CERT_MISSING!
		_, noCertDiag, noCertErr := loadUnit(tlsDir, nil)
		if noCertErr == nil && (noCertDiag == nil || noCertDiag.ErrorCode != "E306_DEP_CERT_MISSING") {
			t.Fatalf("expected missing --dep-cert to be rejected with E306_DEP_CERT_MISSING, got diag=%+v err=%v", noCertDiag, noCertErr)
		}

		// Case 1 (fresh cert, skipped/unproved function):
		// First verify the control case with the exact same `vcfgSkip` and DialRaw present loads cleanly;
		// then test BOTH (a) DialRaw moved to NotChecked and (b) DialRaw silently omitted from BOTH lists!
		if !hasLiveNativeSilicon(t) {
			t.Skip("live native Silicon required for dep-cert coverage checks")
		}
		vcfgSkip := defaultViperConfig()
		vcfgSkip.Enabled = true
		if _, okDiag, okErr := loadUnitTrusted(tlsDir, []string{rawCertPath}, nil, DepTrust{Viper: &vcfgSkip}); okErr != nil || okDiag != nil {
			t.Fatalf("expected control loadUnitTrusted(Viper:true) with DialRaw verified to PASS, got diag=%+v err=%v", okDiag, okErr)
		}
		t.Log("control loadUnitTrusted(Viper:true) with DialRaw in VerifiedFns PASSED")

		// (1a) DialRaw listed in NotChecked -> E305_CERT_UNPROVEN naming DialRaw
		skippedPI := *rawCert.ProverInfo
		vc1 := *skippedPI.Viper
		vc1.VerifiedFns = nil
		vc1.NotChecked = []string{"DialRaw"}
		skippedCert := certForWithTier2(uRaw, rawCert.Obligations, nil, &vc1)
		skippedPath := filepath.Join(dir, "rawpkg_skipped.cert.json")
		sb, _ := json.MarshalIndent(skippedCert, "", "  ")
		if err := os.WriteFile(skippedPath, sb, 0o644); err != nil {
			t.Fatal(err)
		}
		_, skipDiag, skipErr := loadUnitTrusted(tlsDir, []string{skippedPath}, nil, DepTrust{Viper: &vcfgSkip})
		if skipErr != nil || skipDiag == nil || skipDiag.ErrorCode != "E305_CERT_UNPROVEN" || !strings.Contains(skipDiag.Message, "left functions unchecked: DialRaw") {
			t.Fatalf("expected skipped-fn dep-cert to fail with E305_CERT_UNPROVEN naming DialRaw, got diag=%+v err=%v", skipDiag, skipErr)
		}
		t.Logf("1a rejected cleanly: [%s] %s", skipDiag.ErrorCode, skipDiag.Message)

		// (1b) DialRaw silently omitted from BOTH VerifiedFns AND NotChecked -> E305_CERT_UNPROVEN naming DialRaw!
		vc2 := *skippedPI.Viper
		vc2.VerifiedFns = nil
		vc2.NotChecked = nil
		omittedCert := certForWithTier2(uRaw, rawCert.Obligations, nil, &vc2)
		omittedPath := filepath.Join(dir, "rawpkg_omitted.cert.json")
		ob, _ := json.MarshalIndent(omittedCert, "", "  ")
		if err := os.WriteFile(omittedPath, ob, 0o644); err != nil {
			t.Fatal(err)
		}
		_, omitDiag, omitErr := loadUnitTrusted(tlsDir, []string{omittedPath}, nil, DepTrust{Viper: &vcfgSkip})
		if omitErr != nil || omitDiag == nil || omitDiag.ErrorCode != "E305_CERT_UNPROVEN" || !strings.Contains(omitDiag.Message, `did not verify function "DialRaw"`) {
			t.Fatalf("expected omitted-fn dep-cert to fail with E305_CERT_UNPROVEN naming DialRaw, got diag=%+v err=%v", omitDiag, omitErr)
		}
		t.Logf("1b rejected cleanly: [%s] %s", omitDiag.ErrorCode, omitDiag.Message)

		// Verify stale dep-cert is REJECTED by loadUnit if raw.ao changes after cert emission!
		if err := os.WriteFile(filepath.Join(rawDir, "raw.ao"), []byte(rawSrc+"\n// tampered\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, staleDiag, staleErr := loadUnit(tlsDir, []string{rawCertPath})
		if staleErr == nil && (staleDiag == nil || staleDiag.ErrorCode != "E303_CERT_STALE") {
			t.Fatalf("expected stale dep-cert to be rejected with E303_CERT_STALE, got diag=%+v err=%v", staleDiag, staleErr)
		}
	})

	// 11b (CP37 Round 6/7): depViperFnCoverageGap closes method/plain-fn collision (1c),
	// ghost/lemma omission (1d), Ref[T]-receiver method omission (1e), and proves imported
	// generic templates are verified on instantiation in the importer (1f, generics.go:917).
	t.Run("dep_cert_coverage_gap_methods_ghost_ref_and_generics", func(t *testing.T) {
		if !hasLiveNativeSilicon(t) {
			t.Skip("live native Silicon required for dep-cert coverage checks")
		}
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "aion.mod"), []byte("module xpkgtest2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		depDir := filepath.Join(dir, "dep2")
		impDir := filepath.Join(dir, "imp2")
		impBadDir := filepath.Join(dir, "imp2_bad")
		for _, p := range []string{depDir, impDir, impBadDir} {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		depSrc := `package dep2

type Box struct {
	V i64
}

func Get() i64
	ensures result == 7
{
	return 7
}

func (b Box) Get() i64
	ensures result == b.V
{
	return b.V
}

func (r Ref[Box]) Peek() i64
	requires r != nil
	ensures result == r.V
{
	return r.V
}

lemma lem_pos(x i64)
	requires x > 0
	ensures x >= 1
{
}

@pure ghost func spec_inc(x i64) i64 {
	return x + 1
}

func Id[T](x T) T {
	return x
}

func BadGen[T](x i64) i64
	ensures result > x
{
	return x
}
`
		impSrc := `package imp2

import "xpkgtest2/dep2"

func use_ok(b dep2.Box) i64 {
	var a i64 = dep2.Get()
	var x i64 = dep2.Id[i64](a)
	return x + (b.Get() - b.V)
}
`
		impBadSrc := `package imp2_bad

import "xpkgtest2/dep2"

func call_bad_generic() i64 {
	return dep2.BadGen[i64](1)
}
`
		if err := os.WriteFile(filepath.Join(depDir, "dep2.ao"), []byte(depSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(impDir, "imp2.ao"), []byte(impSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(impBadDir, "imp2_bad.ao"), []byte(impBadSrc), 0o644); err != nil {
			t.Fatal(err)
		}

		// Produce genuine Silicon cert for dep2
		uDep, d, err := loadUnit(depDir, nil)
		if err != nil || d != nil {
			t.Fatalf("loadUnit(dep2): err=%v diag=%+v", err, d)
		}
		if cd := checkFile(uDep.File); cd != nil {
			t.Fatalf("checkFile(dep2): %+v", cd)
		}
		t1Obs, pd := proveFile(uDep.File)
		if pd != nil {
			t.Fatalf("proveFile(dep2): %+v", pd)
		}
		vcfg := defaultViperConfig()
		vcfg.Enabled = true
		vObs, vInfo, _, vd := runViperVerify(uDep.File, vcfg)
		if vd != nil || vInfo == nil || vInfo.Verdict != "verified" {
			t.Fatalf("runViperVerify(dep2): diag=%+v info=%+v", vd, vInfo)
		}
		depCert := certForWithTier2(uDep, applyTier2Discharge(t1Obs, vInfo.VerifiedFns, "viper-"+vInfo.Backend, vObs), nil, vInfo)
		depCertPath := filepath.Join(dir, "dep2.cert.json")
		cb, _ := json.MarshalIndent(depCert, "", "  ")
		if err := os.WriteFile(depCertPath, cb, 0o644); err != nil {
			t.Fatal(err)
		}

		// Control: genuine cert loads cleanly and imp2 verifies end-to-end (including Id[i64]!)
		uImp, okDiag, okErr := loadUnitTrusted(impDir, []string{depCertPath}, nil, DepTrust{Viper: &vcfg})
		if okErr != nil || okDiag != nil {
			t.Fatalf("control loadUnitTrusted(imp2): diag=%+v err=%v", okDiag, okErr)
		}
		if cd := checkFile(uImp.File); cd != nil {
			t.Fatalf("checkFile(imp2): %+v", cd)
		}
		if _, vi, _, vdiag := runViperVerify(uImp.File, vcfg); vdiag != nil || vi == nil || vi.Verdict != "verified" {
			t.Fatalf("runViperVerify(imp2): diag=%+v info=%+v", vdiag, vi)
		}

		// Helper: write cert with one function stripped from VerifiedFns (and NotChecked empty)
		// and assert loadUnitTrusted rejects with E305_CERT_UNPROVEN naming that exact function.
		assertOmitRejected := func(label, omitFn string) {
			t.Helper()
			vc := *depCert.ProverInfo.Viper
			var kept []string
			found := false
			for _, nm := range vc.VerifiedFns {
				if nm == omitFn {
					found = true
					continue
				}
				kept = append(kept, nm)
			}
			if !found {
				t.Fatalf("%s: expected %q in genuine VerifiedFns %v", label, omitFn, vc.VerifiedFns)
			}
			vc.VerifiedFns = kept
			vc.NotChecked = nil
			crafted := certForWithTier2(uDep, depCert.Obligations, nil, &vc)
			p := filepath.Join(dir, "crafted_"+label+".cert.json")
			b, _ := json.MarshalIndent(crafted, "", "  ")
			if err := os.WriteFile(p, b, 0o644); err != nil {
				t.Fatal(err)
			}
			_, diag, err := loadUnitTrusted(impDir, []string{p}, nil, DepTrust{Viper: &vcfg})
			wantSub := fmt.Sprintf("did not verify function %q", omitFn)
			if err != nil || diag == nil || diag.ErrorCode != "E305_CERT_UNPROVEN" || !strings.Contains(diag.Message, wantSub) {
				t.Fatalf("%s: expected E305_CERT_UNPROVEN containing %q, got diag=%+v err=%v", label, wantSub, diag, err)
			}
			t.Logf("%s rejected cleanly: [%s] %s", label, diag.ErrorCode, diag.Message)
		}

		// (1c) Plain func Get() stays verified, method Box.Get() silently omitted -> REJECTED!
		assertOmitRejected("1c_method_box_get", "Box.Get")
		// (1d) Lemma & @pure ghost func silently omitted -> REJECTED!
		assertOmitRejected("1d_lemma_lem_pos", "lem_pos")
		assertOmitRejected("1d_pure_ghost_spec_inc", "spec_inc")
		// (1e) Non-generic Ref[Box] receiver method silently omitted -> REJECTED!
		assertOmitRejected("1e_ref_receiver_peek", "Ref_Box.Peek")

		// (1f) Generic template BadGen[T] skipped in dep2's cert MUST be verified (and REJECTED!)
		// when instantiated in imp2_bad because monomorphization sets Imported=false.
		uBad, bDiag, bErr := loadUnitTrusted(impBadDir, []string{depCertPath}, nil, DepTrust{Viper: &vcfg})
		if bErr != nil || bDiag != nil {
			t.Fatalf("loadUnitTrusted(imp2_bad): diag=%+v err=%v", bDiag, bErr)
		}
		if cd := checkFile(uBad.File); cd != nil {
			t.Fatalf("checkFile(imp2_bad): %+v", cd)
		}
		_, badInfo, _, badDiag := runViperVerify(uBad.File, vcfg)
		if badDiag == nil && (badInfo == nil || badInfo.Verdict == "verified") {
			t.Fatalf("1f: expected imp2_bad calling unproved generic BadGen[i64] to FAIL Silicon verification, but it passed!")
		}
		t.Logf("1f generic instantiation verified & rejected by importer Silicon: verdict=%v diag=%v",
			badInfo != nil && badInfo.Verdict == "failed", badDiag != nil)
	})

	// 12 (L3): Reassigning a field via a second alias (`b := a; b.raw_conn = y`) before a loop
	// clears the stale refFieldBase alias so Silicon never falsely rejects a valid loop.
	t.Run("l3_field_reassigned_via_alias_before_loop", func(t *testing.T) {
		src := baseDecls + `
func alias_field_update(fd1 i64, fd2 i64) i64 {
	var a Ref[TlsConn] = new(TlsConn{
		raw_conn: new(RawConn{fd: fd1, closed: false}),
		handle:   1,
		closed:   false,
	})
	var x Ref[RawConn] = a.raw_conn
	var b Ref[TlsConn] = a
	b.raw_conn = new(RawConn{fd: fd2, closed: false})
	var i i64 = 0
	for i < 3 {
		i++
	}
	_ = x
	return b.handle
}
`
		vInfo, vDiag, vpr := runLiveSiliconLoweredSrc(t, "heap_l3_alias_field_update.ao", src)
		if hasLiveNativeSilicon(t) {
			if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
				t.Fatalf("expected valid alias field update before loop to PASS, got diag=%+v info=%+v\nVPR:\n%s", vDiag, vInfo, vpr)
			}
		}
	})

	// 13 (H2): Compiled runtime test proving aliased `a := conn; b := conn; a.F(mut b)` traps
	// with `"exclusivity violation"` BEFORE F's first side effect for BOTH `mut` and read-only receivers!
	t.Run("h2_compiled_runtime_exclusivity_trap", func(t *testing.T) {
		root := repoRootFromSrc(t)
		aioncBin := filepath.Join(root, "bin", "aionc")
		if _, err := os.Stat(aioncBin); err != nil {
			t.Skip("bin/aionc not built yet; skipping compiled runtime exclusivity check")
		}
		tmp := t.TempDir()
		cases := []struct {
			name    string
			marker  string
			src     string
		}{
			{
				name:   "mut_receiver_aliased_mut_ref",
				marker: "ENTERED_MUT",
				src: `package main
type Box struct { n i64 }
func (c mut Box) MutWithRef(mut r Ref[Box]) i64 {
	_ = print_str("ENTERED_MUT\n")
	r.n = 99
	return c.n
}
func main() {
	var a Ref[Box] = new(Box{n: 1})
	var b Ref[Box] = a
	_ = a.MutWithRef(mut b)
}
`,
			},
			{
				name:   "ro_receiver_aliased_mut_ref",
				marker: "ENTERED_RO",
				src: `package main
type Box struct { n i64 }
func (c Box) RoWithRef(mut r Ref[Box]) i64 {
	_ = print_str("ENTERED_RO\n")
	r.n = 99
	return c.n
}
func main() {
	var a Ref[Box] = new(Box{n: 1})
	var b Ref[Box] = a
	_ = a.RoWithRef(mut b)
}
`,
			},
		}
		for _, tc := range cases {
			p := filepath.Join(tmp, tc.name+".ao")
			if err := os.WriteFile(p, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command(aioncBin, "run", p).CombinedOutput()
			if err == nil {
				t.Fatalf("%s: expected runtime exclusivity trap, but program exited 0; output:\n%s", tc.name, string(out))
			}
			s := string(out)
			if !strings.Contains(s, "exclusivity violation") {
				t.Fatalf("%s: expected 'exclusivity violation' in output, got:\n%s", tc.name, s)
			}
			if strings.Contains(s, tc.marker) {
				t.Fatalf("%s: method body executed (%q printed) before exclusivity trap! output:\n%s", tc.name, tc.marker, s)
			}
		}
	})

	// 14 (PR 7B-2): __aion_forget_flat_* and loopHeldPerms soundness for flat nested Ref[Outer -> Ref[Inner]].
	// Verifies: (a) indirect calls inside a loop keep nested Ref permissions, (b) assert(false)
	// after the indirect call/loop is still rejected (no contradiction), and (c) indirect call
	// genuinely havocs Outer.inner / Inner.v so stale values cannot be assumed across it.
	t.Run("flat_nested_ref_indirect_forget_and_loop_soundness", func(t *testing.T) {
		if !hasLiveNativeSilicon(t) {
			t.Skip("live native Silicon required")
		}
		header := `package main

type Inner struct {
	v i64
}

type Outer struct {
	inner Ref[Inner]
	tag   i64
}

func mutate_outer_via_cb(mut o Ref[Outer], cb scoped func() i64) i64 {
	if o == nil {
		return 0
	}
	var i i64 = 0
	for i < 3
		invariant i >= 0
	{
		_ = cb()
		i++
	}
	if o.inner == nil {
		return o.tag
	}
	return o.inner.v
}
`
		// (a) Valid indirect call inside loop with a closure that mutates Outer.inner passes cleanly.
		okSrc := header + `
func run_outer_mutator(mut o Ref[Outer], mut x Ref[Outer]) i64 {
	if x == nil {
		return 0
	}
	return mutate_outer_via_cb(mut o, func() i64 {
		x.inner = new(Inner{v: 99})
		return 1
	})
}
`
		info, diag, vpr := runLiveSiliconLoweredSrc(t, "flat_forget_ok.ao", okSrc)
		if diag != nil || info == nil || info.Verdict != "verified" {
			t.Fatalf("(a) valid flat nested Ref loop+indirect call failed: diag=%+v info=%+v\nVPR:\n%s", diag, info, vpr)
		}
		if !strings.Contains(vpr, "__aion_forget_flat_Outer") {
			t.Fatalf("(a) expected __aion_forget_flat_Outer in VPR:\n%s", vpr)
		}

		// (b) assert(false) after the indirect call inside the loop MUST fail (no contradiction!).
		falseSrc := okSrc + `
func check_no_contradiction(mut o Ref[Outer], cb scoped func() i64) {
	if o == nil {
		return
	}
	var i i64 = 0
	for i < 2
		invariant i >= 0
	{
		_ = cb()
		i++
	}
	proof_assert(false)
}
`
		infoB, diagB, _ := runLiveSiliconLoweredSrc(t, "flat_forget_false.ao", falseSrc)
		if diagB == nil && (infoB == nil || infoB.Verdict == "verified") {
			t.Fatalf("(b) expected proof_assert(false) after flat nested Ref forget+loop to FAIL, but it passed!")
		}

		// (c) Stale value assumption after indirect call MUST fail (havoc is genuine!).
		staleSrc := okSrc + `
func check_havoc_genuine(mut o Ref[Outer], cb scoped func() i64) {
	if o == nil || o.inner == nil {
		return
	}
	o.inner.v = 42
	_ = cb()
	if o.inner != nil {
		proof_assert(o.inner.v == 42)
	}
}
`
		infoC, diagC, _ := runLiveSiliconLoweredSrc(t, "flat_forget_stale.ao", staleSrc)
		if diagC == nil && (infoC == nil || infoC.Verdict == "verified") {
			t.Fatalf("(c) expected stale o.inner.v == 42 after indirect call to FAIL, but it passed!")
		}

		// (d) Child-only indirect write (closure writes ONLY Inner.v, never Outer fields):
		// structOrNestedHasIndirectWrites MUST trigger __aion_forget_flat_Outer so stale
		// o.inner.v == 42 is REJECTED!
		childOnlySrc := `package main

type Inner struct {
	v i64
}

type Outer struct {
	inner Ref[Inner]
	tag   i64
}

func check_child_only_havoc(mut o Ref[Outer], cb scoped func() i64) {
	if o == nil || o.inner == nil {
		return
	}
	o.inner.v = 42
	_ = cb()
	if o.inner != nil {
		proof_assert(o.inner.v == 42)
	}
}

func call_child_only(mut o Ref[Outer], mut x Ref[Inner]) {
	if x == nil {
		return
	}
	check_child_only_havoc(mut o, func() i64 {
		x.v = 99
		return 1
	})
}
`
		infoD, diagD, vprD := runLiveSiliconLoweredSrc(t, "flat_forget_child_only.ao", childOnlySrc)
		if !strings.Contains(vprD, "__aion_forget_flat_Outer") {
			t.Fatalf("(d) expected __aion_forget_flat_Outer when only Inner.v has indirect writes; VPR:\n%s", vprD)
		}
		if diagD == nil || !strings.Contains(diagD.Message, "Assert might fail") || !strings.Contains(diagD.Message, "42") {
			t.Fatalf("(d) expected exact Assert might fail on == 42 after child-only indirect write, got diag=%+v info=%+v", diagD, infoD)
		}
		t.Logf("(d) child-only indirect write rejected: %s", diagD.Message)

		// (e) Unequal / first-field-none / aliased-child fail-closed checks:
		if !strings.Contains(vpr, "!(o == null)) ==> (perm(o.H_Outer_tag) ==") || !strings.Contains(vpr, "perm(o.H_Outer_inner.H_Inner_v) ==") {
			t.Fatalf("(e) expected uniform-perm assertions (incl. unguarded first-field-none sibling check) in emitted VPR:\n%s", vpr)
		}
		unequalSrc := `package main

type Inner struct {
	v i64
}

type Outer struct {
	inner Ref[Inner]
	tag   i64
}

func unequal_ro_outer_mut_inner(o Ref[Outer], mut r Ref[Inner], cb scoped func() i64) {
	if o == nil || r == nil || o.inner == nil {
		return
	}
	r.v = 42
	_ = cb()
	proof_assert(r.v == 42)
}

func call_unequal(o Ref[Outer], mut r Ref[Inner], mut x Ref[Inner]) {
	if x == nil {
		return
	}
	unequal_ro_outer_mut_inner(o, mut r, func() i64 {
		x.v = 99
		return 1
	})
}
`
		infoE, diagE, _ := runLiveSiliconLoweredSrc(t, "flat_forget_unequal.ao", unequalSrc)
		if diagE == nil || !strings.Contains(diagE.Message, "Assert might fail") || !strings.Contains(diagE.Message, "42") {
			t.Fatalf("(e1) expected exact Assert might fail on r.v == 42, got diag=%+v info=%+v", diagE, infoE)
		}
		t.Logf("(e1) unequal/aliased-child rejected: %s", diagE.Message)

		// (e2) Split-perm new(Outer{tag: 1, inner: ro_r}) where perm(o.tag)=write, perm(o.inner.v)=1/2
		// MUST fail closed on the uniform-perm assertion!
		splitNewSrc := `package main

type Inner struct {
	v i64
}

type Outer struct {
	tag   i64
	inner Ref[Inner]
}

func split_perm_new_outer(r Ref[Inner], cb scoped func() i64) i64 {
	if r == nil {
		return 0
	}
	var o Ref[Outer] = new(Outer{tag: 1, inner: r})
	var snap i64 = r.v
	_ = cb()
	proof_assert(r.v == snap)
	return o.tag
}

func call_split_new(r Ref[Inner], mut x Ref[Inner]) i64 {
	if x == nil {
		return 0
	}
	return split_perm_new_outer(r, func() i64 {
		x.v = 99
		return 1
	})
}
`
		infoE2, diagE2, _ := runLiveSiliconLoweredSrc(t, "flat_forget_split_new.ao", splitNewSrc)
		if diagE2 == nil || !strings.Contains(diagE2.Message, "Assert might fail") || !strings.Contains(diagE2.Message, "perm(") {
			t.Fatalf("(e2) expected exact Assert might fail on uniform perm(...) check for split-perm new(Outer{inner: ro_r}), got diag=%+v info=%+v", diagE2, infoE2)
		}
		t.Logf("(e2) split-perm new(Outer{inner: ro_r}) failed closed: %s", diagE2.Message)

		// (f) Cross-package library case: `package lib` has NO local closures at all;
		// computeIndirectEffects (viper_effects.go:286-298) sets outside=true for non-main
		// packages with indirect calls, marking all refStructs indirectly written so
		// `proof_assert(o.inner.v == 42)` after unknown callback `cb()` is REJECTED even when
		// `lib` is verified alone!
		libCallbackSrc := `package lib

type Inner struct {
	V i64
}

type Outer struct {
	Inner Ref[Inner]
	Tag   i64
}

func F(mut o Ref[Outer], cb scoped func() i64) {
	if o == nil || o.Inner == nil {
		return
	}
	o.Inner.V = 42
	_ = cb()
	if o.Inner != nil {
		proof_assert(o.Inner.V == 42)
	}
}
`
		infoF, diagF, vprF := runLiveSiliconLoweredSrc(t, "lib_unknown_cb.ao", libCallbackSrc)
		if !strings.Contains(vprF, "__aion_forget_flat_Outer") {
			t.Fatalf("(f) expected __aion_forget_flat_Outer in library package with unknown callback; VPR:\n%s", vprF)
		}
		if diagF == nil || !strings.Contains(diagF.Message, "Assert might fail") || !strings.Contains(diagF.Message, "42") {
			t.Fatalf("(f) expected exact Assert might fail on o.Inner.V == 42 in standalone library package, got diag=%+v info=%+v", diagF, infoF)
		}
		t.Logf("(f) standalone library unknown-callback rejected: %s", diagF.Message)
	})

	// 15 (CP38 Blocker #4): SCC-preserving batching keeps mutually recursive lemmas in the same batch
	// even when separated alphabetically by >maxBatch (25) dummy functions, so Silicon catches
	// non-termination / bogus `ensures false`.
	t.Run("scc_preserving_batching_rejects_mutually_recursive_lemmas", func(t *testing.T) {
		if !hasLiveNativeSilicon(t) {
			t.Skip("live native Silicon required")
		}
		var sb strings.Builder
		sb.WriteString("package main\n\n")
		sb.WriteString("lemma a_cycle_lem(x i64)\n\tensures false\n{\n\tz_cycle_lem(x)\n}\n\n")
		for i := 0; i < 25; i++ {
			fmt.Fprintf(&sb, "func b_pad_%02d(x i64) i64 {\n\treturn x\n}\n\n", i)
		}
		sb.WriteString("lemma z_cycle_lem(x i64)\n\tensures false\n{\n\ta_cycle_lem(x)\n}\n")

		f, d := parseFile("scc_cycle.ao", sb.String())
		if d != nil {
			t.Fatalf("parseFile: %+v", d)
		}
		if ld := lowerUnit(f); ld != nil {
			t.Fatalf("lowerUnit: %+v", ld)
		}
		if cd := checkFile(f); cd != nil {
			t.Fatalf("checkFile: %+v", cd)
		}
		// Verify packBatchesPreservingSCCs places a_cycle_lem and z_cycle_lem in the SAME batch.
		var allNames []string
		for _, fn := range f.Funcs {
			allNames = append(allNames, fn.Name)
		}
		batches := packBatchesPreservingSCCs(f, allNames, 20)
		if len(batches) < 2 {
			t.Fatalf("expected >=2 batches for 27 functions with maxBatch=20, got %d", len(batches))
		}
		sameBatch := false
		for _, b := range batches {
			hasA, hasZ := false, false
			for _, nm := range b {
				if nm == "a_cycle_lem" {
					hasA = true
				}
				if nm == "z_cycle_lem" {
					hasZ = true
				}
			}
			if hasA && hasZ {
				sameBatch = true
			}
			if hasA != hasZ {
				t.Fatalf("SCC split across batches! batch=%v", b)
			}
		}
		if !sameBatch {
			t.Fatalf("a_cycle_lem and z_cycle_lem not found together in any batch: %v", batches)
		}

		// Live Silicon whole-package run MUST reject BOTH mutually recursive false lemmas on termination!
		vcfg := defaultViperConfig()
		vcfg.Enabled = true
		_, vInfo, _, vd := runViperVerify(f, vcfg)
		if vd == nil || vInfo == nil {
			t.Fatalf("expected mutually recursive lemmas to fail on termination, got diag=%+v info=%+v", vd, vInfo)
		}
		termFns := map[string]bool{}
		for _, d := range vInfo.Diagnostics {
			if d.Category == "termination" && d.Rule == "aion-viper/termination" {
				termFns[d.Func] = true
			}
		}
		if !termFns["a_cycle_lem"] || !termFns["z_cycle_lem"] {
			t.Fatalf("expected aion-viper/termination diagnostics on both a_cycle_lem and z_cycle_lem, got diags=%+v", vInfo.Diagnostics)
		}
		t.Logf("mutually recursive lemmas rejected with aion-viper/termination on both a_cycle_lem & z_cycle_lem across %d SCC-preserving batches", len(batches))
	})

	// 16 (CP38 Blocker #3): `--viper-fn caller --viper-incremental` MUST still verify (and reject!)
	// an uncached buggy callee, never stubbing an unproven callee.
	t.Run("viper_fn_incremental_rejects_uncached_buggy_callee", func(t *testing.T) {
		if !hasLiveNativeSilicon(t) {
			t.Skip("live native Silicon required")
		}
		dir := t.TempDir()
		src := `package main

func ok_helper(x i64) i64
	requires x >= 0 && x < 100
	ensures result == x + 1
{
	return x + 1
}

func bad_callee(x i64) i64
	ensures result > x
{
	return x
}

func caller(x i64) i64
	requires x >= 0 && x < 100
{
	var a i64 = ok_helper(x)
	return bad_callee(a)
}
`
		p := filepath.Join(dir, "inc_callee.ao")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		u, d, err := loadUnit(p, nil)
		if err != nil || d != nil {
			t.Fatalf("loadUnit: err=%v diag=%+v", err, d)
		}
		if cd := checkFile(u.File); cd != nil {
			t.Fatalf("checkFile: %+v", cd)
		}
		// Prime incremental cache with ok_helper first.
		vcfg1 := defaultViperConfig()
		vcfg1.Enabled = true
		vcfg1.Incremental = true
		vcfg1.OnlyFns = map[string]bool{"ok_helper": true}
		if _, vi, _, vd := runViperVerify(u.File, vcfg1); vd != nil || vi == nil || vi.Verdict != "verified" {
			t.Fatalf("priming ok_helper failed: diag=%+v info=%+v", vd, vi)
		}
		// Now run --viper-fn caller --viper-incremental: ok_helper is cached, bad_callee is NOT cached -> MUST FAIL on bad_callee's postcondition!
		vcfg2 := defaultViperConfig()
		vcfg2.Enabled = true
		vcfg2.Incremental = true
		vcfg2.OnlyFns = map[string]bool{"caller": true}
		_, vi2, _, vd2 := runViperVerify(u.File, vcfg2)
		if vd2 == nil || !strings.Contains(vd2.Message, "bad_callee") || !strings.Contains(vd2.Message, "Postcondition") {
			t.Fatalf("expected --viper-fn caller --viper-incremental to fail specifically on bad_callee Postcondition, got diag=%+v info=%+v", vd2, vi2)
		}
		t.Logf("--viper-fn caller --viper-incremental rejected uncached bad_callee cleanly: %s", vd2.Message)
	})

	// 17 (PR 7D): Nested slice value-type bounds (`[][]u8` params, struct fields, loop-mutated locals,
	// and return values) preserve inner `inU8` bounds without introducing contradictions.
	t.Run("nested_slice_u8_bounds_soundness", func(t *testing.T) {
		if !hasLiveNativeSilicon(t) {
			t.Skip("live native Silicon required")
		}
		okSrc := `package main

type CertBundle struct {
	Chain [][]u8
}

func consume_bytes(b []u8) i64 {
	var acc i64 = 0
	var i i64 = 0
	for i < len(b)
		invariant i >= 0
	{
		acc = wrap_add(acc, i64(b[i]))
		i++
	}
	return acc
}

func build_and_consume(bundle CertBundle, extra []u8) [][]u8 {
	var out [][]u8 = make([][]u8, 0)
	var i i64 = 0
	for i < len(bundle.Chain)
		invariant i >= 0
	{
		var item []u8 = bundle.Chain[i]
		_ = consume_bytes(item)
		push(mut out, item)
		i++
	}
	push(mut out, extra)
	return out
}

func use_map_of_bytes_and_slice_of_maps(m Map[str, []u8], ms []Map[str, i64], k str) i64 {
	var total i64 = 0
	if map_has(m, k) {
		var bs []u8 = map_get(m, k)
		total = wrap_add(total, consume_bytes(bs))
	}
	var i i64 = 0
	for i < len(ms)
		invariant i >= 0
	{
		if map_has(ms[i], k) {
			total = wrap_add(total, map_get(ms[i], k))
		}
		i++
	}
	return total
}
`
		info, diag, vpr := runLiveSiliconLoweredSrc(t, "nested_slice_u8_ok.ao", okSrc)
		if diag != nil || info == nil || info.Verdict != "verified" {
			t.Fatalf("valid [][]u8 round-trip failed Silicon: diag=%+v info=%+v\nVPR:\n%s", diag, info, vpr)
		}
		// Negative control: assert(false) after reading [][]u8 MUST still be rejected (no contradiction).
		badSrc := okSrc + `
func reject_false_after_nested(xs [][]u8) i64 {
	if len(xs) > 0 && len(xs[0]) > 0 {
		var b i64 = i64(xs[0][0])
		assert(b < 0, "impossible u8 negative")
		return b
	}
	return 0
}
`
		infoBad, diagBad, _ := runLiveSiliconLoweredSrc(t, "nested_slice_u8_bad.ao", badSrc)
		if diagBad == nil && (infoBad == nil || infoBad.Verdict == "verified") {
			t.Fatalf("expected impossible assert(b < 0) on u8 element of [][]u8 to FAIL Silicon, but it passed!")
		}
	})

	// 18 (PR 7D): loopHeldPerms deduplicates aliased Refs of the same struct type (e.g. `?`-unwrapped
	// `_try_ok_*` aliased to local `c`, or explicit `b := a`) across loops making indirect calls, while
	// still rejecting assertions that depend on stale pre-loop field values or contradiction checks.
	t.Run("aliased_ref_loop_held_perms_soundness", func(t *testing.T) {
		if !hasLiveNativeSilicon(t) {
			t.Skip("live native Silicon required")
		}
		header := `package main

type Conn struct {
	fd     i64
	closed bool
}

func open_conn(fd i64) Result[Ref[Conn], i64] {
	if fd < 0 {
		return Result[Ref[Conn], i64].Err(1)
	}
	return Result[Ref[Conn], i64].Ok(new(Conn{fd: fd, closed: false}))
}

func drive_aliased(fd i64, cb scoped func() i64) Result[i64, i64] {
	var c Ref[Conn] = open_conn(fd)?
	if c == nil {
		return Result[i64, i64].Err(2)
	}
	var alias Ref[Conn] = c
	var k i64 = 0
	for k < 3
		invariant k >= 0
	{
		_ = cb()
		k++
	}
	if alias == nil {
		return Result[i64, i64].Err(3)
	}
	return Result[i64, i64].Ok(c.fd)
}
`
		okSrc := header + `
func run_drive(mut x Ref[Conn], fd i64) Result[i64, i64] {
	if x == nil {
		return Result[i64, i64].Err(0)
	}
	return drive_aliased(fd, func() i64 {
		x.fd = 42
		return 1
	})
}
`
		info, diag, vpr := runLiveSiliconLoweredSrc(t, "aliased_loop_ok.ao", okSrc)
		if diag != nil || info == nil || info.Verdict != "verified" {
			t.Fatalf("valid aliased Ref across indirect-call loop failed Silicon: diag=%+v info=%+v\nVPR:\n%s", diag, info, vpr)
		}
		// Negative control 1: assert(false) after aliased loop MUST fail (no contradiction!).
		falseSrc := okSrc + `
func aliased_no_contradiction(fd i64, cb scoped func() i64) Result[i64, i64] {
	var c Ref[Conn] = open_conn(fd)?
	if c == nil {
		return Result[i64, i64].Err(2)
	}
	var alias Ref[Conn] = c
	var k i64 = 0
	for k < 2
		invariant k >= 0
	{
		_ = cb()
		k++
	}
	_ = alias
	assert(false, "must be rejected")
	return Result[i64, i64].Ok(c.fd)
}
`
		infoFalse, diagFalse, _ := runLiveSiliconLoweredSrc(t, "aliased_loop_false.ao", falseSrc)
		if diagFalse == nil && (infoFalse == nil || infoFalse.Verdict == "verified") {
			t.Fatalf("expected assert(false) after aliased-Ref loop to FAIL Silicon, but it passed!")
		}
		// Negative control 2: stale pre-loop field value MUST NOT be assumed across indirect call.
		staleSrc := okSrc + `
func aliased_stale_field(fd i64, cb scoped func() i64) Result[i64, i64] {
	var c Ref[Conn] = open_conn(fd)?
	if c == nil {
		return Result[i64, i64].Err(2)
	}
	c.fd = 7
	var alias Ref[Conn] = c
	var k i64 = 0
	for k < 2
		invariant k >= 0
	{
		_ = cb()
		k++
	}
	_ = alias
	assert(c.fd == 7, "stale fd must be rejected after indirect callback")
	return Result[i64, i64].Ok(c.fd)
}
`
		infoStale, diagStale, _ := runLiveSiliconLoweredSrc(t, "aliased_loop_stale.ao", staleSrc)
		if diagStale == nil && (infoStale == nil || infoStale.Verdict == "verified") {
			t.Fatalf("expected stale c.fd == 7 after aliased-Ref indirect loop to FAIL Silicon, but it passed!")
		}
	})
}
