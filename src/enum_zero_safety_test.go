package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnumZeroSafetyCompileTimeRefusals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"empty-struct-lit", `package main
type Job struct { Id i64, Res Result[i64, str] }
func main() i64 {
    j := Job{}
    _ = j
    return 0
}`, "E200_TYPE_ERROR"},
		{"omitted-result-field", `package main
type Job struct { Id i64, Res Result[i64, str] }
func main() i64 {
    j := Job{Id: 1}
    _ = j
    return 0
}`, "E200_TYPE_ERROR"},
		{"nested-omitted-result-field", `package main
type Inner struct { Res Result[i64, str] }
type Outer struct { In Inner }
func main() i64 {
    o := Outer{}
    _ = o
    return 0
}`, "E200_TYPE_ERROR"},
		{"make-slice-result-nonzero", `package main
func main() i64 {
    xs := make([]Result[i64, str], 1)
    _ = xs
    return 0
}`, "E200_TYPE_ERROR"},
		{"make-slice-result-dynamic", `package main
func f(n i64) i64 {
    xs := make([]Result[i64, str], n)
    return len(xs)
}
func main() i64 { return f(0) }`, "E200_TYPE_ERROR"},
		{"make-slice-payload-enum", `package main
enum R { Ok(i64), Err(str) }
func main() i64 {
    xs := make([]R, 2)
    _ = xs
    return 0
}`, "E200_TYPE_ERROR"},
		{"make-mutex-no-init", `package main
func main() i64 {
    m := make(Mutex[Result[i64, str]])
    _ = m
    return 0
}`, "E200_TYPE_ERROR"},
		{"chan-recv-1-result", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    r := chan_recv(ch)
    _ = r
    return 0
}`, "E200_TYPE_ERROR"},
		{"chan-try-recv-1-result", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    r := chan_try_recv(ch)
    _ = r
    return 0
}`, "E200_TYPE_ERROR"},
		{"chan-recv-timeout-1-result", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    r := chan_recv_timeout(ch, 1)
    _ = r
    return 0
}`, "E200_TYPE_ERROR"},
		{"chan-recv-reassign", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    var r Result[i64, str] = Result[i64, str].Ok(1)
    var ok bool = false
    r, ok = chan_recv(ch)
    _ = r
    _ = ok
    return 0
}`, "E200_TYPE_ERROR"},
		{"chan-recv-with-mut-mutex", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    mu := make(Mutex[Result[i64, str]], Result[i64, str].Err("s"))
    var ok bool = true
    with mut p := mu { p, ok = chan_recv(ch) }
    _ = ok
    return 0
}`, "E200_TYPE_ERROR"},
		{"chan-recv-with-mut-ref", `package main
type Box struct { R Result[i64, str] }
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    var b Ref[Box] = new(Box{R: Result[i64, str].Err("s")})
    var ok bool = true
    with mut p := b.R { p, ok = chan_recv(ch) }
    _ = ok
    return 0
}`, "E200_TYPE_ERROR"},
		{"chan-recv-with-mut-slice", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    var xs []Result[i64, str] = []Result[i64, str]{Result[i64, str].Err("s")}
    var ok bool = true
    with mut p := xs[0] { p, ok = chan_recv(ch) }
    _ = ok
    return 0
}`, "E200_TYPE_ERROR"},
		{"chan-recv-slice-target", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    var xs []Result[i64, str] = []Result[i64, str]{Result[i64, str].Err("s")}
    var ok bool = true
    xs[0], ok = chan_recv(ch)
    _ = ok
    return 0
}`, "E200_TYPE_ERROR"},
		{"chan-recv-field-target", `package main
type Box struct { R Result[i64, str] }
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    var b Box = Box{R: Result[i64, str].Err("s")}
    var ok bool = true
    b.R, ok = chan_recv(ch)
    _ = ok
    return 0
}`, "E200_TYPE_ERROR"},
		{"chan-recv-return-wrapper", `package main
func recv(ch Chan[Result[i64, str]]) (Result[i64, str], bool) {
    return chan_recv(ch)
}
func main() i64 { return 0 }`, "E200_TYPE_ERROR"},
		{"chan-recv-closure-return", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    g := func() (Result[i64, str], bool) { return chan_recv(ch) }
    _ = g
    return 0
}`, "E200_TYPE_ERROR"},
		{"chan-recv-closure-mutate-local", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    var r Result[i64, str] = Result[i64, str].Ok(1)
    var ok bool = true
    g := func() i64 {
        r, ok = chan_recv(ch)
        return 0
    }
    _ = g()
    _ = r
    _ = ok
    return 0
}`, "E200_TYPE_ERROR"},
		{"generic-make-slice-result", `package main
func mk[T](n i64) []T { return make([]T, n) }
func main() i64 {
    xs := mk[Result[i64, str]](1)
    return len(xs)
}`, "E200_TYPE_ERROR"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"main.ao": tc.src})
			_, errOut, code := runAionc(t, dir, "check", "main.ao")
			if code == 0 || !strings.Contains(errOut, tc.want) {
				t.Fatalf("expected %s, got exit=%d stderr=%q", tc.want, code, errOut)
			}
		})
	}
}

func TestEnumZeroSafetyAllowedForms(t *testing.T) {
	t.Parallel()
	src := `package main

enum Color { Red, Green }
type Job struct { Id i64, Res Result[i64, str] }
type OptHolder struct { O Option[Result[i64, str]], C Color, Xs []Result[i64, str], M Map[str, Result[i64, str]] }

func main() i64 {
    os := make([]Option[Result[i64, str]], 2)
    match os[0] {
        None => {}
        Some(_) => { assert(false, "expected None") }
    }
    h := OptHolder{}
    assert(len(h.Xs) == 0 && len(h.M) == 0, "empty containers")
    match h.C {
        Red => {}
        Green => { assert(false, "expected Red") }
    }
    var empty []Result[i64, str] = make([]Result[i64, str], 0)
    assert(len(empty) == 0, "empty result slice")
    xs := []Result[i64, str]{Result[i64, str].Ok(7)}
    j := Job{Id: 1, Res: xs[0]}
    mu := make(Mutex[Job], j)
    got := mutex_get(mu)
    assert(got.Id == 1, "mutex get")
    var m Map[str, Result[i64, str]] = make(Map[str, Result[i64, str]])
    map_set(mut m, "k", Result[i64, str].Ok(9))
    assert(map_has(m, "k") && match_ok(map_get(m, "k")) == 9, "map hit")
    assert(!(map_has(m, "miss") && match_ok(map_get(m, "miss")) == 9), "short-circuit miss")
    ch := make(Chan[Result[i64, str]], 2)
    _ = chan_send(ch, Result[i64, str].Ok(42))
    _ = chan_send(ch, Result[i64, str].Ok(99))
    _, _ = chan_recv(ch)
    v, ok := chan_recv(ch)
    assert(ok && match_ok(v) == 99, "chan hit")
    chan_close(ch)
    v2, ok2 := chan_recv(ch)
    assert(!(ok2 && match_ok(v2) == 1), "short-circuit chan miss")
    if !ok2 {
        print_str("ENUM_ZERO_OK\n")
        return 0
    }
    _ = v2
    return 1
}

func match_ok(r Result[i64, str]) i64 {
    match r {
        Ok(x) => { return x }
        Err(_) => { return -1 }
    }
}
`
	dir := writeTree(t, map[string]string{"main.ao": src})
	out, errOut, code := runAionc(t, dir, "run", "main.ao")
	if code != 0 || !strings.Contains(out, "ENUM_ZERO_OK") {
		t.Fatalf("allowed forms failed (exit=%d): stdout=%q stderr=%q", code, out, errOut)
	}
}

func TestEnumZeroSafetyRuntimeTraps(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		src     string
		wantErr string
		wantOut string
	}{
		{"map-get-miss", `package main
func main() i64 {
    var m Map[str, Result[i64, str]] = make(Map[str, Result[i64, str]])
    r := map_get(m, "missing")
    match r { Ok(v) => { return v } Err(_) => { return 1 } }
}`, "map key not found", ""},
		{"nil-mutex-get", `package main
type Holder struct { Mu Mutex[Result[i64, str]] }
func main() i64 {
    h := Holder{}
    r := mutex_get(h.Mu)
    match r { Ok(v) => { return v } Err(_) => { return 1 } }
}`, "nil Mutex[T] dereference", ""},
		{"chan-closed-read-match", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    chan_close(ch)
    r, _ := chan_recv(ch)
    match r { Ok(v) => { return v } _ => { return 1 } }
}`, "use of uninitialized enum value", ""},
		{"chan-try-recv-empty-read", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    r, ok := chan_try_recv(ch)
    _ = ok
    match r { Ok(v) => { return v } Err(_) => { return 1 } }
}`, "use of uninitialized enum value", ""},
		{"chan-timeout-read", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    r, ok := chan_recv_timeout(ch, 1)
    _ = ok
    match r { Ok(v) => { return v } Err(_) => { return 1 } }
}`, "use of uninitialized enum value", ""},
		{"chan-nil-read", `package main
type C struct { Ch Chan[Result[i64, str]] }
func main() i64 {
    c := C{}
    r, ok := chan_recv(c.Ch)
    _ = ok
    match r { Ok(v) => { return v } Err(_) => { return 1 } }
}`, "use of uninitialized enum value", ""},
		{"chan-return-v-move-shortcut", `package main
type Job struct { Id i64, Res Result[str, str] }
func next(ch Chan[Job]) Job {
    v, ok := chan_recv(ch)
    _ = ok
    return v
}
func main() i64 {
    ch := make(Chan[Job], 1)
    chan_close(ch)
    j := next(ch)
    print_i64(j.Id)
    return 0
}`, "use of uninitialized enum value", ""},
		{"chan-return-some-v-shortcut", `package main
type Job struct { Id i64, Res Result[str, str] }
func next(ch Chan[Job]) Option[Job] {
    v, ok := chan_recv(ch)
    _ = ok
    return Option[Job].Some(v)
}
func main() i64 {
    ch := make(Chan[Job], 1)
    chan_close(ch)
    _ = next(ch)
    return 0
}`, "use of uninitialized enum value", ""},
		{"chan-read-scalar-field-v-id", `package main
type Job struct { Id i64, Res Result[i64, str] }
func main() i64 {
    ch := make(Chan[Job], 1)
    chan_close(ch)
    v, ok := chan_recv(ch)
    _ = ok
    x := v.Id
    print_i64(x)
    return 0
}`, "main.ao:8", ""},
		{"chan-read-enum-field-v-res", `package main
type Job struct { Id i64, Res Result[i64, str] }
func main() i64 {
    ch := make(Chan[Job], 1)
    chan_close(ch)
    v, ok := chan_recv(ch)
    _ = ok
    r := v.Res
    match r { Ok(x) => { return x } Err(_) => { return 1 } }
}`, "use of uninitialized enum value", ""},
		{"chan-with-immutable-projection", `package main
type Job struct { Id i64, Res Result[i64, str] }
func main() i64 {
    ch := make(Chan[Job], 1)
    chan_close(ch)
    v, ok := chan_recv(ch)
    _ = ok
    with x := v { print_i64(x.Id) }
    return 0
}`, "use of uninitialized enum value", ""},
		{"chan-defer-read", `package main
func use(r Result[i64, str]) i64 {
    match r { Ok(x) => { return x } Err(_) => { return 1 } }
}
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    chan_close(ch)
    v, ok := chan_recv(ch)
    _ = ok
    defer use(v)
    return 0
}`, "use of uninitialized enum value", ""},
		{"chan-left-to-right-order", `package main
func say(s str) i64 {
    print_str(s)
    return 1
}
func take(a i64, r Result[i64, str]) i64 {
    _ = r
    return a
}
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    chan_close(ch)
    v, ok := chan_recv(ch)
    _ = ok
    return take(say("BEFORE_TRAP\n"), v)
}`, "use of uninitialized enum value", "BEFORE_TRAP"},
		{"chan-before-struct-invariant", `package main
type PosJob struct { Id i64, Res Result[i64, str] } invariant (j) j.Id > 0
func take(j PosJob) i64 { return j.Id }
func main() i64 {
    ch := make(Chan[PosJob], 1)
    chan_close(ch)
    v, ok := chan_recv(ch)
    _ = ok
    return take(v)
}`, "use of uninitialized enum value", ""},
		{"chan-closure-capture-traps", `package main
func main() i64 {
    ch := make(Chan[Result[i64, str]], 1)
    chan_close(ch)
    v, ok := chan_recv(ch)
    g := func() i64 {
        if ok {
            match v { Ok(x) => { return x } Err(_) => { return 1 } }
        }
        return 0
    }
    return g()
}`, "use of uninitialized enum value", ""},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"main.ao": tc.src})
			out, errOut, code := runAionc(t, dir, "run", "main.ao")
			if code == 0 || !strings.Contains(errOut, tc.wantErr) {
				t.Fatalf("expected trap %q, got exit=%d stdout=%q stderr=%q", tc.wantErr, code, out, errOut)
			}
			if tc.wantOut != "" && !strings.Contains(out, tc.wantOut) {
				t.Fatalf("expected stdout %q before trap, got %q", tc.wantOut, out)
			}
		})
	}
}

func TestEnumZeroSafetyNopanic(t *testing.T) {
	t.Parallel()
	bodySrc := `package main
func bad(m Map[str, Result[i64, str]], k str) i64 nopanic {
    r := map_get(m, k)
    match r { Ok(x) => { return x } Err(_) => { return 0 } }
}
func main() i64 { return 0 }`
	dir1 := writeTree(t, map[string]string{"main.ao": bodySrc})
	if _, errOut, code := runAionc(t, dir1, "check", "main.ao"); code == 0 || !strings.Contains(errOut, "E314_NOPANIC_UNPROVEN") {
		t.Fatalf("expected E314_NOPANIC_UNPROVEN on unguarded map_get body, got exit=%d stderr=%q", code, errOut)
	}

	clauseSrc := `package main
pure func is_ok(r Result[i64, str]) bool {
    match r { Ok(_) => { return true } Err(_) => { return false } }
}
func bad_ensures(m Map[str, Result[i64, str]], k str) i64
    ensures is_ok(map_get(m, k))
    nopanic
{
    return 0
}
func main() i64 { return 0 }`
	dir2 := writeTree(t, map[string]string{"main.ao": clauseSrc})
	if _, errOut, code := runAionc(t, dir2, "check", "main.ao"); code == 0 || !strings.Contains(errOut, "E314_NOPANIC_UNPROVEN") {
		t.Fatalf("expected E314_NOPANIC_UNPROVEN on unguarded map_get in ensures, got exit=%d stderr=%q", code, errOut)
	}
}

func TestEnumZeroSafetyEmitGnoMapGet(t *testing.T) {
	t.Parallel()
	src := `package p
func check_map(m Map[str, Result[i64, str]], k str) i64 {
    if map_has(m, k) && is_ok(map_get(m, k)) {
        return 1
    }
    return 0
}
func is_ok(r Result[i64, str]) bool {
    match r { Ok(_) => { return true } Err(_) => { return false } }
}
`
	dir := writeTree(t, map[string]string{"p.ao": src})
	out, errOut, code := runAionc(t, dir, "emit-gno", "p.ao")
	if code != 0 {
		t.Fatalf("emit-gno failed: %s", errOut)
	}
	if !strings.Contains(out, "map key not found") {
		t.Fatalf("emit-gno output missing map key not found panic:\n%s", out)
	}
}

func TestEnumZeroSafetyExternCInvalidTag(t *testing.T) {
	t.Parallel()
	cSrc := `#include <stdint.h>
typedef struct { int32_t tag; union { int64_t _dummy; int64_t v_Ok; int64_t v_Err; } u; } BadRes;
typedef struct { int64_t v_Id; BadRes v_R; } BadBox;
BadRes make_bad_res(void) { BadRes r = {0}; r.tag = 7; return r; }
void corrupt_res(BadRes* out) { out->tag = 9; }
void corrupt_box(BadBox* out) { out->v_R.tag = 11; }
`
	cases := []struct {
		name string
		src  string
	}{
		{"direct-return", `package main
enum R { Ok(i64), Err(i64) }
extern "C" func make_bad_res() R
func main() i64 {
    r := make_bad_res()
    match r { Ok(x) => { return x } Err(e) => { return e } }
}`},
		{"direct-return-nopanic", `package main
enum R { Ok(i64), Err(i64) }
extern "C" func make_bad_res() R nopanic
func use() i64 nopanic {
    r := make_bad_res()
    match r { Ok(x) => { return x } Err(e) => { return e } }
}
func main() i64 { return use() }`},
		{"fnwrap-call", `package main
enum R { Ok(i64), Err(i64) }
extern "C" func make_bad_res() R
func call(f func() R) R { return f() }
func main() i64 {
    r := call(make_bad_res)
    _ = r
    return 0
}`},
		{"mut-enum-out-param", `package main
enum R { Ok(i64), Err(i64) }
extern "C" func corrupt_res(mut r R)
func main() i64 {
    var r R = R.Ok(1)
    corrupt_res(mut r)
    _ = r
    return 0
}`},
		{"mut-struct-out-param", `package main
enum R { Ok(i64), Err(i64) }
type Box struct { Id i64, R R }
extern "C" func corrupt_box(mut b Box)
func main() i64 {
    var b Box = Box{Id: 1, R: R.Ok(1)}
    corrupt_box(mut b)
    _ = b
    return 0
}`},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "bad.c"), []byte(cSrc), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "main.ao"), []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			out, errOut, code := runAionc(t, dir, "run", "--c-src", "bad.c", "main.ao")
			if code == 0 || !strings.Contains(errOut, "invalid enum tag") {
				t.Fatalf("expected invalid enum tag trap, got exit=%d stdout=%q stderr=%q", code, out, errOut)
			}
		})
	}
}

func TestEnumZeroSafetyViper(t *testing.T) {
	if !hasLiveNativeSilicon(t) {
		t.Skip("no live Viper")
	}
	cases := []struct {
		name     string
		src      string
		wantPass bool
	}{
		{"map-get-guarded-short-circuit", `package main
pure func is_ok(r Result[i64, str]) bool {
    match r { Ok(_) => { return true } Err(_) => { return false } }
}
func f(m Map[str, Result[i64, str]], k str) bool {
    return map_has(m, k) && is_ok(map_get(m, k))
}
func main() i64 { return 0 }`, true},
		{"map-get-deleted-in-loop-fails", `package main
func f(mut m Map[str, Result[i64, str]], k str) i64 {
    if !map_has(m, k) {
        return 0
    }
    var i i64 = 0
    while i < 2
        invariant i >= 0 && i <= 2
    {
        r := map_get(m, k)
        _ = r
        map_del(mut m, k)
        i = i + 1
    }
    return 0
}
func main() i64 { return 0 }`, false},
		{"chan-ok-short-circuit-passes", `package main
type Job struct { Id i64, Res Result[i64, str] }
func f(ch Chan[Job]) bool {
    v, ok := chan_recv(ch)
    return ok && v.Id >= 0
}
func main() i64 { return 0 }`, true},
		{"chan-unguarded-read-fails", `package main
type Job struct { Id i64, Res Result[i64, str] }
func f(ch Chan[Job]) i64 {
    v, ok := chan_recv(ch)
    _ = ok
    return v.Id
}
func main() i64 { return 0 }`, false},
		{"loop-inv-guarded-passes", `package main
type Job struct { Id i64, Res Result[i64, str] }
func f(ch Chan[Job]) i64 {
    v, ok := chan_recv(ch)
    var i i64 = 0
    while i < 1
        invariant i >= 0 && i <= 1
        invariant ok ==> (v.Id == v.Id)
    {
        i = i + 1
    }
    return i
}
func main() i64 { return 0 }`, true},
		{"loop-inv-unguarded-v-fails", `package main
type Job struct { Id i64, Res Result[i64, str] }
func f(ch Chan[Job]) i64 {
    v, ok := chan_recv(ch)
    _ = ok
    var i i64 = 0
    while i < 1
        invariant i >= 0 && i <= 1
        invariant v.Id == v.Id
    {
        i = i + 1
    }
    return i
}
func main() i64 { return 0 }`, false},
		{"ensures-unguarded-map-get-fails", `package main
pure func is_ok(r Result[i64, str]) bool {
    match r { Ok(_) => { return true } Err(_) => { return false } }
}
func f(m Map[str, Result[i64, str]], k str) i64
    ensures is_ok(map_get(m, k)) || !is_ok(map_get(m, k))
{
    return 0
}
func main() i64 { return 0 }`, false},
		{"ensures-guarded-map-get-passes", `package main
pure func is_ok(r Result[i64, str]) bool {
    match r { Ok(_) => { return true } Err(_) => { return false } }
}
func f(m Map[str, Result[i64, str]], k str) i64
    ensures map_has(m, k) ==> (is_ok(map_get(m, k)) || !is_ok(map_get(m, k)))
{
    return 0
}
func main() i64 { return 0 }`, true},
		{"loop-inv-unguarded-map-get-fails", `package main
pure func is_ok(r Result[i64, str]) bool {
    match r { Ok(_) => { return true } Err(_) => { return false } }
}
func f(m Map[str, Result[i64, str]], k str) i64 {
    var i i64 = 0
    while i < 1
        invariant i >= 0 && i <= 1
        invariant forall j: i64 where j == 0: is_ok(map_get(m, k)) || !is_ok(map_get(m, k))
    {
        i = i + 1
    }
    return i
}
func main() i64 { return 0 }`, false},
		{"loop-inv-guarded-map-get-passes", `package main
pure func is_ok(r Result[i64, str]) bool {
    match r { Ok(_) => { return true } Err(_) => { return false } }
}
func f(m Map[str, Result[i64, str]], k str) i64 {
    var i i64 = 0
    while i < 1
        invariant i >= 0 && i <= 1
        invariant forall j: i64 where j == 0: map_has(m, k) ==> (is_ok(map_get(m, k)) || !is_ok(map_get(m, k)))
    {
        i = i + 1
    }
    return i
}
func main() i64 { return 0 }`, true},
		{"indirect-fn-map-return-passes", `package main
func take(m Map[str, i64]) i64 { return len(m) }
func g(f func() Map[str, i64]) i64 { return take(f()) }
func main() i64 { return 0 }`, true},
		{"indirect-fn-contracted-map-return-passes", `package main
func take(m Map[str, i64]) i64 { return len(m) }
func g(f func() Map[str, i64] ensures len(result) >= 0) i64 { return take(f()) }
func main() i64 { return 0 }`, true},
		{"indirect-fn-distinct-slice-width-stubs", `package main
func g(a func() []u8, b func() []i64) i64 {
    x := a()
    y := b()
    if len(x) > 0 { return 1 }
    if len(y) > 0 { return 2 }
    return 0
}
func main() i64 { return 0 }`, true},
		{"indirect-fn-distinct-map-width-stubs", `package main
func g(a func() Map[str, u8], b func() Map[str, i64]) i64 {
    x := a()
    y := b()
    if len(x) > 0 { return 1 }
    if len(y) > 0 { return 2 }
    return 0
}
func main() i64 { return 0 }`, true},
		{"nopanic-map-get-discharged-by-viper", `package main
func get_or(m Map[str, Result[i64, str]], k str) i64 nopanic {
    if map_has(m, k) {
        r := map_get(m, k)
        match r { Ok(x) => { return x } Err(_) => { return -1 } }
    }
    return 0
}
func main() i64 { return 0 }`, true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{"main.ao": tc.src})
			out, errOut, code := runAionc(t, dir, "check", "--viper", "main.ao")
			if tc.wantPass && code != 0 {
				t.Fatalf("expected Viper pass, got exit=%d stdout=%q stderr=%q", code, out, errOut)
			}
			if !tc.wantPass && (code == 0 || !strings.Contains(errOut, "E311_VIPER_FAILED")) {
				t.Fatalf("expected E311_VIPER_FAILED, got exit=%d stdout=%q stderr=%q", code, out, errOut)
			}
		})
	}
}

func TestEnumZeroSafetyRuledStructMapAndExternMulti(t *testing.T) {
	t.Parallel()
	// F1: direct map_get and std/maps.Values on a ruled struct holding Result.
	f1Src := `package main
import "std/maps"
type Pos struct { N i64, R Result[i64, str] } invariant (p) p.N > 0
func take(p Pos) i64 { return p.N }
func f(m Map[str, Pos]) i64 {
    if map_has(m, "k") {
        return take(map_get(m, "k"))
    }
    return 0
}
func main() i64 {
    var m Map[str, Pos] = make(Map[str, Pos])
    map_set(mut m, "k", Pos{N: 5, R: Result[i64, str].Ok(1)})
    vs := maps.Values[str, Pos](m)
    assert(len(vs) == 1 && vs[0].N == 5, "maps.Values")
    print_i64(f(m))
    return 0
}
`
	dir1 := writeTree(t, map[string]string{"main.ao": f1Src})
	out, errOut, code := runAionc(t, dir1, "run", "main.ao")
	if code != 0 || strings.TrimSpace(out) != "5" {
		t.Fatalf("F1 ruled map_get failed (exit=%d): stdout=%q stderr=%q", code, out, errOut)
	}
	// F4: built-in prover does not emit an unproven struct_invariant for !hasZero map_get.
	certPath := filepath.Join(dir1, "f1.cert.json")
	if _, errOut, code := runAionc(t, dir1, "check", "--emit-cert", certPath, "main.ao"); code != 0 {
		t.Fatalf("F4 check --emit-cert failed: %s", errOut)
	}
	certBytes, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(certBytes), `"status": "unknown"`) || strings.Contains(string(certBytes), `"status": "partial"`) {
		t.Fatalf("F4 unexpected unproven obligation in cert:\n%s", string(certBytes))
	}

	// F2: extern "C" multi-return with mut struct holding enum + subsequent extern call.
	dir2 := t.TempDir()
	cSrc := `#include <stdint.h>
typedef struct { int32_t tag; union { int64_t _dummy; int64_t v_Some; } u; } Opt;
typedef struct { Opt v_C; } S;
typedef struct { int64_t r0; int64_t r1; } Pair;
Pair two(S* s) { (void)s; Pair p = {1, 2}; return p; }
int64_t one(void) { return 3; }
typedef struct { int32_t tag; union { int64_t _dummy; int64_t v_Ok; int64_t v_Err; } u; } BadRes;
typedef struct { BadRes r0; int64_t r1; } BadPair;
BadPair bad_two(void) { BadPair p = {{7, {0}}, 1}; return p; }
`
	okSrc := `package main
type S struct { C Option[i64] }
extern "C" func two(mut s S) (i64, i64)
extern "C" func one() i64
func a() i64 {
    var s S = S{}
    x, y := two(mut s)
    return x + y
}
func b() i64 { return one() }
func main() i64 {
    print_i64(a() + b())
    return 0
}
`
	if err := os.WriteFile(filepath.Join(dir2, "multi.c"), []byte(cSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, "ok.ao"), []byte(okSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := runAionc(t, dir2, "run", "--c-src", "multi.c", "ok.ao"); code != 0 || strings.TrimSpace(out) != "6" {
		t.Fatalf("F2 multi-return extern C failed (exit=%d): stdout=%q stderr=%q", code, out, errOut)
	}
	badSrc := `package main
enum R { Ok(i64), Err(i64) }
extern "C" func bad_two() (R, i64)
func main() i64 {
    r, n := bad_two()
    _ = r
    return n
}
`
	if err := os.WriteFile(filepath.Join(dir2, "bad.ao"), []byte(badSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := runAionc(t, dir2, "run", "--c-src", "multi.c", "bad.ao"); code == 0 || !strings.Contains(errOut, "invalid enum tag") {
		t.Fatalf("F2 multi-return invalid tag should trap, got exit=%d stdout=%q stderr=%q", code, out, errOut)
	}
	// R2 F1: multi-return extern C must check struct invariants on returned structs and nested enums.
	cRuleSrc := `#include <stdint.h>
typedef struct { int64_t v_N; } Pos;
typedef struct { Pos r0; int64_t r1; } PosPair;
PosPair two_pos(void) { PosPair p = {{-100000}, 0}; return p; }
typedef struct { int32_t tag; union { int64_t _dummy; Pos v_Ok; int64_t v_Err; } u; } PosRes;
typedef struct { PosRes r0; int64_t r1; } PosResPair;
PosResPair two_pos_enum(void) { PosResPair p = {{0, {.v_Ok = {-5}}}, 0}; return p; }
`
	if err := os.WriteFile(filepath.Join(dir2, "rule_multi.c"), []byte(cRuleSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	ruleStructSrc := `package main
type Pos struct { N i64 } invariant (p) p.N >= 0
extern "C" func two_pos() (Pos, i64)
func f(xs []i64) i64 {
    p, n := two_pos()
    if len(xs) == 10 && p.N < 10 {
        return xs[p.N] + n
    }
    return 0
}
func main() i64 {
    print_i64(f(make([]i64, 10)))
    return 0
}
`
	if err := os.WriteFile(filepath.Join(dir2, "rule_struct.ao"), []byte(ruleStructSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{{}, {"--no-proof-opt"}} {
		args := append([]string{"run", "--c-src", "rule_multi.c"}, append(extra, "rule_struct.ao")...)
		if out, errOut, code := runAionc(t, dir2, args...); code == 0 || !strings.Contains(errOut, "struct invariant of Pos failed") {
			t.Fatalf("R2 F1 (%v) expected struct invariant failure, got exit=%d stdout=%q stderr=%q", extra, code, out, errOut)
		}
	}
	ruleEnumSrc := `package main
type Pos struct { N i64 } invariant (p) p.N >= 0
enum PosRes { Ok(Pos), Err(i64) }
extern "C" func two_pos_enum() (PosRes, i64)
func main() i64 {
    r, n := two_pos_enum()
    _ = r
    return n
}
`
	if err := os.WriteFile(filepath.Join(dir2, "rule_enum.ao"), []byte(ruleEnumSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := runAionc(t, dir2, "run", "--c-src", "rule_multi.c", "rule_enum.ao"); code == 0 || !strings.Contains(errOut, "struct invariant of Pos failed") {
		t.Fatalf("R2 F1 enum expected struct invariant failure, got exit=%d stdout=%q stderr=%q", code, out, errOut)
	}
}

func TestEnumZeroSafetyViperOptMapRuledGuard(t *testing.T) {
	if !hasLiveNativeSilicon(t) {
		t.Skip("no live Viper")
	}
	// F3 / R2 F4: --viper-opt must keep bounds check under unchecked Map[str, Ruled] assumption (bounds=0/1),
	// while the twin unruled program with explicit p.N >= 0 elides the bounds check (bounds=1/1).
	ruledSrc := `package main
type Pos struct { N i64 } invariant (p) p.N > 0
func f(m Map[str, Pos], xs []i64) i64 {
    if map_has(m, "k") && len(xs) == 10 {
        p := map_get(m, "k")
        if p.N < 10 {
            return xs[p.N]
        }
    }
    return 0
}
func main() i64 {
    m := make(Map[str, Pos])
    xs := make([]i64, 10)
    return f(m, xs)
}
`
	dir1 := writeTree(t, map[string]string{"main.ao": ruledSrc})
	out1, err1, code1 := runAionc(t, dir1, "build", "--viper-opt", "--report-elided", "-o", "bin_f3_ruled", "main.ao")
	if code1 != 0 {
		t.Fatalf("F3 ruled build --viper-opt failed: stdout=%q stderr=%q", out1, err1)
	}
	if !strings.Contains(out1+err1, "bounds=0/1") {
		t.Fatalf("F3 expected bounds=0/1 for Map[str, Pos], got:\nstdout=%s\nstderr=%s", out1, err1)
	}

	twinSrc := `package main
type Pos struct { N i64 }
func f(m Map[str, Pos], xs []i64) i64 {
    var m2 Map[str, Pos] = m
    map_set(mut m2, "k", Pos{N: 3})
    if len(xs) == 10 {
        p := map_get(m2, "k")
        return xs[p.N]
    }
    return 0
}
func main() i64 {
    m := make(Map[str, Pos])
    xs := make([]i64, 10)
    return f(m, xs)
}
`
	dir2 := writeTree(t, map[string]string{"main.ao": twinSrc})
	out2p, err2p, code2p := runAionc(t, dir2, "build", "--report-elided", "-o", "bin_f3_twin_plain", "main.ao")
	if code2p != 0 || !strings.Contains(out2p+err2p, "bounds=0/1") {
		t.Fatalf("F3 twin plain build expected bounds=0/1, got exit=%d stdout=%q stderr=%q", code2p, out2p, err2p)
	}
	out2, err2, code2 := runAionc(t, dir2, "build", "--viper-opt", "--report-elided", "-o", "bin_f3_twin", "main.ao")
	if code2 != 0 {
		t.Fatalf("F3 twin build --viper-opt failed: stdout=%q stderr=%q", out2, err2)
	}
	if !strings.Contains(out2+err2, "bounds=1/1") {
		t.Fatalf("F3 twin expected bounds=1/1 via --viper-opt, got:\nstdout=%s\nstderr=%s", out2, err2)
	}
}
