package main

import (
	"bytes"
	"fmt"
	"strings"
)

func viperFullTypeKey(t TypeRef) string {
	var b strings.Builder
	b.WriteString(t.Name)
	if t.DType != "" {
		b.WriteByte('_')
		b.WriteString(t.DType)
	}
	for _, in := range t.Inner {
		if in != nil {
			b.WriteByte('_')
			b.WriteString(viperFullTypeKey(*in))
		}
	}
	return b.String()
}

// enumHasZero reports whether an enum's tag-0 variant is a valid zero value (no payload).
func enumHasZero(ed *EnumDecl) bool {
	return ed != nil && len(ed.Variants) > 0 && !ed.Variants[0].HasType
}

// typeRefHasZero reports whether ty has a valid zero value (ADR 0003).
func typeRefHasZero(structs map[string]*StructDecl, enums map[string]*EnumDecl, ty TypeRef, seen map[string]bool) bool {
	if ty.Name == "Array" {
		if n, _, ok := parseArrayDType(ty.DType); ok && n == 0 {
			return true
		}
		if len(ty.Inner) == 1 && ty.Inner[0] != nil {
			return typeRefHasZero(structs, enums, *ty.Inner[0], seen)
		}
		return true
	}
	if ed := enums[ty.Name]; ed != nil {
		return enumHasZero(ed)
	}
	if sd := structs[ty.Name]; sd != nil {
		if seen[ty.Name] {
			return true
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		seen[ty.Name] = true
		for _, f := range sd.Fields {
			if !typeRefHasZero(structs, enums, f.Type, seen) {
				return false
			}
		}
		return true
	}
	if ty.Name == "Result" {
		return false
	}
	return true
}

func (c *Checker) typeHasZero(ty TypeRef) bool {
	return typeRefHasZero(c.structs, c.enums, ty, nil)
}

func (g *vipergen) typeHasZero(ty TypeRef) bool {
	return typeRefHasZero(g.structs, g.enums, ty, nil)
}

func (g *gnogen) typeHasZero(ty TypeRef) bool {
	return typeRefHasZero(g.structs, g.enums, ty, nil)
}

func (p *prover) typeHasZero(ty TypeRef) bool {
	return typeRefHasZero(p.structs, p.enums, ty, nil)
}

func (g *cgen) valTyHasZero(ty string) bool {
	return g.valTyHasZeroRec(ty, nil)
}

func (g *cgen) valTyHasZeroRec(ty string, seen map[string]bool) bool {
	if n, elem, ok := arrayValTyParts(ty); ok {
		if n == 0 {
			return true
		}
		return g.valTyHasZeroRec(elem, seen)
	}
	if name, ok := strings.CutPrefix(ty, "enum:"); ok {
		return enumHasZero(g.enums[name])
	}
	if name, ok := strings.CutPrefix(ty, "struct:"); ok {
		return g.structHasZero(name, seen)
	}
	if name, ok := strings.CutPrefix(ty, "structptr:"); ok {
		return g.structHasZero(name, seen)
	}
	return true
}

func (g *cgen) structHasZero(name string, seen map[string]bool) bool {
	sd := g.structs[name]
	if sd == nil || seen[name] {
		return true
	}
	if seen == nil {
		seen = map[string]bool{}
	}
	seen[name] = true
	for _, f := range sd.Fields {
		if !g.valTyHasZeroRec(g.valTy(f.Type), seen) {
			return false
		}
	}
	return true
}

// valTyHasEnum reports whether ty is an enum or a struct holding an enum by value.
func (g *cgen) valTyHasEnum(ty string) bool {
	return g.valTyHasEnumRec(ty, nil)
}

func (g *cgen) valTyHasEnumRec(ty string, seen map[string]bool) bool {
	if n, elem, ok := arrayValTyParts(ty); ok {
		return n > 0 && g.valTyHasEnumRec(elem, seen)
	}
	if name, ok := strings.CutPrefix(ty, "enum:"); ok {
		return g.enums[name] != nil
	}
	if name, ok := strings.CutPrefix(ty, "struct:"); ok {
		return g.structHasEnum(name, seen)
	}
	if name, ok := strings.CutPrefix(ty, "structptr:"); ok {
		return g.structHasEnum(name, seen)
	}
	return false
}

func (g *cgen) structHasEnum(name string, seen map[string]bool) bool {
	sd := g.structs[name]
	if sd == nil || seen[name] {
		return false
	}
	if seen == nil {
		seen = map[string]bool{}
	}
	seen[name] = true
	for _, f := range sd.Fields {
		if g.valTyHasEnumRec(g.valTy(f.Type), seen) {
			return true
		}
	}
	return false
}

// sentinelZeroExprFor returns a C compound literal for !ok channel receives:
// tag=-1 on !hasZero enum leaves, safe RC defaults elsewhere (0 leaks on drop).
func (g *cgen) sentinelZeroExprFor(ty string) string {
	if g.valTyHasZero(ty) {
		return g.zeroExprFor(ty)
	}
	if strings.HasPrefix(ty, "enum:") {
		return fmt.Sprintf("((%s){ .tag = -1 })", cType(ty))
	}
	if name, ok := strings.CutPrefix(ty, "struct:"); ok {
		sd := g.structs[name]
		if sd != nil && len(sd.Fields) > 0 {
			parts := make([]string, len(sd.Fields))
			for i, f := range sd.Fields {
				parts[i] = fmt.Sprintf(".%s = %s", cIdent(f.Name), g.sentinelZeroExprFor(g.valTy(f.Type)))
			}
			return fmt.Sprintf("((%s){ %s })", cType(ty), strings.Join(parts, ", "))
		}
	}
	if n, elem, ok := arrayValTyParts(ty); ok && n > 0 {
		elemSent := g.sentinelZeroExprFor(elem)
		parts := make([]string, n)
		for i := range parts {
			parts[i] = elemSent
		}
		return fmt.Sprintf("((%s){ .data = { %s } })", cType(ty), strings.Join(parts, ", "))
	}
	return g.zeroExprFor(ty)
}

func enumValidFn(ty string) string {
	if strings.HasPrefix(ty, "arr:") {
		return "aion_enum_valid_" + arrCType(ty)
	}
	if name, ok := strings.CutPrefix(ty, "enum:"); ok {
		return "aion_enum_valid_enum_" + name
	}
	if name, ok := strings.CutPrefix(ty, "struct:"); ok {
		return "aion_enum_valid_struct_" + name
	}
	if name, ok := strings.CutPrefix(ty, "structptr:"); ok {
		return "aion_enum_valid_struct_" + name
	}
	return ""
}

// emitEnumValidFns writes recursive enum tag validators for extern "C" boundaries.
func (g *cgen) emitEnumValidFns(out *bytes.Buffer, structs []*StructDecl, enums []*EnumDecl, arrays []string, protos bool) {
	for _, at := range arrays {
		if !g.valTyHasEnum(at) {
			continue
		}
		n, elem, ok := arrayValTyParts(at)
		if !ok || n <= 0 {
			continue
		}
		fn := enumValidFn(at)
		if protos {
			fmt.Fprintf(out, "static __attribute__((unused)) int %s(const %s* _self);\n", fn, cType(at))
			continue
		}
		fmt.Fprintf(out, "static __attribute__((unused)) int %s(const %s* _self) {\n", fn, cType(at))
		fmt.Fprintf(out, "    for (int64_t _i = 0; _i < %dLL; _i++) {\n", n)
		fmt.Fprintf(out, "        if (!%s(&_self->data[_i])) return 0;\n", enumValidFn(elem))
		fmt.Fprintf(out, "    }\n    return 1;\n}\n")
	}
	for _, ed := range enums {
		ty := "enum:" + ed.Name
		fn := enumValidFn(ty)
		if protos {
			fmt.Fprintf(out, "static __attribute__((unused)) int %s(const %s* _self);\n", fn, cType(ty))
			continue
		}
		fmt.Fprintf(out, "static __attribute__((unused)) int %s(const %s* _self) {\n", fn, cType(ty))
		fmt.Fprintf(out, "    if (AION_UNLIKELY((uint32_t)_self->tag >= %dU)) return 0;\n", len(ed.Variants))
		hasNested := false
		for _, v := range ed.Variants {
			if v.HasType && g.valTyHasEnum(g.valTy(v.Type)) {
				hasNested = true
				break
			}
		}
		if hasNested {
			fmt.Fprintf(out, "    switch (_self->tag) {\n")
			for i, v := range ed.Variants {
				if v.HasType {
					if vt := g.valTy(v.Type); g.valTyHasEnum(vt) {
						fmt.Fprintf(out, "    case %d: return %s(&_self->u.v_%s);\n", i, enumValidFn(vt), v.Name)
					}
				}
			}
			fmt.Fprintf(out, "    default: return 1;\n    }\n")
		} else {
			fmt.Fprintf(out, "    return 1;\n")
		}
		fmt.Fprintf(out, "}\n")
	}
	for _, sd := range structs {
		ty := "struct:" + sd.Name
		if !g.valTyHasEnum(ty) {
			continue
		}
		fn := enumValidFn(ty)
		if protos {
			fmt.Fprintf(out, "static __attribute__((unused)) int %s(const %s* _self);\n", fn, cType(ty))
			continue
		}
		fmt.Fprintf(out, "static __attribute__((unused)) int %s(const %s* _self) {\n    (void)_self;\n", fn, cType(ty))
		for _, f := range sd.Fields {
			if ft := g.valTy(f.Type); g.valTyHasEnum(ft) {
				fmt.Fprintf(out, "    if (!%s(&_self->%s)) return 0;\n", enumValidFn(ft), cIdent(f.Name))
			}
		}
		fmt.Fprintf(out, "    return 1;\n}\n")
	}
}
