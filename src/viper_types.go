package main

import (
	"bytes"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// viperReserved lists Viper Silver keywords and built-in type/predicate names
// that must never appear unescaped as user variable or parameter identifiers.
var viperReserved = map[string]bool{
	"result": true, "Int": true, "Perm": true, "Bool": true, "Ref": true,
	"Rational": true, "Seq": true, "Set": true, "Multiset": true, "Map": true,
	"true": true, "false": true, "null": true, "none": true, "write": true,
	"wildcard": true, "epsilon": true, "perm": true, "acc": true, "old": true,
	"forperm": true, "unfolding": true, "in": true, "let": true, "forall": true,
	"exists": true, "domain": true, "axiom": true, "function": true,
	"predicate": true, "method": true, "returns": true, "requires": true,
	"ensures": true, "invariant": true, "decreases": true, "var": true,
	"if": true, "elseif": true, "else": true, "while": true, "goto": true,
	"label": true, "assert": true, "inhale": true, "exhale": true,
	"assume": true, "fold": true, "unfold": true, "new": true, "fresh": true,
	"constraining": true, "define": true, "adt": true, "type": true,
	"field": true, "import": true, "package": true, "apply": true, "wand": true,
	"union": true, "intersection": true, "setminus": true, "subset": true,
	"range": true, "keys": true, "values": true, "unique": true, "derives": true,
	"quasihavoc": true, "quasihavocall": true, "this": true, "Flt": true,
	"aionDiv": true, "aionRem": true, "aionShl": true, "aionShr": true,
	"aionBitAnd": true, "aionBitOr": true, "aionBitXor": true,
	"strLt": true, "strEmpty": true, "fZero": true, "fNegZero": true,
}

func viperSanitizeRaw(s string) string {
	if s == "" {
		return "anon"
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || (out[0] >= '0' && out[0] <= '9') {
		out = "n_" + out
	}
	return out
}

// viperVarIdent turns an Aion local variable or parameter name into a safe Viper identifier
// that can never collide with Viper keywords or top-level function/ADT/field namespaces.
func viperVarIdent(name string) string {
	if name == "_" {
		return "__discard"
	}
	s := viperSanitizeRaw(name)
	if viperReserved[s] ||
		strings.HasPrefix(s, "fn_") ||
		strings.HasPrefix(s, "T_") ||
		strings.HasPrefix(s, "H_") ||
		strings.HasPrefix(s, "RefInv_") ||
		strings.HasPrefix(s, "Cap") ||
		strings.HasPrefix(s, "Aion") ||
		strings.HasPrefix(s, "__") ||
		strings.HasPrefix(s, "inI") ||
		strings.HasPrefix(s, "inU") ||
		strings.HasPrefix(s, "wrapI") ||
		strings.HasPrefix(s, "wrapU") {
		return "v_" + s
	}
	return s
}

func viperFnIdent(name string) string {
	return "fn_" + viperSanitizeRaw(name)
}

func viperTypeIdent(name string) string {
	return "T_" + viperSanitizeRaw(name)
}

func viperADTCtor(structName string) string {
	return "T_" + viperSanitizeRaw(structName) + "_mk"
}

// structEq compares two structs: field by field when one is a float, for which `==` is fEq.
func (g *vipergen) structEq(l, r, name string) string {
	if !g.hasFloat(name) {
		return fmt.Sprintf("((%s) == (%s))", l, r)
	}
	g.needFloat = true
	var same []string
	for _, f := range g.structs[name].Fields {
		at := viperADTField(name, f.Name)
		fl, fr := fmt.Sprintf("(%s).%s", l, at), fmt.Sprintf("(%s).%s", r, at)
		switch {
		case isViperFloatType(f.Type.Name):
			same = append(same, fmt.Sprintf("fEq(%s, %s)", fl, fr))
		case g.structs[f.Type.Name] != nil:
			same = append(same, g.structEq(fl, fr, f.Type.Name))
		default:
			same = append(same, fmt.Sprintf("(%s == %s)", fl, fr))
		}
	}
	return "(" + strings.Join(same, " && ") + ")"
}

func (g *vipergen) hasFloat(name string) bool {
	return slices.ContainsFunc(g.structs[name].Fields, func(f StructField) bool {
		return isViperFloatType(f.Type.Name) || g.structs[f.Type.Name] != nil && g.hasFloat(f.Type.Name)
	})
}

func viperADTField(structName, fieldName string) string {
	return "T_" + viperSanitizeRaw(structName) + "_f_" + viperSanitizeRaw(fieldName)
}

func viperEnumCtor(enumName, variant string) string {
	return "T_" + viperSanitizeRaw(enumName) + "_" + viperSanitizeRaw(variant)
}

func viperEnumPayload(enumName, variant string) string {
	return "T_" + viperSanitizeRaw(enumName) + "_" + viperSanitizeRaw(variant) + "_0"
}

func viperHeapField(structName, fieldName string) string {
	return "H_" + viperSanitizeRaw(structName) + "_" + viperSanitizeRaw(fieldName)
}

func viperRefInvName(structName string) string {
	return "RefInv_" + viperSanitizeRaw(structName)
}

func viperStructInvFn(structName string) string {
	return "__aion_inv_" + viperSanitizeRaw(structName)
}

func viperIfaceType(ifaceName string) string {
	return "AionIface_" + viperSanitizeRaw(ifaceName)
}

func viperTypeTag(vtype string) string {
	return viperSanitizeRaw(vtype)
}

func isViperIntType(aionTy string) bool {
	switch aionTy {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		return true
	}
	return false
}

func isViperSignedInt(aionTy string) bool {
	switch aionTy {
	case "i8", "i16", "i32", "i64":
		return true
	}
	return false
}

// viperFloatLitTy marks an untyped float literal: it adapts to f32 or f64 like in the C backend.
const viperFloatLitTy = "flit"

func isViperFloatType(aionTy string) bool {
	return aionTy == "f32" || aionTy == "f64" || aionTy == viperFloatLitTy
}

// viperUnifyFloat gives the type a mixed float operation is computed in (same rule as codegen_c.go `unify`).
func viperUnifyFloat(a, b string) string {
	switch {
	case a == "f64" || b == "f64":
		return "f64"
	case a == "f32" || b == "f32":
		return "f32"
	case a == viperFloatLitTy && b == viperFloatLitTy:
		return viperFloatLitTy
	}
	return "f32"
}

// viperToFloat converts a value of type src to float type dst, rounding whenever dst is f32.
func viperToFloat(v, src, dst string) string {
	if !isViperFloatType(src) {
		if dst == "f32" {
			return fmt.Sprintf("fFromInt32(%s)", v)
		}
		return fmt.Sprintf("fFromInt(%s)", v)
	}
	if dst == "f32" && src != "f32" && v != "fZero()" && v != "fNegZero()" {
		if src == viperFloatLitTy {
			return fmt.Sprintf("fLitRound32(%s)", v)
		}
		return fmt.Sprintf("fRound32(%s)", v)
	}
	return v
}

// viperFloatBinary lowers a float operation; every f32 result is rounded, so f32 and f64 never mix.
func viperFloatBinary(op, l, lty, r, rty string) (string, string, bool) {
	return viperFloatBinaryMode(op, l, lty, r, rty, false)
}

func viperFloatBinaryMode(op, l, lty, r, rty string, keepLit bool) (string, string, bool) {
	ty := viperUnifyFloat(lty, rty)
	if keepLit && (op == "+" || op == "-" || op == "*" || op == "/") {
		ty = viperFloatLitTy
	}
	fn := map[string]string{"+": "fAdd", "-": "fSub", "*": "fMul", "/": "fDiv"}[op]
	lf, rf := isViperFloatType(lty), isViperFloatType(rty)
	switch {
	case fn != "" || lf == rf:
		l, r = viperToFloat(l, lty, ty), viperToFloat(r, rty, ty)
	case lf: // a comparison keeps the exact integer
		r = fmt.Sprintf("fExact(%s)", r)
	default:
		l = fmt.Sprintf("fExact(%s)", l)
	}
	switch op {
	case "+", "-", "*", "/":
		res := fmt.Sprintf("%s(%s, %s)", fn, l, r)
		if ty == "f32" {
			res = fmt.Sprintf("fRound32(%s)", res)
		}
		return res, ty, true
	case "==":
		return fmt.Sprintf("fEq(%s, %s)", l, r), "bool", true
	case "!=":
		return fmt.Sprintf("(!fEq(%s, %s))", l, r), "bool", true
	case "<":
		return fmt.Sprintf("fLt(%s, %s)", l, r), "bool", true
	case "<=":
		return fmt.Sprintf("fLe(%s, %s)", l, r), "bool", true
	case ">":
		return fmt.Sprintf("fLt(%s, %s)", r, l), "bool", true
	case ">=":
		return fmt.Sprintf("fLe(%s, %s)", r, l), "bool", true
	}
	return "", "", false
}

func viperIntWidthPred(aionTy string) string {
	switch aionTy {
	case "i8":
		return "inI8"
	case "i16":
		return "inI16"
	case "i32":
		return "inI32"
	case "i64":
		return "inI64"
	case "u8":
		return "inU8"
	case "u16":
		return "inU16"
	case "u32":
		return "inU32"
	case "u64":
		return "inU64"
	}
	return ""
}

func viperIntWrapFn(aionTy string) string {
	switch aionTy {
	case "i8":
		return "wrapI8"
	case "i16":
		return "wrapI16"
	case "i32":
		return "wrapI32"
	case "i64":
		return "wrapI64"
	case "u8":
		return "wrapU8"
	case "u16":
		return "wrapU16"
	case "u32":
		return "wrapU32"
	case "u64":
		return "wrapU64"
	}
	return "wrapI64"
}

func viperIntMinLit(aionTy string) string {
	switch aionTy {
	case "i8":
		return "-128"
	case "i16":
		return "-32768"
	case "i32":
		return "-2147483648"
	case "i64":
		return "-9223372036854775808"
	case "u8", "u16", "u32", "u64":
		return "0"
	}
	return "-9223372036854775808"
}

func viperIntBitWidth(aionTy string) int {
	switch aionTy {
	case "i8", "u8":
		return 8
	case "i16", "u16":
		return 16
	case "i32", "u32":
		return 32
	case "i64", "u64":
		return 64
	}
	return 64
}

func viperIsWideningIntCast(src, dst string) bool {
	if !isViperIntType(src) || !isViperIntType(dst) {
		return false
	}
	if src == dst {
		return true
	}
	ss := isViperSignedInt(src)
	ds := isViperSignedInt(dst)
	sw := viperIntBitWidth(src)
	dw := viperIntBitWidth(dst)
	if ss == ds {
		return dw >= sw
	}
	// Unsigned -> strictly wider signed always fits.
	if !ss && ds {
		return dw > sw
	}
	return false
}

// parseElemKeyToTypeRef parses an internal Aion DType key (e.g. "u8", "Ref:Node", "Slice:i64", "Map:str:i64")
// back into a structured TypeRef.
func parseElemKeyToTypeRef(key string) TypeRef {
	key = strings.TrimSpace(key)
	if key == "" {
		return TypeRef{Name: "i64"}
	}
	if strings.HasPrefix(key, "Ref:") {
		inner := parseElemKeyToTypeRef(strings.TrimPrefix(key, "Ref:"))
		return TypeRef{Name: "Ref", DType: strings.TrimPrefix(key, "Ref:"), Inner: []*TypeRef{&inner}}
	}
	if strings.HasPrefix(key, "Slice:") {
		inner := parseElemKeyToTypeRef(strings.TrimPrefix(key, "Slice:"))
		return TypeRef{Name: "Slice", DType: strings.TrimPrefix(key, "Slice:"), Inner: []*TypeRef{&inner}}
	}
	if strings.HasPrefix(key, "Map:") {
		rest := strings.TrimPrefix(key, "Map:")
		k, v := splitMapKeyVal(rest)
		kt := parseElemKeyToTypeRef(k)
		vt := parseElemKeyToTypeRef(v)
		return TypeRef{Name: "Map", DType: rest, Inner: []*TypeRef{&kt, &vt}}
	}
	if strings.HasPrefix(key, "Chan:") {
		rest := strings.TrimPrefix(key, "Chan:")
		inner := parseElemKeyToTypeRef(rest)
		return TypeRef{Name: "Chan", DType: rest, Inner: []*TypeRef{&inner}}
	}
	if strings.HasPrefix(key, "Mutex:") {
		rest := strings.TrimPrefix(key, "Mutex:")
		inner := parseElemKeyToTypeRef(rest)
		return TypeRef{Name: "Mutex", DType: rest, Inner: []*TypeRef{&inner}}
	}
	return TypeRef{Name: key}
}

func splitMapKeyVal(dtype string) (string, string) {
	if dtype == "" {
		return "str", "i64"
	}
	// Handle nested Map/Slice/Ref in value part: key is always a comparable primitive/struct/str.
	idx := strings.IndexByte(dtype, ':')
	if idx < 0 {
		return "str", "i64"
	}
	return dtype[:idx], dtype[idx+1:]
}

func (g *vipergen) sliceElemTypeRef(t TypeRef) TypeRef {
	if len(t.Inner) >= 1 && t.Inner[0] != nil {
		return *t.Inner[0]
	}
	return parseElemKeyToTypeRef(t.DType)
}

func (g *vipergen) mapKeyValTypeRefs(t TypeRef) (TypeRef, TypeRef) {
	if len(t.Inner) >= 2 && t.Inner[0] != nil && t.Inner[1] != nil {
		return *t.Inner[0], *t.Inner[1]
	}
	ks, vs := splitMapKeyVal(t.DType)
	return parseElemKeyToTypeRef(ks), parseElemKeyToTypeRef(vs)
}

func (g *vipergen) viperType(t TypeRef) string {
	switch t.Name {
	case "", "void":
		return ""
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		return "Int"
	case "bool":
		return "Bool"
	case "f32", "f64", viperFloatLitTy:
		g.needFloat = true
		return "Flt"
	case "str":
		g.needStr = true
		return "Seq[Int]"
	case "Ref":
		return "Ref"
	case "nil":
		return "Ref"
	case "Slice":
		et := g.sliceElemTypeRef(t)
		return "Seq[" + g.viperType(et) + "]"
	case "Map":
		kt, vt := g.mapKeyValTypeRefs(t)
		return "Map[" + g.viperType(kt) + ", " + g.viperType(vt) + "]"
	case "Chan":
		g.needDomains["AionChan"] = true
		return "AionChan"
	case "Mutex":
		g.needDomains["AionMutex"] = true
		return "AionMutex"
	case "Func":
		g.needDomains["AionFunc"] = true
		return "AionFunc"
	}
	if isCapType(t.Name) {
		dom := "Cap" + t.Name
		g.needDomains[dom] = true
		return dom
	}
	if _, isIface := g.ifaces[t.Name]; isIface {
		dom := viperIfaceType(t.Name)
		g.needDomains[dom] = true
		return dom
	}
	if _, isStruct := g.structs[t.Name]; isStruct {
		g.keepStructs[t.Name] = true
		return viperTypeIdent(t.Name)
	}
	if _, isEnum := g.enums[t.Name]; isEnum {
		g.keepEnums[t.Name] = true
		return viperTypeIdent(t.Name)
	}
	// Fallback opaque type domain for any external/unlisted named type.
	dom := "AionOpaque_" + viperSanitizeRaw(t.Name)
	g.needDomains[dom] = true
	return dom
}

func (g *vipergen) viperDefaultVal(t TypeRef) string {
	return g.viperDefaultValSeen(t, map[string]bool{})
}

func (g *vipergen) viperDefaultValSeen(t TypeRef, seen map[string]bool) string {
	switch t.Name {
	case "", "void":
		return "0"
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		return "0"
	case "bool":
		return "false"
	case "f32", "f64", viperFloatLitTy:
		g.needFloat = true
		return "fZero()"
	case "str":
		g.needStr = true
		return "Seq[Int]()"
	case "Ref", "nil":
		return "null"
	case "Slice":
		et := g.sliceElemTypeRef(t)
		return "Seq[" + g.viperType(et) + "]()"
	case "Map":
		kt, vt := g.mapKeyValTypeRefs(t)
		return "Map[" + g.viperType(kt) + ", " + g.viperType(vt) + "]()"
	}
	if sd, ok := g.structs[t.Name]; ok && !seen["S:"+t.Name] {
		g.keepStructs[t.Name] = true
		seen["S:"+t.Name] = true
		defer delete(seen, "S:"+t.Name)
		args := make([]string, 0, len(sd.Fields))
		for _, fld := range sd.Fields {
			args = append(args, g.viperDefaultValSeen(fld.Type, seen))
		}
		return fmt.Sprintf("%s(%s)", viperADTCtor(sd.Name), strings.Join(args, ", "))
	}
	if ed, ok := g.enums[t.Name]; ok && len(ed.Variants) > 0 && !seen["E:"+t.Name] {
		g.keepEnums[t.Name] = true
		seen["E:"+t.Name] = true
		defer delete(seen, "E:"+t.Name)
		v0 := ed.Variants[0]
		if v0.HasType {
			return fmt.Sprintf("%s(%s)", viperEnumCtor(ed.Name, v0.Name), g.viperDefaultValSeen(v0.Type, seen))
		}
		return fmt.Sprintf("%s()", viperEnumCtor(ed.Name, v0.Name))
	}
	vt := g.viperType(t)
	g.needDefaultFns[vt] = true
	return fmt.Sprintf("__aion_default_%s()", viperTypeTag(vt))
}

func (g *vipergen) ensureMakeSeqHelper(elemType TypeRef) string {
	vElem := g.viperType(elemType)
	tag := viperTypeTag(vElem)
	if _, ok := g.needMakeSeq[tag]; !ok {
		g.needMakeSeq[tag] = makeSeqSpec{
			vElem:      vElem,
			defaultVal: g.viperDefaultVal(elemType),
		}
	}
	return "__aion_make_seq_" + tag
}

// ensureSeqSetHelper emits a direct 3-axiom functional sequence update helper
// (`__aion_seq_set_<T>`) instead of Viper's built-in `s[i := v]` syntax, which
// Silicon desugars through `Seq_take`/`Seq_drop`/`Seq_append` axioms that explode
// in Z3 E-matching (depth > 80 / OOM on Linux Z3 4.8–5.5) under sequential updates.
func (g *vipergen) ensureSeqSetHelper(sliceTy TypeRef) string {
	vt := g.viperType(sliceTy)
	vElem := "Int"
	if strings.HasPrefix(vt, "Seq[") && strings.HasSuffix(vt, "]") {
		vElem = vt[4 : len(vt)-1]
	}
	tag := viperTypeTag(vElem)
	if _, ok := g.needSeqSet[tag]; !ok {
		g.needSeqSet[tag] = vElem
	}
	return "__aion_seq_set_" + tag
}

func (g *vipergen) ensureMapDelHelper(kTy, vTy TypeRef) string {
	vk := g.viperType(kTy)
	vv := g.viperType(vTy)
	tag := viperTypeTag(vk) + "_" + viperTypeTag(vv)
	if _, ok := g.needMapDel[tag]; !ok {
		g.needMapDel[tag] = mapHelperSpec{vKey: vk, vVal: vv, keyAion: kTy.Name}
	}
	return "__aion_map_del_" + tag
}

func (g *vipergen) ensureMapKeysHelper(kTy, vTy TypeRef) string {
	vk := g.viperType(kTy)
	vv := g.viperType(vTy)
	if vk == "Seq[Int]" {
		g.needStr = true
	}
	tag := viperTypeTag(vk) + "_" + viperTypeTag(vv)
	if _, ok := g.needMapKeys[tag]; !ok {
		g.needMapKeys[tag] = mapHelperSpec{vKey: vk, vVal: vv, keyAion: kTy.Name}
	}
	return "__aion_map_keys_" + tag
}

// emitViperPrelude writes all standard Aion semantic predicates, domains, and
// on-demand helper functions required by the lowered Viper program.
func (g *vipergen) emitViperPrelude(buf *bytes.Buffer) {
	buf.WriteString("// Generated by aionc emit-vpr (Native Aion -> Viper IVL Frontend)\n")
	buf.WriteString("// Memory model: MVS + CoW value semantics (Seq/Map/ADT), Viper Ref heap strictly for Ref[T].\n")
	buf.WriteString("// Not modelled: a verified method may still stop with \"" + strings.Join(viperLeavesOut, "\", \"") + "\".\n\n")
	if g.needDecreases {
		buf.WriteString("import <decreases/int.vpr>\n")
		if len(g.refStructs) > 0 {
			buf.WriteString("import <decreases/predicate_instance.vpr>\n")
		}
		buf.WriteString("\n")
	}

	// 1. Exact fixed-width integer bounds & wrapping functions (SPEC.md §3.1 - §3.2)
	decClause := ""
	if g.needDecreases {
		decClause = " decreases"
	}
	buf.WriteString("// === Fixed-Width Integer Bounds & Wrapping Arithmetic (SPEC.md §3) ===\n")
	fmt.Fprintf(buf, "function inI8(a: Int): Bool%s { -128 <= a && a <= 127 }\n", decClause)
	fmt.Fprintf(buf, "function inI16(a: Int): Bool%s { -32768 <= a && a <= 32767 }\n", decClause)
	fmt.Fprintf(buf, "function inI32(a: Int): Bool%s { -2147483648 <= a && a <= 2147483647 }\n", decClause)
	fmt.Fprintf(buf, "function inI64(a: Int): Bool%s { -9223372036854775808 <= a && a <= 9223372036854775807 }\n", decClause)
	fmt.Fprintf(buf, "function inU8(a: Int): Bool%s { 0 <= a && a <= 255 }\n", decClause)
	fmt.Fprintf(buf, "function inU16(a: Int): Bool%s { 0 <= a && a <= 65535 }\n", decClause)
	fmt.Fprintf(buf, "function inU32(a: Int): Bool%s { 0 <= a && a <= 4294967295 }\n", decClause)
	fmt.Fprintf(buf, "function inU64(a: Int): Bool%s { 0 <= a && a <= 18446744073709551615 }\n\n", decClause)

	if g.needWrap {
		fmt.Fprintf(buf, "function wrapI8(a: Int): Int%s ensures inI8(result) { inI8(a) ? a : ((a + 128) %% 256) - 128 }\n", decClause)
		fmt.Fprintf(buf, "function wrapI16(a: Int): Int%s ensures inI16(result) { inI16(a) ? a : ((a + 32768) %% 65536) - 32768 }\n", decClause)
		fmt.Fprintf(buf, "function wrapI32(a: Int): Int%s ensures inI32(result) { inI32(a) ? a : ((a + 2147483648) %% 4294967296) - 2147483648 }\n", decClause)
		fmt.Fprintf(buf, "function wrapI64(a: Int): Int%s ensures inI64(result) { inI64(a) ? a : ((a + 9223372036854775808) %% 18446744073709551616) - 9223372036854775808 }\n", decClause)
		fmt.Fprintf(buf, "function wrapU8(a: Int): Int%s ensures inU8(result) { inU8(a) ? a : a %% 256 }\n", decClause)
		fmt.Fprintf(buf, "function wrapU16(a: Int): Int%s ensures inU16(result) { inU16(a) ? a : a %% 65536 }\n", decClause)
		fmt.Fprintf(buf, "function wrapU32(a: Int): Int%s ensures inU32(result) { inU32(a) ? a : a %% 4294967296 }\n", decClause)
		fmt.Fprintf(buf, "function wrapU64(a: Int): Int%s ensures inU64(result) { inU64(a) ? a : a %% 18446744073709551616 }\n\n", decClause)
	}

	if g.needDiv {
		buf.WriteString("// Truncated-toward-zero integer division and remainder matching C11/Aion SPEC.md §3.1\n")
		buf.WriteString("// Complete, categorical sign-guarded single-product axioms avoid Z3's slow Euclidean `div` term explosion.\n")
		buf.WriteString("domain AionArith {\n")
		buf.WriteString("  function __aion_div(a: Int, b: Int): Int\n")
		buf.WriteString("  axiom aionDiv_pp {\n")
		buf.WriteString("    forall a: Int, b: Int :: { __aion_div(a, b) }\n")
		buf.WriteString("      a >= 0 && b > 0 ==> __aion_div(a, b) >= 0 && __aion_div(a, b) * b <= a && a - __aion_div(a, b) * b < b\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom aionDiv_pn {\n")
		buf.WriteString("    forall a: Int, b: Int :: { __aion_div(a, b) }\n")
		buf.WriteString("      a >= 0 && b < 0 ==> __aion_div(a, b) <= 0 && __aion_div(a, b) * b <= a && a - __aion_div(a, b) * b < -b\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom aionDiv_np {\n")
		buf.WriteString("    forall a: Int, b: Int :: { __aion_div(a, b) }\n")
		buf.WriteString("      a < 0 && b > 0 ==> __aion_div(a, b) <= 0 && a <= __aion_div(a, b) * b && __aion_div(a, b) * b - a < b\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom aionDiv_nn {\n")
		buf.WriteString("    forall a: Int, b: Int :: { __aion_div(a, b) }\n")
		buf.WriteString("      a < 0 && b < 0 ==> __aion_div(a, b) >= 0 && a <= __aion_div(a, b) * b && __aion_div(a, b) * b - a < -b\n")
		buf.WriteString("  }\n")
		buf.WriteString("}\n")
		buf.WriteString("function aionDiv(a: Int, b: Int): Int\n")
		buf.WriteString("  requires b != 0\n")
		if g.needDecreases {
			buf.WriteString("  decreases\n")
		}
		buf.WriteString("{\n")
		buf.WriteString("  __aion_div(a, b)\n")
		buf.WriteString("}\n")
		buf.WriteString("function aionRem(a: Int, b: Int): Int\n")
		buf.WriteString("  requires b != 0\n")
		if g.needDecreases {
			buf.WriteString("  decreases\n")
		}
		buf.WriteString("{\n")
		buf.WriteString("  a - __aion_div(a, b) * b\n")
		buf.WriteString("}\n\n")
	}

	if g.needBitwise {
		buf.WriteString("// Bitwise and checked-shift domain (SPEC.md §3.3)\n")
		buf.WriteString("domain AionBitwise {\n")
		buf.WriteString("  function aionBitAnd(a: Int, b: Int): Int\n")
		buf.WriteString("  function aionBitOr(a: Int, b: Int): Int\n")
		buf.WriteString("  function aionBitXor(a: Int, b: Int): Int\n")
		buf.WriteString("  function aionShl(a: Int, b: Int): Int\n")
		buf.WriteString("  function aionShr(a: Int, b: Int): Int\n")
		buf.WriteString("  axiom bitAndMaskNonNeg {\n")
		buf.WriteString("    forall a: Int, m: Int :: { aionBitAnd(a, m) }\n")
		buf.WriteString("      m >= 0 ==> 0 <= aionBitAnd(a, m) && aionBitAnd(a, m) <= m\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom bitAndLeftNonNeg {\n")
		buf.WriteString("    forall a: Int, b: Int :: { aionBitAnd(a, b) }\n")
		buf.WriteString("      a >= 0 ==> 0 <= aionBitAnd(a, b) && aionBitAnd(a, b) <= a\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom bitAndWidths {\n")
		buf.WriteString("    forall a: Int, b: Int :: { aionBitAnd(a, b) }\n")
		buf.WriteString("      (inI8(a) && inI8(b) ==> inI8(aionBitAnd(a, b))) &&\n")
		buf.WriteString("      (inI16(a) && inI16(b) ==> inI16(aionBitAnd(a, b))) &&\n")
		buf.WriteString("      (inI32(a) && inI32(b) ==> inI32(aionBitAnd(a, b))) &&\n")
		buf.WriteString("      (inI64(a) && inI64(b) ==> inI64(aionBitAnd(a, b)))\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom bitOrNonNeg {\n")
		buf.WriteString("    forall a: Int, b: Int :: { aionBitOr(a, b) }\n")
		buf.WriteString("      a >= 0 && b >= 0 ==> aionBitOr(a, b) >= 0\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom bitOrWidths {\n")
		buf.WriteString("    forall a: Int, b: Int :: { aionBitOr(a, b) }\n")
		buf.WriteString("      (inU8(a) && inU8(b) ==> inU8(aionBitOr(a, b))) &&\n")
		buf.WriteString("      (inU16(a) && inU16(b) ==> inU16(aionBitOr(a, b))) &&\n")
		buf.WriteString("      (inU32(a) && inU32(b) ==> inU32(aionBitOr(a, b))) &&\n")
		buf.WriteString("      (inU64(a) && inU64(b) ==> inU64(aionBitOr(a, b))) &&\n")
		buf.WriteString("      (inI8(a) && inI8(b) ==> inI8(aionBitOr(a, b))) &&\n")
		buf.WriteString("      (inI16(a) && inI16(b) ==> inI16(aionBitOr(a, b))) &&\n")
		buf.WriteString("      (inI32(a) && inI32(b) ==> inI32(aionBitOr(a, b))) &&\n")
		buf.WriteString("      (inI64(a) && inI64(b) ==> inI64(aionBitOr(a, b)))\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom bitXorNonNeg {\n")
		buf.WriteString("    forall a: Int, b: Int :: { aionBitXor(a, b) }\n")
		buf.WriteString("      a >= 0 && b >= 0 ==> aionBitXor(a, b) >= 0\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom bitXorWidths {\n")
		buf.WriteString("    forall a: Int, b: Int :: { aionBitXor(a, b) }\n")
		buf.WriteString("      (inU8(a) && inU8(b) ==> inU8(aionBitXor(a, b))) &&\n")
		buf.WriteString("      (inU16(a) && inU16(b) ==> inU16(aionBitXor(a, b))) &&\n")
		buf.WriteString("      (inU32(a) && inU32(b) ==> inU32(aionBitXor(a, b))) &&\n")
		buf.WriteString("      (inU64(a) && inU64(b) ==> inU64(aionBitXor(a, b))) &&\n")
		buf.WriteString("      (inI8(a) && inI8(b) ==> inI8(aionBitXor(a, b))) &&\n")
		buf.WriteString("      (inI16(a) && inI16(b) ==> inI16(aionBitXor(a, b))) &&\n")
		buf.WriteString("      (inI32(a) && inI32(b) ==> inI32(aionBitXor(a, b))) &&\n")
		buf.WriteString("      (inI64(a) && inI64(b) ==> inI64(aionBitXor(a, b)))\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom shlZero {\n")
		buf.WriteString("    forall a: Int :: { aionShl(a, 0) } aionShl(a, 0) == a\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom shrZero {\n")
		buf.WriteString("    forall a: Int :: { aionShr(a, 0) } aionShr(a, 0) == a\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom shrNonNeg {\n")
		buf.WriteString("    forall a: Int, b: Int :: { aionShr(a, b) }\n")
		buf.WriteString("      a >= 0 && 0 <= b && b < 64 ==> 0 <= aionShr(a, b) && aionShr(a, b) <= a\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom shrWidths {\n")
		buf.WriteString("    forall a: Int, b: Int :: { aionShr(a, b) }\n")
		buf.WriteString("      0 <= b && b < 64 ==> (inI8(a) ==> inI8(aionShr(a, b))) && (inI16(a) ==> inI16(aionShr(a, b))) &&\n")
		buf.WriteString("      (inI32(a) ==> inI32(aionShr(a, b))) && (inI64(a) ==> inI64(aionShr(a, b)))\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom shrOne {\n")
		buf.WriteString("    forall a: Int :: { aionShr(a, 1) } a >= 0 ==> aionShr(a, 1) == a / 2\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom shlOne {\n")
		buf.WriteString("    forall a: Int :: { aionShl(a, 1) } a >= 0 && a <= 4611686018427387903 ==> aionShl(a, 1) == a * 2\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom shlOneBound {\n")
		buf.WriteString("    forall b: Int :: { aionShl(1, b) }\n")
		buf.WriteString("      0 <= b && b <= 63 ==> 1 <= aionShl(1, b) && aionShl(1, b) <= 9223372036854775808\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom shlOne63 {\n")
		buf.WriteString("    aionShl(1, 63) == 9223372036854775808\n")
		buf.WriteString("  }\n")
		buf.WriteString("}\n\n")
	}

	if g.needStr {
		buf.WriteString("// === Strings as Immutable UTF-8 Byte Sequences (SPEC.md §2.1) ===\n")
		fmt.Fprintf(buf, "function strEmpty(): Seq[Int]%s { Seq[Int]() }\n", decClause)
		buf.WriteString("domain AionStrOrder {\n")
		buf.WriteString("  function strLt(a: Seq[Int], b: Seq[Int]): Bool\n")
		buf.WriteString("  axiom strLtIrrefl {\n")
		buf.WriteString("    forall a: Seq[Int] :: { strLt(a, a) } !strLt(a, a)\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom strLtAsym {\n")
		buf.WriteString("    forall a: Seq[Int], b: Seq[Int] :: { strLt(a, b) } strLt(a, b) ==> a != b && !strLt(b, a)\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom strLtTrich {\n")
		buf.WriteString("    forall a: Seq[Int], b: Seq[Int] :: { strLt(a, b) } a != b ==> strLt(a, b) || strLt(b, a)\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom strLtTrans {\n")
		buf.WriteString("    forall a: Seq[Int], b: Seq[Int], c: Seq[Int] :: { strLt(a, b), strLt(b, c) }\n")
		buf.WriteString("      strLt(a, b) && strLt(b, c) ==> strLt(a, c)\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom strLtEmptyLeft {\n")
		buf.WriteString("    forall b: Seq[Int] :: { strLt(Seq[Int](), b) } strLt(Seq[Int](), b) <==> |b| > 0\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom strLtEmptyRight {\n")
		buf.WriteString("    forall a: Seq[Int] :: { strLt(a, Seq[Int]()) } !strLt(a, Seq[Int]())\n")
		buf.WriteString("  }\n")
		buf.WriteString("}\n")
		buf.WriteString("domain AionStrCat {\n")
		buf.WriteString("  function strCat(a: Seq[Int], b: Seq[Int]): Seq[Int]\n")
		buf.WriteString("  axiom strCatLen {\n")
		buf.WriteString("    forall a: Seq[Int], b: Seq[Int] :: { |strCat(a, b)| } |strCat(a, b)| == |a| + |b|\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom strCatIndex {\n")
		buf.WriteString("    forall a: Seq[Int], b: Seq[Int], i: Int :: { strCat(a, b)[i] }\n")
		buf.WriteString("      0 <= i && i < |a| + |b| ==> strCat(a, b)[i] == (i < |a| ? a[i] : b[i - |a|])\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom strCatLeftEmpty {\n")
		buf.WriteString("    forall b: Seq[Int] :: { strCat(Seq[Int](), b) } strCat(Seq[Int](), b) == b\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom strCatRightEmpty {\n")
		buf.WriteString("    forall a: Seq[Int] :: { strCat(a, Seq[Int]()) } strCat(a, Seq[Int]()) == a\n")
		buf.WriteString("  }\n")
		buf.WriteString("}\n\n")
	}

	if g.needFloat {
		buf.WriteString("// === IEEE-754 Float Domain (NaN-safe, deterministic softfloat casts, SPEC.md §3.4) ===\n")
		buf.WriteString("domain Flt {\n")
		buf.WriteString("  function fZero(): Flt\n")
		buf.WriteString("  function fNegZero(): Flt\n")
		buf.WriteString("  axiom fltNegZeroEq {\n")
		buf.WriteString("    fEq(fNegZero(), fZero()) && fEq(fZero(), fNegZero())\n")
		buf.WriteString("  }\n")
		buf.WriteString("  function fLit(id: Int): Flt\n")
		buf.WriteString("  function fAdd(a: Flt, b: Flt): Flt\n")
		buf.WriteString("  function fSub(a: Flt, b: Flt): Flt\n")
		buf.WriteString("  function fMul(a: Flt, b: Flt): Flt\n")
		buf.WriteString("  function fDiv(a: Flt, b: Flt): Flt\n")
		buf.WriteString("  function fNeg(a: Flt): Flt\n")
		buf.WriteString("  function fLt(a: Flt, b: Flt): Bool\n")
		buf.WriteString("  function fLe(a: Flt, b: Flt): Bool\n")
		buf.WriteString("  function fEq(a: Flt, b: Flt): Bool\n")
		buf.WriteString("  function fRound32(a: Flt): Flt\n")
		buf.WriteString("  function fLitRound32(a: Flt): Flt\n")
		buf.WriteString("  function fFromInt(i: Int): Flt\n")
		buf.WriteString("  function fFromInt32(i: Int): Flt\n")
		buf.WriteString("  function fExact(i: Int): Flt\n")
		buf.WriteString("  function fToInt(fval: Flt): Int\n")
		buf.WriteString("  function fIsNaN(fval: Flt): Bool\n")
		buf.WriteString("  function fIsInf(fval: Flt): Bool\n")
		buf.WriteString("  function fNaN(): Flt\n")
		buf.WriteString("  function fPosInf(): Flt\n")
		buf.WriteString("  function fNegInf(): Flt\n")
		buf.WriteString("  function f32ToBits(fval: Flt): Int\n")
		buf.WriteString("  function f64ToBits(fval: Flt): Int\n")
		buf.WriteString("  axiom flt32ToBitsBounds {\n")
		buf.WriteString("    forall x: Flt :: { f32ToBits(x) } 0 <= f32ToBits(x) && f32ToBits(x) <= 4294967295\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom flt64ToBitsBounds {\n")
		buf.WriteString("    forall x: Flt :: { f64ToBits(x) } -9223372036854775808 <= f64ToBits(x) && f64ToBits(x) <= 9223372036854775807\n")
		buf.WriteString("  }\n")
		buf.WriteString("  function f32FromBits(b: Int): Flt\n")
		buf.WriteString("  function f64FromBits(b: Int): Flt\n")
		buf.WriteString("  axiom fltFromInt32Exact {\n")
		buf.WriteString("    forall i: Int :: { fFromInt32(i) }\n")
		buf.WriteString("      -16777216 <= i && i <= 16777216 ==> fFromInt32(i) == fFromInt(i)\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom fltExactInt {\n")
		buf.WriteString("    forall i: Int :: { fExact(i) }\n")
		buf.WriteString("      -9007199254740992 <= i && i <= 9007199254740992 ==> fExact(i) == fFromInt(i)\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom fltFromIntRoundTrip {\n")
		buf.WriteString("    forall i: Int :: { fFromInt(i) }\n")
		buf.WriteString("      -9007199254740992 <= i && i <= 9007199254740992 ==> fToInt(fFromInt(i)) == i\n")
		buf.WriteString("  }\n")
		buf.WriteString("  function fToU64Raw(fval: Flt): Int\n")
		buf.WriteString("  axiom fltToU64Bounds {\n")
		buf.WriteString("    forall x: Flt :: { fToU64Raw(x) } 0 <= fToU64Raw(x) && fToU64Raw(x) <= 18446744073709551615\n")
		buf.WriteString("  }\n")
		buf.WriteString("  axiom fltToU64RoundTrip {\n")
		buf.WriteString("    forall i: Int :: { fFromInt(i) }\n")
		buf.WriteString("      (0 <= i && i <= 9007199254740992 ==> fToU64Raw(fFromInt(i)) == i) &&\n")
		buf.WriteString("      (-9007199254740992 <= i && i < 0 ==> fToU64Raw(fFromInt(i)) == 0)\n")
		buf.WriteString("  }\n")
		buf.WriteString("}\n\n")
		buf.WriteString("function fToI8(x: Flt): Int ensures inI8(result) { inI8(fToInt(x)) ? fToInt(x) : 0 }\n")
		buf.WriteString("function fToI16(x: Flt): Int ensures inI16(result) { inI16(fToInt(x)) ? fToInt(x) : 0 }\n")
		buf.WriteString("function fToI32(x: Flt): Int ensures inI32(result) { inI32(fToInt(x)) ? fToInt(x) : 0 }\n")
		buf.WriteString("function fToI64(x: Flt): Int ensures inI64(result) { inI64(fToInt(x)) ? fToInt(x) : 0 }\n")
		buf.WriteString("function fToU8(x: Flt): Int ensures inU8(result) { inU8(fToInt(x)) ? fToInt(x) : 0 }\n")
		buf.WriteString("function fToU16(x: Flt): Int ensures inU16(result) { inU16(fToInt(x)) ? fToInt(x) : 0 }\n")
		buf.WriteString("function fToU32(x: Flt): Int ensures inU32(result) { inU32(fToInt(x)) ? fToInt(x) : 0 }\n")
		buf.WriteString("function fToU64(x: Flt): Int ensures inU64(result) { fToU64Raw(x) }\n\n")
	}

	if g.needCap {
		buf.WriteString("// === Slice Capacity (cap(xs) >= len(xs), distinct per call site so equal lengths never imply equal caps) ===\n")
		buf.WriteString("function aionCap(id: Int, n: Int): Int\n")
		buf.WriteString("  requires n >= 0\n")
		buf.WriteString("  ensures result >= n && inI64(result)\n\n")
	}

	if g.needOpaqueSpec {
		buf.WriteString("// === Opaque Uninterpreted Spec Predicate (fail-closed fallback for unsupported spec exprs) ===\n")
		buf.WriteString("function __aion_opaque_bool(id: Int): Bool\n\n")
	}

	// Abstract domains for capabilities, interfaces, concurrency handles, closures, tensors.
	domNames := sortedFnNames(g.needDomains)
	for _, dom := range domNames {
		body := "{}"
		if dom == "AionFunc" {
			body = "{ function aionFuncIsNil(f: AionFunc): Bool }"
		}
		fmt.Fprintf(buf, "domain %s %s\n", dom, body)
	}
	if len(domNames) > 0 {
		buf.WriteString("\n")
	}

	// Default value constructors for abstract domains when needed.
	defTypes := sortedFnNames(g.needDefaultFns)
	for _, vt := range defTypes {
		if vt == "AionFunc" {
			buf.WriteString("function __aion_default_AionFunc(): AionFunc ensures aionFuncIsNil(result)\n")
			buf.WriteString("function __aion_some_AionFunc(): AionFunc ensures !aionFuncIsNil(result)\n")
			continue
		}
		fmt.Fprintf(buf, "function __aion_default_%s(): %s\n", viperTypeTag(vt), vt)
	}
	if len(defTypes) > 0 {
		buf.WriteString("\n")
	}

	// On-demand `make([]T, n)` zero-initialized sequence constructors.
	seqTags := make([]string, 0, len(g.needMakeSeq))
	for k := range g.needMakeSeq {
		seqTags = append(seqTags, k)
	}
	sort.Strings(seqTags)
	for _, tag := range seqTags {
		sp := g.needMakeSeq[tag]
		fmt.Fprintf(buf, "function __aion_make_seq_%s(n: Int): Seq[%s]\n", tag, sp.vElem)
		fmt.Fprintf(buf, "  requires n >= 0\n")
		fmt.Fprintf(buf, "  ensures |result| == n\n")
		fmt.Fprintf(buf, "  ensures forall _k: Int :: { result[_k] } 0 <= _k && _k < n ==> result[_k] == %s\n\n", sp.defaultVal)
	}

	// On-demand `map_del` functional map deletion helpers (CoW Map[K,V]).
	delTags := make([]string, 0, len(g.needMapDel))
	for k := range g.needMapDel {
		delTags = append(delTags, k)
	}
	sort.Strings(delTags)
	for _, tag := range delTags {
		sp := g.needMapDel[tag]
		fmt.Fprintf(buf, "function __aion_map_del_%s(m: Map[%s, %s], k: %s): Map[%s, %s]\n", tag, sp.vKey, sp.vVal, sp.vKey, sp.vKey, sp.vVal)
		fmt.Fprintf(buf, "  ensures !(k in domain(result))\n")
		fmt.Fprintf(buf, "  ensures forall _o: %s :: { _o in domain(result) } _o != k ==> (_o in domain(result)) == (_o in domain(m))\n", sp.vKey)
		fmt.Fprintf(buf, "  ensures forall _o: %s :: { result[_o] } _o != k && (_o in domain(m)) ==> result[_o] == m[_o]\n", sp.vKey)
		fmt.Fprintf(buf, "  ensures (k in domain(m)) ==> |result| == |m| - 1\n")
		fmt.Fprintf(buf, "  ensures !(k in domain(m)) ==> |result| == |m|\n\n")
	}

	// On-demand `map_keys` canonical sorted-key helpers (SPEC.md §2.2 deterministic Map order).
	keyTags := make([]string, 0, len(g.needMapKeys))
	for k := range g.needMapKeys {
		keyTags = append(keyTags, k)
	}
	sort.Strings(keyTags)
	for _, tag := range keyTags {
		sp := g.needMapKeys[tag]
		fmt.Fprintf(buf, "function __aion_map_keys_%s(m: Map[%s, %s]): Seq[%s]\n", tag, sp.vKey, sp.vVal, sp.vKey)
		fmt.Fprintf(buf, "  ensures |result| == |m|\n")
		fmt.Fprintf(buf, "  ensures forall _k: %s :: { _k in result } (_k in result) == (_k in domain(m))\n", sp.vKey)
		if sp.vKey == "Int" {
			fmt.Fprintf(buf, "  ensures forall _i: Int, _j: Int :: { result[_i], result[_j] } 0 <= _i && _i < _j && _j < |result| ==> result[_i] < result[_j]\n")
		} else if sp.vKey == "Seq[Int]" {
			g.needStr = true
			fmt.Fprintf(buf, "  ensures forall _i: Int :: { |result[_i]| } 0 <= _i && _i < |result| ==> inI64(|result[_i]|)\n")
			fmt.Fprintf(buf, "  ensures forall _i: Int, _j: Int :: { result[_i][_j] } 0 <= _i && _i < |result| && 0 <= _j && _j < |result[_i]| ==> inU8(result[_i][_j])\n")
			fmt.Fprintf(buf, "  ensures forall _i: Int, _j: Int :: { result[_i], result[_j] } 0 <= _i && _i < _j && _j < |result| ==> strLt(result[_i], result[_j])\n")
		}
		buf.WriteString("\n")
	}
}

func (g *vipergen) emitSeqSetHelpers(buf *bytes.Buffer) {
	if len(g.needSeqSet) == 0 {
		return
	}
	setTags := make([]string, 0, len(g.needSeqSet))
	for k := range g.needSeqSet {
		setTags = append(setTags, k)
	}
	sort.Strings(setTags)
	for _, tag := range setTags {
		vElem := g.needSeqSet[tag]
		fmt.Fprintf(buf, "function __aion_seq_set_%s(s: Seq[%s], idx: Int, val: %s): Seq[%s]\n", tag, vElem, vElem, vElem)
		fmt.Fprintf(buf, "  requires 0 <= idx && idx < |s|\n")
		fmt.Fprintf(buf, "  ensures |result| == |s|\n")
		fmt.Fprintf(buf, "  ensures result[idx] == val\n")
		fmt.Fprintf(buf, "  ensures forall _k: Int :: { result[_k] } 0 <= _k && _k < |s| && _k != idx ==> result[_k] == s[_k]\n\n")
	}
}

func (g *vipergen) typeHasZero(ty TypeRef) bool {
	return typeRefHasZero(g.structs, g.enums, ty, nil)
}
