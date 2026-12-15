package main

import (
	"os"
	"path/filepath"
	"testing"
)

func checkMustProveAll(t *testing.T, name, src string, minProven int) []Obligation {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, name+".ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(p, nil)
	if err != nil || diag != nil {
		t.Fatalf("%s loadUnit: err=%v diag=%+v", name, err, diag)
	}
	obs, pdiag := proveFile(u.File)
	if pdiag != nil {
		t.Fatalf("%s proveFile failed: %+v", name, pdiag)
	}
	proven := 0
	for _, ob := range obs {
		if ob.Status != "proven" {
			t.Fatalf("%s: expected all obligations proven, got %+v", name, ob)
		}
		proven++
	}
	if proven < minProven {
		t.Fatalf("%s: expected >= %d proven obligations, got %d", name, minProven, proven)
	}
	return obs
}

func TestProver71RelationalAndDeltaIfJoin(t *testing.T) {
	// 1. Direct if/else clamping and tiered fee logic without splitting out helper fns.
	checkMustProveAll(t, "if_clamp_fee", `package main

func compute_fee_direct(amount i64, tier i64) i64
    requires amount >= 0 && amount <= 1000000000
    requires tier >= 0 && tier <= 2
    ensures result >= 0 && result <= amount
{
    var fee i64 = 0
    var min_fee i64 = 1
    if tier == 0 {
        fee = amount / 400
        min_fee = 5
    } else if tier == 1 {
        fee = amount / 1000
        min_fee = 2
    } else {
        fee = amount / 2500
        min_fee = 1
    }
    if fee < min_fee {
        if amount < min_fee {
            fee = amount
        } else {
            fee = min_fee
        }
    }
    return fee
}

func main() i64 { return compute_fee_direct(1000, 0) }
`, 1)

	// 2. Conditional counter increment inside loop preserves `0 <= accepted <= t` directly (no d_acc workaround).
	checkMustProveAll(t, "if_loop_counter", `package main

func count_evens(xs []i64) i64
    requires len(xs) <= 1000
    ensures result >= 0 && result <= len(xs)
{
    var accepted i64 = 0
    var rejected i64 = 0
    var i i64 = 0
    for i < len(xs)
        invariant i >= 0 && i <= len(xs)
        invariant accepted >= 0 && accepted <= i
        invariant rejected >= 0 && rejected <= i
    {
        if xs[i] >= 0 {
            accepted = accepted + 1
        } else {
            rejected = rejected + 1
        }
        i = i + 1
    }
    return accepted
}

func main() i64 { return 0 }
`, 4)

	// 3. Conditional colon tracking inside byte scan loop proves `colon < i` directly.
	checkMustProveAll(t, "if_colon_scan", `package main

func find_colon(buf []u8) i64
    requires len(buf) <= 4096
    ensures result >= -1 && result < len(buf)
{
    var n i64 = len(buf)
    var i i64 = 0
    var colon i64 = -1
    for i < n
        invariant i >= 0 && i <= n
        invariant colon >= -1 && colon < i
    {
        var b u8 = buf[i]
        if i64(b) == 58 {
            if colon < 0 {
                colon = i
            }
        }
        i = i + 1
    }
    return colon
}

func main() i64 { return 0 }
`, 3)

	// 4. Conditional slice push joins `len(xs)` cleanly: old_len <= len(xs) <= old_len + 1.
	checkMustProveAll(t, "if_push_len_join", `package main

func maybe_push(mut xs []i64, flag i64) i64
    requires len(xs) <= 100
    ensures result >= old(len(xs)) && result <= old(len(xs)) + 1
{
    if flag != 0 {
        push(mut xs, 42)
    }
    return len(xs)
}

func main() i64 { return 0 }
`, 1)
}
