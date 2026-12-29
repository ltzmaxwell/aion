package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
)

// Track 4B: C ABI library export (`export "C"`, `--buildmode=c-archive` / `c-shared`).
//
// Built strictly from the single-file `static`-runtime C codegen path so every internal
// Aion function and runtime helper has internal linkage (`static`), guaranteeing zero
// linker symbol collisions when a C11 host links multiple independent Aion `.a` archives.

var cABIReservedNames = map[string]bool{
	"main": true, "auto": true, "break": true, "case": true, "char": true, "const": true,
	"continue": true, "default": true, "do": true, "double": true, "else": true, "enum": true,
	"extern": true, "float": true, "for": true, "goto": true, "if": true, "inline": true,
	"int": true, "long": true, "register": true, "restrict": true, "return": true, "short": true,
	"signed": true, "sizeof": true, "static": true, "struct": true, "switch": true, "typedef": true,
	"union": true, "unsigned": true, "void": true, "volatile": true, "while": true,
	"_Bool": true, "_Complex": true, "_Imaginary": true, "_Static_assert": true,
}

func isCABIPrim(name string) bool {
	switch name {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool":
		return true
	}
	return false
}

func cABIPrimCType(name string) string {
	switch name {
	case "i8":
		return "int8_t"
	case "i16":
		return "int16_t"
	case "i32":
		return "int32_t"
	case "i64":
		return "int64_t"
	case "u8":
		return "uint8_t"
	case "u16":
		return "uint16_t"
	case "u32":
		return "uint32_t"
	case "u64":
		return "uint64_t"
	case "f32":
		return "float"
	case "f64":
		return "double"
	case "bool":
		// Passed/stored as uint8_t across C ABI so hostile callers passing >1 are
		// rejected deterministically with ERR_BAD_BOOL rather than triggering C _Bool UB.
		return "uint8_t"
	}
	return ""
}

func cABISliceElemSizeExpr(elem string) string {
	return fmt.Sprintf("sizeof(%s)", cABIPrimCType(elem))
}

// sanitizeCLibPrefix derives a valid C identifier prefix from an output library path
// (e.g. "build/libmath_a.a" -> "math_a").
func sanitizeCLibPrefix(outPath string) string {
	base := filepath.Base(outPath)
	for _, ext := range []string{".dylib", ".so", ".a", ".dll", ".lib", ".c", ".h"} {
		if strings.HasSuffix(base, ext) {
			base = strings.TrimSuffix(base, ext)
			break
		}
	}
	if strings.HasPrefix(base, "lib") && len(base) > 3 {
		next := base[3]
		if (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') || next == '_' {
			base = base[3:]
		}
	}
	var b strings.Builder
	for i := 0; i < len(base); i++ {
		ch := base[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "aion_lib"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "aion_" + out
	}
	return out
}

func cExportsInFile(f *File) []*FnDecl {
	var out []*FnDecl
	for _, fn := range f.Funcs {
		if fn.ExportABI == "C" && !fn.Imported {
			out = append(out, fn)
		}
	}
	return out
}

func hasUnconditionalNopanic(fn *FnDecl) bool {
	for _, ct := range fn.Contracts {
		if ct.Kind == "nopanic" {
			return true
		}
	}
	return false
}

func (c *Checker) errAt(sp Span, code, msg string) *Diagnostic {
	return &Diagnostic{ErrorCode: code, File: c.file, Span: sp, Message: msg}
}

// checkCExports validates every `export "C"` function in f during type checking,
// enforcing fail-closed C ABI type boundaries, executable `requires`/struct `invariant`s,
// and default `nopanic` proof requirements (unless `may_abort` is opted in).
func (c *Checker) checkCExports(f *File) *Diagnostic {
	seenNames := map[string]bool{}
	savedFile := c.file
	defer func() { c.file = savedFile }()
	for _, fn := range f.Funcs {
		if fn.ExportABI == "" || fn.Imported {
			continue
		}
		if fn.File != "" {
			c.file = fn.File
		} else {
			c.file = f.Path
		}
		if fn.ExportABI != "C" {
			return c.errAt(fn.NameSpan, "E215_C_EXPORT_TYPE", fmt.Sprintf("unsupported export ABI %q (only \"C\" is supported)", fn.ExportABI))
		}
		if cABIReservedNames[fn.Name] {
			return c.errAt(fn.NameSpan, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function name %q conflicts with a reserved C identifier", fn.Name))
		}
		if seenNames[fn.Name] {
			return c.errAt(fn.NameSpan, "E215_C_EXPORT_TYPE", fmt.Sprintf("duplicate export \"C\" symbol %q", fn.Name))
		}
		seenNames[fn.Name] = true
		if len(fn.TypeParams) > 0 {
			return c.errAt(fn.NameSpan, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot be generic", fn.Name))
		}
		if fn.Recv != nil {
			return c.errAt(fn.NameSpan, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot be a method", fn.Name))
		}
		if len(fn.RetTypes) > 1 {
			return c.errAt(fn.NameSpan, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot have multiple return values; return a POD struct instead", fn.Name))
		}
		if slices.Contains(fn.RetSecret, true) {
			return c.errAt(fn.NameSpan, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot return a @secret value across the C ABI boundary", fn.Name))
		}
		for _, p := range fn.Params {
			if p.Secret {
				return c.errAt(p.Span, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q parameter %q cannot be @secret across the C ABI boundary", fn.Name, p.Name))
			}
			if p.Ghost {
				return c.errAt(p.Span, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q parameter %q cannot be ghost", fn.Name, p.Name))
			}
			if p.Mode == ModeMut {
				return c.errAt(p.Span, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q parameter %q cannot be `mut` across the v1 C ABI boundary", fn.Name, p.Name))
			}
			if d := c.checkCExportParamType(fn, p.Type, p.Span); d != nil {
				return d
			}
		}
		if fn.RetType.Name != "" {
			if d := c.checkCExportReturnType(fn, fn.RetType, fn.NameSpan); d != nil {
				return d
			}
		}
		for _, ct := range fn.Contracts {
			if ct.Kind == "requires" {
				if isSpecOnlyExpr(ct.Expr) || exprHasGhostRef(ct.Expr, c.funcs, nil) {
					return c.errAt(ct.Span, "E216_C_EXPORT_CONTRACT", fmt.Sprintf("export \"C\" function %q has a non-executable `requires` clause that cannot be checked on C ingress", fn.Name))
				}
			}
		}
		// Require proven `nopanic` by default unless `may_abort` is explicitly requested.
		if !fn.ExportMayAbort && !hasUnconditionalNopanic(fn) {
			fn.Contracts = append(fn.Contracts, Contract{Kind: "nopanic", Span: fn.NameSpan})
		}
	}
	return nil
}

func (c *Checker) checkCExportCommonForbidden(fn *FnDecl, t TypeRef, sp Span, role string) *Diagnostic {
	if isCapType(t.Name) {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot pass capability type %q in %s across the C ABI boundary", fn.Name, t.Name, role))
	}
	switch t.Name {
	case "Ref", "Weak", "Chan", "Mutex", "WaitGroup", "Map", "Func", "Option", "Result":
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot pass type %q in %s across the C ABI boundary", fn.Name, formatTypeRef(t), role))
	}
	if _, isIface := c.ifaces[t.Name]; isIface {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot pass interface type %q in %s across the C ABI boundary", fn.Name, t.Name, role))
	}
	if len(t.TypeArgs) > 0 {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot pass generic type %q in %s across the C ABI boundary", fn.Name, formatTypeRef(t), role))
	}
	return nil
}

func (c *Checker) checkCExportParamType(fn *FnDecl, t TypeRef, sp Span) *Diagnostic {
	if d := c.checkCExportCommonForbidden(fn, t, sp, "parameter"); d != nil {
		return d
	}
	if isCABIPrim(t.Name) || t.Name == "str" {
		return nil
	}
	if t.Name == "Slice" {
		if isCABIPrim(t.DType) {
			return nil
		}
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q only supports primitive read-only slice views ([]i8..[]u64, []f32, []f64, []bool), got %q", fn.Name, formatTypeRef(t)))
	}
	if t.Name == "Array" {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot take raw fixed-size array %q directly; wrap it in a POD struct", fn.Name, formatTypeRef(t)))
	}
	if ed, ok := c.enums[t.Name]; ok {
		return c.checkCExportEnum(fn, ed, sp)
	}
	if sd, ok := c.structs[t.Name]; ok {
		return c.checkCExportPODStruct(fn, sd, sp, map[string]bool{})
	}
	return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q parameter type %q is not permitted across the C ABI boundary", fn.Name, formatTypeRef(t)))
}

func (c *Checker) checkCExportReturnType(fn *FnDecl, t TypeRef, sp Span) *Diagnostic {
	if d := c.checkCExportCommonForbidden(fn, t, sp, "return type"); d != nil {
		return d
	}
	if isCABIPrim(t.Name) || t.Name == "str" {
		return nil
	}
	if t.Name == "Slice" && t.DType == "u8" {
		return nil
	}
	if ed, ok := c.enums[t.Name]; ok {
		return c.checkCExportEnum(fn, ed, sp)
	}
	if sd, ok := c.structs[t.Name]; ok {
		return c.checkCExportPODStruct(fn, sd, sp, map[string]bool{})
	}
	return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q return type %q is not permitted across the C ABI boundary (allowed: void, primitives, fieldless enums, POD structs, str, []u8)", fn.Name, formatTypeRef(t)))
}

func (c *Checker) checkCExportEnum(fn *FnDecl, ed *EnumDecl, sp Span) *Diagnostic {
	if len(ed.TypeParams) > 0 {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot use generic enum %q", fn.Name, ed.Name))
	}
	if len(ed.Variants) == 0 {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot use empty enum %q", fn.Name, ed.Name))
	}
	for _, v := range ed.Variants {
		if v.HasType {
			return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot use tagged enum %q with payload variant %q across the v1 C ABI boundary", fn.Name, ed.Name, v.Name))
		}
	}
	return nil
}

func (c *Checker) checkCExportPODStruct(fn *FnDecl, sd *StructDecl, sp Span, visiting map[string]bool) *Diagnostic {
	if len(sd.TypeParams) > 0 {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot use generic struct %q", fn.Name, sd.Name))
	}
	if visiting[sd.Name] {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot use recursive struct %q", fn.Name, sd.Name))
	}
	visiting[sd.Name] = true
	defer delete(visiting, sd.Name)
	for _, inv := range sd.Invariants {
		if isSpecOnlyExpr(inv.Expr) || exprHasGhostRef(inv.Expr, c.funcs, nil) {
			return c.errAt(inv.Span, "E216_C_EXPORT_CONTRACT", fmt.Sprintf("export \"C\" struct %q has a non-executable `invariant` that cannot be checked on C ingress", sd.Name))
		}
	}
	for _, fld := range sd.Fields {
		if cABIReservedNames[fld.Name] {
			return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" struct %q field %q conflicts with a reserved C identifier", sd.Name, fld.Name))
		}
		if d := c.checkCExportCommonForbidden(fn, fld.Type, sp, fmt.Sprintf("struct %q field %q", sd.Name, fld.Name)); d != nil {
			return d
		}
		if isCABIPrim(fld.Type.Name) {
			continue
		}
		if fld.Type.Name == "Array" {
			elem := ""
			if idx := strings.IndexByte(fld.Type.DType, ':'); idx >= 0 {
				elem = fld.Type.DType[idx+1:]
			}
			if fld.Type.ArrayLen > 0 && isCABIPrim(elem) {
				continue
			}
			return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" struct %q field %q array element type %q must be a primitive", sd.Name, fld.Name, formatTypeRef(fld.Type)))
		}
		if ed, ok := c.enums[fld.Type.Name]; ok {
			if d := c.checkCExportEnum(fn, ed, sp); d != nil {
				return d
			}
			continue
		}
		if subSD, ok := c.structs[fld.Type.Name]; ok {
			if d := c.checkCExportPODStruct(fn, subSD, sp, visiting); d != nil {
				return d
			}
			continue
		}
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" struct %q field %q has non-POD type %q", sd.Name, fld.Name, formatTypeRef(fld.Type)))
	}
	return nil
}

// cExportTypes collects all enums, POD structs (in dependency order), slice view
// element types, and str usage referenced by `export "C"` signatures.
type cExportPlan struct {
	prefix     string
	upperPfx   string
	exports    []*FnDecl
	enums      []*EnumDecl
	structs    []*StructDecl
	sliceElems []string
	usesStr    bool
}

func (g *cgen) buildCExportPlan(f *File, libPrefix string) *cExportPlan {
	p := &cExportPlan{
		prefix:   libPrefix,
		upperPfx: strings.ToUpper(libPrefix),
		exports:  cExportsInFile(f),
	}
	enumSeen := map[string]bool{}
	structSeen := map[string]bool{}
	sliceSeen := map[string]bool{}

	var collectType func(t TypeRef)
	collectType = func(t TypeRef) {
		switch t.Name {
		case "str":
			p.usesStr = true
		case "Slice":
			if isCABIPrim(t.DType) && !sliceSeen[t.DType] {
				sliceSeen[t.DType] = true
				p.sliceElems = append(p.sliceElems, t.DType)
			}
		default:
			if ed, ok := g.enums[t.Name]; ok && !enumSeen[ed.Name] {
				enumSeen[ed.Name] = true
				p.enums = append(p.enums, ed)
			} else if sd, ok := g.structs[t.Name]; ok && !structSeen[sd.Name] {
				structSeen[sd.Name] = true
				for _, fld := range sd.Fields {
					collectType(fld.Type)
				}
				p.structs = append(p.structs, sd)
			}
		}
	}
	for _, fn := range p.exports {
		for _, prm := range fn.Params {
			collectType(prm.Type)
		}
		if fn.RetType.Name != "" {
			if fn.RetType.Name == "str" || (fn.RetType.Name == "Slice" && fn.RetType.DType == "u8") {
				// Return uses <prefix>_Bytes (always declared).
			} else {
				collectType(fn.RetType)
			}
		}
	}
	sort.Strings(p.sliceElems)
	return p
}

func (p *cExportPlan) cParamType(t TypeRef) string {
	if isCABIPrim(t.Name) {
		return cABIPrimCType(t.Name)
	}
	if t.Name == "str" {
		return p.prefix + "_StrView"
	}
	if t.Name == "Slice" {
		return fmt.Sprintf("%s_SliceView_%s", p.prefix, t.DType)
	}
	return fmt.Sprintf("%s_%s", p.prefix, sanitizeCIdent(t.Name))
}

func (p *cExportPlan) cRetType(t TypeRef) string {
	if t.Name == "" {
		return ""
	}
	if isCABIPrim(t.Name) {
		return cABIPrimCType(t.Name)
	}
	if t.Name == "str" || (t.Name == "Slice" && t.DType == "u8") {
		return p.prefix + "_Bytes"
	}
	return fmt.Sprintf("%s_%s", p.prefix, sanitizeCIdent(t.Name))
}

func (p *cExportPlan) cFnSig(fn *FnDecl, apiMacro string) string {
	var params []string
	for _, prm := range fn.Params {
		params = append(params, fmt.Sprintf("%s %s", p.cParamType(prm.Type), cIdent(prm.Name)))
	}
	if rt := p.cRetType(fn.RetType); rt != "" {
		params = append(params, fmt.Sprintf("%s* out_result", rt))
	}
	paramStr := "void"
	if len(params) > 0 {
		paramStr = strings.Join(params, ", ")
	}
	prefix := ""
	if apiMacro != "" {
		prefix = apiMacro + " "
	}
	return fmt.Sprintf("%s%s_Status %s(%s)", prefix, p.prefix, fn.Name, paramStr)
}

func (p *cExportPlan) emitHeader(apiMacro string) string {
	var h bytes.Buffer
	guard := p.upperPfx + "_AION_H"
	fmt.Fprintf(&h, "/* Code generated by aionc (--buildmode=c-archive/c-shared); DO NOT EDIT. */\n")
	fmt.Fprintf(&h, "#ifndef %s\n#define %s\n\n", guard, guard)
	h.WriteString("#include <stdint.h>\n#include <stddef.h>\n#include <stdbool.h>\n\n")
	h.WriteString("#ifdef __cplusplus\nextern \"C\" {\n#endif\n\n")
	if apiMacro != "" {
		fmt.Fprintf(&h, "#ifndef %s\n#define %s\n#endif\n\n", apiMacro, apiMacro)
	}

	fmt.Fprintf(&h, "typedef enum {\n")
	fmt.Fprintf(&h, "    %s_OK = 0,\n", p.prefix)
	fmt.Fprintf(&h, "    %s_ERR_REQUIRES = 1,\n", p.prefix)
	fmt.Fprintf(&h, "    %s_ERR_INVARIANT = 2,\n", p.prefix)
	fmt.Fprintf(&h, "    %s_ERR_NULL_ARG = 3,\n", p.prefix)
	fmt.Fprintf(&h, "    %s_ERR_BAD_ENUM = 4,\n", p.prefix)
	fmt.Fprintf(&h, "    %s_ERR_BAD_BOOL = 5,\n", p.prefix)
	fmt.Fprintf(&h, "    %s_ERR_BAD_LEN = 6,\n", p.prefix)
	fmt.Fprintf(&h, "    %s_ERR_OOM = 7\n", p.prefix)
	fmt.Fprintf(&h, "} %s_Status;\n\n", p.prefix)

	if p.usesStr {
		fmt.Fprintf(&h, "typedef struct {\n    const uint8_t* ptr;\n    int64_t len;\n} %s_StrView;\n\n", p.prefix)
	}
	for _, elem := range p.sliceElems {
		fmt.Fprintf(&h, "typedef struct {\n    const %s* ptr;\n    int64_t len;\n} %s_SliceView_%s;\n\n", cABIPrimCType(elem), p.prefix, elem)
	}
	fmt.Fprintf(&h, "typedef struct {\n    uint8_t* ptr;\n    int64_t len;\n} %s_Bytes;\n\n", p.prefix)

	for _, ed := range p.enums {
		cname := fmt.Sprintf("%s_%s", p.prefix, sanitizeCIdent(ed.Name))
		fmt.Fprintf(&h, "typedef int32_t %s;\n", cname)
		fmt.Fprintf(&h, "enum {\n")
		for i, v := range ed.Variants {
			fmt.Fprintf(&h, "    %s_%s = %d", cname, sanitizeCIdent(v.Name), i)
			if i+1 < len(ed.Variants) {
				h.WriteString(",")
			}
			h.WriteString("\n")
		}
		h.WriteString("};\n\n")
	}

	for _, sd := range p.structs {
		cname := fmt.Sprintf("%s_%s", p.prefix, sanitizeCIdent(sd.Name))
		fmt.Fprintf(&h, "typedef struct %s {\n", cname)
		if len(sd.Fields) == 0 {
			h.WriteString("    uint8_t _empty;\n")
		}
		for _, fld := range sd.Fields {
			if fld.Type.Name == "Array" {
				elem := ""
				if idx := strings.IndexByte(fld.Type.DType, ':'); idx >= 0 {
					elem = fld.Type.DType[idx+1:]
				}
				fmt.Fprintf(&h, "    %s %s[%d];\n", cABIPrimCType(elem), fld.Name, fld.Type.ArrayLen)
			} else if isCABIPrim(fld.Type.Name) {
				fmt.Fprintf(&h, "    %s %s;\n", cABIPrimCType(fld.Type.Name), fld.Name)
			} else {
				fmt.Fprintf(&h, "    %s_%s %s;\n", p.prefix, sanitizeCIdent(fld.Type.Name), fld.Name)
			}
		}
		fmt.Fprintf(&h, "} %s;\n\n", cname)
	}

	apiSp := ""
	if apiMacro != "" {
		apiSp = apiMacro + " "
	}
	fmt.Fprintf(&h, "/* Frees owned byte buffers returned in %s_Bytes by this library only. */\n", p.prefix)
	fmt.Fprintf(&h, "%svoid %s_bytes_free(uint8_t* ptr, int64_t len);\n", apiSp, p.prefix)
	fmt.Fprintf(&h, "/* Stops background runtime helpers (e.g. timers) owned by this library. */\n")
	fmt.Fprintf(&h, "%svoid %s_shutdown(void);\n\n", apiSp, p.prefix)

	for _, fn := range p.exports {
		if fn.ExportMayAbort {
			fmt.Fprintf(&h, "/* may_abort: panics inside Aion body abort the process; ingress checks still return error status. */\n")
		} else {
			fmt.Fprintf(&h, "/* nopanic: proven (caveats: host OOM or host stack overflow may still abort). */\n")
		}
		fmt.Fprintf(&h, "%s;\n", p.cFnSig(fn, apiMacro))
	}

	h.WriteString("\n#ifdef __cplusplus\n}\n#endif\n")
	fmt.Fprintf(&h, "#endif /* %s */\n", guard)
	return h.String()
}

func (g *cgen) emitCExportPreFn(out *bytes.Buffer, fn *FnDecl) {
	savedBuf, savedElisions, savedFn, savedRules, savedTrace := g.buf, g.elisions, g.fn, g.fnRules, g.traceActive
	savedCNames, savedParamVars, savedGhost, savedDefer := g.cnames, g.paramVars, g.alwaysGhost, g.inDefer
	savedSafePre, savedInReq := g.cabiSafePre, g.inRequires

	var body bytes.Buffer
	g.buf, g.elisions, g.fn, g.fnRules, g.traceActive = &body, nil, fn, nil, false
	g.cnames, g.paramVars, g.alwaysGhost, g.inDefer = nil, nil, nil, false
	g.resetOrder(nil, nil)
	g.scopes = []*cscope{{vars: map[string]*cvar{}}}

	var params []string
	for _, p := range fn.Params {
		ty := g.paramValTy(p)
		v := g.declare(p.Name, ty)
		params = append(params, fmt.Sprintf("%s %s", cType(ty), v.c))
	}
	g.paramVars = map[string]*cvar{}
	for n, v := range g.scopes[0].vars {
		g.paramVars[n] = v
	}
	paramSig := "void"
	if len(params) > 0 {
		paramSig = strings.Join(params, ", ")
	}
	fmt.Fprintf(&body, "static int aion_cabi_pre_%s(%s) {\n", mangleIdent(fn.Name), paramSig)
	body.WriteString("    int _cabi_pre_trap = 0;\n")
	g.cabiSafePre = true
	g.inRequires = true
	for _, ct := range fn.Contracts {
		if ct.Kind != "requires" {
			continue
		}
		c, t := g.expr(ct.Expr)
		body.WriteString("    {\n")
		g.flushPre("        ")
		fmt.Fprintf(&body, "        int _ok = (%s) ? 1 : 0;\n", g.val(c, t, t))
		g.flushTemps("        ")
		body.WriteString("        if (_cabi_pre_trap || !_ok) return 0;\n    }\n")
	}
	g.inRequires = false
	g.cabiSafePre = false
	body.WriteString("    (void)_cabi_pre_trap;\n    return 1;\n}\n")

	out.Write(body.Bytes())
	g.scopes = nil
	g.buf, g.elisions, g.fn, g.fnRules, g.traceActive = savedBuf, savedElisions, savedFn, savedRules, savedTrace
	g.cnames, g.paramVars, g.alwaysGhost, g.inDefer = savedCNames, savedParamVars, savedGhost, savedDefer
	g.cabiSafePre, g.inRequires = savedSafePre, savedInReq
}

func (g *cgen) emitCExports(out *bytes.Buffer, f *File, libPrefix string, isShared bool) string {
	plan := g.buildCExportPlan(f, libPrefix)
	apiMacro := plan.upperPfx + "_API"

	headerText := plan.emitHeader("")

	out.WriteString("\n/* === Aion C ABI Export Boundary === */\n")
	fmt.Fprintf(out, "#define %s __attribute__((visibility(\"default\")))\n", apiMacro)
	out.WriteString(plan.emitHeader(apiMacro))
	out.WriteString("\n")

	if isShared {
		out.WriteString(`#if defined(__APPLE__)
#include <dlfcn.h>
static __attribute__((constructor)) void aion_cabi_pin_dylib(void) {
    Dl_info info;
    if (dladdr((const void*)aion_cabi_pin_dylib, &info) && info.dli_fname != NULL) {
        (void)dlopen(info.dli_fname, RTLD_NOW | RTLD_NODELETE);
    }
}
#endif
`)
	}

	// Emit C11 _Static_assert checks on POD struct layouts and field types.
	for _, sd := range plan.structs {
		cPub := fmt.Sprintf("%s_%s", plan.prefix, sanitizeCIdent(sd.Name))
		cInt := fmt.Sprintf("AionStruct_%s", sd.Name)
		fmt.Fprintf(out, "_Static_assert(sizeof(%s) > 0, \"C ABI POD struct %s must have non-zero size\");\n", cPub, cPub)
		fmt.Fprintf(out, "_Static_assert(sizeof(%s) <= %d, \"C ABI POD struct %s exceeds stack limit\");\n", cPub, maxArrayBytes, cPub)
		for _, fld := range sd.Fields {
			fnPub := fld.Name
			fnInt := cIdent(fld.Name)
			fmt.Fprintf(out, "_Static_assert(offsetof(%s, %s) < sizeof(%s), \"invalid offset for %s.%s\");\n", cPub, fnPub, cPub, cPub, fnPub)
			if fld.Type.Name == "Array" {
				elem := ""
				if idx := strings.IndexByte(fld.Type.DType, ':'); idx >= 0 {
					elem = fld.Type.DType[idx+1:]
				}
				fmt.Fprintf(out, "_Static_assert(sizeof(((%s*)0)->%s) == (size_t)%d * sizeof(%s), \"array field size mismatch for %s.%s\");\n",
					cPub, fnPub, fld.Type.ArrayLen, cABIPrimCType(elem), cPub, fnPub)
				fmt.Fprintf(out, "_Static_assert(sizeof(((%s*)0)->%s.data) == (size_t)%d * sizeof(%s), \"internal array size mismatch for %s.%s\");\n",
					cInt, fnInt, fld.Type.ArrayLen, cType(elem), cInt, fnInt)
			} else if isCABIPrim(fld.Type.Name) {
				fmt.Fprintf(out, "_Static_assert(sizeof(((%s*)0)->%s) == sizeof(%s), \"field size mismatch for %s.%s\");\n",
					cPub, fnPub, cABIPrimCType(fld.Type.Name), cPub, fnPub)
			}
		}
	}

	// Emit POD struct ingress converters (validating bools, enums, nested structs, and struct invariants)
	// and egress converters (zeroing all struct padding via memset).
	for _, sd := range plan.structs {
		cPub := fmt.Sprintf("%s_%s", plan.prefix, sanitizeCIdent(sd.Name))
		cInt := fmt.Sprintf("AionStruct_%s", sd.Name)
		fmt.Fprintf(out, "static %s_Status aion_cabi_in_%s(const %s* src, %s* dst) {\n", plan.prefix, sd.Name, cPub, cInt)
		fmt.Fprintf(out, "    memset(dst, 0, sizeof(*dst));\n")
		for _, fld := range sd.Fields {
			fnPub := fld.Name
			fnInt := cIdent(fld.Name)
			if fld.Type.Name == "bool" {
				fmt.Fprintf(out, "    if (src->%s > 1) return %s_ERR_BAD_BOOL;\n", fnPub, plan.prefix)
				fmt.Fprintf(out, "    dst->%s = (src->%s != 0);\n", fnInt, fnPub)
			} else if isCABIPrim(fld.Type.Name) {
				fmt.Fprintf(out, "    dst->%s = src->%s;\n", fnInt, fnPub)
			} else if fld.Type.Name == "Array" {
				elem := ""
				if idx := strings.IndexByte(fld.Type.DType, ':'); idx >= 0 {
					elem = fld.Type.DType[idx+1:]
				}
				fmt.Fprintf(out, "    for (int64_t _i = 0; _i < %d; _i++) {\n", fld.Type.ArrayLen)
				if elem == "bool" {
					fmt.Fprintf(out, "        if (src->%s[_i] > 1) return %s_ERR_BAD_BOOL;\n", fnPub, plan.prefix)
					fmt.Fprintf(out, "        dst->%s.data[_i] = (src->%s[_i] != 0);\n", fnInt, fnPub)
				} else {
					fmt.Fprintf(out, "        dst->%s.data[_i] = src->%s[_i];\n", fnInt, fnPub)
				}
				out.WriteString("    }\n")
			} else if ed, ok := g.enums[fld.Type.Name]; ok {
				fmt.Fprintf(out, "    if (src->%s < 0 || src->%s >= %d) return %s_ERR_BAD_ENUM;\n", fnPub, fnPub, len(ed.Variants), plan.prefix)
				fmt.Fprintf(out, "    dst->%s = (AionEnum_%s){ .tag = src->%s };\n", fnInt, ed.Name, fnPub)
			} else if subSD, ok := g.structs[fld.Type.Name]; ok {
				fmt.Fprintf(out, "    {\n        %s_Status _st = aion_cabi_in_%s(&src->%s, &dst->%s);\n        if (_st != %s_OK) return _st;\n    }\n",
					plan.prefix, subSD.Name, fnPub, fnInt, plan.prefix)
			}
		}
		if g.holdsRule("struct:" + sd.Name) {
			fmt.Fprintf(out, "    if (!%s(dst)) return %s_ERR_INVARIANT;\n", deepRuleFn("struct:"+sd.Name), plan.prefix)
		}
		fmt.Fprintf(out, "    return %s_OK;\n}\n", plan.prefix)

		fmt.Fprintf(out, "static void aion_cabi_out_%s(%s src, %s* dst) {\n", sd.Name, cInt, cPub)
		fmt.Fprintf(out, "    memset(dst, 0, sizeof(*dst));\n")
		for _, fld := range sd.Fields {
			fnPub := fld.Name
			fnInt := cIdent(fld.Name)
			if fld.Type.Name == "bool" {
				fmt.Fprintf(out, "    dst->%s = src.%s ? 1 : 0;\n", fnPub, fnInt)
			} else if isCABIPrim(fld.Type.Name) {
				fmt.Fprintf(out, "    dst->%s = src.%s;\n", fnPub, fnInt)
			} else if fld.Type.Name == "Array" {
				elem := ""
				if idx := strings.IndexByte(fld.Type.DType, ':'); idx >= 0 {
					elem = fld.Type.DType[idx+1:]
				}
				fmt.Fprintf(out, "    for (int64_t _i = 0; _i < %d; _i++) {\n", fld.Type.ArrayLen)
				if elem == "bool" {
					fmt.Fprintf(out, "        dst->%s[_i] = src.%s.data[_i] ? 1 : 0;\n", fnPub, fnInt)
				} else {
					fmt.Fprintf(out, "        dst->%s[_i] = src.%s.data[_i];\n", fnPub, fnInt)
				}
				out.WriteString("    }\n")
			} else if _, ok := g.enums[fld.Type.Name]; ok {
				fmt.Fprintf(out, "    dst->%s = src.%s.tag;\n", fnPub, fnInt)
			} else if subSD, ok := g.structs[fld.Type.Name]; ok {
				fmt.Fprintf(out, "    aion_cabi_out_%s(src.%s, &dst->%s);\n", subSD.Name, fnInt, fnPub)
			}
		}
		out.WriteString("}\n")
	}

	// Emit library-prefixed allocator free and runtime shutdown helpers.
	fmt.Fprintf(out, "%s void %s_bytes_free(uint8_t* ptr, int64_t len) {\n    (void)len;\n    if (ptr != NULL) free(ptr);\n}\n", apiMacro, plan.prefix)
	fmt.Fprintf(out, "%s void %s_shutdown(void) {\n    aion_timer_shutdown();\n}\n\n", apiMacro, plan.prefix)

	// Emit each exported C wrapper function.
	for _, fn := range plan.exports {
		hasReq := false
		for _, ct := range fn.Contracts {
			if ct.Kind == "requires" {
				hasReq = true
				break
			}
		}
		if hasReq {
			g.emitCExportPreFn(out, fn)
		}

		fmt.Fprintf(out, "%s {\n", plan.cFnSig(fn, apiMacro))
		if plan.cRetType(fn.RetType) != "" {
			fmt.Fprintf(out, "    if (out_result == NULL) return %s_ERR_NULL_ARG;\n", plan.prefix)
		}

		// Phase 1: Validate all scalar/enum/slice-view headers before any Aion allocation.
		for _, prm := range fn.Params {
			pn := cIdent(prm.Name)
			switch {
			case prm.Type.Name == "bool":
				fmt.Fprintf(out, "    if (%s > 1) return %s_ERR_BAD_BOOL;\n", pn, plan.prefix)
			case prm.Type.Name == "str":
				fmt.Fprintf(out, "    if (%s.len < 0 || %s.len >= INT64_MAX - (int64_t)sizeof(AionRcHeader) - 1) return %s_ERR_BAD_LEN;\n", pn, pn, plan.prefix)
				fmt.Fprintf(out, "    if (%s.len > 0 && %s.ptr == NULL) return %s_ERR_NULL_ARG;\n", pn, pn, plan.prefix)
			case prm.Type.Name == "Slice":
				elem := prm.Type.DType
				fmt.Fprintf(out, "    if (%s.len < 0 || (uint64_t)%s.len > (uint64_t)SIZE_MAX / %s) return %s_ERR_BAD_LEN;\n",
					pn, pn, cABISliceElemSizeExpr(elem), plan.prefix)
				fmt.Fprintf(out, "    if (%s.len > 0 && %s.ptr == NULL) return %s_ERR_NULL_ARG;\n", pn, pn, plan.prefix)
				if elem == "bool" {
					fmt.Fprintf(out, "    for (int64_t _bi = 0; _bi < %s.len; _bi++) { if (%s.ptr[_bi] > 1) return %s_ERR_BAD_BOOL; }\n",
						pn, pn, plan.prefix)
				}
			default:
				if ed, ok := g.enums[prm.Type.Name]; ok {
					fmt.Fprintf(out, "    if (%s < 0 || %s >= %d) return %s_ERR_BAD_ENUM;\n", pn, pn, len(ed.Variants), plan.prefix)
				}
			}
		}

		// Phase 2: Enter thread stack guard & save arena state.
		out.WriteString("    int _cabi_cg = aion_call_guard_enter();\n")
		out.WriteString("    AionArenaChunk* _cabi_saved_arena = aion_cur_arena;\n")
		fmt.Fprintf(out, "    %s_Status _cabi_status = %s_OK;\n", plan.prefix, plan.prefix)

		// Phase 3: Convert/copy parameters into Aion values and check POD struct invariants.
		var callArgs []string
		var cleanups []string
		for idx, prm := range fn.Params {
			pn := cIdent(prm.Name)
			av := fmt.Sprintf("_aion_arg_%d", idx)
			callArgs = append(callArgs, av)
			switch {
			case prm.Type.Name == "bool":
				fmt.Fprintf(out, "    bool %s = (%s != 0);\n", av, pn)
			case isCABIPrim(prm.Type.Name):
				fmt.Fprintf(out, "    %s %s = %s;\n", cType(prm.Type.Name), av, pn)
			case prm.Type.Name == "str":
				fmt.Fprintf(out, "    AionStr %s = aion_str_lit(\"\");\n", av)
				cleanups = append(cleanups, fmt.Sprintf("aion_str_dec(%s);", av))
			case prm.Type.Name == "Slice":
				sty := cType(g.valTy(prm.Type))
				fmt.Fprintf(out, "    %s %s = NULL;\n", sty, av)
				cleanups = append(cleanups, fmt.Sprintf("%s_dec(%s);", sty, av))
			default:
				if ed, ok := g.enums[prm.Type.Name]; ok {
					fmt.Fprintf(out, "    AionEnum_%s %s = { .tag = %s };\n", ed.Name, av, pn)
				} else if sd, ok := g.structs[prm.Type.Name]; ok {
					fmt.Fprintf(out, "    AionStruct_%s %s;\n", sd.Name, av)
				}
			}
		}

		for idx, prm := range fn.Params {
			pn := cIdent(prm.Name)
			av := fmt.Sprintf("_aion_arg_%d", idx)
			switch {
			case prm.Type.Name == "str":
				fmt.Fprintf(out, "    if (%s.len > 0) {\n", pn)
				fmt.Fprintf(out, "        %s = aion_str_alloc(%s.len);\n", av, pn)
				fmt.Fprintf(out, "        memcpy((char*)%s.data, %s.ptr, (size_t)%s.len);\n", av, pn, pn)
				out.WriteString("    }\n")
			case prm.Type.Name == "Slice":
				sty := cType(g.valTy(prm.Type))
				elem := prm.Type.DType
				fmt.Fprintf(out, "    %s = %s_new(%s.len);\n", av, sty, pn)
				if elem == "bool" {
					fmt.Fprintf(out, "    for (int64_t _si = 0; _si < %s.len; _si++) { %s->data[_si] = (%s.ptr[_si] != 0); }\n", pn, av, pn)
				} else {
					fmt.Fprintf(out, "    if (%s.len > 0) memcpy(%s->data, %s.ptr, (size_t)%s.len * %s);\n",
						pn, av, pn, pn, cABISliceElemSizeExpr(elem))
				}
			default:
				if sd, ok := g.structs[prm.Type.Name]; ok {
					fmt.Fprintf(out, "    _cabi_status = aion_cabi_in_%s(&%s, &%s);\n", sd.Name, pn, av)
					fmt.Fprintf(out, "    if (_cabi_status != %s_OK) goto _cabi_cleanup;\n", plan.prefix)
				}
			}
		}

		// Phase 4: Re-check all executable `requires` clauses on C ingress.
		if hasReq {
			fmt.Fprintf(out, "    if (!aion_cabi_pre_%s(%s)) {\n", mangleIdent(fn.Name), strings.Join(callArgs, ", "))
			fmt.Fprintf(out, "        _cabi_status = %s_ERR_REQUIRES;\n", plan.prefix)
			out.WriteString("        goto _cabi_cleanup;\n    }\n")
		}

		// Phase 5: Invoke the internal static Aion function and convert the result.
		callExpr := fmt.Sprintf("%s(%s)", cFuncName(fn.Name), strings.Join(callArgs, ", "))
		switch {
		case fn.RetType.Name == "":
			fmt.Fprintf(out, "    %s;\n", callExpr)
		case fn.RetType.Name == "bool":
			fmt.Fprintf(out, "    *out_result = (%s) ? 1 : 0;\n", callExpr)
		case isCABIPrim(fn.RetType.Name):
			fmt.Fprintf(out, "    *out_result = %s;\n", callExpr)
		case fn.RetType.Name == "str":
			fmt.Fprintf(out, "    {\n        AionStr _res = %s;\n", callExpr)
			out.WriteString("        if (_res.len <= 0) {\n")
			out.WriteString("            out_result->ptr = NULL;\n            out_result->len = 0;\n")
			out.WriteString("        } else {\n")
			out.WriteString("            uint8_t* _buf = (uint8_t*)malloc((size_t)_res.len + 1);\n")
			fmt.Fprintf(out, "            if (_buf == NULL) { aion_str_dec(_res); _cabi_status = %s_ERR_OOM; goto _cabi_cleanup; }\n", plan.prefix)
			out.WriteString("            memcpy(_buf, _res.data, (size_t)_res.len);\n")
			out.WriteString("            _buf[_res.len] = 0;\n")
			out.WriteString("            out_result->ptr = _buf;\n            out_result->len = _res.len;\n")
			out.WriteString("        }\n        aion_str_dec(_res);\n    }\n")
		case fn.RetType.Name == "Slice" && fn.RetType.DType == "u8":
			fmt.Fprintf(out, "    {\n        AionSliceU8 _res = %s;\n", callExpr)
			out.WriteString("        if (_res == NULL || _res->len <= 0) {\n")
			out.WriteString("            out_result->ptr = NULL;\n            out_result->len = 0;\n")
			out.WriteString("        } else {\n")
			out.WriteString("            uint8_t* _buf = (uint8_t*)malloc((size_t)_res->len);\n")
			fmt.Fprintf(out, "            if (_buf == NULL) { AionSliceU8_dec(_res); _cabi_status = %s_ERR_OOM; goto _cabi_cleanup; }\n", plan.prefix)
			out.WriteString("            memcpy(_buf, _res->data, (size_t)_res->len);\n")
			out.WriteString("            out_result->ptr = _buf;\n            out_result->len = _res->len;\n")
			out.WriteString("        }\n        AionSliceU8_dec(_res);\n    }\n")
		default:
			if ed, ok := g.enums[fn.RetType.Name]; ok {
				fmt.Fprintf(out, "    {\n        AionEnum_%s _res = %s;\n        *out_result = _res.tag;\n    }\n", ed.Name, callExpr)
			} else if sd, ok := g.structs[fn.RetType.Name]; ok {
				fmt.Fprintf(out, "    {\n        AionStruct_%s _res = %s;\n        aion_cabi_out_%s(_res, out_result);\n    }\n", sd.Name, callExpr, sd.Name)
			}
		}

		// Phase 6: Cleanup copied views, restore arena, leave call guard.
		out.WriteString("_cabi_cleanup:\n")
		for i := len(cleanups) - 1; i >= 0; i-- {
			fmt.Fprintf(out, "    %s\n", cleanups[i])
		}
		out.WriteString("    aion_cur_arena = _cabi_saved_arena;\n")
		out.WriteString("    aion_call_guard_exit(&_cabi_cg);\n")
		out.WriteString("    return _cabi_status;\n}\n\n")
	}

	return headerText
}

// buildCLibCtx builds a static archive (--buildmode=c-archive) or shared library
// (--buildmode=c-shared) plus its matching C11 header file (<out-without-ext>.h).
func buildCLibCtx(ctx context.Context, f *File, outPath string, cSources []string) error {
	if d := refuseNopanic(f); d != nil {
		return *d
	}
	if name := unjudgedNopanic(f); name != "" {
		return fmt.Errorf("%q is `nopanic`, but the prover has not looked at it", name)
	}
	cfg := f.cfg()
	if cfg.SimMode {
		return fmt.Errorf("--buildmode=%s is not supported with --sim", cfg.BuildMode)
	}
	if cfg.TargetMetal {
		return fmt.Errorf("--buildmode=%s is not supported with --target=metal", cfg.BuildMode)
	}
	if cfg.ASan && cfg.TSan {
		return fmt.Errorf("--asan and --tsan cannot be enabled simultaneously")
	}
	if len(cExportsInFile(f)) == 0 {
		return Diagnostic{
			ErrorCode:     "E217_C_EXPORT_NONE",
			File:          f.Path,
			Span:          Span{Line: 1, Col: 1},
			Message:       fmt.Sprintf("--buildmode=%s requires at least one `export \"C\"` function", cfg.BuildMode),
			SuggestedEdit: "mark exported entry points with `export \"C\" func ...`",
		}
	}

	isShared := cfg.BuildMode == "c-shared"
	libPrefix := cfg.CLibPrefix
	if libPrefix == "" {
		libPrefix = sanitizeCLibPrefix(outPath)
	}
	for _, fn := range cExportsInFile(f) {
		if fn.Name == libPrefix+"_bytes_free" || fn.Name == libPrefix+"_shutdown" {
			return Diagnostic{
				ErrorCode: "E215_C_EXPORT_TYPE",
				File:      fn.File,
				Span:      fn.NameSpan,
				Message:   fmt.Sprintf("export \"C\" function %q collides with generated library helper symbol", fn.Name),
			}
		}
	}

	prelude, body, headerText, err := genCLibSplit(f, libPrefix, isShared)
	if err != nil {
		return err
	}
	src := prelude + body

	cc, err := findCCompiler()
	if err != nil {
		return err
	}

	flags := []string{"-O2", "-std=c11", "-ffp-contract=off", "-fPIC", "-fvisibility=hidden"}
	var linkFlags []string
	if cfg.ASan {
		flags = []string{"-g", "-O1", "-std=c11", "-ffp-contract=off", "-fPIC", "-fvisibility=hidden", "-fsanitize=address,undefined", "-fno-sanitize-recover=undefined", "-fno-omit-frame-pointer", "-DAION_SANITIZER=1"}
		linkFlags = append(linkFlags, "-fsanitize=address,undefined")
	} else if cfg.TSan {
		flags = []string{"-g", "-O1", "-std=c11", "-ffp-contract=off", "-fPIC", "-fvisibility=hidden", "-fsanitize=thread", "-fno-omit-frame-pointer", "-DAION_SANITIZER=1"}
		linkFlags = append(linkFlags, "-fsanitize=thread")
	} else if cfg.DebugInfo {
		flags = []string{"-g", "-O0", "-std=c11", "-ffp-contract=off", "-fPIC", "-fvisibility=hidden"}
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	ccTmpDir, err := os.MkdirTemp("", "aion_clib_*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(ccTmpDir)

	tmpC := filepath.Join(ccTmpDir, libPrefix+".c")
	if err := os.WriteFile(tmpC, []byte(src), 0o600); err != nil {
		return err
	}

	if isShared {
		args := append([]string{}, flags...)
		if runtime.GOOS == "darwin" {
			args = append(args, "-dynamiclib")
		} else {
			args = append(args, "-shared", "-Wl,-z,nodelete")
		}
		args = append(args, tmpC)
		args = append(args, cSources...)
		args = append(args, linkFlags...)
		args = append(args, "-lm", "-lpthread", "-o", outPath)
		if out, cerr := exec.CommandContext(ctx, cc, args...).CombinedOutput(); cerr != nil {
			return fmt.Errorf("%s shared library build failed: %v\n%s", filepath.Base(cc), cerr, string(out))
		}
	} else {
		// c-archive: compile single-file static-runtime TU (plus any --c-src) into .o files and archive via `ar rcs`.
		var objs []string
		mainObj := filepath.Join(ccTmpDir, libPrefix+".o")
		cArgs := append(append([]string{}, flags...), "-c", tmpC, "-o", mainObj)
		if out, cerr := exec.CommandContext(ctx, cc, cArgs...).CombinedOutput(); cerr != nil {
			return fmt.Errorf("%s compile failed: %v\n%s", filepath.Base(cc), cerr, string(out))
		}
		objs = append(objs, mainObj)
		for i, cs := range cSources {
			obj := filepath.Join(ccTmpDir, fmt.Sprintf("extra_%d.o", i))
			eArgs := append(append([]string{}, flags...), "-c", cs, "-o", obj)
			if out, cerr := exec.CommandContext(ctx, cc, eArgs...).CombinedOutput(); cerr != nil {
				return fmt.Errorf("%s compile %s failed: %v\n%s", filepath.Base(cc), cs, cerr, string(out))
			}
			objs = append(objs, obj)
		}
		arBin, err := exec.LookPath("ar")
		if err != nil {
			return fmt.Errorf("`ar` archiver not found in PATH: %w", err)
		}
		tmpArc := filepath.Join(ccTmpDir, "out.a")
		arArgs := append([]string{"rcs", tmpArc}, objs...)
		if out, aerr := exec.CommandContext(ctx, arBin, arArgs...).CombinedOutput(); aerr != nil {
			return fmt.Errorf("ar failed: %v\n%s", aerr, string(out))
		}
		rawArc, err := os.ReadFile(tmpArc)
		if err != nil {
			return err
		}
		if err := writeFileAtomic(outPath, rawArc, 0o644); err != nil {
			return err
		}
	}

	headerPath := headerPathForLib(outPath)
	if err := writeFileAtomic(headerPath, []byte(headerText), 0o644); err != nil {
		return err
	}
	return nil
}

func headerPathForLib(outPath string) string {
	for _, ext := range []string{".dylib", ".so", ".a", ".dll", ".lib"} {
		if strings.HasSuffix(outPath, ext) {
			return strings.TrimSuffix(outPath, ext) + ".h"
		}
	}
	return outPath + ".h"
}
