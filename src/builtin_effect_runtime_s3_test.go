package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestS3BuiltinPureOperandOrderAndPendingRefWrites verifies that classifying `cap` as
// BuiltinPure preserves strict left-to-right operand evaluation order and observes pending
// Ref[T] field writes under both `--proof-opt` and `--no-proof-opt`.
func TestS3BuiltinPureOperandOrderAndPendingRefWrites(t *testing.T) {
	src := `package main

type Holder struct {
    xs []i64
    bs []u8
    fs []f32
    ss []str
}

func push_and_cap(mut xs []i64) i64 {
    var i i64 = 0
    for i < 64 {
        push(mut xs, i)
        i++
    }
    return cap(xs)
}

func take_two(a i64, b i64) i64 {
    if a == b {
        return 1
    }
    return 0
}

func take_first(a i64, b i64) i64 {
    _ = b
    return a
}

func main() i64 {
    var xs []i64 = make([]i64, 0)
    cap0 := cap(xs)
    // Operand order: first argument cap(xs) must be evaluated BEFORE push_and_cap(mut xs) grows xs.
    same := take_two(cap(xs), push_and_cap(mut xs))
    cap1 := cap(xs)
    assert(cap1 > cap0, "push_and_cap must grow slice capacity")
    assert(same == 0, "first arg cap(xs) must observe pre-push capacity")

    // Verify exact pre-push value via direct comparison.
    var xs2 []i64 = make([]i64, 0)
    before2 := cap(xs2)
    got_before := take_first(cap(xs2), push_and_cap(mut xs2))
    assert(got_before == before2, "first arg cap(xs2) must equal saved pre-push cap")
    assert(cap(xs2) > before2, "second arg push_and_cap must have grown xs2")

    // Pending Ref[T] field writes must be visible to subsequent cap() and slicing operations.
    var r = new(Holder{
        xs: []i64{1},
        bs: []u8{1},
        fs: []f32{1.0},
        ss: []str{"a"},
    })
    ys := []i64{10, 20, 30, 40, 50}
    r.xs = ys
    n := cap(r.xs)
    assert(n == cap(ys), "cap(r.xs) must see pending Ref field write")
    si := r.xs[1:4]
    assert(len(si) == 3 && si[0] == 20 && si[2] == 40, "r.xs[1:4] must see pending Ref field write")

    yb := []u8{7, 8, 9, 10}
    r.bs = yb
    assert(cap(r.bs) == cap(yb), "cap(r.bs) must see pending Ref field write")
    sb := r.bs[1:3]
    assert(len(sb) == 2 && sb[0] == 8 && sb[1] == 9, "r.bs[1:3] must see pending Ref field write")

    yf := []f32{2.0, 4.0, 6.0}
    r.fs = yf
    assert(cap(r.fs) == cap(yf), "cap(r.fs) must see pending Ref field write")
    sf := r.fs[0:2]
    assert(len(sf) == 2 && sf[0] == 2.0 && sf[1] == 4.0, "r.fs[0:2] must see pending Ref field write")

    ystr := []str{"x", "y", "z"}
    r.ss = ystr
    assert(cap(r.ss) == cap(ystr), "cap(r.ss) must see pending Ref field write")
    ss := r.ss[1:3]
    assert(len(ss) == 2 && ss[0] == "y" && ss[1] == "z", "r.ss[1:3] must see pending Ref field write")

    print_str("ok")
    return 0
}
`
	for _, noOpt := range []bool{false, true} {
		name := "proof_opt"
		if noOpt {
			name = "no_proof_opt"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			aoPath := filepath.Join(dir, "main.ao")
			binPath := filepath.Join(dir, "prog")
			if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			u, d, err := loadUnit(aoPath, nil)
			if err != nil || d != nil {
				t.Fatalf("loadUnit: err=%v diag=%v", err, d)
			}
			u.File.SetCfg(CompilerConfig{NoProofOpt: noOpt, NoCache: true})
			if d := checkFile(u.File); d != nil {
				t.Fatalf("checkFile: %v", d)
			}
			if _, d := proveFile(u.File); d != nil {
				t.Fatalf("proveFile: %v", d)
			}
			if noOpt {
				u.File.Elisions = nil
			}
			if err := buildNative(u.File, binPath, nil); err != nil {
				t.Fatalf("buildNative(noOpt=%v): %v", noOpt, err)
			}
			out, runErr := exec.Command(binPath).CombinedOutput()
			if runErr != nil || string(out) != "ok" {
				t.Fatalf("run(noOpt=%v): err=%v out=%q", noOpt, runErr, string(out))
			}
		})
	}
}
