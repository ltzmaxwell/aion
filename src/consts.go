package main

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

type constKind int

const (
	ckInt constKind = iota
	ckFloat
	ckStr
	ckBool
)

// constVal is a compile-time value. typ is its run-time type; "" is an untyped literal,
// which is i64 (or f32/f64) unless the other operand or the declaration says otherwise.
type constVal struct {
	kind    constKind
	num     *big.Int // exact integer value
	ival    int64    // low 64 bits of num
	fval    float64
	ftext   string
	fsource bool // ftext came directly from a source float literal (or its negation)
	sval    string
	bval    bool
	typ     string
	stops   bool // computing it fails at run time; see constStop
}

func (v constVal) toExpr(sp Span) Expr {
	var base Expr
	switch v.kind {
	case ckInt:
		lit := &IntLitExpr{Span: sp}
		if v.num.IsInt64() {
			lit.Val = v.num.Int64()
			lit.UVal = uint64(lit.Val)
			lit.Typed = v.typ == "i64"
		} else {
			lit.UVal = v.num.Uint64()
			lit.Val = int64(lit.UVal)
			lit.Unsigned = true
		}
		base = lit
	case ckFloat:
		base = &FloatLitExpr{Val: v.fval, Text: v.ftext, Span: sp}
	case ckStr:
		return &StrLitExpr{Val: v.sval, Span: sp}
	case ckBool:
		return &BoolLitExpr{Val: v.bval, Span: sp}
	}
	if v.typ == "" || v.typ == "i64" {
		return base
	}
	return &CallExpr{Callee: v.typ, Args: []CallArg{{Mode: ModeValue, Expr: base, Span: sp}}, Span: sp}
}

func (v constVal) typeName() string {
	if v.typ != "" {
		return v.typ
	}
	return [...]string{"i64", "f64", "str", "bool"}[v.kind]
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

func intBits(typ string) uint {
	n, _ := strconv.Atoi(typ[1:])
	return uint(n)
}

// intFits reports whether v is a value of integer type typ.
func intFits(v *big.Int, typ string) bool {
	if typ[0] == 'u' {
		return v.Sign() >= 0 && v.BitLen() <= int(intBits(typ))
	}
	lim := new(big.Int).Lsh(big.NewInt(1), intBits(typ)-1)
	return v.Cmp(lim) < 0 && v.Cmp(new(big.Int).Neg(lim)) >= 0
}

// wrapInt keeps the low bits of v that fit in typ, as an integer cast does.
func wrapInt(v *big.Int, typ string) *big.Int {
	mod := new(big.Int).Lsh(big.NewInt(1), intBits(typ))
	r := new(big.Int).Mod(v, mod)
	if !intFits(r, typ) {
		r.Sub(r, mod)
	}
	return r
}

// constStop stands for a value whose computation fails, such as `1 / 0`. It keeps the type,
// so that an expression which never runs it is still checked.
func constStop(k constKind, typ string) constVal {
	return constVal{kind: k, num: big.NewInt(1), ival: 1, fval: 1, typ: typ, stops: true}
}

// carryStop is the outcome of an operation on a value that failed with the message failed.
func carryStop(v constVal, msg, failed string) (constVal, string) {
	if failed == "" || msg != "" && !v.stops {
		return v, msg
	}
	v.stops = true
	return v, failed
}

func constInt(v *big.Int, typ string) (constVal, string) {
	if typ == "" && !intFits(v, "i64") {
		return constStop(ckInt, typ), fmt.Sprintf("constant %s overflows i64", v)
	}
	if typ != "" && !intFits(v, typ) {
		return constStop(ckInt, typ), fmt.Sprintf("constant %s overflows %s", v, typ)
	}
	return constVal{kind: ckInt, num: v, ival: int64(wrapInt(v, "u64").Uint64()), typ: typ}, ""
}

func constFloat(v float64, typ string) (constVal, string) {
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
	return constVal{kind: ckFloat, fval: v, ftext: computedFloatText(v), typ: typ}, ""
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
func (v constVal) float(typ string) float64 {
	f := v.fval
	if v.kind == ckInt {
		f = intToFloat(v.num, typ)
	} else if typ == "f32" {
		if v.typ == "" && v.fsource {
			if f32, ok := parseFloat32Text(v.ftext); ok {
				return float64(f32)
			}
		}
		f = float64(float32(f))
	}
	return f
}

func intToFloat(n *big.Int, typ string) float64 {
	x := new(big.Float).SetInt(n)
	if typ == "f32" {
		f, _ := x.Float32()
		return float64(f)
	}
	f, _ := x.Float64()
	return f
}

// floatHolds reports whether the float type typ has exactly the value n.
func floatHolds(n *big.Int, typ string) bool {
	f := intToFloat(n, typ)
	return !math.IsInf(f, 0) && new(big.Float).SetInt(n).Cmp(big.NewFloat(f)) == 0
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
func cmpNums(l, r constVal) int {
	rat := func(v constVal) *big.Rat {
		if v.kind == ckInt {
			return new(big.Rat).SetInt(v.num)
		}
		return new(big.Rat).SetFloat64(v.fval)
	}
	return rat(l).Cmp(rat(r))
}

// constCast applies the cast `typ(v)` the way the compiled program would.
func constCast(v constVal, typ string) (constVal, string) {
	if v.kind != ckInt && v.kind != ckFloat {
		return constVal{}, fmt.Sprintf("cannot cast %s to %s", v.typeName(), typ)
	}
	if typ[0] == 'f' {
		return constFloat(v.float(typ), typ)
	}
	if v.kind == ckInt {
		return constInt(wrapInt(v.num, typ), typ)
	}
	n, _ := new(big.Float).SetFloat64(v.fval).Int(nil)
	if !intFits(n, typ) {
		n = new(big.Int)
	}
	return constInt(n, typ)
}

// constAs gives v the declared type typ, refusing any value that does not fit it.
func constAs(v constVal, ty TypeRef) (constVal, string) {
	bad := fmt.Sprintf("cannot use a %s value as %s", v.typeName(), formatTypeRefShort(ty))
	switch {
	case isIntType(ty.Name) && v.kind == ckInt:
		return constInt(v.num, ty.Name)
	case (ty.Name == "f32" || ty.Name == "f64") && (v.kind == ckInt || v.kind == ckFloat):
		if v.typ == "f64" && ty.Name == "f32" {
			return constVal{}, bad
		}
		if v.kind == ckInt && !floatHolds(v.num, ty.Name) {
			return constVal{}, fmt.Sprintf("%s cannot hold %s exactly", ty.Name, v.num)
		}
		return constFloat(v.float(ty.Name), ty.Name)
	case ty.Name == "str" && v.kind == ckStr, ty.Name == "bool" && v.kind == ckBool:
		return v, ""
	case !isNumType(ty.Name) && ty.Name != "str" && ty.Name != "bool":
		return constVal{}, fmt.Sprintf("a constant cannot have type %s", formatTypeRefShort(ty))
	}
	return constVal{}, bad
}

func evalConstUnary(op string, v constVal) (constVal, string) {
	switch {
	case op == "-" && v.kind == ckInt:
		return constInt(new(big.Int).Neg(v.num), v.typ)
	case op == "-" && v.kind == ckFloat:
		cv, msg := constFloat(-v.fval, v.typ)
		if msg == "" && v.typ == "" && v.fsource && v.ftext != "" {
			cv.ftext = negateFloatText(v.ftext)
			cv.fsource = true
		}
		return cv, msg
	case op == "!" && v.kind == ckBool:
		return constVal{kind: ckBool, bval: !v.bval}, ""
	}
	return constVal{}, fmt.Sprintf("operator %s does not apply to %s", op, v.typeName())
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

func evalConstBinary(op string, l, r constVal, b *constBudget) (constVal, string) {
	boolean := func(b bool) (constVal, string) { return constVal{kind: ckBool, bval: b}, "" }
	mismatch := fmt.Sprintf("operator %s does not apply to %s and %s", op, l.typeName(), r.typeName())
	compare := func(c int) (constVal, string) {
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
		return constVal{}, mismatch
	}
	switch {
	case l.kind == ckStr && r.kind == ckStr:
		if op == "+" {
			if n := len(l.sval) + len(r.sval); n > maxConstStrBytes {
				return constVal{}, fmt.Sprintf("constant string longer than %d bytes", maxConstStrBytes)
			} else if msg := b.take(n); msg != "" {
				return constVal{}, msg
			}
			return constVal{kind: ckStr, sval: l.sval + r.sval}, ""
		}
		return compare(strings.Compare(l.sval, r.sval))
	case l.kind == ckBool && r.kind == ckBool:
		switch op {
		case "&&":
			return boolean(l.bval && r.bval)
		case "||":
			return boolean(l.bval || r.bval)
		case "==>":
			return boolean(!l.bval || r.bval)
		case "==":
			return boolean(l.bval == r.bval)
		case "!=":
			return boolean(l.bval != r.bval)
		}
		return constVal{}, mismatch
	case l.kind == ckInt && r.kind == ckInt:
		return evalConstInts(op, l, r, compare, mismatch)
	case (l.kind == ckInt || l.kind == ckFloat) && (r.kind == ckInt || r.kind == ckFloat):
		typ := ""
		if l.typ == "f64" || r.typ == "f64" {
			typ = "f64"
		} else if l.typ == "f32" || r.typ == "f32" {
			typ = "f32"
		} else if strings.Contains("+-*/", op) && (l.typ != "" || r.typ != "") {
			typ = "f32"
		}
		in := typ
		if in == "" {
			in = "f64"
		}
		origRZero := (r.kind == ckInt && r.num.Sign() == 0) || (r.kind == ckFloat && r.fval == 0)
		// A float literal takes the type of the other side.
		for _, v := range []*constVal{&l, &r} {
			if v.kind == ckFloat && v.typ == "" && in == "f32" && (l.kind == r.kind || strings.Contains("+-*/", op)) {
				if v.fval = v.float(in); math.IsInf(v.fval, 0) {
					return constVal{}, "constant overflows f32"
				}
			}
		}
		if strings.Contains("+-*/", op) {
			for _, v := range []constVal{l, r} {
				if v.kind == ckInt && !floatHolds(v.num, in) {
					return constVal{}, fmt.Sprintf("%s cannot hold %s exactly", in, v.num)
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
	return constVal{}, mismatch
}

func evalConstInts(op string, l, r constVal, compare func(int) (constVal, string), mismatch string) (constVal, string) {
	// A literal takes the other operand's type when it fits; two different types meet in i64.
	typ := l.typ
	switch {
	case l.typ == "" && r.typ != "" && intFits(l.num, r.typ):
		typ = r.typ
	case r.typ != l.typ && !(r.typ == "" && l.typ != "" && intFits(r.num, l.typ)):
		typ = "i64"
	}
	bits := typ // of `&`, `|`, `^`, `<<` and `>>`, see bitType
	if l.typ == "u64" || op == "<<" || op == ">>" {
		bits = l.typ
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
	for _, v := range []constVal{l, r} {
		if at != "" && !intFits(v.num, at) {
			return constVal{}, fmt.Sprintf("operator %s works in %s here, which cannot hold %s", op, at, v.num)
		}
	}
	z := new(big.Int)
	switch op {
	case "+":
		return constInt(z.Add(l.num, r.num), typ)
	case "-":
		return constInt(z.Sub(l.num, r.num), typ)
	case "*":
		return constInt(z.Mul(l.num, r.num), typ)
	case "/", "%":
		if r.num.Sign() == 0 {
			return constStop(ckInt, typ), "division by zero in constant expression"
		}
		if op == "/" {
			return constInt(z.Quo(l.num, r.num), typ)
		}
		return constInt(z.Rem(l.num, r.num), typ)
	case "<<", ">>", "&", "|", "^":
		a, b := wrapInt(l.num, bits), wrapInt(r.num, bits)
		switch op {
		case "&":
			return constInt(z.And(a, b), resTyp)
		case "|":
			return constInt(z.Or(a, b), resTyp)
		case "^":
			return constInt(z.Xor(a, b), resTyp)
		}
		if r.num.Sign() < 0 || r.num.Cmp(big.NewInt(64)) >= 0 {
			return constStop(ckInt, resTyp), fmt.Sprintf("shift count %s is outside 0..63", r.num)
		}
		if op == "<<" {
			z.Lsh(a, uint(r.num.Int64()))
			if intBits(bits) == 64 {
				if resTyp == "" && !intFits(z, bits) {
					resTyp = bits
				}
				z = wrapInt(z, bits)
			}
			return constInt(z, resTyp)
		}
		return constInt(z.Rsh(a, uint(r.num.Int64())), resTyp)
	}
	return compare(l.num.Cmp(r.num))
}

func evalConst(e Expr, env map[string]constVal, iotaVal int64, b *constBudget) (constVal, string) {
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
		return constVal{kind: ckFloat, fval: ex.Val, ftext: ex.Text, fsource: true}, ""
	case *StrLitExpr:
		return constVal{kind: ckStr, sval: ex.Val}, ""
	case *BoolLitExpr:
		return constVal{kind: ckBool, bval: ex.Val}, ""
	case *IdentExpr:
		if ex.Name == "iota" {
			return constInt(big.NewInt(iotaVal), "")
		}
		if cv, ok := env[ex.Name]; ok {
			return cv, ""
		}
		return constVal{}, fmt.Sprintf("unresolved constant %q", ex.Name)
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if cv, ok2 := env[id.Name+"."+ex.Field]; ok2 {
				return cv, ""
			}
		}
		return constVal{}, fmt.Sprintf("unresolved qualified constant %q", ex.Field)
	case *UnaryExpr:
		sub, failed := evalConst(ex.X, env, iotaVal, b)
		if failed != "" && !sub.stops {
			return sub, failed
		}
		v, msg := evalConstUnary(ex.Op, sub)
		return carryStop(v, msg, failed)
	case *BinaryExpr:
		lv, failed := evalConst(ex.Left, env, iotaVal, b)
		if failed != "" && !lv.stops {
			return lv, failed
		}
		rv, rfailed := evalConst(ex.Right, env, iotaVal, b)
		if rfailed != "" && !rv.stops {
			return rv, rfailed
		}
		logic := ex.Op == "&&" || ex.Op == "||" || ex.Op == "==>"
		if failed == "" && !(logic && lv.kind == ckBool && lv.bval == (ex.Op == "||")) {
			failed = rfailed // the right side runs, so its failure counts
		}
		v, msg := evalConstBinary(ex.Op, lv, rv, b)
		return carryStop(v, msg, failed)
	case *CallExpr:
		if len(ex.TypeArgs) > 0 {
			return constVal{}, notGenericText(ex.Callee, ex.TypeArgs)
		}
		if len(ex.Args) == 1 && isNumType(ex.Callee) {
			sub, failed := evalConst(ex.Args[0].Expr, env, iotaVal, b)
			if failed != "" && !sub.stops {
				return sub, failed
			}
			v, msg := constCast(sub, ex.Callee)
			return carryStop(v, msg, failed)
		}
		if ex.Callee == sliceLit {
			return constVal{}, "a slice is not a compile-time constant; use `var`"
		}
		if ex.Callee == arrayLit {
			return constVal{}, "an array is not a compile-time constant; use `var`"
		}
		return constVal{}, fmt.Sprintf("non-constant call %q in const", ex.Callee)
	}
	return constVal{}, "expression is not a compile-time constant"
}

// evalConstExpr is evalConst for callers that only need to know whether e is constant.
func evalConstExpr(e Expr, env map[string]constVal, iotaVal int64, _ bool) (constVal, bool, string) {
	v, msg := evalConst(e, env, iotaVal, newConstBudget())
	return v, msg == "", msg
}

// evalConstDecl evaluates one declaration, applying its declared type.
func evalConstDecl(cd *ConstDecl, env map[string]constVal, b *constBudget) (constVal, string) {
	cv, msg := evalConst(cd.Init, env, cd.Iota, b)
	if msg == "" && cd.Type != nil {
		cv, msg = constAs(cv, *cd.Type)
	}
	if msg == "" && cv.kind == ckStr {
		if m := b.take(len(cv.sval)); m != "" {
			return constVal{}, m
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
	pkgEnv := map[string]constVal{}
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
func (in *constInliner) subst(cv constVal, sp Span) Expr {
	if cv.kind == ckStr {
		if msg := in.budget.take(len(cv.sval)); msg != "" {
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

func (in *constInliner) contracts(cts []Contract, env map[string]constVal, shadow map[string]bool) {
	for i := range cts {
		cts[i].Expr = in.expr(cts[i].Expr, env, shadow)
	}
}

// typeRef turns a constant used as a type argument (`Buf[N]`) into its value and
// resolves constants in contracts written on function types.
func (in *constInliner) typeRef(t *TypeRef, env map[string]constVal, shadow map[string]bool) {
	for i := range t.TypeArgs {
		ta := &t.TypeArgs[i]
		if cv, ok := env[ta.Name]; ok && cv.kind == ckInt && !shadow[ta.Name] {
			*ta = TypeRef{Name: "#const:" + cv.num.String(), Span: ta.Span}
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
				if cv.kind != ckInt || !cv.num.IsInt64() || cv.num.Sign() < 0 {
					in.fail(t.Span, fmt.Sprintf("array length constant %q must be a non-negative integer", t.ArrayLenName))
				} else {
					t.ArrayLen = cv.num.Int64()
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

func cloneConstEnv(src map[string]constVal) map[string]constVal {
	out := make(map[string]constVal, len(src))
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

func (in *constInliner) stmts(stmts []Stmt, env map[string]constVal, shadow map[string]bool) []Stmt {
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
func unshadowed(env map[string]constVal, shadow map[string]bool) map[string]constVal {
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
	if msg != "" || v.stops || !v.num.IsInt64() {
		return ex
	}
	return v.toExpr(ex.Span)
}

func (in *constInliner) expr(e Expr, env map[string]constVal, shadow map[string]bool) Expr {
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
