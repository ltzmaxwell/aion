package checker

import (
	"bytes"
	"math/big"
	"reflect"

	"aionc/internal/ast"
	"aionc/internal/cert"
	"aionc/internal/diag"
	"aionc/internal/incstore"
	"aionc/internal/ir"
	"aionc/internal/names"
	"aionc/internal/sandbox"
	"aionc/internal/syntax"
)

// Internal aliases to leaf/IR packages so moved checker files stay verbatim.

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

	SandboxPolicy = sandbox.Policy
	HiddenPromise = cert.HiddenPromise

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
	ProofElisions     = ir.ProofElisions
	ProofElisionStats = ir.ProofElisionStats
	invKey            = ir.InvKey
	ruleKey           = ir.RuleKey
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
	sqliteBuiltinSpec = ir.SqliteBuiltinSpec
	TokenKind         = syntax.TokenKind
	Token             = syntax.Token
)

const (
	TokEOF              = syntax.TokEOF
	TokIdent            = syntax.TokIdent
	TokInt              = syntax.TokInt
	TokFloat            = syntax.TokFloat
	TokString           = syntax.TokString
	TokAt               = syntax.TokAt
	TokLParen           = syntax.TokLParen
	TokRParen           = syntax.TokRParen
	TokLBrace           = syntax.TokLBrace
	TokRBrace           = syntax.TokRBrace
	TokLBracket         = syntax.TokLBracket
	TokRBracket         = syntax.TokRBracket
	TokComma            = syntax.TokComma
	TokColon            = syntax.TokColon
	TokColonAssign      = syntax.TokColonAssign
	TokOpAssign         = syntax.TokOpAssign
	TokDot              = syntax.TokDot
	TokSemi             = syntax.TokSemi
	TokArrow            = syntax.TokArrow
	TokFatArrow         = syntax.TokFatArrow
	TokPlus             = syntax.TokPlus
	TokPlusPlus         = syntax.TokPlusPlus
	TokMinus            = syntax.TokMinus
	TokMinusMinus       = syntax.TokMinusMinus
	TokStar             = syntax.TokStar
	TokSlash            = syntax.TokSlash
	TokPercent          = syntax.TokPercent
	TokAssign           = syntax.TokAssign
	TokEq               = syntax.TokEq
	TokNeq              = syntax.TokNeq
	TokLt               = syntax.TokLt
	TokLe               = syntax.TokLe
	TokGt               = syntax.TokGt
	TokGe               = syntax.TokGe
	TokAnd              = syntax.TokAnd
	TokOr               = syntax.TokOr
	TokBang             = syntax.TokBang
	TokBitAnd           = syntax.TokBitAnd
	TokBitOr            = syntax.TokBitOr
	TokBitXor           = syntax.TokBitXor
	TokShl              = syntax.TokShl
	TokShr              = syntax.TokShr
	TokImplies          = syntax.TokImplies
	TokQuestion         = syntax.TokQuestion
	TokQuestionQuestion = syntax.TokQuestionQuestion
	TokBad              = syntax.TokBad
	maxParseDepth       = syntax.MaxParseDepth

	ModeValue        = ast.ModeValue
	ModeBorrow       = ast.ModeBorrow
	ModeMut          = ast.ModeMut
	ModeSink         = ast.ModeSink
	sliceLit         = ast.SliceLit
	arrayLit         = ast.ArrayLit
	preludeOriginPkg = ast.PreludeOriginPkg
	resultsName      = syntax.ResultsName

	ckInt   = ir.CKInt
	ckFloat = ir.CKFloat
	ckStr   = ir.CKStr
	ckBool  = ir.CKBool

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

	builtinOpaque  = ir.BuiltinOpaque
	builtinPure    = ir.BuiltinPure
	builtinMutates = ir.BuiltinMutates

	inlineName = ir.InlineName
	valueName  = ir.ValueName
	useCall    = ir.UseCall
	useValue   = ir.UseValue
)

var (
	builtinSigs       = ir.BuiltinSigs
	simdBuiltinSigs   = ir.SimdBuiltinSigs()
	cABIReservedNames = ir.CABIReservedNames
	sqliteBuiltins    = ir.SqliteBuiltins
)

// Syntax / AST / Names / Diag / Incstore / IR forwarding helpers.
func parseFile(path, src string) (*File, *Diagnostic) {
	af, err := syntax.ParseFile(path, src)
	if err != nil {
		return nil, err
	}
	return &File{File: *af}, nil
}
func formatAionSource(filename, src string) (string, *Diagnostic) {
	return syntax.FormatSource(filename, src)
}
func lex(src string) []Token                                   { return syntax.Lex(src) }
func methodName(recv TypeRef, name string) string              { return syntax.MethodName(recv, name) }
func sliceOf(base string, x, lo, hi Expr, sp Span) Expr        { return syntax.SliceOf(base, x, lo, hi, sp) }
func makeCallee(t TypeRef) string                              { return syntax.MakeCallee(t) }
func rangeIndex(s *WhileStmt) (string, string)                 { return syntax.RangeIndex(s) }
func resultsType(rets []TypeRef, sp Span) TypeRef              { return syntax.ResultsType(rets, sp) }
func resultField(i int) string                                 { return syntax.ResultField(i) }
func resultsTemplate(name string) *StructDecl                  { return syntax.ResultsTemplate(name) }
func packed(ty TypeRef, vals []Expr, sp Span) Expr             { return syntax.Packed(ty, vals, sp) }
func resultsOf(ss map[string]*StructDecl, t TypeRef) []TypeRef { return syntax.ResultsOf(ss, t) }
func isBuiltinType(name string) bool                           { return syntax.IsBuiltinType(name) }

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
func innerKey(t TypeRef) string                             { return ast.InnerKey(t) }
func parseContainerElemKey(key string, sp Span) TypeRef     { return ast.ParseContainerElemKey(key, sp) }
func formatArrayTypeRef(t TypeRef, fmtElem func(TypeRef) string) string {
	return ast.FormatArrayTypeRef(t, fmtElem)
}
func mapValTypeFromDType(mapDType string) TypeRef { return ast.MapValTypeFromDType(mapDType) }
func formatTypeRef(ty TypeRef) string             { return ast.FormatTypeRef(ty) }
func opLevel(op string) int                       { return ast.OpLevel(op) }
func goBitArithPrec(op string) int                { return ast.GoBitArithPrec(op) }
func precConflict(parent, child string, isRight bool) bool {
	return ast.PrecConflict(parent, child, isRight)
}
func formatExprShort(e Expr) string { return ast.FormatExprShort(e) }
func intLitFitsType(val int64, ty string) bool {
	return ast.IntLitFitsType(val, ty)
}
func isNarrowOrUnsignedInt(ty string) bool { return ast.IsNarrowOrUnsignedInt(ty) }
func intBits(typ string) uint              { return ast.IntBits(typ) }
func intFits(v *big.Int, typ string) bool  { return ast.IntFits(v, typ) }
func wrapInt(v *big.Int, typ string) *big.Int {
	return ast.WrapInt(v, typ)
}
func intToFloat(n *big.Int, typ string) float64 { return ast.IntToFloat(n, typ) }
func floatHolds(n *big.Int, typ string) bool    { return ast.FloatHolds(n, typ) }
func mathBuiltinResultType(name string, argTypes ...string) (string, bool) {
	return ast.MathBuiltinResultType(name, argTypes...)
}
func unify(a, b string) string                  { return ast.Unify(a, b) }
func arithType(l, r Expr, lt, rt string) string { return ast.ArithType(l, r, lt, rt) }
func bitType(op string, l, r Expr, lt, rt string) string {
	return ast.BitType(op, l, r, lt, rt)
}
func resolveBinArithType(op string, left, right Expr, lt, rt string) string {
	return ast.ResolveBinArithType(op, left, right, lt, rt)
}
func isCapType(name string) bool                        { return ast.IsCapType(name) }
func isVoid(t TypeRef) bool                             { return ast.IsVoid(t) }
func isFloatMixIntLit(e Expr) bool                      { return ast.IsFloatMixIntLit(e) }
func isFloatLit(e Expr) bool                            { return ast.IsFloatLit(e) }
func isPureLiteral(e Expr) bool                         { return ast.IsPureLiteral(e) }
func declaredBy(st Stmt, m map[string]bool)             { ast.DeclaredBy(st, m) }
func rootIdent(e Expr) *IdentExpr                       { return ast.RootIdent(e) }
func cloneTypeRef(tr TypeRef) TypeRef                   { return ast.CloneTypeRef(tr) }
func placePath(e Expr) ([]string, bool)                 { return ast.PlacePath(e) }
func walkTree(v reflect.Value, f func(reflect.Value))   { ast.WalkTree(v, f) }
func replaceExprs(v reflect.Value, f func(Expr) Expr)   { ast.ReplaceExprs(v, f) }
func replaceStmts(v reflect.Value, f func(Stmt) []Stmt) { ast.ReplaceStmts(v, f) }
func copyExpr(e Expr) Expr                              { return ast.CopyExpr(e) }
func copyStmt(s Stmt) Stmt                              { return ast.CopyStmt(s) }
func copyStmts(ss []Stmt) []Stmt                        { return ast.CopyStmts(ss) }

func head(nm string) string            { return names.Head(nm) }
func wordSet(s string) map[string]bool { return names.WordSet(s) }

func joinDiags(all []Diagnostic) *Diagnostic { return diag.JoinDiags(all) }

func writeCanonExprParams(buf *bytes.Buffer, e Expr, params map[string]string) {
	incstore.WriteCanonExprParams(buf, e, params)
}

func newFile(path, pkg string) *File          { return ir.NewFile(path, pkg) }
func newMeaning(f *File) *Meaning             { return ir.NewMeaning(f) }
func floatText(v float64) string              { return ir.FloatText(v) }
func negateFloatText(s string) string         { return ir.NegateFloatText(s) }
func computedFloatText(v float64) string      { return ir.ComputedFloatText(v) }
func builtinEffect(callee string) builtinKind { return ir.BuiltinEffect(callee) }
func capMethodLookup(capType, method string, sp Span) (capMethodSpec, bool) {
	return ir.CapMethodLookup(capType, method, sp)
}
func capTicketForBuiltin(name string) string         { return ir.CapTicketForBuiltin(name) }
func isSimdType(name string) bool                    { return ir.IsSimdType(name) }
func isSimdBuiltin(name string) bool                 { return ir.IsSimdBuiltin(name) }
func isSimdStoreBuiltin(name string) bool            { return ir.IsSimdStoreBuiltin(name) }
func simdLoadStoreWidth(callee string) (int64, bool) { return ir.SimdLoadStoreWidth(callee) }
func simdCheckKind(callee string) (CheckKind, bool)  { return ir.SimdCheckKind(callee) }
func isCastBuiltin(callee string) bool               { return ir.IsCastBuiltin(callee) }
func classifyCastMode(srcTy, dstTy string, exactMode bool) CastMode {
	return ir.ClassifyCastMode(srcTy, dstTy, exactMode)
}
func isSignedIntType(t string) bool      { return ir.IsSignedIntType(t) }
func refBaseOf(ty string) (string, bool) { return ir.RefBaseOf(ty) }
func rulesOf(f *File) *rulePlan          { return ir.RulesOf(f) }
func ruleForm(e Expr, sd *StructDecl, user map[string]*FnDecl) (int, bool) {
	return ir.RuleForm(e, sd, user)
}
func enclosing(e Expr, isRef func(Expr) bool) []Expr { return ir.Enclosing(e, isRef) }
func structRuleMsg(sd *StructDecl, fn string, line int) string {
	return ir.StructRuleMsg(sd, fn, line)
}
func isCBuiltin(name string) bool    { return ir.IsCBuiltin(name) }
func isBuiltinName(name string) bool { return ir.IsBuiltinName(name) }
func claimOf(e Expr) string          { return ir.ClaimOf(e) }
func litSig(fl *FnLitExpr) *FnDecl   { return ir.LitSig(fl) }
func typeParams(ty TypeRef) []Param  { return ir.TypeParams(ty) }
func typeSig(ty TypeRef) *FnDecl     { return ir.TypeSig(ty) }
func diagAt(file string, sp Span, code, msg string) *Diagnostic {
	return ir.DiagAt(file, sp, code, msg)
}
func fnSigKey(paramTys []string, retTy string) string { return ir.FnSigKey(paramTys, retTy) }
func parseFnSig(ty string) ([]string, string)         { return ir.ParseFnSig(ty) }
func lossyDType(t TypeRef) bool                       { return ir.LossyDType(t) }
func valTy(t TypeRef) string                          { return ir.ValTy(t) }
func arrayValTyParts(ty string) (int64, string, bool) { return ir.ArrayValTyParts(ty) }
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
func isFloatTy(ty string) bool                   { return ir.IsFloatTy(ty) }
func isNumTy(ty string) bool                     { return ir.IsNumTy(ty) }
func f64Holds(e Expr, ty string) bool            { return ir.F64Holds(e, ty) }
func runtimeDecls(stmts []Stmt) map[string]bool  { return ir.RuntimeDecls(stmts) }
func forEachExpr(stmts []Stmt, f func(Expr))     { ir.ForEachExpr(stmts, f) }
func resolveConsts(f *File) *Diagnostic          { return ir.ResolveConsts(f) }
func evalConst(e Expr, env map[string]constVal, iotaVal int64, _ any) (constVal, string) {
	return ir.EvalConst(e, env, iotaVal)
}
func evalConstExpr(e Expr, env map[string]constVal, iotaVal int64, allow bool) (constVal, bool, string) {
	return ir.EvalConstExpr(e, env, iotaVal, allow)
}
func parseFloat32Text(text string) (float32, bool) { return ir.ParseFloat32Text(text) }
func floatLiteral(e Expr) float64                  { return ir.FloatLiteral(e) }
func enumHasZero(ed *EnumDecl) bool                { return ir.EnumHasZero(ed) }
func typeRefHasZero(structs map[string]*StructDecl, enums map[string]*EnumDecl, ty TypeRef, seen map[string]bool) bool {
	return ir.TypeRefHasZero(structs, enums, ty, seen)
}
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
func isSqliteBuiltin(name string) bool           { return ir.IsSqliteBuiltin(name) }
func sqliteTypeRef(kind string, sp Span) TypeRef { return ir.SqliteTypeRef(kind, sp) }
