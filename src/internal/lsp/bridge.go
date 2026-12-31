package lsp

import (
	"aionc/internal/ast"
	"aionc/internal/cert"
	"aionc/internal/diag"
	"fmt"
	"strings"
)

// ConstInfo holds the evaluated signature and default type name of a top-level
// constant declaration, produced by CompilerBridge.EvalConsts without exposing
// internal compiler constant-evaluator types.
type ConstInfo struct {
	Sig      string
	TypeName string // "i64", "f64", "str", "bool"
}

// ProveAssistResult holds the finished payload for `aion.viperAssistFn`.
type ProveAssistResult struct {
	VerifiedBefore   bool
	VerifiedAfter    bool
	LoopInvariants   any
	EnsuresSuggested any
	BaselineKillRate float64
	ImprovedKillRate float64
	PatchedSource    string
	UnifiedDiff      string
	ElapsedMS        int64
}

// CompilerBridge decouples internal/lsp from the compiler's typechecker, prover,
// Viper runner, capability table, constant evaluator, and import resolver.
// Every method exchanges finished values (diagnostics, summaries, evaluated consts,
// certificates) rather than leaking root compiler AST/checker state.
type CompilerBridge interface {
	// ResolveImportDir maps (baseDir, impPath) to a package directory on disk.
	ResolveImportDir(baseDir, impPath string) string

	// CapMethodReturn returns the return type of a capability method call if known.
	CapMethodReturn(capType, method string, sp diag.Span) (ast.TypeRef, bool)

	// EvalConsts evaluates a package's top-level const declarations in order,
	// returning a parallel slice where non-nil entries hold the formatted
	// signature and inferred default type name.
	EvalConsts(decls []*ast.ConstDecl) []*ConstInfo

	// CheckDoc runs cert-free semantic typechecking on doc within ws.
	// When wantHints is true and checking succeeds, hintsFn computes Tier-1
	// proof & check-elision summaries when called after diagnostics are published.
	CheckDoc(ws *LSPWorkspace, doc *LSPDoc, wantHints bool) (checkDiag *diag.Diagnostic, hintsFn func() map[string]LSPFnProofSummary)

	// VerifyDocViper runs cert-free checking followed by Viper verification on doc
	// (optionally restricted to fnName). ok is false if typechecking yielded nil.
	VerifyDocViper(ws *LSPWorkspace, doc *LSPDoc, fnName string) (checkDiag *diag.Diagnostic, info *cert.ViperInfo, viperDiag *diag.Diagnostic, ok bool)

	// RunProveAssist runs invariant synthesis / mutation-guided ensures strengthening.
	RunProveAssist(path, text, fnName string, mutateSuggest bool) (*ProveAssistResult, error)
}

// formatFnProofPill formats a compact honest single-line Tier-1 proof & elision label.
// Returns "" for trivial functions with no obligations and 0 elisions.
func formatFnProofPill(sum LSPFnProofSummary) string {
	var parts []string
	totalObs := sum.ProvenObs + sum.UnknownObs
	if totalObs > 0 {
		if sum.UnknownObs == 0 {
			parts = append(parts, fmt.Sprintf("✓ proven (Tier-1, %d/%d)", sum.ProvenObs, totalObs))
		} else {
			parts = append(parts, fmt.Sprintf("◐ Tier-1 %d/%d proven", sum.ProvenObs, totalObs))
		}
	}
	if sum.TotalElided > 0 {
		parts = append(parts, fmt.Sprintf("⚡ %d elided", sum.TotalElided))
	}
	if sum.Nopanic {
		parts = append(parts, "nopanic")
	}
	if sum.AlwaysEnds && sum.HasLoopOrRec {
		parts = append(parts, "always ends")
	}
	return strings.Join(parts, " · ")
}

// formatFnProofMarkdown formats a detailed hover section for Tier-1 proof & check-elision telemetry.
func formatFnProofMarkdown(sum LSPFnProofSummary) string {
	pill := formatFnProofPill(sum)
	if pill == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n**Verification (Tier-1):** ")
	b.WriteString(pill)
	if sum.TotalElided > 0 {
		var cats []string
		if sum.ElidedBounds > 0 {
			cats = append(cats, fmt.Sprintf("bounds=%d", sum.ElidedBounds))
		}
		if sum.ElidedOverflow > 0 {
			cats = append(cats, fmt.Sprintf("overflow=%d", sum.ElidedOverflow))
		}
		if sum.ElidedDivMod > 0 {
			cats = append(cats, fmt.Sprintf("divmod=%d", sum.ElidedDivMod))
		}
		if sum.ElidedInv > 0 {
			cats = append(cats, fmt.Sprintf("invariants=%d", sum.ElidedInv))
		}
		if sum.ElidedSimd > 0 {
			cats = append(cats, fmt.Sprintf("simd=%d", sum.ElidedSimd))
		}
		if sum.ElidedRules > 0 {
			cats = append(cats, fmt.Sprintf("struct_rules=%d", sum.ElidedRules))
		}
		if sum.ElidedPost > 0 {
			cats = append(cats, fmt.Sprintf("postcond=%d", sum.ElidedPost))
		}
		if len(cats) > 0 {
			b.WriteString("\n- Elided runtime checks: `" + strings.Join(cats, "`, `") + "`")
		}
	}
	return b.String()
}
