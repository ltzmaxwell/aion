package main

import "testing"

// TestViperMapKeysSoundness verifies that the integer-key width postcondition
// emitted on `__aion_map_keys_*` allows sound loop iteration over `map_keys(m)`
// on `Map[i64, i64]` WITHOUT introducing an inconsistency that proves `false`.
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

	badSrc := `package mksound

func unsound_probe(m Map[i64, i64]) i64 {
	ks := map_keys(m)
	_ = len(ks)
	assert(false, "map_keys must never introduce a contradiction")
	return 0
}
`
	assertViperRejects(t, "map_keys_i64_no_contradiction", badSrc, "inI64(result[_i])")
}
