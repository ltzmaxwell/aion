package main

import (
	"fmt"
	"strings"
)

// TypeEnv provides type-string mapping, enum/zero inspection, and struct-rule
// queries shared by meaning lowering and C codegen without coupling lowering to *cgen.
// Note: holdsRule lazily memoizes results into deepRule, so each TypeEnv instance
// is intended for single-goroutine use (not safe to share concurrently).
type TypeEnv struct {
	structs  map[string]*StructDecl
	enums    map[string]*EnumDecl
	ifaces   map[string]*InterfaceDecl
	funcs    map[string]*FnDecl
	rules    *rulePlan
	deepRule map[string]bool // memoized holdsRule cache
}

func (g *TypeEnv) sliceValTyFromDType(dt string) string {
	switch {
	case strings.HasPrefix(dt, "Slice:"):
		return "slice:" + g.sliceValTyFromDType(strings.TrimPrefix(dt, "Slice:"))
	case strings.HasPrefix(dt, "Array:"):
		return "slice:" + g.elemValTyFromKey(dt)
	case strings.HasPrefix(dt, "Ref:"):
		return "slice:ref:" + strings.TrimPrefix(dt, "Ref:")
	case strings.HasPrefix(dt, "Chan:"):
		return "slice:chan:" + strings.TrimPrefix(dt, "Chan:")
	case strings.HasPrefix(dt, "Mutex:"):
		return "slice:mutex:" + strings.TrimPrefix(dt, "Mutex:")
	case strings.HasPrefix(dt, "Map:"):
		return "slice:map:" + strings.TrimPrefix(dt, "Map:")
	default:
		return "slice:" + dt
	}
}

func (g *TypeEnv) sliceValTyOfElem(elemValTy string) string {
	switch {
	case strings.HasPrefix(elemValTy, "struct:"):
		return "slice:" + strings.TrimPrefix(elemValTy, "struct:")
	case strings.HasPrefix(elemValTy, "enum:"):
		return "slice:" + strings.TrimPrefix(elemValTy, "enum:")
	case strings.HasPrefix(elemValTy, "iface:"):
		return "slice:" + strings.TrimPrefix(elemValTy, "iface:")
	default:
		return "slice:" + elemValTy
	}
}

func (g *TypeEnv) valTy(t TypeRef) string {
	if isCapType(t.Name) {
		return "cap:" + t.Name
	}
	if t.Name == "Func" {
		return g.fnValTyOf(t)
	}
	if t.Name == "Ref" {
		return "ref:" + t.DType
	}
	if t.Name == "Array" {
		var elemTy string
		if len(t.Inner) == 1 && t.Inner[0] != nil {
			elemTy = g.valTy(*t.Inner[0])
		} else if _, ek, ok := arrayDTypeParts(t.DType); ok {
			elemTy = g.elemValTyFromKey(ek)
		} else {
			elemTy = "i64"
		}
		return fmt.Sprintf("arr:%d:%s", t.ArrayLen, elemTy)
	}
	if t.Name == "Slice" {
		if len(t.Inner) == 1 && t.Inner[0] != nil {
			in := *t.Inner[0]
			if in.Name == "Func" {
				return "slice:" + g.fnValTyOf(in)
			}
			if in.Name == "Slice" || in.Name == "Array" {
				return "slice:" + g.valTy(in)
			}
		}
		return g.sliceValTyFromDType(g.containerKey(t))
	}
	if t.Name == "Map" {
		return "map:" + g.containerKey(t)
	}
	if t.Name == "IdMap" {
		return "idmap"
	}
	if t.Name == weakCell {
		return "weak"
	}
	if t.Name == "Chan" {
		return "chan:" + g.containerKey(t)
	}
	if t.Name == "Mutex" {
		return "mutex:" + g.containerKey(t)
	}
	if t.Name != "" {
		if _, ok := g.structs[t.Name]; ok {
			return "struct:" + t.Name
		}
		if _, ok := g.enums[t.Name]; ok {
			return "enum:" + t.Name
		}
		if _, ok := g.ifaces[t.Name]; ok {
			return "iface:" + t.Name
		}
	}
	return valTy(t)
}

func (g *TypeEnv) sliceElemValTy(sliceTy string) string {
	dt := strings.TrimPrefix(sliceTy, "slice:")
	if strings.HasPrefix(dt, "slice:") || strings.HasPrefix(dt, "arr:") || strings.HasPrefix(dt, "map:") || strings.HasPrefix(dt, "fn:") || strings.HasPrefix(dt, "ref:") || strings.HasPrefix(dt, "chan:") || strings.HasPrefix(dt, "mutex:") {
		return dt
	}
	switch dt {
	case "u8", "i8", "i16", "i32", "i64", "u16", "u32", "u64", "f32", "f64", "bool", "str", "u8x16", "u8x32", "f32x4", "i32x4":
		return dt
	}
	if _, ok := g.structs[dt]; ok {
		return "struct:" + dt
	}
	if _, ok := g.enums[dt]; ok {
		return "enum:" + dt
	}
	if _, ok := g.ifaces[dt]; ok {
		return "iface:" + dt
	}
	return dt
}

func (g *TypeEnv) findIfaceMethod(structName, methName string) *FnDecl {
	if fn, ok := g.funcs[structName+"."+methName]; ok {
		return fn
	}
	if fn, ok := g.funcs["Ref_"+structName+"."+methName]; ok {
		return fn
	}
	return nil
}

func (g *TypeEnv) paramValTy(p Param) string {
	ty := g.valTy(p.Type)
	if p.Mode == ModeMut && strings.HasPrefix(ty, "struct:") {
		return "structptr:" + strings.TrimPrefix(ty, "struct:")
	}
	return ty
}

func (g *TypeEnv) fieldValTy(structName, field string) string {
	if sd, ok := g.structs[structName]; ok {
		for _, fld := range sd.Fields {
			if fld.Name == field {
				return g.valTy(fld.Type)
			}
		}
	}
	return "i64"
}

// containerKey is the part of a container's type name after "slice:", "map:", "chan:" or
// "mutex:". DType loses function types and nested maps, so those are rebuilt from Inner.
func (g *TypeEnv) containerKey(t TypeRef) string {
	if !lossyDType(t) {
		return t.DType
	}
	key := g.elemKey(*t.Inner[len(t.Inner)-1])
	if t.Name == "Map" {
		return t.Inner[0].Name + ":" + key
	}
	return key
}

func (g *TypeEnv) elemKey(t TypeRef) string {
	switch t.Name {
	case "Func":
		return g.fnValTyOf(t)
	case "Slice", "Map", "Chan", "Mutex":
		return t.Name + ":" + g.containerKey(t)
	case "Array":
		if len(t.Inner) == 1 && t.Inner[0] != nil {
			return fmt.Sprintf("Array:%d:%s", t.ArrayLen, g.elemKey(*t.Inner[0]))
		}
		return "Array:" + t.DType
	}
	return containerElemKey(t)
}

func (g *TypeEnv) elemValTyFromKey(v string) string {
	if strings.HasPrefix(v, "Ref:") {
		return "ref:" + strings.TrimPrefix(v, "Ref:")
	}
	if strings.HasPrefix(v, "Slice:") {
		return g.sliceValTyFromDType(strings.TrimPrefix(v, "Slice:"))
	}
	if strings.HasPrefix(v, "Array:") {
		rest := strings.TrimPrefix(v, "Array:")
		if n, ek, ok := parseArrayDType(rest); ok {
			return fmt.Sprintf("arr:%d:%s", n, g.elemValTyFromKey(ek))
		}
	}
	if strings.HasPrefix(v, "Map:") {
		return "map:" + strings.TrimPrefix(v, "Map:")
	}
	if strings.HasPrefix(v, "Chan:") {
		return "chan:" + strings.TrimPrefix(v, "Chan:")
	}
	if strings.HasPrefix(v, "Mutex:") {
		return "mutex:" + strings.TrimPrefix(v, "Mutex:")
	}
	if _, ok := g.structs[v]; ok {
		return "struct:" + v
	}
	if _, ok := g.enums[v]; ok {
		return "enum:" + v
	}
	if _, ok := g.ifaces[v]; ok {
		return "iface:" + v
	}
	return v
}

func (g *TypeEnv) mapKeyValTy(mapTy string) (string, string) {
	body := strings.TrimPrefix(mapTy, "map:")
	colon := strings.IndexByte(body, ':')
	if colon < 0 {
		return "str", "i64"
	}
	return g.elemValTyFromKey(body[:colon]), g.elemValTyFromKey(body[colon+1:])
}

func (g *TypeEnv) fnValTyOf(t TypeRef) string {
	var ps []string
	for _, pt := range t.FnParams {
		ps = append(ps, g.valTy(pt))
	}
	rt := "i64"
	if t.FnRet != nil {
		rt = g.valTy(*t.FnRet)
	}
	return fnSigKey(ps, rt)
}

func (g *TypeEnv) fnValTyOfDecl(fn *FnDecl) string {
	var ps []string
	for _, p := range fn.Params {
		ps = append(ps, g.valTy(p.Type))
	}
	return fnSigKey(ps, g.valTy(fn.RetType))
}

func (g *TypeEnv) fnValTyOfLit(fl *FnLitExpr) string {
	var ps []string
	for _, p := range fl.Params {
		ps = append(ps, g.valTy(p.Type))
	}
	return fnSigKey(ps, g.valTy(fl.RetType))
}

func (g *TypeEnv) ruledStruct(ty string) *StructDecl {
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
func (g *TypeEnv) holdsRule(ty string) bool {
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
	case "arr":
		if n, et, ok := arrayValTyParts(ty); ok && n > 0 {
			out = g.holdsRule(et)
		}
	}
	g.deepRule[ty] = out
	return out
}

func (g *TypeEnv) litNeedsRule(ex *StructLitExpr, sd *StructDecl, provided map[string]bool) bool {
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

func (g *TypeEnv) valTyHasZero(ty string) bool {
	return g.valTyHasZeroRec(ty, nil)
}

func (g *TypeEnv) valTyHasZeroRec(ty string, seen map[string]bool) bool {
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

func (g *TypeEnv) structHasZero(name string, seen map[string]bool) bool {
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
func (g *TypeEnv) valTyHasEnum(ty string) bool {
	return g.valTyHasEnumRec(ty, nil)
}

func (g *TypeEnv) valTyHasEnumRec(ty string, seen map[string]bool) bool {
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

func (g *TypeEnv) structHasEnum(name string, seen map[string]bool) bool {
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
