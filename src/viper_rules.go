package main

import (
	"bytes"
	"fmt"
	"strings"
)

// Struct rules in the Viper translation: asserted at the same points as the C checks (struct_rules.go).

// rulesFor is the check plan of the function or closure body about to be emitted.
func (g *vipergen) rulesFor(fn *FnDecl) *fnRules {
	if fn.Ghost || fn.IsLemma {
		return nil
	}
	rp := rulesOf(g.file)
	if g.closureLit != nil {
		if fr := rp.ofLit(g.closureLit); fr != nil {
			return fr
		}
	}
	return rp.of(fn)
}

func (g *vipergen) checksRules(buf *bytes.Buffer) bool {
	return buf != nil && g.fnRules != nil && !g.inGhost && !g.inSpec
}

func (g *vipergen) assertRule(buf *bytes.Buffer, ind string, sp Span, clause string) {
	g.markVprLine(buf, "fn", sp, "invariant", "", nil)
	fmt.Fprintf(buf, "%sassert %s // struct_inv\n", ind, clause)
}

// deepRuleClauses are the rules of every struct stored by value inside v, v included.
func (g *vipergen) deepRuleClauses(t TypeRef, v string) []string {
	var out []string
	if sd := g.structs[t.Name]; sd != nil {
		for _, fld := range sd.Fields {
			out = append(out, g.deepRuleClauses(fld.Type, v+"."+viperADTField(sd.Name, fld.Name))...)
		}
		if len(sd.Invariants) > 0 {
			g.keepStructs[sd.Name] = true
			out = append(out, fmt.Sprintf("%s(%s)", viperStructInvFn(sd.Name), v))
		}
	} else if ed := g.enums[t.Name]; ed != nil {
		for _, vr := range ed.Variants {
			if !vr.HasType || vr.Type.Name == t.Name {
				continue
			}
			for _, cl := range g.deepRuleClauses(vr.Type, v+"."+viperEnumPayload(ed.Name, vr.Name)) {
				out = append(out, fmt.Sprintf("(%s.is%s ==> %s)", v, viperEnumCtor(ed.Name, vr.Name), cl))
			}
		}
	}
	return out
}

// assertZero checks the zero value of t wherever the program can get one; when limits the case.
func (g *vipergen) assertZero(buf *bytes.Buffer, ind string, sp Span, t TypeRef, when string) {
	if !g.checksRules(buf) || len(g.deepRuleClauses(t, "_")) == 0 {
		return
	}
	for _, cl := range g.deepRuleClauses(t, g.viperDefaultVal(t)) {
		if when != "" {
			cl = fmt.Sprintf("(%s ==> %s)", when, cl)
		}
		g.assertRule(buf, ind, sp, cl)
	}
}

// assertWhole checks a variable or field path that is read as a whole after its fields changed.
func (g *vipergen) assertWhole(buf *bytes.Buffer, ind string, e Expr, v string, t TypeRef) {
	if !g.checksRules(buf) || e == nil {
		return
	}
	r := g.fnRules.varOf(e, true)
	if id, ok := e.(*IdentExpr); ok {
		if entry, found := g.lookupVarEntry(id.Name); !found || entry.isGhost {
			return
		}
	}
	if r.missing {
		for _, cl := range g.deepRuleClauses(t, v) {
			g.assertRule(buf, ind, e.exprSpan(), cl)
		}
	} else if sd := g.structs[t.Name]; r.written && sd != nil {
		g.assertStructInv(buf, ind, e.exprSpan(), sd, v)
	}
}

// assertAround checks the structs around a changed place, innermost first.
func (g *vipergen) assertAround(buf *bytes.Buffer, ind string, sp Span, place Expr) {
	if !g.checksRules(buf) {
		return
	}
	isRef := func(e Expr) bool { return g.placeType(e).Name == "Ref" }
	as := enclosing(place, isRef)
	for i := len(as) - 1; i >= 0; i-- {
		t := g.placeType(as[i])
		name := t.Name
		if name == "Ref" {
			name = t.DType
		}
		sd := g.structs[name]
		if sd == nil || len(sd.Invariants) == 0 {
			continue
		}
		v, _ := g.evalExpr(buf, ind, as[i])
		if t.Name == "Ref" {
			v = g.heapStruct(sd, v)
		}
		g.assertStructInv(buf, ind, sp, sd, v)
	}
}

func (g *vipergen) placeType(e Expr) TypeRef {
	if id, ok := e.(*IdentExpr); ok {
		if entry, found := g.lookupVarEntry(id.Name); found {
			return entry.ty
		}
	}
	if t, ok := g.exprType(e); ok {
		return t
	}
	return g.inferSpecExprType(e)
}

// heapStruct is the value of the object ref points to.
func (g *vipergen) heapStruct(sd *StructDecl, ref string) string {
	g.keepStructs[sd.Name] = true
	fs := make([]string, len(sd.Fields))
	for i, f := range sd.Fields {
		fs[i] = fmt.Sprintf("%s.%s", ref, viperHeapField(sd.Name, f.Name))
	}
	return fmt.Sprintf("%s(%s)", viperADTCtor(sd.Name), strings.Join(fs, ", "))
}

// assertRefRun checks the objects whose fields a run of writes ending at st changed.
func (g *vipergen) assertRefRun(buf *bytes.Buffer, ind string, st Stmt) {
	if !g.checksRules(buf) {
		return
	}
	for _, n := range g.fnRules.after[st] {
		entry, ok := g.lookupVarEntry(n)
		if !ok || !entry.isRef {
			continue
		}
		if sd := g.structs[entry.refType]; sd != nil && len(sd.Invariants) > 0 {
			g.assertStructInv(buf, ind, st.stmtSpan(), sd, g.heapStruct(sd, entry.vName))
		}
	}
}

// assertCaptures checks the variables a closure copies.
func (g *vipergen) assertCaptures(buf *bytes.Buffer, ind string, fl *FnLitExpr) {
	for _, c := range fl.Captures {
		if entry, ok := g.lookupVarEntry(c.Name); ok && !c.ByRef {
			if entry.okVar != "" && buf != nil && !g.inGhost {
				g.markVprLine(buf, "fn", fl.Span, "uninit_enum", "", fl)
				fmt.Fprintf(buf, "%sassert %s // uninit_enum\n", ind, entry.okVar)
			}
			g.assertWhole(buf, ind, &IdentExpr{Name: c.Name, Span: fl.Span}, entry.vName, entry.ty)
		}
	}
}

// sharedClauses describe a variable that a closure and its owner both change: each may leave its
// rule broken until the next whole use, so the other side must not rely on it.
func (g *vipergen) sharedClauses(name string, t TypeRef, v string) []string {
	all := g.valueTypeBoundsClauses(t, v)
	r := rulesOfVar(g.fnRules, name)
	if !r.written && !r.missing {
		return all
	}
	own := fmt.Sprintf("%s(%s)", viperStructInvFn(t.Name), v)
	var out []string
	for _, cl := range all {
		if cl != own && !(r.missing && g.isRuleClause(cl)) {
			out = append(out, cl)
		}
	}
	return out
}

// paramClauses is what a body may assume about a value parameter; closures get captures as parameters.
func (g *vipergen) paramClauses(p Param, v string) []string {
	if g.sharedParams[p.Name] {
		return g.sharedClauses(p.Name, p.Type, v)
	}
	return g.valueTypeBoundsClauses(p.Type, v)
}

func rulesOfVar(fr *fnRules, name string) varRule {
	if fr == nil {
		return varRule{}
	}
	return fr.vars[name]
}

// isRuleClause recognises a call of a struct's rule function.
func (g *vipergen) isRuleClause(cl string) bool {
	head, _, ok := strings.Cut(cl, "(")
	if !ok {
		return false
	}
	for n, sd := range g.structs {
		if len(sd.Invariants) > 0 && head == viperStructInvFn(n) {
			return true
		}
	}
	return false
}
