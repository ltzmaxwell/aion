package main

import (
	"fmt"
	"math"
	"strings"
)

type varInfo struct {
	ty              TypeRef
	mutable         bool
	ghost           bool
	moved           bool
	movedAt         Span
	lockedMut       bool
	lockedRead      bool
	scopedProj      bool
	outerProj       bool // a `with` name of the function around this closure
	projRoot        string
	isMutParam      bool
	isMutRefParam   bool
	scopeDepth      int
	maxCaptureDepth int
	capturedByRef   []string
	capturedVars    []string
	capturesCap     bool // its function value may run with a captured capability
	capFixed        bool // it writes back to a caller's place, so it must not take such a value
	nonSend         bool
	isKnownSendFn   bool
}

type Checker struct {
	unit                *File
	pkg                 string // the package of the declaration being checked, when no function is
	path                string // the file or package given on the command line
	program             bool   // package main, or no package
	file                string
	multiInit           Expr // call being bound by a multi-value decl/assign (idmap_get)
	chanRecvOK          Expr // chan_recv* in fresh immutable 2-var decl or `_, ... =`
	structs             map[string]*StructDecl
	generic             map[string]bool // generic types, usable only with type arguments
	enums               map[string]*EnumDecl
	ifaces              map[string]*InterfaceDecl
	funcs               map[string]*FnDecl
	vars                map[string]*varInfo
	blockDecls          []map[string]Span
	cur                 *FnDecl
	strictCaps          bool
	sandbox             *SandboxPolicy // the unit's sandbox policy; nil while checking imported bodies
	inGhost             bool
	inSpecExpr          bool
	lastFnCaptures      []CaptureInfo
	lastMaxCaptureDepth int
	exprTypes           map[Expr]TypeRef
	resolvedCalls       map[*CallExpr]*FnDecl
	// wholeCall is the call whose result is taken whole: a statement, or the source of `a, b :=`.
	wholeCall *CallExpr
	// methodNames is filled by mayUseFuncValue.
	methodNames map[string]bool
	// loops and breakable count the loops, and loops or switches, around the current statement.
	loops, breakable int
	// lenient is set while an imported body is walked only to record closure captures.
	lenient bool
	// typeRulesDone skips the types of rules inside a type: imported, or a generic pattern.
	typeRulesDone bool
	top           *FnDecl // the named function being checked
	valueUses     *[]valueUse
}

// typeErr reports a broken typing rule. Imported bodies were checked in their own package.
func (c *Checker) typeErr(sp Span, format string, args ...any) *Diagnostic {
	if c.lenient {
		return nil
	}
	return diagAt(c.file, sp, "E200_TYPE_ERROR", fmt.Sprintf(format, args...))
}

// typeHint is typeErr with a suggestion.
func (c *Checker) typeHint(hint string, sp Span, format string, args ...any) *Diagnostic {
	d := c.typeErr(sp, format, args...)
	if d != nil {
		d.SuggestedEdit = hint
	}
	return d
}

// inFile makes diagnostics name the file a declaration came from.
func (c *Checker) inFile(file string) {
	if file == "" { // generated declarations have no file of their own
		file = c.path
	}
	c.file = file
}

// checkTypeKnown refuses type names that nothing declares and map keys without a C map.
func (c *Checker) checkTypeKnown(t TypeRef, sp Span) *Diagnostic {
	if t.Span.Line > 0 {
		sp = t.Span
	}
	inner := t.Inner
	if len(inner) == 0 && t.DType != "" {
		if t.Name == "Map" {
			m := parseContainerElemKey("Map:"+t.DType, sp)
			inner = m.Inner
		} else if t.Name == "Array" {
			if _, ek, ok := arrayDTypeParts(t.DType); ok {
				el := parseContainerElemKey(ek, sp)
				inner = []*TypeRef{&el}
			}
		} else {
			el := parseContainerElemKey(t.DType, sp)
			inner = []*TypeRef{&el}
		}
	}
	switch t.Name {
	case "", "bool", "str", "f32", "f64", "u8x16", "u8x32", "f32x4", "i32x4", "IdMap", weakCell:
		return nil
	case "Array":
		if t.ArrayLenName != "" {
			return c.typeErr(sp, "unknown array length constant %q", t.ArrayLenName)
		}
		if t.ArrayLen < 0 {
			return c.typeErr(sp, "array length %d must be non-negative", t.ArrayLen)
		}
		if t.ArrayLen > maxArrayElems {
			return c.typeErr(sp, "array length %d exceeds stack array element limit (%d); use a slice `[]T` instead", t.ArrayLen, maxArrayElems)
		}
		if idmapInContainer(t) {
			return c.typeErr(sp, "IdMap cannot be an element of an array, slice, map or channel")
		}
		if len(inner) == 0 {
			return c.typeErr(sp, "array type needs an element type, e.g. `[4]i64`")
		}
		if err := c.checkTypeKnown(*inner[0], sp); err != nil {
			return err
		}
		if !c.lenient && c.typeContainsCap(*inner[0], nil) {
			return &Diagnostic{
				ErrorCode:     "E107_CAPABILITY_FORGE",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("Array cannot hold capability-bearing type %q: its zero/copy semantics would forge or duplicate a ticket", formatTypeRefShort(*inner[0])),
				SuggestedEdit: "keep capability tickets in struct fields or function parameters",
			}
		}
		if sz, ok := c.estTypeBytes(t, nil); !ok || sz > maxArrayBytes {
			return c.typeErr(sp, "stack array %s exceeds maximum stack size limit (%d bytes); use a heap-allocated slice `[]T` instead", formatTypeRefShort(t), maxArrayBytes)
		}
		return nil
	case "Slice", "Ref", "Chan", "Mutex", "Map":
		if idmapInContainer(t) {
			return c.typeErr(sp, "IdMap cannot be an element of a slice, map or channel")
		}
		if len(inner) == 0 {
			return c.typeErr(sp, "type %s needs its element type, e.g. `%s[i64]`", t.Name, t.Name)
		}
		if t.Name == "Map" {
			if why := c.badMapKey(*inner[0], ""); why != "" {
				return c.typeErr(sp, "map keys must be str, bool, an integer or a struct of those%s", why)
			}
		}
		for _, el := range inner {
			if err := c.checkTypeKnown(*el, sp); err != nil {
				return err
			}
		}
		if el := inner[0]; t.Name == "Ref" && c.structs[el.Name] == nil {
			return c.typeErr(sp, "a `Ref` points to a struct, and %s is not one: put the value in a struct field", formatTypeRefShort(*el))
		}
		// A missing key or a closed channel yields a zero value, which would forge a ticket.
		if val := inner[len(inner)-1]; (t.Name == "Map" || t.Name == "Chan") && !c.lenient && c.typeContainsCap(*val, nil) {
			return &Diagnostic{
				ErrorCode:     "E107_CAPABILITY_FORGE",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("%s cannot hold capability-bearing type %q: its zero value would forge a ticket", t.Name, formatTypeRefShort(*val)),
				SuggestedEdit: "keep capability tickets in struct fields or function parameters",
			}
		}
		return nil
	case "Func":
		for _, p := range t.FnParams {
			if err := c.checkTypeKnown(p, sp); err != nil {
				return err
			}
		}
		if t.FnRet != nil && !isVoid(*t.FnRet) {
			return c.checkTypeKnown(*t.FnRet, sp)
		}
		return nil
	}
	if sd := c.structs[t.Name]; sd != nil && sd.WeakOf != nil {
		return c.checkTypeKnown(*sd.WeakOf, sp)
	}
	if isIntType(t.Name) || isCapType(t.Name) || c.structs[t.Name] != nil || c.enums[t.Name] != nil || c.ifaces[t.Name] != nil {
		return nil
	}
	if c.generic[t.Name] {
		eg := "i64"
		if t.Name == "Weak" {
			eg = "Node"
		}
		return c.typeErr(sp, "generic type %s needs type arguments, e.g. `%s[%s]`", t.Name, t.Name, eg)
	}
	return c.typeErr(sp, "unknown type %q", t.Name)
}

// isFloatMixIntLit reports an untyped integer literal that mixes with a float
// literal in f64 (matching evalConstBinary where both sides have typ == "").
func isFloatMixIntLit(e Expr) bool {
	switch x := e.(type) {
	case *IntLitExpr:
		return !x.Typed && !x.Unsigned
	case *UnaryExpr:
		return (x.Op == "-" || x.Op == "+") && isFloatMixIntLit(x.X)
	}
	return false
}

// isFloatLit reports an expression built from float literals (and untyped integer literals);
// C computes it in f64 or adapts it to the other operand's width.
func isFloatLit(e Expr) bool {
	switch x := e.(type) {
	case *FloatLitExpr:
		return true
	case *UnaryExpr:
		return x.Op == "-" && isFloatLit(x.X)
	case *BinaryExpr:
		if !strings.Contains("+-*/", x.Op) {
			return false
		}
		return isFloatLit(x.Left) && (isFloatLit(x.Right) || isFloatMixIntLit(x.Right)) ||
			isFloatMixIntLit(x.Left) && isFloatLit(x.Right)
	}
	return false
}

// mathBuiltinResultType returns the result float type ("f64" or "f32") of a
// math builtin from its argument type names, or ("", false) for other names.
func mathBuiltinResultType(name string, argTypes ...string) (string, bool) {
	switch name {
	case "sqrt", "rsqrt", "exp", "log", "cos", "sin":
		if len(argTypes) >= 1 && argTypes[0] == "f64" {
			return "f64", true
		}
		return "f32", true
	case "pow":
		if len(argTypes) >= 1 && argTypes[0] == "f64" || len(argTypes) >= 2 && argTypes[1] == "f64" {
			return "f64", true
		}
		return "f32", true
	}
	return "", false
}

// isPureLiteral reports a pure literal expression that never needs a temporary variable.
func isPureLiteral(e Expr) bool {
	if isFloatLit(e) {
		return true
	}
	switch x := e.(type) {
	case *IntLitExpr, *StrLitExpr, *BoolLitExpr, *NilLitExpr:
		return true
	case *UnaryExpr:
		if x.Op == "-" {
			if lit, ok := x.X.(*IntLitExpr); ok && lit.Val == math.MinInt64 {
				return false
			}
		}
		return (x.Op == "-" || x.Op == "+" || x.Op == "!") && isPureLiteral(x.X)
	}
	return false
}

// arithType is the type the generated code computes `l op r` in.
func arithType(l, r Expr, lt, rt string) string {
	lf, rf := isFloatLit(l), isFloatLit(r)
	switch {
	case lt == "f64" || rt == "f64":
		return "f64"
	case lt == "f32" && !lf || rt == "f32" && !rf || lf || rf:
		return "f32"
	case lt == rt:
		return lt
	}
	if lit, ok := r.(*IntLitExpr); ok && !lit.Unsigned && !lit.Typed && intLitFitsType(lit.Val, lt) {
		return lt
	}
	if lit, ok := l.(*IntLitExpr); ok && !lit.Unsigned && !lit.Typed && intLitFitsType(lit.Val, rt) {
		return rt
	}
	return "i64"
}

// bitType is the type of `l op r` for `&`, `|`, `^`, `<<` and `>>`, as in Go: that of both sides,
// or of the left side of a shift.
func bitType(op string, l, r Expr, lt, rt string) string {
	switch {
	case isIntType(lt) && (lt == "u64" || op == "<<" || op == ">>"):
		return lt
	case !isIntType(lt) || !isIntType(rt):
		return "i64"
	}
	return arithType(l, r, lt, rt)
}

// boolHint says how to make a condition of a value of type name.
func boolHint(name string) string {
	switch {
	case isNumType(name):
		return "compare it: `x != 0`"
	case name == "str":
		return "compare it: `s != \"\"`"
	}
	return ""
}

// checkCond accepts only a bool, as Go does.
func (c *Checker) checkCond(e Expr, where string) *Diagnostic {
	ty, err := c.checkExpr(e)
	if err != nil || ty.Name == "bool" {
		return err
	}
	return c.typeHint(boolHint(ty.Name), e.ExprSpan(), "%s must be a bool, not %s", where, formatTypeRefShort(ty))
}

// checkIndexValue accepts any integer as an index or slice bound.
func (c *Checker) checkIndexValue(e Expr) *Diagnostic {
	if e == nil {
		return nil
	}
	ty, err := c.checkExpr(e)
	if err != nil || isIntType(ty.Name) {
		return err
	}
	return c.typeErr(e.ExprSpan(), "an index must be an integer, not %s", formatTypeRefShort(ty))
}

// specMap reports a map where contracts and ghost code may write m[k].
func (c *Checker) specMap(t TypeRef) bool {
	return t.Name == "Map" && (c.inSpecExpr || c.inGhost)
}

// isScalarKey reports a map key type without parts.
func isScalarKey(name string) bool { return name == "str" || name == "bool" || isIntType(name) }

// badMapKey says why t cannot be a map key, or "". A key needs one order for all its values,
// so no floats (NaN) and no addresses; a lookup would also reveal a `@secret` field.
func (c *Checker) badMapKey(t TypeRef, field string) string {
	if isScalarKey(t.Name) {
		return ""
	}
	sd := c.structs[t.Name]
	if sd == nil && c.enums[t.Name] == nil && c.ifaces[t.Name] == nil && !isBuiltinType(t.Name) {
		return "" // an unknown type is reported as such
	}
	if sd == nil || sd.WeakOf != nil {
		if field == "" {
			return ", not " + formatTypeRefShort(t)
		}
		return fmt.Sprintf("; field %s is %s", field, formatTypeRefShort(t))
	}
	for _, f := range sd.Fields {
		at := plainTypeName(t.Name) + "." + f.Name
		if f.Secret {
			return fmt.Sprintf("; field %s is `@secret`, and looking up a key would reveal it", at)
		}
		if why := c.badMapKey(f.Type, at); why != "" {
			return why
		}
	}
	return ""
}

// noEquality says why two values of type t cannot be compared with `==`, or "". Structs are equal
// when all their fields are, as in Go.
func (c *Checker) noEquality(t TypeRef, field string) string {
	sd := c.structs[t.Name]
	switch {
	case isNumType(t.Name), t.Name == "bool", t.Name == "str", t.Name == "Ref", t.Name == "Chan", t.Name == "Mutex":
		return ""
	case t.Name == "Array":
		return c.noEquality(c.elemType(t, t.Span), field)
	case sd == nil || sd.WeakOf != nil:
		if field == "" {
			return "compare the parts instead"
		}
		return fmt.Sprintf("field %s is %s, which has no `==`; compare the other fields", field, formatTypeRefShort(t))
	}
	for _, f := range sd.Fields {
		at := plainTypeName(t.Name) + "." + f.Name
		if f.Secret {
			return fmt.Sprintf("field %s is `@secret`, and comparing would reveal it", at)
		}
		if why := c.noEquality(f.Type, at); why != "" {
			return why
		}
	}
	return ""
}

func (c *Checker) mapIndexType(ex *IndexExpr, m TypeRef) (TypeRef, *Diagnostic) {
	ty, err := c.checkExpr(ex.Index)
	if err != nil {
		return TypeRef{}, err
	}
	key, _, _ := strings.Cut(m.DType, ":")
	return c.elemType(m, ex.Span), c.checkStore(ex.Index, ty, TypeRef{Name: key}, ex.Span, "map key")
}

func (c *Checker) nullable(t TypeRef) bool {
	switch t.Name {
	case "nil", "Ref", "Slice", "Map", "Chan", "Mutex", "Func":
		return true
	}
	return false
}

func (c *Checker) unaryType(ex *UnaryExpr, ty TypeRef) (TypeRef, *Diagnostic) {
	ok, hint := isNumType(ty.Name), ""
	if ex.Op == "!" {
		ok, hint = ty.Name == "bool", strings.Replace(boolHint(ty.Name), "!=", "==", 1)
		ty = TypeRef{Name: "bool", Span: ex.Span}
	}
	if !ok {
		if c.exprTypes[ex.X].Name == "Ref" {
			return ty, c.refAddrDiag(ex.Span, fmt.Sprintf("operator %s is not defined on Ref[T]", ex.Op))
		}
		return ty, c.typeHint(hint, ex.Span, "operator %s does not apply to %s", ex.Op, formatTypeRefShort(c.exprTypes[ex.X]))
	}
	return ty, nil
}

// orderStrings writes `a < b` of two strings as `str_cmp(a, b) < 0`, which every output knows.
func (c *Checker) orderStrings(ex *BinaryExpr) {
	call := &CallExpr{Callee: "str_cmp", Span: ex.Span, EndSpan: ex.Span, Args: []CallArg{
		{Expr: ex.Left, Span: ex.Left.ExprSpan()}, {Expr: ex.Right, Span: ex.Right.ExprSpan()}}}
	ex.Left, ex.Right = call, &IntLitExpr{Span: ex.Span}
	if c.exprTypes != nil {
		c.exprTypes[ex.Left] = TypeRef{Name: "i64", Span: ex.Span}
		c.exprTypes[ex.Right] = TypeRef{Name: "i64", Span: ex.Span}
	}
}

// binaryType gives the result type of `l op r`, refusing operands the operator has no meaning for.
func (c *Checker) binaryType(ex *BinaryExpr, lt, rt TypeRef) (TypeRef, *Diagnostic) {
	boolTy := TypeRef{Name: "bool", Span: ex.Span}
	l, r := lt.Name, rt.Name
	bad := func(hint string) *Diagnostic {
		if l == "Ref" || r == "Ref" {
			return c.refAddrDiag(ex.Span, fmt.Sprintf("operator %s is not defined on Ref[T]", ex.Op))
		}
		d := c.typeErr(ex.Span, "operator %s does not apply to %s and %s", ex.Op, formatTypeRefShort(lt), formatTypeRefShort(rt))
		if d != nil {
			d.SuggestedEdit = hint
		}
		return d
	}
	nums := isNumType(l) && isNumType(r)
	ints := isIntType(l) && isIntType(r)
	mixed := func() *Diagnostic {
		why := c.mixLoss(ex, l, r)
		if why == "" || c.lenient || c.inSpecExpr {
			return nil
		}
		d := c.typeErr(ex.Span, "operator %s on %s and %s: %s", ex.Op, l, r, why)
		d.SuggestedEdit = "convert one operand so that both have the same type"
		return d
	}
	switch ex.Op {
	case "&&", "||", "==>":
		if l != "bool" || r != "bool" {
			hint := boolHint(l)
			if l == "bool" {
				hint = boolHint(r)
			}
			return boolTy, bad(hint)
		}
		return boolTy, nil
	case "<", "<=", ">", ">=":
		if l == "str" && r == "str" {
			c.orderStrings(ex)
			return boolTy, nil
		}
		if !nums {
			return boolTy, bad("")
		}
		return boolTy, mixed()
	case "==", "!=":
		switch {
		case nums, l == "str" && r == "str", l == "bool" && r == "bool":
		case l == "nil" && r == "nil":
			return boolTy, bad("a `nil` needs a typed value on the other side")
		case l == "nil" && (c.nullable(rt) || c.ifaces[r] != nil), r == "nil" && (c.nullable(lt) || c.ifaces[l] != nil):
			c.noteNil(ex.Left, rt)
			c.noteNil(ex.Right, lt)
		case l == r && (l == "Ref" || l == "Chan" || l == "Mutex") && lt.DType == rt.DType:
		case l == r && l == "Array" && lt.DType == rt.DType && lt.ArrayLen == rt.ArrayLen:
			if why := c.noEquality(lt, ""); why != "" {
				return boolTy, c.typeErr(ex.Span, "operator %s does not apply to %s: %s", ex.Op, formatTypeRefShort(lt), why)
			}
		case l == r && c.structs[l] != nil:
			if why := c.noEquality(lt, ""); why != "" {
				return boolTy, c.typeErr(ex.Span, "operator %s does not apply to %s: %s", ex.Op, formatTypeRefShort(lt), why)
			}
		case isCapType(l) && l == r:
		case l == "bool" && isNumType(r), r == "bool" && isNumType(l):
			return boolTy, bad("a bool is not a number: write `b` for `b == 1`, and `!b` for `b == 0`")
		default:
			return boolTy, bad("compare the parts (fields, elements, `match` arms) instead")
		}
		if nums {
			return boolTy, mixed()
		}
		return boolTy, nil
	case "+", "-", "*", "/":
		if ex.Op == "+" && l == "str" && r == "str" {
			return TypeRef{Name: "str", Span: ex.Span}, nil
		}
		if !nums {
			return lt, bad("")
		}
		return TypeRef{Name: arithType(ex.Left, ex.Right, l, r), Span: ex.Span}, mixed()
	case "%":
		if !ints {
			return lt, bad("")
		}
		return TypeRef{Name: arithType(ex.Left, ex.Right, l, r), Span: ex.Span}, mixed()
	case "&", "|", "^", "<<", ">>":
		if !ints {
			return TypeRef{Name: "i64", Span: ex.Span}, bad("")
		}
		ty := bitType(ex.Op, ex.Left, ex.Right, l, r)
		if ex.Op == "<<" && intBits(ty) < 64 && !c.lenient {
			if _, msg := evalConst(ex, nil, 0, nil); strings.HasPrefix(msg, "constant ") {
				return lt, c.typeErr(ex.Span, "%s", msg)
			}
		}
		return TypeRef{Name: ty, Span: ex.Span}, mixed()
	}
	return lt, nil
}

// checkStore checks that the value e of type got may be stored in a place of type want.
func (c *Checker) checkStore(e Expr, got, want TypeRef, sp Span, where string) *Diagnostic {
	if isVoid(got) && !isVoid(want) {
		return c.typeErr(sp, "%s: the expression has no value", where)
	}
	if err := c.checkAssignType(got, want, sp, where); err != nil {
		if c.lenient {
			return nil
		}
		return err
	}
	if why := c.numberLoss(e, got.Name, want.Name); why != "" && !c.lenient {
		d := c.typeErr(sp, "%s: %s", where, why)
		d.SuggestedEdit = fmt.Sprintf("write the conversion out: `%s(...)`", want.Name)
		return d
	}
	if err := c.checkIfaceSatisfied(e, got, want.Name, sp); err != nil {
		return err
	}
	c.noteStore(e, got, want, sp)
	c.noteNil(e, want)
	return nil
}

// noteNil records which type a `nil` stands for.
func (c *Checker) noteNil(e Expr, want TypeRef) {
	if _, ok := e.(*NilLitExpr); ok && c.exprTypes != nil {
		c.exprTypes[e] = want
	}
}

// checkArg is checkAssignType for an argument written in a call.
func (c *Checker) checkArg(a CallArg, got, want TypeRef, where string) *Diagnostic {
	c.noteNil(a.Expr, want)
	return c.checkAssignType(got, want, a.Span, where)
}

// elemType is the element type of a container, keeping function signatures when they are known.
func (c *Checker) elemType(t TypeRef, sp Span) TypeRef {
	var in *TypeRef
	if n := len(t.Inner); n > 0 {
		in = t.Inner[n-1]
	}
	if in != nil && in.Name == "Func" {
		return *in
	}
	if t.Name == "Map" {
		return withElems(c.mapValType(t.DType, sp), in)
	}
	if t.Name == "Array" {
		if in != nil {
			return *in
		}
		if _, ek, ok := arrayDTypeParts(t.DType); ok {
			return c.elemTypeFromKey(ek, sp)
		}
	}
	return withElems(c.elemTypeFromKey(t.DType, sp), in)
}

// withElems is container type t with the function signatures that written, the same type in full, has.
func withElems(t TypeRef, written *TypeRef) TypeRef {
	if written != nil && written.Name == t.Name && holdsFunc(*written) {
		t.Inner = written.Inner
	}
	return t
}

// dropCaptures forgets what a closure in the expression captured, when its value, of type ty, cannot
// hold the closure: `func() i64 { return k }()` leaves only a number.
func (c *Checker) dropCaptures(ty TypeRef) {
	if c.lastMaxCaptureDepth == 0 && len(c.lastFnCaptures) == 0 {
		return
	}
	if cc := (&closureCopies{c: c, holds: map[string]bool{}}); !cc.mayHold(ty) {
		c.lastFnCaptures, c.lastMaxCaptureDepth = nil, 0
	}
}

// holdsFunc reports whether t is a container with functions at any depth.
func holdsFunc(t TypeRef) bool {
	for _, in := range t.Inner {
		if in != nil && (in.Name == "Func" || holdsFunc(*in)) {
			return true
		}
	}
	return false
}

// sameElemFuncs reports whether functions held by a container of type got may be used as want says.
// A handle is shared, so whatever is put in through one name comes out of the other.
func sameElemFuncs(got, want TypeRef) bool {
	if got.Name != want.Name || len(got.Inner) != len(want.Inner) {
		return true
	}
	fits := func(x, y TypeRef) bool {
		if x.Name == "Func" && y.Name == "Func" {
			return funcSigMatches(x, y)
		}
		return sameElemFuncs(x, y)
	}
	for i, g := range got.Inner {
		w := want.Inner[i]
		if g == nil || w == nil {
			continue
		}
		shared := got.Name == "Chan" || got.Name == "Mutex" || got.Name == "Ref"
		if !fits(*g, *w) || shared && !fits(*w, *g) {
			return false
		}
	}
	return true
}

// capArgs lists the argument words of capability methods that take any; see builtinSig.
var capArgs = map[string]string{
	"OS.dir": "str", "OS.rand_seeded": "i64", "OS.env": "str", "OS.has_env": "str", "OS.csprng_bytes": "i64",
	"Dir.read_str": "str", "Dir.write_str": "str str", "Dir.read_bytes": "str", "Dir.mmap_bytes": "str",
	"Dir.read_range": "str i64 i64", "Dir.write_bytes": "str bytes", "Dir.write_atomic": "str bytes",
	"Dir.file_size": "str", "Dir.stat_is_dir": "str", "Dir.stat_mtime_ms": "str", "Dir.mkdir_all": "str",
	"Dir.remove": "str", "Dir.rename": "str str", "Dir.open": "str i64", "Dir.fd_read": "i64 i64",
	"Dir.fd_write": "i64 bytes", "Dir.fd_seek": "i64 i64 i64", "Dir.fd_fsync": "i64", "Dir.fd_close": "i64",
	"Dir.exists": "str", "Dir.sub": "str", "Dir.list_dir": "str",
	"Exec.run_capture": "str Slice:str", "Exec.run_capture_dir": "str Slice:str Dir", "Exec.run_capture_in": "str Slice:str str",
	"Exec.run_opts": "str Slice:str bool str bool i64", "Exec.run_dir_opts": "str Slice:str Dir bool str bool i64",
	"Net.listen": "i64", "Net.connect": "str i64", "Net.accept_timeout": "i64 i64", "Net.read": "i64 i64",
	"Net.write": "i64 str", "Net.write_timeout": "i64 str i64", "Net.read_bytes": "i64 i64", "Net.write_bytes": "i64 bytes", "Net.set_timeout": "i64 i64",
	"Net.close": "i64", "Net.port": "i64", "Net.lookup_host": "str", "Net.udp_bind": "i64", "Net.listen_shared": "i64",
	"Net.udp_send_to": "i64 str i64 bytes", "Net.udp_recv_from": "i64 i64 i64", "Net.unix_listen": "Dir str", "Net.unix_connect": "Dir str",
	"Net.set_nonblocking": "i64 bool", "Net.try_accept": "i64", "Net.try_read": "i64 i64", "Net.try_write_bytes": "i64 bytes",
	"Net.poller_add": "i64 i64 i64", "Net.poller_mod": "i64 i64 i64", "Net.poller_del": "i64 i64",
	"Net.poller_wait": "i64 i64 i64", "Net.poller_wake": "i64", "Net.poller_close": "i64",
	"Net.tls_client_new": "str str bool i64", "Net.tls_server_new": "str str", "Net.tls_feed": "i64 bytes",
	"Net.tls_drain": "i64", "Net.tls_handshake": "i64", "Net.tls_read": "i64 i64", "Net.tls_write": "i64 bytes",
	"Net.tls_shutdown": "i64", "Net.tls_pending": "i64", "Net.tls_last_err": "i64", "Net.tls_free": "i64",
	"Clock.sleep_ms": "i64", "Clock.timer_cancel": "i64", "Rand.range": "i64 i64", "Spawn.join": "i64",
	"IO.println": "str", "IO.print": "str", "IO.args_get": "i64",
}

// checkArgWords checks arguments against a builtinSig word list, count included.
func (c *Checker) checkArgWords(name, words string, args []CallArg, types []TypeRef, sp Span) *Diagnostic {
	want := strings.Fields(words)
	if len(args) != len(want) {
		return c.typeErr(sp, "%s expects %d argument(s), got %d", name, len(want), len(args))
	}
	for i, w := range want {
		where := fmt.Sprintf("argument %d of %s", i+1, name)
		switch w {
		case "any":
			if isVoid(types[i]) {
				return c.typeErr(args[i].Span, "%s: the expression has no value", where)
			}
		case "num":
			if !isNumType(types[i].Name) {
				return c.typeErr(args[i].Span, "%s must be a number, not %s", where, formatTypeRefShort(types[i]))
			}
		default:
			if strings.HasPrefix(name, "wrap_") && types[i].Name == "u64" {
				continue // works on the 64 bits, signed or not
			}
			if err := c.checkStore(args[i].Expr, types[i], builtinType(w), args[i].Span, where); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkBuiltinArgs checks the count and types of a builtin's arguments; unknown names are refused.
func (c *Checker) checkBuiltinArgs(ex *CallExpr, types []TypeRef) *Diagnostic {
	name := ex.Callee
	switch {
	case strings.HasPrefix(name, "make_map:"):
		return c.checkArgWords("make(Map)", "", ex.Args, types, ex.Span)
	case strings.HasPrefix(name, "make_chan:"), strings.HasPrefix(name, "make_mutex:"):
		if len(ex.Args) == 0 {
			return nil
		}
		if strings.HasPrefix(name, "make_chan:") {
			return c.checkArgWords("make(Chan)", "i64", ex.Args, types, ex.Span)
		}
		if len(ex.Args) != 1 {
			return c.typeErr(ex.Span, "make(Mutex) expects at most 1 argument, got %d", len(ex.Args))
		}
		el := c.elemType(withElems(TypeRef{Name: "Mutex", DType: strings.TrimPrefix(name, "make_mutex:")}, ex.MakeType), ex.Span)
		return c.checkStore(ex.Args[0].Expr, types[0], el, ex.Args[0].Span, "initial value of the mutex")
	case strings.HasPrefix(name, "make_slice_"):
		return c.checkArgWords("make([]T)", "i64", ex.Args, types, ex.Span)
	}
	switch name {
	case sliceLit:
		el := c.elemType(*ex.MakeType, ex.Span)
		for i, t := range types {
			what := fmt.Sprintf("element %d of the slice", i)
			if err := c.checkStore(ex.Args[i].Expr, t, el, ex.Args[i].Span, what); err != nil {
				return err
			}
			if err := c.checkNotScopedEscape(t, ex.Args[i].Span, what); err != nil {
				return err
			}
		}
		return nil
	case arrayLit:
		if err := c.checkTypeKnown(*ex.MakeType, ex.Span); err != nil {
			return err
		}
		wantN := ex.MakeType.ArrayLen
		if len(types) != 0 && int64(len(types)) != wantN {
			return c.typeErr(ex.Span, "array literal %s expects either 0 or %d element(s), got %d", formatTypeRefShort(*ex.MakeType), wantN, len(types))
		}
		el := c.elemType(*ex.MakeType, ex.Span)
		if len(types) == 0 && wantN > 0 {
			if err := c.checkZeroInitializable(el, ex.Span, formatTypeRefShort(*ex.MakeType)); err != nil {
				return err
			}
		}
		for i, t := range types {
			what := fmt.Sprintf("element %d of the array", i)
			if err := c.checkStore(ex.Args[i].Expr, t, el, ex.Args[i].Span, what); err != nil {
				return err
			}
			if err := c.checkNotScopedEscape(t, ex.Args[i].Span, what); err != nil {
				return err
			}
		}
		return nil
	case zeroBuiltin:
		if ex.MakeType == nil || len(types) != 0 {
			return c.typeErr(ex.Span, "zero[T]() expects 1 type argument and 0 value arguments")
		}
		return c.checkZeroInitializable(*ex.MakeType, ex.Span, "zero["+formatTypeRefShort(*ex.MakeType)+"]()")
	case "assert":
		if len(types) == 0 || len(types) > 2 {
			return c.typeErr(ex.Span, "assert expects a condition and an optional message")
		}
		if types[0].Name != "bool" {
			return c.typeHint(boolHint(types[0].Name), ex.Args[0].Span, "assert condition must be a bool, not %s", formatTypeRefShort(types[0]))
		}
		if len(types) == 2 && types[1].Name != "str" {
			return c.typeErr(ex.Args[1].Span, "assert message must be a str, not %s", formatTypeRefShort(types[1]))
		}
		return nil
	case "cap":
		if len(types) != 1 || types[0].Name != "Slice" {
			return c.typeErr(ex.Span, "cap expects one slice")
		}
		return nil
	case "proof_assert", "unfold", "fold", "chan_select", "unchanged", "has", "owns", "reads", "ownsAll", "readsAll", "ite":
		return nil
	}
	if isSqliteBuiltin(name) {
		_, err := c.checkSqliteBuiltinCall(ex, types)
		return err
	}
	sig, ok := builtinSigs[name]
	if !ok {
		if c.lenient {
			return nil
		}
		if name == "range" {
			return c.typeErr(ex.Span, "undefined function \"range\"; a loop over a slice has no parentheses: `for range xs`")
		}
		return withNearName(&Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: ex.Span,
			Message: fmt.Sprintf("undefined function %q", name) + typedCase(name)}, name, c.fnNames(head(name)))
	}
	if err := c.checkArgWords(name, sig.args, ex.Args, types, ex.Span); err != nil || c.lenient {
		return err
	}
	arg := func(i int, want TypeRef) *Diagnostic {
		return c.checkStore(ex.Args[i].Expr, types[i], want, ex.Args[i].Span, fmt.Sprintf("argument %d of %s", i+1, name))
	}
	need := func(ok bool, what string) *Diagnostic {
		if ok {
			return nil
		}
		return c.typeErr(ex.Args[0].Span, "%s expects %s, not %s", name, what, formatTypeRefShort(types[0]))
	}
	switch name {
	case "len":
		return need(types[0].Name == "str" || types[0].Name == "Slice" || types[0].Name == "Array" || types[0].Name == "Map", "a str, slice, array or map")
	case "is_nil":
		return need(c.nullable(types[0]), "a Ref, slice, map or handle")
	case "new":
		return need(c.structs[types[0].Name] != nil, "a struct")
	case "thread_spawn":
		return need(types[0].Name == "Func", "a function")
	case "push", "append":
		if err := need(types[0].Name == "Slice", "a slice"); err != nil {
			return err
		}
		return arg(1, c.elemType(types[0], ex.Span))
	case "chan_send", "chan_try_send", "mutex_set":
		return arg(1, c.elemType(types[0], ex.Span))
	case "chan_close":
		return need(types[0].Name == "Chan" || isIntType(types[0].Name), "a channel")
	case "map_set", "map_get", "map_has", "map_del", "map_keys":
		if err := need(types[0].Name == "Map", "a map"); err != nil {
			return err
		}
		if len(types) > 1 {
			if err := arg(1, c.elemTypeFromKey(strings.SplitN(types[0].DType, ":", 2)[0], ex.Span)); err != nil {
				return err
			}
		}
		if len(types) > 2 {
			return arg(2, c.elemType(types[0], ex.Span))
		}
	}
	return nil
}

// checkContractTypes type-checks contract expressions with the result names in scope.
func (c *Checker) checkContractTypes(cts []Contract, results map[string]TypeRef) *Diagnostic {
	saved := c.vars
	c.vars = make(map[string]*varInfo, len(saved)+len(results))
	for n, ty := range results {
		c.vars[n] = &varInfo{ty: ty}
	}
	for n, vi := range saved {
		c.vars[n] = vi
	}
	prevSpec := c.inSpecExpr
	c.inSpecExpr = true
	defer func() { c.vars, c.inSpecExpr = saved, prevSpec }()
	for _, ct := range cts {
		if ct.Expr == nil {
			continue
		}
		if ct.Kind == "requires" || ct.Kind == "ensures" || ct.Kind == "invariant" {
			if err := c.checkCond(ct.Expr, "`"+ct.Kind+"`"); err != nil {
				return err
			}
		} else if _, err := c.checkExpr(ct.Expr); err != nil {
			return err
		}
	}
	return nil
}

func isVoid(t TypeRef) bool { return t.Name == "" || t.Name == "void" }

func (c *Checker) checkParamTypes(params []Param, ret TypeRef, rets []TypeRef, sp Span) *Diagnostic {
	for _, p := range params {
		if err := c.checkTypeKnown(p.Type, p.Span); err != nil {
			return err
		}
	}
	if len(rets) == 0 {
		if isVoid(ret) {
			return nil
		}
		return c.checkTypeKnown(ret, sp)
	}
	for _, rt := range rets {
		if err := c.checkTypeKnown(rt, sp); err != nil {
			return err
		}
	}
	return nil
}

// checkDeclTypes checks every type named by a declaration of this package.
func (c *Checker) checkDeclTypes(f *File) *Diagnostic {
	for _, sd := range f.Structs {
		if sd.Imported || len(sd.TypeParams) > 0 {
			continue
		}
		c.inFile(sd.File)
		for _, fld := range sd.Fields {
			if err := c.checkTypeKnown(fld.Type, fld.Span); err != nil {
				return err
			}
		}
	}
	for _, ed := range f.Enums {
		if ed.Imported || len(ed.TypeParams) > 0 {
			continue
		}
		c.inFile(ed.File)
		for _, v := range ed.Variants {
			if v.HasType {
				if err := c.checkTypeKnown(v.Type, v.Span); err != nil {
					return err
				}
			}
		}
	}
	for _, id := range f.Interfaces {
		if id.Imported {
			continue
		}
		c.inFile(id.File)
		for _, im := range id.Methods {
			if err := c.checkParamTypes(im.Params, im.RetType, im.RetTypes, im.Span); err != nil {
				return err
			}
		}
	}
	for _, fn := range f.Funcs {
		if fn.Imported || len(fn.TypeParams) > 0 {
			continue
		}
		c.inFile(fn.File)
		if err := c.checkParamTypes(fn.Params, fn.RetType, fn.RetTypes, fn.Span); err != nil {
			return err
		}
		if fn.Name != "main" || !c.program {
			continue
		}
		if len(fn.Params) > 0 && !hasOSMain(f) || len(fn.RetTypes) > 1 || !isVoid(fn.RetType) && fn.RetType.Name != "i64" {
			if err := c.typeErr(fn.Span, "main takes nothing or one OS value, and returns nothing or an i64"); err != nil {
				return err
			}
		}
	}
	c.file = f.Path
	return nil
}

func hasOSMain(f *File) bool {
	for _, fn := range f.Funcs {
		if fn.Name == "main" && !fn.Imported && len(fn.Params) == 1 && fn.Params[0].Type.Name == "OS" {
			return true
		}
	}
	return false
}

// isPureBuiltin reports whether name is an explicitly allowlisted pure builtin
// with no ambient OS, IO, or concurrency side effects.
func isPureBuiltin(name string) bool {
	if strings.HasPrefix(name, "make_slice_") || strings.HasPrefix(name, "make_map:") || isSimdBuiltin(name) {
		return true
	}
	switch name {
	case "new", "is_nil", "len", "cap", "append", "push",
		"slice_u8", "slice_i64", "slice_f32", "slice_str",
		"make_map_str_i64", "make_map_str_str", "map_set", "map_get", "map_has", "map_del", "map_keys",
		"idmap_new", "idmap_put", "idmap_get", "idmap_len", weakNew, sliceLit, arrayLit, zeroBuiltin,
		"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64",
		"wrap_add", "wrap_sub", "wrap_mul",
		"rsqrt", "sqrt", "exp", "log", "cos", "sin", "pow",
		"f32_to_bits", "f32_from_bits", "f64_to_bits", "f64_from_bits",
		"f64_to_str", "str_to_f64", "f64_is_nan", "f64_is_inf", "f64_nan", "f64_inf",
		"str_cmp", "str_eq", "str_concat", "str_slice", "str_find", "str_byte",
		"i64_to_str", "str_to_i64", "str_to_bytes", "bytes_to_str",
		"sha256_hex", "ed25519_pubkey", "ed25519_sign", "ed25519_verify",
		"assert", "proof_assert", "old", "ite", "unchanged", "has", "owns", "reads", "ownsAll", "readsAll", "unfold", "fold", "declassify":
		return true
	}
	return false
}

// isObjectCapBuiltin reports whether name is a typed object-capability operation on
// `Chan[T]` or `Mutex[T]` handles. Allowed in `--strict-caps` / sandbox mode (no ambient
// OS authority), disallowed in `@pure` / `@kernel`.
func isObjectCapBuiltin(name string) bool {
	if strings.HasPrefix(name, "make_chan:") || strings.HasPrefix(name, "make_mutex:") || isSqliteBuiltin(name) {
		return true
	}
	switch name {
	case "chan_send", "chan_try_send", "chan_recv", "chan_try_recv", "chan_recv_timeout",
		"chan_close", "chan_len", "chan_select", "mutex_get", "mutex_set",
		weakGet: // its answer changes when the object goes away
		return true
	}
	return false
}

// isImpureBuiltin fails closed: any builtin not in the explicit pure allowlist is
// treated as impure inside `@pure` and `@kernel` functions.
func isImpureBuiltin(name string) bool {
	return !isPureBuiltin(name)
}

// isAmbientImpureBuiltin fails closed: any builtin that is neither explicitly pure
// nor a typed object-capability builtin is forbidden in `--strict-caps` and sandbox mode.
func isAmbientImpureBuiltin(name string) bool {
	return !isPureBuiltin(name) && !isObjectCapBuiltin(name)
}

// typeContainsCap reports whether ty is a capability handle or recursively contains one
// (through structs, refs, enums, slices, maps, channels, or mutexes).
func (c *Checker) typeContainsCap(ty TypeRef, seen map[string]bool) bool {
	if isCapType(ty.Name) {
		return true
	}
	switch ty.Name {
	case "Slice", "Chan", "Mutex":
		if ty.DType != "" {
			return c.typeContainsCap(c.elemTypeFromKey(ty.DType, ty.Span), seen)
		}
		return false
	case "Array":
		return c.typeContainsCap(c.elemType(ty, ty.Span), seen)
	case "Map":
		if ty.DType != "" {
			return c.typeContainsCap(c.mapValType(ty.DType, ty.Span), seen)
		}
		return false
	}
	sn := ty.Name
	if sn == "Ref" {
		sn = ty.DType
	}
	if sd, ok := c.structs[sn]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen[sn] {
			return false
		}
		seen[sn] = true
		if sd.WeakOf != nil && c.typeContainsCap(*sd.WeakOf, seen) {
			return true
		}
		for _, fld := range sd.Fields {
			if c.typeContainsCap(fld.Type, seen) {
				return true
			}
		}
	}
	if ed, ok := c.enums[sn]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["enum:"+sn] {
			return false
		}
		seen["enum:"+sn] = true
		for _, v := range ed.Variants {
			if v.HasType && c.typeContainsCap(v.Type, seen) {
				return true
			}
		}
	}
	return false
}

// typeContainsFunc reports whether ty is a function/closure type or recursively contains one.
func (c *Checker) typeContainsFunc(ty TypeRef, seen map[string]bool) bool {
	if ty.Name == "Func" {
		return true
	}
	switch ty.Name {
	case "Slice", "Array", "Chan", "Mutex":
		if len(ty.Inner) == 1 && ty.Inner[0] != nil {
			return c.typeContainsFunc(*ty.Inner[0], seen)
		}
		if ty.DType != "" {
			return c.typeContainsFunc(c.elemTypeFromKey(ty.DType, ty.Span), seen)
		}
		return false
	case "Map":
		if ty.DType != "" {
			return c.typeContainsFunc(c.mapValType(ty.DType, ty.Span), seen)
		}
		return false
	}
	sn := ty.Name
	if sn == "Ref" {
		sn = ty.DType
	}
	if sd, ok := c.structs[sn]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen[sn] {
			return false
		}
		seen[sn] = true
		for _, fld := range sd.Fields {
			if c.typeContainsFunc(fld.Type, seen) {
				return true
			}
		}
	}
	if ed, ok := c.enums[sn]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["enum:"+sn] {
			return false
		}
		seen["enum:"+sn] = true
		for _, v := range ed.Variants {
			if v.HasType && c.typeContainsFunc(v.Type, seen) {
				return true
			}
		}
	}
	return false
}

// zeroHasCap reports whether the zero value of ty holds a (forged) capability ticket.
// Empty slices, maps and channels and nil refs hold none.
func (c *Checker) zeroHasCap(ty TypeRef, seen map[string]bool) bool {
	switch ty.Name {
	case "Slice", "Map", "Chan", "Ref":
		return false
	case "Mutex":
		return c.typeContainsCap(ty, nil)
	case "Array":
		if ty.ArrayLen == 0 {
			return false
		}
		return c.zeroHasCap(c.elemType(ty, ty.Span), seen)
	}
	if isCapType(ty.Name) {
		return true
	}
	if seen == nil {
		seen = map[string]bool{}
	}
	if seen[ty.Name] {
		return false
	}
	seen[ty.Name] = true
	if sd, ok := c.structs[ty.Name]; ok {
		for _, fld := range sd.Fields {
			if c.zeroHasCap(fld.Type, seen) {
				return true
			}
		}
	}
	return c.enums[ty.Name] != nil && c.typeContainsCap(ty, nil)
}

// paramsHaveCap reports whether a signature shows authority: a parameter holds a capability.
func (c *Checker) paramsHaveCap(ps []Param) bool {
	for _, p := range ps {
		if c.typeContainsCap(p.Type, nil) {
			return true
		}
	}
	return false
}

func (c *Checker) typesHaveCap(ts []TypeRef) bool {
	for _, t := range ts {
		if c.typeContainsCap(t, nil) {
			return true
		}
	}
	return false
}

// capMarked marks a function value read from a place that may hold a capability-capturing closure.
func capMarked(ty TypeRef, marked bool) TypeRef {
	ty.CapCapture = ty.Name == "Func" && marked
	return ty
}

// refuseCapClosure stops a capability-capturing closure from reaching a place whose type shows
// no capability: code reading it there would gain authority its signature does not show.
func (c *Checker) refuseCapClosure(ty TypeRef, sp Span, where string) *Diagnostic {
	if !c.strictCaps || ty.Name != "Func" || !ty.CapCapture {
		return nil
	}
	return &Diagnostic{
		ErrorCode:     "E107_CAPABILITY_MISSING",
		File:          c.file,
		Span:          sp,
		Message:       fmt.Sprintf("cannot smuggle capability-capturing closure into %s in strict capability mode", where),
		SuggestedEdit: "pass the capability explicitly instead of capturing it inside a closure",
	}
}

// checkCapReturn lets a capability-capturing closure leave only a closure or a function whose
// signature shows a capability; a call to either marks its function result.
func (c *Checker) checkCapReturn(ty TypeRef, sp Span) *Diagnostic {
	if c.cur == nil || c.cur.Name == "<closure>" || c.paramsHaveCap(c.cur.Params) {
		return nil
	}
	return c.refuseCapClosure(ty, sp, fmt.Sprintf("the result of %q, which takes no capability", c.cur.Name))
}

func (c *Checker) checkClosureNotLocked(vi *varInfo, varName string, sp Span) *Diagnostic {
	if vi == nil {
		return nil
	}
	for _, cn := range vi.capturedVars {
		if outer, ok := c.vars[cn]; ok && outer.lockedMut {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("cannot use closure %q capturing %q while %q is mutably projected by an active `with mut` block", varName, cn, cn),
				SuggestedEdit: "wait until the `with mut` block ends before invoking or passing this closure",
			}
		}
	}
	for _, cn := range vi.capturedByRef {
		if outer, ok := c.vars[cn]; ok && (outer.lockedMut || outer.lockedRead) {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("cannot use closure %q that mutates %q while %q is projected by an active `with` block", varName, cn, cn),
				SuggestedEdit: "wait until the `with` block ends before invoking or passing this closure",
			}
		}
	}
	return nil
}

// inferExprTypeBestEffort resolves the TypeRef of an expression using localTypes,
// already-computed c.exprTypes, and AST structure (structs, refs, fields, indices, calls).
func (c *Checker) inferExprTypeBestEffort(e Expr, localTypes map[string]TypeRef) (TypeRef, bool) {
	if e == nil {
		return TypeRef{}, false
	}
	if c.exprTypes != nil {
		if ty, ok := c.exprTypes[e]; ok && ty.Name != "" {
			return ty, true
		}
	}
	switch ex := e.(type) {
	case *FnLitExpr:
		return TypeRef{Name: "Func", Span: ex.Span}, true
	case *StructLitExpr:
		return TypeRef{Name: ex.TypeName, Span: ex.Span}, true
	case *IdentExpr:
		if ty, ok := localTypes[ex.Name]; ok {
			return ty, true
		}
	case *FieldExpr:
		if baseTy, ok := c.inferExprTypeBestEffort(ex.X, localTypes); ok {
			sn := baseTy.Name
			if sn == "Ref" {
				sn = baseTy.DType
			}
			if sd, ok2 := c.structs[sn]; ok2 {
				for _, fld := range sd.Fields {
					if fld.Name == ex.Field {
						return fld.Type, true
					}
				}
			}
		}
	case *IndexExpr:
		var baseTy TypeRef
		var ok bool
		if ex.BaseExpr != nil {
			baseTy, ok = c.inferExprTypeBestEffort(ex.BaseExpr, localTypes)
		} else {
			baseTy, ok = localTypes[ex.Base]
		}
		if ok {
			if baseTy.Name == "Slice" || baseTy.Name == "Array" {
				return c.elemType(baseTy, ex.Span), true
			}
			if baseTy.Name == "Map" {
				return c.elemType(baseTy, ex.Span), true
			}
		}
	case *CallExpr:
		if ex.Callee == "new" && len(ex.Args) == 1 {
			if argTy, ok := c.inferExprTypeBestEffort(ex.Args[0].Expr, localTypes); ok && argTy.Name != "" {
				return TypeRef{Name: "Ref", DType: argTy.Name, Span: ex.Span}, true
			}
		}
		if ex.Callee == sliceLit || ex.Callee == arrayLit || ex.Callee == zeroBuiltin {
			return *ex.MakeType, true
		}
		if strings.HasPrefix(ex.Callee, "make_slice_") {
			return TypeRef{Name: "Slice", DType: strings.TrimPrefix(ex.Callee, "make_slice_"), Span: ex.Span}, true
		}
		if strings.HasPrefix(ex.Callee, "make_map:") {
			return TypeRef{Name: "Map", DType: strings.TrimPrefix(ex.Callee, "make_map:"), Span: ex.Span}, true
		}
		if strings.HasPrefix(ex.Callee, "make_chan:") {
			return TypeRef{Name: "Chan", DType: strings.TrimPrefix(ex.Callee, "make_chan:"), Span: ex.Span}, true
		}
		if strings.HasPrefix(ex.Callee, "make_mutex:") {
			return TypeRef{Name: "Mutex", DType: strings.TrimPrefix(ex.Callee, "make_mutex:"), Span: ex.Span}, true
		}
		if c.resolvedCalls != nil {
			if rc, ok := c.resolvedCalls[ex]; ok && rc != nil {
				return rc.RetType, true
			}
		}
		if callee, ok := c.funcs[ex.Callee]; ok {
			return callee.RetType, true
		}
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			recv := ex.Callee[:dot]
			meth := ex.Callee[dot+1:]
			if rty, ok2 := localTypes[recv]; ok2 {
				if isCapType(rty.Name) {
					if spec, ok3 := capMethodLookup(rty.Name, meth, ex.Span); ok3 {
						return spec.ret, true
					}
				}
				if mfn := c.resolveMethodByRecvType(rty, meth); mfn != nil {
					return mfn.RetType, true
				}
			}
		}
	}
	return TypeRef{}, false
}

func (c *Checker) resolveMethodByRecvType(rty TypeRef, meth string) *FnDecl {
	target := rty.Name + "." + meth
	if rty.Name == "Ref" {
		target = "Ref_" + rty.DType + "." + meth
	}
	if mfn, ok := c.funcs[target]; ok {
		return mfn
	}
	if rty.Name == "Ref" {
		if mfn, ok := c.funcs[rty.DType+"."+meth]; ok {
			return mfn
		}
	}
	suffix := "." + target
	for fnName, cand := range c.funcs {
		if cand.Recv != nil && strings.HasSuffix(fnName, suffix) {
			return cand
		}
	}
	if rty.Name == "Ref" {
		suffix2 := "." + rty.DType + "." + meth
		for fnName, cand := range c.funcs {
			if cand.Recv != nil && strings.HasSuffix(fnName, suffix2) {
				return cand
			}
		}
	}
	return nil
}

func (c *Checker) collectLocalTypesBestEffort(fn *FnDecl) map[string]TypeRef {
	localTypes := map[string]TypeRef{}
	if fn.Recv != nil {
		localTypes[fn.Recv.Name] = fn.Recv.Type
	}
	for _, p := range fn.Params {
		localTypes[p.Name] = p.Type
	}
	var scanDecls func([]Stmt)
	var scanExprClosures func(Expr)
	scanExprClosures = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *FnLitExpr:
			for _, p := range ex.Params {
				localTypes[p.Name] = p.Type
			}
			scanDecls(ex.Body)
		case *CallExpr:
			for _, a := range ex.Args {
				scanExprClosures(a.Expr)
			}
		case *BinaryExpr:
			scanExprClosures(ex.Left)
			scanExprClosures(ex.Right)
		case *UnaryExpr:
			scanExprClosures(ex.X)
		case *FieldExpr:
			scanExprClosures(ex.X)
		case *IndexExpr:
			scanExprClosures(ex.BaseExpr)
			scanExprClosures(ex.Index)
			for _, r := range ex.Rest {
				scanExprClosures(r)
			}
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				scanExprClosures(fld.Value)
			}
		}
	}
	scanDecls = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Type != nil {
					localTypes[s.Name] = *s.Type
				} else if ty, ok := c.inferExprTypeBestEffort(s.Init, localTypes); ok {
					localTypes[s.Name] = ty
				}
				scanExprClosures(s.Init)
			case *AssignStmt:
				scanExprClosures(s.Value)
			case *ExprStmt:
				scanExprClosures(s.Expr)
			case *ReturnStmt:
				scanExprClosures(s.Value)
				for _, v := range s.Values {
					scanExprClosures(v)
				}
			case *MultiVarDeclStmt:
				if ce, ok := s.Init.(*CallExpr); ok {
					var rets []TypeRef
					if c.resolvedCalls != nil && c.resolvedCalls[ce] != nil {
						rets = c.resolvedCalls[ce].RetTypes
					} else if callee, ok2 := c.funcs[ce.Callee]; ok2 {
						rets = callee.RetTypes
					} else if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
						if rty, ok2 := localTypes[ce.Callee[:dot]]; ok2 {
							if mfn := c.resolveMethodByRecvType(rty, ce.Callee[dot+1:]); mfn != nil {
								rets = mfn.RetTypes
							} else if im := c.ifaces[rty.Name].Method(ce.Callee[dot+1:]); im != nil {
								rets = im.RetTypes
							}
						}
					} else if ce.Callee == "chan_recv" || ce.Callee == "chan_try_recv" || ce.Callee == "chan_recv_timeout" {
						if len(ce.Args) >= 1 {
							if chTy, ok2 := c.inferExprTypeBestEffort(ce.Args[0].Expr, localTypes); ok2 && chTy.Name == "Chan" {
								rets = []TypeRef{c.elemType(chTy, ce.Span), {Name: "bool"}}
							}
						}
					}
					for i, nm := range s.Names {
						if i < len(rets) && nm != "_" {
							localTypes[nm] = rets[i]
						}
					}
				}
			case *WithStmt:
				if tty, ok := c.inferExprTypeBestEffort(s.Target, localTypes); ok {
					if tty.Name == "Mutex" && tty.DType != "" {
						localTypes[s.Name] = c.elemType(tty, s.Span)
					} else if tty.Name == "Ref" && tty.DType != "" {
						localTypes[s.Name] = TypeRef{Name: tty.DType, Span: s.Span}
					} else {
						localTypes[s.Name] = tty
					}
				}
				scanDecls(s.Body)
			case *IfStmt:
				scanDecls(s.Then)
				scanDecls(s.Else)
			case *WhileStmt:
				scanDecls(s.Body)
			case *RegionStmt:
				scanDecls(s.Body)
			case *GhostBlockStmt:
				scanDecls(s.Body)
			case *MatchStmt:
				ety, hasEty := c.inferExprTypeBestEffort(s.Expr, localTypes)
				for _, arm := range s.Arms {
					if arm.Binding != "" && arm.Binding != "_" && hasEty {
						if ed, ok := c.enums[ety.Name]; ok {
							for _, v := range ed.Variants {
								if v.Name == arm.Variant && v.HasType {
									localTypes[arm.Binding] = v.Type
									break
								}
							}
						}
					}
					scanDecls(arm.Body)
				}
			case *SwitchStmt:
				for _, sc := range s.Cases {
					scanDecls(sc.Body)
				}
			case *DeferStmt:
				scanDecls([]Stmt{s.Stmt})
			}
		}
	}
	scanDecls(fn.Body)
	return localTypes
}

// checkPureTransitive verifies that a @pure/@kernel function does not directly or transitively
// invoke any impure ambient builtin, extern "C" function, capability method, interface method,
// or indirect function value.
func (c *Checker) checkPureTransitive(root *FnDecl) *Diagnostic {
	visited := map[string]bool{}
	var walk func(fn *FnDecl, originSpan Span) *Diagnostic
	walk = func(fn *FnDecl, originSpan Span) *Diagnostic {
		if visited[fn.Name] {
			return nil
		}
		visited[fn.Name] = true
		if fn.Recv != nil && c.typeContainsCap(fn.Recv.Type, nil) {
			sp := fn.Recv.Span
			if fn != root && originSpan.Line > 0 {
				sp = originSpan
			}
			return &Diagnostic{
				ErrorCode:     "E106_IMPURE_EFFECT",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("@%s function %q cannot transitively call %q accepting capability type %q", root.Attr, root.Name, fn.Name, fn.Recv.Type.Name),
				SuggestedEdit: "remove the capability-bearing call or drop `@" + root.Attr + "`",
			}
		}
		for _, p := range fn.Params {
			if c.typeContainsCap(p.Type, nil) {
				sp := p.Span
				if fn != root && originSpan.Line > 0 {
					sp = originSpan
				}
				return &Diagnostic{
					ErrorCode:     "E106_IMPURE_EFFECT",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("@%s function %q cannot transitively call %q accepting capability type %q", root.Attr, root.Name, fn.Name, p.Type.Name),
					SuggestedEdit: "remove the capability-bearing call or drop `@" + root.Attr + "`",
				}
			}
		}
		localTypes := c.collectLocalTypesBestEffort(fn)

		var found *Diagnostic
		var checkBody func([]Stmt)
		checkBody = func(stmts []Stmt) {
			walkCalls(stmts, func(ce *CallExpr) {
				if found != nil {
					return
				}
				sp := ce.Span
				if fn != root && originSpan.Line > 0 {
					sp = originSpan
				}
				if resolved := c.resolvedCalls[ce]; resolved != nil {
					if resolved.ExternABI != "" {
						found = &Diagnostic{
							ErrorCode:     "E106_IMPURE_EFFECT",
							File:          c.file,
							Span:          sp,
							Message:       fmt.Sprintf("@%s function %q cannot call extern %q function %q", root.Attr, root.Name, resolved.ExternABI, resolved.Name),
							SuggestedEdit: "move FFI calls out of `@" + root.Attr + "` functions",
						}
						return
					}
					if d := walk(resolved, sp); d != nil {
						found = d
					}
					return
				}
				if callee, ok := c.funcs[ce.Callee]; ok {
					if callee.ExternABI != "" {
						found = &Diagnostic{
							ErrorCode:     "E106_IMPURE_EFFECT",
							File:          c.file,
							Span:          sp,
							Message:       fmt.Sprintf("@%s function %q cannot call extern %q function %q", root.Attr, root.Name, callee.ExternABI, callee.Name),
							SuggestedEdit: "move FFI calls out of `@" + root.Attr + "` functions",
						}
						return
					}
					if d := walk(callee, sp); d != nil {
						found = d
					}
					return
				}
				// Check dot-calls: enum constructors, capability methods, interface methods, and struct methods.
				// Fail closed if receiver or target method cannot be statically resolved to a pure function.
				if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
					recv := ce.Callee[:dot]
					meth := ce.Callee[dot+1:]
					if _, isEnum := c.enums[recv]; isEnum {
						return
					}
					if lastDot := strings.LastIndexByte(ce.Callee, '.'); lastDot > 0 {
						if _, isEnum := c.enums[ce.Callee[:lastDot]]; isEnum {
							return
						}
					}
					if rty, ok := localTypes[recv]; ok {
						if isCapType(rty.Name) {
							found = &Diagnostic{
								ErrorCode:     "E106_IMPURE_EFFECT",
								File:          c.file,
								Span:          sp,
								Message:       fmt.Sprintf("@%s function %q cannot invoke capability method %s.%s", root.Attr, root.Name, rty.Name, meth),
								SuggestedEdit: "remove the capability call or drop `@" + root.Attr + "`",
							}
							return
						}
						if _, isIface := c.ifaces[rty.Name]; isIface {
							found = &Diagnostic{
								ErrorCode:     "E106_IMPURE_EFFECT",
								File:          c.file,
								Span:          sp,
								Message:       fmt.Sprintf("@%s function %q cannot invoke interface method %s.%s (dynamic dispatch may perform side effects)", root.Attr, root.Name, rty.Name, meth),
								SuggestedEdit: "use a concrete pure function instead of an interface call inside `@" + root.Attr + "`",
							}
							return
						}
						if mfn := c.resolveMethodByRecvType(rty, meth); mfn != nil {
							if d := walk(mfn, sp); d != nil {
								found = d
							}
							return
						}
					}
					found = &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          sp,
						Message:       fmt.Sprintf("@%s function %q cannot invoke unresolved method call %q (purity cannot be verified)", root.Attr, root.Name, ce.Callee),
						SuggestedEdit: "call a statically known pure function or drop `@" + root.Attr + "`",
					}
					return
				}
				// Indirect function-value calls may capture capabilities or perform side effects.
				if vty, ok := localTypes[ce.Callee]; ok && vty.Name == "Func" {
					found = &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          sp,
						Message:       fmt.Sprintf("@%s function %q cannot invoke indirect function value %q", root.Attr, root.Name, ce.Callee),
						SuggestedEdit: "call a concrete pure function directly or drop `@" + root.Attr + "`",
					}
					return
				}
				// A kernel gets a bare pointer and a length, so it has no capacity to read.
				if isImpureBuiltin(ce.Callee) || root.Attr == "kernel" && ce.Callee == "cap" {
					shown := ce.Callee
					if shown == weakGet {
						shown = "Weak.Value"
					}
					found = &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          sp,
						Message:       fmt.Sprintf("@%s function %q cannot perform side effect via %q", root.Attr, root.Name, shown),
						SuggestedEdit: "remove the side-effecting call or drop `@" + root.Attr + "` from the function signature",
					}
					return
				}
			})
		}
		checkBody(fn.Body)
		return found
	}
	return walk(root, root.Span)
}

func checkFile(f *File) *Diagnostic {
	return checkAndLower(f)
}

func checkFileEx(f *File, strictCaps bool) *Diagnostic {
	return checkAndLowerEx(f, strictCaps)
}

func checkFileRaw(f *File, strictCaps bool) *Diagnostic {
	f.ExprTypes = make(map[Expr]TypeRef)
	f.ResolvedCalls = make(map[*CallExpr]*FnDecl)
	f.methodValues = make(map[Expr]methodValue)
	f.packedCalls = make(map[Expr]int)
	c := &Checker{
		unit:          f,
		file:          f.Path,
		path:          f.Path,
		program:       f.Package == "" || f.Package == "main",
		structs:       make(map[string]*StructDecl),
		generic:       make(map[string]bool),
		enums:         make(map[string]*EnumDecl),
		ifaces:        make(map[string]*InterfaceDecl),
		funcs:         make(map[string]*FnDecl),
		strictCaps:    strictCaps,
		sandbox:       f.Sandbox,
		exprTypes:     f.ExprTypes,
		resolvedCalls: f.ResolvedCalls,
		valueUses:     &f.valueUses,
	}
	f.valueUses = nil
	f.errVars = map[Stmt][]errVar{}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			c.generic[sd.Name] = true
			continue
		}
		c.structs[sd.Name] = sd
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			c.generic[ed.Name] = true
			continue
		}
		c.enums[ed.Name] = ed
	}
	for _, id := range f.Interfaces {
		c.ifaces[id.Name] = id
	}
	if err := c.checkRecursiveValueTypes(f); err != nil {
		return err
	}
	if err := c.checkDeclTypes(f); err != nil {
		return err
	}
	if err := c.checkStructAndEnumArraySizes(f); err != nil {
		return err
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		if fn.Recv != nil {
			if ed := c.enums[fn.Recv.Type.Name]; ed != nil {
				if dot := strings.LastIndexByte(fn.Name, '.'); dot > 0 {
					mName := fn.Name[dot+1:]
					for _, v := range ed.Variants {
						if v.Name == mName {
							c.inFile(fn.File)
							return c.typeErr(fn.NameSpan, "method %q conflicts with variant %q of enum %q", fn.Name, v.Name, ed.Name)
						}
					}
				}
			}
		}
		c.funcs[fn.Name] = fn
	}
	f.boundRefinements = nil
	if err := c.checkGenericBounds(f); err != nil {
		return err
	}
	for _, sd := range f.Structs {
		c.inFile(sd.File)
		c.pkg = sd.Pkg
		c.typeRulesDone = sd.Imported || len(sd.TypeParams) > 0
		for _, fld := range sd.Fields {
			if err := c.checkTypeRefContractPurity(fld.Type, "struct field type"); err != nil {
				return err
			}
		}
		c.typeRulesDone = false
		for _, inv := range sd.Invariants {
			extra := map[string]TypeRef{}
			if inv.Binder != "" {
				extra[inv.Binder] = TypeRef{Name: sd.Name}
			}
			if err := c.checkContractExprPurity(inv.Expr, "struct invariant", extra); err != nil {
				return err
			}
			if !sd.Imported && len(sd.TypeParams) == 0 {
				if err := c.checkContractTypes([]Contract{{Kind: "invariant", Expr: inv.Expr}}, extra); err != nil {
					return err
				}
			}
		}
	}
	for _, ed := range f.Enums {
		c.inFile(ed.File)
		c.pkg = ed.Pkg
		c.typeRulesDone = ed.Imported || len(ed.TypeParams) > 0
		for _, v := range ed.Variants {
			if err := c.checkTypeRefContractPurity(v.Type, "enum payload type"); err != nil {
				return err
			}
		}
		c.typeRulesDone = false
	}
	for _, id := range f.Interfaces {
		c.inFile(id.File)
		c.pkg = id.Pkg
		c.typeRulesDone = id.Imported
		for _, m := range id.Methods {
			extra := map[string]TypeRef{"result": m.RetType}
			for i, rt := range m.RetTypes {
				extra[fmt.Sprintf("r%d", i)] = rt
			}
			for _, p := range m.Params {
				extra[p.Name] = p.Type
				if err := c.checkTypeRefContractPurity(p.Type, "interface param type"); err != nil {
					return err
				}
			}
			if err := c.checkTypeRefContractPurity(m.RetType, "interface return type"); err != nil {
				return err
			}
			for _, ct := range m.Contracts {
				if err := c.checkContractExprPurity(ct.Expr, ct.Kind, extra); err != nil {
					return err
				}
			}
			if !id.Imported {
				if err := c.checkContractTypes(m.Contracts, extra); err != nil {
					return err
				}
			}
		}
		c.typeRulesDone = false
	}
	var bad []Diagnostic
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		c.inFile(fn.File)
		clean := *c
		if err := c.checkFn(fn); err != nil {
			bad = append(bad, err.Each()...)
			*c = clean
		}
	}
	if len(bad) > 0 {
		return joinDiags(bad)
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		c.inFile(fn.File)
		if (fn.Attr == "pure" || fn.Attr == "kernel" || fn.Ghost) && !fn.Imported && fn.ExternABI == "" {
			kindLbl := "@" + fn.Attr
			if fn.Attr == "" {
				if fn.IsLemma {
					kindLbl = "lemma"
				} else {
					kindLbl = "ghost"
				}
			}
			for _, p := range fn.Params {
				if c.typeContainsCap(p.Type, nil) {
					return &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          p.Span,
						Message:       fmt.Sprintf("%s function %q cannot accept capability ticket %q", kindLbl, fn.Name, p.Type.Name),
						SuggestedEdit: "remove the capability parameter or drop `" + kindLbl + "`",
					}
				}
				if fn.Attr == "kernel" {
					okKernelParam := isIntType(p.Type.Name) || p.Type.Name == "f32" || p.Type.Name == "f64" || p.Type.Name == "bool" ||
						(p.Type.Name == "Slice" && (p.Type.DType == "f32" || p.Type.DType == "f64" || p.Type.DType == "u8" || isIntType(p.Type.DType)))
					if !okKernelParam {
						return &Diagnostic{
							ErrorCode:     "E108_KERNEL_UNSUPPORTED",
							File:          c.file,
							Span:          p.Span,
							Message:       fmt.Sprintf("@kernel function %q parameter %q has non-accelerator type %q", fn.Name, p.Name, p.Type.Name),
							SuggestedEdit: "use flat numeric scalars or slices ([]f32, []u8, []i64) in @kernel signatures",
						}
					}
				}
			}
			if err := c.checkPureTransitive(fn); err != nil {
				return err
			}
		}
	}
	if c.strictCaps {
		reachable := c.reachableImportedFuncs(f)
		for _, fn := range f.Funcs {
			c.inFile(fn.File)
			if c.sandbox != nil && fn.ExternABI != "" {
				return &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          fn.Span,
					Message:       fmt.Sprintf("extern %q declaration %q is forbidden in sandbox mode", fn.ExternABI, fn.Name),
					SuggestedEdit: "remove extern FFI declarations from sandboxed code",
				}
			}
			if !fn.Imported || fn.ExternABI != "" || !reachable[fn.Name] {
				continue
			}
			localCalls, externRef := c.importedNameUses(fn)
			if externRef != nil {
				return externRef
			}
			var found *Diagnostic
			walkCalls(fn.Body, func(ce *CallExpr) {
				if found != nil {
					return
				}
				if callee, ok := c.funcs[ce.Callee]; ok {
					if callee.ExternABI != "" {
						found = &Diagnostic{
							ErrorCode:     "E107_CAPABILITY_MISSING",
							File:          c.file,
							Span:          ce.Span,
							Message:       fmt.Sprintf("imported function %q calls extern %q function %q in strict capability mode", fn.Name, callee.ExternABI, callee.Name),
							SuggestedEdit: "remove ambient FFI calls from strict-capability packages",
						}
					}
					return
				}
				if strings.IndexByte(ce.Callee, '.') > 0 {
					return
				}
				// Built-in names always mean the built-in: a local that hides one was renamed.
				if localCalls[ce] && !isBuiltinName(ce.Callee) {
					return
				}
				if isAmbientImpureBuiltin(ce.Callee) {
					ticket := capTicketForBuiltin(ce.Callee)
					found = &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_MISSING",
						File:          c.file,
						Span:          ce.Span,
						Message:       fmt.Sprintf("imported function %q calls ambient side-effect builtin %q without a %s capability ticket", fn.Name, ce.Callee, ticket),
						SuggestedEdit: fmt.Sprintf("update %q to accept a %s capability ticket instead of calling %q", fn.Name, ticket, ce.Callee),
					}
					return
				}
			})
			if found != nil {
				return found
			}
			impExtra := map[string]TypeRef{"result": fn.RetType}
			for _, p := range fn.Params {
				impExtra[p.Name] = p.Type
			}
			for _, ct := range fn.Contracts {
				if err := c.checkContractExprPurity(ct.Expr, "imported "+ct.Kind, impExtra); err != nil {
					return err
				}
			}
			// Under an active sandbox policy, also enforce capability method restrictions on imported packages
			// so a caller-supplied --dep-cert cannot smuggle denied capability calls past the sandbox.
			if c.sandbox != nil {
				if err := c.checkImportedSandboxCaps(fn); err != nil {
					return err
				}
			}
		}
	}
	if err := c.checkCExports(f); err != nil {
		return err
	}
	c.file = f.Path
	if (f.Package == "" && c.funcs["main"] == nil && len(cExportsInFile(f)) == 0) || (f.Package == "main" && len(f.Funcs) == 0) {
		return &Diagnostic{
			ErrorCode:     "E200_TYPE_ERROR",
			File:          c.file,
			Span:          Span{Line: 1, Col: 1},
			Message:       "missing entry point: `func main` is required",
			SuggestedEdit: "define `func main() i64` or declare a library package name",
		}
	}
	return nil
}

func (c *Checker) reachableImportedFuncs(f *File) map[string]bool {
	visited := make(map[string]bool)
	seenMeth := make(map[string]bool)
	var queue []*FnDecl
	enqueue := func(fn *FnDecl) {
		if fn == nil || visited[fn.Name] {
			return
		}
		visited[fn.Name] = true
		queue = append(queue, fn)
	}
	for _, fn := range f.Funcs {
		if !fn.Imported && fn.ExternABI == "" && len(fn.TypeParams) == 0 {
			enqueue(fn)
		}
	}
	enqueueMeth := func(meth string) {
		if meth == "" || seenMeth[meth] {
			return
		}
		seenMeth[meth] = true
		suffix := "." + meth
		for _, fn := range f.Funcs {
			if fn.Recv != nil && strings.HasSuffix(fn.Name, suffix) {
				enqueue(fn)
			}
		}
	}
	var walkStmts func([]Stmt)
	var walkExpr func(Expr)
	walkExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if fn, ok := c.funcs[ex.Name]; ok {
				enqueue(fn)
			}
		case *CallExpr:
			if fn, ok := c.funcs[ex.Callee]; ok {
				enqueue(fn)
			}
			if dot := strings.LastIndex(ex.Callee, "."); dot >= 0 {
				enqueueMeth(ex.Callee[dot+1:])
			}
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *TryExpr:
			walkExpr(ex.X)
		case *CoalesceExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *IndexExpr:
			if ex.BaseExpr != nil {
				walkExpr(ex.BaseExpr)
			}
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *FieldExpr:
			walkExpr(ex.X)
		case *SliceExpr:
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		case *FnLitExpr:
			walkStmts(ex.Body)
		}
	}
	walkStmts = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				walkExpr(s.Init)
			case *MultiVarDeclStmt:
				walkExpr(s.Init)
			case *MultiAssignStmt:
				walkExpr(s.Init)
			case *AssignStmt:
				walkExpr(s.Value)
			case *FieldAssignStmt:
				walkExpr(s.Value)
			case *IndexAssignStmt:
				walkExpr(s.Index)
				for _, r := range s.Rest {
					walkExpr(r)
				}
				walkExpr(s.Value)
			case *ReturnStmt:
				for _, v := range s.Values {
					walkExpr(v)
				}
				walkExpr(s.Value)
			case *ExprStmt:
				walkExpr(s.Expr)
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					walkStmts(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						walkExpr(v)
					}
					walkStmts(sc.Body)
				}
			case *WhileStmt:
				walkExpr(s.Cond)
				for _, inv := range s.Invariants {
					walkExpr(inv.Expr)
				}
				for _, dec := range s.Decreases {
					walkExpr(dec.Expr)
				}
				walkStmts(s.Body)
			case *RegionStmt:
				walkStmts(s.Body)
			case *GhostBlockStmt:
				walkStmts(s.Body)
			case *DeferStmt:
				walkStmts([]Stmt{s.Stmt})
			case *WithStmt:
				walkExpr(s.Target)
				walkStmts(s.Body)
			}
		}
	}
	for len(queue) > 0 {
		fn := queue[0]
		queue = queue[1:]
		for _, ct := range fn.Contracts {
			walkExpr(ct.Expr)
		}
		walkStmts(fn.Body)
	}
	for _, sd := range f.Structs {
		for _, inv := range sd.Invariants {
			walkExpr(inv.Expr)
		}
	}
	return visited
}

// importedNameUses resolves names in an imported body by scope: it returns the calls whose
// callee is a local in scope there, and an error for any use of an extern function as a value.
func (c *Checker) importedNameUses(fn *FnDecl) (map[*CallExpr]bool, *Diagnostic) {
	local := map[*CallExpr]bool{}
	idents := map[*string]Span{}
	forEachExpr(fn.Body, func(e Expr) {
		if id, ok := e.(*IdentExpr); ok {
			idents[&id.Name] = id.Span
		}
	})
	var found *Diagnostic
	r := &nameResolver{
		call: func(ce *CallExpr, inScope func(string) bool) {
			if inScope(ce.Callee) {
				local[ce] = true
			}
		},
		visit: func(p *string) {
			sp, isIdent := idents[p]
			if callee := c.funcs[*p]; found == nil && isIdent && callee != nil && callee.ExternABI != "" {
				found = &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("imported function %q uses extern %q function %q as a value in strict capability mode", fn.Name, callee.ExternABI, callee.Name),
					SuggestedEdit: "remove ambient FFI calls from strict-capability packages",
				}
			}
		},
	}
	r.fn(fn)
	return local, found
}

func (c *Checker) checkImportedSandboxCaps(fn *FnDecl) *Diagnostic {
	localTypes := c.collectLocalTypesBestEffort(fn)
	var found *Diagnostic
	walkCalls(fn.Body, func(ce *CallExpr) {
		if found != nil {
			return
		}
		if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
			recv := ce.Callee[:dot]
			meth := ce.Callee[dot+1:]
			if rty, ok := localTypes[recv]; ok && isCapType(rty.Name) {
				if diag := c.sandbox.checkCapMethod(rty.Name, meth, c.file, ce.Span); diag != nil {
					found = diag
				}
			}
		} else if ce.Callee == "sqlite_open_dir" {
			if diag := c.sandbox.checkCapMethod("Dir", "write_bytes", c.file, ce.Span); diag != nil {
				found = diag
			}
		} else if ce.Callee == "sqlite_open_dir_ro" {
			if diag := c.sandbox.checkCapMethod("Dir", "read_bytes", c.file, ce.Span); diag != nil {
				found = diag
			}
		}
	})
	return found
}

func fnHasClosure(stmts []Stmt) bool {
	found := false
	var walkExpr func(Expr)
	var walkStmts func([]Stmt)
	walkExpr = func(e Expr) {
		if e == nil || found {
			return
		}
		switch ex := e.(type) {
		case *FnLitExpr:
			found = true
		case *CallExpr:
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *TryExpr:
			walkExpr(ex.X)
		case *CoalesceExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *FieldExpr:
			walkExpr(ex.X)
		case *IndexExpr:
			walkExpr(ex.BaseExpr)
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *SliceExpr:
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		}
	}
	walkStmts = func(ss []Stmt) {
		for _, st := range ss {
			if found {
				return
			}
			switch s := st.(type) {
			case *VarDeclStmt:
				walkExpr(s.Init)
			case *MultiVarDeclStmt:
				walkExpr(s.Init)
			case *MultiAssignStmt:
				walkExpr(s.Init)
			case *AssignStmt:
				walkExpr(s.Value)
			case *FieldAssignStmt:
				walkExpr(s.Value)
			case *IndexAssignStmt:
				walkExpr(s.Index)
				walkExpr(s.Value)
			case *ReturnStmt:
				for _, v := range s.Values {
					walkExpr(v)
				}
				walkExpr(s.Value)
			case *ExprStmt:
				walkExpr(s.Expr)
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					walkStmts(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, sc := range s.Cases {
					walkStmts(sc.Body)
				}
			case *WhileStmt:
				walkExpr(s.Cond)
				for _, inv := range s.Invariants {
					walkExpr(inv.Expr)
				}
				for _, dec := range s.Decreases {
					walkExpr(dec.Expr)
				}
				walkStmts(s.Body)
			case *RegionStmt:
				walkStmts(s.Body)
			case *GhostBlockStmt:
				walkStmts(s.Body)
			case *DeferStmt:
				walkStmts([]Stmt{s.Stmt})
			case *WithStmt:
				walkExpr(s.Target)
				walkStmts(s.Body)
			}
		}
	}
	walkStmts(stmts)
	return found
}

func (c *Checker) pushBlockDecls(initial map[string]Span) {
	m := make(map[string]Span, len(initial))
	for k, v := range initial {
		m[k] = v
	}
	c.blockDecls = append(c.blockDecls, m)
}

func (c *Checker) popBlockDecls() {
	if len(c.blockDecls) > 0 {
		c.blockDecls = c.blockDecls[:len(c.blockDecls)-1]
	}
}

func (c *Checker) declareInBlock(name string, sp Span) *Diagnostic {
	if name == "" || name == "_" || len(c.blockDecls) == 0 {
		return nil
	}
	cur := c.blockDecls[len(c.blockDecls)-1]
	if prev, dup := cur[name]; dup {
		return &Diagnostic{
			ErrorCode:     "E200_TYPE_ERROR",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("duplicate variable declaration %q in the same block (previously declared at line %d)", name, prev.Line),
			SuggestedEdit: fmt.Sprintf("assign to %q with `=` instead of redeclaring it, or use a distinct name", name),
		}
	}
	cur[name] = sp
	return nil
}
