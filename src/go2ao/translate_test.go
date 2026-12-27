package go2ao

import (
	"errors"
	"strings"
	"testing"
)

func TestTranslate(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"loop with continue runs the last part first", `for i := 0; i < 3; i++ { if i == 1 { continue }; println(i) }`, `
    var i i64 = 0
    for (i < 3) {
        if (i == 1) {
            i = (i + 1)
            continue
        }
        print_str(i64_to_str(i) + "\n")
        i = (i + 1)
    }`},
		{"swap", `a, b := 1, 2; a, b = b, a`, `
    var go_t1 i64 = 1
    var go_t2 i64 = 2
    var a i64 = go_t1
    var b i64 = go_t2
    var go_t3 i64 = b
    var go_t4 i64 = a
    a = go_t3
    b = go_t4`},
		{"a name used twice", `x := 1; { x := x + 1; _ = x }; _ = x`, `
    var x i64 = 1
    var v_x1 i64 = (x + 1)
    _ = v_x1
    _ = x`},
		{"small integers and shifts", `var a uint8 = 1; var n uint = 3; a = a<<n | a &^ 1; _ = a`, `
    var a u8 = 1
    var n u64 = 3
    a = u8(u8(i64(a) << i64(n)) | u8(a & (255 - 1)))
    _ = a`},
		{"maps", `m := map[string]int{"a": 1}; m["b"]++; v, ok := m["c"]; _, _ = v, ok`, `
    var m Map[str, i64] = func() Map[str, i64] {
        var go_t1 = make(Map[str, i64])
        map_set(mut go_t1, "a", 1)
        return go_t1
    }()
    map_set(mut m, "b", (map_get(m, "b") + 1))
    var go_t2 str = "c"
    var go_t3 i64 = map_get(m, go_t2)
    var go_t4 bool = map_has(m, go_t2)
    var v i64 = go_t3
    var ok bool = go_t4
    var go_t5 i64 = v
    var go_t6 bool = ok
    _ = go_t5
    _ = go_t6`},
		{"a variable that Go lets nobody read", `func() (n int) { return 1 }()`, `
    func() i64 {
        var n i64 = 0
        _ = n
        return 1
    }()`},
	} {
		got, err := Translate("x.go", []byte("package main\nfunc main() {"+c.src+"}\n"))
		if want := "func main() {" + c.want + "\n}\n"; err != nil || got != want {
			t.Errorf("%s: %v\n got: %s\nwant: %s", c.name, err, got, want)
		}
	}
}

// What cannot be spelled is refused with its name, and never written in some other way.
func TestUnsupported(t *testing.T) {
	for src, want := range map[string]string{
		`x := 1; p := &x; _ = p`:                                   "pointer",
		`defer func() { recover() }()`:                             "built-in recover",
		`a := []int{1}; i := 0; i, a[i] = 1, 2; _ = a`:             "assignment whose targets depend on each other",
		`f := func() int { return 0 }; a := []int{1}; a[f()] += 1`: "assignment like += whose target has a call",
		`f := func(a []int) { a[0] = 1; a = nil }; f(nil)`:         "parameter that gets a new slice and new elements",
		`var c chan int; c <- 1`:                                   "channel",
		`s := "\x00"; _ = s`:                                       "string with a byte that has no escape",
	} {
		_, err := Translate("x.go", []byte("package main\nfunc main() {"+src+"}\n"))
		var no *Unsupported
		if !errors.As(err, &no) || no.Feature != want {
			t.Errorf("%s: got %v, want %q", src, err, want)
		}
	}
	if _, err := Translate("x.go", []byte("package main\nfunc main() { x }\n")); err == nil || !strings.Contains(err.Error(), "undefined") {
		t.Errorf("a file that Go refuses: %v", err)
	}
}
