package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type modParityPositive struct {
	CSha256        string            `json:"c_sha256,omitempty"`
	GnoSha256      string            `json:"gno_sha256,omitempty"`
	ViperSha256    string            `json:"viper_sha256,omitempty"`
	Elisions       ProofElisionStats `json:"elisions"`
	MeaningElided  int               `json:"meaning_elided"`
	MeaningKept    int               `json:"meaning_kept"`
	ProvenCount    int               `json:"proven_count"`
	UnknownCount   int               `json:"unknown_count"`
	HiddenPromises int               `json:"hidden_promises"`
}

func countMeaningChecks(f *File) (elided, kept int) {
	if f == nil || f.Meaning == nil {
		return 0, 0
	}
	for _, fm := range f.Meaning.Fns {
		for _, chk := range fm.Checks {
			if chk == nil {
				continue
			}
			if chk.State == elisionProven {
				elided++
			} else if chk.State == elisionUnsafe {
				kept++
			}
		}
	}
	return elided, kept
}

type modParityNegative struct {
	ErrorCode     string `json:"error_code"`
	Line          int    `json:"line"`
	Col           int    `json:"col"`
	Message       string `json:"message"`
	SuggestedEdit string `json:"suggested_edit,omitempty"`
}

type modParityBaseline struct {
	BaselineCommit string                       `json:"baseline_commit"`
	Positive       map[string]modParityPositive `json:"positive"`
	Negative       map[string]modParityNegative `json:"negative"`
}

func sha256Hex(s string) string {
	// Normalize absolute repo paths so snapshots are portable across checkouts/worktrees/CI runners.
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func normalizeParityOutput(s, repoRoot string) string {
	s = strings.ReplaceAll(s, filepath.ToSlash(repoRoot), "<REPO>")
	s = strings.ReplaceAll(s, repoRoot, "<REPO>")
	return s
}

func runParityPositiveSnippet(t *testing.T, src string, wantGno bool) modParityPositive {
	t.Helper()
	f, pd := parseFile("parity.ao", src)
	if pd != nil {
		t.Fatalf("parseFile: %+v", pd)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkAndLowerEx(f, false); d != nil {
		t.Fatalf("checkAndLowerEx: %+v", d)
	}
	obs, pd2 := proveFile(f)
	if pd2 != nil {
		t.Fatalf("proveFile: %+v", pd2)
	}
	var out modParityPositive
	for _, ob := range obs {
		if ob.Status == "proven" {
			out.ProvenCount++
		} else {
			out.UnknownCount++
		}
	}
	out.HiddenPromises = len(f.HiddenPromises)
	out.MeaningElided, out.MeaningKept = countMeaningChecks(f)
	cSrc, err := genC(f)
	if err != nil {
		t.Fatalf("genC: %v", err)
	}
	if f.Elisions != nil {
		out.Elisions = f.Elisions.Stats
	}
	out.CSha256 = sha256Hex(cSrc)

	vres, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true})
	if err != nil {
		t.Fatalf("emitViperWithSourceMap: %v", err)
	}
	out.ViperSha256 = sha256Hex(vres.Source)

	if wantGno {
		gnoSrc, err := emitGnoWithOptions(f, GnoEmitOptions{})
		if err != nil {
			t.Fatalf("emitGnoWithOptions: %v", err)
		}
		out.GnoSha256 = sha256Hex(gnoSrc)
	}
	return out
}

func runParityPositivePath(t *testing.T, repoRoot, relPath string, wantC bool) modParityPositive {
	t.Helper()
	u, d, err := loadUnit(filepath.Join(repoRoot, relPath), nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit(%s): diag=%+v err=%v", relPath, d, err)
	}
	if d := checkAndLowerEx(u.File, hasOSMain(u.File)); d != nil {
		t.Fatalf("checkAndLowerEx(%s): %+v", relPath, d)
	}
	obs, pd := proveFile(u.File)
	if pd != nil {
		t.Fatalf("proveFile(%s): %+v", relPath, pd)
	}
	var out modParityPositive
	for _, ob := range obs {
		if ob.Status == "proven" {
			out.ProvenCount++
		} else {
			out.UnknownCount++
		}
	}
	out.HiddenPromises = len(u.File.HiddenPromises)
	out.MeaningElided, out.MeaningKept = countMeaningChecks(u.File)
	if wantC {
		cSrc, err := genC(u.File)
		if err != nil {
			t.Fatalf("genC(%s): %v", relPath, err)
		}
		if u.File.Elisions != nil {
			out.Elisions = u.File.Elisions.Stats
		}
		out.CSha256 = sha256Hex(normalizeParityOutput(cSrc, repoRoot))
	} else if u.File.Elisions != nil {
		out.Elisions = u.File.Elisions.Stats
	}

	vres, err := emitViperWithSourceMap(u.File, ViperEmitOptions{CheckOverflow: true})
	if err != nil {
		t.Fatalf("emitViperWithSourceMap(%s): %v", relPath, err)
	}
	out.ViperSha256 = sha256Hex(normalizeParityOutput(vres.Source, repoRoot))
	return out
}

func diagToParityNeg(d *Diagnostic) modParityNegative {
	dn := d.WithSourceNames()
	return modParityNegative{
		ErrorCode:     dn.ErrorCode,
		Line:          dn.Span.Line,
		Col:           dn.Span.Col,
		Message:       messageText(dn.Message),
		SuggestedEdit: messageText(dn.SuggestedEdit),
	}
}

func runParityNegativeSnippet(t *testing.T, src string, strictCaps bool) modParityNegative {
	t.Helper()
	f, pd := parseFile("neg.ao", src)
	if pd != nil {
		return diagToParityNeg(pd)
	}
	if d := lowerUnit(f); d != nil {
		return diagToParityNeg(d)
	}
	if d := checkAndLowerEx(f, strictCaps); d != nil {
		return diagToParityNeg(d)
	}
	if _, d := proveFile(f); d != nil {
		return diagToParityNeg(d)
	}
	t.Fatalf("expected negative program to be rejected, but it succeeded")
	return modParityNegative{}
}

// TestModularizationParityGate enforces byte-identical C, Gno, and Viper emission,
// exact Tier-1 proof/elision counts, and identical negative-program rejection
// across all Phase 6 compiler modularization PRs (baseline pinned at 32d18d76).
func TestModularizationParityGate(t *testing.T) {
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}

	const gnoCoreSrc = `package core

type Account struct {
    Balance i64
    Limit   i64
} invariant (a) a.Balance >= 0 && a.Limit >= 0

enum Status {
    Active(i64)
    Frozen
}

func clamp_add(a i64, b i64) i64
    requires a >= 0 && a <= 1000000
    requires b >= 0 && b <= 1000000
    ensures result == a + b
{
    return a + b
}

func sum_slice(xs []i64) i64
    requires len(xs) <= 1000
    requires forall i: i64 where i >= 0 && i < len(xs): xs[i] >= 0 && xs[i] <= 1000
    ensures result >= 0
{
    var acc i64 = 0
    var i i64 = 0
    for i < len(xs)
        invariant i >= 0 && i <= len(xs)
        invariant acc >= 0 && acc <= i * 1000
        decreases len(xs) - i
    {
        acc = acc + xs[i]
        i = i + 1
    }
    return acc
}

func describe(s Status) i64 {
    match s {
        Status.Active(v) => { return v }
        Status.Frozen => { return 0 }
    }
}

func main() i64 {
    var a Account = Account{Balance: 10, Limit: 100}
    var xs []i64 = []i64{1, 2, 3}
    return clamp_add(a.Balance, sum_slice(xs)) + describe(Status.Active(5))
}
`

	const rangeAndCapSrc = `package main

export "C" func add_checked(a i64, b i64) i64
    requires a >= 0 && a <= 1000
    requires b >= 0 && b <= 1000
    ensures result == a + b
{
    return a + b
}

func add_one(x i64) i64
    requires x >= 0 && x <= 1000
    ensures result == x + 1
{
    return x + 1
}

func sum_range(xs []i64) i64
    requires len(xs) <= 100
{
    var total i64 = 0
    for i, v := range xs {
        if v > 0 && v < 1000 && total < 1000000 {
            total = total + v + i
        }
    }
    return total
}

func main(os OS) i64 {
    io := os.io()
    var f func(i64) i64 = add_one
    var xs []i64 = []i64{1, 2, 3}
    res := sum_range(xs) + add_checked(4, 5) + f(1)
    io.println(i64_to_str(res))
    return 0
}
`

	got := modParityBaseline{
		BaselineCommit: "32d18d76",
		Positive: map[string]modParityPositive{
			"gno_c_viper_core": runParityPositiveSnippet(t, gnoCoreSrc, true),
			"range_cap_cabi":   runParityPositiveSnippet(t, rangeAndCapSrc, false),
			"ledger_core":      runParityPositivePath(t, repoRoot, "case-studies/verified-ledger-service/core", false),
			"loop_invariants":  runParityPositivePath(t, repoRoot, "examples/08_loop_invariants.ao", true),
		},
		Negative: map[string]modParityNegative{
			"type_mismatch": runParityNegativeSnippet(t, `package main
func f() i64 {
    var x i64 = "bad"
    return x
}
`, false),
			"mut_alias": runParityNegativeSnippet(t, `package main
func bump(mut a []i64, mut b []i64) {
    a[0] = 1
    b[0] = 2
}
func f() {
    var xs []i64 = []i64{1, 2}
    bump(mut xs, mut xs)
}
`, false),
			"cap_forge": runParityNegativeSnippet(t, `package main
func main(os OS) i64 {
    var d Dir = zero[Dir]()
    _ = d
    return 0
}
`, true),
			"generic_bound_refinement": runParityNegativeSnippet(t, `package main
type Checker interface {
    Check(x i64) i64
        requires x >= 0
        ensures result >= 0
}
type Strict struct {}
func (s Strict) Check(x i64) i64
    requires x >= 10
    ensures result >= 0
{
    return x
}
func run[T: Checker](v T, x i64) i64
    requires x >= 0
{
    return v.Check(x)
}
func main() i64 {
    return run[Strict](Strict{}, 20)
}
`, false),
			"prover_struct_rule_refusal": runParityNegativeSnippet(t, `package main
type Positive struct {
    V i64
} invariant (p) p.V > 0
func bad() Positive
    nopanic
{
    return Positive{V: 0}
}
`, false),
		},
	}

	baselinePath := filepath.Join("testdata", "mod_parity_baseline.json")
	if os.Getenv("UPDATE_MOD_PARITY") == "1" {
		if out, err := exec.Command("git", "rev-parse", "--short=8", "HEAD").Output(); err == nil {
			got.BaselineCommit = strings.TrimSpace(string(out))
		}
		raw, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(baselinePath, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	raw, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatalf("read %s: %v", baselinePath, err)
	}
	var want modParityBaseline
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("unmarshal %s: %v", baselinePath, err)
	}
	if !reflect.DeepEqual(got.Positive, want.Positive) {
		gb, _ := json.MarshalIndent(got.Positive, "", "  ")
		wb, _ := json.MarshalIndent(want.Positive, "", "  ")
		t.Fatalf("positive parity mismatch!\ngot:\n%s\nwant:\n%s", gb, wb)
	}
	if !reflect.DeepEqual(got.Negative, want.Negative) {
		gb, _ := json.MarshalIndent(got.Negative, "", "  ")
		wb, _ := json.MarshalIndent(want.Negative, "", "  ")
		t.Fatalf("negative parity mismatch!\ngot:\n%s\nwant:\n%s", gb, wb)
	}
}
