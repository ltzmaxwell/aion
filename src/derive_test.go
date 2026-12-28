package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestM83DeriveDebugAndJsonRoundTrip(t *testing.T) {
	src := `package main

@derive(Debug)
enum Status {
    Idle,
    Running(i64),
    Failed(str),
}

@derive(Json, Debug)
type Pos struct {
    x i64
} invariant (p) p.x > 0 && p.x <= 1000

@derive(Json, Debug)
type Record struct {
    id i64
    small_i8 i8
    small_u8 u8
    big_u64 u64
    ratio f64
    active bool
    name str
    note Option[str]
    tags []str
    pos Pos
    unit_val Unit
}

@derive(Debug)
type Box[T] struct {
    val T
}

func test_debug_struct_enum_and_generic() {
    s1 := Status.Idle
    s2 := Status.Running(42)
    s3 := Status.Failed("bad \"quote\"\nline2")
    assert(s1.debug() == "Status.Idle", "enum unit debug")
    assert(s2.debug() == "Status.Running(42)", "enum payload debug")
    assert(s3.debug() == "Status.Failed(\"bad \\\"quote\\\"\\nline2\")", "enum str escape debug")

    p := Pos{x: 7}
    assert(p.debug() == "Pos{x: 7}", "struct debug")

    b1 := Box[i64]{val: 99}
    b2 := Box[str]{val: "hi"}
    assert(b1.debug() == "Box{val: 99}", "generic struct debug i64")
    assert(b2.debug() == "Box{val: \"hi\"}", "generic struct debug str")
}

func test_json_roundtrip_all_types() {
    var tags []str = make([]str, 0)
    push(mut tags, "alpha")
    push(mut tags, "beta\t\"x\"")
    rec := Record{
        id: -9223372036854775807 - 1,
        small_i8: i8(-128),
        small_u8: u8(255),
        big_u64: u64(18446744073709551615),
        ratio: 3.25,
        active: true,
        name: "hello\\world\n\r\t\"ok\"",
        note: Option[str].Some("present"),
        tags: tags,
        pos: Pos{x: 42},
        unit_val: Unit{},
    }
    raw := rec.to_json()
    match Record_from_json(raw) {
        Ok(got) => {
            assert(got.id == -9223372036854775807 - 1, "i64 min roundtrip")
            assert(got.small_i8 == i8(-128), "i8 min roundtrip")
            assert(got.small_u8 == u8(255), "u8 max roundtrip")
            assert(got.big_u64 == u64(18446744073709551615), "u64 max roundtrip")
            assert(got.ratio > 3.24 && got.ratio < 3.26, "f64 roundtrip")
            assert(got.active == true, "bool roundtrip")
            assert(got.name == "hello\\world\n\r\t\"ok\"", "escaped str roundtrip")
            assert((got.note ?? "") == "present", "option some roundtrip")
            assert(len(got.tags) == 2 && got.tags[0] == "alpha" && got.tags[1] == "beta\t\"x\"", "slice roundtrip")
            assert(got.pos.x == 42, "nested invariant struct roundtrip")
        }
        Err(e) => {
            assert(false, "unexpected roundtrip error: " + e)
        }
    }

    // Optional field omitted or explicitly null
    rawNone := "{\"id\":1,\"small_i8\":1,\"small_u8\":2,\"big_u64\":3,\"ratio\":0.5,\"active\":false,\"name\":\"\\u0041\\u03b1\",\"tags\":[],\"pos\":{\"x\":5},\"unit_val\":{}}"
    match Record_from_json(rawNone) {
        Ok(got) => {
            assert((got.note ?? "missing") == "missing", "omitted option defaults to None")
            assert(got.name == "Aα", "unicode escape decoded")
        }
        Err(e) => {
            assert(false, "unexpected omitted option error: " + e)
        }
    }

    rawExplicitNull := "{\"id\":1,\"small_i8\":1,\"small_u8\":2,\"big_u64\":3,\"ratio\":0.5,\"active\":false,\"name\":\"ok\",\"note\":null,\"tags\":[],\"pos\":{\"x\":5},\"unit_val\":{}}"
    match Record_from_json(rawExplicitNull) {
        Ok(got) => {
            assert((got.note ?? "none") == "none", "explicit null decodes to None")
        }
        Err(e) => {
            assert(false, "unexpected explicit null error: " + e)
        }
    }
}
`
	runAionTestFile(t, src)
}

func TestM83DeriveJsonAdversarialAndInvariants(t *testing.T) {
	src := `package main

@derive(Json)
type Pos struct {
    x i64
} invariant (p) p.x > 0 && p.x <= 100

@derive(Json)
type Limits struct {
    a i8
    b u8
    c i64
    d u64
    p Pos
    nested [][]i64
}

func expect_pos_err(raw str, label str) {
    match Pos_from_json(raw) {
        Ok(_) => { assert(false, "expected Err for " + label) }
        Err(_) => {}
    }
}

func expect_limits_err(raw str, label str) {
    match Limits_from_json(raw) {
        Ok(_) => { assert(false, "expected Err for " + label) }
        Err(_) => {}
    }
}

func test_invariants_and_adversarial_json() {
    // Valid invariant case
    match Pos_from_json("{\"x\": 50}") {
        Ok(p) => { assert(p.x == 50, "valid Pos") }
        Err(e) => { assert(false, "valid Pos failed: " + e) }
    }

    // Broken invariant cases MUST return Err without trapping!
    expect_pos_err("{\"x\": 0}", "invariant x==0")
    expect_pos_err("{\"x\": -7}", "invariant x<0")
    expect_pos_err("{\"x\": 101}", "invariant x>100")

    // Syntax / structural adversarial inputs
    expect_pos_err("", "empty")
    expect_pos_err("{", "unterminated")
    expect_pos_err("{}", "missing required field")
    expect_pos_err("{\"x\": 1, \"x\": 2}", "duplicate key")
    expect_pos_err("{\"x\": 1, \"y\": 2}", "unknown key")
    expect_pos_err("{\"x\": 1,}", "trailing comma")
    expect_pos_err("{\"x\": 1} extra", "trailing garbage")
    expect_pos_err("{\"x\": 01}", "leading zero")
    expect_pos_err("{\"x\": +1}", "leading plus")
    expect_pos_err("{\"x\": 1.5}", "float for int")
    expect_pos_err("{\"x\": 99999999999999999999999}", "huge int overflow")
    expect_pos_err("{\"x\": -9223372036854775809}", "i64 underflow")
    expect_pos_err("{\"x\": 9223372036854775808}", "i64 overflow")
    expect_pos_err("{\"x\": \"50\"}", "string for int")
    expect_pos_err("{\"\\u12\": 1}", "truncated unicode escape")
    expect_pos_err("{\"\\uD800\": 1}", "lone surrogate")
    expect_pos_err("{\"\\q\": 1}", "bad escape")

    // Range & nested invariant checks on Limits
    expect_limits_err("{\"a\":128,\"b\":0,\"c\":0,\"d\":0,\"p\":{\"x\":1},\"nested\":[]}", "i8 overflow")
    expect_limits_err("{\"a\":-129,\"b\":0,\"c\":0,\"d\":0,\"p\":{\"x\":1},\"nested\":[]}", "i8 underflow")
    expect_limits_err("{\"a\":0,\"b\":256,\"c\":0,\"d\":0,\"p\":{\"x\":1},\"nested\":[]}", "u8 overflow")
    expect_limits_err("{\"a\":0,\"b\":-1,\"c\":0,\"d\":0,\"p\":{\"x\":1},\"nested\":[]}", "u8 negative")
    expect_limits_err("{\"a\":0,\"b\":0,\"c\":0,\"d\":18446744073709551616,\"p\":{\"x\":1},\"nested\":[]}", "u64 overflow")
    expect_limits_err("{\"a\":0,\"b\":0,\"c\":0,\"d\":0,\"p\":{\"x\":0},\"nested\":[]}", "nested Pos invariant violation")
    expect_limits_err("{\"a\":0,\"b\":0,\"c\":0,\"d\":0,\"p\":{\"x\":1},\"nested\":[[1,]]}", "trailing comma in array")

    // Input size limit > 1 MiB
    var big []u8 = make([]u8, 0)
    var i i64 = 0
    while i < 1048600 {
        push(mut big, u8(32))
        i = i + 1
    }
    expect_pos_err(bytes_to_str(big), "oversize > 1 MiB")
}

@derive(Json)
type DeepNode struct {
    child Option[[]i64]
}

@derive(Json)
type Tree struct {
    val i64
    kids []Tree
}

func test_json_depth_limit() {
    // Construct 70-level deeply nested Tree JSON: {"val":1,"kids":[{"val":1,"kids":[...]}]}
    var open str = ""
    var close str = ""
    var i i64 = 0
    while i < 70 {
        open = open + "{\"val\":1,\"kids\":["
        close = "]}" + close
        i = i + 1
    }
    raw := open + "{\"val\":1,\"kids\":[]}" + close
    match Tree_from_json(raw) {
        Ok(_) => { assert(false, "expected depth limit error") }
        Err(e) => { assert(str_find(e, "depth") >= 0, "depth error message: " + e) }
    }
}
`
	runAionTestFile(t, src)
}

func TestM83DeriveNegativeSecurityAndSoundness(t *testing.T) {
	cases := []struct {
		name     string
		wantCode string
		wantMsg  string
		src      string
	}{
		{
			name:     "unknown_derive_eq_rejected",
			wantCode: "E001_PARSE_ERROR",
			wantMsg:  "unknown @derive target",
			src: `package main
@derive(Eq)
type P struct { x i64 }
func main() i64 { return 0 }
`,
		},
		{
			name:     "unknown_derive_cli_rejected",
			wantCode: "E001_PARSE_ERROR",
			wantMsg:  "unknown @derive target",
			src: `package main
@derive(Cli)
type P struct { x i64 }
func main() i64 { return 0 }
`,
		},
		{
			name:     "derive_json_on_enum_rejected",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "only supported on structs",
			src: `package main
@derive(Json)
enum Color { Red, Blue }
func main() i64 { return 0 }
`,
		},
		{
			name:     "derive_json_direct_secret_rejected",
			wantCode: "E109_SECRET_FLOW_LEAK",
			wantMsg:  "`@secret` field",
			src: `package main
@derive(Json)
type Cred struct {
    user str
    @secret token str
}
func main() i64 { return 0 }
`,
		},
		{
			name:     "derive_debug_direct_secret_rejected",
			wantCode: "E109_SECRET_FLOW_LEAK",
			wantMsg:  "`@secret` field",
			src: `package main
@derive(Debug)
type Cred struct {
    @secret token str
}
func main() i64 { return 0 }
`,
		},
		{
			name:     "derive_json_transitive_secret_rejected",
			wantCode: "E109_SECRET_FLOW_LEAK",
			wantMsg:  "`@secret` field",
			src: `package main
type Inner struct {
    @secret key str
}
@derive(Json)
type Outer struct {
    inner Inner
}
func main() i64 { return 0 }
`,
		},
		{
			name:     "derive_debug_generic_secret_rejected",
			wantCode: "E109_SECRET_FLOW_LEAK",
			wantMsg:  "`@secret` field",
			src: `package main
type SecretBox struct {
    @secret key str
}
@derive(Debug)
type Wrapper[T] struct {
    v T
}
func main() i64 {
    @secret k := "shh"
    w := Wrapper[SecretBox]{v: SecretBox{key: k}}
    _ = w.debug()
    return 0
}
`,
		},
		{
			name:     "derive_json_capability_rejected",
			wantCode: "E107_CAPABILITY_FORGE",
			wantMsg:  "capability field",
			src: `package main
@derive(Json)
type Holder struct {
    dir Dir
}
func main() i64 { return 0 }
`,
		},
		{
			name:     "derive_json_transitive_capability_rejected",
			wantCode: "E107_CAPABILITY_FORGE",
			wantMsg:  "capability field",
			src: `package main
type Inner struct {
    net Net
}
@derive(Json)
type Outer struct {
    inner Inner
}
func main() i64 { return 0 }
`,
		},
		{
			name:     "derive_json_spec_only_invariant_rejected",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "spec-only invariant",
			src: `package main
@derive(Json)
type Sorted struct {
    xs []i64
} invariant (s) forall v in s.xs: v >= 0
func main() i64 { return 0 }
`,
		},
		{
			name:     "derive_debug_method_conflict_rejected",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "conflicts with existing method",
			src: `package main
@derive(Debug)
type Dup struct {
    x i64
}
func (self Dup) debug() str { return "custom" }
func main() i64 { return 0 }
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, d := checkM83Source(t, tc.src)
			if d == nil {
				t.Fatalf("expected error %s containing %q, got nil", tc.wantCode, tc.wantMsg)
			}
			if d.ErrorCode != tc.wantCode {
				t.Fatalf("got error code %s (%s), want %s", d.ErrorCode, d.Message, tc.wantCode)
			}
			if !strings.Contains(d.Message, tc.wantMsg) {
				t.Fatalf("got message %q, want substring %q", d.Message, tc.wantMsg)
			}
		})
	}
}

func TestM83ExpandRoundTrip(t *testing.T) {
	dir := t.TempDir()
	aionc := toolsAionc(t)
	cacheDir := filepath.Join(dir, ".aion-cache")

	src := `package main

@derive(
    Json,
    Debug,
)
type Item struct {
    id i64
    label str
    tag Option[str]
} invariant (it) it.id > 0

func process(raw str) Result[str, str] {
    it := Item_from_json(raw)?
    // String containing literal "@derive(Json)" must NOT be corrupted by aionc expand (M3)
    marker := "@derive(Json)"
    assert(len(marker) > 0, "literal preserved")
    return Result[str, str].Ok(it.debug() + "|" + it.to_json())
}

func main() i64 {
    r := process("{\"id\":7,\"label\":\"widget\",\"tag\":\"v1\"}")
    match r {
        Ok(out) => { print_str(out + "\n") }
        Err(e) => { print_str("ERR:" + e + "\n") }
    }
    rBad := process("{\"id\":0,\"label\":\"bad\"}")
    match rBad {
        Ok(_) => { print_str("UNEXPECTED_OK\n") }
        Err(e) => { print_str("INV_ERR:" + e + "\n") }
    }
    return 0
}
`
	origPath := filepath.Join(dir, "orig.ao")
	if err := os.WriteFile(origPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Run `aionc expand orig.ao`
	expCmd := exec.Command(aionc, "expand", origPath)
	expOut, err := expCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("aionc expand failed: %v\n%s", err, string(expOut))
	}
	expandedSrc := string(expOut)
	for _, ln := range strings.Split(expandedSrc, "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "@derive(") {
			t.Fatalf("expanded source still contains active @derive annotation:\n%s", ln)
		}
	}
	if !strings.Contains(expandedSrc, "func Item_from_json") || !strings.Contains(expandedSrc, "func (self Item) debug() str") {
		t.Fatalf("expanded source missing derived functions:\n%s", expandedSrc)
	}

	expPath := filepath.Join(dir, "expanded.ao")
	if err := os.WriteFile(expPath, expOut, 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Run `aionc check` on BOTH original and expanded files
	for _, p := range []string{origPath, expPath} {
		chk := exec.Command(aionc, "check", p)
		chk.Env = append(os.Environ(), "AION_CACHE_DIR="+cacheDir)
		if out, err := chk.CombinedOutput(); err != nil {
			t.Fatalf("aionc check %s failed: %v\n%s", filepath.Base(p), err, string(out))
		}
	}

	// 3. Run `aionc run` on BOTH and verify bit-for-bit identical output!
	run1 := exec.Command(aionc, "run", origPath)
	run1.Env = append(os.Environ(), "AION_CACHE_DIR="+cacheDir)
	out1, err1 := run1.CombinedOutput()
	if err1 != nil {
		t.Fatalf("aionc run orig.ao failed: %v\n%s", err1, string(out1))
	}
	run2 := exec.Command(aionc, "run", expPath)
	run2.Env = append(os.Environ(), "AION_CACHE_DIR="+cacheDir)
	out2, err2 := run2.CombinedOutput()
	if err2 != nil {
		t.Fatalf("aionc run expanded.ao failed: %v\n%s", err2, string(out2))
	}
	if string(out1) != string(out2) {
		t.Fatalf("orig vs expanded output mismatch!\norig:\n%s\nexpanded:\n%s", string(out1), string(out2))
	}
	if !strings.Contains(string(out1), `Item{id: 7, label: "widget", tag: Some("v1")}|{"id":7,"label":"widget","tag":"v1"}`) {
		t.Fatalf("unexpected runtime output:\n%s", string(out1))
	}
	if !strings.Contains(string(out1), "INV_ERR:json failed struct invariant for Item") {
		t.Fatalf("expected invariant rejection message, got:\n%s", string(out1))
	}
}

func TestM83ReviewRegressionsPillar2(t *testing.T) {
	// Runtime regressions for Claude Pillar 2 review:
	// M1 (struct with generic Box[i64] field derives Json + Debug),
	// M5 (UTF-16 surrogate pair emoji "\uD83D\uDE00", f32 overflow 1e300 rejected cleanly),
	// L5 (depth=64 accepted, depth=65 rejected).
	src := `package main

@derive(Json, Debug)
type Box[T] struct {
    v T
}

@derive(Json, Debug)
type Outer struct {
    b Box[i64]
    f f32
    s str
}

func test_m1_generic_field_and_m5_surrogates_and_f32() {
    // M1 + M5 surrogate pair emoji \uD83D\uDE00 == 😀
    raw := "{\"b\":{\"v\":42},\"f\":1.5,\"s\":\"hi \\uD83D\\uDE00!\"}"
    match Outer_from_json(raw) {
        Ok(o) => {
            assert(o.b.v == 42, "generic Box[i64] field decoded")
            assert(o.f > f32(1.49) && o.f < f32(1.51), "f32 decoded")
            assert(o.s == "hi 😀!", "UTF-16 surrogate pair decoded to UTF-8 emoji")
            encoded := o.to_json()
            match Outer_from_json(encoded) {
                Ok(rt) => { assert(rt.b.v == 42 && rt.s == "hi 😀!", "generic outer roundtrip") }
                Err(e) => { assert(false, "roundtrip failed: " + e) }
            }
        }
        Err(e) => { assert(false, "Outer_from_json failed: " + e) }
    }

    // M5: f32 overflow (1e300 fits f64 but overflows f32) MUST return Err, never trap/Inf!
    match Outer_from_json("{\"b\":{\"v\":1},\"f\":1e300,\"s\":\"ok\"}") {
        Ok(_) => { assert(false, "expected f32 range error") }
        Err(e) => { assert(str_find(e, "f32") >= 0, "f32 range err: " + e) }
    }

    // M5: unpaired surrogates still rejected
    match Outer_from_json("{\"b\":{\"v\":1},\"f\":1.0,\"s\":\"\\uD83D\"}") {
        Ok(_) => { assert(false, "expected unpaired high surrogate error") }
        Err(_) => {}
    }
    match Outer_from_json("{\"b\":{\"v\":1},\"f\":1.0,\"s\":\"\\uDE00\"}") {
        Ok(_) => { assert(false, "expected unpaired low surrogate error") }
        Err(_) => {}
    }
}
`
	runAionTestFile(t, src)

	// Compile-time negative regressions for H1, M6, L2:
	negCases := []struct {
		name     string
		wantCode string
		wantMsg  string
		src      string
	}{
		{
			name:     "h1_arithmetic_invariant_refused_in_derive_json",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "trap-free field invariants",
			src: `package main
@derive(Json)
type Range struct {
    a i64
    b i64
} invariant (r) r.a + r.b <= 100
func main() i64 { return 0 }
`,
		},
		{
			name:     "h1_indexed_invariant_refused_in_derive_json",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "trap-free field invariants",
			src: `package main
@derive(Json)
type NonEmpty struct {
    xs []i64
} invariant (r) r.xs[0] > 0
func main() i64 { return 0 }
`,
		},
		{
			name:     "m6_user_cannot_hijack_derive_helper",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "reserved @derive helper name",
			src: `package main
func _aion_drv_quote(s str) str { return "\"" + s + "\"" }
@derive(Json)
type P struct { s str }
func main() i64 { return 0 }
`,
		},
		{
			name:     "l2_unused_generic_secret_derive_rejected_eagerly",
			wantCode: "E109_SECRET_FLOW_LEAK",
			wantMsg:  "`@secret` field",
			src: `package main
@derive(Debug)
type Vault[T] struct {
    @secret key str
    val T
}
func main() i64 { return 0 }
`,
		},
		{
			name:     "l2_unused_generic_enum_json_rejected_eagerly",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "only supported on structs",
			src: `package main
@derive(Json)
enum Maybe[T] { None, Some(T) }
func main() i64 { return 0 }
`,
		},
	}
	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			_, d := checkM83Source(t, tc.src)
			if d == nil {
				t.Fatalf("expected error %s containing %q, got nil", tc.wantCode, tc.wantMsg)
			}
			if d.ErrorCode != tc.wantCode {
				t.Fatalf("got error code %s (%s), want %s", d.ErrorCode, d.Message, tc.wantCode)
			}
			if !strings.Contains(d.Message, tc.wantMsg) {
				t.Fatalf("got message %q, want substring %q", d.Message, tc.wantMsg)
			}
		})
	}
}

// Calls of what @derive writes for a generic type are resolved before that code exists.
func TestDerivedOfGenericTypes(t *testing.T) {
	dir, aionc := t.TempDir(), toolsAionc(t)
	run := func(path string) (string, error) {
		cmd := exec.Command(aionc, "run", path)
		cmd.Env = append(os.Environ(), "AION_CACHE_DIR="+filepath.Join(dir, ".aion-cache"))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	write := func(name, src string) string {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("box/box.ao", `package box

@derive(Debug, Json)
type G[T] struct { A T }
@derive(Debug, Json)
type hid[T] struct { A T }
func Hid() hid[i64] { return hid[i64]{A: 1} }
func Read() i64 {
    match hid_from_json[i64]("{\"A\":8}") {
        Ok(v) => { return v.A }
        Err(_) => { return 0 }
    }
}
`)
	good := write("good.ao", `package main

import "box"

@derive(Json, Debug)
type G[T] struct { B T }
@derive(Debug)
type E[T] enum { No, Has(T) }
type H struct { G G[i64] }
func id[T](x T) T { return x }
func read(s str) Result[str, str] {
    far := box.G_from_json[str](s)?
    own := id(G_from_json[G[i64]]("{\"B\":{\"B\":7}}")?)
    return Result[str, str].Ok(far.to_json() + own.debug() + id(own.B.debug()))
}
func main() i64 {
    match read("{\"A\":\"k\"}") {
        Ok(v) => { print_str(v) }
        Err(e) => { print_str(e) }
    }
    print_str(E[i64].Has(3).debug())
    print_str(late().debug())
    print_str(H{G: late()}.Get().to_json())
    a, b := two()
    print_i64(id(b.B) + id(a.B))
    print_i64(box.Read())
    return 0
}
func two() (G[i64], G[i64]) { return late(), late() }
func (h H) Get() G[i64] { return h.G }
func late() G[i64] { return G[i64]{B: 5} }
`)
	want := `{"A":"k"}G{B: G{B: 7}}G{B: 7}E.Has(3)G{B: 5}{"B":5}108`
	if out, err := run(good); err != nil || !strings.Contains(out, want) {
		t.Errorf("want %s, got %s", want, out)
	}
	for call, want := range map[string]string{
		`box.hid_from_json[i64]("x")`:         "E316_PRIVATE_NAME",
		`box.Hid().debug()`:                   "E316_PRIVATE_NAME",
		`box.G_from_json("x")`:                "write box.G_from_json[T](...)",
		`box.G_from_json[i64, i64]("x")`:      "expects 1 type arg(s), got 2",
		`box.G_from_json[i64](3)`:             "cannot assign i64 to str",
		`box.G_from_json[Map[str, i64]]("x")`: "@derive",
	} {
		p := write("bad.ao", "package main\n\nimport \"box\"\n\nfunc main() i64 {\n    _ = "+call+"\n    return 0\n}\n")
		if out, err := run(p); err == nil || !strings.Contains(out, want) {
			t.Errorf("%s: want %q, got %s", call, want, out)
		}
	}
}
