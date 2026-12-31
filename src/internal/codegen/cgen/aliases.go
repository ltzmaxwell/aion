package cgen

import (
	"bytes"
	"context"
	"math/big"
	"os"
	"sort"
	"sync"

	"aionc/internal/ast"
	"aionc/internal/checker"
	"aionc/internal/cruntime"
	"aionc/internal/diag"
	"aionc/internal/gpu"
	"aionc/internal/incstore"
	"aionc/internal/ir"
	"aionc/internal/names"
	"aionc/internal/prover"
	"aionc/internal/sandbox"
	"aionc/internal/toolutil"
)

// Internal aliases to leaf/IR/checker/prover/incstore/gpu/cruntime packages so moved cgen files stay verbatim.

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

	CompilerConfig = toolutil.CompilerConfig
	openSSLConfig  = toolutil.OpenSSLConfig
	SandboxPolicy  = sandbox.Policy
	SSAModule      = gpu.SSAModule

	File              = ir.File
	TypeEnv           = ir.TypeEnv
	Meaning           = ir.Meaning
	FnMeaning         = ir.FnMeaning
	CheckID           = ir.CheckID
	CheckNode         = ir.CheckNode
	CheckKind         = ir.CheckKind
	ArithMode         = ir.ArithMode
	DivModMode        = ir.DivModMode
	CastMode          = ir.CastMode
	CopyKind          = ir.CopyKind
	ElisionState      = ir.ElisionState
	ProofElisions     = ir.ProofElisions
	ProofElisionStats = ir.ProofElisionStats
	invKey            = ir.InvKey
	ruleKey           = ir.RuleKey
	varRule           = ir.VarRule
	fnRules           = ir.FnRules
	rulePlan          = ir.RulePlan
	ruleParts         = ir.RuleParts
	rulePart          = ir.RulePart
	constVal          = ir.ConstVal
	builtinKind       = ir.BuiltinKind
	capMethodSpec     = ir.CapMethodSpec
	sqliteBuiltinSpec = ir.SqliteBuiltinSpec
)

const (
	harnessMainName = "aion_test_main"
	ownMainName     = "main__prog"

	ModeValue        = ast.ModeValue
	ModeBorrow       = ast.ModeBorrow
	ModeMut          = ast.ModeMut
	ModeSink         = ast.ModeSink
	sliceLit         = ast.SliceLit
	arrayLit         = ast.ArrayLit
	preludeOriginPkg = ast.PreludeOriginPkg

	aionCRuntimeHeader       = cruntime.Header
	aionCSysRuntime          = cruntime.Sys
	aionCNetRuntime          = cruntime.Net
	aionCNetUnixRuntime      = cruntime.NetUnix
	aionCNetAddrClass        = cruntime.NetAddrClass
	aionCThreadsRuntime      = cruntime.Threads
	aionCCapsRuntime         = cruntime.Caps
	aionCCryptoRuntime       = cruntime.Crypto
	aionCTlsOpenSSLRuntime   = cruntime.TlsOpenSSL
	aionCGPURuntime          = cruntime.GPU
	aionCSimRuntime          = cruntime.Sim
	aionCSimdRuntime         = cruntime.Simd
	aionCSimdI32SliceHelpers = cruntime.SimdI32SliceHelpers
	aionCSandboxOSRuntime    = cruntime.SandboxOS
	aionCSqliteRuntime       = cruntime.Sqlite
	wideRuntimeC             = cruntime.Wide
	aionMetalObjCRuntime     = gpu.MetalObjCRuntime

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

	CopyNone     = ir.CopyNone
	CopySliceCoW = ir.CopySliceCoW
	CopyMapCoW   = ir.CopyMapCoW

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

	elisionProven = ir.ElisionProven

	ckInt   = ir.CKInt
	ckFloat = ir.CKFloat
	ckStr   = ir.CKStr
	ckBool  = ir.CKBool

	builtinOpaque  = ir.BuiltinOpaque
	builtinPure    = ir.BuiltinPure
	builtinMutates = ir.BuiltinMutates

	weakCell      = checker.WeakCell
	weakNew       = checker.WeakNew
	weakGet       = checker.WeakGet
	zeroBuiltin   = checker.ZeroBuiltin
	maxArrayBytes = checker.MaxArrayBytes
)

var (
	builtinSigs       = ir.BuiltinSigs
	simdBuiltinSigs   = ir.SimdBuiltinSigs()
	checkKindTable    = ir.CheckKindTable()
	cABIReservedNames = ir.CABIReservedNames
	sqliteBuiltins    = ir.SqliteBuiltins
	capArgs           = checker.CapArgs
)

// Leaf / Toolutil / GPU / Incstore / IR / Checker / Prover forwarding helpers.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func ctxCompilerConfig(ctx context.Context) CompilerConfig { return toolutil.CtxCompilerConfig(ctx) }
func ctxNoCache(ctx context.Context) bool                  { return toolutil.CtxNoCache(ctx) }
func resolveOpenSSLConfig() (openSSLConfig, error)         { return toolutil.ResolveOpenSSLConfig() }
func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	return toolutil.WriteFileAtomic(dst, data, perm)
}
func writeToolchainEnvHash(h interface{ Write([]byte) (int, error) }) {
	toolutil.WriteToolchainEnvHash(h)
}

func ensureRuntimePCH(ctx context.Context, cc string, flags []string, prelude string, cacheRoot string) (string, error) {
	return incstore.EnsureRuntimePCH(ctx, cc, flags, prelude, cacheRoot)
}
func ccVersion(cc string) string        { return incstore.CCVersion(cc) }
func getPCHLock(key string) *sync.Mutex { return incstore.GetPCHLock(key) }

func buildSSAModule(f *File) *SSAModule      { return gpu.BuildSSAModule(&f.File) }
func emitMetalFromSSA(mod *SSAModule) string { return gpu.EmitMetalFromSSA(mod) }
func emitCUDAFromSSA(mod *SSAModule) string  { return gpu.EmitCUDAFromSSA(mod) }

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
func isCapType(name string) bool                            { return ast.IsCapType(name) }
func isVoid(t TypeRef) bool                                 { return ast.IsVoid(t) }
func formatTypeRef(ty TypeRef) string                       { return ast.FormatTypeRef(ty) }
func formatExprShort(e Expr) string                         { return ast.FormatExprShort(e) }
func intLitFitsType(val int64, ty string) bool              { return ast.IntLitFitsType(val, ty) }
func isNarrowOrUnsignedInt(ty string) bool                  { return ast.IsNarrowOrUnsignedInt(ty) }
func intBits(typ string) uint                               { return ast.IntBits(typ) }
func intFits(v *big.Int, typ string) bool                   { return ast.IntFits(v, typ) }
func wrapInt(v *big.Int, typ string) *big.Int               { return ast.WrapInt(v, typ) }
func unify(a, b string) string                              { return ast.Unify(a, b) }
func arithType(l, r Expr, lt, rt string) string             { return ast.ArithType(l, r, lt, rt) }
func bitType(op string, l, r Expr, lt, rt string) string    { return ast.BitType(op, l, r, lt, rt) }
func resolveBinArithType(op string, left, right Expr, lt, rt string) string {
	return ast.ResolveBinArithType(op, left, right, lt, rt)
}
func arrayDTypeParts(dt string) (string, string, bool)  { return ast.ArrayDTypeParts(dt) }
func parseArrayDType(dt string) (int64, string, bool)   { return ast.ParseArrayDType(dt) }
func mapValTypeFromDType(dt string) TypeRef             { return ast.MapValTypeFromDType(dt) }
func parseContainerElemKey(key string, sp Span) TypeRef { return ast.ParseContainerElemKey(key, sp) }
func mathBuiltinResultType(name string, argTypes ...string) (string, bool) {
	return ast.MathBuiltinResultType(name, argTypes...)
}
func isFloatLit(e Expr) bool                { return ast.IsFloatLit(e) }
func isPureLiteral(e Expr) bool             { return ast.IsPureLiteral(e) }
func declaredBy(st Stmt, m map[string]bool) { ast.DeclaredBy(st, m) }
func rootIdent(e Expr) *IdentExpr           { return ast.RootIdent(e) }
func cloneTypeRef(tr TypeRef) TypeRef       { return ast.CloneTypeRef(tr) }
func placePath(e Expr) ([]string, bool)     { return ast.PlacePath(e) }
func copyExpr(e Expr) Expr                  { return ast.CopyExpr(e) }
func copyStmt(s Stmt) Stmt                  { return ast.CopyStmt(s) }
func copyStmts(ss []Stmt) []Stmt            { return ast.CopyStmts(ss) }

func head(nm string) string { return names.Head(nm) }

func requireMeaning(f *File, tool string) (*Meaning, error) { return ir.RequireMeaning(f, tool) }
func emitCheckKindMacrosC(buf *bytes.Buffer, includeExact, includeSimd bool) {
	ir.EmitCheckKindMacrosC(buf, includeExact, includeSimd)
}
func formatCheckFailC(kind CheckKind, args ...any) string { return ir.FormatCheckFailC(kind, args...) }
func checkKindMsg(k CheckKind) string                     { return ir.CheckKindMsg(k) }
func simdCheckKind(callee string) (CheckKind, bool)       { return ir.SimdCheckKind(callee) }
func isCastBuiltin(callee string) bool                    { return ir.IsCastBuiltin(callee) }
func isSignedIntType(t string) bool                       { return ir.IsSignedIntType(t) }
func refBaseOf(ty string) (string, bool)                  { return ir.RefBaseOf(ty) }
func rulesOf(f *File) *rulePlan                           { return ir.RulesOf(f) }
func enclosing(e Expr, isRef func(Expr) bool) []Expr      { return ir.Enclosing(e, isRef) }
func structRuleMsg(sd *StructDecl, fn string, line int) string {
	return ir.StructRuleMsg(sd, fn, line)
}
func enumHasZero(ed *EnumDecl) bool { return ir.EnumHasZero(ed) }
func typeRefHasZero(structs map[string]*StructDecl, enums map[string]*EnumDecl, ty TypeRef, seen map[string]bool) bool {
	return ir.TypeRefHasZero(structs, enums, ty, seen)
}
func enumValidFn(ty string) string                    { return ir.EnumValidFn(ty) }
func isCapManagedRC(ty string) bool                   { return ir.IsCapManagedRC(ty) }
func capCType(ty string) string                       { return ir.CapCType(ty) }
func isSimdType(name string) bool                     { return ir.IsSimdType(name) }
func simdLoadStoreWidth(callee string) (int64, bool)  { return ir.SimdLoadStoreWidth(callee) }
func isSimdStoreBuiltin(callee string) bool           { return ir.IsSimdStoreBuiltin(callee) }
func isSimdBuiltin(name string) bool                  { return ir.IsSimdBuiltin(name) }
func builtinEffect(callee string) builtinKind         { return ir.BuiltinEffect(callee) }
func isCBuiltin(name string) bool                     { return ir.IsCBuiltin(name) }
func isBuiltinName(name string) bool                  { return ir.IsBuiltinName(name) }
func sanitizeCIdent(s string) string                  { return ir.SanitizeCIdent(s) }
func fnSigKey(paramTys []string, retTy string) string { return ir.FnSigKey(paramTys, retTy) }
func parseFnSig(ty string) ([]string, string)         { return ir.ParseFnSig(ty) }
func valTy(t TypeRef) string                          { return ir.ValTy(t) }
func cStrLit(s string) string                         { return ir.CStrLit(s) }
func arrayValTyParts(ty string) (int64, string, bool) { return ir.ArrayValTyParts(ty) }
func arrCType(ty string) string                       { return ir.ArrCType(ty) }
func isFloatTy(ty string) bool                        { return ir.IsFloatTy(ty) }
func isNumTy(ty string) bool                          { return ir.IsNumTy(ty) }
func f64Holds(e Expr, ty string) bool                 { return ir.F64Holds(e, ty) }
func flipCmp(op string) string                        { return ir.FlipCmp(op) }
func runtimeDecls(stmts []Stmt) map[string]bool       { return ir.RuntimeDecls(stmts) }
func scalarType(name string) bool                     { return ir.ScalarType(name) }
func isNopanic(ct Contract) bool                      { return ir.IsNopanic(ct) }
func conjuncts(e Expr) []Expr                         { return ir.Conjuncts(e) }
func isCABIPrim(name string) bool                     { return ir.IsCABIPrim(name) }
func cExportsInFile(f *File) []*FnDecl                { return ir.CExportsInFile(f) }
func isProofStmtCall(callee string) bool              { return ir.IsProofStmtCall(callee) }
func isMutHandleParam(p Param, ty string) bool        { return ir.IsMutHandleParam(p, ty) }
func isStructPtr(ty string) bool                      { return ir.IsStructPtr(ty) }
func keySliceTy(kt string) string                     { return ir.KeySliceTy(kt) }
func isWideOrInt(t string) bool                       { return ir.IsWideOrInt(t) }
func walkExprCalls(e Expr, f func(*CallExpr))         { ir.WalkExprCalls(e, f) }
func walkCalls(stmts []Stmt, f func(*CallExpr))       { ir.WalkCalls(stmts, f) }
func walkRuntimeCalls(stmts []Stmt, funcs map[string]*FnDecl, f func(*CallExpr)) {
	ir.WalkRuntimeCalls(stmts, funcs, f)
}
func collectFnGhostVars(fn *FnDecl) map[string]bool { return ir.CollectFnGhostVars(fn) }
func hasIndex(e Expr) bool                          { return ir.HasIndex(e) }
func fileUsesSqlite(f *File) bool                   { return ir.FileUsesSqlite(f, isStdSqliteFile) }
func floatLiteral(e Expr) float64                   { return ir.FloatLiteral(e) }
func parseFloat32Text(text string) (float32, bool)  { return ir.ParseFloat32Text(text) }
func floatText(v float64) string                    { return ir.FloatText(v) }
func evalConstExpr(e Expr, env map[string]constVal, iotaVal int64, allow bool) (constVal, bool, string) {
	return ir.EvalConstExpr(e, env, iotaVal, allow)
}
func isWideningIntCast(srcTy, dstTy string) bool { return ir.IsWideningIntCast(srcTy, dstTy) }
func funcMapHasMain(f *File) (*FnDecl, bool)     { return ir.FuncMapHasMain(f) }
func lossyDType(t TypeRef) bool                  { return ir.LossyDType(t) }
func intTypeBigBounds(ty string) (lo, hi *big.Int, unsigned bool, ok bool) {
	return ir.IntTypeBigBounds(ty)
}

func sourceNames(s string) string         { return checker.SourceNames(s) }
func messageText(s string) string         { return checker.MessageText(s) }
func fileUsesArrays(f *File) bool         { return checker.FileUsesArrays(f) }
func typeRefContainsArray(t TypeRef) bool { return checker.TypeRefContainsArray(t) }
func typeRefExactEqual(a, b TypeRef) bool { return checker.TypeRefExactEqual(a, b) }
func ghostParam(fn *FnDecl) *Param        { return checker.GhostParam(fn) }
func hasDefer(stmts []Stmt) bool          { return checker.HasDefer(stmts) }
func isPureBuiltin(name string) bool      { return checker.IsPureBuiltin(name) }
func isPublic(name string) bool           { return checker.IsPublic(name) }
func sourceType(name string) string       { return checker.SourceType(name) }
func plainTypeName(name string) string    { return checker.PlainTypeName(name) }
func longTypeName(name string) string     { return checker.LongTypeName(name) }
func isScalarKey(name string) bool        { return checker.IsScalarKey(name) }
func ifaceNeedsRef(funcs map[string]*FnDecl, sn string, id *InterfaceDecl) (*FnDecl, string) {
	return checker.IfaceNeedsRef(funcs, sn, id)
}

func collectAssigned(stmts []Stmt, out map[string]bool)      { prover.CollectAssigned(stmts, out) }
func collectByRefCaptures(stmts []Stmt, out map[string]bool) { prover.CollectByRefCaptures(stmts, out) }
func nonNegBitMask(e Expr) (int64, bool)                     { return prover.NonNegBitMask(e) }
func isVoidFn(fn *FnDecl) bool                               { return prover.IsVoidFn(fn) }
func isFloatType(name string) bool                           { return prover.IsFloatType(name) }
func refuseNopanic(f *File) *Diagnostic                      { return prover.RefuseNopanic(f) }
func unjudgedNopanic(f *File) string                         { return prover.UnjudgedNopanic(f) }
