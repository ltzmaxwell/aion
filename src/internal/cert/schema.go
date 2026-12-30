package cert

import "crypto/ed25519"

// Dep pins an imported package to the cert its proofs are trusted from.
type Dep struct {
	Package  string `json:"package"`
	CertHash string `json:"cert_hash"`
}

// Obligation records one proof obligation in a certificate.
type Obligation struct {
	Fn          string `json:"fn"`
	Kind        string `json:"kind"`
	Callee      string `json:"callee,omitempty"`
	Line        int    `json:"line"`
	Col         int    `json:"col"`
	Claim       string `json:"claim,omitempty"` // the promise as written; Formula is the prover's own form of it
	Formula     string `json:"formula"`
	Status      string `json:"status"`
	Solver      string `json:"solver,omitempty"`
	ConfirmedBy string `json:"confirmed_by,omitempty"` // a second prover with its own translation, that proved it too

	atExit bool // the rule of a changed `mut` parameter, when the function returns
}

// AtExit reports whether this obligation checks a `mut` parameter invariant at function exit.
func (o Obligation) AtExit() bool { return o.atExit }

// SetAtExit marks whether this obligation checks a `mut` parameter invariant at function exit.
func (o *Obligation) SetAtExit(v bool) { o.atExit = v }

// UnprovenCall is a call whose `requires` is only tested at run time.
type UnprovenCall struct {
	Fn     string `json:"fn"`
	Line   int    `json:"line"`
	Callee string `json:"callee"`
	Claim  string `json:"claim"`
}

// HiddenPromise is a promise that no prover looked at, because a function type or an interface
// stands between the code and those who call it.
type HiddenPromise struct {
	Fn     string `json:"fn"`
	Line   int    `json:"line"`
	Use    string `json:"use"` // "call": fn calls callee; "value": fn makes callee a value, or stores it under another type
	Callee string `json:"callee"`
	Kind   string `json:"kind"` // "requires", or "ensures" for a result that the type promises
	Claim  string `json:"claim"`
	Tested bool   `json:"tested"` // at run time
}

// UnshownEnd names a function that is not shown to end, and the first reason.
type UnshownEnd struct {
	Fn   string `json:"fn"`
	Line int    `json:"line"`
	Why  string `json:"why"`
}

// Unconfirmed is a promise that the built-in prover proved and no second prover confirmed.
type Unconfirmed struct {
	Fn    string `json:"fn"`
	Line  int    `json:"line"`
	Kind  string `json:"kind"`
	Claim string `json:"claim,omitempty"`
	Why   string `json:"why"`
}

// GnoproveMutantOutcome records one mutant result in a gnoprove mutation run.
type GnoproveMutantOutcome struct {
	ID      string `json:"id"`
	Func    string `json:"func"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line"`
	Col     int    `json:"col,omitempty"`
	GnoLine int    `json:"gno_line,omitempty"`
	Kind    string `json:"kind"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
}

// GnoproveMutateInfo summarizes a gnoprove -mutate spec-strength test run.
type GnoproveMutateInfo struct {
	Total     int                     `json:"total"`
	Evaluated int                     `json:"evaluated"`
	Killed    int                     `json:"killed"`
	Survived  int                     `json:"survived"`
	Refused   int                     `json:"refused,omitempty"`
	TimedOut  int                     `json:"timed_out,omitempty"`
	KillRate  float64                 `json:"kill_rate"`
	Outcomes  []GnoproveMutantOutcome `json:"outcomes,omitempty"`
}

// GnoproveMappedDiag is a gnoprove diagnostic remapped to exact `.ao` coordinates.
type GnoproveMappedDiag struct {
	Kind     string   `json:"kind"`
	Category string   `json:"category,omitempty"`
	Rule     string   `json:"rule,omitempty"`
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Col      int      `json:"col"`
	EndCol   int      `json:"end_col,omitempty"`
	Func     string   `json:"func,omitempty"`
	Message  string   `json:"message"`
	Where    string   `json:"where,omitempty"`
	Hint     string   `json:"hint,omitempty"`
	Trace    []string `json:"trace,omitempty"`
}

// GnoproveInfo records exact Tier-2 verification metadata inside Aion certificates.
type GnoproveInfo struct {
	Available     bool                 `json:"available"`
	BinPath       string               `json:"bin_path,omitempty"`
	Version       string               `json:"version,omitempty"`
	Backend       string               `json:"backend,omitempty"`
	Verdict       string               `json:"verdict,omitempty"`
	CheckOverflow bool                 `json:"check_overflow,omitempty"`
	Vacuity       bool                 `json:"vacuity,omitempty"`
	StrictAI      bool                 `json:"strict_ai,omitempty"`
	AutoFold      bool                 `json:"auto_fold,omitempty"`
	AutoFrame     bool                 `json:"auto_frame,omitempty"`
	Covered       int                  `json:"covered,omitempty"`
	Dropped       int                  `json:"dropped,omitempty"`
	VprLines      int                  `json:"vpr_lines,omitempty"`
	VerifiedFns   []string             `json:"verified_fns,omitempty"`
	Diagnostics   []GnoproveMappedDiag `json:"diagnostics,omitempty"`
	Mutation      *GnoproveMutateInfo  `json:"mutation,omitempty"`
}

// ViperMethodTiming records per-method timing from a Viper verification run.
type ViperMethodTiming struct {
	Func       string `json:"func"`
	DurationMs int64  `json:"duration_ms"`
	Cached     bool   `json:"cached,omitempty"`
	Status     string `json:"status"`
}

// ViperMutantOutcome records one single-site Aion AST mutant tested under `--viper-mutate`.
type ViperMutantOutcome struct {
	ID     string `json:"id"`
	Func   string `json:"func"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line"`
	Col    int    `json:"col,omitempty"`
	Kind   string `json:"kind"`
	Before string `json:"before"`
	After  string `json:"after"`
	Status string `json:"status"` // "killed", "survived", "timed_out", "invalid"
	Reason string `json:"reason,omitempty"`
}

// ViperMutateInfo summarizes a `--viper-mutate` specification-strength test run.
type ViperMutateInfo struct {
	Total     int                  `json:"total"`
	Evaluated int                  `json:"evaluated"` // killed + survived; the kill rate is over these
	Killed    int                  `json:"killed"`
	Survived  int                  `json:"survived"`
	TimedOut  int                  `json:"timed_out,omitempty"`
	Invalid   int                  `json:"invalid,omitempty"` // the changed program could not be checked at all
	KillRate  float64              `json:"kill_rate"`
	Outcomes  []ViperMutantOutcome `json:"outcomes,omitempty"`
}

// ViperLeanInfo records the Lean 4 premise manifest (`--lean-manifest`).
type ViperLeanInfo struct {
	ManifestPath string   `json:"manifest_path"`
	PremiseCount int      `json:"premise_count"`
	Premises     []string `json:"premises,omitempty"`
	// CheckedByLean is true only when Lean accepted the premises during the run that made this cert.
	CheckedByLean bool `json:"checked_by_lean"`

	manifest any // internal *leanManifest set when `--export-lean` wrote the file
}

// Manifest returns the unexported in-memory Lean manifest attached during verification.
func (v *ViperLeanInfo) Manifest() any {
	if v == nil {
		return nil
	}
	return v.manifest
}

// SetManifest attaches an in-memory Lean manifest (excluded from JSON and WithSourceNames).
func (v *ViperLeanInfo) SetManifest(m any) { v.manifest = m }

// ViperSourceLoc maps one generated `.vpr` line back to its `.ao` source location.
type ViperSourceLoc struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	EndCol  int    `json:"end_col,omitempty"`
	Kind    string `json:"kind"` // "fn", "requires", "ensures", "preserves", "decreases", "invariant", "struct_inv", "proof_assert", "overflow", "unary_neg", "bounds", "div0", "shift", "nil_ref", "callee_pre", "exit_rule", "stmt"
	Func    string `json:"func,omitempty"`
	VprLine int    `json:"vpr_line"`
	VprText string `json:"vpr_text,omitempty"`
	IntType string `json:"int_type,omitempty"` // for overflow/div0/unary_neg elision typing
	InvIdx  int    `json:"inv_idx,omitempty"`  // loop invariant index for ProofElisions
	ASTNode any    `json:"-"`                  // exact AST node pointer for safe ProofElisions merging

	assumed bool // a declaration: Viper uses it, and checks nothing here
}

// Assumed reports whether this location is a declaration Viper assumes rather than checks.
func (l ViperSourceLoc) Assumed() bool { return l.assumed }

// SetAssumed sets whether this location is a declaration Viper assumes rather than checks.
func (l *ViperSourceLoc) SetAssumed(v bool) { l.assumed = v }

// ViperMappedDiag is a Viper diagnostic remapped to exact `.ao` coordinates.
type ViperMappedDiag struct {
	Kind           string         `json:"kind"`
	Category       string         `json:"category,omitempty"`
	Rule           string         `json:"rule,omitempty"`
	File           string         `json:"file"`
	Line           int            `json:"line"`
	Col            int            `json:"col"`
	EndCol         int            `json:"end_col,omitempty"`
	Func           string         `json:"func,omitempty"`
	VprLine        int            `json:"vpr_line,omitempty"`
	Message        string         `json:"message"`
	Counterexample map[string]any `json:"counterexample,omitempty"`
	Hint           string         `json:"hint,omitempty"`
	Disputed       bool           `json:"disputed,omitempty"` // the built-in prover proved what fails here
}

// ViperInfo records exact native Tier-2 Viper verification metadata inside Aion `.cert.json`.
type ViperInfo struct {
	Available     bool                `json:"available"`
	Backend       string              `json:"backend,omitempty"`
	ImageOrJar    string              `json:"image_or_jar,omitempty"`
	Z3Path        string              `json:"z3_path,omitempty"`
	Verdict       string              `json:"verdict,omitempty"`
	CheckOverflow bool                `json:"check_overflow,omitempty"`
	Vacuity       bool                `json:"vacuity,omitempty"`
	StrictAI      bool                `json:"strict_ai,omitempty"`
	AutoFold      bool                `json:"auto_fold,omitempty"`
	Incremental   bool                `json:"incremental,omitempty"`
	Isolated      bool                `json:"isolated,omitempty"`
	Covered       int                 `json:"covered,omitempty"`
	Dropped       int                 `json:"dropped,omitempty"`
	VprLines      int                 `json:"vpr_lines,omitempty"`
	VerifiedFns   []string            `json:"verified_fns,omitempty"`
	NotChecked    []string            `json:"not_checked_fns,omitempty"` // own functions Viper left out
	CachedFns     []string            `json:"cached_fns,omitempty"`
	Timings       []ViperMethodTiming `json:"timings,omitempty"`
	Diagnostics   []ViperMappedDiag   `json:"diagnostics,omitempty"`
	Mutation      *ViperMutateInfo    `json:"mutation,omitempty"`
	Lean          *ViperLeanInfo      `json:"lean,omitempty"`

	looked map[string][]ViperSourceLoc // in each verified function, the places Viper asserted
}

// Looked returns the unexported per-function source-location assertion map.
func (v *ViperInfo) Looked() map[string][]ViperSourceLoc {
	if v == nil {
		return nil
	}
	return v.looked
}

// SetLooked sets the unexported per-function source-location assertion map.
func (v *ViperInfo) SetLooked(m map[string][]ViperSourceLoc) { v.looked = m }

// FullRun reports whether v is a full Viper verification run (verified, overflow, vacuity, strict AI, 0 dropped).
func (v *ViperInfo) FullRun() bool {
	return v != nil && v.Verdict == "verified" && v.CheckOverflow && v.Vacuity && v.StrictAI && v.Dropped == 0
}

// TrustSummary transparently classifies every function in the unit (DESIGN.md Law 5).
type TrustSummary struct {
	ProvenFns         []string `json:"proven_fns"`
	RuntimeCheckedFns []string `json:"runtime_checked_fns"`
	UnsafeFns         []string `json:"unsafe_fns"`
	TrustedNopanic    []string `json:"trusted_nopanic,omitempty"` // extern functions taken at their word

	UnprovenCalls  []UnprovenCall  `json:"unproven_calls,omitempty"`     // not among the obligations, so `status` does not show them
	HiddenPromises []HiddenPromise `json:"hidden_promises,omitempty"`    // of function values and interfaces; not in `status` either
	NothingStated  []string        `json:"nothing_stated_fns,omitempty"` // of the runtime_checked ones: no promise was proven or left open
	AssumedFns     []string        `json:"assumed_fns,omitempty"`        // imported functions used here: their own certificate answers for them
	AlwaysEnds     []string        `json:"always_ends_fns,omitempty"`    // never run forever: each call returns or stops with an error
	NotShownToEnd  []UnshownEnd    `json:"not_shown_to_end,omitempty"`   // the others; what is proven about them holds when they return
	Unconfirmed    []Unconfirmed   `json:"unconfirmed,omitempty"`        // after a Viper run: what only the built-in prover proved
}

// ProverInfo reports exact per-tier solver usage and Z3/gnoprove/viper availability (no silent fallback).
type ProverInfo struct {
	Builtin                 string        `json:"builtin"`
	Z3Available             bool          `json:"z3_available"`
	Z3Path                  string        `json:"z3_path,omitempty"`
	ObligationsBuiltin      int           `json:"obligations_builtin"`
	ObligationsZ3           int           `json:"obligations_z3"`
	ObligationsGnoprove     int           `json:"obligations_gnoprove,omitempty"`
	ObligationsViper        int           `json:"obligations_viper,omitempty"`
	ObligationsTier2Pending int           `json:"obligations_tier2_pending,omitempty"`
	ObligationsUnknown      int           `json:"obligations_unknown"`
	Gnoprove                *GnoproveInfo `json:"gnoprove,omitempty"`
	Viper                   *ViperInfo    `json:"viper,omitempty"`
}

// Cert binds the prover's obligations to the exact source bytes (sha256),
// with optional Ed25519 cryptographic attestation for supply-chain verification.
type Cert struct {
	Prover       string        `json:"prover"`
	Package      string        `json:"package,omitempty"`
	FileHash     string        `json:"file_hash"`
	Deps         []Dep         `json:"deps,omitempty"`
	Status       string        `json:"status"`       // of the promises listed in Obligations, not of every function
	FullyProven  bool          `json:"fully_proven"` // Status is proven and no function is only tested at run time or trusted
	Obligations  []Obligation  `json:"obligations"`
	TrustSummary *TrustSummary `json:"trust_summary,omitempty"`
	ProverInfo   *ProverInfo   `json:"prover_info,omitempty"`
	CertHash     string        `json:"cert_hash"`
	SignerPubKey string        `json:"signer_pubkey,omitempty"`
	Signature    string        `json:"signature,omitempty"`
}

// CertVerifyOpts configures optional cryptographic signature & offline verification.
type CertVerifyOpts struct {
	PubKey  ed25519.PublicKey
	Offline bool
}

// GnoSightCert mirrors ltzmaxwell/gnosight's `aion/cert/v1` (`store.GnoproveCert`) schema,
// allowing Aion proof certificates (Tier-1 QF_LIA + Tier-2 Viper + Ed25519 attestation) to be
// published directly into GnoSight's Honest Proof Registry without dropping premises or overclaiming.
type GnoSightCert struct {
	Schema      string                     `json:"schema"`
	Package     GnoSightPackage            `json:"package"`
	Prover      GnoSightProver             `json:"prover"`
	Backend     GnoSightBackend            `json:"backend"`
	Backends    map[string]GnoSightBackend `json:"backends,omitempty"`
	Result      GnoSightResult             `json:"result"`
	Attestation *GnoSightAttestation       `json:"attestation,omitempty"`
}

type GnoSightPackage struct {
	Path     string `json:"path"`
	Scope    string `json:"scope"` // "package" | "excerpt"
	SrcHash  string `json:"srcHash"`
	Coverage string `json:"coverage,omitempty"`
}

type GnoSightProver struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Commit  string   `json:"commit"`
	Args    []string `json:"args,omitempty"`
}

type GnoSightBackend struct {
	Image   string `json:"image"`
	Z3      string `json:"z3"`
	Timeout string `json:"timeout"`
}

type GnoSightRequire struct {
	Func   string `json:"func"`
	Clause string `json:"clause"`
}

type GnoSightVacuity struct {
	Contracts string   `json:"contracts"`
	Bodies    string   `json:"bodies"`
	Vacuous   []string `json:"vacuous,omitempty"`
	Unread    []string `json:"unread,omitempty"`
}

type GnoSightResult struct {
	Verdict        string            `json:"verdict"` // PROVED | PARTIAL | REFUSED
	Summary        string            `json:"summary"`
	Proved         []string          `json:"proved"`
	Assumed        []string          `json:"assumed"`
	NotCovered     []string          `json:"notCovered"`
	Premises       []string          `json:"premises"`
	PremisesTested []string          `json:"premisesTested"`
	Reads          []string          `json:"reads"`
	Reentrancy     []string          `json:"reentrancy"`
	Measures       []string          `json:"measures"`
	Invariants     []string          `json:"invariants"`
	Requires       []GnoSightRequire `json:"requires"`
	Nopanic        []string          `json:"nopanic"`
	Callbacks      []string          `json:"callbacks"`
	Refused        []string          `json:"refused"`
	Vacuity        GnoSightVacuity   `json:"vacuity"`
}

type GnoSightAttestation struct {
	CertHash      string `json:"cert_hash"`
	SignerPubKey  string `json:"signer_pubkey,omitempty"`
	Signature     string `json:"signature,omitempty"`
	SignedPayload string `json:"signed_payload,omitempty"`
	Verified      bool   `json:"verified"`
	Unsigned      bool   `json:"unsigned,omitempty"` // exported under --allow-unsigned: nobody vouches for it
}

type GnoSightExportOpts struct {
	PkgPath    string
	Scope      string // defaults to "package"
	PubKeyPath string
	// AllowUnsigned exports a cert that carries no signature; anyone can write such a cert.
	AllowUnsigned bool
	// ProverVersion and ProverCommit identify the aionc release emitting the export.
	ProverVersion string
	ProverCommit  string
}
