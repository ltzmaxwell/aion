package main

import (
	"context"
	"time"

	"aionc/internal/prover"
)

// Thin delegation wrappers bridging root `package main` to `aionc/internal/prover`.

func init() {
	prover.SetHost(prover.Host{
		RunViperVerify: runViperVerify,
	})
}

type removedChecks = prover.RemovedChecks

const (
	whyLeftOut    = prover.WhyLeftOut
	whyInline     = prover.WhyInline
	whyNopanic    = prover.WhyNopanic
	whyNotSeen    = prover.WhyNotSeen
	disputeNote   = prover.DisputeNote
	z3StoppedNote = prover.Z3StoppedNote
)

func proveFile(f *File) ([]Obligation, *Diagnostic) { return prover.ProveFile(f) }
func proveFileCtx(ctx context.Context, f *File) ([]Obligation, *Diagnostic) {
	return prover.ProveFileCtx(ctx, f)
}
func proveFileCtxWithCache(ctx context.Context, f *File, store *IncStore, needElisions bool) ([]Obligation, ProveCacheStats, *Diagnostic) {
	return prover.ProveFileCtxWithCache(ctx, f, store, needElisions)
}

func emitSMT(f *File) (string, error)              { return prover.EmitSMT(f) }
func findZ3Binary() string                         { return prover.FindZ3Binary() }
func withNoZ3(ctx context.Context) context.Context { return prover.WithNoZ3(ctx) }
func askZ3(parent context.Context, z3, query string) (answer, out string, err error) {
	return prover.AskZ3(parent, z3, query)
}
func setZ3TimeLimit(d time.Duration) time.Duration { return prover.SetZ3TimeLimit(d) }

func mergeViperElisions(f *File, emitted *ViperEmitResult, info *ViperInfo) int {
	return prover.MergeViperElisions(f, emitted, info)
}
func collectByRefCaptures(stmts []Stmt, out map[string]bool) { prover.CollectByRefCaptures(stmts, out) }
func collectAssigned(stmts []Stmt, out map[string]bool)      { prover.CollectAssigned(stmts, out) }
func nonNegBitMask(e Expr) (int64, bool)                     { return prover.NonNegBitMask(e) }
func isVoidFn(fn *FnDecl) bool                               { return prover.IsVoidFn(fn) }
func isFloatType(name string) bool                           { return prover.IsFloatType(name) }

func nilTest(e Expr) (x Expr, holds, ok bool) { return prover.NilTest(e) }
func notNilName(e Expr) string                { return prover.NotNilName(e) }
func dischargeNopanic(f *File, obs []Obligation, emitted *ViperEmitResult, info *ViperInfo) {
	prover.DischargeNopanic(f, obs, emitted, info)
}
func settleNopanic(f *File, obs []Obligation, cfg *ViperConfig) *Diagnostic {
	return prover.SettleNopanic(f, obs, cfg)
}
func trustedNopanic(f *File) []string   { return prover.TrustedNopanic(f) }
func unjudgedNopanic(f *File) string    { return prover.UnjudgedNopanic(f) }
func refuseNopanic(f *File) *Diagnostic { return prover.RefuseNopanic(f) }

func endsOf(f *File) ([]string, []UnshownEnd) { return prover.EndsOf(f) }
func unprovenDecreases(f *File) []string      { return prover.UnprovenDecreases(f) }
func trustLines(c Cert) []string              { return prover.TrustLines(c) }

func builtinProved(o Obligation) bool               { return prover.BuiltinProved(o) }
func noteLooked(v *ViperInfo, em *ViperEmitResult)  { prover.NoteLooked(v, em) }
func addLooked(v, from *ViperInfo)                  { prover.AddLooked(v, from) }
func isPromise(l ViperSourceLoc, o Obligation) bool { return prover.IsPromise(l, o) }
func confirm(f *File, obs []Obligation, v *ViperInfo) ([]Obligation, []Unconfirmed) {
	return prover.Confirm(f, obs, v)
}
func removedByBuiltin(f *File, obs []Obligation, v *ViperInfo) removedChecks {
	return prover.RemovedByBuiltin(f, obs, v)
}
func noteDisputes(f *File, sm *ViperSourceMap, ds []ViperMappedDiag) {
	prover.NoteDisputes(f, sm, ds)
}
