package main

import (
	"bytes"
	"fmt"
	"strings"
)

// Run-time checks of struct rules. aion_rule_S(p) tests S's own rule; aion_deep_T(p) also tests
// every struct stored by value inside T, for zero values and values made by C code.

func (g *cgen) ruledStruct(ty string) *StructDecl {
	base, name, _ := strings.Cut(ty, ":")
	if base != "struct" && base != "structptr" || g.rules == nil {
		return nil
	}
	if sd := g.structs[name]; sd != nil && len(sd.Invariants) > 0 && len(g.rules.partsOf(sd).run) > 0 {
		return sd
	}
	return nil
}

// holdsRule reports whether a value of type ty contains a struct with a rule, not counting heap objects.
func (g *cgen) holdsRule(ty string) bool {
	if have, ok := g.deepRule[ty]; ok {
		return have
	}
	if g.deepRule == nil {
		g.deepRule = map[string]bool{}
	}
	g.deepRule[ty] = false
	base, name, _ := strings.Cut(ty, ":")
	out := false
	switch base {
	case "struct":
		out = g.ruledStruct(ty) != nil
		if sd := g.structs[name]; sd != nil {
			for _, f := range sd.Fields {
				out = out || g.holdsRule(g.valTy(f.Type))
			}
		}
	case "enum":
		if ed := g.enums[name]; ed != nil {
			for _, v := range ed.Variants {
				out = out || v.HasType && g.holdsRule(g.valTy(v.Type))
			}
		}
	}
	g.deepRule[ty] = out
	return out
}

func deepRuleFn(ty string) string {
	return "aion_deep_" + mangleIdent(strings.Replace(ty, ":", "_", 1))
}

// emitRuleFns writes the test functions; protos only declares them.
func (g *cgen) emitRuleFns(out *bytes.Buffer, structs []*StructDecl, enums []*EnumDecl, protos bool) {
	tys := make([]string, 0, len(structs)+len(enums))
	for _, sd := range structs {
		ty := "struct:" + sd.Name
		tys = append(tys, ty)
		if g.ruledStruct(ty) == nil {
			continue
		}
		head := fmt.Sprintf("static __attribute__((unused)) int aion_rule_%s(const AionStruct_%s* _self)", sd.Name, sd.Name)
		if protos {
			fmt.Fprintf(out, "%s;\n", head)
		} else {
			g.emitRuleFn(out, head, sd)
		}
	}
	for _, ed := range enums {
		tys = append(tys, "enum:"+ed.Name)
	}
	for _, ty := range tys {
		if !g.holdsRule(ty) {
			continue
		}
		fmt.Fprintf(out, "static __attribute__((unused)) int %s(const %s* _self)", deepRuleFn(ty), cType(ty))
		if protos {
			out.WriteString(";\n")
			continue
		}
		out.WriteString(" {\n")
		if sd := g.structs[strings.TrimPrefix(ty, "struct:")]; sd != nil && strings.HasPrefix(ty, "struct:") {
			for _, f := range sd.Fields {
				if ft := g.valTy(f.Type); g.holdsRule(ft) {
					fmt.Fprintf(out, "    if (!%s(&_self->%s)) return 0;\n", deepRuleFn(ft), cIdent(f.Name))
				}
			}
			if g.ruledStruct(ty) != nil {
				fmt.Fprintf(out, "    if (!aion_rule_%s(_self)) return 0;\n", sd.Name)
			}
		} else if ed := g.enums[strings.TrimPrefix(ty, "enum:")]; ed != nil {
			for i, v := range ed.Variants {
				if v.HasType && g.holdsRule(g.valTy(v.Type)) {
					fmt.Fprintf(out, "    if (_self->tag == %d) return %s(&_self->u.v_%s);\n", i, deepRuleFn(g.valTy(v.Type)), v.Name)
				}
			}
		}
		out.WriteString("    return 1;\n}\n")
	}
}

func (g *cgen) emitRuleFn(out *bytes.Buffer, head string, sd *StructDecl) {
	savedBuf, savedElisions := g.buf, g.elisions
	var body bytes.Buffer
	if owner := g.meaning.StructInvOwners[sd]; owner != nil {
		g.fn = owner
	} else {
		g.fail(sd.Span, "internal: missing lowered FnMeaning for struct invariant %q", sd.Name)
		g.fn = &FnDecl{Name: sd.Name, File: sd.File, Span: sd.Span}
	}
	g.buf, g.elisions, g.fnRules, g.traceActive = &body, nil, nil, false
	g.cnames, g.paramVars, g.alwaysGhost, g.inDefer = nil, nil, nil, false
	g.resetOrder(nil, nil)
	fmt.Fprintf(&body, "%s {\n", head)
	for _, pt := range g.rules.partsOf(sd).run {
		g.scopes = []*cscope{{vars: map[string]*cvar{pt.binder: {name: pt.binder, ty: "structptr:" + sd.Name, c: "((AionStruct_" + sd.Name + "*)_self)"}}}}
		c, t := g.expr(pt.expr)
		body.WriteString("    {\n")
		g.flushPre("        ")
		fmt.Fprintf(&body, "        int _ok = (%s) ? 1 : 0;\n", g.val(c, t, t))
		g.flushTemps("        ")
		body.WriteString("        if (!_ok) return 0;\n    }\n")
	}
	body.WriteString("    return 1;\n}\n")
	out.Write(body.Bytes())
	g.scopes = nil
	g.buf, g.elisions = savedBuf, savedElisions
}

// ruleFail is the statement that stops the program when test is false.
func (g *cgen) ruleFail(test, ty string, sp Span) string {
	_, name, _ := strings.Cut(ty, ":")
	cleanName := strings.ReplaceAll(name, "\"", "")
	return fmt.Sprintf("if (AION_UNLIKELY(!%s)) %s;", test, formatCheckFailC(CheckStructRule, cleanName, g.fn.Name, sp.Line))
}

// ownRule is the check of the struct at ptr, or "" when it has no rule or the check is proven.
func (g *cgen) ownRule(ptr, ty string, key ruleKey, sp Span) string {
	sd := g.ruledStruct(ty)
	if sd == nil || g.dropRule(key, sp) {
		return ""
	}
	return g.ruleFail(fmt.Sprintf("aion_rule_%s(%s)", sd.Name, ptr), "struct:"+sd.Name, sp)
}

func (g *cgen) deepRuleCheck(ptr, ty string, key ruleKey, sp Span) string {
	if !g.holdsRule(ty) || g.dropRule(key, sp) {
		return ""
	}
	return g.ruleFail(fmt.Sprintf("%s(%s)", deepRuleFn(ty), ptr), g.firstRuled(ty), sp)
}

// firstRuled names a struct with a rule inside ty, for messages.
func (g *cgen) firstRuled(ty string) string {
	if g.ruledStruct(ty) != nil {
		return ty
	}
	_, name, _ := strings.Cut(ty, ":")
	if sd := g.structs[name]; sd != nil {
		for _, f := range sd.Fields {
			if ft := g.valTy(f.Type); g.holdsRule(ft) {
				return g.firstRuled(ft)
			}
		}
	}
	if ed := g.enums[name]; ed != nil {
		for _, v := range ed.Variants {
			if v.HasType && g.holdsRule(g.valTy(v.Type)) {
				return g.firstRuled(g.valTy(v.Type))
			}
		}
	}
	return ty
}

func (g *cgen) dropRule(key ruleKey, sp Span) bool {
	chk := g.meaning.RuleLink[key]
	if chk == nil {
		g.fail(sp, "internal: missing lowered struct rule check (%T %q #%d)", key.node, key.name, key.idx)
		return false
	}
	if chk.IsProven() {
		if g.elisions != nil {
			g.elisions.Stats.StructRulesElided++
		}
		return true
	}
	if g.elisions != nil {
		g.elisions.Stats.StructRulesKept++
	}
	return false
}

func (g *cgen) preCheck(line string) {
	if line != "" {
		fmt.Fprintf(&g.stmtPre, "%s\n", line)
	}
}

// wholeUse decides how the value of e, a variable or a field path, must be checked when read whole.
func (g *cgen) wholeUse(e Expr, ty string) (own, deep bool) {
	if g.fnRules == nil || g.inEnsures || g.inRequires {
		return false, false
	}
	if id, ok := e.(*IdentExpr); ok {
		if v := g.find(id.Name); v == nil || v.ghost {
			return false, false
		}
	}
	r := g.fnRules.varOf(e, true)
	if r.missing {
		return false, g.holdsRule(strings.Replace(ty, "structptr:", "struct:", 1))
	}
	return r.written && g.ruledStruct(ty) != nil, false
}

// checkedValue adds the rule check of a variable or field path that is read as a whole.
func (g *cgen) checkedValue(e Expr, c, t string) string {
	own, deep := g.wholeUse(e, t)
	if !own && !deep {
		return c
	}
	ptr := ""
	if id, ok := e.(*IdentExpr); ok {
		ptr = g.find(id.Name).addr()
	} else {
		ptr = "&" + g.plainTemp(c, t)
	}
	if deep {
		g.preCheck(g.deepRuleCheck(ptr, t, ruleKey{node: e}, e.exprSpan()))
	} else {
		g.preCheck(g.ownRule(ptr, t, ruleKey{node: e}, e.exprSpan()))
	}
	return c
}

// plainTemp names a value without taking a reference to it.
func (g *cgen) plainTemp(c, t string) string {
	g.tempSeq++
	name := fmt.Sprintf("_rv_%d", g.tempSeq)
	fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(t), name, c)
	return name
}

// mutUse is the check of a place handed to `mut` as a whole; ptr is its address.
func (g *cgen) mutUse(e Expr, ptr, ty string) string {
	own, deep := g.wholeUse(e, ty)
	switch {
	case deep:
		return g.deepRuleCheck(ptr, ty, ruleKey{node: e}, e.exprSpan())
	case own:
		return g.ownRule(ptr, ty, ruleKey{node: e}, e.exprSpan())
	}
	return ""
}

// checkedLit adds the checks of a struct literal: rules of omitted fields, then its own.
func (g *cgen) checkedLit(ex *StructLitExpr, sd *StructDecl, provided map[string]bool, c string) string {
	ty := "struct:" + sd.Name
	if g.fnRules == nil || !g.litNeedsRule(ex, sd, provided) {
		return c
	}
	if g.dropRule(ruleKey{node: ex}, ex.Span) {
		return c
	}
	v := g.plainTemp(c, ty)
	for _, f := range sd.Fields {
		if ft := g.valTy(f.Type); !provided[f.Name] && g.holdsRule(ft) {
			g.preCheck(g.ruleFail(fmt.Sprintf("%s(&%s.%s)", deepRuleFn(ft), v, cIdent(f.Name)), g.firstRuled(ft), ex.Span))
		}
	}
	if g.ruledStruct(ty) != nil {
		g.preCheck(g.ruleFail(fmt.Sprintf("aion_rule_%s(&%s)", sd.Name, v), ty, ex.Span))
	}
	return v
}

func (g *cgen) litNeedsRule(ex *StructLitExpr, sd *StructDecl, provided map[string]bool) bool {
	if g.ruledStruct("struct:"+sd.Name) != nil {
		return true
	}
	if provided == nil {
		provided = map[string]bool{}
		for i, f := range ex.Fields {
			if f.Name != "" {
				provided[f.Name] = true
			} else if i < len(sd.Fields) {
				provided[sd.Fields[i].Name] = true
			}
		}
	}
	for _, f := range sd.Fields {
		if !provided[f.Name] && g.holdsRule(g.valTy(f.Type)) {
			return true
		}
	}
	return false
}

// checkedResult checks a value that may be a zero value or comes from C code.
func (g *cgen) checkedResult(ex *CallExpr, c, t string) string {
	if g.fnRules == nil || g.fnRules.lazy[ex] || !g.holdsRule(t) || g.dropRule(ruleKey{node: ex}, ex.Span) {
		return c
	}
	if !g.isOwnedTemp(c) {
		c = g.plainTemp(c, t)
	}
	g.preCheck(g.ruleFail(fmt.Sprintf("%s(&%s)", deepRuleFn(t), c), g.firstRuled(t), ex.Span))
	return c
}

// checkedZero checks the zero value that `make` puts into a container; when guards an empty one.
func (g *cgen) checkedZero(ex *CallExpr, elemTy, when string) {
	if g.fnRules == nil || !g.holdsRule(elemTy) || g.dropRule(ruleKey{node: ex}, ex.Span) {
		return
	}
	z := g.plainTemp(g.zeroExprFor(elemTy), elemTy)
	test := g.ruleFail(fmt.Sprintf("%s(&%s)", deepRuleFn(elemTy), z), g.firstRuled(elemTy), ex.Span)
	if when != "" {
		test = fmt.Sprintf("if (%s) { %s }", when, test)
	}
	g.preCheck(test)
}

// around collects the structs with a rule that enclose a `mut` place, outermost first.
type around struct{ ptr, ty string }

// noteAround is called for each struct that a `mut` place goes through; a plain variable is
// left out because its next whole use is checked instead.
func (g *cgen) noteAround(base Expr, ptr, ty string) {
	if g.arounds == nil || g.ruledStruct(ty) == nil {
		return
	}
	if _, isVar := base.(*IdentExpr); isVar && !strings.HasPrefix(g.exprTy(base), "ref:") {
		return
	}
	*g.arounds = append(*g.arounds, around{ptr, ty})
}

func (g *cgen) collectAround(f func()) []around {
	saved := g.arounds
	var out []around
	if g.fnRules != nil {
		g.arounds = &out
	}
	f()
	g.arounds = saved
	return out
}

// aroundChecks tests the enclosing structs of one `mut` place, innermost first.
func (g *cgen) aroundChecks(key ruleKey, sp Span, as []around) []string {
	var out []string
	for i := len(as) - 1; i >= 0; i-- {
		key.idx = i + 1
		if line := g.ownRule(as[i].ptr, as[i].ty, key, sp); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// afterBuiltin runs c, a builtin that changed a `mut` place, before testing the structs around it.
func (g *cgen) afterBuiltin(ex *CallExpr, c string, as []around) string {
	lines := g.aroundChecks(ruleKey{node: ex}, ex.Span, as)
	if len(lines) == 0 {
		return c
	}
	v := g.plainTemp(c, "i64")
	for _, l := range lines {
		g.preCheck(l)
	}
	return v
}

// exitRules checks the `mut` parameters whose fields the function changed.
func (g *cgen) exitRules(buf *bytes.Buffer, indent string) {
	if g.fnRules == nil {
		return
	}
	for _, p := range g.fn.Params {
		v := g.paramVars[p.Name]
		if p.Mode != ModeMut || v == nil || v.ghost || !g.fnRules.vars[p.Name].written {
			continue
		}
		if line := g.ownRule(v.addr(), v.ty, ruleKey{node: g.fn, name: p.Name}, g.fn.Span); line != "" {
			fmt.Fprintf(buf, "%s%s\n", indent, line)
		}
	}
}

// refRules checks the objects whose fields a run of writes changed.
func (g *cgen) refRules(st Stmt, indent string) {
	if g.fnRules == nil {
		return
	}
	for _, n := range g.fnRules.after[st] {
		v := g.find(n)
		if v == nil || !strings.HasPrefix(v.ty, "ref:") {
			continue
		}
		if line := g.ownRule(v.ref(), "struct:"+strings.TrimPrefix(v.ty, "ref:"), ruleKey{node: st, name: n}, st.stmtSpan()); line != "" {
			fmt.Fprintf(g.buf, "%s%s\n", indent, line)
		}
	}
}

// withRules makes every exit of a `with mut` block check the binding and the structs around it.
func (g *cgen) withRules(s *WithStmt, sc *cscope, as []around) {
	if g.fnRules == nil || !s.IsMut {
		return
	}
	lines := g.aroundChecks(ruleKey{node: s}, s.Span, as)
	for i := len(lines) - 1; i >= 0; i-- { // cleanup lines run last to first
		sc.cleanupLines = append(sc.cleanupLines, lines[i])
	}
	v := sc.vars[s.Name]
	if v != nil && g.fnRules.vars[s.Name].written {
		if line := g.ownRule(v.addr(), v.ty, ruleKey{node: s}, s.Span); line != "" {
			sc.cleanupLines = append(sc.cleanupLines, line)
		}
	}
}

// captureRule checks a variable that a closure copies.
func (g *cgen) captureRule(fl *FnLitExpr, v *cvar) {
	if v.okVar != "" {
		g.preCheck(fmt.Sprintf("if (AION_UNLIKELY(!%s)) aion_fail(AION_MSG_UNINIT_ENUM);", v.okVar))
	}
	own, deep := g.wholeUse(&IdentExpr{Name: v.name}, v.ty)
	key := ruleKey{node: fl, name: v.name}
	if deep {
		g.preCheck(g.deepRuleCheck(v.addr(), strings.Replace(v.ty, "structptr:", "struct:", 1), key, fl.Span))
	} else if own {
		g.preCheck(g.ownRule(v.addr(), v.ty, key, fl.Span))
	}
}

// lentToC remembers an object that C code may change during the call being emitted.
func (g *cgen) lentToC(e Expr, ptr, ty string) string {
	needRule := g.fnRules != nil && g.holdsRule(ty)
	needEnum := g.valTyHasEnum(ty)
	if !needRule && !needEnum {
		return ptr
	}
	p := g.plainTemp(ptr, "structptr:"+strings.TrimPrefix(ty, "struct:"))
	if needEnum {
		g.lent = append(g.lent, fmt.Sprintf("if (AION_UNLIKELY(%s != NULL && !%s(%s))) aion_fail(AION_MSG_INVALID_ENUM_TAG);", p, enumValidFn(ty), p))
	}
	if needRule {
		g.lent = append(g.lent, g.deepRuleCheck(p, ty, ruleKey{node: e, name: "C"}, e.exprSpan()))
	}
	return p
}

// externCall emits a call to C code and checks every struct that C could have made or changed.
func (g *cgen) externCall(fn *FnDecl, ex *CallExpr, c, retTy string, near []around) (string, string) {
	lines := append(g.lent, g.aroundChecks(ruleKey{node: ex}, ex.Span, near)...)
	g.lent = nil
	ty := retTy
	hasEnumRet := g.valTyHasEnum(retTy)
	if len(lines) > 0 || hasEnumRet || g.isManagedRC(retTy) {
		switch {
		case g.isManagedRC(retTy):
			c = g.hoistTemp(c, retTy)
		case retTy == "void" || retTy == "":
			fmt.Fprintf(&g.stmtPre, "%s;\n", c)
			c, ty = "0LL", "i64"
		default:
			c = g.plainTemp(c, retTy)
		}
	}
	for _, l := range lines {
		g.preCheck(l)
	}
	if hasEnumRet {
		g.preCheck(fmt.Sprintf("if (AION_UNLIKELY(!%s(&%s))) aion_fail(AION_MSG_INVALID_ENUM_TAG);", enumValidFn(retTy), c))
	}
	return g.checkedResult(ex, c, ty), ty
}

// wideBinary is exact integer arithmetic and comparison, so a rule means the same as in --viper.
func (g *cgen) wideBinary(op, lc, lt, rc, rt string) (string, string, bool) {
	if !isWideOrInt(lt) || !isWideOrInt(rt) {
		return "", "", false
	}
	l, r := fmt.Sprintf("((__int128)(%s))", lc), fmt.Sprintf("((__int128)(%s))", rc)
	switch op {
	case "+", "-", "*", "/", "%":
		name := map[string]string{"+": "add", "-": "sub", "*": "mul", "/": "div", "%": "mod"}[op]
		return fmt.Sprintf("aion_wide_%s(%s, %s)", name, l, r), "wide", true
	case "==", "!=", "<", "<=", ">", ">=":
		return fmt.Sprintf("(%s %s %s)", l, op, r), "bool", true
	}
	return "", "", false
}

func isWideOrInt(t string) bool { return t == "wide" || isIntType(t) }

func (g *cgen) fromWide(c, want string) string {
	lo, hi := map[string]string{"i8": "INT8_MIN", "i16": "INT16_MIN", "i32": "INT32_MIN", "i64": "INT64_MIN"}[want], strings.ToUpper(strings.NewReplacer("i", "int", "u", "uint").Replace(want))+"_MAX"
	if lo == "" {
		lo = "0"
	}
	return fmt.Sprintf("aion_wide_fit(%s, %s, %s)", c, lo, hi)
}

const wideRuntimeC = `
static __attribute__((unused)) __int128 aion_wide_add(__int128 a, __int128 b) {
    __int128 r;
    if (AION_UNLIKELY(__builtin_add_overflow(a, b, &r))) aion_fail(AION_MSG_STRUCT_INV_TOO_LARGE);
    return r;
}
static __attribute__((unused)) __int128 aion_wide_sub(__int128 a, __int128 b) {
    __int128 r;
    if (AION_UNLIKELY(__builtin_sub_overflow(a, b, &r))) aion_fail(AION_MSG_STRUCT_INV_TOO_LARGE);
    return r;
}
static __attribute__((unused)) __int128 aion_wide_mul(__int128 a, __int128 b) {
    __int128 r;
    if (AION_UNLIKELY(__builtin_mul_overflow(a, b, &r))) aion_fail(AION_MSG_STRUCT_INV_TOO_LARGE);
    return r;
}
static __attribute__((unused)) __int128 aion_wide_div(__int128 a, __int128 b) {
    if (AION_UNLIKELY(b == 0)) aion_fail(AION_MSG_STRUCT_INV_DIV_ZERO);
    return b == -1 ? aion_wide_sub(0, a) : a / b;
}
static __attribute__((unused)) __int128 aion_wide_mod(__int128 a, __int128 b) {
    if (AION_UNLIKELY(b == 0)) aion_fail(AION_MSG_STRUCT_INV_DIV_ZERO);
    return b == -1 ? 0 : a % b;
}
static __attribute__((unused)) __int128 aion_wide_fit(__int128 v, __int128 lo, __int128 hi) {
    if (AION_UNLIKELY(v < lo || v > hi)) aion_fail(AION_MSG_STRUCT_INV_NARROW);
    return v;
}
`

// mutPlace is the address of a `mut` argument, with the structs around it.
func (g *cgen) mutPlace(e Expr, onRef func(string, string, Expr) string) (addr, ty string, near []around, ok bool) {
	near = g.collectAround(func() { addr, ty, ok = g.lvalueAddrWithRefHook(e, true, nil, onRef) })
	return addr, ty, near, ok
}

// ruleMayStop reports an expression that may carry a check of its own, so its place in the order matters.
func (g *cgen) ruleMayStop(e Expr) bool {
	if !g.inRequires && !g.inEnsures {
		switch x := e.(type) {
		case *IdentExpr:
			if v := g.find(x.Name); v != nil && v.okVar != "" {
				return true
			}
		case *FnLitExpr:
			for _, ci := range x.Captures {
				if !ci.ByRef {
					if v := g.find(ci.Name); v != nil && v.okVar != "" {
						return true
					}
				}
			}
		}
	}
	if g.fnRules == nil || g.inRequires || g.inEnsures {
		return false
	}
	switch x := e.(type) {
	case *IdentExpr:
		if v := g.find(x.Name); v != nil {
			own, deep := g.wholeUse(e, v.ty)
			return own || deep
		}
	case *FieldExpr:
		return g.fnRules.varOf(e, true).missing
	case *StructLitExpr:
		sd := g.structs[x.TypeName]
		return sd != nil && g.litNeedsRule(x, sd, nil)
	case *FnLitExpr:
		for _, ci := range x.Captures {
			if r := g.fnRules.vars[ci.Name]; !ci.ByRef && (r.written || r.missing) {
				return true
			}
		}
	case *CallExpr:
		return g.funcs[x.Callee] == nil && len(g.deepRule) > 0
	}
	return false
}
