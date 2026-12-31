package ir

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

type ConstKind int

const (
	ckInt ConstKind = iota
	ckFloat
	ckStr
	ckBool
)

// ConstVal is a compile-time value. typ is its run-time type; "" is an untyped literal,
// which is i64 (or f32/f64) unless the other operand or the declaration says otherwise.
type ConstVal struct {
	Kind    ConstKind
	Num     *big.Int // exact integer value
	IVal    int64    // low 64 bits of num
	FVal    float64
	FText   string
	FSource bool // FText came directly from a source float literal (or its negation)
	SVal    string
	BVal    bool
	Typ     string
	Stops   bool // computing it fails at run time; see constStop
}

func (v ConstVal) toExpr(sp Span) Expr {
	var base Expr
	switch v.Kind {
	case ckInt:
		lit := &IntLitExpr{Span: sp}
		if v.Num.IsInt64() {
			lit.Val = v.Num.Int64()
			lit.UVal = uint64(lit.Val)
			lit.Typed = v.Typ == "i64"
		} else {
			lit.UVal = v.Num.Uint64()
			lit.Val = int64(lit.UVal)
			lit.Unsigned = true
		}
		base = lit
	case ckFloat:
		base = &FloatLitExpr{Val: v.FVal, Text: v.FText, Span: sp}
	case ckStr:
		return &StrLitExpr{Val: v.SVal, Span: sp}
	case ckBool:
		return &BoolLitExpr{Val: v.BVal, Span: sp}
	}
	if v.Typ == "" || v.Typ == "i64" {
		return base
	}
	return &CallExpr{Callee: v.Typ, Args: []CallArg{{Mode: ModeValue, Expr: base, Span: sp}}, Span: sp}
}

func (v ConstVal) typeName() string {
	if v.Typ != "" {
		return v.Typ
	}
	return [...]string{"i64", "f64", "str", "bool"}[v.Kind]
}

// floatText spells v so that it reads back as a float, never as an integer.
func floatText(v float64) string {
	txt := strconv.FormatFloat(v, 'g', -1, 64)
	if !strings.ContainsAny(txt, ".e") {
		txt += ".0"
	}
	return txt
}

func negateFloatText(s string) string {
	if strings.HasPrefix(s, "-") {
		return s[1:]
	}
	return "-" + s
}

// computedFloatText spells v as minimal f64 text, or exact decimal when that
// text rounds differently to f32 (such as an exact f32 midpoint tie).
func computedFloatText(v float64) string {
	txt := floatText(v)
	if f32, err := strconv.ParseFloat(txt, 32); err == nil || errors.Is(err, strconv.ErrRange) {
		if math.Float32bits(float32(f32)) == math.Float32bits(float32(v)) {
			return txt
		}
	}
	exact := new(big.Float).SetFloat64(v).Text('g', 200)
	if !strings.ContainsAny(exact, ".eE") {
		exact += ".0"
	}
	return exact
}

// constStop stands for a value whose computation fails, such as `1 / 0`. It keeps the type,
// so that an expression which never runs it is still checked.
func constStop(k ConstKind, typ string) ConstVal {
	return ConstVal{Kind: k, Num: big.NewInt(1), IVal: 1, FVal: 1, Typ: typ, Stops: true}
}

// carryStop is the outcome of an operation on a value that failed with the message failed.
func carryStop(v ConstVal, msg, failed string) (ConstVal, string) {
	if failed == "" || msg != "" && !v.Stops {
		return v, msg
	}
	v.Stops = true
	return v, failed
}

func constInt(v *big.Int, typ string) (ConstVal, string) {
	if typ == "" && !intFits(v, "i64") {
		return constStop(ckInt, typ), fmt.Sprintf("constant %s overflows i64", v)
	}
	if typ != "" && !intFits(v, typ) {
		return constStop(ckInt, typ), fmt.Sprintf("constant %s overflows %s", v, typ)
	}
	return ConstVal{Kind: ckInt, Num: v, IVal: int64(wrapInt(v, "u64").Uint64()), Typ: typ}, ""
}

func constFloat(v float64, typ string) (ConstVal, string) {
	if typ == "f32" {
		v = float64(float32(v))
	}
	if math.IsInf(v, 0) || math.IsNaN(v) {
		in := typ
		if in == "" {
			in = "f64"
		}
		return constStop(ckFloat, typ), "constant overflows " + in
	}
	return ConstVal{Kind: ckFloat, FVal: v, FText: computedFloatText(v), Typ: typ}, ""
}

// parseFloat32Text parses a source float literal directly to f32 (single rounding).
func parseFloat32Text(text string) (float32, bool) {
	if text == "" {
		return 0, false
	}
	clean := strings.ReplaceAll(text, "_", "")
	f32, err := strconv.ParseFloat(clean, 32)
	if err == nil || errors.Is(err, strconv.ErrRange) {
		return float32(f32), true
	}
	return 0, false
}

// float is v in the float type typ; a number that typ cannot hold exactly is rounded once.
func (v ConstVal) float(typ string) float64 {
	f := v.FVal
	if v.Kind == ckInt {
		f = intToFloat(v.Num, typ)
	} else if typ == "f32" {
		if v.Typ == "" && v.FSource {
			if f32, ok := parseFloat32Text(v.FText); ok {
				return float64(f32)
			}
		}
		f = float64(float32(f))
	}
	return f
}

// floatLiteral computes an expression of float literals as the compiled program does.
func floatLiteral(e Expr) float64 {
	switch x := e.(type) {
	case *FloatLitExpr:
		return x.Val
	case *IntLitExpr:
		if x.Unsigned {
			return float64(x.UVal)
		}
		return float64(x.Val)
	case *UnaryExpr:
		if x.Op == "+" {
			return floatLiteral(x.X)
		}
		return -floatLiteral(x.X)
	case *BinaryExpr:
		l, r := floatLiteral(x.Left), floatLiteral(x.Right)
		switch x.Op {
		case "+":
			return l + r
		case "-":
			return l - r
		case "*":
			return l * r
		}
		return l / r
	}
	return 0
}

// cmpNums compares the exact values of two numbers.
func cmpNums(l, r ConstVal) int {
	rat := func(v ConstVal) *big.Rat {
		if v.Kind == ckInt {
			return new(big.Rat).SetInt(v.Num)
		}
		return new(big.Rat).SetFloat64(v.FVal)
	}
	return rat(l).Cmp(rat(r))
}

// constCast applies the cast `typ(v)` the way the compiled program would.
func constCast(v ConstVal, typ string) (ConstVal, string) {
	if v.Kind != ckInt && v.Kind != ckFloat {
		return ConstVal{}, fmt.Sprintf("cannot cast %s to %s", v.typeName(), typ)
	}
	if typ[0] == 'f' {
		return constFloat(v.float(typ), typ)
	}
	if v.Kind == ckInt {
		return constInt(wrapInt(v.Num, typ), typ)
	}
	n, _ := new(big.Float).SetFloat64(v.FVal).Int(nil)
	if !intFits(n, typ) {
		n = new(big.Int)
	}
	return constInt(n, typ)
}

// constAs gives v the declared type typ, refusing any value that does not fit it.
func constAs(v ConstVal, ty TypeRef) (ConstVal, string) {
	bad := fmt.Sprintf("cannot use a %s value as %s", v.typeName(), formatTypeRefShort(ty))
	switch {
	case isIntType(ty.Name) && v.Kind == ckInt:
		return constInt(v.Num, ty.Name)
	case (ty.Name == "f32" || ty.Name == "f64") && (v.Kind == ckInt || v.Kind == ckFloat):
		if v.Typ == "f64" && ty.Name == "f32" {
			return ConstVal{}, bad
		}
		if v.Kind == ckInt && !floatHolds(v.Num, ty.Name) {
			return ConstVal{}, fmt.Sprintf("%s cannot hold %s exactly", ty.Name, v.Num)
		}
		return constFloat(v.float(ty.Name), ty.Name)
	case ty.Name == "str" && v.Kind == ckStr, ty.Name == "bool" && v.Kind == ckBool:
		return v, ""
	case !isNumType(ty.Name) && ty.Name != "str" && ty.Name != "bool":
		return ConstVal{}, fmt.Sprintf("a constant cannot have type %s", formatTypeRefShort(ty))
	}
	return ConstVal{}, bad
}

func evalConstUnary(op string, v ConstVal) (ConstVal, string) {
	switch {
	case op == "-" && v.Kind == ckInt:
		return constInt(new(big.Int).Neg(v.Num), v.Typ)
	case op == "-" && v.Kind == ckFloat:
		cv, msg := constFloat(-v.FVal, v.Typ)
		if msg == "" && v.Typ == "" && v.FSource && v.FText != "" {
			cv.FText = negateFloatText(v.FText)
			cv.FSource = true
		}
		return cv, msg
	case op == "!" && v.Kind == ckBool:
		return ConstVal{Kind: ckBool, BVal: !v.BVal}, ""
	}
	return ConstVal{}, fmt.Sprintf("operator %s does not apply to %s", op, v.typeName())
}

// Compile-time strings are capped so a short file cannot make the compiler build huge ones
// (`const b = a + a` doubles). The budget covers concatenations, const values and inlined uses.
const (
	maxConstStrBytes    = 1 << 20
	constStrBudgetBytes = 16 << 20
)

type constBudget struct{ left int64 }

func newConstBudget() *constBudget { return &constBudget{left: constStrBudgetBytes} }

// take spends n bytes and returns an error message once the budget is gone.
func (b *constBudget) take(n int) string {
	b.left -= int64(n)
	if b.left < 0 {
		return fmt.Sprintf("constant strings in this file exceed the compile-time budget of %d bytes", constStrBudgetBytes)
	}
	return ""
}

func evalConstBinary(op string, l, r ConstVal, b *constBudget) (ConstVal, string) {
	boolean := func(b bool) (ConstVal, string) { return ConstVal{Kind: ckBool, BVal: b}, "" }
	mismatch := fmt.Sprintf("operator %s does not apply to %s and %s", op, l.typeName(), r.typeName())
	compare := func(c int) (ConstVal, string) {
		switch op {
		case "==":
			return boolean(c == 0)
		case "!=":
			return boolean(c != 0)
		case "<":
			return boolean(c < 0)
		case "<=":
			return boolean(c <= 0)
		case ">":
			return boolean(c > 0)
		case ">=":
			return boolean(c >= 0)
		}
		return ConstVal{}, mismatch
	}
	switch {
	case l.Kind == ckStr && r.Kind == ckStr:
		if op == "+" {
			if n := len(l.SVal) + len(r.SVal); n > maxConstStrBytes {
				return ConstVal{}, fmt.Sprintf("constant string longer than %d bytes", maxConstStrBytes)
			} else if msg := b.take(n); msg != "" {
				return ConstVal{}, msg
			}
			return ConstVal{Kind: ckStr, SVal: l.SVal + r.SVal}, ""
		}
		return compare(strings.Compare(l.SVal, r.SVal))
	case l.Kind == ckBool && r.Kind == ckBool:
		switch op {
		case "&&":
			return boolean(l.BVal && r.BVal)
		case "||":
			return boolean(l.BVal || r.BVal)
		case "==>":
			return boolean(!l.BVal || r.BVal)
		case "==":
			return boolean(l.BVal == r.BVal)
		case "!=":
			return boolean(l.BVal != r.BVal)
		}
		return ConstVal{}, mismatch
	case l.Kind == ckInt && r.Kind == ckInt:
		return evalConstInts(op, l, r, compare, mismatch)
	case (l.Kind == ckInt || l.Kind == ckFloat) && (r.Kind == ckInt || r.Kind == ckFloat):
		typ := ""
		if l.Typ == "f64" || r.Typ == "f64" {
			typ = "f64"
		} else if l.Typ == "f32" || r.Typ == "f32" {
			typ = "f32"
		} else if strings.Contains("+-*/", op) && (l.Typ != "" || r.Typ != "") {
			typ = "f32"
		}
		in := typ
		if in == "" {
			in = "f64"
		}
		origRZero := (r.Kind == ckInt && r.Num.Sign() == 0) || (r.Kind == ckFloat && r.FVal == 0)
		// A float literal takes the type of the other side.
		for _, v := range []*ConstVal{&l, &r} {
			if v.Kind == ckFloat && v.Typ == "" && in == "f32" && (l.Kind == r.Kind || strings.Contains("+-*/", op)) {
				if v.FVal = v.float(in); math.IsInf(v.FVal, 0) {
					return ConstVal{}, "constant overflows f32"
				}
			}
		}
		if strings.Contains("+-*/", op) {
			for _, v := range []ConstVal{l, r} {
				if v.Kind == ckInt && !floatHolds(v.Num, in) {
					return ConstVal{}, fmt.Sprintf("%s cannot hold %s exactly", in, v.Num)
				}
			}
		}
		a, b := l.float(in), r.float(in)
		if in == "f32" {
			a32, b32 := float32(a), float32(b)
			switch op {
			case "+":
				return constFloat(float64(a32+b32), typ)
			case "-":
				return constFloat(float64(a32-b32), typ)
			case "*":
				return constFloat(float64(a32*b32), typ)
			case "/":
				if b32 == 0 {
					if !origRZero {
						return constStop(ckFloat, typ), "constant divisor underflows to zero in f32"
					}
					return constStop(ckFloat, typ), "division by zero in constant expression"
				}
				return constFloat(float64(a32/b32), typ)
			}
		}
		switch op {
		case "+":
			return constFloat(a+b, typ)
		case "-":
			return constFloat(a-b, typ)
		case "*":
			return constFloat(a*b, typ)
		case "/":
			if b == 0 {
				return constStop(ckFloat, typ), "division by zero in constant expression"
			}
			return constFloat(a/b, typ)
		}
		return compare(cmpNums(l, r))
	}
	return ConstVal{}, mismatch
}

func evalConstInts(op string, l, r ConstVal, compare func(int) (ConstVal, string), mismatch string) (ConstVal, string) {
	// A literal takes the other operand's type when it fits; two different types meet in i64.
	typ := l.Typ
	switch {
	case l.Typ == "" && r.Typ != "" && intFits(l.Num, r.Typ):
		typ = r.Typ
	case r.Typ != l.Typ && !(r.Typ == "" && l.Typ != "" && intFits(r.Num, l.Typ)):
		typ = "i64"
	}
	bits := typ // of `&`, `|`, `^`, `<<` and `>>`, see bitType
	if l.Typ == "u64" || op == "<<" || op == ">>" {
		bits = l.Typ
	}
	resTyp := bits
	if bits == "" {
		bits = "i64"
	}
	at := typ
	switch op {
	case "&", "|", "^":
		at = bits
	case "+", "-", "*", "/", "%":
	default:
		at = ""
	}
	for _, v := range []ConstVal{l, r} {
		if at != "" && !intFits(v.Num, at) {
			return ConstVal{}, fmt.Sprintf("operator %s works in %s here, which cannot hold %s", op, at, v.Num)
		}
	}
	z := new(big.Int)
	switch op {
	case "+":
		return constInt(z.Add(l.Num, r.Num), typ)
	case "-":
		return constInt(z.Sub(l.Num, r.Num), typ)
	case "*":
		return constInt(z.Mul(l.Num, r.Num), typ)
	case "/", "%":
		if r.Num.Sign() == 0 {
			return constStop(ckInt, typ), "division by zero in constant expression"
		}
		if op == "/" {
			return constInt(z.Quo(l.Num, r.Num), typ)
		}
		return constInt(z.Rem(l.Num, r.Num), typ)
	case "<<", ">>", "&", "|", "^":
		a, b := wrapInt(l.Num, bits), wrapInt(r.Num, bits)
		switch op {
		case "&":
			return constInt(z.And(a, b), resTyp)
		case "|":
			return constInt(z.Or(a, b), resTyp)
		case "^":
			return constInt(z.Xor(a, b), resTyp)
		}
		if r.Num.Sign() < 0 || r.Num.Cmp(big.NewInt(64)) >= 0 {
			return constStop(ckInt, resTyp), fmt.Sprintf("shift count %s is outside 0..63", r.Num)
		}
		if op == "<<" {
			z.Lsh(a, uint(r.Num.Int64()))
			if intBits(bits) == 64 {
				if resTyp == "" && !intFits(z, bits) {
					resTyp = bits
				}
				z = wrapInt(z, bits)
			}
			return constInt(z, resTyp)
		}
		return constInt(z.Rsh(a, uint(r.Num.Int64())), resTyp)
	}
	return compare(l.Num.Cmp(r.Num))
}

func evalConst(e Expr, env map[string]ConstVal, iotaVal int64, b *constBudget) (ConstVal, string) {
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return constInt(new(big.Int).SetUint64(ex.UVal), "u64")
		}
		if ex.Typed {
			return constInt(big.NewInt(ex.Val), "i64")
		}
		return constInt(big.NewInt(ex.Val), "")
	case *FloatLitExpr:
		return ConstVal{Kind: ckFloat, FVal: ex.Val, FText: ex.Text, FSource: true}, ""
	case *StrLitExpr:
		return ConstVal{Kind: ckStr, SVal: ex.Val}, ""
	case *BoolLitExpr:
		return ConstVal{Kind: ckBool, BVal: ex.Val}, ""
	case *IdentExpr:
		if ex.Name == "iota" {
			return constInt(big.NewInt(iotaVal), "")
		}
		if cv, ok := env[ex.Name]; ok {
			return cv, ""
		}
		return ConstVal{}, fmt.Sprintf("unresolved constant %q", ex.Name)
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if cv, ok2 := env[id.Name+"."+ex.Field]; ok2 {
				return cv, ""
			}
		}
		return ConstVal{}, fmt.Sprintf("unresolved qualified constant %q", ex.Field)
	case *UnaryExpr:
		sub, failed := evalConst(ex.X, env, iotaVal, b)
		if failed != "" && !sub.Stops {
			return sub, failed
		}
		v, msg := evalConstUnary(ex.Op, sub)
		return carryStop(v, msg, failed)
	case *BinaryExpr:
		lv, failed := evalConst(ex.Left, env, iotaVal, b)
		if failed != "" && !lv.Stops {
			return lv, failed
		}
		rv, rfailed := evalConst(ex.Right, env, iotaVal, b)
		if rfailed != "" && !rv.Stops {
			return rv, rfailed
		}
		logic := ex.Op == "&&" || ex.Op == "||" || ex.Op == "==>"
		if failed == "" && !(logic && lv.Kind == ckBool && lv.BVal == (ex.Op == "||")) {
			failed = rfailed // the right side runs, so its failure counts
		}
		v, msg := evalConstBinary(ex.Op, lv, rv, b)
		return carryStop(v, msg, failed)
	case *CallExpr:
		if len(ex.TypeArgs) > 0 {
			return ConstVal{}, notGenericText(ex.Callee, ex.TypeArgs)
		}
		if len(ex.Args) == 1 && isNumType(ex.Callee) {
			sub, failed := evalConst(ex.Args[0].Expr, env, iotaVal, b)
			if failed != "" && !sub.Stops {
				return sub, failed
			}
			v, msg := constCast(sub, ex.Callee)
			return carryStop(v, msg, failed)
		}
		if ex.Callee == sliceLit {
			return ConstVal{}, "a slice is not a compile-time constant; use `var`"
		}
		if ex.Callee == arrayLit {
			return ConstVal{}, "an array is not a compile-time constant; use `var`"
		}
		return ConstVal{}, fmt.Sprintf("non-constant call %q in const", ex.Callee)
	}
	return ConstVal{}, "expression is not a compile-time constant"
}

// evalConstExpr is evalConst for callers that only need to know whether e is constant.
func evalConstExpr(e Expr, env map[string]ConstVal, iotaVal int64, _ bool) (ConstVal, bool, string) {
	v, msg := evalConst(e, env, iotaVal, newConstBudget())
	return v, msg == "", msg
}

// evalConstDecl evaluates one declaration, applying its declared type.
func evalConstDecl(cd *ConstDecl, env map[string]ConstVal, b *constBudget) (ConstVal, string) {
	cv, msg := evalConst(cd.Init, env, cd.Iota, b)
	if msg == "" && cd.Type != nil {
		cv, msg = constAs(cv, *cd.Type)
	}
	if msg == "" && cv.Kind == ckStr {
		if m := b.take(len(cv.SVal)); m != "" {
			return ConstVal{}, m
		}
	}
	return cv, msg
}

// constRefs lists the names e reads, in the forms evalConst looks them up.
func constRefs(e Expr, out []string) []string {
	switch ex := e.(type) {
	case *IdentExpr:
		out = append(out, ex.Name)
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			out = append(out, id.Name+"."+ex.Field)
		}
	case *UnaryExpr:
		out = constRefs(ex.X, out)
	case *TryExpr:
		out = constRefs(ex.X, out)
	case *CoalesceExpr:
		out = constRefs(ex.Right, constRefs(ex.Left, out))
	case *BinaryExpr:
		out = constRefs(ex.Right, constRefs(ex.Left, out))
	case *CallExpr:
		for _, a := range ex.Args {
			out = constRefs(a.Expr, out)
		}
	}
	return out
}

func resolveConsts(f *File) *Diagnostic {
	constDiag := func(cd *ConstDecl, msg string) *Diagnostic {
		file := cd.File
		if file == "" {
			file = f.Path
		}
		return diagAt(file, cd.Span, "E200_TYPE_ERROR", fmt.Sprintf("const %q: %s", cd.Name, msg))
	}
	seen := map[string]bool{}
	for _, cd := range f.Consts {
		if cd.Name != "_" && seen[cd.Name] {
			return constDiag(cd, "declared twice")
		}
		seen[cd.Name] = true
	}
	pkgEnv := map[string]ConstVal{}
	budget := newConstBudget()
	index := map[string]int{}
	for i, cd := range f.Consts {
		if cd.Name != "_" {
			index[cd.Name] = i
		}
	}
	// Each constant is evaluated once, after the constants it reads (forward references allowed);
	// a cycle leaves its members unresolved.
	state := make([]uint8, len(f.Consts)) // 0 new, 1 in progress, 2 evaluated
	done := make([]bool, len(f.Consts))
	var resolve func(i int)
	resolve = func(i int) {
		if state[i] != 0 {
			return
		}
		state[i] = 1
		for _, name := range constRefs(f.Consts[i].Init, nil) {
			if j, ok := index[name]; ok {
				resolve(j)
			}
		}
		if cv, msg := evalConstDecl(f.Consts[i], pkgEnv, budget); msg == "" {
			pkgEnv[f.Consts[i].Name] = cv
			done[i] = true
		}
		state[i] = 2
	}
	for i := range f.Consts {
		resolve(i)
	}
	for i, cd := range f.Consts {
		if !done[i] {
			_, msg := evalConstDecl(cd, pkgEnv, budget)
			return constDiag(cd, msg)
		}
	}
	// Replace every const's Init with its resolved literal so imported deps carry pre-evaluated values
	for _, cd := range f.Consts {
		cd.Init = pkgEnv[cd.Name].toExpr(cd.Span)
	}
	in := &constInliner{file: f.Path, budget: budget, tempExprs: map[string]Expr{}}
	none := map[string]bool{}
	for _, sd := range f.Structs {
		if sd.Imported {
			continue
		}
		for i := range sd.Fields {
			in.typeRef(&sd.Fields[i].Type, pkgEnv, none)
		}
		for i := range sd.Invariants {
			iv := &sd.Invariants[i]
			iv.Expr = in.expr(iv.Expr, pkgEnv, map[string]bool{iv.Binder: true})
		}
	}
	for _, ed := range f.Enums {
		if ed.Imported {
			continue
		}
		for i := range ed.Variants {
			in.typeRef(&ed.Variants[i].Type, pkgEnv, none)
		}
	}
	for _, id := range f.Interfaces {
		if id.Imported {
			continue
		}
		for mi := range id.Methods {
			im := &id.Methods[mi]
			shadow := map[string]bool{}
			for _, p := range im.Params {
				shadow[p.Name] = true
			}
			for i := range im.Params {
				in.typeRef(&im.Params[i].Type, pkgEnv, shadow)
			}
			in.typeRef(&im.RetType, pkgEnv, shadow)
			for i := range im.RetTypes {
				in.typeRef(&im.RetTypes[i], pkgEnv, shadow)
			}
			in.contracts(im.Contracts, pkgEnv, shadow)
		}
	}
	// Inline constants into all non-imported function contracts and bodies (and resolve local consts!)
	for _, fn := range f.Funcs {
		if fn.Imported {
			continue
		}
		if fn.File != "" {
			in.file = fn.File
		}
		shadow := map[string]bool{}
		if fn.Recv != nil {
			shadow[fn.Recv.Name] = true
		}
		for _, p := range fn.Params {
			shadow[p.Name] = true
		}
		localEnv := cloneConstEnv(pkgEnv)
		for i := range fn.Params {
			in.typeRef(&fn.Params[i].Type, localEnv, shadow)
		}
		in.typeRef(&fn.RetType, localEnv, shadow)
		for i := range fn.RetTypes {
			in.typeRef(&fn.RetTypes[i], localEnv, shadow)
		}
		in.contracts(fn.Contracts, localEnv, shadow)
		in.tempExprs = map[string]Expr{}
		fn.Body = in.stmts(fn.Body, localEnv, shadow)
		if in.err != nil {
			return in.err
		}
	}
	return in.err
}

// constInliner replaces constant names by their values and keeps the first error.
type constInliner struct {
	file      string
	err       *Diagnostic
	budget    *constBudget
	tempExprs map[string]Expr
}

// subst is the expression for a use of cv; every copy of a string counts against the budget.
func (in *constInliner) subst(cv ConstVal, sp Span) Expr {
	if cv.Kind == ckStr {
		if msg := in.budget.take(len(cv.SVal)); msg != "" {
			in.fail(sp, msg)
		}
	}
	return cv.toExpr(sp)
}

func (in *constInliner) fail(sp Span, msg string) {
	if in.err == nil {
		in.err = diagAt(in.file, sp, "E200_TYPE_ERROR", msg)
	}
}

func (in *constInliner) contracts(cts []Contract, env map[string]ConstVal, shadow map[string]bool) {
	for i := range cts {
		cts[i].Expr = in.expr(cts[i].Expr, env, shadow)
	}
}

// typeRef turns a constant used as a type argument (`Buf[N]`) into its value and
// resolves constants in contracts written on function types.
func (in *constInliner) typeRef(t *TypeRef, env map[string]ConstVal, shadow map[string]bool) {
	for i := range t.TypeArgs {
		ta := &t.TypeArgs[i]
		if cv, ok := env[ta.Name]; ok && cv.Kind == ckInt && !shadow[ta.Name] {
			*ta = TypeRef{Name: "#const:" + cv.Num.String(), Span: ta.Span}
			continue
		}
		in.typeRef(ta, env, shadow)
	}
	for _, sub := range t.Inner {
		in.typeRef(sub, env, shadow)
	}
	if t.Name == "Array" {
		if t.ArrayLenName != "" && !shadow[t.ArrayLenName] {
			if cv, ok := env[t.ArrayLenName]; ok {
				if cv.Kind != ckInt || !cv.Num.IsInt64() || cv.Num.Sign() < 0 {
					in.fail(t.Span, fmt.Sprintf("array length constant %q must be a non-negative integer", t.ArrayLenName))
				} else {
					t.ArrayLen = cv.Num.Int64()
					t.ArrayLenName = ""
				}
			}
		}
		t.DType = innerKey(*t)
	} else if len(t.Inner) > 0 && (t.Name == "Slice" || t.Name == "Map" || t.Name == "Chan" || t.Name == "Mutex") {
		t.DType = innerKey(*t)
	}
	if ri := t.ResourceInv; ri != nil {
		sh := cloneShadow(shadow)
		sh[ri.Binder] = true
		ri.Expr = in.expr(ri.Expr, env, sh)
	}
	for i := range t.FnParams {
		in.typeRef(&t.FnParams[i], env, shadow)
	}
	if t.FnRet != nil {
		in.typeRef(t.FnRet, env, shadow)
	}
	if len(t.FnContracts) > 0 {
		sh := cloneShadow(shadow)
		for _, n := range t.FnParamNames {
			sh[n] = true
		}
		in.contracts(t.FnContracts, env, sh)
	}
}

func cloneConstEnv(src map[string]ConstVal) map[string]ConstVal {
	out := make(map[string]ConstVal, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func cloneShadow(src map[string]bool) map[string]bool {
	out := make(map[string]bool, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (in *constInliner) stmts(stmts []Stmt, env map[string]ConstVal, shadow map[string]bool) []Stmt {
	out := make([]Stmt, 0, len(stmts))
	here := map[string]bool{} // constants declared in this block
	for _, st := range stmts {
		switch s := st.(type) {
		case *ConstDeclStmt:
			for _, cd := range s.Decls {
				if cd.Name != "_" && here[cd.Name] {
					in.fail(cd.Span, fmt.Sprintf("const %q: declared twice", cd.Name))
				}
				here[cd.Name] = true
				cv, msg := evalConstDecl(cd, unshadowed(env, shadow), in.budget)
				if msg != "" {
					in.fail(cd.Span, fmt.Sprintf("const %q: %s", cd.Name, msg))
					cv, _ = constInt(new(big.Int), "")
				}
				env[cd.Name] = cv
				delete(shadow, cd.Name)
			}
			// Local const declarations are fully inlined at compile time
			continue
		case *VarDeclStmt:
			if here[s.Name] && s.Name != "_" {
				in.fail(s.Span, fmt.Sprintf("%q is already declared as a constant in this block", s.Name))
			}
			if s.Type != nil {
				in.typeRef(s.Type, env, shadow)
			}
			s.Init = in.expr(s.Init, env, shadow)
			// Keep one-use parser ordering temps inline when const folding yields a pure literal.
			if s.OrderTemp && s.OneUse && s.Type == nil && isPureLiteral(s.Init) {
				in.tempExprs[s.Name] = s.Init
				continue
			}
			if s.Name != "_" {
				shadow[s.Name] = true
			}
		case *MultiVarDeclStmt:
			s.Init = in.expr(s.Init, env, shadow)
			for _, nm := range s.Names {
				if nm != "_" {
					shadow[nm] = true
				}
			}
		case *AssignStmt:
			s.Value = in.expr(s.Value, env, shadow)
		case *MultiAssignStmt:
			s.Init = in.expr(s.Init, env, shadow)
		case *IndexAssignStmt:
			s.Index = in.expr(s.Index, env, shadow)
			for i := range s.Rest {
				s.Rest[i] = in.expr(s.Rest[i], env, shadow)
			}
			s.Value = in.expr(s.Value, env, shadow)
		case *FieldAssignStmt:
			s.Value = in.expr(s.Value, env, shadow)
		case *ReturnStmt:
			s.Value = in.expr(s.Value, env, shadow)
			for i := range s.Values {
				s.Values[i] = in.expr(s.Values[i], env, shadow)
			}
		case *ExprStmt:
			s.Expr = in.expr(s.Expr, env, shadow)
		case *IfStmt:
			s.Cond = in.expr(s.Cond, env, shadow)
			s.Then = in.stmts(s.Then, cloneConstEnv(env), cloneShadow(shadow))
			if len(s.Else) > 0 {
				s.Else = in.stmts(s.Else, cloneConstEnv(env), cloneShadow(shadow))
			}
		case *WhileStmt:
			s.Cond = in.expr(s.Cond, env, shadow)
			for i := range s.Invariants {
				s.Invariants[i].Expr = in.expr(s.Invariants[i].Expr, env, shadow)
			}
			for i := range s.Decreases {
				s.Decreases[i].Expr = in.expr(s.Decreases[i].Expr, env, shadow)
			}
			s.Body = in.stmts(s.Body, cloneConstEnv(env), cloneShadow(shadow))
		case *SwitchStmt:
			s.Expr = in.expr(s.Expr, env, shadow)
			for ci := range s.Cases {
				for vi := range s.Cases[ci].Values {
					s.Cases[ci].Values[vi] = in.expr(s.Cases[ci].Values[vi], env, shadow)
				}
				s.Cases[ci].Body = in.stmts(s.Cases[ci].Body, cloneConstEnv(env), cloneShadow(shadow))
			}
		case *MatchStmt:
			s.Expr = in.expr(s.Expr, env, shadow)
			for ai := range s.Arms {
				sh := cloneShadow(shadow)
				if s.Arms[ai].Binding != "" && s.Arms[ai].Binding != "_" {
					sh[s.Arms[ai].Binding] = true
				}
				s.Arms[ai].Body = in.stmts(s.Arms[ai].Body, cloneConstEnv(env), sh)
			}
		case *RegionStmt:
			s.Body = in.stmts(s.Body, cloneConstEnv(env), cloneShadow(shadow))
		case *WithStmt:
			s.Target = in.expr(s.Target, env, shadow)
			sh := cloneShadow(shadow)
			if s.Name != "" && s.Name != "_" {
				sh[s.Name] = true
			}
			s.Body = in.stmts(s.Body, cloneConstEnv(env), sh)
		case *GhostBlockStmt:
			s.Body = in.stmts(s.Body, cloneConstEnv(env), cloneShadow(shadow))
		case *DeferStmt:
			if s.Stmt != nil {
				res := in.stmts([]Stmt{s.Stmt}, cloneConstEnv(env), cloneShadow(shadow))
				if len(res) > 0 {
					s.Stmt = res[0]
				}
			}
		}
		out = append(out, st)
	}
	return out
}

// unshadowed drops the constants hidden by a variable of the same name.
func unshadowed(env map[string]ConstVal, shadow map[string]bool) map[string]ConstVal {
	out := cloneConstEnv(env)
	for n := range shadow {
		delete(out, n)
	}
	return out
}

// writtenNumber turns arithmetic on whole-number literals into one literal, so that `0 + 1 + b`
// takes the type of b as `1 + b` does. A result that does not fit i64 stays, to stop at run time.
func writtenNumber(ex *BinaryExpr) Expr {
	l, lok := ex.Left.(*IntLitExpr)
	r, rok := ex.Right.(*IntLitExpr)
	if !lok || !rok || l.Unsigned || r.Unsigned {
		return ex
	}
	switch ex.Op {
	case "+", "-", "*", "/", "%", "&", "|", "^", "<<", ">>":
	default:
		return ex
	}
	v, msg := evalConst(ex, nil, 0, nil)
	if msg != "" || v.Stops || !v.Num.IsInt64() {
		return ex
	}
	return v.toExpr(ex.Span)
}

func (in *constInliner) expr(e Expr, env map[string]ConstVal, shadow map[string]bool) Expr {
	if e == nil {
		return nil
	}
	switch ex := e.(type) {
	case *IdentExpr:
		if !shadow[ex.Name] {
			if te, ok := in.tempExprs[ex.Name]; ok {
				return te
			}
			if cv, ok := env[ex.Name]; ok {
				return in.subst(cv, ex.Span)
			}
		}
		return ex
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok && !shadow[id.Name] {
			if cv, ok2 := env[id.Name+"."+ex.Field]; ok2 {
				return in.subst(cv, ex.Span)
			}
		}
		ex.X = in.expr(ex.X, env, shadow)
		return ex
	case *UnaryExpr:
		ex.X = in.expr(ex.X, env, shadow)
		if lit, ok := ex.X.(*IntLitExpr); ok && ex.Op == "-" && !lit.Unsigned && lit.Val != math.MinInt64 {
			return &IntLitExpr{Val: -lit.Val, UVal: uint64(-lit.Val), Typed: lit.Typed, Span: ex.Span}
		}
		if lit, ok := ex.X.(*FloatLitExpr); ok && ex.Op == "-" {
			return &FloatLitExpr{Val: -lit.Val, Text: negateFloatText(lit.Text), Span: ex.Span}
		}
		return ex
	case *TryExpr:
		ex.X = in.expr(ex.X, env, shadow)
		return ex
	case *CoalesceExpr:
		ex.Left = in.expr(ex.Left, env, shadow)
		ex.Right = in.expr(ex.Right, env, shadow)
		return ex
	case *BinaryExpr:
		ex.Left = in.expr(ex.Left, env, shadow)
		ex.Right = in.expr(ex.Right, env, shadow)
		return writtenNumber(ex)
	case *CallExpr:
		in.typeRef(&TypeRef{TypeArgs: ex.TypeArgs}, env, shadow)
		if ex.MakeType != nil {
			in.typeRef(ex.MakeType, env, shadow)
		}
		for i := range ex.Args {
			ex.Args[i].Expr = in.expr(ex.Args[i].Expr, env, shadow)
		}
		return ex
	case *IndexExpr:
		if cv, ok := env[ex.Base]; ok && !shadow[ex.Base] {
			ex.Base, ex.BaseExpr = "", in.subst(cv, ex.Span)
		}
		ex.BaseExpr = in.expr(ex.BaseExpr, env, shadow)
		ex.Index = in.expr(ex.Index, env, shadow)
		for i := range ex.Rest {
			ex.Rest[i] = in.expr(ex.Rest[i], env, shadow)
		}
		return ex
	case *SliceExpr:
		ex.Lo = in.expr(ex.Lo, env, shadow)
		ex.Hi = in.expr(ex.Hi, env, shadow)
		if cv, ok := env[ex.Base]; ok && !shadow[ex.Base] {
			return sliceOf("", in.subst(cv, ex.Span), ex.Lo, ex.Hi, ex.Span)
		}
		return ex
	case *StructLitExpr:
		in.typeRef(&TypeRef{TypeArgs: ex.TypeArgs}, env, shadow)
		for i := range ex.Fields {
			ex.Fields[i].Value = in.expr(ex.Fields[i].Value, env, shadow)
		}
		return ex
	case *QuantExpr:
		ex.Collection = in.expr(ex.Collection, env, shadow)
		sh := cloneShadow(shadow)
		sh[ex.KeyVar] = true
		if ex.ValVar != "" {
			sh[ex.ValVar] = true
		}
		ex.Where = in.expr(ex.Where, env, sh)
		ex.Body = in.expr(ex.Body, env, sh)
		return ex
	case *FnLitExpr:
		sh := cloneShadow(shadow)
		for _, p := range ex.Params {
			sh[p.Name] = true
		}
		for i := range ex.Params {
			in.typeRef(&ex.Params[i].Type, env, shadow)
		}
		in.typeRef(&ex.RetType, env, shadow)
		in.contracts(ex.Contracts, env, sh)
		ex.Body = in.stmts(ex.Body, cloneConstEnv(env), sh)
		return ex
	}
	return e
}
