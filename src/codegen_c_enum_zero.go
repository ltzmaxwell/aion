package main

import (
	"bytes"
	"fmt"
	"strings"
)

// sentinelZeroExprFor returns a C compound literal for !ok channel receives:
// tag=-1 on !hasZero enum leaves, safe RC defaults elsewhere (0 leaks on drop).
func (g *cgen) sentinelZeroExprFor(ty string) string {
	if g.ValTyHasZero(ty) {
		return g.zeroExprFor(ty)
	}
	if strings.HasPrefix(ty, "enum:") {
		return fmt.Sprintf("((%s){ .tag = -1 })", cType(ty))
	}
	if name, ok := strings.CutPrefix(ty, "struct:"); ok {
		sd := g.Structs[name]
		if sd != nil && len(sd.Fields) > 0 {
			parts := make([]string, len(sd.Fields))
			for i, f := range sd.Fields {
				parts[i] = fmt.Sprintf(".%s = %s", cIdent(f.Name), g.sentinelZeroExprFor(g.ValTy(f.Type)))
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

// emitEnumValidFns writes recursive enum tag validators for extern "C" boundaries.
func (g *cgen) emitEnumValidFns(out *bytes.Buffer, structs []*StructDecl, enums []*EnumDecl, arrays []string, protos bool) {
	for _, at := range arrays {
		if !g.ValTyHasEnum(at) {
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
			if v.HasType && g.ValTyHasEnum(g.ValTy(v.Type)) {
				hasNested = true
				break
			}
		}
		if hasNested {
			fmt.Fprintf(out, "    switch (_self->tag) {\n")
			for i, v := range ed.Variants {
				if v.HasType {
					if vt := g.ValTy(v.Type); g.ValTyHasEnum(vt) {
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
		if !g.ValTyHasEnum(ty) {
			continue
		}
		fn := enumValidFn(ty)
		if protos {
			fmt.Fprintf(out, "static __attribute__((unused)) int %s(const %s* _self);\n", fn, cType(ty))
			continue
		}
		fmt.Fprintf(out, "static __attribute__((unused)) int %s(const %s* _self) {\n    (void)_self;\n", fn, cType(ty))
		for _, f := range sd.Fields {
			if ft := g.ValTy(f.Type); g.ValTyHasEnum(ft) {
				fmt.Fprintf(out, "    if (!%s(&_self->%s)) return 0;\n", enumValidFn(ft), cIdent(f.Name))
			}
		}
		fmt.Fprintf(out, "    return 1;\n}\n")
	}
}
