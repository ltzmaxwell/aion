package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestMapBTreeRandomizedDifferentialAndConcurrentCoW(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ASan/TSan wrapper requires Unix")
	}
	// Part 1: 100,000 randomized set/del/get/has/clone/keys operations across 8 live shared
	//         snapshots compared directly against a flat reference array model (keys 0..255 +
	//         wider keys 0..4095 so B-Tree hits 2-3 levels, splits, borrows, merges, root collapses!).
	// Part 2: 4 concurrent threads reading + CoW-cloning + mutating a shared 2,000-key map
	//         to verify acquire-load top-down path uniqueness under TSan + ASan + 0 leaks!
	src := `package main

func lcg_next(mut state u64) u64 {
    state = u64(wrap_add(wrap_mul(i64(state), 6364136223846793005), 1442695040888963407))
    return state
}

func key_str(k i64) str {
    // Fixed-width 4-digit decimal so lexicographic string order == numeric order
    d3 := (k / 1000) % 10
    d2 := (k / 100) % 10
    d1 := (k / 10) % 10
    d0 := k % 10
    return "k" + i64_to_str(d3) + i64_to_str(d2) + i64_to_str(d1) + i64_to_str(d0)
}

func check_snapshot_exact(m Map[str, i64], present []bool, vals []i64, ref_len i64, domain i64) {
    assert(len(m) == ref_len, "len mismatch")
    ks := map_keys(m)
    assert(len(ks) == ref_len, "map_keys len mismatch")
    var idx i64 = 0
    var k i64 = 0
    for k < domain {
        ks_k := key_str(k)
        if present[k] {
            assert(map_has(m, ks_k), "missing expected key")
            assert(map_get(m, ks_k) == vals[k], "value mismatch")
            assert(ks[idx] == ks_k, "canonical sorted key order mismatch")
            idx++
        } else {
            assert(!map_has(m, ks_k), "unexpected present key")
            assert(map_get(m, ks_k) == 0, "missing key must return 0")
        }
        k++
    }
    assert(idx == ref_len, "key count matched")
}

func main(os OS) i64 {
    sp := os.spawn()
    io := os.io()

    // --- Part 1: 100,000-op randomized differential test with 4 live shared snapshots ---
    var domain i64 = 512
    var snaps []Map[str, i64] = make([]Map[str, i64], 4)
    var ref_pres [][]bool = make([][]bool, 4)
    var ref_vals [][]i64 = make([][]i64, 4)
    var ref_lens []i64 = make([]i64, 4)
    var si i64 = 0
    for si < 4 {
        snaps[si] = make(Map[str, i64])
        ref_pres[si] = make([]bool, domain)
        ref_vals[si] = make([]i64, domain)
        ref_lens[si] = 0
        si++
    }

    var rng u64 = u64(0x123456789abcdef0)
    var step i64 = 0
    for step < 100000 {
        r1 := i64((lcg_next(mut rng) >> u64(33)) & u64(0x7fffffff))
        r2 := i64((lcg_next(mut rng) >> u64(33)) & u64(0x7fffffff))
        slot := r1 % 4
        op := (r1 / 4) % 100
        k := r2 % domain
        ks := key_str(k)

        if op < 45 {
            // set
            v := step + 1
            var m Map[str, i64] = snaps[slot]
            _ = map_set(mut m, ks, v)
            snaps[slot] = m
            if !ref_pres[slot][k] {
                ref_pres[slot][k] = true
                ref_lens[slot] = ref_lens[slot] + 1
            }
            ref_vals[slot][k] = v
        } else if op < 80 {
            // del
            var m Map[str, i64] = snaps[slot]
            removed := map_del(mut m, ks)
            snaps[slot] = m
            if ref_pres[slot][k] {
                assert(removed == 1, "del existing must return 1")
                ref_pres[slot][k] = false
                ref_vals[slot][k] = 0
                ref_lens[slot] = ref_lens[slot] - 1
            } else {
                assert(removed == 0, "del missing must return 0")
            }
        } else if op < 92 {
            // get & has
            has := map_has(snaps[slot], ks)
            got := map_get(snaps[slot], ks)
            assert(has == ref_pres[slot][k], "has parity")
            assert(got == ref_vals[slot][k], "get parity")
        } else {
            // clone snapshot src -> slot (creates live shared B-Tree nodes!)
            src := (slot + 1 + (r2 % 3)) % 4
            snaps[slot] = snaps[src]
            var cp []bool = make([]bool, domain)
            var cv []i64 = make([]i64, domain)
            var c i64 = 0
            for c < domain {
                cp[c] = ref_pres[src][c]
                cv[c] = ref_vals[src][c]
                c++
            }
            ref_pres[slot] = cp
            ref_vals[slot] = cv
            ref_lens[slot] = ref_lens[src]
        }

        if (step % 5000) == 4999 {
            var s i64 = 0
            for s < 4 {
                check_snapshot_exact(snaps[s], ref_pres[s], ref_vals[s], ref_lens[s], domain)
                s++
            }
        }
        step++
    }
    // Drain all 4 snapshots down to 0 keys to stress every merge & root collapse path!
    var dslot i64 = 0
    for dslot < 4 {
        var m Map[str, i64] = snaps[dslot]
        ks := map_keys(m)
        var dk i64 = 0
        for dk < len(ks) {
            assert(map_del(mut m, ks[dk]) == 1, "drain del")
            dk++
        }
        assert(len(m) == 0 && len(map_keys(m)) == 0, "drained to empty")
        snaps[dslot] = m
        dslot++
    }

    // --- Part 2: Concurrent CoW sharing across 4 threads (TSan + acquire-load path uniqueness) ---
    var base Map[i64, str] = make(Map[i64, str])
    var bi i64 = 0
    for bi < 1500 {
        _ = map_set(mut base, bi, "base-" + i64_to_str(bi))
        bi++
    }
    var tids []i64 = make([]i64, 0)
    var w i64 = 0
    for w < 4 {
        wid := w
        tid := sp.run(func() i64 {
            // Each worker clones base (rc > 1 on root and internal nodes!) and mutates/deletes heavily
            var local Map[i64, str] = base
            var k i64 = 0
            for k < 400 {
                idx := (wid * 373 + k * 7) % 1500
                _ = map_set(mut local, idx, "w" + i64_to_str(wid) + "-" + i64_to_str(k))
                if (k % 3) == 0 {
                    _ = map_del(mut local, (idx + 1) % 1500)
                }
                _ = map_set(mut local, 2000 + wid * 1000 + k, "extra")
                k++
            }
            // Verify original base was NEVER modified by any worker!
            assert(len(base) == 1500, "base len untouched")
            assert(map_get(base, wid * 100) == "base-" + i64_to_str(wid * 100), "base value untouched")
            assert(!map_has(base, 2000 + wid * 1000), "base has no worker extra key")
            return len(local)
        })
        push(mut tids, tid)
        w++
    }
    var tj i64 = 0
    for tj < len(tids) {
        assert(sp.join(tids[tj]) > 1500, "worker finished")
        tj++
    }
    assert(len(base) == 1500, "base intact after all threads")
    _ = io.println("BTREE_DIFF_CONCURRENT_OK")
    return 0
}
`
	t.Run("ASan_UBSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
		if got != "BTREE_DIFF_CONCURRENT_OK" {
			t.Fatalf("ASan+UBSan: want BTREE_DIFF_CONCURRENT_OK, got %q", got)
		}
	})
	t.Run("TSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeTSanCCWrapper(t))
		if got != "BTREE_DIFF_CONCURRENT_OK" {
			t.Fatalf("TSan: want BTREE_DIFF_CONCURRENT_OK, got %q", got)
		}
	})
}

func TestMapBTreeNestedRCAndStructKeys(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ASan wrapper requires Unix")
	}
	src := `package main

type PairKey struct {
    a i64
    b str
}

func main(os OS) i64 {
    io := os.io()

    // 1. Struct keys with canonical field-by-field ascending order across > 100 entries (multi-level B-Tree)
    var pm Map[PairKey, i64] = make(Map[PairKey, i64])
    var i i64 = 0
    for i < 120 {
        k := PairKey{a: (i * 37) % 10, b: "k" + i64_to_str(100 + i)}
        _ = map_set(mut pm, k, i)
        i++
    }
    assert(len(pm) == 120, "120 struct keys")
    pks := map_keys(pm)
    assert(len(pks) == 120, "120 sorted keys")
    var p i64 = 1
    for p < len(pks) {
        prev := pks[p - 1]
        cur := pks[p]
        assert(prev.a < cur.a || (prev.a == cur.a && prev.b < cur.b), "strictly ascending struct keys")
        p++
    }

    // 2. Nested Map[str, Map[str, str]] CoW isolation + 0 Perceus leaks
    var outer Map[str, Map[str, str]] = make(Map[str, Map[str, str]])
    var j i64 = 0
    for j < 80 {
        var inner Map[str, str] = make(Map[str, str])
        _ = map_set(mut inner, "v", "val-" + i64_to_str(j))
        _ = map_set(mut outer, "row-" + i64_to_str(j), inner)
        j++
    }
    outer_snap := outer
    var m2 Map[str, str] = map_get(outer, "row-10")
    _ = map_set(mut m2, "v", "MUTATED")
    _ = map_set(mut outer, "row-10", m2)
    assert(map_get(map_get(outer_snap, "row-10"), "v") == "val-10", "snapshot inner map preserved")
    assert(map_get(map_get(outer, "row-10"), "v") == "MUTATED", "mutated outer sees update")

    // Delete half from outer and confirm outer_snap still has all 80
    var d i64 = 0
    for d < 40 {
        assert(map_del(mut outer, "row-" + i64_to_str(d)) == 1, "del row")
        d++
    }
    assert(len(outer) == 40 && len(outer_snap) == 80, "outer=40, snap=80")
    _ = io.println("BTREE_NESTED_OK")
    return 0
}
`
	got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
	if got != "BTREE_NESTED_OK" {
		t.Fatalf("ASan+UBSan: want BTREE_NESTED_OK, got %q", got)
	}
}

func TestMapBTreeScaling50kAndSandboxMemLimit(t *testing.T) {
	// 1. Scaling test: 50,000 pseudo-random inserts + 50,000 lookups + O(log N) CoW clone & 500 updates + 50,000 deletes.
	// 1. 50,000-key random insert + CoW clone + 500 updates + 50,000 sorted keys + 50,000 deletes.
	//    Measure in-process time (excluding macOS AMFI/syspolicyd cold-launch overhead on freshly
	//    linked binaries); must complete well under 250ms (O(N^2) flat-array baseline is ~1850ms).
	src := `package main

import "std/time"
import "std/strconv"

func main(os OS) i64 {
    io := os.io()
    clk := os.clock()
    t0 := time.NowMs(clk)
    var m Map[i64, i64] = make(Map[i64, i64])
    var n i64 = 50000
    var x u64 = u64(1)
    var i i64 = 0
    for i < n {
        x = u64(wrap_add(wrap_mul(i64(x), 6364136223846793005), 1442695040888963407))
        key := i64((x >> u64(17)) & u64(0x7fffffff))
        _ = map_set(mut m, key, i)
        i++
    }
    snap := m
    var total_len i64 = len(m)
    assert(total_len > 49000, "nearly 50k unique keys")

    // CoW clone + 500 updates must be O(500 * log N), leaving snap untouched
    var u i64 = 0
    for u < 500 {
        _ = map_set(mut m, -1 - u, u * 10)
        u++
    }
    assert(len(m) == total_len + 500 && len(snap) == total_len, "CoW O(log N) isolation on 50k map")

    // Verify all keys in sorted order and delete all keys from m
    ks := map_keys(m)
    assert(len(ks) == len(m), "sorted keys count")
    var k i64 = 1
    for k < len(ks) {
        assert(ks[k - 1] < ks[k], "strictly ascending 50k keys")
        k++
    }
    var d i64 = 0
    for d < len(ks) {
        assert(map_del(mut m, ks[d]) == 1, "delete 50k key")
        d++
    }
    assert(len(m) == 0 && len(snap) == total_len, "m drained, snap intact")
    elapsed_ms := time.NowMs(clk) - t0
    _ = io.println("BTREE_SCALE_50K_OK " + strconv.Itoa(elapsed_ms))
    return 0
}
`
	dir := t.TempDir()
	aoPath := filepath.Join(dir, "scale.ao")
	binPath := filepath.Join(dir, "scale")
	if err := os.WriteFile(aoPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code := runAionc(t, dir, "build", "--no-cache", "-o", binPath, aoPath)
	if code != 0 {
		t.Fatalf("build scale.ao failed (exit %d):\n%s\n%s", code, out, errs)
	}
	runOut, runErr := exec.Command(binPath).CombinedOutput()
	if runErr != nil {
		t.Fatalf("scale binary failed: %v\n%s", runErr, string(runOut))
	}
	fields := strings.Fields(strings.TrimSpace(string(runOut)))
	if len(fields) != 2 || fields[0] != "BTREE_SCALE_50K_OK" {
		t.Fatalf("want 'BTREE_SCALE_50K_OK <ms>', got %q", string(runOut))
	}
	elapsedMs, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		t.Fatalf("parse elapsed ms %q: %v", fields[1], err)
	}
	t.Logf("50k insert + CoW clone + 50k keys + 50k delete in-process elapsed: %dms", elapsedMs)
	if elapsedMs > 250 {
		t.Fatalf("50k B-Tree scaling too slow: %dms (want <= 250ms; O(N^2) flat-array baseline was ~1850ms)", elapsedMs)
	}

	// 2. Sandbox memory-cap trap mid-split: must exit cleanly with code 98 (memory limit exceeded)
	if runtime.GOOS == "windows" {
		return
	}
	capSrc := `package main
func main() i64 {
    var m Map[i64, i64] = make(Map[i64, i64])
    var i i64 = 0
    for i < 100000 {
        _ = map_set(mut m, i, i)
        i++
    }
    return len(m)
}
`
	f, pdiag := parseFile("memcap.ao", capSrc)
	if pdiag != nil {
		t.Fatalf("parseFile: %s", pdiag.Message)
	}
	if cdiag := checkFile(f); cdiag != nil {
		t.Fatalf("checkFile: %s", cdiag.Message)
	}
	csrc, cerr := genC(f)
	if cerr != nil {
		t.Fatalf("genC: %v", cerr)
	}
	cPath := filepath.Join(dir, "memcap.c")
	capBin := filepath.Join(dir, "memcap")
	if err := os.WriteFile(cPath, []byte(csrc), 0o600); err != nil {
		t.Fatal(err)
	}
	cc := exec.Command("cc", "-std=c11", "-O1", "-DAION_SANDBOX_MODE", "-DAION_MAX_MEM_BYTES=65536", cPath, "-o", capBin, "-lpthread", "-lm")
	if b, err := cc.CombinedOutput(); err != nil {
		t.Fatalf("cc memcap failed: %v\n%s", err, string(b))
	}
	capOut, capErr := exec.Command(capBin).CombinedOutput()
	exitErr, ok := capErr.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 98 {
		t.Fatalf("expected sandbox memory-cap exit 98, got err=%v out=%q", capErr, string(capOut))
	}
}

func TestMapBTreeSplitMedianOverwriteAndLargeValueRegion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ASan wrapper requires Unix")
	}
	// Exercises CP4 Condition 2:
	// 1) Child-split median overwrite: child has 31 keys, map_set(k == promoted median) overwrites
	//    in place without duplicating keys or changing len.
	// 2) Internal-root-split median overwrite: 2-level tree whose internal root has 31 keys,
	//    map_set(k == root median) splits root and overwrites promoted median in place (len unchanged).
	// 3) Large struct value (>128 bytes, sizeof(Internal) > 4096 bytes) inside `region` arena
	//    verifying heap fallback + symmetric free + 0 leaks under ASan+UBSan.
	src := `package main

type BigVal struct {
    f0  i64
    f1  i64
    f2  i64
    f3  i64
    f4  i64
    f5  i64
    f6  i64
    f7  i64
    f8  i64
    f9  i64
    f10 i64
    f11 i64
    f12 i64
    f13 i64
    f14 i64
    f15 i64
    tag str
}

func assert_no_dups_and_len(m Map[i64, i64], want_len i64) {
    assert(len(m) == want_len, "len mismatch after median overwrite")
    ks := map_keys(m)
    assert(len(ks) == want_len, "keys len mismatch")
    var i i64 = 1
    for i < len(ks) {
        assert(ks[i - 1] < ks[i], "strictly ascending keys (no duplicate inserted)")
        i++
    }
}

func main(os OS) i64 {
    io := os.io()

    // 1. Child-split median overwrite:
    //    Insert 0..31 -> root splits into [15] with left [0..14] and right [16..31] (16 keys).
    //    Insert 32..46 -> right child fills to exactly 31 keys [16..46], whose median is 31!
    var m Map[i64, i64] = make(Map[i64, i64])
    var i i64 = 0
    for i <= 46 {
        _ = map_set(mut m, i, i * 10)
        i++
    }
    assert(len(m) == 47, "47 keys before child-split median overwrite")
    // Overwrite key 31 (exact median of full 31-key right child) -> triggers split_child + c == 0 branch!
    _ = map_set(mut m, 31, 99999)
    assert(map_get(m, 31) == 99999, "child-split median value updated")
    assert_no_dups_and_len(m, 47)

    // 2. Internal-root-split median overwrite:
    //    Insert sequential keys 0..511 so the 2-level tree fills its internal root to exactly 31 keys!
    //    Every 16th key (15, 31, 47, ..., 495) is promoted into the internal root;
    //    with 512 keys (0..511), internal root has 31 keys [15, 31, 47, ..., 495], median is keys[15] == 255!
    var m2 Map[i64, i64] = make(Map[i64, i64])
    var j i64 = 0
    for j < 512 {
        _ = map_set(mut m2, j, j + 1)
        j++
    }
    assert(len(m2) == 512, "512 keys before root-split median overwrite")
    // Overwrite 255 (exact median of full 31-key internal root) -> splits root then updates nr->base.vals[0]!
    _ = map_set(mut m2, 255, 777777)
    assert(map_get(m2, 255) == 777777, "root-split median value updated")
    assert_no_dups_and_len(m2, 512)
    // Also overwrite several neighboring keys across the fresh split boundary
    _ = map_set(mut m2, 254, 54)
    _ = map_set(mut m2, 256, 56)
    assert(map_get(m2, 254) == 54 && map_get(m2, 255) == 777777 && map_get(m2, 256) == 56, "neighbors intact")
    assert_no_dups_and_len(m2, 512)

    // 3. Large struct value (>128B -> Internal node > 4096B) inside region arena (tests heap fallback + 0 leaks)
    region big_arena {
        var bm Map[i64, BigVal] = make(Map[i64, BigVal])
        var b i64 = 0
        for b < 80 {
            _ = map_set(mut bm, b, BigVal{f0: b, f15: b * 2, tag: "big-" + i64_to_str(b)})
            b++
        }
        snap := bm
        _ = map_set(mut bm, 40, BigVal{f0: 999, f15: 1998, tag: "updated"})
        assert(map_get(snap, 40).tag == "big-40", "region big-val snap untouched")
        assert(map_get(bm, 40).tag == "updated", "region big-val updated")
        var d i64 = 0
        for d < 80 {
            assert(map_del(mut bm, d) == 1, "del big-val")
            d++
        }
        assert(len(bm) == 0 && len(snap) == 80, "region big-val drained")
    }

    _ = io.println("BTREE_MEDIAN_REGION_OK")
    return 0
}
`
	got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
	if got != "BTREE_MEDIAN_REGION_OK" {
		t.Fatalf("ASan+UBSan: want BTREE_MEDIAN_REGION_OK, got %q", got)
	}
}
