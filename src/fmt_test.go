package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFmtCanonicalRulesAndComments(t *testing.T) {
	in := `


package main

// Leading comment stays intact
type Vault struct {
balance i64
limit i64
}

func (v mut Vault) deposit(amt i64) i64
requires v.balance>=0&&amt>=0
ensures result==old(v.balance)+amt
{
v.balance=v.balance+amt // inline comment
var xs []u8=make([]u8,4)
var sub []u8=xs[1:3]
var neg i64=-1
if !false&&neg<0{
switch neg{
case -1:
v.balance++
default:
v.balance--
}
}
var fn_val func(i64) i64=func(a i64) i64{return a+1}
_ = sub
_ = fn_val(1)
return v.balance
}

`
	got, diag := formatAionSource("sample.ao", in)
	if diag != nil {
		t.Fatalf("formatAionSource failed: %+v", diag)
	}
	want := `package main

// Leading comment stays intact
type Vault struct {
    balance i64
    limit i64
}

func (v mut Vault) deposit(amt i64) i64
    requires v.balance >= 0 && amt >= 0
    ensures result == old(v.balance) + amt
{
    v.balance = v.balance + amt // inline comment
    var xs []u8 = make([]u8, 4)
    var sub []u8 = xs[1:3]
    var neg i64 = -1
    if !false && neg < 0 {
        switch neg {
        case -1:
            v.balance++
        default:
            v.balance--
        }
    }
    var fn_val func(i64) i64 = func(a i64) i64 { return a + 1 }
    _ = sub
    _ = fn_val(1)
    return v.balance
}
`
	if got != want {
		t.Fatalf("formatted mismatch:\n--- GOT ---\n%s\n--- WANT ---\n%s", got, want)
	}
	// Idempotence check
	got2, diag2 := formatAionSource("sample.ao", got)
	if diag2 != nil {
		t.Fatalf("second pass failed: %+v", diag2)
	}
	if got2 != got {
		t.Fatalf("formatter not idempotent:\n--- PASS1 ---\n%s\n--- PASS2 ---\n%s", got, got2)
	}
}

func TestFmtIdempotenceAcrossRepoCorpus(t *testing.T) {
	roots := []string{
		filepath.Join("..", "eval", "conformance"),
		filepath.Join("..", "examples"),
		filepath.Join("..", "src", "stdlib"),
	}
	files, err := collectFmtFiles(roots)
	if err != nil {
		t.Fatalf("collectFmtFiles: %v", err)
	}
	if len(files) < 100 {
		t.Fatalf("expected >= 100 .ao files across corpus, got %d", len(files))
	}
	checked := 0
	for _, p := range files {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		// Skip intentional parse-error negative tests (`s01_fail_*`)
		if _, pdiag := parseFile(p, string(raw)); pdiag != nil {
			continue
		}
		f1, d1 := formatAionSource(p, string(raw))
		if d1 != nil {
			t.Fatalf("pass 1 failed on %s: %+v", p, d1)
		}
		f2, d2 := formatAionSource(p, f1)
		if d2 != nil {
			t.Fatalf("pass 2 failed on %s: %+v", p, d2)
		}
		if f1 != f2 {
			t.Fatalf("formatter not idempotent on %s", p)
		}
		// Ensure all non-empty comment texts survive verbatim
		for _, line := range strings.Split(string(raw), "\n") {
			if idx := strings.Index(line, "//"); idx >= 0 {
				// Avoid false hits inside strings like "http://"
				prefix := line[:idx]
				if strings.Count(prefix, "\"")%2 == 0 {
					c := strings.TrimRight(line[idx:], " \t\r")
					if !strings.Contains(f1, c) {
						t.Fatalf("comment lost in %s: %q", p, c)
					}
				}
			}
		}
		checked++
	}
	t.Logf("verified lossless idempotent formatting across %d .ao files", checked)
}

// A comment ends at the line end, also with a stray carriage return in it: what follows stays comment.
func TestFmtCarriageReturnInComment(t *testing.T) {
	for _, src := range []string{
		"package main\nfunc main() i64 {\n    // off:\r return 7\n    return 0\n}\n",
		"package main\nfunc main() i64 {\n    //\r\"000 \n    return 0 // end \r\r\n}\r\n",
	} {
		one, d := formatAionSource("t.ao", src)
		if d != nil {
			t.Fatalf("%q: %+v", src, d)
		}
		two, _ := formatAionSource("t.ao", one)
		if one != two || strings.Contains(one, "\r") || strings.Count(one, "\n") != 5 {
			t.Errorf("%q gave %q, then %q", src, one, two)
		}
	}
}

func TestFmtCLICheckAndWrite(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "messy.ao")
	messy := "package main\nfunc main() i64 {\nvar x i64=1+2\nreturn x\n}\n"
	if err := os.WriteFile(f, []byte(messy), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc := runFmtCLI([]string{"--check", f}); rc == 0 {
		t.Fatalf("expected --check to return non-zero on unformatted file")
	}
	if rc := runFmtCLI([]string{"-w", f}); rc != 0 {
		t.Fatalf("expected -w to succeed, got %d", rc)
	}
	if rc := runFmtCLI([]string{"--check", f}); rc != 0 {
		t.Fatalf("expected --check to return 0 after -w")
	}
}

func TestFmtGenericEnumWithAndClosures(t *testing.T) {
	in := `package main

enum Maybe[T] {
    None
    Some(T)
}

func divmod(a i64, b i64) (i64, i64) {
    return a / b, a % b
}

func main(o OS) i64 {
    sp := o.spawn()
    var xs []i64 = make([]i64, 1)
    with mut x := xs[0] {
        x = 1
    }
    tid := sp.run(func() i64 {
        return 0
    })
    _ = sp.join(tid)
    return 0
}
`
	got, diag := formatAionSource("edge.ao", in)
	if diag != nil {
		t.Fatalf("format failed: %+v", diag)
	}
	if got != in {
		t.Fatalf("expected canonical input unchanged:\n--- GOT ---\n%s\n--- WANT ---\n%s", got, in)
	}
}
