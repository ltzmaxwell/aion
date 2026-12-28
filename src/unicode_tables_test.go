package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode"
)

// runeKind is the letter that std/unicode keeps for r.
func runeKind(r rune) byte {
	switch {
	case unicode.IsUpper(r):
		return 'U'
	case unicode.IsLower(r):
		return 'L'
	case unicode.IsLetter(r):
		return 'O'
	case unicode.IsDigit(r):
		return 'D'
	case unicode.IsPunct(r):
		return 'P'
	case unicode.IsPrint(r):
		return 'G'
	}
	return '-'
}

// unicodeTables writes src/stdlib/unicode/tables.ao from Go's package unicode.
func unicodeTables() string {
	var kinds, cases strings.Builder
	n := 0
	put := func(r rune, k byte) { fmt.Fprintf(&kinds, "%05x%c", r, k); n++ }
	for r := rune(0); r <= unicode.MaxRune; {
		k, end := runeKind(r), r+1
		for end <= unicode.MaxRune && runeKind(end) == k {
			end++
		}
		if alt := r + 1; (k == 'U' || k == 'L') && end == alt {
			// one upper, one lower, and so on: A starts with an upper one, B with a lower one
			other := byte('U' + 'L' - k)
			for alt <= unicode.MaxRune && runeKind(alt) == []byte{k, other}[(alt-r)%2] {
				alt++
			}
			if alt-r > 2 {
				k, end = map[byte]byte{'U': 'A', 'L': 'B'}[k], alt
			}
		}
		if r <= 0xfffff {
			put(r, k)
		}
		r = end
	}
	for _, c := range unicode.CaseRanges {
		up, low := c.Delta[unicode.UpperCase], c.Delta[unicode.LowerCase]
		if up > unicode.MaxRune { // one upper, one lower, and so on
			up, low = 0xfffff-0x80000, 0
		}
		fmt.Fprintf(&cases, "%05x%05x%05x%05x", c.Lo, c.Hi, up+0x80000, low+0x80000)
	}
	return fmt.Sprintf(`package unicode

// Written by TestUnicodeTables from Go's package unicode, Unicode %s; do not edit.

const (
    // where a run of runes starts, and its kind: U upper, L lower, A and B both in turn, O other letter,
    // D digit, P punctuation, G other visible, - the rest
    KINDS = "%s"
    KIND_COUNT = %d
    // first, last, and what to add for upper and for lower case, plus 0x80000; fffff: both in turn
    CASES = "%s"
    CASE_COUNT = %d
)
`, unicode.Version, kinds.String(), n, cases.String(), len(unicode.CaseRanges))
}

// TestUnicodeTables checks that the tables are Go's; AION_UNICODE_WRITE=1 writes them.
func TestUnicodeTables(t *testing.T) {
	const file = "stdlib/unicode/tables.ao"
	if os.Getenv("AION_UNICODE_WRITE") != "" {
		if err := os.WriteFile(file, []byte(unicodeTables()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if unicode.Version != "15.0.0" {
		t.Skipf("this Go has Unicode %s", unicode.Version)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != unicodeTables() {
		t.Fatalf("%s is not what Go says; run with AION_UNICODE_WRITE=1 (%v)", file, err)
	}
}

// TestUnicodeAsGo asks std/unicode about every rune.
func TestUnicodeAsGo(t *testing.T) {
	dir := t.TempDir()
	src := `package main
import "std/unicode"
func mark(b bool, n i64) i64 {
    if b { return n }
    return 0
}
func main() i64 {
    var kind i64 = -1
    var up i64 = 0
    var low i64 = 0
    var r i64 = 0
    for r <= 0x110000 {
        k := mark(unicode.IsUpper(r), 1) + mark(unicode.IsLower(r), 2) + mark(unicode.IsLetter(r), 4) + mark(unicode.IsDigit(r), 8) +
            mark(unicode.IsPunct(r), 16) + mark(unicode.IsPrint(r), 32) + mark(unicode.IsSpace(r), 64) + mark(unicode.IsControl(r), 128)
        u := unicode.ToUpperRune(r) - r
        l := unicode.ToLowerRune(r) - r
        if k != kind || u != up || l != low {
            print_str(i64_to_str(r) + " " + i64_to_str(k) + " " + i64_to_str(u) + " " + i64_to_str(l) + "\n")
            kind = k
            up = u
            low = l
        }
        r++
    }
    return 0
}
`
	if err := os.WriteFile(dir+"/p.ao", []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errs, code := runAionc(t, dir, "run", "p.ao")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if unicode.Version != "15.0.0" {
		t.Skipf("this Go has Unicode %s", unicode.Version)
	}
	var want strings.Builder
	kind, up, low := -1, rune(0), rune(0)
	for r := rune(0); r <= 0x110000; r++ {
		k := 0
		for i, is := range []bool{unicode.IsUpper(r), unicode.IsLower(r), unicode.IsLetter(r), unicode.IsDigit(r),
			unicode.IsPunct(r), unicode.IsPrint(r), unicode.IsSpace(r), unicode.IsControl(r)} {
			if is {
				k |= 1 << i
			}
		}
		if u, l := unicode.ToUpper(r)-r, unicode.ToLower(r)-r; k != kind || u != up || l != low {
			fmt.Fprintln(&want, r, k, u, l)
			kind, up, low = k, u, l
		}
	}
	if out != want.String() {
		g, w := strings.Split(out, "\n"), strings.Split(want.String(), "\n")
		for i := range w {
			if i >= len(g) || g[i] != w[i] {
				t.Fatalf("line %d (rune, kinds, to upper, to lower): got %v, want %v", i, g[i:min(i+3, len(g))], w[i:min(i+3, len(w))])
			}
		}
	}
}
