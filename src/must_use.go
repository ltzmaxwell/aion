package main

import (
	"fmt"
	"strings"
)

// An error must be looked at or dropped with `_`: a statement may not ignore it (checkErrorDropped),
// and a variable that holds one must be read (checkErrorsRead).

// errVar is a variable that holds an error.
type errVar struct {
	name, text string
	sp         Span
}

// isError: a Result, or a value with the method `Error() str`. A Ref has the methods of its type.
func (c *Checker) isError(ty TypeRef) bool {
	if ty.Name == "Ref" && ty.DType != "" {
		elem := c.elemTypeFromKey(ty.DType, ty.Span)
		return !isBuiltinResult(c.enums[elem.Name]) && elem.Name != "Ref" && c.isError(elem)
	}
	if isBuiltinResult(c.enums[ty.Name]) {
		return true
	}
	if id := c.ifaces[ty.Name]; id != nil {
		for _, m := range id.Methods {
			if m.Name == "Error" && len(m.Params) == 0 && len(m.RetTypes) < 2 && m.RetType.Name == "str" {
				return true
			}
		}
	}
	fn := c.findMethod(ty.Name, "Error")
	return fn != nil && fn.Recv != nil && len(fn.Params) == 1 && len(fn.RetTypes) < 2 && fn.RetType.Name == "str"
}

// holdsError: ty is an error or has one inside. A Ref, Chan or Mutex is shared, so others may still
// look at what is in it.
func (c *Checker) holdsError(ty TypeRef, seen map[string]bool) bool {
	if c.isError(ty) {
		return true
	}
	switch ty.Name {
	case "Slice":
		return ty.DType != "" && c.holdsError(c.elemTypeFromKey(ty.DType, ty.Span), seen)
	case "Array":
		return c.holdsError(c.elemType(ty, ty.Span), seen)
	case "Map":
		return ty.DType != "" && c.holdsError(c.mapValType(ty.DType, ty.Span), seen)
	}
	if seen[ty.Name] {
		return false
	}
	if seen == nil {
		seen = map[string]bool{}
	}
	seen[ty.Name] = true
	if sd := c.structs[ty.Name]; sd != nil {
		for _, fld := range sd.Fields {
			if c.holdsError(fld.Type, seen) {
				return true
			}
		}
	}
	if ed := c.enums[ty.Name]; ed != nil {
		for _, v := range ed.Variants {
			if v.HasType && c.holdsError(v.Type, seen) {
				return true
			}
		}
	}
	return false
}

// errorText is ty as the source writes it.
func (c *Checker) errorText(ty TypeRef) string {
	if src, ok := c.unit.copyNames[ty.Name]; ok {
		var args []string
		for _, a := range src.TypeArgs {
			args = append(args, c.errorText(a))
		}
		if resultsTemplate(src.Name) != nil {
			return "(" + strings.Join(args, ", ") + ")"
		}
		return sourceNames(src.Name) + "[" + strings.Join(args, ", ") + "]"
	}
	if ty.DType != "" {
		switch key, _, _ := strings.Cut(ty.DType, ":"); ty.Name {
		case "Slice":
			return "[]" + c.errorText(c.elemTypeFromKey(ty.DType, ty.Span))
		case "Array":
			return formatArrayTypeRef(ty, c.errorText)
		case "Ref":
			return "Ref[" + c.errorText(c.elemTypeFromKey(ty.DType, ty.Span)) + "]"
		case "Map":
			return "Map[" + key + ", " + c.errorText(c.mapValType(ty.DType, ty.Span)) + "]"
		}
	}
	return sourceNames(formatTypeRefShort(ty))
}

// judgesErrors: a package is judged on its own, so not its bodies or generic copies in a user of it.
func (c *Checker) judgesErrors() bool {
	return !c.lenient && !c.inGhost && (c.top == nil || c.top.Template == nil || !c.top.Template.Imported)
}

// checkErrorDropped refuses a statement whose value, of type ty, is or holds an error.
func (c *Checker) checkErrorDropped(s *ExprStmt, ty TypeRef) *Diagnostic {
	if !c.judgesErrors() {
		return nil
	}
	tys := []TypeRef{ty}
	if ce, ok := s.Expr.(*CallExpr); ok {
		if rets, ok := c.builtinMultiRetTypes(ce); ok {
			tys = rets
		} else if fn := c.funcs[ce.Callee]; fn != nil && len(fn.RetTypes) > 1 {
			tys = fn.RetTypes
		} else if im := c.ifaceMethod(ce); im != nil && len(im.RetTypes) > 1 {
			tys = im.RetTypes
		}
	}
	for _, ty := range tys {
		if c.holdsError(ty, nil) {
			pass := ""
			if isBuiltinResult(c.enums[ty.Name]) {
				pass = " with `?`"
			}
			drop := "_" + strings.Repeat(", _", len(tys)-1)
			return &Diagnostic{
				ErrorCode:     "E319_ERROR_DROPPED",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("the error in this value (%s) is dropped", c.errorText(ty)),
				SuggestedEdit: "look at it, pass it on" + pass + ", or write `" + drop + " = ...` to drop it on purpose",
			}
		}
	}
	return nil
}

// noteErrorVar records the variable that decl declares, for checkErrorsRead.
func (c *Checker) noteErrorVar(decl Stmt, name string, sp Span, ty TypeRef) {
	if c.judgesErrors() && c.holdsError(ty, nil) {
		c.unit.errVars[decl] = append(c.unit.errVars[decl], errVar{name, c.errorText(ty), sp})
	}
}

// checkErrorsRead refuses a variable that holds an error and is never read. Giving it a new value
// is not reading it.
func checkErrorsRead(f *File) *Diagnostic {
	var bad []Diagnostic
	for _, fn := range f.Funcs {
		file := fn.File
		if file == "" {
			file = f.Path
		}
		if d := errorsReadIn(f, file, fn.Body); d != nil {
			bad = append(bad, *d)
		}
	}
	return joinDiags(bad)
}

func errorsReadIn(f *File, file string, body []Stmt) (bad *Diagnostic) {
	if len(f.errVars) == 0 {
		return nil
	}
	block := func(stmts []Stmt) {
		for i, st := range stmts {
			for _, v := range f.errVars[st] {
				if bad == nil && !readsVar(stmts[i+1:], v.name) {
					bad = diagAt(file, v.sp, "E319_ERROR_DROPPED", fmt.Sprintf("%q holds an error (%s) and is never read", v.name, v.text))
					bad.SuggestedEdit = "look at it, pass it on, or name it `_` to drop it on purpose"
				}
			}
		}
	}
	block(body)
	visitStmts(body, func(e Expr) {
		if fl, ok := e.(*FnLitExpr); ok {
			block(fl.Body)
		}
	}, func(st Stmt) {
		_, inner := splitStmt(st)
		for _, b := range inner {
			block(b.stmts)
		}
	})
	return bad
}

type innerBlock struct {
	binds string // the name that the block's header declares
	stmts []Stmt
}

// splitStmt parts a statement from the blocks inside it.
func splitStmt(st Stmt) (head Stmt, inner []innerBlock) {
	switch s := st.(type) {
	case *IfStmt:
		h := *s
		h.Then, h.Else = nil, nil
		return &h, []innerBlock{{"", s.Then}, {"", s.Else}}
	case *WhileStmt:
		h := *s
		h.Body = nil
		return &h, []innerBlock{{"", s.Body}}
	case *MatchStmt:
		h := *s
		h.Arms = nil
		for _, arm := range s.Arms {
			inner = append(inner, innerBlock{arm.Binding, arm.Body})
		}
		return &h, inner
	case *SwitchStmt:
		h := *s
		h.Cases = nil
		for _, sc := range s.Cases {
			h.Cases = append(h.Cases, SwitchCase{Values: sc.Values})
			inner = append(inner, innerBlock{"", sc.Body})
		}
		return &h, inner
	case *RegionStmt:
		return nil, []innerBlock{{"", s.Body}}
	case *GhostBlockStmt:
		return nil, []innerBlock{{"", s.Body}}
	case *WithStmt:
		h := *s
		h.Body = nil
		return &h, []innerBlock{{s.Name, s.Body}}
	}
	return st, nil
}

// readsVar reports whether stmts, the rest of a block, read the variable name.
func readsVar(stmts []Stmt, name string) bool {
	for _, st := range stmts {
		head, inner := splitStmt(st)
		read, hidden := false, false
		visitStmts([]Stmt{head}, func(e Expr) { read = read || exprBaseName(e) == name }, nil)
		for _, b := range inner {
			read = read || b.binds != name && readsVar(b.stmts, name)
		}
		if read {
			return true
		}
		switch s := st.(type) {
		case *VarDeclStmt:
			hidden = s.Name == name
		case *MultiVarDeclStmt:
			for _, n := range s.Names {
				hidden = hidden || n == name
			}
		}
		if hidden {
			return false
		}
	}
	return false
}
