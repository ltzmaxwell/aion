package main

import "strings"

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
