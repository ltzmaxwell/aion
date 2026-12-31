package gpu

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// kernelIR is a @kernel function whose one loop was shown to be independent per index, with every
// value typed the way the C back end types it. The GPU and MLIR back ends only print it.
type kernelIR struct {
	Name   string
	Params []*kVar
	Pre    []*kStmt // runs before the loop, touches locals only
	IV     *kVar
	Bound  *kExpr // i64
	Incl   bool   // `i <= Bound`
	Step   int64
	Body   []*kStmt
	Nested string // first loop inside Body ("line N"), "" when there is none
}

type kVar struct {
	Name    string
	Ty      string // "f32", "i64", "bool", ... (element type for slices)
	Slice   bool
	Mut     bool
	NeedLen bool // len(v) is used
	Changed bool // assigned after its declaration
	ID      int
}

type kStmt struct {
	Op   string // "decl", "set", "store", "if", "while", "break", "continue"
	Var  *kVar
	X    *kExpr // initial value, new value, stored value or condition
	Then []*kStmt
	Else []*kStmt
}

// kExpr.Op: "int", "float", "bool", "var", "len", "load", "cast", "neg", "not", "call", or an operator.
type kExpr struct {
	Op   string
	Ty   string
	Var  *kVar
	Name string
	I    uint64 // bits of an integer constant
	F    float64
	Text string // source spelling of a float constant
	A    []*kExpr
}

const kFloatConst = "flit" // a float constant that has not met a typed value yet

// kRefusal unwinds lowerKernel with the reason a kernel cannot be expressed.
type kRefusal string

type kLower struct {
	scopes  []map[string]*kVar
	iv      *kVar
	inLoop  bool
	nested  int
	k       *kernelIR
	nextVar int
}

func lowerKernel(fn *FnDecl) (k *kernelIR, refusal string) {
	defer func() {
		if r := recover(); r != nil {
			why, ok := r.(kRefusal)
			if !ok {
				panic(r)
			}
			k, refusal = nil, string(why)
		}
	}()
	l := &kLower{k: &kernelIR{Name: fn.Name}, scopes: []map[string]*kVar{{}}}
	if fn.RetType.Name != "" && fn.RetType.Name != "void" || len(fn.RetTypes) > 0 {
		l.refuse(fn.Span, "a kernel cannot return a value")
	}
	for _, p := range fn.Params {
		ty := p.Type.Name
		slice := ty == "Slice"
		if slice {
			ty = p.Type.DType
		}
		if !isKernelScalar(ty) {
			l.refuse(p.Span, "parameter %s has a type that a kernel cannot take", p.Name)
		}
		v := l.declare(p.Name, ty)
		v.Slice, v.Mut = slice, p.Mode == ModeMut
		if v.Mut && !slice {
			l.refuse(p.Span, "parameter %s is a single value that the kernel would have to hand back", p.Name)
		}
		l.k.Params = append(l.k.Params, v)
	}
	body := runtimeStmts(fn.Body)
	loopAt := -1
	for i, st := range body {
		if _, ok := st.(*WhileStmt); ok {
			loopAt = i
			break
		}
	}
	if loopAt < 0 {
		l.refuse(fn.Span, "a kernel needs one loop over the places it writes")
	}
	for _, st := range body[loopAt+1:] {
		if r, ok := st.(*ReturnStmt); !ok || r.Value != nil || len(r.Values) > 0 {
			l.refuse(st.StmtSpan(), "nothing may follow the loop")
		}
	}
	l.scopes = append(l.scopes, map[string]*kVar{})
	l.k.Pre = l.block(body[:loopAt])
	ws := body[loopAt].(*WhileStmt)
	cl := asCountingLoop(ws)
	if cl == nil {
		l.refuse(ws.Span, "the loop must have the form `for i < limit { ...; i = i + step }` with a constant step above 0")
	}
	if sc := scanLoop(cl); sc.why != "" {
		panic(kRefusal(sc.why))
	} else if sc.sum != "" {
		l.refuse(ws.Span, "%s carries a value from one turn to the next", sc.sum)
	} else if len(sc.writes) == 0 {
		l.refuse(ws.Span, "the loop writes no slice")
	}
	l.iv = l.lookup(cl.iv, ws.Span)
	if l.iv.Slice || l.iv.Ty != "i64" {
		l.refuse(ws.Span, "the loop counter %s must be an i64", cl.iv)
	}
	for _, p := range l.k.Params {
		if p == l.iv {
			l.refuse(ws.Span, "the loop counter %s must be a local variable", cl.iv)
		}
	}
	l.k.IV, l.k.Step, l.k.Incl = l.iv, cl.step, cl.incl
	bound := l.expr(cl.bound)
	if !isIntType(bound.Ty) || bound.Ty == "u64" {
		l.refuse(ws.Span, "the loop's limit must be an integer that fits in i64")
	}
	l.k.Bound = l.convert(bound, "i64", ws.Span)
	l.inLoop = true
	l.scopes = append(l.scopes, map[string]*kVar{})
	l.k.Body = l.block(cl.body)
	return l.k, ""
}

func isKernelScalar(ty string) bool {
	return isIntType(ty) || ty == "f32" || ty == "f64" || ty == "bool"
}

func (l *kLower) refuse(sp Span, format string, args ...any) {
	panic(kRefusal(fmt.Sprintf("line %d: ", sp.Line) + fmt.Sprintf(format, args...)))
}

func (l *kLower) declare(name, ty string) *kVar {
	v := &kVar{Name: name, Ty: ty, ID: l.nextVar}
	l.nextVar++
	l.scopes[len(l.scopes)-1][name] = v
	return v
}

func (l *kLower) lookup(name string, sp Span) *kVar {
	for i := len(l.scopes) - 1; i >= 0; i-- {
		if v := l.scopes[i][name]; v != nil {
			return v
		}
	}
	l.refuse(sp, "%s is not a parameter or a local variable of the kernel", name)
	return nil
}

// block lowers statements in the current scope; nested opens a scope of its own.
func (l *kLower) block(stmts []Stmt) []*kStmt {
	var out []*kStmt
	for _, st := range runtimeStmts(stmts) {
		out = append(out, l.stmt(st))
	}
	return out
}

func (l *kLower) scoped(stmts []Stmt) []*kStmt {
	l.scopes = append(l.scopes, map[string]*kVar{})
	defer func() { l.scopes = l.scopes[:len(l.scopes)-1] }()
	return l.block(stmts)
}

func (l *kLower) stmt(st Stmt) *kStmt {
	sp := st.StmtSpan()
	switch s := st.(type) {
	case *VarDeclStmt:
		x := l.expr(s.Init)
		ty := x.Ty
		if s.Type != nil && s.Type.Name != "" {
			ty = s.Type.Name
		} else if ty == kFloatConst {
			ty = "f32"
		}
		if !isKernelScalar(ty) {
			l.refuse(sp, "local %s has a type that a kernel cannot hold", s.Name)
		}
		x = l.convert(x, ty, sp)
		return &kStmt{Op: "decl", Var: l.declare(s.Name, ty), X: x}
	case *AssignStmt:
		v := l.lookup(s.Name, sp)
		if v.Slice {
			l.refuse(sp, "%s cannot be replaced as a whole", s.Name)
		}
		v.Changed = true
		return &kStmt{Op: "set", Var: v, X: l.convert(l.expr(s.Value), v.Ty, sp)}
	case *IndexAssignStmt:
		v := l.lookup(s.Base, sp)
		if !v.Slice || !v.Mut || len(s.Rest) > 0 {
			l.refuse(sp, "%s is not a `mut` slice parameter", s.Base)
		}
		if !l.inLoop {
			l.refuse(sp, "%s is written outside the loop", s.Base)
		}
		return &kStmt{Op: "store", Var: v, X: l.convert(l.expr(s.Value), v.Ty, sp)}
	case *IfStmt:
		c := l.cond(s.Cond)
		return &kStmt{Op: "if", X: c, Then: l.scoped(s.Then), Else: l.scoped(s.Else)}
	case *WhileStmt:
		if l.k.Nested == "" {
			l.k.Nested = fmt.Sprintf("line %d", sp.Line)
		}
		c := l.cond(s.Cond)
		l.nested++
		defer func() { l.nested-- }()
		return &kStmt{Op: "while", X: c, Then: l.scoped(s.Body)}
	case *BreakStmt:
		return &kStmt{Op: "break"}
	case *ContinueStmt:
		return &kStmt{Op: "continue"}
	case *ExprStmt:
		if ce, ok := s.Expr.(*CallExpr); ok && !kernelCalls[ce.Callee] {
			l.refuse(sp, "calls %s, which has no kernel form", ce.Callee)
		}
	}
	l.refuse(sp, "this kind of statement has no kernel form (%s)", nodeName(st))
	return nil
}

func (l *kLower) cond(e Expr) *kExpr {
	c := l.expr(e)
	if c.Ty != "bool" {
		l.refuse(e.ExprSpan(), "the condition is not a bool")
	}
	return c
}

func (l *kLower) expr(e Expr) *kExpr {
	if e == nil {
		panic(kRefusal("a value is missing"))
	}
	sp := e.ExprSpan()
	switch x := e.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			return &kExpr{Op: "int", Ty: "u64", I: x.UVal}
		}
		return &kExpr{Op: "int", Ty: "i64", I: uint64(x.Val)}
	case *FloatLitExpr:
		return &kExpr{Op: "float", Ty: kFloatConst, F: x.Val, Text: x.Text}
	case *BoolLitExpr:
		c := &kExpr{Op: "bool", Ty: "bool"}
		if x.Val {
			c.I = 1
		}
		return c
	case *IdentExpr:
		v := l.lookup(x.Name, sp)
		if v.Slice {
			l.refuse(sp, "%s can only be used as %s[...] or len(%s)", x.Name, x.Name, x.Name)
		}
		return &kExpr{Op: "var", Ty: v.Ty, Var: v}
	case *IndexExpr:
		if x.BaseExpr != nil || len(x.Rest) > 0 {
			l.refuse(sp, "only parameters can be indexed")
		}
		v := l.lookup(x.Base, sp)
		if !v.Slice {
			l.refuse(sp, "%s is not a slice parameter", x.Base)
		}
		return &kExpr{Op: "load", Ty: v.Ty, Var: v, A: []*kExpr{l.convert(l.expr(x.Index), "i64", sp)}}
	case *UnaryExpr:
		a := l.expr(x.X)
		if x.Op == "!" {
			if a.Ty != "bool" {
				l.refuse(sp, "! needs a bool")
			}
			return &kExpr{Op: "not", Ty: "bool", A: []*kExpr{a}}
		}
		if x.Op != "-" || a.Ty == "bool" {
			l.refuse(sp, "operator %s has no kernel form here", x.Op)
		}
		if a.Op == "float" && a.Ty == kFloatConst {
			return &kExpr{Op: "float", Ty: kFloatConst, F: -a.F}
		}
		return &kExpr{Op: "neg", Ty: a.Ty, A: []*kExpr{a}}
	case *BinaryExpr:
		return l.binary(x)
	case *CallExpr:
		return l.call(x)
	}
	l.refuse(sp, "this kind of expression has no kernel form (%s)", nodeName(e))
	return nil
}

func isFloatTy(ty string) bool { return ty == "f32" || ty == "f64" || ty == kFloatConst }

func (l *kLower) binary(x *BinaryExpr) *kExpr {
	a, b := l.expr(x.Left), l.expr(x.Right)
	sp := x.Span
	mk := func(op, ty string, a, b *kExpr) *kExpr { return &kExpr{Op: op, Ty: ty, A: []*kExpr{a, b}} }
	switch x.Op {
	case "&&", "||", "==>":
		if a.Ty != "bool" || b.Ty != "bool" {
			l.refuse(sp, "%s needs two bools", x.Op)
		}
		if x.Op == "==>" {
			return mk("||", "bool", &kExpr{Op: "not", Ty: "bool", A: []*kExpr{a}}, b)
		}
		return mk(x.Op, "bool", a, b)
	case "+", "-", "*", "/", "%":
		if a.Ty == "bool" || b.Ty == "bool" {
			l.refuse(sp, "%s needs two numbers", x.Op)
		}
		ty := resolveBinArithType(x.Op, x.Left, x.Right, a.Ty, b.Ty)
		if ty == kFloatConst {
			return l.foldFloat(x, l.floatVal(a, sp), l.floatVal(b, sp))
		}
		if x.Op == "%" && isFloatTy(ty) {
			l.refuse(sp, "%% needs integers")
		}
		return mk(x.Op, ty, l.convert(a, ty, sp), l.convert(b, ty, sp))
	case "&", "|", "^", "<<", ">>":
		if isFloatTy(a.Ty) || isFloatTy(b.Ty) {
			l.refuse(sp, "%s needs integers", x.Op)
		}
		in, ty := "i64", bitType(x.Op, x.Left, x.Right, a.Ty, b.Ty)
		if a.Ty == "u64" {
			in = "u64"
		}
		if lit, ok := x.Right.(*IntLitExpr); ok && (x.Op == "<<" || x.Op == ">>") && (lit.Unsigned || lit.Val < 0 || lit.Val > 63) {
			l.refuse(sp, "the shift count is out of range")
		}
		return l.convert(mk(x.Op, in, l.convert(a, in, sp), l.convert(b, in, sp)), ty, sp)
	case "==", "!=", "<", "<=", ">", ">=":
		if a.Ty == "bool" && b.Ty == "bool" {
			return mk(x.Op, "bool", a, b)
		}
		if a.Ty == "bool" || b.Ty == "bool" {
			l.refuse(sp, "%s compares a bool with a number", x.Op)
		}
		ty := unify(a.Ty, b.Ty)
		if ty == kFloatConst {
			ty = "f64"
		}
		for _, v := range []*kExpr{a, b} {
			if isIntType(v.Ty) && isFloatTy(ty) && !l.floatKeeps(v, ty) {
				l.refuse(sp, "compares %s with %s, which may lose digits: convert one side", v.Ty, ty)
			}
		}
		if (a.Ty == "u64") != (b.Ty == "u64") && !isFloatTy(ty) {
			other, lit := a, x.Left
			if a.Ty == "u64" {
				other, lit = b, x.Right
			}
			v, isLit := lit.(*IntLitExpr)
			if !(isLit && v.Val >= 0) && !strings.HasPrefix(other.Ty, "u") {
				l.refuse(sp, "compares u64 with a signed integer")
			}
			ty = "u64"
		}
		return mk(x.Op, "bool", l.convert(a, ty, sp), l.convert(b, ty, sp))
	}
	l.refuse(sp, "operator %s has no kernel form", x.Op)
	return nil
}

// floatKeeps reports whether the float type ty holds every value of the integer v exactly.
func (l *kLower) floatKeeps(v *kExpr, ty string) bool {
	if v.Op == "int" {
		n := new(big.Int).SetUint64(v.I)
		return floatHolds(wrapInt(n, v.Ty), ty)
	}
	return intBits(v.Ty) <= 16 || intBits(v.Ty) == 32 && ty == "f64"
}

func (l *kLower) floatVal(e *kExpr, sp Span) float64 {
	switch e.Op {
	case "float":
		return e.F
	case "int":
		if e.Ty == "u64" {
			return float64(e.I)
		}
		return float64(int64(e.I))
	case "neg":
		if len(e.A) == 1 {
			return -l.floatVal(e.A[0], sp)
		}
	}
	l.refuse(sp, "internal: unexpected kernel float-constant node %q", e.Op)
	return 0
}

func (l *kLower) foldFloat(x *BinaryExpr, a, b float64) *kExpr {
	r := 0.0
	switch x.Op {
	case "+":
		r = a + b
	case "-":
		r = a - b
	case "*":
		r = a * b
	case "/":
		r = a / b
	default:
		l.refuse(x.Span, "%% needs integers")
	}
	return &kExpr{Op: "float", Ty: kFloatConst, F: r}
}

func (l *kLower) call(x *CallExpr) *kExpr {
	sp := x.Span
	if !kernelCalls[x.Callee] {
		l.refuse(sp, "calls %s, which has no kernel form", x.Callee)
	}
	want := 1
	if x.Callee == "pow" {
		want = 2
	}
	if len(x.Args) != want {
		l.refuse(sp, "%s takes %d argument(s)", x.Callee, want)
	}
	if x.Callee == "len" {
		id, ok := x.Args[0].Expr.(*IdentExpr)
		if !ok {
			l.refuse(sp, "len needs a slice parameter")
		}
		v := l.lookup(id.Name, sp)
		if !v.Slice {
			l.refuse(sp, "len needs a slice parameter")
		}
		v.NeedLen = true
		return &kExpr{Op: "len", Ty: "i64", Var: v}
	}
	var args []*kExpr
	for _, a := range x.Args {
		args = append(args, l.expr(a.Expr))
	}
	if isKernelScalar(x.Callee) {
		return l.convert(args[0], x.Callee, sp)
	}
	ty := "f32"
	for _, a := range args {
		if a.Ty == "bool" {
			l.refuse(sp, "%s needs numbers", x.Callee)
		}
		if a.Ty == "f64" {
			ty = "f64"
		}
	}
	for i := range args {
		args[i] = l.convert(args[i], ty, sp)
	}
	if x.Callee == "rsqrt" {
		one := &kExpr{Op: "float", Ty: ty, F: 1, Text: "1.0"}
		return &kExpr{Op: "/", Ty: ty, A: []*kExpr{one, {Op: "call", Name: "sqrt", Ty: ty, A: args}}}
	}
	return &kExpr{Op: "call", Name: x.Callee, Ty: ty, A: args}
}

func (l *kLower) convert(x *kExpr, to string, sp Span) *kExpr {
	if x.Ty == to {
		return x
	}
	if x.Ty == kFloatConst {
		x = &kExpr{Op: "float", Ty: "f64", F: x.F, Text: x.Text}
		if to == "f32" || to == "f64" {
			x.Ty = to
			if f := x.value(); math.IsInf(f, 0) || math.IsNaN(f) {
				l.refuse(sp, "a constant does not fit in %s", to)
			}
			return x
		}
	}
	if x.Ty == "bool" && to != "i64" || to == "bool" {
		l.refuse(sp, "a %s cannot become a %s in a kernel", x.Ty, to)
	}
	if x.Op == "int" && isIntType(to) {
		return &kExpr{Op: "int", Ty: to, I: wrapBits(x.I, to)}
	}
	return &kExpr{Op: "cast", Ty: to, A: []*kExpr{x}}
}

// value is the number a typed float constant stands for, rounded once from its source text.
func (x *kExpr) value() float64 {
	if x.Ty == "f32" {
		if x.Text != "" {
			f, _ := strconv.ParseFloat(x.Text, 32)
			return f
		}
		return float64(float32(x.F))
	}
	return x.F
}

func isSigned(ty string) bool { return strings.HasPrefix(ty, "i") }

// wrapBits keeps the low bits of v that fit in ty, sign-extended for signed types.
func wrapBits(v uint64, ty string) uint64 {
	sh := 64 - intBits(ty)
	if isSigned(ty) {
		return uint64(int64(v<<sh) >> sh)
	}
	return v << sh >> sh
}

// floatToIntRange gives the test under which a float-to-integer conversion is defined; everything
// else becomes 0, as in SPEC section 3.4. loOp is ">" or ">=", the upper end is always excluded.
func floatToIntRange(from, to string) (loOp string, lo, hi float64) {
	bits := int(intBits(to))
	if !isSigned(to) {
		return ">=", 0, math.Ldexp(1, bits)
	}
	lo, hi = -math.Ldexp(1, bits-1), math.Ldexp(1, bits-1)
	if exact := lo - 1; exact != lo && (from == "f64" || float64(float32(exact)) == exact) {
		return ">", exact, hi
	}
	return ">=", lo, hi
}

// usesF64 reports the first place that needs a 64-bit float, which Metal does not have.
func (k *kernelIR) usesF64() string {
	for _, p := range k.Params {
		if p.Ty == "f64" {
			return "parameter " + p.Name
		}
	}
	found := ""
	var ex func(x *kExpr)
	ex = func(x *kExpr) {
		if x == nil {
			return
		}
		if x.Ty == "f64" && found == "" {
			found = "a value"
		}
		for _, a := range x.A {
			ex(a)
		}
	}
	var st func(list []*kStmt)
	st = func(list []*kStmt) {
		for _, s := range list {
			if s.Op == "decl" && s.Var.Ty == "f64" && found == "" {
				found = "local " + s.Var.Name
			}
			ex(s.X)
			st(s.Then)
			st(s.Else)
		}
	}
	st(k.Pre)
	ex(k.Bound)
	st(k.Body)
	return found
}

// accelDialect is what differs between the two C-like kernel languages.
type accelDialect struct {
	types    map[string]string
	i64, u64 string // suffix of 64-bit constants
	fn       func(name, ty string) string
	reserved map[string]bool
}

type accelPrinter struct {
	d     *accelDialect
	b     strings.Builder
	names map[*kVar]string
	lens  map[*kVar]string
	used  map[string]bool
	iv    *kVar
}

const accelCWords = `auto bool break case catch char class const constexpr continue default delete do double else enum
explicit export extern false float for friend goto if inline int long mutable namespace new operator private protected
public register return short signed sizeof static struct switch template this throw true try typedef typename union
unsigned using virtual void volatile while and or not xor bitand bitor compl int8_t int16_t int32_t int64_t uint8_t
uint16_t uint32_t uint64_t size_t sqrt exp log cos sin pow tid gsize main NAN INFINITY M_PI M_E`

func newAccelPrinter(d *accelDialect, k *kernelIR) *accelPrinter {
	p := &accelPrinter{d: d, names: map[*kVar]string{}, lens: map[*kVar]string{}, used: map[string]bool{}}
	for _, v := range k.Params {
		p.name(v)
	}
	for _, v := range k.Params {
		if v.NeedLen {
			p.lens[v] = p.fresh(v.Name + "_len")
		}
	}
	return p
}

func (p *accelPrinter) fresh(want string) string {
	n := want
	for i := 2; p.used[n] || p.d.reserved[n] || strings.HasPrefix(n, "__"); i++ {
		n = fmt.Sprintf("%s_%d", strings.TrimLeft(want, "_"), i)
	}
	p.used[n] = true
	return n
}

func (p *accelPrinter) name(v *kVar) string {
	if p.names[v] == "" {
		p.names[v] = p.fresh(v.Name)
	}
	return p.names[v]
}

func (p *accelPrinter) kernelBody(k *kernelIR) string {
	p.iv = k.IV
	p.stmts(k.Pre, "    ")
	iv, long := p.name(k.IV), p.d.types["i64"]
	cmp := "<"
	if k.Incl {
		cmp = "<="
	}
	step := fmt.Sprintf("%d%s", k.Step, p.d.i64)
	fmt.Fprintf(&p.b, "    // each thread takes every gsize-th turn of the loop\n")
	fmt.Fprintf(&p.b, "    for (%s = %s + (%s)tid * %s; %s %s %s; %s += (%s)gsize * %s) {\n",
		iv, iv, long, step, iv, cmp, p.expr(k.Bound), iv, long, step)
	p.stmts(k.Body, "        ")
	p.b.WriteString("    }\n")
	return p.b.String()
}

func (p *accelPrinter) stmts(list []*kStmt, in string) {
	for _, s := range list {
		switch s.Op {
		case "decl":
			x := p.expr(s.X)
			fmt.Fprintf(&p.b, "%s%s %s = %s;\n", in, p.d.types[s.Var.Ty], p.name(s.Var), x)
		case "set":
			fmt.Fprintf(&p.b, "%s%s = %s;\n", in, p.name(s.Var), p.expr(s.X))
		case "store":
			fmt.Fprintf(&p.b, "%s%s[%s] = %s;\n", in, p.name(s.Var), p.name(p.iv), p.expr(s.X))
		case "if":
			fmt.Fprintf(&p.b, "%sif (%s) {\n", in, p.expr(s.X))
			p.stmts(s.Then, in+"    ")
			if len(s.Else) > 0 {
				fmt.Fprintf(&p.b, "%s} else {\n", in)
				p.stmts(s.Else, in+"    ")
			}
			fmt.Fprintf(&p.b, "%s}\n", in)
		case "while":
			fmt.Fprintf(&p.b, "%swhile (%s) {\n", in, p.expr(s.X))
			p.stmts(s.Then, in+"    ")
			fmt.Fprintf(&p.b, "%s}\n", in)
		default:
			fmt.Fprintf(&p.b, "%s%s;\n", in, s.Op)
		}
	}
}

func (p *accelPrinter) floatConst(v float64, ty string) string {
	digits, suffix := 17, ""
	if ty == "f32" {
		digits, suffix = 9, "f"
	}
	t := strconv.FormatFloat(v, 'g', digits, 64)
	if short := strconv.FormatFloat(v, 'g', -1, int(intBits(ty))); len(short) < len(t) {
		t = short
	}
	if !strings.ContainsAny(t, ".e") {
		t += ".0"
	}
	if strings.HasPrefix(t, "-") {
		return "(" + t + suffix + ")"
	}
	return t + suffix
}

func (p *accelPrinter) intConst(bits uint64, ty string) string {
	switch {
	case ty == "u64":
		return fmt.Sprintf("%d%s", bits, p.d.u64)
	case !isSigned(ty):
		return fmt.Sprintf("((%s)%d)", p.d.types[ty], bits)
	}
	t := fmt.Sprintf("%d", int64(bits))
	if ty == "i64" {
		if int64(bits) == math.MinInt64 {
			return fmt.Sprintf("(-%d%s - 1%s)", int64(math.MaxInt64), p.d.i64, p.d.i64)
		}
		t += p.d.i64
	} else {
		t = fmt.Sprintf("((%s)%s)", p.d.types[ty], t)
	}
	if strings.HasPrefix(t, "-") {
		return "(" + t + ")"
	}
	return t
}

func (p *accelPrinter) expr(x *kExpr) string {
	ct := p.d.types[x.Ty]
	switch x.Op {
	case "int":
		return p.intConst(x.I, x.Ty)
	case "float":
		return p.floatConst(x.value(), x.Ty)
	case "bool":
		return strconv.FormatBool(x.I != 0)
	case "var":
		return p.name(x.Var)
	case "len":
		return p.lens[x.Var]
	case "load":
		return fmt.Sprintf("%s[%s]", p.name(x.Var), p.expr(x.A[0]))
	case "not":
		return fmt.Sprintf("(!%s)", p.expr(x.A[0]))
	case "neg":
		a := p.expr(x.A[0])
		if isFloatTy(x.Ty) {
			return fmt.Sprintf("(-%s)", a)
		}
		return fmt.Sprintf("((%s)(0 - (%s)%s))", ct, p.d.types["u"+x.Ty[1:]], a)
	case "cast":
		a, from := p.expr(x.A[0]), x.A[0].Ty
		if isFloatTy(from) && isIntType(x.Ty) {
			op, lo, hi := floatToIntRange(from, x.Ty)
			return fmt.Sprintf("((%s %s %s && %s < %s) ? (%s)%s : (%s)0)",
				a, op, p.floatConst(lo, from), a, p.floatConst(hi, from), ct, a, ct)
		}
		return fmt.Sprintf("((%s)%s)", ct, a)
	case "call":
		var args []string
		for _, a := range x.A {
			args = append(args, p.expr(a))
		}
		return fmt.Sprintf("%s(%s)", p.d.fn(x.Name, x.Ty), strings.Join(args, ", "))
	}
	a, b := p.expr(x.A[0]), p.expr(x.A[1])
	switch x.Op {
	case "+", "-", "*":
		if isIntType(x.Ty) {
			// Unsigned arithmetic is the one form whose overflow is defined in these languages.
			ut := p.d.types["u"+x.Ty[1:]]
			return fmt.Sprintf("((%s)((%s)%s %s (%s)%s))", ct, ut, a, x.Op, ut, b)
		}
	case "/", "%", "&", "|", "^":
		if isIntType(x.Ty) {
			return fmt.Sprintf("((%s)(%s %s %s))", ct, a, x.Op, b)
		}
	case "<<":
		return fmt.Sprintf("((%s)((%s)%s << (%s & 63)))", ct, p.d.types["u64"], a, b)
	case ">>":
		return fmt.Sprintf("(%s >> (%s & 63))", a, b)
	}
	return fmt.Sprintf("(%s %s %s)", a, x.Op, b)
}

// refusedKernels lists `name: reason` for every kernel that has no GPU form. The emit commands use
// it to fail; the generated text also carries each reason as an error so it cannot be built.
// RefusedKernels returns reasons for any @kernel functions that cannot be emitted for a target.
func (mod *SSAModule) RefusedKernels(f64ok, nestedOK bool) []string {
	var out []string
	for _, fn := range mod.Funcs {
		if why := fn.refusal(f64ok, nestedOK); fn.Attr == "kernel" && why != "" {
			out = append(out, fn.Name+": "+why)
		}
	}
	return out
}

func (fn *SSAFunc) refusal(f64ok, nestedOK bool) string {
	if fn.Kernel == nil {
		return fn.Refusal
	}
	if what := fn.Kernel.usesF64(); !f64ok && what != "" {
		return what + " is an f64, and Metal has no 64-bit floats"
	}
	if !nestedOK && fn.Kernel.Nested != "" {
		return fn.Kernel.Nested + ": a loop inside the loop has no MLIR form here"
	}
	return ""
}

// kernelLimits is the comment above every generated kernel.
const kernelLimits = "// The caller must meet the `requires` of the Aion function and pass lengths that cover every\n" +
	"// index: a kernel cannot stop the program on overflow, division by zero or a bad index.\n"
