package main

import (
	"strings"
	"testing"
)

// TestViperMapKeysSoundness verifies that the integer-key width postcondition
// emitted on `__aion_map_keys_*` allows sound loop iteration & ordering over
// `map_keys(m)` on `Map[i64, i64]` and `Map[str, i64]` WITHOUT introducing an
// inconsistency that proves `false`.
func TestViperMapKeysSoundness(t *testing.T) {
	goodSrc := `package mksound

func sum_keys(m Map[i64, i64]) i64 {
	ks := map_keys(m)
	var i i64 = 0
	var cnt i64 = 0
	for i < len(ks) {
		k := ks[i]
		if k >= 0 && cnt < 9223372036854775807 {
			cnt = cnt + 1
		}
		i++
	}
	return cnt
}
`
	assertViperAccepts(t, "map_keys_i64_ok", goodSrc)

	// Trigger result[0] and result[1] so both the int-width and strict-order
	// quantifiers fire: `a < b` MUST pass, and `assert(false)` on line 9 MUST be
	// the ONLY failure reported by Silicon.
	badI64Src := `package mksound

func probe_i64(m Map[i64, i64]) i64 {
	ks := map_keys(m)
	if len(ks) >= 2 {
		a := ks[0]
		b := ks[1]
		assert(a < b, "order")
		assert(false, "must fail")
	}
	return 0
}
`
	vInfo, vDiag, vpr := runLiveSiliconSrc(t, "map_keys_i64_probe.ao", badI64Src)
	if !strings.Contains(vpr, "inI64(result[_i])") {
		t.Fatalf("expected int-width postcondition in VPR:\n%s", vpr)
	}
	if hasLiveNativeSilicon(t) {
		if vDiag == nil || (vInfo != nil && vInfo.Verdict == "verified") {
			t.Fatalf("expected Silicon to reject assert(false) after map_keys(Map[i64,i64]), got info=%+v diag=%+v", vInfo, vDiag)
		}
		if !strings.Contains(vDiag.Message, "Assertion false might not hold") || !strings.Contains(vDiag.Message, ":9)") {
			t.Fatalf("expected failure specifically on assert(false) line 9, got: %s", vDiag.Message)
		}
		if strings.Contains(vDiag.Message, ":8)") {
			t.Fatalf("expected order assertion on line 8 to pass (quantifiers must fire), got: %s", vDiag.Message)
		}
	}

	// Twin test for Map[str, i64]: trigger result[0], result[1] and verify
	// `assert(false)` on line 9 is rejected cleanly.
	badStrSrc := `package mksound

func probe_str(m Map[str, i64]) i64 {
	ks := map_keys(m)
	if len(ks) >= 2 {
		a := ks[0]
		b := ks[1]
		assert(a != b, "distinct")
		assert(false, "must fail")
	}
	return 0
}
`
	vInfo2, vDiag2, _ := runLiveSiliconSrc(t, "map_keys_str_probe.ao", badStrSrc)
	if hasLiveNativeSilicon(t) {
		if vDiag2 == nil || (vInfo2 != nil && vInfo2.Verdict == "verified") {
			t.Fatalf("expected Silicon to reject assert(false) after map_keys(Map[str,i64]), got info=%+v diag=%+v", vInfo2, vDiag2)
		}
		if !strings.Contains(vDiag2.Message, "Assertion false might not hold") || !strings.Contains(vDiag2.Message, ":9)") {
			t.Fatalf("expected failure specifically on assert(false) line 9, got: %s", vDiag2.Message)
		}
		if strings.Contains(vDiag2.Message, ":8)") {
			t.Fatalf("expected distinct-key assertion on line 8 to pass, got: %s", vDiag2.Message)
		}
	}
}
