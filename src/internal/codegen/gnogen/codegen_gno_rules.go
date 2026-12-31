package gnogen

import (
	"bytes"
	"fmt"
	"strings"
)

// Struct rules in runnable Gno output: tested at the same points as in C (struct_rules.go),
// using exact 128-bit arithmetic (_aion_i128) for ArithExact and CastExactFit nodes.

func (g *gnogen) checksRules() bool {
	return g.fnRules != nil && !g.inSpec && !g.opts.ForVerify
}

func (g *gnogen) ruledStruct(t TypeRef) *StructDecl {
	if sd := g.structs[t.Name]; sd != nil && len(rulesOf(g.file).PartsOf(sd).Run) > 0 {
		return sd
	}
	return nil
}

// holdsRule reports whether a value of type t contains a struct with a rule.
func (g *gnogen) holdsRule(t TypeRef) bool { return g.holdsRuleSeen(t, map[string]bool{}) }

func (g *gnogen) holdsRuleSeen(t TypeRef, seen map[string]bool) bool {
	if seen[t.Name] {
		return false
	}
	seen[t.Name] = true
	if g.ruledStruct(t) != nil {
		return true
	}
	if sd := g.structs[t.Name]; sd != nil {
		for _, f := range sd.Fields {
			if g.holdsRuleSeen(f.Type, seen) {
				return true
			}
		}
	}
	if ed := g.enums[t.Name]; ed != nil {
		for _, v := range ed.Variants {
			if v.HasType && g.holdsRuleSeen(v.Type, seen) {
				return true
			}
		}
	}
	return false
}

// ruleFn names a helper that tests a value and returns it: kind is rule, rulep (pointer), deep or zero.
func (g *gnogen) ruleFn(kind, typ string) string {
	g.needRules[kind+" "+typ] = true
	return "_aion_" + kind + "_" + typ
}

// wholeUse is the helper for a variable or field path that is read as a whole, or "".
func (g *gnogen) wholeUse(e Expr, t TypeRef, ptr bool) string {
	if !g.checksRules() {
		return ""
	}
	r := g.fnRules.VarOf(e, true)
	switch {
	case r.Missing && g.holdsRule(t):
		if ptr {
			return g.ruleFn("deepp", t.Name)
		}
		return g.ruleFn("deep", t.Name)
	case r.Written && g.ruledStruct(t) != nil:
		if ptr {
			return g.ruleFn("rulep", t.Name)
		}
		return g.ruleFn("rule", t.Name)
	}
	return ""
}

// checked wraps the text of a value in the test its use needs.
func (g *gnogen) checked(e Expr, t TypeRef, s string, ptr bool) string {
	if fn := g.wholeUse(e, t, ptr); fn != "" {
		return fmt.Sprintf("%s(%s)", fn, s)
	}
	return s
}

// checkedLit wraps a struct literal: its own rule, and the rules of omitted fields.
func (g *gnogen) checkedLit(ex *StructLitExpr, sd *StructDecl, s string) string {
	if sd == nil || !g.checksRules() {
		return s
	}
	given := map[string]bool{}
	for i, f := range ex.Fields {
		if f.Name != "" {
			given[f.Name] = true
		} else if i < len(sd.Fields) {
			given[sd.Fields[i].Name] = true
		}
	}
	for _, f := range sd.Fields {
		if !given[f.Name] && g.holdsRule(f.Type) {
			return fmt.Sprintf("%s(%s)", g.ruleFn("deep", sd.Name), s)
		}
	}
	if g.ruledStruct(TypeRef{Name: sd.Name}) != nil {
		return fmt.Sprintf("%s(%s)", g.ruleFn("rule", sd.Name), s)
	}
	return s
}

// litPtr allocates a fresh heap copy for `new(e)`, matching C's `aion_ref_<T>_new`.
func (g *gnogen) litPtr(e Expr) string {
	if _, ok := e.(*StructLitExpr); ok {
		s := g.expr(e)
		if strings.HasPrefix(s, "_aion_") {
			t := g.exprType(e).Name
			g.needNewStruct[t] = true
			return fmt.Sprintf("_aion_new_%s(%s)", t, s)
		}
		return "&" + s
	}
	stTy := g.exprType(e)
	if stTy.Name != "" && g.structs[stTy.Name] != nil {
		if g.opts.ForVerify && g.structNeedsClone(stTy.Name) {
			g.failf("new() on a non-literal struct holding a slice or map is unsupported in --gnoprove mode")
			return "nil"
		}
		g.needNewStruct[stTy.Name] = true
		return fmt.Sprintf("_aion_new_%s(%s)", stTy.Name, g.coerceExpr(e, stTy))
	}
	return "&" + g.expr(e)
}

// checkedLen tests the zero value that `make` puts in a slice of n elements.
func (g *gnogen) checkedLen(elem TypeRef, n string) string {
	if !g.checksRules() || !g.holdsRule(elem) {
		return n
	}
	return fmt.Sprintf("%s(%s)", g.ruleFn("zero", elem.Name), n)
}

// aroundChecks are the statements that test the structs around changed places, innermost first.
func (g *gnogen) aroundChecks(places ...Expr) []string {
	if !g.checksRules() {
		return nil
	}
	var out []string
	for _, p := range places {
		as := enclosing(p, func(e Expr) bool { return g.exprType(e).Name == "Ref" })
		for i := len(as) - 1; i >= 0; i-- {
			t := g.exprType(as[i])
			kind := "rule"
			if t.Name == "Ref" {
				kind, t = "rulep", TypeRef{Name: strings.TrimPrefix(t.DType, "Ref:")}
			}
			if g.ruledStruct(t) == nil {
				continue
			}
			if g.placeHasCall(as[i]) {
				g.failf("a `mut` place inside %s has a call in its index, so its struct invariant cannot be tested after the change; put the index in a variable first", t.Name)
				return nil
			}
			out = append(out, fmt.Sprintf("%s(%s)", g.ruleFn(kind, t.Name), g.expr(as[i])))
		}
	}
	return out
}

func (g *gnogen) placeHasCall(e Expr) bool {
	found := false
	visitExpr(e, func(x Expr) {
		if ce, ok := x.(*CallExpr); ok && builtinEffect(ce.Callee) != builtinPure {
			found = true
		}
	}, nil)
	return found
}

// callThen runs a call, then the checks, and gives the call's results.
func (g *gnogen) callThen(call string, rets []TypeRef, checks []string) string {
	if len(checks) == 0 {
		return call
	}
	var tys, names []string
	for i, r := range rets {
		if t := g.gnoType(r, false); t != "" {
			tys = append(tys, t)
			names = append(names, fmt.Sprintf("_c%d", i))
		}
	}
	body := strings.Join(checks, "; ")
	if len(names) == 0 {
		return fmt.Sprintf("func() { %s; %s }()", call, body)
	}
	vs := strings.Join(names, ", ")
	return fmt.Sprintf("func() (%s) { %s := %s; %s; return %s }()", strings.Join(tys, ", "), vs, call, body, vs)
}

// refRules tests the objects whose fields a run of writes ending at st changed.
func (g *gnogen) refRules(buf *bytes.Buffer, st Stmt, ind string) {
	if !g.checksRules() {
		return
	}
	for _, n := range g.fnRules.After[st] {
		t := g.varTypes[n]
		if t.Name != "Ref" {
			continue
		}
		s := TypeRef{Name: strings.TrimPrefix(t.DType, "Ref:")}
		if g.ruledStruct(s) != nil {
			fmt.Fprintf(buf, "%s%s(%s)\n", ind, g.ruleFn("rulep", s.Name), n)
		}
	}
}

// exitRules tests the `mut` parameters whose fields the function changes.
func (g *gnogen) exitRules(fn *FnDecl) []string {
	var out []string
	if !g.checksRules() {
		return nil
	}
	for i, p := range fn.Params {
		if !g.isGhostParam(fn, i) && p.Mode == ModeMut && g.fnRules.Vars[p.Name].Written && g.ruledStruct(p.Type) != nil {
			out = append(out, fmt.Sprintf("%s(%s)", g.ruleFn("rulep", p.Type.Name), p.Name))
		}
	}
	return out
}

// bodyThenRules runs the body in a function of its own, so the checks and `ensures` come after its defers.
func (g *gnogen) bodyThenRules(buf *bytes.Buffer, fn *FnDecl, ret string, checks []string) {
	ens := g.curEnsures
	g.curEnsures = nil
	var names []string
	if ret != "" {
		for i := range fnRets(fn) {
			names = append(names, fmt.Sprintf("_res%d", i))
		}
		fmt.Fprintf(buf, "\t%s := func() %s {\n", strings.Join(names, ", "), ret)
	} else {
		buf.WriteString("\tfunc() {\n")
	}
	g.block(buf, fn.Body, "\t\t")
	g.closePath(buf, fn.Body, ret, "\t\t")
	buf.WriteString("\t}()\n")
	for _, c := range checks {
		fmt.Fprintf(buf, "\t%s\n", c)
	}
	g.curEnsures = ens
	if len(names) == 1 {
		g.rtResultName = names[0]
	} else {
		g.rtRetNames = names
	}
	g.emitRuntimeEnsures(buf, "\t")
	if ret != "" {
		fmt.Fprintf(buf, "\treturn %s\n", strings.Join(names, ", "))
	}
}

// emitRuleHelpers writes the needed helpers; a helper can ask for more.
func (g *gnogen) emitRuleHelpers(buf *bytes.Buffer) {
	done := map[string]bool{}
	for {
		key := ""
		for _, k := range sortedFnNames(g.needRules) {
			if !done[k] {
				key = k
				break
			}
		}
		if key == "" {
			return
		}
		done[key] = true
		kind, t, _ := strings.Cut(key, " ")
		ty := TypeRef{Name: t}
		switch kind {
		case "zero":
			fmt.Fprintf(buf, "func _aion_zero_%s(n int64) int64 {\n\tif n > 0 {\n\t\tvar v %s\n\t\t%s(v)\n\t}\n\treturn n\n}\n\n", t, t, g.ruleFn("deep", t))
		case "rulep", "deepp":
			fmt.Fprintf(buf, "func _aion_%s_%s(p *%s) *%s {\n\t%s(*p)\n\treturn p\n}\n\n", kind, t, t, t, g.ruleFn(strings.TrimSuffix(kind, "p"), t))
		case "deep":
			fmt.Fprintf(buf, "func _aion_deep_%s(v %s) %s {\n", t, t, t)
			if sd := g.structs[t]; sd != nil {
				for _, f := range sd.Fields {
					if g.holdsRule(f.Type) {
						fmt.Fprintf(buf, "\t%s(v.%s)\n", g.ruleFn("deep", f.Type.Name), f.Name)
					}
				}
				if g.ruledStruct(ty) != nil {
					fmt.Fprintf(buf, "\t%s(v)\n", g.ruleFn("rule", t))
				}
			} else if ed := g.enums[t]; ed != nil {
				for _, vr := range ed.Variants {
					if vr.HasType && g.holdsRule(vr.Type) {
						fmt.Fprintf(buf, "\tif v.tag == %s_tag_%s {\n\t\t%s(v.p_%s)\n\t}\n", t, vr.Name, g.ruleFn("deep", vr.Type.Name), vr.Name)
					}
				}
			}
			buf.WriteString("\treturn v\n}\n\n")
		case "rule":
			sd := g.structs[t]
			fmt.Fprintf(buf, "func _aion_rule_%s(v %s) %s {\n", t, t, t)
			for _, pt := range rulesOf(g.file).PartsOf(sd).Run {
				g.varTypes, g.varMapTypes = map[string]TypeRef{pt.Binder: {Name: t}}, map[string]string{}
				g.ptrParams, g.mutSliceParams = map[string]bool{}, map[string]bool{}
				bind := ""
				if pt.Binder != "v" {
					bind = fmt.Sprintf("%s := v; ", pt.Binder)
				}
				msg := sourceNames(fmt.Sprintf(gnoPanicMsg(CheckStructRule), t))
				fmt.Fprintf(buf, "\tif %s!(%s) {\n\t\tpanic(%q)\n\t}\n", bind, g.expr(pt.Expr), msg)
			}
			buf.WriteString("\treturn v\n}\n\n")
		}
	}
}

func fnRets(fn *FnDecl) []TypeRef {
	if len(fn.RetTypes) > 1 {
		return fn.RetTypes
	}
	return []TypeRef{fn.RetType}
}

// mutAround tests the structs around every `mut` argument of a finished call.
func (g *gnogen) mutAround(fn *FnDecl, ex *CallExpr) []string {
	var out []string
	for i, a := range ex.Args {
		if i < len(fn.Params) && fn.Params[i].Mode == ModeMut && !g.isGhostParam(fn, i) {
			out = append(out, g.aroundChecks(a.Expr)...)
		}
	}
	return out
}

// inlineAround is the same for push, map_set and map_del, as text inside a function literal.
func (g *gnogen) inlineAround(ex *CallExpr) string {
	s := strings.Join(g.aroundChecks(ex.Args[0].Expr), "; ")
	if s != "" {
		s += "; "
	}
	return s
}

func (g *gnogen) afterBuiltin(buf *bytes.Buffer, ex *CallExpr, ind string) {
	for _, l := range g.aroundChecks(ex.Args[0].Expr) {
		fmt.Fprintf(buf, "%s%s\n", ind, l)
	}
}

func (g *gnogen) isExactExpr(e Expr) bool {
	if g.meaning == nil {
		return false
	}
	if am := g.meaning.Arith[e]; am != nil && am.Mode == ArithExact && am.IntType == "wide" {
		if b, ok := e.(*BinaryExpr); ok {
			switch b.Op {
			case "+", "-", "*", "/", "%":
				return true
			}
			return false
		}
		return true
	}
	return false
}

func (g *gnogen) toWideArg(e Expr) string {
	g.needWide = true
	if g.isExactExpr(e) {
		return g.expr(e)
	}
	k := g.exprValKind(e)
	if k == "u64" {
		return fmt.Sprintf("_aion_w_u(uint64(%s))", g.expr(e))
	}
	return fmt.Sprintf("_aion_w_i(int64(%s))", g.coerceNumeric(e, "i64"))
}

func (g *gnogen) emitWideUnary(ex *UnaryExpr) string {
	g.needWide = true
	return fmt.Sprintf("_aion_w_neg(%s)", g.toWideArg(ex.X))
}

func (g *gnogen) emitWideBinary(ex *BinaryExpr) string {
	g.needWide = true
	l, r := g.toWideArg(ex.Left), g.toWideArg(ex.Right)
	switch ex.Op {
	case "+":
		return fmt.Sprintf("_aion_w_add(%s, %s)", l, r)
	case "-":
		return fmt.Sprintf("_aion_w_sub(%s, %s)", l, r)
	case "*":
		return fmt.Sprintf("_aion_w_mul(%s, %s)", l, r)
	case "/":
		return fmt.Sprintf("_aion_w_div(%s, %s)", l, r)
	case "%":
		return fmt.Sprintf("_aion_w_mod(%s, %s)", l, r)
	case "==", "!=", "<", "<=", ">", ">=":
		return fmt.Sprintf("(_aion_w_cmp(%s, %s) %s 0)", l, r, ex.Op)
	}
	return fmt.Sprintf("%s %s %s", g.expr(ex.Left), ex.Op, g.expr(ex.Right))
}

func (g *gnogen) emitExactCast(arg Expr, dst string) string {
	g.needWide = true
	v := g.toWideArg(arg)
	bounds := map[string][3]string{
		"i8":  {"int8", "_aion_w_i(-128)", "_aion_w_i(127)"},
		"i16": {"int16", "_aion_w_i(-32768)", "_aion_w_i(32767)"},
		"i32": {"int32", "_aion_w_i(-2147483648)", "_aion_w_i(2147483647)"},
		"i64": {"int64", "_aion_w_i(-9223372036854775808)", "_aion_w_i(9223372036854775807)"},
		"u8":  {"byte", "_aion_w_i(0)", "_aion_w_i(255)"},
		"u16": {"uint16", "_aion_w_i(0)", "_aion_w_i(65535)"},
		"u32": {"uint32", "_aion_w_i(0)", "_aion_w_i(4294967295)"},
		"u64": {"uint64", "_aion_w_i(0)", "_aion_w_u(18446744073709551615)"},
	}
	if b, ok := bounds[dst]; ok {
		return fmt.Sprintf("%s(_aion_w_fit(%s, %s, %s).lo)", b[0], v, b[1], b[2])
	}
	return g.expr(arg)
}

func (g *gnogen) emitWideHelpers(buf *bytes.Buffer) {
	if !g.needWide {
		return
	}
	tooLarge := fmt.Sprintf("%q", gnoPanicMsg(CheckStructInvTooLarge))
	divZero := fmt.Sprintf("%q", gnoPanicMsg(CheckStructInvDivZero))
	narrow := fmt.Sprintf("%q", gnoPanicMsg(CheckStructInvNarrow))
	fmt.Fprintf(buf, `type _aion_i128 struct {
	lo uint64
	hi int64
}

func _aion_w_i(v int64) _aion_i128 {
	if v < 0 {
		return _aion_i128{uint64(v), -1}
	}
	return _aion_i128{uint64(v), 0}
}

func _aion_w_u(v uint64) _aion_i128 {
	return _aion_i128{v, 0}
}

func _aion_w_neg(a _aion_i128) _aion_i128 {
	if a.hi == -9223372036854775808 && a.lo == 0 {
		panic(%s)
	}
	lo := ^a.lo + 1
	hi := ^a.hi
	if lo == 0 {
		hi++
	}
	return _aion_i128{lo, hi}
}

func _aion_w_add(a, b _aion_i128) _aion_i128 {
	lo := a.lo + b.lo
	var c int64
	if lo < a.lo {
		c = 1
	}
	hi := a.hi + b.hi + c
	if (a.hi >= 0 && b.hi >= 0 && hi < 0) || (a.hi < 0 && b.hi < 0 && hi >= 0) {
		panic(%s)
	}
	return _aion_i128{lo, hi}
}

func _aion_w_sub(a, b _aion_i128) _aion_i128 {
	lo := a.lo - b.lo
	var bw int64
	if a.lo < b.lo {
		bw = 1
	}
	hi := a.hi - b.hi - bw
	if (a.hi >= 0 && b.hi < 0 && hi < 0) || (a.hi < 0 && b.hi >= 0 && hi >= 0) {
		panic(%s)
	}
	return _aion_i128{lo, hi}
}

func _aion_w_abs(a _aion_i128) (uint64, uint64) {
	if a.hi >= 0 {
		return uint64(a.hi), a.lo
	}
	lo := ^a.lo + 1
	hi := ^uint64(a.hi)
	if lo == 0 {
		hi++
	}
	return hi, lo
}

func _aion_w_from_abs(hi, lo uint64, neg bool) _aion_i128 {
	if !neg {
		if hi >= 1<<63 {
			panic(%s)
		}
		return _aion_i128{lo, int64(hi)}
	}
	if hi > 1<<63 || (hi == 1<<63 && lo > 0) {
		panic(%s)
	}
	if hi == 1<<63 && lo == 0 {
		return _aion_i128{0, -9223372036854775808}
	}
	nlo := ^lo + 1
	nhi := ^int64(hi)
	if nlo == 0 {
		nhi++
	}
	return _aion_i128{nlo, nhi}
}

func _aion_w_mul(a, b _aion_i128) _aion_i128 {
	if (a.hi == 0 && a.lo == 0) || (b.hi == 0 && b.lo == 0) {
		return _aion_i128{}
	}
	neg := (a.hi < 0) != (b.hi < 0)
	ah, al := _aion_w_abs(a)
	bh, bl := _aion_w_abs(b)
	la := [4]uint64{al & 0xffffffff, al >> 32, ah & 0xffffffff, ah >> 32}
	lb := [4]uint64{bl & 0xffffffff, bl >> 32, bh & 0xffffffff, bh >> 32}
	var p [8]uint64
	for i := 0; i < 4; i++ {
		var carry uint64
		for j := 0; j < 4; j++ {
			s := p[i+j] + la[i]*lb[j] + carry
			p[i+j] = s & 0xffffffff
			carry = s >> 32
		}
		p[i+4] += carry
	}
	if p[4] != 0 || p[5] != 0 || p[6] != 0 || p[7] != 0 {
		panic(%s)
	}
	rl := p[0] | (p[1] << 32)
	rh := p[2] | (p[3] << 32)
	return _aion_w_from_abs(rh, rl, neg)
}

func _aion_w_udivmod(ah, al, bh, bl uint64) (qh, ql, rh, rl uint64) {
	for i := 0; i < 128; i++ {
		rh = (rh << 1) | (rl >> 63)
		rl = (rl << 1) | (ah >> 63)
		ah = (ah << 1) | (al >> 63)
		al = al << 1
		qh = (qh << 1) | (ql >> 63)
		ql = ql << 1
		if rh > bh || (rh == bh && rl >= bl) {
			var bw uint64
			if rl < bl {
				bw = 1
			}
			rl -= bl
			rh -= bh + bw
			ql |= 1
		}
	}
	return qh, ql, rh, rl
}

func _aion_w_div(a, b _aion_i128) _aion_i128 {
	if b.hi == 0 && b.lo == 0 {
		panic(%s)
	}
	if b.hi == -1 && b.lo == 18446744073709551615 {
		return _aion_w_neg(a)
	}
	ah, al := _aion_w_abs(a)
	bh, bl := _aion_w_abs(b)
	qh, ql, _, _ := _aion_w_udivmod(ah, al, bh, bl)
	return _aion_w_from_abs(qh, ql, (a.hi < 0) != (b.hi < 0))
}

func _aion_w_mod(a, b _aion_i128) _aion_i128 {
	if b.hi == 0 && b.lo == 0 {
		panic(%s)
	}
	if b.hi == -1 && b.lo == 18446744073709551615 {
		return _aion_i128{}
	}
	ah, al := _aion_w_abs(a)
	bh, bl := _aion_w_abs(b)
	_, _, rh, rl := _aion_w_udivmod(ah, al, bh, bl)
	return _aion_w_from_abs(rh, rl, a.hi < 0)
}

func _aion_w_cmp(a, b _aion_i128) int {
	if a.hi < b.hi {
		return -1
	}
	if a.hi > b.hi {
		return 1
	}
	if a.lo < b.lo {
		return -1
	}
	if a.lo > b.lo {
		return 1
	}
	return 0
}

func _aion_w_fit(v, lo, hi _aion_i128) _aion_i128 {
	if _aion_w_cmp(v, lo) < 0 || _aion_w_cmp(v, hi) > 0 {
		panic(%s)
	}
	return v
}

`, tooLarge, tooLarge, tooLarge, tooLarge, tooLarge, tooLarge, divZero, divZero, narrow)
}
