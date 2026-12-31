package main

import (
	"aionc/internal/ir"
	"bytes"
	"math/big"
)

// Thin type aliases and forwarding wrappers bridging root `package main` to `aionc/internal/ir`.

type (
	File              = ir.File
	TypeEnv           = ir.TypeEnv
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
	ArithMeaning      = ir.ArithMeaning
	CastMeaning       = ir.CastMeaning
	SliceMeaning      = ir.SliceMeaning
	MapMeaning        = ir.MapMeaning
	CopyMeaning       = ir.CopyMeaning
	IndexMeaning      = ir.IndexMeaning
	RefMeaning        = ir.RefMeaning
	CallMeaning       = ir.CallMeaning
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
	errVar            = ir.ErrVar
	methodValue       = ir.MethodValue
	monoBoundCheck    = ir.MonoBoundCheck
	boundRefinement   = ir.BoundRefinement
	varRule           = ir.VarRule
	fnRules           = ir.FnRules
	rulePlan          = ir.RulePlan
	ruleParts         = ir.RuleParts
	rulePart          = ir.RulePart
	constKind         = ir.ConstKind
	constVal          = ir.ConstVal
	capMethodSpec     = ir.CapMethodSpec
	builtinSig        = ir.BuiltinSig
	builtinKind       = ir.BuiltinKind
)

const (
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

	CheckCatCore    = ir.CheckCatCore
	CheckCatRuntime = ir.CheckCatRuntime
	CheckCatDomain  = ir.CheckCatDomain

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

	elisionUnseen      = ir.ElisionUnseen
	elisionProven      = ir.ElisionProven
	elisionUnconfirmed = ir.ElisionUnconfirmed
	elisionUnsafe      = ir.ElisionUnsafe

	byNothing = ir.ByNothing
	byViperAt = ir.ByViperAt
	byViperFn = ir.ByViperFn

	ckInt   = ir.CKInt
	ckFloat = ir.CKFloat
	ckStr   = ir.CKStr
	ckBool  = ir.CKBool

	builtinOpaque  = ir.BuiltinOpaque
	builtinPure    = ir.BuiltinPure
	builtinMutates = ir.BuiltinMutates

	inlineName = ir.InlineName
	valueName  = ir.ValueName
	useCall    = ir.UseCall
	useValue   = ir.UseValue
)

var (
	builtinSigs     = ir.BuiltinSigs
	simdBuiltinSigs = ir.SimdBuiltinSigs()
	checkKindTable  = ir.CheckKindTable()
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

func newFile(path, pkg string) *File                        { return ir.NewFile(path, pkg) }
func newMeaning(f *File) *Meaning                           { return ir.NewMeaning(f) }
func requireMeaning(f *File, tool string) (*Meaning, error) { return ir.RequireMeaning(f, tool) }
func checkKindInfo(k CheckKind) CheckKindInfo               { return ir.GetCheckKindInfo(k) }
func checkKindMsg(k CheckKind) string                       { return ir.CheckKindMsg(k) }
func checkKindMsgsFor(pred func(CheckKindInfo) bool) []string {
	return ir.CheckKindMsgsFor(pred)
}
func simdCheckKind(callee string) (CheckKind, bool) { return ir.SimdCheckKind(callee) }
func emitCheckKindMacrosC(buf *bytes.Buffer, includeExact, includeSimd bool) {
	ir.EmitCheckKindMacrosC(buf, includeExact, includeSimd)
}
func formatCheckFailC(kind CheckKind, args ...any) string { return ir.FormatCheckFailC(kind, args...) }
func isCastBuiltin(callee string) bool                    { return ir.IsCastBuiltin(callee) }
func classifyCastMode(srcTy, dstTy string, exactMode bool) CastMode {
	return ir.ClassifyCastMode(srcTy, dstTy, exactMode)
}
func isSignedIntType(t string) bool              { return ir.IsSignedIntType(t) }
func refBaseOf(ty string) (string, bool)         { return ir.RefBaseOf(ty) }
func newProofElisions(m *Meaning) *ProofElisions { return ir.NewProofElisions(m) }
func funcMapHasMain(f *File) (*FnDecl, bool)     { return ir.FuncMapHasMain(f) }
func formatElisionReport(stats ProofElisionStats, asJSON bool) string {
	return ir.FormatElisionReport(stats, asJSON)
}

func rulesOf(f *File) *rulePlan           { return ir.RulesOf(f) }
func uncheckedRuleParts(f *File) []string { return ir.UncheckedRuleParts(f) }
func ruleForm(e Expr, sd *StructDecl, user map[string]*FnDecl) (int, bool) {
	return ir.RuleForm(e, sd, user)
}
func enclosing(e Expr, isRef func(Expr) bool) []Expr { return ir.Enclosing(e, isRef) }
func structRuleMsg(sd *StructDecl, fn string, line int) string {
	return ir.StructRuleMsg(sd, fn, line)
}

func floatText(v float64) string                          { return ir.FloatText(v) }
func negateFloatText(s string) string                     { return ir.NegateFloatText(s) }
func computedFloatText(v float64) string                  { return ir.ComputedFloatText(v) }
func constInt(v *big.Int, typ string) (constVal, string)  { return ir.ConstInt(v, typ) }
func constFloat(v float64, typ string) (constVal, string) { return ir.ConstFloat(v, typ) }
func parseFloat32Text(text string) (float32, bool)        { return ir.ParseFloat32Text(text) }
func floatLiteral(e Expr) float64                         { return ir.FloatLiteral(e) }
func evalConst(e Expr, env map[string]constVal, iotaVal int64, _ any) (constVal, string) {
	return ir.EvalConst(e, env, iotaVal)
}
func evalConstExpr(e Expr, env map[string]constVal, iotaVal int64, allow bool) (constVal, bool, string) {
	return ir.EvalConstExpr(e, env, iotaVal, allow)
}
func resolveConsts(f *File) *Diagnostic { return ir.ResolveConsts(f) }

func isCapManagedRC(ty string) bool { return ir.IsCapManagedRC(ty) }
func capCType(ty string) string     { return ir.CapCType(ty) }
func capMethodLookup(capName, method string, sp Span) (capMethodSpec, bool) {
	return ir.CapMethodLookup(capName, method, sp)
}
func capTicketForBuiltin(name string) string { return ir.CapTicketForBuiltin(name) }

func isSimdType(name string) bool                    { return ir.IsSimdType(name) }
func simdLoadStoreWidth(callee string) (int64, bool) { return ir.SimdLoadStoreWidth(callee) }
func isSimdStoreBuiltin(callee string) bool          { return ir.IsSimdStoreBuiltin(callee) }
func isSimdBuiltin(name string) bool                 { return ir.IsSimdBuiltin(name) }

func viperFullTypeKey(t TypeRef) string { return ir.ViperFullTypeKey(t) }
func enumHasZero(ed *EnumDecl) bool     { return ir.EnumHasZero(ed) }
func typeRefHasZero(structs map[string]*StructDecl, enums map[string]*EnumDecl, ty TypeRef, seen map[string]bool) bool {
	return ir.TypeRefHasZero(structs, enums, ty, seen)
}
func enumValidFn(ty string) string { return ir.EnumValidFn(ty) }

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
func sanitizeCIdent(s string) string                  { return ir.SanitizeCIdent(s) }
func fnSigKey(paramTys []string, retTy string) string { return ir.FnSigKey(paramTys, retTy) }
func parseFnSig(ty string) ([]string, string)         { return ir.ParseFnSig(ty) }
func lossyDType(t TypeRef) bool                       { return ir.LossyDType(t) }
func valTy(t TypeRef) string                          { return ir.ValTy(t) }
func cStrLit(s string) string                         { return ir.CStrLit(s) }
func arrayValTyParts(ty string) (int64, string, bool) { return ir.ArrayValTyParts(ty) }
func arrCType(ty string) string                       { return ir.ArrCType(ty) }
func holdsFunc(t TypeRef) bool                        { return ir.HoldsFunc(t) }
func formatParamType(t TypeRef) string                { return ir.FormatParamType(t) }
func formatTypeRefShort(t TypeRef) string             { return ir.FormatTypeRefShort(t) }
func typeSourceSpell(ty TypeRef) string               { return ir.TypeSourceSpell(ty) }
func notGenericText(name string, targs []TypeRef) string {
	return ir.NotGenericText(name, targs)
}
func intTypeBigBounds(ty string) (lo, hi *big.Int, unsigned bool, ok bool) {
	return ir.IntTypeBigBounds(ty)
}
func isWideningIntCast(srcTy, dstTy string) bool { return ir.IsWideningIntCast(srcTy, dstTy) }
func isNumTy(ty string) bool                     { return ir.IsNumTy(ty) }
func f64Holds(e Expr, ty string) bool            { return ir.F64Holds(e, ty) }
func flipCmp(op string) string                   { return ir.FlipCmp(op) }
func runtimeDecls(stmts []Stmt) map[string]bool  { return ir.RuntimeDecls(stmts) }
func forEachExpr(stmts []Stmt, f func(Expr))     { ir.ForEachExpr(stmts, f) }

var (
	cABIReservedNames     = ir.CABIReservedNames
	cABIReservedTypeNames = ir.CABIReservedTypeNames
	sqliteBuiltins        = ir.SqliteBuiltins
)

type sqliteBuiltinSpec = ir.SqliteBuiltinSpec

func isSqliteBuiltin(name string) bool           { return ir.IsSqliteBuiltin(name) }
func sqliteTypeRef(kind string, sp Span) TypeRef { return ir.SqliteTypeRef(kind, sp) }
func fileUsesSqlite(f *File) bool                { return ir.FileUsesSqlite(f, isStdSqliteFile) }

func isCABIReservedTypeName(name string) bool   { return ir.IsCABIReservedTypeName(name) }
func isCABIPrim(name string) bool               { return ir.IsCABIPrim(name) }
func cExportsInFile(f *File) []*FnDecl          { return ir.CExportsInFile(f) }
func hasUnconditionalNopanic(fn *FnDecl) bool   { return ir.HasUnconditionalNopanic(fn) }
func isProofStmtCall(callee string) bool        { return ir.IsProofStmtCall(callee) }
func isMutHandleParam(p Param, ty string) bool  { return ir.IsMutHandleParam(p, ty) }
func isStructPtr(ty string) bool                { return ir.IsStructPtr(ty) }
func keySliceTy(kt string) string               { return ir.KeySliceTy(kt) }
func isWideOrInt(t string) bool                 { return ir.IsWideOrInt(t) }
func scalarType(name string) bool               { return ir.ScalarType(name) }
func isNopanic(ct Contract) bool                { return ir.IsNopanic(ct) }
func conjuncts(e Expr) []Expr                   { return ir.Conjuncts(e) }
func walkExprCalls(e Expr, f func(*CallExpr))   { ir.WalkExprCalls(e, f) }
func walkCalls(stmts []Stmt, f func(*CallExpr)) { ir.WalkCalls(stmts, f) }
func walkRuntimeCalls(stmts []Stmt, funcs map[string]*FnDecl, f func(*CallExpr)) {
	ir.WalkRuntimeCalls(stmts, funcs, f)
}
func usedTemplates(f *File) map[*FnDecl]bool        { return ir.UsedTemplates(f) }
func collectFnGhostVars(fn *FnDecl) map[string]bool { return ir.CollectFnGhostVars(fn) }
func fnFirstDecreases(fn *FnDecl) Expr              { return ir.FnFirstDecreases(fn) }
func asksUncheckedByCode(fn *FnDecl, funcs map[string]*FnDecl) bool {
	return ir.AsksUncheckedByCode(fn, funcs)
}
func splitMapKeyVal(dtype string) (string, string) { return ir.SplitMapKeyVal(dtype) }
func parseElemKeyToTypeRef(key string) TypeRef     { return ir.ParseElemKeyToTypeRef(key) }
func viperSanitizeRaw(s string) string             { return ir.ViperSanitizeRaw(s) }
func viperStructInvFn(structName string) string    { return ir.ViperStructInvFn(structName) }
func hasIndex(e Expr) bool                         { return ir.HasIndex(e) }
func walkIdentRefs(stmts []Stmt, f func(string))   { ir.WalkIdentRefs(stmts, f) }
