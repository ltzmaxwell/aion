package main

import (
	"bytes"
	"fmt"
	"strings"
)

// Struct rules in runnable Gno output: tested at the same points as in C (struct_rules.go).
// Gno has no 128-bit numbers, so a rule whose arithmetic leaves 64 bits stops with "integer overflow".

func (g *gnogen) checksRules() bool {
	return g.fnRules != nil && !g.inSpec && !g.opts.ForVerify
}

func (g *gnogen) ruledStruct(t TypeRef) *StructDecl {
	if sd := g.structs[t.Name]; sd != nil && len(rulesOf(g.file).partsOf(sd).run) > 0 {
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
	r := g.fnRules.varOf(e, true)
	switch {
	case r.missing && g.holdsRule(t):
		if ptr {
			return g.ruleFn("deepp", t.Name)
		}
		return g.ruleFn("deep", t.Name)
	case r.written && g.ruledStruct(t) != nil:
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

// litPtr is the address of a literal; a tested one is a call result, which has no address.
func (g *gnogen) litPtr(e Expr) string {
	s := g.expr(e)
	if _, ok := e.(*StructLitExpr); ok && strings.HasPrefix(s, "_aion_") {
		t := g.exprType(e).Name
		return fmt.Sprintf("func(_v %s) *%s { return &_v }(%s)", t, t, s)
	}
	return "&" + s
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
	for _, n := range g.fnRules.after[st] {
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
	for _, p := range fn.Params {
		if p.Mode == ModeMut && g.fnRules.vars[p.Name].written && g.ruledStruct(p.Type) != nil {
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
			for _, pt := range rulesOf(g.file).partsOf(sd).run {
				g.varTypes, g.varMapTypes = map[string]TypeRef{pt.binder: {Name: t}}, map[string]string{}
				g.ptrParams, g.mutSliceParams = map[string]bool{}, map[string]bool{}
				bind := ""
				if pt.binder != "v" {
					bind = fmt.Sprintf("%s := v; ", pt.binder)
				}
				fmt.Fprintf(buf, "\tif %s!(%s) {\n\t\tpanic(\"struct invariant of %s failed\")\n\t}\n", bind, g.expr(pt.expr), t)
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
		if i < len(fn.Params) && fn.Params[i].Mode == ModeMut {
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
