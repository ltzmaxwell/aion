package main

import (
	"strings"
	"testing"
)

const refLeakPrelude = `type Node struct {
    x i64
}

func same(m Map[str, i64]) Map[str, i64] {
    return m
}

func samexs(xs []i64) []i64 {
    return xs
}

func sameid(m IdMap) IdMap {
    return m
}

`

// expectE200 asserts each body (inside main) fails the checker with E200 mentioning msg.
func expectE200(t *testing.T, cases map[string]string, msg string) {
	t.Helper()
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			src := refLeakPrelude + "func main() i64 {\n" + body + "\n    return 0\n}\n"
			f, pd := parseFile(name+".ao", src)
			if pd != nil {
				t.Fatalf("parseFile: %+v", pd)
			}
			cd := checkFileEx(f, false)
			if cd == nil || cd.ErrorCode != "E200_TYPE_ERROR" || !strings.Contains(cd.Message, msg) {
				t.Fatalf("expected E200_TYPE_ERROR mentioning %q, got %+v", msg, cd)
			}
		})
	}
}

// A Ref's address must not become a number, string or container key.
func TestNoRefAddrLeakConversions(t *testing.T) {
	a := "    a := new(Node{x: 5})\n"
	expectE200(t, map[string]string{
		"i64_cast":    a + "    var k i64 = i64(a)",
		"u64_cast":    a + "    var k u64 = u64(a)",
		"i32_cast":    a + "    var k i32 = i32(a)",
		"f64_cast":    a + "    var k f64 = f64(a)",
		"i64_to_str":  a + "    var s str = i64_to_str(a)",
		"wrap_add":    a + "    var k i64 = wrap_add(a, 0)",
		"push_i64":    a + "    var xs []i64 = make([]i64, 0)\n    push(mut xs, a)",
		"map_key_i64": a + "    var m Map[i64, i64] = make(Map[i64, i64])\n    map_set(mut m, a, 1)",
		"map_val_i64": a + "    var m Map[str, i64] = make(Map[str, i64])\n    map_set(mut m, \"k\", a)",
	}, "cannot pass Ref[T] to")
}

// Ordering, arithmetic and non-Ref equality on a Ref are refused.
func TestNoRefAddrLeakOperators(t *testing.T) {
	ab := "    a := new(Node{x: 5})\n    b := new(Node{x: 6})\n"
	expectE200(t, map[string]string{
		"lt":       ab + "    var t bool = a < b",
		"ge_nil":   ab + "    var t bool = a >= nil",
		"add":      ab + "    var k i64 = i64(a + 8)",
		"concat":   ab + "    var s str = \"x\" + a",
		"neg":      ab + "    var t i64 = -a",
		"eq_int":   ab + "    var t bool = a == 3",
		"ordering": ab + "    if a > b {\n        return 1\n    }",
	}, "Ref[T] heap address differs per run")
}

// Identity equality, nil tests and Ref-typed container slots still work.
func TestNoRefAddrLeakAllowed(t *testing.T) {
	src := refLeakPrelude + `func main(os OS) i64 {
    var io IO = os.io()
    a := new(Node{x: 5})
    b := new(Node{x: 5})
    var n Ref[Node] = nil
    var rs []Ref[Node] = make([]Ref[Node], 0)
    push(mut rs, a)
    rs2 := append(rs, b)
    var mr Map[str, Ref[Node]] = make(Map[str, Ref[Node]])
    map_set(mut mr, "k", b)
    if a != b && a == rs2[0] && n == nil && nil != a && !is_nil(map_get(mr, "k")) {
        io.println("ok")
    }
    return 0
}
`
	out, rc := buildAndRunA2(t, "ref_allowed", src)
	if rc != 0 || !strings.Contains(out, "ok") {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
}

// Mutating builtins need a place: a call result may share the caller's buffer.
func TestMutCallResultRefused(t *testing.T) {
	m := "    var m Map[str, i64] = make(Map[str, i64])\n"
	expectE200(t, map[string]string{
		"map_set_mut":   m + "    map_set(mut same(m), \"a\", 9)",
		"map_set_plain": m + "    map_set(same(m), \"a\", 9)",
		"map_del_mut":   m + "    map_del(mut same(m), \"a\")",
		"push_mut":      "    var xs []i64 = make([]i64, 0)\n    push(mut samexs(xs), 1)",
	}, "not a temporary value")
	expectE200(t, map[string]string{
		"idmap_put": "    var m IdMap = idmap_new()\n    idmap_put(mut sameid(m), new(Node{x: 1}), 1)",
	}, "not a temporary value")
}

// A user function's mut parameter fed a call result writes to a copy only.
func TestMutCallResultUserFnCopies(t *testing.T) {
	src := refLeakPrelude + `func put(mut m Map[str, i64]) i64 {
    map_set(mut m, "a", 77)
    return 0
}

func setx(mut xs []i64) i64 {
    xs[0] = 55
    return 0
}

func main(os OS) i64 {
    var io IO = os.io()
    var m Map[str, i64] = make(Map[str, i64])
    map_set(mut m, "a", 1)
    put(mut same(m))
    var xs []i64 = make([]i64, 1)
    setx(mut samexs(xs))
    io.println("m " + i64_to_str(map_get(m, "a")) + " xs " + i64_to_str(xs[0]))
    return 0
}
`
	out, rc := buildAndRunA2(t, "mut_call_user", src)
	if rc != 0 || !strings.Contains(out, "m 1 xs 0") {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
}
