package main

import "testing"

// A range wider than INT64_MAX must reach both halves and stay in bounds.
func TestRandRangeWide(t *testing.T) {
	out, rc := buildAndRunA2(t, "rand_wide", `package main

func main(os OS) i64 {
	var r Rand = os.rand_seeded(42)
	var lows i64 = 0
	var highs i64 = 0
	var i i64 = 0
	for i < 200 {
		i = i + 1
		v := r.range(-9223372036854775807, 9223372036854775807)
		if v > 0 { highs = highs + 1 } else { lows = lows + 1 }
	}
	assert(lows > 20)
	assert(highs > 20)
	return 0
}
`)
	if rc != 0 {
		t.Fatalf("rc=%d out=%s", rc, out)
	}
}
