package ir

import (
	"aionc/internal/ast"
	"encoding/json"
	"fmt"
	"slices"
)

// File is the compiler's shared semantic compilation unit, embedding the parsed
// ast.File and carrying lowered Meaning, type maps, proof obligations, elisions,
// sandbox policy, and per-invocation config across pipeline stages.
type File struct {
	ast.File
	Elisions         *ProofElisions
	Meaning          *Meaning // lowered shared meaning (check nodes, arith/cast/copy modes), filled by checkAndLower
	ExprTypes        map[Expr]TypeRef
	ResolvedCalls    map[*CallExpr]*FnDecl
	Nopanic          []NopanicResult // verdict on each `nopanic` clause, filled by proveFile
	UnprovenCalls    []UnprovenCall  // calls whose `requires` the built-in prover cannot read
	HiddenPromises   []HiddenPromise // those of function values and interfaces that nobody proved
	Ends             []FnEnd         // for each function, what keeps it from being shown to end
	Rules            *RulePlan       // built on first use, after the checks
	ValueUses        []ValueUse      // promises hidden where a function or struct becomes a value
	proved           []Obligation    // private: only written via MarkProved by approved prover packages
	Sandbox          *SandboxPolicy  // travels with the unit so concurrent checks never share a mutable global
	Config           *CompilerConfig // per-invocation compiler/prover/codegen flags (nil = defaults)
	PreludeUses      map[string]bool // built-in types that imported packages use
	ErrVars          map[Stmt][]ErrVar
	CopyNames        map[string]TypeRef
	ReadImported     bool // emit-gno: also record calls and types in imported bodies
	MethodValues     map[Expr]MethodValue
	PackedCalls      map[Expr]int
	Unused           []*Diagnostic
	DeriveDiag       *Diagnostic
	MonoBounds       []MonoBoundCheck
	BoundRefinements []BoundRefinement
}

func NewFile(path, pkg string) *File {
	return &File{File: ast.File{Path: path, Package: pkg}}
}

// MarkProved records the built-in prover's verified obligations on f.
// Callers are audited by TestArchitecturePackageBoundaries.
func (f *File) MarkProved(obs []Obligation) {
	if f == nil {
		return
	}
	f.proved = slices.Clone(obs)
}

// ProvedObligations returns a read-only copy of the obligations recorded by MarkProved.
func (f *File) ProvedObligations() []Obligation {
	if f == nil {
		return nil
	}
	return slices.Clone(f.proved)
}

func (f *File) Cfg() CompilerConfig {
	if f != nil && f.Config != nil {
		return *f.Config
	}
	return CompilerConfig{}
}

func (f *File) SetCfg(c CompilerConfig) {
	if f == nil {
		return
	}
	cp := c
	f.Config = &cp
}

func (f *File) MutateCfg(fn func(*CompilerConfig)) {
	if f == nil || fn == nil {
		return
	}
	c := f.Cfg()
	fn(&c)
	f.Config = &c
}

// ElisionState tracks the proof disposition of a single runtime check node.
type ElisionState uint8

const (
	ElisionUnseen ElisionState = iota
	ElisionProven
	ElisionUnconfirmed // proven, but the separate checker did not confirm it: the check stays
	ElisionUnsafe      // not proven on some path
)

func (s ElisionState) Kept() bool { return s == ElisionUnconfirmed || s == ElisionUnsafe }

type ProofElisionStats struct {
	BoundsElided      int `json:"bounds_elided"`
	BoundsKept        int `json:"bounds_kept"`
	OverflowElided    int `json:"overflow_elided"`
	OverflowKept      int `json:"overflow_kept"`
	DivModElided      int `json:"divmod_elided"`
	DivModKept        int `json:"divmod_kept"`
	InvariantsElided  int `json:"invariants_elided"`
	InvariantsKept    int `json:"invariants_kept"`
	NonNullElided     int `json:"nonnull_elided,omitempty"`
	NonNullKept       int `json:"nonnull_kept,omitempty"`
	PostcondElided    int `json:"postcond_elided,omitempty"`
	PostcondKept      int `json:"postcond_kept,omitempty"`
	StructRulesElided int `json:"struct_rules_elided,omitempty"`
	StructRulesKept   int `json:"struct_rules_kept,omitempty"`
	SimdElided        int `json:"simd_elided,omitempty"`
	SimdKept          int `json:"simd_kept,omitempty"`
	NotConfirmed      int `json:"not_confirmed,omitempty"`
	CowElided         int `json:"cow_elided,omitempty"`
	CowKept           int `json:"cow_kept,omitempty"`
}

func (s ProofElisionStats) TotalElided() int {
	return s.BoundsElided + s.OverflowElided + s.DivModElided + s.InvariantsElided + s.NonNullElided + s.PostcondElided + s.StructRulesElided + s.SimdElided
}

func (s ProofElisionStats) TotalKept() int {
	return s.BoundsKept + s.OverflowKept + s.DivModKept + s.InvariantsKept + s.NonNullKept + s.PostcondKept + s.StructRulesKept + s.SimdKept
}

type InvKey struct {
	Stmt *WhileStmt
	Idx  int
}

type RuleKey struct {
	Node any
	Name string
	Idx  int
}

// ProofElisions holds check-removal stats and points to the file's lowered Meaning.
type ProofElisions struct {
	Meaning *Meaning
	Stats   ProofElisionStats
}

func NewProofElisions(m *Meaning) *ProofElisions {
	return &ProofElisions{Meaning: m}
}

func (pe *ProofElisions) SummaryStats() ProofElisionStats {
	if pe == nil || pe.Meaning == nil || pe.Meaning.isNoProofOpt() {
		return ProofElisionStats{}
	}
	return pe.Meaning.SummaryStats()
}

func FuncMapHasMain(f *File) (*FnDecl, bool) {
	for _, fn := range f.Funcs {
		if fn.Name == "main" {
			return fn, true
		}
	}
	return nil, false
}

func FormatElisionReport(stats ProofElisionStats, asJSON bool) string {
	if asJSON {
		b, _ := json.MarshalIndent(stats, "", "  ")
		return string(b)
	}
	extra := ""
	if stats.NonNullElided > 0 || stats.PostcondElided > 0 {
		extra = fmt.Sprintf(" nonnull=%d postcond=%d", stats.NonNullElided, stats.PostcondElided)
	}
	if n := stats.StructRulesElided + stats.StructRulesKept; n > 0 {
		extra += fmt.Sprintf(" struct_rules=%d/%d", stats.StructRulesElided, n)
	}
	if n := stats.SimdElided + stats.SimdKept; n > 0 {
		extra += fmt.Sprintf(" simd=%d/%d", stats.SimdElided, n)
	}
	if stats.NotConfirmed > 0 {
		extra += fmt.Sprintf(" not_confirmed=%d", stats.NotConfirmed)
	}
	if n := stats.CowElided + stats.CowKept; n > 0 {
		extra += fmt.Sprintf(" cow=%d/%d", stats.CowElided, n)
	}
	return fmt.Sprintf("proof_opt: bounds=%d/%d overflow=%d/%d divmod=%d/%d invariants=%d/%d%s (total_elided=%d)",
		stats.BoundsElided, stats.BoundsElided+stats.BoundsKept,
		stats.OverflowElided, stats.OverflowElided+stats.OverflowKept,
		stats.DivModElided, stats.DivModElided+stats.DivModKept,
		stats.InvariantsElided, stats.InvariantsElided+stats.InvariantsKept,
		extra,
		stats.TotalElided())
}

// SettledBy classifies how a nopanic stop gap can be discharged by Tier-2 verification.
type SettledBy uint8

const (
	ByNothing SettledBy = iota
	ByViperAt
	ByViperFn
)

type StopGap struct {
	Span Span
	What string
	Add  string
	By   SettledBy
	Node any
}

type NopanicResult struct {
	Fn   *FnDecl
	Ct   Contract
	Gaps []StopGap
}

type EndGap struct {
	Span    Span
	Why     string
	Clauses []Expr
}

type EndCall struct {
	Fn *FnDecl
	Sp Span
}

type CallClause struct {
	Callee, Claim string
	Line, Col     int
}

type FnEnd struct {
	Fn    *FnDecl
	Gaps  []EndGap
	Calls []EndCall
	Kept  map[CallClause]bool
}

type ValueUse struct {
	HiddenPromise
	Ref   Span
	Claim Expr
	From  *FnDecl
	To    *FnDecl
}

type ErrVar struct {
	Name, Text string
	Sp         Span
}

type MethodValue struct {
	Recv    TypeRef
	Params  []Param
	Ret     TypeRef
	Rets    []TypeRef
	InPlace bool
	Mut     bool
}

type MonoBoundCheck struct {
	TemplateName string
	TypeParam    string
	Concrete     TypeRef
	Bounds       []TypeRef
	OwnerFn      string
	Span         Span
	File         string
	Pkg          string
}

type BoundRefinement struct {
	Context   string
	Concrete  *FnDecl
	Iface     *FnDecl
	IfaceName string
	MethName  string
	File      string
	Span      Span
}
