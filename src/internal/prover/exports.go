package prover

import (
	"context"
	"time"
)

// Exported entry points and shared prover helpers exposed by `aionc/internal/prover`.

type RemovedChecks = removedChecks

func (r removedChecks) Lines() []string { return r.lines() }

const (
	WhyLeftOut    = whyLeftOut
	WhyInline     = whyInline
	WhyNopanic    = whyNopanic
	WhyNotSeen    = whyNotSeen
	DisputeNote   = disputeNote
	Z3StoppedNote = z3StoppedNote
)

func ProveFile(f *File) ([]Obligation, *Diagnostic) { return proveFile(f) }
func ProveFileCtx(ctx context.Context, f *File) ([]Obligation, *Diagnostic) {
	return proveFileCtx(ctx, f)
}
func ProveFileCtxWithCache(ctx context.Context, f *File, store *IncStore, needElisions bool) ([]Obligation, ProveCacheStats, *Diagnostic) {
	return proveFileCtxWithCache(ctx, f, store, needElisions)
}

func EmitSMT(f *File) (string, error) { return emitSMT(f) }
func FindZ3Binary() string            { return findZ3Binary() }
func WithNoZ3(ctx context.Context) context.Context {
	return withNoZ3(ctx)
}
func AskZ3(parent context.Context, z3, query string) (answer, out string, err error) {
	return askZ3(parent, z3, query)
}
func SetZ3TimeLimit(d time.Duration) time.Duration {
	prev := z3TimeLimit
	z3TimeLimit = d
	return prev
}

func MergeViperElisions(f *File, emitted *ViperEmitResult, info *ViperInfo) int {
	return mergeViperElisions(f, emitted, info)
}
func CollectByRefCaptures(stmts []Stmt, out map[string]bool) { collectByRefCaptures(stmts, out) }
func CollectAssigned(stmts []Stmt, out map[string]bool)      { collectAssigned(stmts, out) }
func NonNegBitMask(e Expr) (int64, bool)                     { return nonNegBitMask(e) }
func IsVoidFn(fn *FnDecl) bool                               { return isVoidFn(fn) }
func IsFloatType(name string) bool                           { return isFloatType(name) }

func NilTest(e Expr) (x Expr, holds, ok bool) { return nilTest(e) }
func NotNilName(e Expr) string                { return notNilName(e) }
func DischargeNopanic(f *File, obs []Obligation, emitted *ViperEmitResult, info *ViperInfo) {
	dischargeNopanic(f, obs, emitted, info)
}
func SettleNopanic(f *File, obs []Obligation, cfg *ViperConfig) *Diagnostic {
	return settleNopanic(f, obs, cfg)
}
func TrustedNopanic(f *File) []string   { return trustedNopanic(f) }
func UnjudgedNopanic(f *File) string    { return unjudgedNopanic(f) }
func RefuseNopanic(f *File) *Diagnostic { return refuseNopanic(f) }

func EndsOf(f *File) ([]string, []UnshownEnd) { return endsOf(f) }
func UnprovenDecreases(f *File) []string      { return unprovenDecreases(f) }
func TrustLines(c Cert) []string              { return trustLines(c) }

func BuiltinProved(o Obligation) bool               { return builtinProved(o) }
func NoteLooked(v *ViperInfo, em *ViperEmitResult)  { noteLooked(v, em) }
func AddLooked(v, from *ViperInfo)                  { addLooked(v, from) }
func IsPromise(l ViperSourceLoc, o Obligation) bool { return isPromise(l, o) }
func Confirm(f *File, obs []Obligation, v *ViperInfo) ([]Obligation, []Unconfirmed) {
	return confirm(f, obs, v)
}
func RemovedByBuiltin(f *File, obs []Obligation, v *ViperInfo) RemovedChecks {
	return removedByBuiltin(f, obs, v)
}
func NoteDisputes(f *File, sm *ViperSourceMap, ds []ViperMappedDiag) {
	noteDisputes(f, sm, ds)
}
