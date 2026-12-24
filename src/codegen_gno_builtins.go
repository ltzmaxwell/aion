package main

import (
	"bytes"
	"fmt"
	"maps"
	"regexp"
	"strings"
)

// gnoPanicMsg formats a checkKindTable message for Gno panic(...).
func gnoPanicMsg(k CheckKind, args ...any) string {
	msg := strings.ReplaceAll(checkKindMsg(k), "%lld", "%d")
	if len(args) > 0 {
		return sourceNames(fmt.Sprintf(msg, args...))
	}
	msg = strings.ReplaceAll(msg, "%d", "?")
	if i := strings.Index(msg, " at line "); i > 0 {
		return msg[:i]
	}
	if i := strings.Index(msg, " in %s"); i > 0 {
		return msg[:i]
	}
	return msg
}

// gnoBuiltinSrc defines the Aion builtins that Gno has no equivalent for, with the same results
// as the C runtime. A builtin that is neither here nor lowered inline is refused.
var gnoBuiltinSrc = map[string]string{
	"assert": fmt.Sprintf(`func _aion_assert(ok bool) int64 {
	if !ok {
		panic(%q)
	}
	return 0
}
`, gnoPanicMsg(CheckAssert)),
	"assert_msg": `func _aion_assert_msg(ok bool, msg string) int64 {
	if !ok {
		panic(msg)
	}
	return 0
}
`,
	"sha256_hex": `func _aion_sha256_hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
`,
	"str_eq": `func _aion_str_eq(a, b string) int64 {
	if a == b {
		return 1
	}
	return 0
}
`,
	"str_cmp": `func _aion_str_cmp(a, b string) int64 {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
`,
	"str_concat": `func _aion_str_concat(a, b string) string { return a + b }
`,
	"str_find": `func _aion_str_find(s, sub string) int64 {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return int64(i)
		}
	}
	return -1
}
`,
	"str_byte": fmt.Sprintf(`func _aion_str_byte(s string, i int64) int64 {
	if i < 0 || i >= int64(len(s)) {
		panic(%q)
	}
	return int64(s[i])
}
`, gnoPanicMsg(CheckStrBounds)),
	"str_to_bytes": `func _aion_str_to_bytes(s string) []uint8 { return []uint8(s) }
`,
	"bytes_to_str": `func _aion_bytes_to_str(b []uint8) string { return string(b) }
`,
	"i64_to_str": `func _aion_i64_to_str(v int64) string {
	if v == 0 {
		return "0"
	}
	s := ""
	for x := v; x != 0; x /= 10 {
		d := x % 10
		if d < 0 {
			d = -d
		}
		s = string([]byte{byte('0' + d)}) + s
	}
	if v < 0 {
		return "-" + s
	}
	return s
}
`,
	"str_to_i64": `func _aion_str_to_i64(s string) int64 {
	i, neg := 0, false
	for i < len(s) && (s[i] == ' ' || (s[i] >= 9 && s[i] <= 13)) {
		i++
	}
	if i < len(s) && (s[i] == '-' || s[i] == '+') {
		neg = s[i] == '-'
		i++
	}
	v := int64(0)
	for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		d := int64(s[i] - '0')
		if v < (-9223372036854775808+d)/10 {
			v = -9223372036854775808
			if !neg {
				return 9223372036854775807
			}
			return v
		}
		v = v*10 - d
	}
	if neg {
		return v
	}
	if v == -9223372036854775808 {
		return 9223372036854775807
	}
	return -v
}
`,
}

// gnoBuiltinArgTypes gives the parameter types that need a number conversion.
var gnoBuiltinArgTypes = map[string][]string{
	"str_byte": {"", "i64"}, "i64_to_str": {"i64"},
}

var callsMain = regexp.MustCompile(`\bmain\(`)

// missingIn names a built-in of fn that Gno lacks. It tries the function on a copy of g.
func (g *gnogen) missingIn(fn *FnDecl) string {
	if !g.opts.Complete || g.err != nil {
		return ""
	}
	t := *g
	t.needMapHas, t.needBuiltins, t.needHelpers = maps.Clone(g.needMapHas), maps.Clone(g.needBuiltins), maps.Clone(g.needHelpers)
	t.needSliceClone, t.needMapClone, t.needStructClone = maps.Clone(g.needSliceClone), maps.Clone(g.needMapClone), maps.Clone(g.needStructClone)
	t.needMapAt, t.needMapFill = maps.Clone(g.needMapAt), maps.Clone(g.needMapFill)
	t.needSubslice, t.needRules, t.needMapKeys = maps.Clone(g.needSubslice), maps.Clone(g.needRules), maps.Clone(g.needMapKeys)
	t.needDeref, t.needIfaceNonNil = maps.Clone(g.needDeref), maps.Clone(g.needIfaceNonNil)
	t.varMapTypes, t.varTypes = maps.Clone(g.varMapTypes), maps.Clone(g.varTypes)
	t.emitFn(&bytes.Buffer{}, fn)
	return t.missing
}

// builtinCall lowers a builtin through a helper defined in the output. ok is false when ex is not
// a builtin; a builtin that Gno cannot express makes the whole emission fail.
func (g *gnogen) builtinCall(ex *CallExpr) (string, bool) {
	if g.inSpec || g.opts.ForVerify || g.funcs[ex.Callee] != nil {
		return "", false
	}
	args := make([]string, len(ex.Args))
	if ex.Callee == "map_keys" && len(ex.Args) == 1 {
		kTy, vTy := g.mapKeyValTypeRefs(g.exprType(ex.Args[0].Expr))
		tag := g.typeTag(kTy) + "_" + g.typeTag(vTy)
		g.needMapKeys[tag] = [2]TypeRef{kTy, vTy}
		return fmt.Sprintf("_aion_map_keys_%s(%s)", tag, g.expr(ex.Args[0].Expr)), true
	}
	nm := ex.Callee
	if nm == "assert" && len(ex.Args) == 2 {
		nm = "assert_msg"
	}
	if _, ok := gnoBuiltinSrc[nm]; ok {
		g.needBuiltins[nm] = true
		tys := gnoBuiltinArgTypes[ex.Callee]
		for i, a := range ex.Args {
			if i < len(tys) && tys[i] != "" {
				args[i] = g.coerceNumeric(a.Expr, tys[i])
			} else {
				args[i] = g.expr(a.Expr)
			}
		}
		return fmt.Sprintf("_aion_%s(%s)", nm, strings.Join(args, ", ")), true
	}
	if isPureBuiltin(ex.Callee) || g.opts.Complete && isBuiltinName(ex.Callee) {
		if g.missing == "" {
			g.missing = ex.Callee
		}
		g.failf("builtin %q has no Gno equivalent", ex.Callee)
		return "0", true
	}
	return "", false
}

// keyLessExpr tells in Go whether map key a comes before b; structs go field by field.
func (g *gnogen) keyLessExpr(t TypeRef, a, b string) string {
	if g.structs[t.Name] != nil {
		return fmt.Sprintf("_aion_key_less_%s(%s, %s)", g.typeTag(t), a, b)
	}
	if t.Name == "bool" {
		return fmt.Sprintf("!%s && %s", a, b)
	}
	return a + " < " + b
}

// keyLess writes the helpers that keyLessExpr calls for t.
func (g *gnogen) keyLess(buf *bytes.Buffer, t TypeRef, done map[string]bool) {
	sd := g.structs[t.Name]
	if sd == nil || done[t.Name] {
		return
	}
	done[t.Name] = true
	for _, f := range sd.Fields {
		g.keyLess(buf, f.Type, done)
	}
	ty := g.gnoType(t, false)
	fmt.Fprintf(buf, "func _aion_key_less_%s(a, b %s) bool {\n", g.typeTag(t), ty)
	for _, f := range sd.Fields {
		fmt.Fprintf(buf, "\tif a.%s != b.%s {\n\t\treturn %s\n\t}\n", f.Name, f.Name, g.keyLessExpr(f.Type, "a."+f.Name, "b."+f.Name))
	}
	buf.WriteString("\treturn false\n}\n\n")
}

func (g *gnogen) emitBuiltinHelpers(buf *bytes.Buffer) {
	for _, nm := range sortedFnNames(g.needBuiltins) {
		buf.WriteString(gnoBuiltinSrc[nm] + "\n")
	}
	tags := map[string]bool{}
	for tag := range g.needMapKeys {
		tags[tag] = true
	}
	less := map[string]bool{}
	for _, tag := range sortedFnNames(tags) {
		kv := g.needMapKeys[tag]
		g.keyLess(buf, kv[0], less)
		k, v := g.gnoType(kv[0], false), g.gnoType(kv[1], false)
		fmt.Fprintf(buf, `// Keys in increasing order, whatever order the map yields them in.
func _aion_map_keys_%s(m map[%s]%s) []%s {
	out := make([]%s, 0, len(m))
	for k := range m {
		i := len(out)
		out = append(out, k)
		for ; i > 0 && %s; i-- {
			out[i] = out[i-1]
		}
		out[i] = k
	}
	return out
}

`, tag, k, v, k, k, g.keyLessExpr(kv[0], "k", "out[i-1]"))
	}
}
