package checker

// Exported entry points and shared pure helpers exposed by `aionc/internal/checker`.

const (
	MaxArrayBytes = maxArrayBytes
	ShadowMark    = shadowMark
	TypeMark      = typeMark
	WeakCell      = weakCell
	WeakNew       = weakNew
	WeakGet       = weakGet
	ZeroBuiltin   = zeroBuiltin
)

var CapArgs = capArgs

func CheckFile(f *File) *Diagnostic                        { return checkFile(f) }
func CheckFileEx(f *File, strictCaps bool) *Diagnostic     { return checkFileEx(f, strictCaps) }
func CheckFileRaw(f *File, strictCaps bool) *Diagnostic    { return checkFileRaw(f, strictCaps) }
func CheckAndLower(f *File) *Diagnostic                    { return checkAndLower(f) }
func CheckAndLowerCaps(f *File, strict bool) *Diagnostic   { return checkAndLowerCaps(f, strict) }
func CheckAndLowerEx(f *File, strictCaps bool) *Diagnostic { return checkAndLowerEx(f, strictCaps) }
func LowerMeaning(f *File) *Meaning                        { return lowerMeaning(f) }
func LowerMeaningPreserveProven(f *File) *Meaning          { return lowerMeaningPreserveProven(f) }
func LowerPackage(pkg *File)                               { lowerPackage(pkg) }
func LowerUnit(f *File) *Diagnostic                        { return lowerUnit(f) }
func MergePackage(into, dep *File, imp Import) *Diagnostic { return mergePackage(into, dep, imp) }
func ParsePackageTexts(path, name string, texts map[string]string) (*File, *Diagnostic) {
	return parsePackageTexts(path, name, texts)
}
func MonomorphizeFile(f *File) *Diagnostic                 { return monomorphizeFile(f) }
func UniqueLocalNames(f *File)                             { uniqueLocalNames(f) }
func UnusedVars(f *File) []*Diagnostic                     { return unusedVars(f) }
func ExpandFileToSource(path string) (string, *Diagnostic) { return expandFileToSource(path) }
func HasDerive(derives []string, target string) bool       { return hasDerive(derives, target) }
func TypeRefContainsArray(t TypeRef) bool                  { return typeRefContainsArray(t) }
func FileUsesArrays(f *File) bool                          { return fileUsesArrays(f) }
func BuiltinType(word string) TypeRef                      { return builtinType(word) }
func TypeRefExactEqual(a, b TypeRef) bool                  { return typeRefExactEqual(a, b) }
func IfaceNeedsRef(funcs map[string]*FnDecl, sn string, id *InterfaceDecl) (*FnDecl, string) {
	return ifaceNeedsRef(funcs, sn, id)
}
func IsKnownBuiltin(name string) bool { return isKnownBuiltin(name) }
func HasBreak(stmts []Stmt) bool      { return hasBreak(stmts) }
func HasDefer(stmts []Stmt) bool      { return hasDefer(stmts) }
func GhostParam(fn *FnDecl) *Param    { return ghostParam(fn) }
func PromiseParts(s *FnDecl, kind string) (claims []Expr, keys []string, plain []bool) {
	return promiseParts(s, kind)
}
func HasOSMain(f *File) bool                  { return hasOSMain(f) }
func IsPureBuiltin(name string) bool          { return isPureBuiltin(name) }
func IsObjectCapBuiltin(name string) bool     { return isObjectCapBuiltin(name) }
func IsAmbientImpureBuiltin(name string) bool { return isAmbientImpureBuiltin(name) }
func IsScalarKey(name string) bool            { return isScalarKey(name) }
func IsPublic(name string) bool               { return isPublic(name) }
func SourceType(name string) string           { return sourceType(name) }
func LongTypeName(name string) string         { return longTypeName(name) }
func PlainTypeName(name string) string        { return plainTypeName(name) }
func SourceTypes(w string) string             { return sourceTypes(w) }
func SourceNames(s string) string             { return sourceNames(s) }
func MessageText(s string) string             { return messageText(s) }
func WithSourceNames[T any](v T) T            { return withSourceNames(v) }

// LocalRefsInStmts walks stmts with a fresh lexical resolver and returns the pointer
// slices of every local variable's declaration and reference sites.
func LocalRefsInStmts(stmts []Stmt) [][]*string {
	r := &nameResolver{scopes: []map[string]*localName{{}}}
	r.stmts(stmts)
	out := make([][]*string, len(r.all))
	for i, local := range r.all {
		out[i] = local.refs
	}
	return out
}

// LocalRefsInFn walks fn with a fresh lexical resolver and returns the pointer slices
// of every local variable's declaration and reference sites.
func LocalRefsInFn(fn *FnDecl) [][]*string {
	r := &nameResolver{}
	r.fn(fn)
	out := make([][]*string, len(r.all))
	for i, local := range r.all {
		out[i] = local.refs
	}
	return out
}

// VisitOuterIdentsInFn invokes visit on every non-local identifier reference in fn.
func VisitOuterIdentsInFn(fn *FnDecl, visit func(*string)) {
	r := &nameResolver{visit: visit}
	r.fn(fn)
}
