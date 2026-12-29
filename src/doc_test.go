package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAioncDocGoldenStdHTTPAndCap(t *testing.T) {
	// 1. std/cap (Markdown + Text): verify Send interfaces, contracts, types, and determinism.
	capMd1, errOut, code := runAionc(t, ".", "doc", "--format=md", "std/cap")
	if code != 0 {
		t.Fatalf("aionc doc --format=md std/cap failed (code=%d): %s", code, errOut)
	}
	capMd2, _, code2 := runAionc(t, ".", "doc", "--format=md", "std/cap")
	if code2 != 0 || capMd1 != capMd2 {
		t.Fatalf("aionc doc --format=md std/cap is non-deterministic")
	}
	for _, want := range []string{
		"# Package `cap`",
		`import "std/cap"`,
		"### `type ClockCap` (`Send`)",
		"ensures result >= 0",
		"requires ms >= 0",
		"### `type FSCap` (`Send`)",
	} {
		if !strings.Contains(capMd1, want) {
			t.Fatalf("std/cap markdown doc missing %q:\n%s", want, capMd1)
		}
	}

	capTxt, errOut, code := runAionc(t, ".", "doc", "--format=text", "std/cap")
	if code != 0 {
		t.Fatalf("aionc doc --format=text std/cap failed (code=%d): %s", code, errOut)
	}
	for _, want := range []string{
		`package cap // import "std/cap"`,
		"INTERFACES",
		"type ClockCap interface",
	} {
		if !strings.Contains(capTxt, want) {
			t.Fatalf("std/cap text doc missing %q:\n%s", want, capTxt)
		}
	}

	// 2. std/http (Markdown + Text): verify exported types, constants, doc comments, and functions.
	httpMd, errOut, code := runAionc(t, ".", "doc", "--format=md", "std/http")
	if code != 0 {
		t.Fatalf("aionc doc --format=md std/http failed (code=%d): %s", code, errOut)
	}
	for _, want := range []string{
		"# Package `http`",
		`import "std/http"`,
		"## Constants",
		"## Types",
		"### `type Request`",
		"### `type Response`",
		"## Functions",
	} {
		if !strings.Contains(httpMd, want) {
			t.Fatalf("std/http markdown doc missing %q:\n%s", want, httpMd)
		}
	}

	httpTxt, errOut, code := runAionc(t, ".", "doc", "--format=text", "std/http")
	if code != 0 {
		t.Fatalf("aionc doc --format=text std/http failed (code=%d): %s", code, errOut)
	}
	if !strings.Contains(httpTxt, `package http // import "std/http"`) || !strings.Contains(httpTxt, "type Request struct") {
		t.Fatalf("std/http text doc missing expected sections:\n%s", httpTxt)
	}
}

func TestAioncDocCustomPackageGolden(t *testing.T) {
	dir := t.TempDir()
	src := `// Package vault provides a tiny verified balance container.
package vault

// MAX_BALANCE caps deposits.
const MAX_BALANCE i64 = 1000000

// Meter is a Send interface for metrics.
type Meter interface {
    @pure Count() i64 nopanic
}

// Account holds a non-negative balance.
type Account struct {
    Balance i64
    @secret Pin i64
} invariant (a) a.Balance >= 0

// Deposit adds amount to Balance safely.
@pure func Deposit(a Account, amount i64) Account
    requires amount >= 0 && a.Balance + amount <= MAX_BALANCE
    ensures result.Balance == a.Balance + amount
    nopanic
{
    return Account{Balance: a.Balance + amount, Pin: a.Pin}
}

func internal_helper(x i64) i64 { return x }
`
	fp := filepath.Join(dir, "vault.ao")
	if err := os.WriteFile(fp, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	gotMd, errOut, code := runAionc(t, dir, "doc", "--format=md", fp)
	if code != 0 {
		t.Fatalf("aionc doc --format=md failed (code=%d): %s", code, errOut)
	}
	wantMd := strings.Join([]string{
		"# Package `vault`",
		"",
		"Package vault provides a tiny verified balance container.",
		"",
		"## Constants",
		"",
		"```aion",
		"const MAX_BALANCE i64 = 1000000",
		"```",
		"",
		"MAX_BALANCE caps deposits.",
		"",
		"## Interfaces",
		"",
		"### `type Meter`",
		"",
		"Meter is a Send interface for metrics.",
		"",
		"```aion",
		"type Meter interface {",
		"    @pure Count() i64 nopanic",
		"}",
		"```",
		"",
		"## Types",
		"",
		"### `type Account`",
		"",
		"Account holds a non-negative balance.",
		"",
		"```aion",
		"type Account struct {",
		"    Balance i64",
		"    @secret Pin i64",
		"} invariant (a) a.Balance >= 0",
		"```",
		"",
		"## Functions",
		"",
		"### `Deposit`",
		"",
		"```aion",
		"@pure func Deposit(a Account, amount i64) Account",
		"    requires amount >= 0 && a.Balance + amount <= MAX_BALANCE",
		"    ensures result.Balance == a.Balance + amount",
		"    nopanic",
		"```",
		"",
		"Deposit adds amount to Balance safely.",
		"",
		"",
	}, "\n")
	if gotMd != wantMd {
		t.Fatalf("markdown golden mismatch:\n--- GOT ---\n%s\n--- WANT ---\n%s", gotMd, wantMd)
	}
	if strings.Contains(gotMd, "internal_helper") {
		t.Fatalf("private helper should be hidden without --all")
	}

	gotAll, errOut, code := runAionc(t, dir, "doc", "--all", "--format=text", fp)
	if code != 0 {
		t.Fatalf("aionc doc --all failed (code=%d): %s", code, errOut)
	}
	if !strings.Contains(gotAll, "internal_helper") {
		t.Fatalf("--all should include private helper:\n%s", gotAll)
	}
}

func TestAioncDocMethodsEnumsMultiFileAndLookalikeStdlib(t *testing.T) {
	// Put package inside a lookalike `/stdlib/fake/` path to ensure it is NOT labeled `import "std/..."`.
	dir := filepath.Join(t.TempDir(), "stdlib", "fake")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	fileA := `// Package fake exercises methods, enums, stacked attributes, and multi-file sorting.
package fake

// Kind classifies items.
enum Kind {
    Empty
    Num(i64)
}

// IsEmpty reports whether Kind is Empty.
func (k Kind) IsEmpty() bool {
    match k {
        Kind.Empty => { return true }
        Kind.Num(_) => { return false }
    }
    return false
}

// Box wraps an integer.
type Box struct {
    Val i64
}
`
	fileB := `package fake

// Get returns the boxed value.
@pure
func (b Box) Get() i64 {
    return b.Val
}

// Alpha sorts before Zeta across files.
func Alpha() i64 { return 1 }

// Zeta sorts after Alpha across files.
func Zeta() i64 { return 2 }
`
	pA := filepath.Join(dir, "a.ao")
	pB := filepath.Join(dir, "b.ao")
	if err := os.WriteFile(pA, []byte(fileA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pB, []byte(fileB), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Directory doc: deterministic sort, struct+enum methods attached, NO fake `std/` import label
	gotDir, errOut, code := runAionc(t, dir, "doc", "--format=text", dir)
	if code != 0 {
		t.Fatalf("doc dir failed: code=%d err=%s", code, errOut)
	}
	if strings.Contains(gotDir, `import "std/`) {
		t.Fatalf("lookalike /stdlib/fake must not get std/ import label:\n%s", gotDir)
	}
	for _, want := range []string{
		"ENUMS", "type Kind enum", "func (k Kind) IsEmpty() bool",
		"TYPES", "type Box struct", "func (b Box) Get() i64", "Get returns the boxed value.",
	} {
		if !strings.Contains(gotDir, want) {
			t.Fatalf("missing %q in dir doc output:\n%s", want, gotDir)
		}
	}
	if strings.Index(gotDir, "func Alpha()") > strings.Index(gotDir, "func Zeta()") {
		t.Fatalf("expected Alpha sorted before Zeta:\n%s", gotDir)
	}

	// 2. Single-file doc on b.ao where `Box` is in sibling a.ao: orphaned method `Box.Get` MUST NOT be dropped!
	gotSingle, errOut, code := runAionc(t, dir, "doc", "--format=text", pB)
	if code != 0 {
		t.Fatalf("doc single file failed: code=%d err=%s", code, errOut)
	}
	if !strings.Contains(gotSingle, "func (b Box) Get() i64") {
		t.Fatalf("orphaned method Box.Get was dropped in single-file doc:\n%s", gotSingle)
	}
}
