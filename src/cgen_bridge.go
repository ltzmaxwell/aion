package main

import (
	"context"

	"aionc/internal/codegen/cgen"
)

// Thin delegation wrappers bridging root `package main` to `aionc/internal/codegen/cgen`.

func init() {
	cgen.SetHost(cgen.Host{
		FindModInfo: func(hintPath string) (string, string, bool) {
			if mod, ok := findAionMod(hintPath); ok {
				return mod.Root, mod.Module, true
			}
			return "", "", false
		},
		CanonicalStdlibRel: canonicalStdlibRel,
		CheckFreestandingCaps: func(f *File) ([]string, []string, []string) {
			caps := collectAuditCapabilities(f)
			return caps.Declared, caps.Reachable, caps.AmbientEffects
		},
	})
}

const (
	harnessMainName = cgen.HarnessMainName
	ownMainName     = cgen.OwnMainName
)

type (
	CoverFuncReport    = cgen.CoverFuncReport
	CoverReport        = cgen.CoverReport
	SeparateBuildStats = cgen.SeparateBuildStats
)

func genC(f *File) (string, error)                          { return cgen.GenC(f) }
func genCSplit(f *File) (string, string, error)             { return cgen.GenCSplit(f) }
func genCFreestanding(f *File, noMain bool) (string, error) { return cgen.GenCFreestanding(f, noMain) }
func stripCMain(body string) string                         { return cgen.StripCMain(body) }
func findCCompiler() (string, error)                        { return cgen.FindCCompiler() }
func hostSDKPath() string                                   { return cgen.HostSDKPath() }
func buildNative(f *File, outBin string, cSources []string) error {
	return cgen.BuildNative(f, outBin, cSources)
}
func buildNativeCtx(ctx context.Context, f *File, outBin string, cSources []string) error {
	return cgen.BuildNativeCtx(ctx, f, outBin, cSources)
}
func buildNativeSeparate(ctx context.Context, f *File, outBin string, cSources []string, cc string, flags, linkFlags []string, storeRoot string) (bool, *SeparateBuildStats, error) {
	return cgen.BuildNativeSeparate(ctx, f, outBin, cSources, cc, flags, linkFlags, storeRoot)
}
func buildCLibCtx(ctx context.Context, f *File, outPath string, cSources []string) error {
	return cgen.BuildCLibCtx(ctx, f, outPath, cSources)
}
func parseCoverTSV(path string, baseDir string) (*CoverReport, error) {
	return cgen.ParseCoverTSV(path, baseDir)
}
func visitExprs(stmts []Stmt, f func(Expr))      { cgen.VisitExprs(stmts, f) }
func walkIdentRefs(stmts []Stmt, f func(string)) { cgen.WalkIdentRefs(stmts, f) }
