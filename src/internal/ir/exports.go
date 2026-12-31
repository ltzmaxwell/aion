package ir

import (
	"aionc/internal/ast"
	"bytes"
	"math/big"
)

// Clean exported API surface of package ir for root main and downstream compiler packages.

const (
	CKInt   = ckInt
	CKFloat = ckFloat
	CKStr   = ckStr
	CKBool  = ckBool
)

func exprBaseName(e Expr) string { return ast.ExprBaseName(e) }

// Meaning exports
func NewMeaning(f *File) *Meaning                           { return newMeaning(f) }
func RequireMeaning(f *File, tool string) (*Meaning, error) { return requireMeaning(f, tool) }
func GetCheckKindInfo(k CheckKind) CheckKindInfo            { return checkKindInfo(k) }
func CheckKindTable() []CheckKindInfo                       { return checkKindTable }
func CheckKindMsg(k CheckKind) string                       { return checkKindMsg(k) }
func CheckKindMsgsFor(pred func(CheckKindInfo) bool) []string {
	return checkKindMsgsFor(pred)
}
func SimdCheckKind(callee string) (CheckKind, bool) { return simdCheckKind(callee) }
func EmitCheckKindMacrosC(buf *bytes.Buffer, includeExact, includeSimd bool) {
	emitCheckKindMacrosC(buf, includeExact, includeSimd)
}
func FormatCheckFailC(kind CheckKind, args ...any) string { return formatCheckFailC(kind, args...) }
func IsCastBuiltin(callee string) bool                    { return isCastBuiltin(callee) }
func ClassifyCastMode(srcTy, dstTy string, exactMode bool) CastMode {
	return classifyCastMode(srcTy, dstTy, exactMode)
}
func IsSignedIntType(t string) bool         { return isSignedIntType(t) }
func RefBaseOf(ty string) (string, bool)    { return refBaseOf(ty) }
func (c *CheckNode) MarkAs(st ElisionState) { c.markAs(st) }
func (m *Meaning) IsNoProofOpt() bool       { return m.isNoProofOpt() }
func (m *Meaning) AddCheck(c *CheckNode) *CheckNode {
	return m.addCheck(c)
}
func (m *Meaning) AddRuleCheck(fn *FnDecl, key RuleKey, sp Span) *CheckNode {
	return m.addRuleCheck(fn, key, sp)
}
func (m *Meaning) NotConfirmed() int { return m.notConfirmed() }

// Struct rules exports
func RulesOf(f *File) *RulePlan           { return rulesOf(f) }
func UncheckedRuleParts(f *File) []string { return uncheckedRuleParts(f) }
func RuleForm(e Expr, sd *StructDecl, user map[string]*FnDecl) (int, bool) {
	return ruleForm(e, sd, user)
}
func Enclosing(e Expr, isRef func(Expr) bool) []Expr { return enclosing(e, isRef) }
func StructRuleMsg(sd *StructDecl, fn string, line int) string {
	return structRuleMsg(sd, fn, line)
}
func (rp *RulePlan) PartsOf(sd *StructDecl) *RuleParts { return rp.partsOf(sd) }
func (rp *RulePlan) Of(fn *FnDecl) *FnRules            { return rp.of(fn) }
func (rp *RulePlan) OfLit(fl *FnLitExpr) *FnRules      { return rp.ofLit(fl) }
func (fr *FnRules) VarOf(e Expr, path bool) VarRule    { return fr.varOf(e, path) }

// TypeEnv exports
func (g *TypeEnv) SliceValTyFromDType(dt string) string     { return g.sliceValTyFromDType(dt) }
func (g *TypeEnv) SliceValTyOfElem(elemValTy string) string { return g.sliceValTyOfElem(elemValTy) }
func (g *TypeEnv) ValTy(t TypeRef) string                   { return g.valTy(t) }
func (g *TypeEnv) SliceElemValTy(sliceTy string) string     { return g.sliceElemValTy(sliceTy) }
func (g *TypeEnv) FindIfaceMethod(structName, methName string) *FnDecl {
	return g.findIfaceMethod(structName, methName)
}
func (g *TypeEnv) ParamValTy(p Param) string                  { return g.paramValTy(p) }
func (g *TypeEnv) FieldValTy(structName, field string) string { return g.fieldValTy(structName, field) }
func (g *TypeEnv) ContainerKey(t TypeRef) string              { return g.containerKey(t) }
func (g *TypeEnv) ElemKey(t TypeRef) string                   { return g.elemKey(t) }
func (g *TypeEnv) ElemValTyFromKey(v string) string           { return g.elemValTyFromKey(v) }
func (g *TypeEnv) MapKeyValTy(mapTy string) (string, string)  { return g.mapKeyValTy(mapTy) }
func (g *TypeEnv) FnValTyOf(t TypeRef) string                 { return g.fnValTyOf(t) }
func (g *TypeEnv) FnValTyOfDecl(fn *FnDecl) string            { return g.fnValTyOfDecl(fn) }
func (g *TypeEnv) FnValTyOfLit(fl *FnLitExpr) string          { return g.fnValTyOfLit(fl) }
func (g *TypeEnv) RuledStruct(ty string) *StructDecl          { return g.ruledStruct(ty) }
func (g *TypeEnv) HoldsRule(ty string) bool                   { return g.holdsRule(ty) }
func (g *TypeEnv) HasDeepRules() bool                         { return len(g.deepRule) > 0 }
func (g *TypeEnv) LitNeedsRule(ex *StructLitExpr, sd *StructDecl, provided map[string]bool) bool {
	return g.litNeedsRule(ex, sd, provided)
}
func (g *TypeEnv) ValTyHasZero(ty string) bool { return g.valTyHasZero(ty) }
func (g *TypeEnv) ValTyHasZeroRec(ty string, seen map[string]bool) bool {
	return g.valTyHasZeroRec(ty, seen)
}
func (g *TypeEnv) StructHasZero(name string, seen map[string]bool) bool {
	return g.structHasZero(name, seen)
}
func (g *TypeEnv) ValTyHasEnum(ty string) bool { return g.valTyHasEnum(ty) }
func (g *TypeEnv) ValTyHasEnumRec(ty string, seen map[string]bool) bool {
	return g.valTyHasEnumRec(ty, seen)
}
func (g *TypeEnv) StructHasEnum(name string, seen map[string]bool) bool {
	return g.structHasEnum(name, seen)
}

// Consts exports
func (v ConstVal) ToExpr(sp Span) Expr                    { return v.toExpr(sp) }
func (v ConstVal) TypeName() string                       { return v.typeName() }
func FloatText(v float64) string                          { return floatText(v) }
func NegateFloatText(s string) string                     { return negateFloatText(s) }
func ComputedFloatText(v float64) string                  { return computedFloatText(v) }
func ConstInt(v *big.Int, typ string) (ConstVal, string)  { return constInt(v, typ) }
func ConstFloat(v float64, typ string) (ConstVal, string) { return constFloat(v, typ) }
func ParseFloat32Text(text string) (float32, bool)        { return parseFloat32Text(text) }
func FloatLiteral(e Expr) float64                         { return floatLiteral(e) }
func EvalConst(e Expr, env map[string]ConstVal, iotaVal int64) (ConstVal, string) {
	return evalConst(e, env, iotaVal, nil)
}
func EvalConstExpr(e Expr, env map[string]ConstVal, iotaVal int64, allow bool) (ConstVal, bool, string) {
	return evalConstExpr(e, env, iotaVal, allow)
}
func ResolveConsts(f *File) *Diagnostic { return resolveConsts(f) }

// Caps exports
func IsCapManagedRC(ty string) bool { return isCapManagedRC(ty) }
func CapCType(ty string) string     { return capCType(ty) }
func CapMethodLookup(capName, method string, sp Span) (CapMethodSpec, bool) {
	return capMethodLookup(capName, method, sp)
}
func CapTicketForBuiltin(name string) string { return capTicketForBuiltin(name) }

// SIMD exports
func IsSimdType(name string) bool                    { return isSimdType(name) }
func SimdLoadStoreWidth(callee string) (int64, bool) { return simdLoadStoreWidth(callee) }
func IsSimdStoreBuiltin(callee string) bool          { return isSimdStoreBuiltin(callee) }
func IsSimdBuiltin(name string) bool                 { return isSimdBuiltin(name) }
func SimdBuiltinSigs() map[string]BuiltinSig         { return simdBuiltinSigs }

// Enum zero exports
func ViperFullTypeKey(t TypeRef) string { return viperFullTypeKey(t) }
func EnumHasZero(ed *EnumDecl) bool     { return enumHasZero(ed) }
func TypeRefHasZero(structs map[string]*StructDecl, enums map[string]*EnumDecl, ty TypeRef, seen map[string]bool) bool {
	return typeRefHasZero(structs, enums, ty, seen)
}
func EnumValidFn(ty string) string { return enumValidFn(ty) }
