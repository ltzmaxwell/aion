package main

import "aionc/internal/checker"

// Thin delegation wrappers bridging root `package main` to `aionc/internal/checker`.

func init() {
	checker.SetHost(checker.Host{
		CanonicalStdlibRel: canonicalStdlibRel,
	})
}

const (
	maxArrayBytes = checker.MaxArrayBytes
	shadowMark    = checker.ShadowMark
	typeMark      = checker.TypeMark
	weakCell      = checker.WeakCell
	weakNew       = checker.WeakNew
	weakGet       = checker.WeakGet
	zeroBuiltin   = checker.ZeroBuiltin
)

var capArgs = checker.CapArgs

func checkFile(f *File) *Diagnostic                      { return checker.CheckFile(f) }
func checkFileEx(f *File, strictCaps bool) *Diagnostic   { return checker.CheckFileEx(f, strictCaps) }
func checkFileRaw(f *File, strictCaps bool) *Diagnostic  { return checker.CheckFileRaw(f, strictCaps) }
func checkAndLower(f *File) *Diagnostic                  { return checker.CheckAndLower(f) }
func checkAndLowerCaps(f *File, strict bool) *Diagnostic { return checker.CheckAndLowerCaps(f, strict) }
func checkAndLowerEx(f *File, strictCaps bool) *Diagnostic {
	return checker.CheckAndLowerEx(f, strictCaps)
}
func lowerMeaning(f *File) *Meaning               { return checker.LowerMeaning(f) }
func lowerMeaningPreserveProven(f *File) *Meaning { return checker.LowerMeaningPreserveProven(f) }
func lowerPackage(pkg *File)                      { checker.LowerPackage(pkg) }
func lowerUnit(f *File) *Diagnostic               { return checker.LowerUnit(f) }
func mergePackage(into, dep *File, imp Import) *Diagnostic {
	return checker.MergePackage(into, dep, imp)
}
func parsePackageTexts(path, name string, texts map[string]string) (*File, *Diagnostic) {
	return checker.ParsePackageTexts(path, name, texts)
}
func monomorphizeFile(f *File) *Diagnostic                 { return checker.MonomorphizeFile(f) }
func uniqueLocalNames(f *File)                             { checker.UniqueLocalNames(f) }
func unusedVars(f *File) []*Diagnostic                     { return checker.UnusedVars(f) }
func expandFileToSource(path string) (string, *Diagnostic) { return checker.ExpandFileToSource(path) }
func hasDerive(derives []string, target string) bool       { return checker.HasDerive(derives, target) }
func typeRefContainsArray(t TypeRef) bool                  { return checker.TypeRefContainsArray(t) }
func fileUsesArrays(f *File) bool                          { return checker.FileUsesArrays(f) }
func builtinType(word string) TypeRef                      { return checker.BuiltinType(word) }
func typeRefExactEqual(a, b TypeRef) bool                  { return checker.TypeRefExactEqual(a, b) }
func ifaceNeedsRef(funcs map[string]*FnDecl, sn string, id *InterfaceDecl) (*FnDecl, string) {
	return checker.IfaceNeedsRef(funcs, sn, id)
}
func isKnownBuiltin(name string) bool { return checker.IsKnownBuiltin(name) }
func hasBreak(stmts []Stmt) bool      { return checker.HasBreak(stmts) }
func hasDefer(stmts []Stmt) bool      { return checker.HasDefer(stmts) }
func ghostParam(fn *FnDecl) *Param    { return checker.GhostParam(fn) }
func promiseParts(s *FnDecl, kind string) (claims []Expr, keys []string, plain []bool) {
	return checker.PromiseParts(s, kind)
}
func hasOSMain(f *File) bool                               { return checker.HasOSMain(f) }
func isPureBuiltin(name string) bool                       { return checker.IsPureBuiltin(name) }
func isObjectCapBuiltin(name string) bool                  { return checker.IsObjectCapBuiltin(name) }
func isAmbientImpureBuiltin(name string) bool              { return checker.IsAmbientImpureBuiltin(name) }
func isScalarKey(name string) bool                         { return checker.IsScalarKey(name) }
func isPublic(name string) bool                            { return checker.IsPublic(name) }
func sourceType(name string) string                        { return checker.SourceType(name) }
func longTypeName(name string) string                      { return checker.LongTypeName(name) }
func plainTypeName(name string) string                     { return checker.PlainTypeName(name) }
func sourceTypes(w string) string                          { return checker.SourceTypes(w) }
func sourceNames(s string) string                          { return checker.SourceNames(s) }
func messageText(s string) string                          { return checker.MessageText(s) }
func withSourceNames[T any](v T) T                         { return checker.WithSourceNames(v) }
func localRefsInStmts(stmts []Stmt) [][]*string            { return checker.LocalRefsInStmts(stmts) }
func localRefsInFn(fn *FnDecl) [][]*string                 { return checker.LocalRefsInFn(fn) }
func visitOuterIdentsInFn(fn *FnDecl, visit func(*string)) { checker.VisitOuterIdentsInFn(fn, visit) }
