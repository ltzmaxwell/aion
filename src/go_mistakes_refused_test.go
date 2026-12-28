package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What Go refuses and aion once let through. eval/rules has the plain cases; these are the edges.
func TestGoMistakesAreRefused(t *testing.T) {
	for _, tc := range []struct{ name, decls, body, want string }{
		{"map_has_is_a_condition", "", `m := make(Map[str, i64]) if map_has(m, "a") || !map_has(m, "b") { print_i64(1) }`, ""},
		{"map_has_is_no_number", "", `m := make(Map[str, i64]) if map_has(m, "a") == 1 { print_i64(1) }`, "operator == does not apply to bool and i64"},
		{"bool_in_struct_field", "type P struct { n i64 }", `p := P{n: true} print_i64(p.n)`, "cannot assign bool to i64"},
		{"bool_argument", "func f(n i64) i64 { return n }", `print_i64(f(1 == 1))`, "cannot assign bool to i64"},
		{"number_implies", "", `assert(1 ==> true)`, "operator ==> does not apply"},
		{"constant_condition", "const DEBUG = 1", `if DEBUG { print_i64(1) }`, "must be a bool"},
		{"typed_bool_constant", "const DEBUG = true", `if DEBUG { print_i64(1) }`, ""},

		{"case_from_constants", "const A = 1\nconst B = 2", `switch len("a") { case A: case B - 1: }`, "duplicate case 1"},
		{"case_from_calls", "func f() i64 { return 1 }", `switch 1 { case f(): case f(): }`, ""},
		{"case_without_value", "", `x := len("a") switch { case x > 0: case x > 0: }`, ""},
		{"case_in_nested_switch", "", `switch 1 { case 1: switch 1 { case 1: } }`, ""},

		{"value_of_map", "", `m := make(Map[str, i64]) map_get(m, "a")`, "nothing uses this value"},
		{"value_of_string", "", `bytes_to_str([]u8{65})`, "nothing uses this value"},
		{"value_in_closure", "", `f := func() { 1 + 1 } f()`, "nothing uses this value"},
		{"value_in_defer", "", `defer 1`, "nothing uses this value"},
		{"call_named_like_a_builtin_method", "type P struct { n i64 }\nfunc (p P) len() i64 { return p.n }", `P{n: 1}.len()`, ""},
		{"map_del_alone", "", `var m = make(Map[str, i64]) map_del(mut m, "a")`, ""},

		{"unused_beside_used", "", `x := 1 if x > 0 { x := 2 } print_i64(x)`, "declared and not used: x"},
		{"unused_in_closure", "", `f := func() { x := 1 } f()`, "declared and not used: x"},
		{"unused_stored_after", "", `var s = "a" s = s + "b"`, ""},
		{"unused_blank", "", `var _ i64 = 1 _ := 2 for _ := range []i64{1} {}`, ""},
		{"unused_index_in_rule", "", `for i, x := range []i64{1} invariant i <= 1 { print_i64(x) }`, ""},
		{"unused_after_try", "func g() Option[i64] { x := Option[i64].Some(1)? return Option[i64].None }", ``, "declared and not used: x"},

		{"nil_and_ref", "type P struct { n i64 }", `r := new(P{n: 1}) assert(r != nil)`, ""},
		{"field_and_method", "type P struct { B i64 }\nfunc (p P) B() i64 { return 1 }", ``, "has the name of a field"},
		{"method_on_builtin", "func (n i64) Twice() i64 { return n * 2 }", ``, "belongs to the language"},
		{"method_on_slice", "func (xs []i64) First() i64 { return xs[0] }", ``, "belongs to the language"},
		{"blank_interface_method", "type I interface { _() }", ``, "a method cannot be named _"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			src := "package main\n" + tc.decls + "\nfunc main() i64 {\n" + tc.body + "\nreturn 0 }\n"
			path := filepath.Join(t.TempDir(), "p.ao")
			if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			u, d, err := loadUnit(path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if d == nil {
				d = checkFile(u.File)
			}
			switch {
			case d == nil && tc.want != "":
				t.Fatalf("accepted, want %q", tc.want)
			case d != nil && (tc.want == "" || !strings.Contains(d.Message, tc.want)):
				t.Fatalf("got %s %s, want %q", d.ErrorCode, d.Message, tc.want)
			}
		})
	}
}

// Both sends give a status, not a yes or no: -1 means a nil channel, and must never read as "sent".
func TestSendStatusIsNotABool(t *testing.T) {
	out, stderr, rc, _ := runAionCode(t, `package main
func main() i64 {
    ch := make(Chan[i64], 1)
    print_i64(chan_send(ch, 1)) print_i64(chan_try_send(ch, 2))
    _, ok := chan_try_recv(ch) assert(ok)
    print_i64(chan_try_send(ch, 3))
    chan_close(ch)
    var none Chan[i64] = nil
    print_i64(chan_send(none, 4)) print_i64(chan_try_send(none, 5))
    return 0
}
`)
	if rc != 0 || strings.TrimSpace(out) != "001-1-1" {
		t.Fatalf("exit %d %q %s", rc, out, stderr)
	}
}
