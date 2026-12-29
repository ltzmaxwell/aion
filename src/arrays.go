package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// arrayLit is the synthetic call `[N]T{a, b}` becomes: MakeType is [N]T, Args are the elements.
// No source identifier can start with `#`.
const arrayLit = "#array"

// Stack array compile-time size limits (SPEC §2.2).
// Prevents blowing small secondary thread stacks (e.g. 512 KiB on macOS) or bypassing sandbox heap limits.
const (
	maxArrayElems     int64 = 65536
	maxArrayBytes     int64 = 65536
	maxFuncArrayBytes int64 = 131072 // 128 KiB total stack-array budget per function
)

// arrayDTypeParts splits an Array DType "<len>:<elemKey>" into its length string and element key.
func arrayDTypeParts(dt string) (lenPart, elemKey string, ok bool) {
	lenPart, elemKey, ok = strings.Cut(dt, ":")
	return lenPart, elemKey, ok && lenPart != "" && elemKey != ""
}

// parseArrayDType parses an Array DType "<N>:<elemKey>" into N and elemKey.
func parseArrayDType(dt string) (n int64, elemKey string, ok bool) {
	lenPart, elemKey, has := arrayDTypeParts(dt)
	if !has {
		return 0, "", false
	}
	v, err := strconv.ParseInt(lenPart, 10, 64)
	if err != nil || v < 0 {
		return 0, "", false
	}
	return v, elemKey, true
}

// arrayValTyParts splits a codegen array valTy "arr:<N>:<elemValTy>" into N and elemValTy.
func arrayValTyParts(ty string) (n int64, elemValTy string, ok bool) {
	rest, found := strings.CutPrefix(ty, "arr:")
	if !found {
		return 0, "", false
	}
	lenPart, elemValTy, has := strings.Cut(rest, ":")
	if !has || lenPart == "" || elemValTy == "" {
		return 0, "", false
	}
	v, err := strconv.ParseInt(lenPart, 10, 64)
	if err != nil || v < 0 {
		return 0, "", false
	}
	return v, elemValTy, true
}

// arrCType returns the deterministic C11 struct typedef name for "arr:<N>:<elemValTy>".
func arrCType(ty string) string {
	n, elem, ok := arrayValTyParts(ty)
	if !ok {
		return "AionArr_" + sanitizeCIdent(strings.TrimPrefix(ty, "arr:"))
	}
	return fmt.Sprintf("AionArr_%d_%s", n, sanitizeCIdent(elem))
}

// formatArrayTypeRef formats a fixed-size array TypeRef for diagnostics and LSP hover.
func formatArrayTypeRef(t TypeRef, fmtElem func(TypeRef) string) string {
	lenStr := strconv.FormatInt(t.ArrayLen, 10)
	if t.ArrayLenName != "" {
		lenStr = t.ArrayLenName
	} else if t.DType != "" {
		if lp, _, ok := arrayDTypeParts(t.DType); ok {
			lenStr = lp
		}
	}
	var elemStr string
	if len(t.Inner) == 1 && t.Inner[0] != nil {
		elemStr = fmtElem(*t.Inner[0])
	} else if _, ek, ok := arrayDTypeParts(t.DType); ok {
		elemStr = fmtElem(parseContainerElemKey(ek, t.Span))
	}
	return "[" + lenStr + "]" + elemStr
}

// safeMulInt64 computes a * b with signed int64 overflow detection.
func safeMulInt64(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a < 0 || b < 0 {
		return 0, false
	}
	if a > math.MaxInt64/b {
		return 0, false
	}
	return a * b, true
}

// safeAddInt64 computes a + b with signed int64 overflow detection (for non-negative sizes).
func safeAddInt64(a, b int64) (int64, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	if a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}

// alignUpInt64 rounds sz up to a multiple of align (a power of 2 >= 1) with overflow detection.
func alignUpInt64(sz, align int64) (int64, bool) {
	if align <= 1 {
		return sz, true
	}
	rem := sz % align
	if rem == 0 {
		return sz, true
	}
	return safeAddInt64(sz, align-rem)
}

// estTypeLayout returns a C11 ABI-aligned (size, align) upper bound in bytes for t,
// accounting for struct field padding, tail padding, enum tag+union alignment, and nested arrays.
func (c *Checker) estTypeLayout(t TypeRef, seen map[string]bool) (size, align int64, ok bool) {
	switch t.Name {
	case "", "bool":
		return 4, 4, true
	case "i8", "u8":
		return 1, 1, true
	case "i16", "u16":
		return 2, 2, true
	case "i32", "u32", "f32":
		return 4, 4, true
	case "i64", "u64", "f64", "Ref", "Slice", "Map", "Chan", "Mutex", "IdMap", weakCell:
		return 8, 8, true
	case "str":
		return 16, 8, true
	case "u8x16", "f32x4", "i32x4":
		return 16, 16, true
	case "u8x32":
		return 32, 32, true
	case "Func":
		return 32, 8, true
	case "Array":
		n := t.ArrayLen
		if n < 0 {
			return 0, 1, false
		}
		if n == 0 {
			return 1, 1, true // ISO C11 dummy byte
		}
		el := c.elemType(t, t.Span)
		es, ea, ok := c.estTypeLayout(el, seen)
		if !ok {
			return 0, 1, false
		}
		stride, ok := alignUpInt64(es, ea)
		if !ok {
			return 0, 1, false
		}
		tot, ok := safeMulInt64(n, stride)
		if !ok {
			return 0, 1, false
		}
		return tot, ea, true
	}
	if isCapType(t.Name) {
		return 16, 8, true
	}
	if c.ifaces[t.Name] != nil {
		return 16, 8, true // fat pointer { self, vt }
	}
	if sd, ok := c.structs[t.Name]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["S:"+t.Name] {
			return 8, 8, true
		}
		seen["S:"+t.Name] = true
		defer delete(seen, "S:"+t.Name)
		if len(sd.Fields) == 0 {
			return 1, 1, true
		}
		var offset int64
		var maxAlign int64 = 1
		for _, fld := range sd.Fields {
			fs, fa, ok := c.estTypeLayout(fld.Type, seen)
			if !ok {
				return 0, 1, false
			}
			if fa > maxAlign {
				maxAlign = fa
			}
			aligned, ok := alignUpInt64(offset, fa)
			if !ok {
				return 0, 1, false
			}
			offset, ok = safeAddInt64(aligned, fs)
			if !ok {
				return 0, 1, false
			}
		}
		total, ok := alignUpInt64(offset, maxAlign)
		if !ok {
			return 0, 1, false
		}
		if total == 0 {
			return 1, 1, true
		}
		return total, maxAlign, true
	}
	if ed, ok := c.enums[t.Name]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["E:"+t.Name] {
			return 16, 8, true
		}
		seen["E:"+t.Name] = true
		defer delete(seen, "E:"+t.Name)
		var maxPayload int64 = 8
		var maxAlign int64 = 8
		for _, v := range ed.Variants {
			if v.HasType {
				ps, pa, ok := c.estTypeLayout(v.Type, seen)
				if !ok {
					return 0, 1, false
				}
				if pa > maxAlign {
					maxAlign = pa
				}
				if ps > maxPayload {
					maxPayload = ps
				}
			}
		}
		// struct { int32_t tag; union { int64_t _dummy; ... } u; }
		uOff, ok := alignUpInt64(4, maxAlign)
		if !ok {
			return 0, 1, false
		}
		end, ok := safeAddInt64(uOff, maxPayload)
		if !ok {
			return 0, 1, false
		}
		total, ok := alignUpInt64(end, maxAlign)
		if !ok {
			return 0, 1, false
		}
		return total, maxAlign, true
	}
	return 8, 8, true
}

func (c *Checker) estTypeBytes(t TypeRef, seen map[string]bool) (int64, bool) {
	sz, _, ok := c.estTypeLayout(t, seen)
	return sz, ok
}

// typeHasInvariant reports whether zero-initializing a value of type t would construct
// a struct with an invariant (directly or through nested structs, zero-tag enum payloads, or non-empty arrays).
func (c *Checker) typeHasInvariant(t TypeRef, seen map[string]bool) (bool, string) {
	switch t.Name {
	case "", "Slice", "Map", "Chan", "Ref", "Func", "IdMap", weakCell:
		return false, ""
	case "Array":
		if t.ArrayLen == 0 {
			return false, ""
		}
		return c.typeHasInvariant(c.elemType(t, t.Span), seen)
	case "Mutex":
		if t.ResourceInv != nil {
			return true, formatTypeRefShort(t)
		}
		return c.typeHasInvariant(c.elemType(t, t.Span), seen)
	}
	if sd, ok := c.structs[t.Name]; ok {
		if len(sd.Invariants) > 0 {
			return true, sd.Name
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["S:"+sd.Name] {
			return false, ""
		}
		seen["S:"+sd.Name] = true
		defer delete(seen, "S:"+sd.Name)
		for _, fld := range sd.Fields {
			if has, why := c.typeHasInvariant(fld.Type, seen); has {
				return true, why
			}
		}
	}
	if ed, ok := c.enums[t.Name]; ok {
		if len(ed.Variants) == 0 {
			return true, ed.Name + " (empty enum has no valid zero variant)"
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["E:"+ed.Name] {
			return false, ""
		}
		seen["E:"+ed.Name] = true
		defer delete(seen, "E:"+ed.Name)
		// Zero-initialized enum has tag == 0 (first variant).
		if v0 := ed.Variants[0]; v0.HasType {
			return c.typeHasInvariant(v0.Type, seen)
		}
	}
	return false, ""
}

// checkStructAndEnumArraySizes rejects by-value structs or enums that embed arrays whose
// combined aligned stack size exceeds maxArrayBytes (e.g. `type Huge struct { a [65536]u8; b [65536]u8 }`).
func (c *Checker) checkStructAndEnumArraySizes(f *File) *Diagnostic {
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		hasArr := false
		for _, fld := range sd.Fields {
			if c.typeContainsArray(fld.Type, nil) {
				hasArr = true
				break
			}
		}
		if !hasArr {
			continue
		}
		if sz, ok := c.estTypeBytes(TypeRef{Name: sd.Name, Span: sd.Span}, nil); !ok || sz > maxArrayBytes {
			return c.typeErr(sd.Span, "struct %q embedding stack arrays exceeds maximum stack size limit (%d bytes); use heap-allocated slices `[]T` instead", sd.Name, maxArrayBytes)
		}
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		hasArr := false
		for _, v := range ed.Variants {
			if v.HasType && c.typeContainsArray(v.Type, nil) {
				hasArr = true
				break
			}
		}
		if !hasArr {
			continue
		}
		if sz, ok := c.estTypeBytes(TypeRef{Name: ed.Name, Span: ed.Span}, nil); !ok || sz > maxArrayBytes {
			return c.typeErr(ed.Span, "enum %q embedding stack arrays exceeds maximum stack size limit (%d bytes); use heap-allocated slices `[]T` instead", ed.Name, maxArrayBytes)
		}
	}
	return nil
}

// typeContainsArray reports whether t embeds an Array by value (directly or through structs/enums).
func (c *Checker) typeContainsArray(t TypeRef, seen map[string]bool) bool {
	if t.Name == "Array" {
		return true
	}
	if sd, ok := c.structs[t.Name]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["S:"+sd.Name] {
			return false
		}
		seen["S:"+sd.Name] = true
		for _, fld := range sd.Fields {
			if c.typeContainsArray(fld.Type, seen) {
				return true
			}
		}
	}
	if ed, ok := c.enums[t.Name]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["E:"+ed.Name] {
			return false
		}
		seen["E:"+ed.Name] = true
		for _, v := range ed.Variants {
			if v.HasType && c.typeContainsArray(v.Type, seen) {
				return true
			}
		}
	}
	return false
}

// checkFuncStackArrays enforces a per-function stack budget for stack-array locals, parameters,
// and array-literal temporaries so multiple large arrays cannot blow secondary thread stacks.
func (c *Checker) checkFuncStackArrays(fn *FnDecl) *Diagnostic {
	if fn == nil || fn.Ghost || fn.ExternABI != "" || len(fn.TypeParams) > 0 {
		return nil
	}
	var total int64
	addTy := func(ty TypeRef, sp Span) *Diagnostic {
		if !c.typeContainsArray(ty, nil) {
			return nil
		}
		sz, ok := c.estTypeBytes(ty, nil)
		if !ok {
			return c.typeErr(sp, "stack frame array size overflow in function %q", fn.Name)
		}
		next, ok := safeAddInt64(total, sz)
		if !ok || next > maxFuncArrayBytes {
			return c.typeErr(sp, "function %q exceeds per-function stack array budget (%d bytes); use heap-allocated slices `[]T` instead", fn.Name, maxFuncArrayBytes)
		}
		total = next
		return nil
	}
	for _, p := range fn.Params {
		if p.Ghost || p.Mode == ModeMut {
			continue // mut params pass a pointer, not a stack copy
		}
		if d := addTy(p.Type, p.Span); d != nil {
			return d
		}
	}
	var firstErr *Diagnostic
	visitStmts(fn.Body, func(e Expr) {
		if firstErr != nil {
			return
		}
		if ce, ok := e.(*CallExpr); ok {
			if ce.Callee == arrayLit && ce.MakeType != nil {
				firstErr = addTy(*ce.MakeType, ce.Span)
			} else if ty, ok2 := c.exprTypes[ce]; ok2 && c.typeContainsArray(ty, nil) {
				firstErr = addTy(ty, ce.Span)
			}
		}
	}, func(st Stmt) {
		if firstErr != nil {
			return
		}
		switch s := st.(type) {
		case *VarDeclStmt:
			if !s.Ghost {
				if s.Type != nil {
					firstErr = addTy(*s.Type, s.Span)
				} else if ty, ok2 := c.exprTypes[s.Init]; ok2 {
					firstErr = addTy(ty, s.Span)
				}
			}
		case *MatchStmt:
			if ty, ok2 := c.exprTypes[s.Expr]; ok2 {
				if ed := c.enums[ty.Name]; ed != nil {
					for _, arm := range s.Arms {
						if arm.Binding != "" && arm.Binding != "_" {
							for _, v := range ed.Variants {
								if v.Name == arm.Variant && v.HasType {
									firstErr = addTy(v.Type, arm.Span)
									break
								}
							}
						}
					}
				}
			}
		}
	})
	return firstErr
}

// typeRefContainsArray reports whether t or any nested type inside t is a fixed-size Array.
func typeRefContainsArray(t TypeRef) bool {
	if t.Name == "Array" {
		return true
	}
	for _, in := range t.Inner {
		if in != nil && typeRefContainsArray(*in) {
			return true
		}
	}
	for _, ta := range t.TypeArgs {
		if typeRefContainsArray(ta) {
			return true
		}
	}
	for _, fp := range t.FnParams {
		if typeRefContainsArray(fp) {
			return true
		}
	}
	if t.FnRet != nil && typeRefContainsArray(*t.FnRet) {
		return true
	}
	return strings.Contains(t.DType, "Array:")
}

// fileUsesArrays reports whether any non-imported concrete declaration in f uses fixed-size arrays `[N]T`.
// Used by proof backends (Viper, SMT, Lean) that explicitly refuse `[N]T` rather than silently misproving.
func fileUsesArrays(f *File) bool {
	if f == nil {
		return false
	}
	for _, sd := range f.Structs {
		if sd.Imported || len(sd.TypeParams) > 0 {
			continue
		}
		for _, fld := range sd.Fields {
			if typeRefContainsArray(fld.Type) {
				return true
			}
		}
	}
	for _, ed := range f.Enums {
		if ed.Imported || len(ed.TypeParams) > 0 {
			continue
		}
		for _, v := range ed.Variants {
			if v.HasType && typeRefContainsArray(v.Type) {
				return true
			}
		}
	}
	for _, id := range f.Interfaces {
		if id.Imported {
			continue
		}
		for _, m := range id.Methods {
			for _, p := range m.Params {
				if typeRefContainsArray(p.Type) {
					return true
				}
			}
			if typeRefContainsArray(m.RetType) {
				return true
			}
			for _, rt := range m.RetTypes {
				if typeRefContainsArray(rt) {
					return true
				}
			}
		}
	}
	found := false
	for _, fn := range f.Funcs {
		if fn.Imported || len(fn.TypeParams) > 0 {
			continue
		}
		if fn.Recv != nil && typeRefContainsArray(fn.Recv.Type) {
			return true
		}
		for _, p := range fn.Params {
			if typeRefContainsArray(p.Type) {
				return true
			}
		}
		if typeRefContainsArray(fn.RetType) {
			return true
		}
		for _, rt := range fn.RetTypes {
			if typeRefContainsArray(rt) {
				return true
			}
		}
		visitStmts(fn.Body, func(e Expr) {
			if found {
				return
			}
			if ce, ok := e.(*CallExpr); ok {
				if ce.Callee == arrayLit || (ce.MakeType != nil && typeRefContainsArray(*ce.MakeType)) {
					found = true
				}
			}
		}, func(st Stmt) {
			if found {
				return
			}
			if vd, ok := st.(*VarDeclStmt); ok && vd.Type != nil && typeRefContainsArray(*vd.Type) {
				found = true
			}
		})
		if found {
			return true
		}
	}
	return false
}
