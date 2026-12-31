package cgen

import "context"

// Exported entry points for C11 code generation, native builds, C-ABI export,
// separate compilation, and coverage report parsing.

const (
	HarnessMainName = harnessMainName
	OwnMainName     = ownMainName
)

func GenC(f *File) (string, error)                          { return genC(f) }
func GenCSplit(f *File) (string, string, error)             { return genCSplit(f) }
func GenCFreestanding(f *File, noMain bool) (string, error) { return genCFreestanding(f, noMain) }
func StripCMain(body string) string                         { return stripCMain(body) }
func FindCCompiler() (string, error)                        { return findCCompiler() }
func HostSDKPath() string                                   { return hostSDKPath() }
func BuildNative(f *File, outBin string, cSources []string) error {
	return buildNative(f, outBin, cSources)
}
func BuildNativeCtx(ctx context.Context, f *File, outBin string, cSources []string) error {
	return buildNativeCtx(ctx, f, outBin, cSources)
}
func BuildNativeSeparate(ctx context.Context, f *File, outBin string, cSources []string, cc string, flags, linkFlags []string, storeRoot string) (bool, *SeparateBuildStats, error) {
	return buildNativeSeparate(ctx, f, outBin, cSources, cc, flags, linkFlags, storeRoot)
}
func BuildCLibCtx(ctx context.Context, f *File, outPath string, cSources []string) error {
	return buildCLibCtx(ctx, f, outPath, cSources)
}
func ParseCoverTSV(path string, baseDir string) (*CoverReport, error) {
	return parseCoverTSV(path, baseDir)
}
func VisitExprs(stmts []Stmt, f func(Expr))      { visitExprs(stmts, f) }
func WalkIdentRefs(stmts []Stmt, f func(string)) { walkIdentRefs(stmts, f) }
