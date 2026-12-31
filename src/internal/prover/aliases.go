package prover

import (
	"math/big"

	"aionc/internal/ast"
	"aionc/internal/cert"
	"aionc/internal/checker"
	"aionc/internal/diag"
	"aionc/internal/incstore"
	"aionc/internal/ir"
	"aionc/internal/names"
	"aionc/internal/syntax"
	"aionc/internal/toolutil"
	"aionc/internal/viperrun"
)

// Internal aliases to leaf/IR/incstore/checker/viperrun packages so moved prover files stay verbatim.

type (
	Span             = diag.Span
	Diagnostic       = diag.Diagnostic
	PassMode         = ast.PassMode
	TypeParamBound   = ast.TypeParamBound
	ConstDecl        = ast.ConstDecl
	IfaceMethod      = ast.IfaceMethod
	InterfaceDecl    = ast.InterfaceDecl
	EnumVariant      = ast.EnumVariant
	EnumDecl         = ast.EnumDecl
	StructField      = ast.StructField
	StructInvariant  = ast.StructInvariant
	StructDecl       = ast.StructDecl
	Import           = ast.Import
	TypeRef          = ast.TypeRef
	Param            = ast.Param
	Contract         = ast.Contract
	FnDecl           = ast.FnDecl
	Stmt             = ast.Stmt
	Expr             = ast.Expr
	VarDeclStmt      = ast.VarDeclStmt
	ConstDeclStmt    = ast.ConstDeclStmt
	AssignStmt       = ast.AssignStmt
	ReturnStmt       = ast.ReturnStmt
	IfStmt           = ast.IfStmt
	WhileStmt        = ast.WhileStmt
	RegionStmt       = ast.RegionStmt
	GhostBlockStmt   = ast.GhostBlockStmt
	ExprStmt         = ast.ExprStmt
	IntLitExpr       = ast.IntLitExpr
	IdentExpr        = ast.IdentExpr
	BinaryExpr       = ast.BinaryExpr
	CallArg          = ast.CallArg
	CallExpr         = ast.CallExpr
	FloatLitExpr     = ast.FloatLitExpr
	StrLitExpr       = ast.StrLitExpr
	UnaryExpr        = ast.UnaryExpr
	IndexExpr        = ast.IndexExpr
	IndexAssignStmt  = ast.IndexAssignStmt
	FieldExpr        = ast.FieldExpr
	FieldAssignStmt  = ast.FieldAssignStmt
	StructLitField   = ast.StructLitField
	StructLitExpr    = ast.StructLitExpr
	SliceExpr        = ast.SliceExpr
	MatchArm         = ast.MatchArm
	MatchStmt        = ast.MatchStmt
	BoolLitExpr      = ast.BoolLitExpr
	BreakStmt        = ast.BreakStmt
	ContinueStmt     = ast.ContinueStmt
	DeferStmt        = ast.DeferStmt
	WithStmt         = ast.WithStmt
	MultiVarDeclStmt = ast.MultiVarDeclStmt
	MultiAssignStmt  = ast.MultiAssignStmt
	NilLitExpr       = ast.NilLitExpr
	SwitchCase       = ast.SwitchCase
	SwitchStmt       = ast.SwitchStmt
	CaptureInfo      = ast.CaptureInfo
	FnLitExpr        = ast.FnLitExpr
	QuantExpr        = ast.QuantExpr
	TryExpr          = ast.TryExpr
	CoalesceExpr     = ast.CoalesceExpr

	Cert            = cert.Cert
	Obligation      = cert.Obligation
	UnprovenCall    = cert.UnprovenCall
	HiddenPromise   = cert.HiddenPromise
	UnshownEnd      = cert.UnshownEnd
	Unconfirmed     = cert.Unconfirmed
	ViperInfo       = cert.ViperInfo
	ViperMappedDiag = cert.ViperMappedDiag
	ViperSourceLoc  = cert.ViperSourceLoc

	ViperConfig     = viperrun.Config
	ViperSourceMap  = viperrun.SourceMap
	ViperEmitResult = viperrun.EmitResult

	IncStore         = incstore.IncStore
	DefGraph         = incstore.DefGraph
	CachedProveEntry = incstore.CachedProveEntry
	ProveCacheStats  = incstore.ProveCacheStats
	cachedLin        = incstore.CachedLin
	cachedEndCall    = incstore.CachedEndCall
	cachedKeptClause = incstore.CachedKeptClause
	cachedFnEnd      = incstore.CachedFnEnd

	File              = ir.File
	Meaning           = ir.Meaning
	FnMeaning         = ir.FnMeaning
	CheckID           = ir.CheckID
	CheckNode         = ir.CheckNode
	CheckKind         = ir.CheckKind
	CheckKindInfo     = ir.CheckKindInfo
	CheckCategory     = ir.CheckCategory
	ArithMode         = ir.ArithMode
	DivModMode        = ir.DivModMode
	CastMode          = ir.CastMode
	CopyKind          = ir.CopyKind
	ElisionState      = ir.ElisionState
	elisionState      = ir.ElisionState
	ProofElisions     = ir.ProofElisions
	ProofElisionStats = ir.ProofElisionStats
	invKey            = ir.InvKey
	ruleKey           = ir.RuleKey
	settledBy         = ir.SettledBy
	stopGap           = ir.StopGap
	nopanicResult     = ir.NopanicResult
	endGap            = ir.EndGap
	endCall           = ir.EndCall
	callClause        = ir.CallClause
	fnEnd             = ir.FnEnd
	valueUse          = ir.ValueUse
	boundRefinement   = ir.BoundRefinement
	varRule           = ir.VarRule
	fnRules           = ir.FnRules
	rulePlan          = ir.RulePlan
	ruleParts         = ir.RuleParts
	rulePart          = ir.RulePart
	constKind         = ir.ConstKind
	constVal          = ir.ConstVal
	builtinSig        = ir.BuiltinSig
	builtinKind       = ir.BuiltinKind
)

const (
	ModeValue        = ast.ModeValue
	ModeBorrow       = ast.ModeBorrow
	ModeMut          = ast.ModeMut
	ModeSink         = ast.ModeSink
	sliceLit         = ast.SliceLit
	arrayLit         = ast.ArrayLit
	preludeOriginPkg = ast.PreludeOriginPkg

	elisionUnseen      = ir.ElisionUnseen
	elisionProven      = ir.ElisionProven
	elisionUnconfirmed = ir.ElisionUnconfirmed
	elisionUnsafe      = ir.ElisionUnsafe

	byNothing = ir.ByNothing
	byViperAt = ir.ByViperAt
	byViperFn = ir.ByViperFn

	ArithNone     = ir.ArithNone
	ArithChecked  = ir.ArithChecked
	ArithWrapping = ir.ArithWrapping
	ArithExact    = ir.ArithExact

	DivModNone     = ir.DivModNone
	DivChecked     = ir.DivChecked
	ModMinNeg1Zero = ir.ModMinNeg1Zero
	DivExact       = ir.DivExact
	ModExact       = ir.ModExact

	CastNone           = ir.CastNone
	CastIntWidening    = ir.CastIntWidening
	CastIntWrapping    = ir.CastIntWrapping
	CastFloatToIntZero = ir.CastFloatToIntZero
	CastIntToFloat     = ir.CastIntToFloat
	CastFloatToFloat   = ir.CastFloatToFloat
	CastExactFit       = ir.CastExactFit

	CheckInvalid             = ir.CheckInvalid
	CheckIntOverflow         = ir.CheckIntOverflow
	CheckDivZero             = ir.CheckDivZero
	CheckStructInvTooLarge   = ir.CheckStructInvTooLarge
	CheckStructInvDivZero    = ir.CheckStructInvDivZero
	CheckStructInvNarrow     = ir.CheckStructInvNarrow
	CheckShiftRange          = ir.CheckShiftRange
	CheckSliceBounds         = ir.CheckSliceBounds
	CheckStrBounds           = ir.CheckStrBounds
	CheckMakeSliceLen        = ir.CheckMakeSliceLen
	CheckSimdLoadU8x16       = ir.CheckSimdLoadU8x16
	CheckSimdLoadU8x32       = ir.CheckSimdLoadU8x32
	CheckSimdLoadF32x4       = ir.CheckSimdLoadF32x4
	CheckSimdLoadI32x4       = ir.CheckSimdLoadI32x4
	CheckSimdLoadStrU8x16    = ir.CheckSimdLoadStrU8x16
	CheckSimdLoadStrU8x32    = ir.CheckSimdLoadStrU8x32
	CheckSimdStoreU8x16      = ir.CheckSimdStoreU8x16
	CheckSimdStoreU8x32      = ir.CheckSimdStoreU8x32
	CheckSimdStoreF32x4      = ir.CheckSimdStoreF32x4
	CheckSimdStoreI32x4      = ir.CheckSimdStoreI32x4
	CheckNilRef              = ir.CheckNilRef
	CheckNilInterface        = ir.CheckNilInterface
	CheckNilFunc             = ir.CheckNilFunc
	CheckNilMutex            = ir.CheckNilMutex
	CheckMapGetMissing       = ir.CheckMapGetMissing
	CheckUninitializedEnum   = ir.CheckUninitializedEnum
	CheckInvalidEnumTag      = ir.CheckInvalidEnumTag
	CheckBorrowDouble        = ir.CheckBorrowDouble
	CheckBorrowRead          = ir.CheckBorrowRead
	CheckBorrowMutate        = ir.CheckBorrowMutate
	CheckAliasedRef          = ir.CheckAliasedRef
	CheckAliasedMut          = ir.CheckAliasedMut
	CheckRecursionLimit      = ir.CheckRecursionLimit
	CheckThreadStack         = ir.CheckThreadStack
	CheckRequires            = ir.CheckRequires
	CheckEnsures             = ir.CheckEnsures
	CheckLoopInvEntry        = ir.CheckLoopInvEntry
	CheckLoopInvBody         = ir.CheckLoopInvBody
	CheckStructRule          = ir.CheckStructRule
	CheckAssert              = ir.CheckAssert
	CheckAssertMsg           = ir.CheckAssertMsg
	CheckFallthroughReturn   = ir.CheckFallthroughReturn
	CheckPushNilSlice        = ir.CheckPushNilSlice
	CheckMapSetNilMap        = ir.CheckMapSetNilMap
	CheckIdMapNilMap         = ir.CheckIdMapNilMap
	CheckIdMapNilKey         = ir.CheckIdMapNilKey
	CheckIdMapAllocOverflow  = ir.CheckIdMapAllocOverflow
	CheckIdMapGrowthOverflow = ir.CheckIdMapGrowthOverflow
	CheckAllocNegSize        = ir.CheckAllocNegSize
	CheckAllocOverflow       = ir.CheckAllocOverflow
	CheckSliceAllocOverflow  = ir.CheckSliceAllocOverflow
	CheckSliceGrowthOverflow = ir.CheckSliceGrowthOverflow
	CheckMapGrowthOverflow   = ir.CheckMapGrowthOverflow
	CheckOutOfMemory         = ir.CheckOutOfMemory
	CheckSandboxMemLimit     = ir.CheckSandboxMemLimit
	CheckLeakDetected        = ir.CheckLeakDetected
	CheckThreadJoinInvalid   = ir.CheckThreadJoinInvalid
	CheckThreadSpawnFailed   = ir.CheckThreadSpawnFailed
	CheckSandboxThreadLimit  = ir.CheckSandboxThreadLimit
	CheckHandleInvalid       = ir.CheckHandleInvalid
	CheckChanCapacity        = ir.CheckChanCapacity
	CheckSendClosed          = ir.CheckSendClosed
	CheckCloseClosed         = ir.CheckCloseClosed
	CheckDeadlock            = ir.CheckDeadlock
	CheckArgsGetOOB          = ir.CheckArgsGetOOB
	CheckFileIOFail          = ir.CheckFileIOFail
	CheckSandboxSignalDenied = ir.CheckSandboxSignalDenied
	CheckSandboxEnvDenied    = ir.CheckSandboxEnvDenied
	CheckCapRuntime          = ir.CheckCapRuntime
	CheckNetRuntime          = ir.CheckNetRuntime
	CheckSandboxOS           = ir.CheckSandboxOS
	CheckCryptoRuntime       = ir.CheckCryptoRuntime
	CheckGpuRuntime          = ir.CheckGpuRuntime
	CheckSimRuntime          = ir.CheckSimRuntime

	builtinOpaque  = ir.BuiltinOpaque
	builtinPure    = ir.BuiltinPure
	builtinMutates = ir.BuiltinMutates

	inlineName = ir.InlineName
	valueName  = ir.ValueName
	useCall    = ir.UseCall
	useValue   = ir.UseValue

	weakCell    = checker.WeakCell
	weakNew     = checker.WeakNew
	weakGet     = checker.WeakGet
	zeroBuiltin = checker.ZeroBuiltin
)

var (
	builtinSigs     = ir.BuiltinSigs
	simdBuiltinSigs = ir.SimdBuiltinSigs()
	bigMinI8        = ir.BigMinI8
	bigMaxI8        = ir.BigMaxI8
	bigMinI16       = ir.BigMinI16
	bigMaxI16       = ir.BigMaxI16
	bigMinI32       = ir.BigMinI32
	bigMaxI32       = ir.BigMaxI32
	bigMinI64       = ir.BigMinI64
	bigMaxI64       = ir.BigMaxI64
	bigZero         = ir.BigZero
	bigMaxU8        = ir.BigMaxU8
	bigMaxU16       = ir.BigMaxU16
	bigMaxU32       = ir.BigMaxU32
	bigMaxU64       = ir.BigMaxU64
)

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// Leaf / IR / Incstore / Checker / Toolutil forwarding helpers.
func isSpecOnlyExpr(e Expr) bool { return ast.IsSpecOnlyExpr(e) }
func exprHasGhostRef(e Expr, funcs map[string]*FnDecl, ghostVars map[string]bool) bool {
	return ast.ExprHasGhostRef(e, funcs, ghostVars)
}
func exprHasOld(e Expr) bool                                { return ast.ExprHasOld(e) }
func visitExpr(e Expr, f func(Expr), fs func(Stmt))         { ast.VisitExpr(e, f, fs) }
func visitOwnExpr(e Expr, f func(Expr))                     { ast.VisitOwnExpr(e, f) }
func exprParts(e Expr, sub func(Expr))                      { ast.ExprParts(e, sub) }
func visitStmts(stmts []Stmt, f func(Expr), fs func(Stmt))  { ast.VisitStmts(stmts, f, fs) }
func stmtExprs(stmts []Stmt, sub func(Expr), fs func(Stmt)) { ast.StmtExprs(stmts, sub, fs) }
func exprBaseName(e Expr) string                            { return ast.ExprBaseName(e) }
func isIntType(name string) bool                            { return ast.IsIntType(name) }
func isNumType(name string) bool                            { return ast.IsNumType(name) }
func arrayDTypeParts(dt string) (string, string, bool)      { return ast.ArrayDTypeParts(dt) }
func parseArrayDType(dt string) (int64, string, bool)       { return ast.ParseArrayDType(dt) }
func containerElemKey(t TypeRef) string                     { return ast.ContainerElemKey(t) }
func mathBuiltinResultType(name string, argTypes ...string) (string, bool) {
	return ast.MathBuiltinResultType(name, argTypes...)
}
func isCapType(name string) bool      { return ast.IsCapType(name) }
func isVoid(t TypeRef) bool           { return ast.IsVoid(t) }
func formatTypeRef(ty TypeRef) string { return ast.FormatTypeRef(ty) }
func formatExprShort(e Expr) string   { return ast.FormatExprShort(e) }
func intLitFitsType(val int64, ty string) bool {
	return ast.IntLitFitsType(val, ty)
}
func isNarrowOrUnsignedInt(ty string) bool               { return ast.IsNarrowOrUnsignedInt(ty) }
func intBits(typ string) uint                            { return ast.IntBits(typ) }
func intFits(v *big.Int, typ string) bool                { return ast.IntFits(v, typ) }
func wrapInt(v *big.Int, typ string) *big.Int            { return ast.WrapInt(v, typ) }
func unify(a, b string) string                           { return ast.Unify(a, b) }
func arithType(l, r Expr, lt, rt string) string          { return ast.ArithType(l, r, lt, rt) }
func bitType(op string, l, r Expr, lt, rt string) string { return ast.BitType(op, l, r, lt, rt) }
func resolveBinArithType(op string, left, right Expr, lt, rt string) string {
	return ast.ResolveBinArithType(op, left, right, lt, rt)
}
func declaredBy(st Stmt, m map[string]bool)    { ast.DeclaredBy(st, m) }
func rootIdent(e Expr) *IdentExpr              { return ast.RootIdent(e) }
func cloneTypeRef(tr TypeRef) TypeRef          { return ast.CloneTypeRef(tr) }
func placePath(e Expr) ([]string, bool)        { return ast.PlacePath(e) }
func copyExpr(e Expr) Expr                     { return ast.CopyExpr(e) }
func copyStmt(s Stmt) Stmt                     { return ast.CopyStmt(s) }
func copyStmts(ss []Stmt) []Stmt               { return ast.CopyStmts(ss) }
func mapValTypeFromDType(dt string) TypeRef    { return ast.MapValTypeFromDType(dt) }
func rangeIndex(s *WhileStmt) (string, string) { return syntax.RangeIndex(s) }

func head(nm string) string                  { return names.Head(nm) }
func joinDiags(all []Diagnostic) *Diagnostic { return diag.JoinDiags(all) }
func exampleText(ce map[string]any) string   { return diag.ExampleText(ce) }

func solverEnv() []string { return toolutil.SolverEnv() }

func buildDefGraph(f *File) *DefGraph { return incstore.BuildDefGraph(f) }

func requireMeaning(f *File, tool string) (*Meaning, error) { return ir.RequireMeaning(f, tool) }
func newProofElisions(m *Meaning) *ProofElisions            { return ir.NewProofElisions(m) }
func funcMapHasMain(f *File) (*FnDecl, bool)                { return ir.FuncMapHasMain(f) }
func checkKindMsg(k CheckKind) string                       { return ir.CheckKindMsg(k) }
func checkKindInfo(k CheckKind) CheckKindInfo               { return ir.GetCheckKindInfo(k) }
func simdCheckKind(callee string) (CheckKind, bool)         { return ir.SimdCheckKind(callee) }
func isCastBuiltin(callee string) bool                      { return ir.IsCastBuiltin(callee) }
func isSignedIntType(t string) bool                         { return ir.IsSignedIntType(t) }
func rulesOf(f *File) *rulePlan                             { return ir.RulesOf(f) }
func ruleForm(e Expr, sd *StructDecl, user map[string]*FnDecl) (int, bool) {
	return ir.RuleForm(e, sd, user)
}
func hasIndex(e Expr) bool                           { return ir.HasIndex(e) }
func enclosing(e Expr, isRef func(Expr) bool) []Expr { return ir.Enclosing(e, isRef) }
func structRuleMsg(sd *StructDecl, fn string, line int) string {
	return ir.StructRuleMsg(sd, fn, line)
}
func isSimdType(name string) bool                    { return ir.IsSimdType(name) }
func simdLoadStoreWidth(callee string) (int64, bool) { return ir.SimdLoadStoreWidth(callee) }
func isSimdStoreBuiltin(callee string) bool          { return ir.IsSimdStoreBuiltin(callee) }
func isSimdBuiltin(name string) bool                 { return ir.IsSimdBuiltin(name) }
func enumHasZero(ed *EnumDecl) bool                  { return ir.EnumHasZero(ed) }
func typeRefHasZero(structs map[string]*StructDecl, enums map[string]*EnumDecl, ty TypeRef, seen map[string]bool) bool {
	return ir.TypeRefHasZero(structs, enums, ty, seen)
}
func builtinEffect(callee string) builtinKind    { return ir.BuiltinEffect(callee) }
func isCBuiltin(name string) bool                { return ir.IsCBuiltin(name) }
func isBuiltinName(name string) bool             { return ir.IsBuiltinName(name) }
func claimOf(e Expr) string                      { return ir.ClaimOf(e) }
func formatHiddenPromise(h HiddenPromise) string { return ir.FormatHiddenPromise(h) }
func litSig(fl *FnLitExpr) *FnDecl               { return ir.LitSig(fl) }
func typeParams(ty TypeRef) []Param              { return ir.TypeParams(ty) }
func typeSig(ty TypeRef) *FnDecl                 { return ir.TypeSig(ty) }
func diagAt(file string, sp Span, code, msg string) *Diagnostic {
	return ir.DiagAt(file, sp, code, msg)
}
func intTypeBigBounds(ty string) (lo, hi *big.Int, unsigned bool, ok bool) {
	return ir.IntTypeBigBounds(ty)
}
func isWideningIntCast(srcTy, dstTy string) bool    { return ir.IsWideningIntCast(srcTy, dstTy) }
func isFloatTy(ty string) bool                      { return ir.IsFloatTy(ty) }
func isNumTy(ty string) bool                        { return ir.IsNumTy(ty) }
func flipCmp(op string) string                      { return ir.FlipCmp(op) }
func forEachExpr(stmts []Stmt, f func(Expr))        { ir.ForEachExpr(stmts, f) }
func scalarType(name string) bool                   { return ir.ScalarType(name) }
func isNopanic(ct Contract) bool                    { return ir.IsNopanic(ct) }
func conjuncts(e Expr) []Expr                       { return ir.Conjuncts(e) }
func usedTemplates(f *File) map[*FnDecl]bool        { return ir.UsedTemplates(f) }
func collectFnGhostVars(fn *FnDecl) map[string]bool { return ir.CollectFnGhostVars(fn) }
func fnFirstDecreases(fn *FnDecl) Expr              { return ir.FnFirstDecreases(fn) }
func asksUncheckedByCode(fn *FnDecl, funcs map[string]*FnDecl) bool {
	return ir.AsksUncheckedByCode(fn, funcs)
}
func parseElemKeyToTypeRef(key string) TypeRef  { return ir.ParseElemKeyToTypeRef(key) }
func viperStructInvFn(structName string) string { return ir.ViperStructInvFn(structName) }
func isProofStmtCall(callee string) bool        { return ir.IsProofStmtCall(callee) }
func walkCalls(stmts []Stmt, f func(*CallExpr)) { ir.WalkCalls(stmts, f) }

func promiseParts(s *FnDecl, kind string) ([]Expr, []string, []bool) {
	return checker.PromiseParts(s, kind)
}
func isPureBuiltin(name string) bool          { return checker.IsPureBuiltin(name) }
func isKnownBuiltin(name string) bool         { return checker.IsKnownBuiltin(name) }
func hasBreak(stmts []Stmt) bool              { return checker.HasBreak(stmts) }
func hasDefer(stmts []Stmt) bool              { return checker.HasDefer(stmts) }
func ghostParam(fn *FnDecl) *Param            { return checker.GhostParam(fn) }
func sourceNames(s string) string             { return checker.SourceNames(s) }
func sourceType(name string) string           { return checker.SourceType(name) }
func sourceTypes(w string) string             { return checker.SourceTypes(w) }
func fileUsesArrays(f *File) bool             { return checker.FileUsesArrays(f) }
func messageText(s string) string             { return checker.MessageText(s) }
func withSourceNames[T any](v T) T            { return checker.WithSourceNames(v) }
func builtinType(word string) TypeRef         { return checker.BuiltinType(word) }
func hasOSMain(f *File) bool                  { return checker.HasOSMain(f) }
func isObjectCapBuiltin(name string) bool     { return checker.IsObjectCapBuiltin(name) }
func isAmbientImpureBuiltin(name string) bool { return checker.IsAmbientImpureBuiltin(name) }
func capMethodLookup(capName, method string, sp Span) (ir.CapMethodSpec, bool) {
	return ir.CapMethodLookup(capName, method, sp)
}
