package main

import (
	"strings"
	"testing"
)

func TestGnoproveFullSpecEmission(t *testing.T) {
	src := `package main

type Counter struct {
	count i64
} invariant (c) c.count >= 0

enum Mode {
	Inc
	Reset
}

enum Res {
	Ok(i64)
	Err(i64)
}

func Step(mut c Counter, m Mode, d i64) Res
	nopanic
	requires c.count >= 0 && d >= 0 && d <= 1000 && c.count <= 1000000
	ensures c.count >= 0
{
	match m {
		Mode.Inc => {
			c.count = c.count + d
			return Res.Ok(c.count)
		}
		Mode.Reset => {
			c.count = 0
			return Res.Ok(0)
		}
	}
	return Res.Err(1)
}

func sum_rec(n i64) i64
	nopanic
	requires n >= 0 && n <= 100
	decreases n
	ensures result >= n
{
	if n == 0 {
		return 0
	}
	return n + sum_rec(n - 1)
}

func all_pos(s []i64) i64
	ensures result >= 0 && result <= 1
	ensures result == 1 ==> forall k, x in s: x > 0
{
	var i i64 = 0
	for i < len(s)
		invariant 0 <= i && i <= len(s)
		invariant forall k, x in s where i64(k) < i: x > 0
		decreases len(s) - i
	{
		if s[i] <= 0 {
			return 0
		}
		i = i + 1
	}
	return 1
}

func bump_map(mut m Map[str, i64], k str) i64
	requires has(m, k) ==> (m[k] >= 0 && m[k] <= 1000)
	ensures has(m, k) && result >= 1
	ensures forall other: str where other != k: has(m, other) == old(has(m, other)) && m[other] == old(m[other])
{
	var v i64 = 1
	if map_has(m, k) == 1 {
		v = map_get(m, k) + 1
	}
	map_set(mut m, k, v)
	return v
}
`
	f, diag := parseFile("test_gnoprove.ao", src)
	if diag != nil {
		t.Fatalf("parseFile failed: %s", diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile failed: %s", diag.Message)
	}
	obs, diag := proveFile(f)
	if diag != nil {
		t.Fatalf("proveFile failed: %s", diag.Message)
	}
	tier2Pending := 0
	for _, o := range obs {
		if o.Status == "tier2_pending" {
			tier2Pending++
		}
	}
	if tier2Pending == 0 {
		t.Fatalf("expected tier2_pending obligations for forall/has specs, got 0")
	}

	gno, err := emitGnoWithOptions(f, GnoEmitOptions{ForVerify: true})
	if err != nil {
		t.Fatalf("emitGnoWithOptions failed: %v", err)
	}
	wants := []string{
		"// @ invariant Counter(c): c.count >= 0",
		"// @ nopanic",
		"// @ decreases n",
		"// @ decreases int64(len(s)) - i",
		"func _aion_map_has_str_i64(m map[string]int64, k string) int64",
		"forall k int :: {view(s)[k]}",
		"forall other string :: {has(m, other)}",
		"type Mode int64",
		"type Res struct",
		"p_Ok  int64",
	}
	for _, w := range wants {
		if !strings.Contains(gno, w) {
			t.Errorf("emitted Gno missing %q\n--- GNO ---\n%s", w, gno)
		}
	}
}

func TestGnoParenRightAndCPostStateEnsures(t *testing.T) {
	src := `package test
type Sec struct {
	depth i64
}

func restore_depth(mut st Sec, target i64) i64
	requires target >= 0
	ensures st.depth == target
	ensures result == 1
{
	st.depth = target
	return 1
}

func sub_assoc(a i64, b i64, c i64) i64
	requires b >= c
	requires a >= b - c
	ensures result == a - (b - c)
{
	return a - (b - c)
}

func main() i64 {
	var st Sec = Sec{depth: 0}
	_ = restore_depth(mut st, 3)
	return sub_assoc(10, 5, 2)
}
`
	f, diag := parseFile("test_paren_post.ao", src)
	if diag != nil {
		t.Fatalf("parseFile failed: %s", diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile failed: %s", diag.Message)
	}
	if _, diag := proveFile(f); diag != nil {
		t.Fatalf("proveFile failed: %s", diag.Message)
	}
	gno, err := emitGnoWithOptions(f, GnoEmitOptions{ForVerify: true})
	if err != nil {
		t.Fatalf("emitGnoWithOptions failed: %v", err)
	}
	if !strings.Contains(gno, "a - (b - c)") {
		t.Fatalf("expected right-hand parens preserved as `a - (b - c)`, got:\n%s", gno)
	}
	csrc, err := genC(f)
	if err != nil {
		t.Fatalf("genC failed: %v", err)
	}
	if strings.Contains(csrc, "_pre_st->depth") {
		t.Fatalf("ensures without old() must check post-state st->depth, not _pre_st->depth:\n%s", csrc)
	}
	if !strings.Contains(csrc, "st->depth") {
		t.Fatalf("expected post-state st->depth check in C codegen:\n%s", csrc)
	}
}
