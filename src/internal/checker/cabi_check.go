package checker

import (
	"fmt"
	"slices"
	"strings"
)

func (c *Checker) errAt(sp Span, code, msg string) *Diagnostic {
	return &Diagnostic{ErrorCode: code, File: c.file, Span: sp, Message: msg}
}

// checkCExportSafeContractExpr enforces a strict allowlist on ingress-checked `requires`,
// `preserves`, and POD struct `invariant` expressions so every permitted node is
// executable, allocation-free, and handled non-trappingly by the C ingress evaluator.
func (c *Checker) checkCExportSafeContractExpr(owner string, kind string, e Expr, sp Span) *Diagnostic {
	if isSpecOnlyExpr(e) || exprHasGhostRef(e, c.funcs, nil) {
		return c.errAt(sp, "E216_C_EXPORT_CONTRACT", fmt.Sprintf("export \"C\" %s has a non-executable `%s` clause that cannot be checked on C ingress", owner, kind))
	}
	var bad *Diagnostic
	visitExpr(e, func(sub Expr) {
		if bad != nil {
			return
		}
		switch x := sub.(type) {
		case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *StrLitExpr, *IdentExpr, *UnaryExpr, *FieldExpr:
			return
		case *IndexExpr:
			return
		case *BinaryExpr:
			if x.Op == "+" && (c.exprTypes[x].Name == "str" || c.exprTypes[x.Left].Name == "str" || c.exprTypes[x.Right].Name == "str") {
				bad = c.errAt(x.Span, "E216_C_EXPORT_CONTRACT", fmt.Sprintf("export \"C\" %s `%s` cannot concatenate strings with `+` on C ingress (allocates)", owner, kind))
			}
		case *CallExpr:
			switch x.Callee {
			case "len", "str_byte":
				return
			}
			bad = c.errAt(x.Span, "E216_C_EXPORT_CONTRACT", fmt.Sprintf("export \"C\" %s `%s` cannot call %q on C ingress (only allocation-free expressions, len, and str_byte are permitted)", owner, kind, x.Callee))
		default:
			bad = c.errAt(sub.ExprSpan(), "E216_C_EXPORT_CONTRACT", fmt.Sprintf("export \"C\" %s `%s` uses unsupported expression %T on C ingress (must be allocation-free)", owner, kind, sub))
		}
	}, nil)
	return bad
}

// checkCExports validates every `export "C"` function in f during type checking,
// enforcing fail-closed C ABI type boundaries, executable `requires`/`preserves`/struct `invariant`s,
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
			return c.errAt(fn.NameSpan, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function name %q conflicts with a reserved C/libc identifier", fn.Name))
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
			if ct.Kind == "requires" || ct.Kind == "preserves" {
				if d := c.checkCExportSafeContractExpr(fmt.Sprintf("function %q", fn.Name), ct.Kind, ct.Expr, ct.Span); d != nil {
					return d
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
	if len(ed.TypeParams) > 0 || ed.FromGeneric {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot use generic enum %q", fn.Name, ed.Name))
	}
	if isCABIReservedTypeName(ed.Name) {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" enum name %q conflicts with a generated C ABI type name", ed.Name))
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
	if len(sd.TypeParams) > 0 || sd.FromGeneric {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot use generic struct %q", fn.Name, sd.Name))
	}
	if isCABIReservedTypeName(sd.Name) {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" struct name %q conflicts with a generated C ABI type name", sd.Name))
	}
	if visiting[sd.Name] {
		return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" function %q cannot use recursive struct %q", fn.Name, sd.Name))
	}
	visiting[sd.Name] = true
	defer delete(visiting, sd.Name)
	for _, inv := range sd.Invariants {
		if d := c.checkCExportSafeContractExpr(fmt.Sprintf("struct %q", sd.Name), "invariant", inv.Expr, inv.Span); d != nil {
			return d
		}
	}
	for _, fld := range sd.Fields {
		if fld.Secret {
			return c.errAt(sp, "E215_C_EXPORT_TYPE", fmt.Sprintf("export \"C\" struct %q field %q cannot be @secret across the C ABI boundary", sd.Name, fld.Name))
		}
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
