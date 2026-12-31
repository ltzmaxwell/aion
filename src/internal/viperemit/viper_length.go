package viperemit

import (
	"bytes"
	"fmt"
	"strings"
)

// readLength models reading the int64 length field of a value that exists at run time. Growth traps
// before that field can overflow (NAME##_push, NAME##_set, aion_rc_alloc), so the length fits i64.
// Spec and ghost sequences need not exist in memory: nothing is stated about them.
func (g *vipergen) readLength(buf *bytes.Buffer, ind, val string, ty TypeRef) {
	g.readLengths(buf, ind, val, ty, false)
}

// readLengths also covers the elements of a slice of slices or strings when elems is set.
func (g *vipergen) readLengths(buf *bytes.Buffer, ind, val string, ty TypeRef, elems bool) {
	if g.inSpec || g.inGhost || (ty.Name != "Slice" && ty.Name != "str" && ty.Name != "Map") {
		return
	}
	vt := g.viperType(ty)
	if vt == "" {
		return
	}
	name := "__aion_read_len_" + viperTypeTag(vt)
	enss := []string{"_n == |_s| && inI64(_n)"}
	if elems {
		name = "__aion_read_elem_lens_" + viperTypeTag(vt)
		enss = append(enss, "(forall __ti: Int :: { |_s[__ti]| } 0 <= __ti && __ti < |_s| ==> inI64(|_s[__ti]|))")
	}
	g.ensureStub(viperStubDecl{
		name:    name,
		params:  []viperTypedParam{{name: "_s", vtype: vt}},
		returns: []viperTypedParam{{name: "_n", vtype: "Int"}},
		ensures: enss,

		returnsAlways: true,
	})
	tmp := g.freshTmp("len")
	fmt.Fprintf(buf, "%svar %s: Int\n", ind, tmp)
	fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, tmp, name, val)
}

// storeRefField writes a field of a heap object. RefInv_<T> bounds the length of its slices and
// strings, so the length of the stored value, which now exists in memory, is read here.
func (g *vipergen) storeRefField(buf *bytes.Buffer, ind, ref, structName, field, val string) {
	place := fmt.Sprintf("%s.%s", ref, viperHeapField(structName, field))
	fmt.Fprintf(buf, "%s%s := %s\n", ind, place, val)
	sd := g.structs[structName]
	if !g.refUsesPredicate(sd) {
		return
	}
	for _, fld := range sd.Fields {
		if fld.Name == field && fld.Type.Name != "Map" { // the predicate says nothing about maps
			g.readLength(buf, ind, place, fld.Type)
		}
	}
}

// readRefField states the type ranges inside a value read from a heap field (each element of a
// []i64 fits i64) and returns val. The model checks numbers when they are made, and the heap rules
// carry no element ranges. Struct rules are left out: a program can break one between two writes.
func (g *vipergen) readRefField(buf *bytes.Buffer, ind, val, structName, field string) string {
	if buf == nil || g.inSpec || g.inGhost || !g.opts.CheckOverflow {
		return val
	}
	ty := g.structFieldType(structName, field)
	vt := g.viperType(ty)
	if vt == "" || viperIntWidthPred(ty.Name) != "" { // the permission clauses bound plain numbers
		return val
	}
	var enss []string
	for _, cl := range g.valueTypeBoundsClauses(ty, "_v") {
		if !strings.Contains(cl, "__aion_inv_") {
			enss = append(enss, cl)
		}
	}
	if len(enss) == 0 {
		return val
	}
	name := "__aion_read_" + viperHeapField(structName, field)
	g.ensureStub(viperStubDecl{
		name:          name,
		params:        []viperTypedParam{{name: "_v", vtype: vt}},
		ensures:       enss,
		returnsAlways: true,
	})
	fmt.Fprintf(buf, "%s%s(%s)\n", ind, name, val)
	return val
}

// readArgLengths reads the lengths that the precondition of callee bounds for parameter p.
func (g *vipergen) readArgLengths(buf *bytes.Buffer, ind string, callee *FnDecl, p Param, val string) {
	switch p.Type.Name {
	case "Slice", "str", "Map":
		if fnParamNeedsLenBound(callee, p.Name) {
			elems := p.Type.Name == "Slice" && p.Type.DType == "str" && p.Mode != ModeMut && fnSliceElemNeedsLenBound(callee, p.Name)
			g.readLengths(buf, ind, val, p.Type, elems)
		}
	default:
		sd, ok := g.structs[p.Type.Name]
		if !ok {
			return
		}
		for _, fld := range sd.Fields {
			if fnStructFieldNeedsLenBound(callee, p.Name, fld.Name) {
				g.readLength(buf, ind, fmt.Sprintf("%s.%s", val, viperADTField(sd.Name, fld.Name)), fld.Type)
			}
		}
	}
}

// readCondLengths repeats the length reads of a loop condition where the loop tests it again.
func (g *vipergen) readCondLengths(buf *bytes.Buffer, ind string, cond Expr) {
	astWalk{expr: func(e Expr) {
		if ce, ok := e.(*CallExpr); ok && ce.Callee == "len" && len(ce.Args) == 1 {
			g.evalExpr(buf, ind, ce)
		}
	}}.exprs(cond)
}
