package checker

import (
	"bytes"
	"fmt"
	"slices"
)

// promiseParts lists the conjuncts of kind with parameters numbered, so that two sides can be
// compared; plain says that the running program can test one.
func promiseParts(s *FnDecl, kind string) (claims []Expr, keys []string, plain []bool) {
	paramMap := make(map[string]string, len(s.Params))
	for i, prm := range s.Params {
		if prm.Name != "" {
			paramMap[prm.Name] = fmt.Sprintf("#%d", i)
		}
	}
	var buf bytes.Buffer
	for _, ct := range s.Contracts {
		if ct.Kind != kind && ct.Kind != "preserves" {
			continue
		}
		for _, e := range conjuncts(ct.Expr) {
			buf.Reset()
			writeCanonExprParams(&buf, e, paramMap)
			claims, keys, plain = append(claims, e), append(keys, buf.String()), append(plain, ct.Kind != "preserves" && !isSpecOnlyExpr(e))
		}
	}
	return claims, keys, plain
}

// noteStep lists each `requires` of the code that its users cannot see, and each `ensures` they see
// that the code does not state. Both sides are a signature with its promises.
func (c *Checker) noteStep(code, seen *FnDecl, name string, sp, ref Span) {
	if c.lenient || c.inSpecExpr || c.inGhost || c.top == nil {
		return
	}
	add := func(kind string, from, to *FnDecl) {
		claims, keys, plain := promiseParts(from, kind)
		_, have, _ := promiseParts(to, kind)
		for i, k := range keys {
			if !slices.Contains(have, k) {
				h := HiddenPromise{Fn: c.top.Name, Line: sp.Line, Callee: name, Kind: kind, Claim: claimOf(claims[i]), Use: useValue}
				h.Tested = kind == "requires" && name != inlineName && name != valueName && plain[i] && !exprHasGhostRef(claims[i], c.funcs, nil)
				*c.valueUses = append(*c.valueUses, valueUse{HiddenPromise: h, Ref: ref, Claim: claims[i], From: from, To: to})
			}
		}
	}
	add("requires", code, seen)
	add("ensures", seen, code)
}

// noteRef notes a function used as a value, for now as if nobody could see what it states.
func (c *Checker) noteRef(code *FnDecl, name string, sp Span) {
	c.noteStep(code, &FnDecl{}, name, sp, sp)
}

// noteStore compares both sides where a value is stored under a type that hides its code.
func (c *Checker) noteStore(e Expr, got, want TypeRef, sp Span) {
	if id := c.ifaces[want.Name]; id != nil && got.Name != want.Name && got.Name != "nil" {
		sn := got.Name
		if sn == "Ref" {
			sn = got.DType
		}
		for _, m := range id.Methods {
			if fn := c.findMethod(sn, m.Name); fn != nil && len(fn.Params) > 0 {
				c.noteStep(&FnDecl{Params: fn.Params[1:], RetType: fn.RetType, RetTypes: fn.RetTypes, Contracts: fn.Contracts},
					&FnDecl{Params: m.Params, RetType: m.RetType, RetTypes: m.RetTypes, Contracts: m.Contracts}, fn.Name, sp, Span{})
			}
		}
		return
	}
	if want.Name != "Func" || got.Name != "Func" {
		return
	}
	code, name, ref := typeSig(got), valueName, Span{}
	switch x := e.(type) {
	case *IdentExpr:
		if fn := c.funcs[x.Name]; fn != nil && c.vars[x.Name] == nil {
			code, name, ref = fn, fn.Name, x.Span
		}
	case *FnLitExpr:
		code, name, ref = litSig(x), inlineName, x.Span
	}
	if ref != (Span{}) && !c.lenient {
		*c.valueUses = slices.DeleteFunc(*c.valueUses, func(u valueUse) bool { return u.Ref == ref && u.Fn == c.top.Name })
	}
	c.noteStep(code, typeSig(want), name, sp, ref)
}
