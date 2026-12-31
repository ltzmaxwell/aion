package checker

import (
	"strings"
	"testing"

	"aionc/internal/ir"
	"aionc/internal/syntax"
)

func parseIR(t *testing.T, src string) *ir.File {
	t.Helper()
	af, d := syntax.ParseFile("test.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %s: %s", d.ErrorCode, d.Message)
	}
	return &ir.File{File: *af}
}

func TestCheckerPositiveAndMeaningLower(t *testing.T) {
	f := parseIR(t, `package main

func add(a i64, b i64) i64
	requires a >= 0 && b >= 0
	ensures result >= a
{
	return a + b
}

func main() i64 {
	return add(20, 22)
}
`)
	if d := LowerUnit(f); d != nil {
		t.Fatalf("LowerUnit failed: %s: %s", d.ErrorCode, d.Message)
	}
	if d := CheckAndLower(f); d != nil {
		t.Fatalf("CheckAndLower failed: %s: %s", d.ErrorCode, d.Message)
	}
	if f.Meaning == nil || len(f.Meaning.Fns) != 2 {
		t.Fatalf("expected lowered Meaning for 2 functions, got %+v", f.Meaning)
	}
}

func TestCheckerRejectsTypeBorrowAndCapForge(t *testing.T) {
	// Type mismatch
	fType := parseIR(t, `package main
func main() i64 {
	var x i64 = "bad"
	return x
}
`)
	if d := CheckFile(fType); d == nil || d.ErrorCode != "E200_TYPE_ERROR" {
		t.Fatalf("expected E200_TYPE_ERROR, got %+v", d)
	}

	// Mut alias violation
	fAlias := parseIR(t, `package main
func swap(mut a i64, mut b i64) i64 {
	a = b
	return a
}
func main() i64 {
	var x i64 = 1
	return swap(mut x, mut x)
}
`)
	if d := CheckFile(fAlias); d == nil || d.ErrorCode != "E102_MUT_ALIAS" {
		t.Fatalf("expected E102_MUT_ALIAS diagnostic, got %+v", d)
	}

	// StrictCaps ambient print rejection
	fCap := parseIR(t, `package main
func main() i64 {
	print_str("hi")
	return 0
}
`)
	if d := CheckFileEx(fCap, true); d == nil || d.ErrorCode != "E107_CAPABILITY_MISSING" {
		t.Fatalf("expected E107_CAPABILITY_MISSING under strictCaps, got %+v", d)
	}
}

func TestCheckerSqliteFailClosedWithoutHost(t *testing.T) {
	// Even if fn.File looks like stdlib/sqlite, with no Host registered it fails closed.
	SetHost(Host{})
	defer SetHost(Host{})
	mkFile := func() *ir.File {
		f := parseIR(t, `package main
func main() i64 {
	return sqlite_open_mem()
}
`)
		f.Path = "/fake/stdlib/sqlite/db.ao"
		for _, fn := range f.Funcs {
			fn.File = f.Path
		}
		return f
	}
	if d := CheckFile(mkFile()); d == nil || !strings.Contains(d.Message, "std/sqlite") {
		t.Fatalf("expected std/sqlite restriction error when Host is unset, got %+v", d)
	}
	SetHost(Host{
		CanonicalStdlibRel: func(p string) (string, bool) {
			if p == "/fake/stdlib/sqlite/db.ao" {
				return "sqlite/db.ao", true
			}
			return "", false
		},
	})
	if d := CheckFile(mkFile()); d != nil {
		t.Fatalf("expected std/sqlite call accepted when Host resolves sqlite/db.ao, got %+v", d)
	}
}
