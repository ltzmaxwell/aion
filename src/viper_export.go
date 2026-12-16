package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Phase 15.2: Independent Proof Export to reduce the Trusted Computing Base (TCB):
//  1. `--export-smt2 <dir>`: emits self-contained SMT-LIB2 verification conditions (VCs)
//     for functions with pure/arithmetic/branching contracts so standalone stock `z3` / `cvc5`
//     can independently verify `unsat` without invoking JVM or Viper.
//  2. `--export-lean <file.lean>`: emits Lean 4 structure/theorem skeletons plus a companion
//     `--lean-manifest` JSON file directly consumable by `loadLeanPremiseManifest`.

type smtExportResult struct {
	Files   []string
	Skipped []string
}

func smtIntBoundsExpr(varName, tyName string) string {
	switch tyName {
	case "i8":
		return fmt.Sprintf("(and (<= -128 %s) (<= %s 127))", varName, varName)
	case "u8":
		return fmt.Sprintf("(and (<= 0 %s) (<= %s 255))", varName, varName)
	case "i16":
		return fmt.Sprintf("(and (<= -32768 %s) (<= %s 32767))", varName, varName)
	case "u16":
		return fmt.Sprintf("(and (<= 0 %s) (<= %s 65535))", varName, varName)
	case "i32":
		return fmt.Sprintf("(and (<= -2147483648 %s) (<= %s 2147483647))", varName, varName)
	case "u32":
		return fmt.Sprintf("(and (<= 0 %s) (<= %s 4294967295))", varName, varName)
	case "i64":
		return fmt.Sprintf("(and (<= (- 9223372036854775808) %s) (<= %s 9223372036854775807))", varName, varName)
	case "u64":
		return fmt.Sprintf("(and (<= 0 %s) (<= %s 18446744073709551615))", varName, varName)
	}
	return ""
}

func smtIntMinExpr(tyName string) string {
	switch tyName {
	case "i8":
		return "(- 128)"
	case "i16":
		return "(- 32768)"
	case "i32":
		return "(- 2147483648)"
	case "i64":
		return "(- 9223372036854775808)"
	}
	return "(- 9223372036854775808)"
}

// isIntCast reports `u8(x)` and the like on an integer, which wrap as a narrow store does.
func isIntCast(f *File, x *CallExpr) bool {
	return isViperIntType(x.Callee) && len(x.Args) == 1 && f != nil && isViperIntType(f.ExprTypes[x.Args[0].Expr].Name)
}

func smtCoerceNarrowInt(srcExpr Expr, valExpr, srcTy, dstTy string) string {
	if !isViperIntType(dstTy) {
		return valExpr
	}
	if srcTy != "" && (srcTy == dstTy || viperIsWideningIntCast(srcTy, dstTy)) {
		return valExpr
	}
	if lit, ok := srcExpr.(*IntLitExpr); ok && !lit.Unsigned && intLitFitsType(lit.Val, dstTy) {
		return valExpr
	}
	switch dstTy {
	case "u8":
		return fmt.Sprintf("(mod %s 256)", valExpr)
	case "u16":
		return fmt.Sprintf("(mod %s 65536)", valExpr)
	case "u32":
		return fmt.Sprintf("(mod %s 4294967296)", valExpr)
	case "u64":
		return fmt.Sprintf("(mod %s 18446744073709551616)", valExpr)
	case "i8":
		return fmt.Sprintf("(- (mod (+ %s 128) 256) 128)", valExpr)
	case "i16":
		return fmt.Sprintf("(- (mod (+ %s 32768) 65536) 32768)", valExpr)
	case "i32":
		return fmt.Sprintf("(- (mod (+ %s 2147483648) 4294967296) 2147483648)", valExpr)
	case "i64":
		return fmt.Sprintf("(- (mod (+ %s 9223372036854775808) 18446744073709551616) 9223372036854775808)", valExpr)
	}
	return valExpr
}

func smtSortOfType(ty TypeRef) (string, bool) {
	if isViperIntType(ty.Name) {
		return "Int", true
	}
	if ty.Name == "bool" {
		return "Bool", true
	}
	return "", false
}

type smtEnv struct {
	file     *File
	vars     map[string]string // aion var -> current SMT term
	oldVars  map[string]string // aion var -> entry SMT term
	varTypes map[string]TypeRef
	structs  map[string]*StructDecl
	funcs    map[string]*FnDecl
	retType  TypeRef
	ok       bool
}

func (e *smtEnv) clone() *smtEnv {
	cp := &smtEnv{
		file:     e.file,
		vars:     make(map[string]string, len(e.vars)),
		oldVars:  e.oldVars,
		varTypes: make(map[string]TypeRef, len(e.varTypes)),
		structs:  e.structs,
		funcs:    e.funcs,
		retType:  e.retType,
		ok:       e.ok,
	}
	for k, v := range e.vars {
		cp.vars[k] = v
	}
	for k, v := range e.varTypes {
		cp.varTypes[k] = v
	}
	return cp
}

func (e *smtEnv) exprIntTypeName(ex Expr) string {
	if ex == nil {
		return "i64"
	}
	if e.file != nil && e.file.ExprTypes != nil {
		if ty, ok := e.file.ExprTypes[ex]; ok && isViperIntType(ty.Name) {
			return ty.Name
		}
	}
	switch x := ex.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			return "u64"
		}
		return "i64"
	case *IdentExpr:
		if ty, ok := e.varTypes[x.Name]; ok && isViperIntType(ty.Name) {
			return ty.Name
		}
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok {
			if ty, ok2 := e.varTypes[id.Name]; ok2 {
				if sd, ok3 := e.structs[ty.Name]; ok3 {
					for _, fld := range sd.Fields {
						if fld.Name == x.Field && isViperIntType(fld.Type.Name) {
							return fld.Type.Name
						}
					}
				}
			}
		}
	case *UnaryExpr:
		return e.exprIntTypeName(x.X)
	case *BinaryExpr:
		lt := e.exprIntTypeName(x.Left)
		rt := e.exprIntTypeName(x.Right)
		if lt != "" && lt != "i64" {
			return lt
		}
		if rt != "" && rt != "i64" {
			return rt
		}
	case *CallExpr:
		if x.Callee == "old" && len(x.Args) == 1 {
			return e.exprIntTypeName(x.Args[0].Expr)
		}
		if x.Callee == "ite" && len(x.Args) == 3 {
			return e.exprIntTypeName(x.Args[1].Expr)
		}
		if x.Callee == "declassify" && len(x.Args) == 1 {
			return e.exprIntTypeName(x.Args[0].Expr)
		}
		if isIntCast(e.file, x) {
			return x.Callee
		}
	}
	return "i64"
}

func (e *smtEnv) collectOverflowChecks(ex Expr, useOld bool, checks *[]string) bool {
	if ex == nil {
		return true
	}
	switch x := ex.(type) {
	case *UnaryExpr:
		if !e.collectOverflowChecks(x.X, useOld, checks) {
			return false
		}
		if x.Op == "-" {
			val, ok := e.evalExpr(x, useOld)
			if !ok {
				return false
			}
			if bnd := smtIntBoundsExpr(val, e.exprIntTypeName(x.X)); bnd != "" {
				*checks = append(*checks, bnd)
			}
		}
	case *BinaryExpr:
		if x.Op == "&&" || x.Op == "==>" {
			if !e.collectOverflowChecks(x.Left, useOld, checks) {
				return false
			}
			var rChecks []string
			if !e.collectOverflowChecks(x.Right, useOld, &rChecks) {
				return false
			}
			if len(rChecks) > 0 {
				lStr, ok := e.evalExpr(x.Left, useOld)
				if !ok {
					return false
				}
				for _, rc := range rChecks {
					*checks = append(*checks, fmt.Sprintf("(=> %s %s)", lStr, rc))
				}
			}
			return true
		}
		if x.Op == "||" {
			if !e.collectOverflowChecks(x.Left, useOld, checks) {
				return false
			}
			var rChecks []string
			if !e.collectOverflowChecks(x.Right, useOld, &rChecks) {
				return false
			}
			if len(rChecks) > 0 {
				lStr, ok := e.evalExpr(x.Left, useOld)
				if !ok {
					return false
				}
				for _, rc := range rChecks {
					*checks = append(*checks, fmt.Sprintf("(=> (not %s) %s)", lStr, rc))
				}
			}
			return true
		}
		if !e.collectOverflowChecks(x.Left, useOld, checks) || !e.collectOverflowChecks(x.Right, useOld, checks) {
			return false
		}
		intTy := e.exprIntTypeName(x)
		switch x.Op {
		case "+", "-", "*":
			val, ok := e.evalExpr(x, useOld)
			if !ok {
				return false
			}
			if bnd := smtIntBoundsExpr(val, intTy); bnd != "" {
				*checks = append(*checks, bnd)
			}
		case "/", "%":
			lStr, lok := e.evalExpr(x.Left, useOld)
			rStr, rok := e.evalExpr(x.Right, useOld)
			if !lok || !rok {
				return false
			}
			*checks = append(*checks, fmt.Sprintf("(not (= %s 0))", rStr))
			if isViperSignedInt(intTy) {
				*checks = append(*checks, fmt.Sprintf("(not (and (= %s %s) (= %s (- 1))))", lStr, smtIntMinExpr(intTy), rStr))
			}
			val, ok := e.evalExpr(x, useOld)
			if !ok {
				return false
			}
			if bnd := smtIntBoundsExpr(val, intTy); bnd != "" {
				*checks = append(*checks, bnd)
			}
		}
	case *CallExpr:
		if x.Callee == "old" && len(x.Args) == 1 {
			return e.collectOverflowChecks(x.Args[0].Expr, true, checks)
		}
		if x.Callee == "ite" && len(x.Args) == 3 {
			if !e.collectOverflowChecks(x.Args[0].Expr, useOld, checks) {
				return false
			}
			cStr, ok := e.evalExpr(x.Args[0].Expr, useOld)
			if !ok {
				return false
			}
			var tChecks, fChecks []string
			if !e.collectOverflowChecks(x.Args[1].Expr, useOld, &tChecks) || !e.collectOverflowChecks(x.Args[2].Expr, useOld, &fChecks) {
				return false
			}
			for _, tc := range tChecks {
				*checks = append(*checks, fmt.Sprintf("(=> %s %s)", cStr, tc))
			}
			for _, fc := range fChecks {
				*checks = append(*checks, fmt.Sprintf("(=> (not %s) %s)", cStr, fc))
			}
			return true
		}
		if x.Callee == "declassify" && len(x.Args) == 1 {
			return e.collectOverflowChecks(x.Args[0].Expr, useOld, checks)
		}
		if isIntCast(e.file, x) {
			return e.collectOverflowChecks(x.Args[0].Expr, useOld, checks)
		}
		return false
	}
	return true
}

func (e *smtEnv) evalExpr(ex Expr, useOld bool) (string, bool) {
	if ex == nil {
		return "", false
	}
	switch x := ex.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			return strconv.FormatUint(x.UVal, 10), true
		}
		if x.Val < 0 {
			return fmt.Sprintf("(- %d)", -x.Val), true
		}
		return fmt.Sprintf("%d", x.Val), true
	case *BoolLitExpr:
		if x.Val {
			return "true", true
		}
		return "false", true
	case *IdentExpr:
		if useOld {
			if v, ok := e.oldVars[x.Name]; ok {
				return v, true
			}
		}
		if v, ok := e.vars[x.Name]; ok {
			return v, true
		}
		return "", false
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok {
			key := id.Name + "." + x.Field
			if useOld {
				if v, ok2 := e.oldVars[key]; ok2 {
					return v, true
				}
			}
			if v, ok2 := e.vars[key]; ok2 {
				return v, true
			}
		}
		return "", false
	case *UnaryExpr:
		inner, ok := e.evalExpr(x.X, useOld)
		if !ok {
			return "", false
		}
		switch x.Op {
		case "-":
			return fmt.Sprintf("(- %s)", inner), true
		case "!":
			return fmt.Sprintf("(not %s)", inner), true
		}
		return "", false
	case *BinaryExpr:
		l, lok := e.evalExpr(x.Left, useOld)
		r, rok := e.evalExpr(x.Right, useOld)
		if !lok || !rok {
			return "", false
		}
		switch x.Op {
		case "+":
			return fmt.Sprintf("(+ %s %s)", l, r), true
		case "-":
			return fmt.Sprintf("(- %s %s)", l, r), true
		case "*":
			return fmt.Sprintf("(* %s %s)", l, r), true
		case "/":
			// Truncating integer division matching Aion/C semantics when operands >= 0 or general signed:
			// (ite (>= l 0) (ite (>= r 0) (div l r) (- (div l (- r)))) (ite (>= r 0) (- (div (- l) r)) (div (- l) (- r))))
			return fmt.Sprintf("(ite (>= %s 0) (ite (>= %s 0) (div %s %s) (- (div %s (- %s)))) (ite (>= %s 0) (- (div (- %s) %s)) (div (- %s) (- %s))))",
				l, r, l, r, l, r, r, l, r, l, r), true
		case "%":
			q := fmt.Sprintf("(ite (>= %s 0) (ite (>= %s 0) (div %s %s) (- (div %s (- %s)))) (ite (>= %s 0) (- (div (- %s) %s)) (div (- %s) (- %s))))",
				l, r, l, r, l, r, r, l, r, l, r)
			return fmt.Sprintf("(- %s (* %s %s))", l, q, r), true
		case "==":
			return fmt.Sprintf("(= %s %s)", l, r), true
		case "!=":
			return fmt.Sprintf("(not (= %s %s))", l, r), true
		case "<":
			return fmt.Sprintf("(< %s %s)", l, r), true
		case "<=":
			return fmt.Sprintf("(<= %s %s)", l, r), true
		case ">":
			return fmt.Sprintf("(> %s %s)", l, r), true
		case ">=":
			return fmt.Sprintf("(>= %s %s)", l, r), true
		case "&&":
			return fmt.Sprintf("(and %s %s)", l, r), true
		case "||":
			return fmt.Sprintf("(or %s %s)", l, r), true
		case "==>":
			return fmt.Sprintf("(=> %s %s)", l, r), true
		}
		return "", false
	case *CallExpr:
		if x.Callee == "old" && len(x.Args) == 1 {
			return e.evalExpr(x.Args[0].Expr, true)
		}
		if x.Callee == "ite" && len(x.Args) == 3 {
			c, ok1 := e.evalExpr(x.Args[0].Expr, useOld)
			a, ok2 := e.evalExpr(x.Args[1].Expr, useOld)
			b, ok3 := e.evalExpr(x.Args[2].Expr, useOld)
			if ok1 && ok2 && ok3 {
				return fmt.Sprintf("(ite %s %s %s)", c, a, b), true
			}
		}
		if x.Callee == "declassify" && len(x.Args) == 1 {
			return e.evalExpr(x.Args[0].Expr, useOld)
		}
		if isIntCast(e.file, x) {
			v, ok := e.evalExpr(x.Args[0].Expr, useOld)
			return smtCoerceNarrowInt(x.Args[0].Expr, v, e.exprIntTypeName(x.Args[0].Expr), x.Callee), ok
		}
		return "", false
	}
	return "", false
}

// smtPath encodes one symbolic execution path from function entry to return.
type smtPath struct {
	conds  []string // path conditions (branch guards)
	checks []string // runtime overflow/div0 safety obligations along this path
	retVal string   // return value SMT term
	env    *smtEnv
}

type smtSavedBinding struct {
	val    string
	hasVal bool
	ty     TypeRef
	hasTy  bool
}

func restoreSMTDeclared(env *smtEnv, declared map[string]smtSavedBinding) {
	for nm, prev := range declared {
		if prev.hasVal {
			env.vars[nm] = prev.val
		} else {
			delete(env.vars, nm)
		}
		if prev.hasTy {
			env.varTypes[nm] = prev.ty
		} else {
			delete(env.varTypes, nm)
		}
	}
}

func execSMTStmts(stmts []Stmt, env *smtEnv, conds []string, checks []string) ([]smtPath, []smtPath, bool) {
	cur := env.clone()
	curChecks := append([]string(nil), checks...)
	declared := map[string]smtSavedBinding{}
	for i, st := range stmts {
		switch s := st.(type) {
		case *GhostBlockStmt:
			continue
		case *VarDeclStmt:
			if s.Ghost {
				continue
			}
			if !cur.collectOverflowChecks(s.Init, false, &curChecks) {
				return nil, nil, false
			}
			v, ok := cur.evalExpr(s.Init, false)
			if !ok {
				return nil, nil, false
			}
			srcTy := cur.exprIntTypeName(s.Init)
			var declTy TypeRef
			if s.Type != nil {
				declTy = *s.Type
				v = smtCoerceNarrowInt(s.Init, v, srcTy, declTy.Name)
			} else if cur.file != nil && cur.file.ExprTypes != nil {
				if ty, okT := cur.file.ExprTypes[s.Init]; okT {
					declTy = ty
				}
			}
			if _, already := declared[s.Name]; !already {
				prevVal, hasVal := cur.vars[s.Name]
				prevTy, hasTy := cur.varTypes[s.Name]
				declared[s.Name] = smtSavedBinding{val: prevVal, hasVal: hasVal, ty: prevTy, hasTy: hasTy}
			}
			cur.vars[s.Name] = v
			if declTy.Name != "" {
				cur.varTypes[s.Name] = declTy
			}
		case *AssignStmt:
			if !cur.collectOverflowChecks(s.Value, false, &curChecks) {
				return nil, nil, false
			}
			v, ok := cur.evalExpr(s.Value, false)
			if !ok {
				return nil, nil, false
			}
			if dstTy, okT := cur.varTypes[s.Name]; okT {
				v = smtCoerceNarrowInt(s.Value, v, cur.exprIntTypeName(s.Value), dstTy.Name)
			}
			cur.vars[s.Name] = v
		case *FieldAssignStmt:
			if !cur.collectOverflowChecks(s.Value, false, &curChecks) {
				return nil, nil, false
			}
			v, ok := cur.evalExpr(s.Value, false)
			if !ok {
				return nil, nil, false
			}
			if baseTy, okB := cur.varTypes[s.Base]; okB {
				if sd, okS := cur.structs[baseTy.Name]; okS {
					for _, fld := range sd.Fields {
						if fld.Name == s.Field {
							v = smtCoerceNarrowInt(s.Value, v, cur.exprIntTypeName(s.Value), fld.Type.Name)
							break
						}
					}
				}
			}
			cur.vars[s.Base+"."+s.Field] = v
		case *ReturnStmt:
			if len(s.Values) > 1 {
				return nil, nil, false
			}
			var rv string
			if s.Value != nil {
				if !cur.collectOverflowChecks(s.Value, false, &curChecks) {
					return nil, nil, false
				}
				var ok bool
				rv, ok = cur.evalExpr(s.Value, false)
				if !ok {
					return nil, nil, false
				}
				rv = smtCoerceNarrowInt(s.Value, rv, cur.exprIntTypeName(s.Value), cur.retType.Name)
			}
			retEnv := cur.clone()
			restoreSMTDeclared(retEnv, declared)
			return []smtPath{{conds: append([]string(nil), conds...), checks: curChecks, retVal: rv, env: retEnv}}, nil, true
		case *IfStmt:
			if !cur.collectOverflowChecks(s.Cond, false, &curChecks) {
				return nil, nil, false
			}
			cStr, ok := cur.evalExpr(s.Cond, false)
			if !ok {
				return nil, nil, false
			}
			tConds := append(append([]string(nil), conds...), cStr)
			eConds := append(append([]string(nil), conds...), fmt.Sprintf("(not %s)", cStr))
			tRet, tFall, tok := execSMTStmts(s.Then, cur, tConds, curChecks)
			if !tok {
				return nil, nil, false
			}
			eRet, eFall, eok := execSMTStmts(s.Else, cur, eConds, curChecks)
			if !eok {
				return nil, nil, false
			}
			var retOut []smtPath
			for _, rp := range tRet {
				restoreSMTDeclared(rp.env, declared)
				retOut = append(retOut, rp)
			}
			for _, rp := range eRet {
				restoreSMTDeclared(rp.env, declared)
				retOut = append(retOut, rp)
			}
			var allFall []smtPath
			allFall = append(allFall, tFall...)
			allFall = append(allFall, eFall...)
			rest := stmts[i+1:]
			if len(rest) == 0 {
				for _, fp := range allFall {
					restoreSMTDeclared(fp.env, declared)
				}
				return retOut, allFall, true
			}
			var fallOut []smtPath
			for _, fp := range allFall {
				r2, f2, ok2 := execSMTStmts(rest, fp.env, fp.conds, fp.checks)
				if !ok2 {
					return nil, nil, false
				}
				for _, rp := range r2 {
					restoreSMTDeclared(rp.env, declared)
					retOut = append(retOut, rp)
				}
				for _, fpp := range f2 {
					restoreSMTDeclared(fpp.env, declared)
					fallOut = append(fallOut, fpp)
				}
			}
			return retOut, fallOut, true
		default:
			// Loops, heap mutations, or opaque statements cannot be losslessly flattened into pure QF_NIA SMT2.
			return nil, nil, false
		}
	}
	restoreSMTDeclared(cur, declared)
	return nil, []smtPath{{conds: append([]string(nil), conds...), checks: curChecks, env: cur}}, true
}

func emitFnSMT2(f *File, fn *FnDecl, structs map[string]*StructDecl, funcs map[string]*FnDecl) (string, bool) {
	if fn.Imported || fn.ExternABI != "" || fn.Ghost || len(fn.RetTypes) > 1 {
		return "", false
	}
	var reqs, enss []Expr
	for _, ct := range fn.Contracts {
		switch ct.Kind {
		case "requires":
			reqs = append(reqs, ct.Expr)
		case "ensures":
			enss = append(enss, ct.Expr)
		case "preserves":
			reqs = append(reqs, ct.Expr)
			enss = append(enss, ct.Expr)
		}
	}
	if len(enss) == 0 {
		return "", false
	}

	env := &smtEnv{
		file:     f,
		vars:     map[string]string{},
		oldVars:  map[string]string{},
		varTypes: map[string]TypeRef{},
		structs:  structs,
		funcs:    funcs,
		retType:  fn.RetType,
		ok:       true,
	}

	var b strings.Builder
	fmt.Fprintf(&b, "; Independent SMT-LIB2 Verification Condition exported by Aion\n")
	fmt.Fprintf(&b, "; Source: %s | Function: %s\n", f.Path, fn.Name)
	fmt.Fprintf(&b, "; Verify independently: z3 %s.smt2  (expected: unsat)\n", fn.Name)
	fmt.Fprintf(&b, "(set-logic ALL)\n\n")

	for _, p := range fn.Params {
		if p.Ghost {
			continue
		}
		if sortName, ok := smtSortOfType(p.Type); ok {
			sym := "p_" + p.Name
			fmt.Fprintf(&b, "(declare-const %s %s)\n", sym, sortName)
			if bnd := smtIntBoundsExpr(sym, p.Type.Name); bnd != "" {
				fmt.Fprintf(&b, "(assert %s)\n", bnd)
			}
			env.vars[p.Name] = sym
			env.oldVars[p.Name] = sym
			env.varTypes[p.Name] = p.Type
		} else if sd, ok := structs[p.Type.Name]; ok {
			for _, fld := range sd.Fields {
				fsort, fok := smtSortOfType(fld.Type)
				if !fok {
					return "", false
				}
				sym := fmt.Sprintf("p_%s_%s", p.Name, fld.Name)
				fmt.Fprintf(&b, "(declare-const %s %s)\n", sym, fsort)
				if bnd := smtIntBoundsExpr(sym, fld.Type.Name); bnd != "" {
					fmt.Fprintf(&b, "(assert %s)\n", bnd)
				}
				key := p.Name + "." + fld.Name
				env.vars[key] = sym
				env.oldVars[key] = sym
			}
			env.varTypes[p.Name] = p.Type
			// Assert struct invariants on entry!
			for _, inv := range sd.Invariants {
				invEnv := env.clone()
				for _, fld := range sd.Fields {
					invEnv.vars[inv.Binder+"."+fld.Name] = env.vars[p.Name+"."+fld.Name]
				}
				if ie, ok2 := invEnv.evalExpr(inv.Expr, false); ok2 {
					fmt.Fprintf(&b, "(assert %s)\n", ie)
				}
			}
		} else {
			return "", false
		}
	}

	// Preconditions
	for _, r := range reqs {
		rs, ok := env.evalExpr(r, false)
		if !ok {
			return "", false
		}
		fmt.Fprintf(&b, "(assert %s)\n", rs)
	}

	paths, falls, ok := execSMTStmts(fn.Body, env, nil, nil)
	if !ok {
		return "", false
	}
	if len(falls) > 0 {
		if fn.RetType.Name != "" && fn.RetType.Name != "void" {
			return "", false
		}
		paths = append(paths, falls...)
	}
	if len(paths) == 0 {
		return "", false
	}

	// Build negated postcondition across all symbolic paths:
	// (or (and path_cond_1 (not post_1)) (and path_cond_2 (not post_2)) ...)
	// UNSAT means NO path can violate ANY postcondition or overflow/div0 check!
	var violations []string
	for _, p := range paths {
		pEnv := p.env.clone()
		if p.retVal != "" {
			pEnv.vars["result"] = p.retVal
			if fn.RetType.Name != "" && fn.RetType.Name != "void" {
				pEnv.varTypes["result"] = fn.RetType
			}
		}
		var posts []string
		posts = append(posts, p.checks...)
		for _, en := range enss {
			if !pEnv.collectOverflowChecks(en, false, &posts) {
				return "", false
			}
			es, ok := pEnv.evalExpr(en, false)
			if !ok {
				return "", false
			}
			posts = append(posts, es)
		}
		// Also check struct invariants on mutated struct params!
		for _, param := range fn.Params {
			if param.Mode != ModeMut {
				continue
			}
			if sd, ok := structs[param.Type.Name]; ok {
				for _, inv := range sd.Invariants {
					invEnv := pEnv.clone()
					for _, fld := range sd.Fields {
						invEnv.vars[inv.Binder+"."+fld.Name] = pEnv.vars[param.Name+"."+fld.Name]
					}
					if ie, ok2 := invEnv.evalExpr(inv.Expr, false); ok2 {
						posts = append(posts, ie)
					}
				}
			}
		}
		var postConj string
		if len(posts) == 1 {
			postConj = posts[0]
		} else {
			postConj = "(and " + strings.Join(posts, " ") + ")"
		}
		negPost := "(not " + postConj + ")"
		if len(p.conds) == 0 {
			violations = append(violations, negPost)
		} else {
			violations = append(violations, fmt.Sprintf("(and %s %s)", strings.Join(p.conds, " "), negPost))
		}
	}

	fmt.Fprintf(&b, "\n; Negated verification condition (UNSAT proves all postconditions hold on all paths)\n")
	if len(violations) == 1 {
		fmt.Fprintf(&b, "(assert %s)\n", violations[0])
	} else {
		fmt.Fprintf(&b, "(assert (or %s))\n", strings.Join(violations, "\n            "))
	}
	fmt.Fprintf(&b, "(check-sat)\n")
	return b.String(), true
}

// exportSMT2Dir writes one standalone `.smt2` VC file per encodable contracted function in f.
func exportSMT2Dir(f *File, outDir string) (*smtExportResult, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	structs := map[string]*StructDecl{}
	for _, sd := range f.Structs {
		structs[sd.Name] = sd
	}
	funcs := map[string]*FnDecl{}
	for _, fn := range f.Funcs {
		funcs[fn.Name] = fn
	}
	res := &smtExportResult{}
	for _, fn := range f.Funcs {
		if fn.Imported || fn.ExternABI != "" || fn.Ghost {
			continue
		}
		smt, ok := emitFnSMT2(f, fn, structs, funcs)
		if !ok {
			if len(fn.Contracts) > 0 {
				res.Skipped = append(res.Skipped, fn.Name)
			}
			continue
		}
		outPath := filepath.Join(outDir, fn.Name+".smt2")
		if err := os.WriteFile(outPath, []byte(smt), 0o644); err != nil {
			return nil, err
		}
		res.Files = append(res.Files, outPath)
	}
	sort.Strings(res.Files)
	sort.Strings(res.Skipped)
	return res, nil
}

func leanSanitizeIdent(name string) string {
	s := strings.ReplaceAll(name, ".", "_")
	switch s {
	case "match", "in", "do", "end", "let", "if", "then", "else", "where", "def",
		"theorem", "by", "have", "fun", "type", "structure", "namespace", "open",
		"import", "class", "instance", "return", "with", "for", "while", "of",
		"Prop", "Type", "Sort", "Int", "Nat", "Bool", "String", "List", "Unit",
		"true", "false", "True", "False", "sorry":
		return s + "_v"
	}
	return s
}

func leanTypeOf(t TypeRef) string {
	switch t.Name {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		return "Int"
	case "bool":
		return "Bool"
	case "str":
		return "String"
	case "Slice":
		return fmt.Sprintf("List %s", leanTypeOf(parseElemKeyToTypeRef(t.DType)))
	case "void", "":
		return "Unit"
	default:
		return leanSanitizeIdent(t.Name)
	}
}

func leanTypeSupportedForDef(t TypeRef, pureStructs map[string]*StructDecl) bool {
	if isViperIntType(t.Name) || t.Name == "bool" {
		return true
	}
	_, ok := pureStructs[t.Name]
	return ok
}

func leanTypeSupportedForSkeleton(t TypeRef, structs map[string]*StructDecl) bool {
	if isViperIntType(t.Name) || t.Name == "bool" || t.Name == "str" || t.Name == "void" || t.Name == "" {
		return true
	}
	if t.Name == "Slice" {
		return leanTypeSupportedForSkeleton(parseElemKeyToTypeRef(t.DType), structs)
	}
	_, ok := structs[t.Name]
	return ok
}

type leanExprCtx struct {
	file        *File
	structs     map[string]*StructDecl
	pureStructs map[string]*StructDecl
	defNames    map[string]string  // aion fn name -> lean def name
	provedFns   map[string]*FnDecl // aion fn name -> proved FnDecl (for callee requires/bounds)
	varTypes    map[string]TypeRef
	varMap      map[string]string // lexical alpha-renaming map (aion var -> lean ident)
	freshID     *int
	mutParam    string  // name of single mut struct param, if any
	retType     TypeRef // declared return type of current function
	inEnsures   bool
	useOld      bool
}

func leanCoerceNarrowInt(srcExpr Expr, valExpr, srcTy, dstTy string) string {
	if !isViperIntType(dstTy) {
		return valExpr
	}
	if srcTy != "" && (srcTy == dstTy || viperIsWideningIntCast(srcTy, dstTy)) {
		return valExpr
	}
	if lit, ok := srcExpr.(*IntLitExpr); ok && !lit.Unsigned && intLitFitsType(lit.Val, dstTy) {
		return valExpr
	}
	switch dstTy {
	case "u8":
		return fmt.Sprintf("((%s) %% 256)", valExpr)
	case "u16":
		return fmt.Sprintf("((%s) %% 65536)", valExpr)
	case "u32":
		return fmt.Sprintf("((%s) %% 4294967296)", valExpr)
	case "u64":
		return fmt.Sprintf("((%s) %% 18446744073709551616)", valExpr)
	case "i8":
		return fmt.Sprintf("((((%s) + 128) %% 256) - 128)", valExpr)
	case "i16":
		return fmt.Sprintf("((((%s) + 32768) %% 65536) - 32768)", valExpr)
	case "i32":
		return fmt.Sprintf("((((%s) + 2147483648) %% 4294967296) - 2147483648)", valExpr)
	case "i64":
		return fmt.Sprintf("((((%s) + 9223372036854775808) %% 18446744073709551616) - 9223372036854775808)", valExpr)
	}
	return valExpr
}

func (c *leanExprCtx) cloneForScope() *leanExprCtx {
	cp := *c
	cp.varMap = make(map[string]string, len(c.varMap))
	for k, v := range c.varMap {
		cp.varMap[k] = v
	}
	cp.varTypes = make(map[string]TypeRef, len(c.varTypes))
	for k, v := range c.varTypes {
		cp.varTypes[k] = v
	}
	return &cp
}

func (c *leanExprCtx) resolveVar(name string) string {
	if c.inEnsures && !c.useOld && name == c.mutParam {
		return leanSanitizeIdent(name) + "_post"
	}
	if !c.inEnsures && !c.useOld {
		if mapped, ok := c.varMap[name]; ok {
			return mapped
		}
	}
	return leanSanitizeIdent(name)
}

func leanIntBoundsProp(tyName, expr string) (string, bool) {
	switch tyName {
	case "i8":
		return fmt.Sprintf("((-128) ≤ %s ∧ %s ≤ 127)", expr, expr), true
	case "i16":
		return fmt.Sprintf("((-32768) ≤ %s ∧ %s ≤ 32767)", expr, expr), true
	case "i32":
		return fmt.Sprintf("((-2147483648) ≤ %s ∧ %s ≤ 2147483647)", expr, expr), true
	case "i64":
		return fmt.Sprintf("((-9223372036854775808) ≤ %s ∧ %s ≤ 9223372036854775807)", expr, expr), true
	case "u8":
		return fmt.Sprintf("(0 ≤ %s ∧ %s ≤ 255)", expr, expr), true
	case "u16":
		return fmt.Sprintf("(0 ≤ %s ∧ %s ≤ 65535)", expr, expr), true
	case "u32":
		return fmt.Sprintf("(0 ≤ %s ∧ %s ≤ 4294967295)", expr, expr), true
	case "u64":
		return fmt.Sprintf("(0 ≤ %s ∧ %s ≤ 18446744073709551615)", expr, expr), true
	}
	return "", false
}

func (c *leanExprCtx) exprIntTypeName(ex Expr) string {
	if ex == nil {
		return "i64"
	}
	if c.file != nil && c.file.ExprTypes != nil {
		if ty, ok := c.file.ExprTypes[ex]; ok && isViperIntType(ty.Name) {
			return ty.Name
		}
	}
	switch x := ex.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			return "u64"
		}
		return "i64"
	case *IdentExpr:
		if ty, ok := c.varTypes[x.Name]; ok && isViperIntType(ty.Name) {
			return ty.Name
		}
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok {
			if ty, ok2 := c.varTypes[id.Name]; ok2 {
				if sd, ok3 := c.structs[ty.Name]; ok3 {
					for _, fld := range sd.Fields {
						if fld.Name == x.Field && isViperIntType(fld.Type.Name) {
							return fld.Type.Name
						}
					}
				}
			}
		}
	case *UnaryExpr:
		return c.exprIntTypeName(x.X)
	case *BinaryExpr:
		lt := c.exprIntTypeName(x.Left)
		rt := c.exprIntTypeName(x.Right)
		if lt != "" && lt != "i64" {
			return lt
		}
		if rt != "" && rt != "i64" {
			return rt
		}
		if lt != "" {
			return lt
		}
		if rt != "" {
			return rt
		}
	case *CallExpr:
		if x.Callee == "old" && len(x.Args) == 1 {
			return c.exprIntTypeName(x.Args[0].Expr)
		}
		if x.Callee == "ite" && len(x.Args) == 3 {
			return c.exprIntTypeName(x.Args[1].Expr)
		}
		if x.Callee == "declassify" && len(x.Args) == 1 {
			return c.exprIntTypeName(x.Args[0].Expr)
		}
		if isIntCast(c.file, x) {
			return x.Callee
		}
		if callee, ok := c.provedFns[x.Callee]; ok && isViperIntType(callee.RetType.Name) {
			return callee.RetType.Name
		}
	}
	return "i64"
}

// collectExprOverflowProps gathers fixed-width overflow/div0 safety propositions and callee
// precondition obligations for all arithmetic and calls inside ex.
func (c *leanExprCtx) collectExprOverflowProps(ex Expr, out *[]string) bool {
	if ex == nil {
		return true
	}
	switch x := ex.(type) {
	case *UnaryExpr:
		if !c.collectExprOverflowProps(x.X, out) {
			return false
		}
		if x.Op == "-" {
			val, ok := c.emitVal(x)
			if !ok {
				return false
			}
			if prop, okB := leanIntBoundsProp(c.exprIntTypeName(x.X), val); okB {
				*out = append(*out, prop)
			}
		}
	case *BinaryExpr:
		if x.Op == "&&" || x.Op == "==>" {
			if !c.collectExprOverflowProps(x.Left, out) {
				return false
			}
			var rChecks []string
			if !c.collectExprOverflowProps(x.Right, &rChecks) {
				return false
			}
			if len(rChecks) > 0 {
				lp, ok := c.emitProp(x.Left)
				if !ok {
					return false
				}
				*out = append(*out, fmt.Sprintf("(%s → (%s))", lp, strings.Join(rChecks, " ∧ ")))
			}
			return true
		}
		if x.Op == "||" {
			if !c.collectExprOverflowProps(x.Left, out) {
				return false
			}
			var rChecks []string
			if !c.collectExprOverflowProps(x.Right, &rChecks) {
				return false
			}
			if len(rChecks) > 0 {
				lp, ok := c.emitProp(x.Left)
				if !ok {
					return false
				}
				*out = append(*out, fmt.Sprintf("(¬(%s) → (%s))", lp, strings.Join(rChecks, " ∧ ")))
			}
			return true
		}
		if !c.collectExprOverflowProps(x.Left, out) || !c.collectExprOverflowProps(x.Right, out) {
			return false
		}
		if x.Op == "+" || x.Op == "-" || x.Op == "*" {
			val, ok := c.emitVal(x)
			if !ok {
				return false
			}
			if prop, okB := leanIntBoundsProp(c.exprIntTypeName(x), val); okB {
				*out = append(*out, prop)
			}
		} else if x.Op == "/" || x.Op == "%" {
			rVal, rok := c.emitVal(x.Right)
			if !rok {
				return false
			}
			*out = append(*out, fmt.Sprintf("(%s ≠ 0)", rVal))
			val, ok := c.emitVal(x)
			if !ok {
				return false
			}
			if prop, okB := leanIntBoundsProp(c.exprIntTypeName(x), val); okB {
				*out = append(*out, prop)
			}
		}
	case *StructLitExpr:
		for _, fl := range x.Fields {
			if !c.collectExprOverflowProps(fl.Value, out) {
				return false
			}
		}
	case *CallExpr:
		if x.Callee == "old" && len(x.Args) == 1 {
			saved := c.useOld
			c.useOld = true
			ok := c.collectExprOverflowProps(x.Args[0].Expr, out)
			c.useOld = saved
			return ok
		}
		if x.Callee == "ite" && len(x.Args) == 3 {
			if !c.collectExprOverflowProps(x.Args[0].Expr, out) {
				return false
			}
			cp, ok := c.emitProp(x.Args[0].Expr)
			if !ok {
				return false
			}
			var tChecks, fChecks []string
			if !c.collectExprOverflowProps(x.Args[1].Expr, &tChecks) || !c.collectExprOverflowProps(x.Args[2].Expr, &fChecks) {
				return false
			}
			if len(tChecks) > 0 {
				*out = append(*out, fmt.Sprintf("(%s → (%s))", cp, strings.Join(tChecks, " ∧ ")))
			}
			if len(fChecks) > 0 {
				*out = append(*out, fmt.Sprintf("(¬(%s) → (%s))", cp, strings.Join(fChecks, " ∧ ")))
			}
			return true
		}
		if x.Callee == "declassify" && len(x.Args) == 1 {
			return c.collectExprOverflowProps(x.Args[0].Expr, out)
		}
		if isIntCast(c.file, x) {
			return c.collectExprOverflowProps(x.Args[0].Expr, out)
		}
		callee, ok := c.provedFns[x.Callee]
		if !ok || callee == nil {
			return false
		}
		for _, a := range x.Args {
			if !c.collectExprOverflowProps(a.Expr, out) {
				return false
			}
		}
		// Enforce callee parameter bounds, struct invariants, and `requires` preconditions!
		calleeCtx := &leanExprCtx{
			file:        c.file,
			structs:     c.structs,
			pureStructs: c.pureStructs,
			defNames:    c.defNames,
			provedFns:   c.provedFns,
			varTypes:    map[string]TypeRef{},
			varMap:      map[string]string{},
			freshID:     c.freshID,
		}
		argIdx := 0
		for _, p := range callee.Params {
			if p.Ghost {
				continue
			}
			if p.Mode == ModeMut || argIdx >= len(x.Args) {
				return false
			}
			argExpr := x.Args[argIdx].Expr
			argIdx++
			av, aok := c.emitVal(argExpr)
			if !aok {
				return false
			}
			av = leanCoerceNarrowInt(argExpr, av, c.exprIntTypeName(argExpr), p.Type.Name)
			calleeCtx.varTypes[p.Name] = p.Type
			calleeCtx.varMap[p.Name] = "(" + av + ")"
			if bprop, okB := leanIntBoundsProp(p.Type.Name, av); okB {
				*out = append(*out, bprop)
			}
			if sd, isSt := c.pureStructs[p.Type.Name]; isSt {
				for _, fld := range sd.Fields {
					if bprop, okB := leanIntBoundsProp(fld.Type.Name, fmt.Sprintf("(%s).%s", av, leanSanitizeIdent(fld.Name))); okB {
						*out = append(*out, bprop)
					}
				}
				if len(sd.Invariants) > 0 {
					*out = append(*out, fmt.Sprintf("(%s_inv (%s))", leanSanitizeIdent(sd.Name), av))
				}
			}
		}
		for _, ct := range callee.Contracts {
			if ct.Kind != "requires" && ct.Kind != "preserves" {
				continue
			}
			if !calleeCtx.collectExprOverflowProps(ct.Expr, out) {
				return false
			}
			rp, rok := calleeCtx.emitProp(ct.Expr)
			if !rok {
				return false
			}
			*out = append(*out, rp)
		}
	case *FieldExpr:
		return c.collectExprOverflowProps(x.X, out)
	}
	return true
}

func (c *leanExprCtx) isBoolExpr(ex Expr) bool {
	switch x := ex.(type) {
	case *BoolLitExpr:
		return true
	case *IdentExpr:
		if ty, ok := c.varTypes[x.Name]; ok && ty.Name == "bool" {
			return true
		}
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok {
			if ty, ok2 := c.varTypes[id.Name]; ok2 {
				if sd, ok3 := c.structs[ty.Name]; ok3 {
					for _, fld := range sd.Fields {
						if fld.Name == x.Field && fld.Type.Name == "bool" {
							return true
						}
					}
				}
			}
		}
	case *UnaryExpr:
		return x.Op == "!"
	case *BinaryExpr:
		switch x.Op {
		case "==", "!=", "<", "<=", ">", ">=", "&&", "||", "==>":
			return true
		}
	}
	return false
}

// emitProp lowers an Aion boolean/contract expression into a Lean 4 `Prop` (decidable).
func (c *leanExprCtx) emitProp(ex Expr) (string, bool) {
	if ex == nil {
		return "True", true
	}
	switch x := ex.(type) {
	case *BoolLitExpr:
		if x.Val {
			return "True", true
		}
		return "False", true
	case *IdentExpr:
		return fmt.Sprintf("(%s = true)", c.resolveVar(x.Name)), true
	case *FieldExpr:
		v, ok := c.emitVal(x)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("(%s = true)", v), true
	case *UnaryExpr:
		if x.Op == "!" {
			sub, ok := c.emitProp(x.X)
			if !ok {
				return "", false
			}
			return fmt.Sprintf("(¬ %s)", sub), true
		}
		return "", false
	case *BinaryExpr:
		switch x.Op {
		case "&&":
			l, lok := c.emitProp(x.Left)
			r, rok := c.emitProp(x.Right)
			if !lok || !rok {
				return "", false
			}
			return fmt.Sprintf("(%s ∧ %s)", l, r), true
		case "||":
			l, lok := c.emitProp(x.Left)
			r, rok := c.emitProp(x.Right)
			if !lok || !rok {
				return "", false
			}
			return fmt.Sprintf("(%s ∨ %s)", l, r), true
		case "==>":
			l, lok := c.emitProp(x.Left)
			r, rok := c.emitProp(x.Right)
			if !lok || !rok {
				return "", false
			}
			return fmt.Sprintf("(%s → %s)", l, r), true
		case "==", "!=", "<", "<=", ">", ">=":
			l, lok := c.emitVal(x.Left)
			r, rok := c.emitVal(x.Right)
			if !lok || !rok {
				return "", false
			}
			op := x.Op
			if op == "==" {
				op = "="
			} else if op == "!=" {
				op = "≠"
			}
			return fmt.Sprintf("(%s %s %s)", l, op, r), true
		}
		return "", false
	case *CallExpr:
		if x.Callee == "old" && len(x.Args) == 1 {
			saved := c.useOld
			c.useOld = true
			out, ok := c.emitProp(x.Args[0].Expr)
			c.useOld = saved
			return out, ok
		}
		v, ok := c.emitVal(x)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("(%s = true)", v), true
	}
	return "", false
}

// emitVal lowers an Aion value expression into a Lean 4 computable term (`Int`, `Bool`, or struct).
// Only linear/constant-factor integer arithmetic is accepted so Lean 4 core `omega` discharges proofs cleanly.
func (c *leanExprCtx) emitVal(ex Expr) (string, bool) {
	if ex == nil {
		return "", false
	}
	switch x := ex.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			return strconv.FormatUint(x.UVal, 10), true
		}
		if x.Val < 0 {
			return fmt.Sprintf("(%d)", x.Val), true
		}
		return fmt.Sprintf("%d", x.Val), true
	case *BoolLitExpr:
		if x.Val {
			return "true", true
		}
		return "false", true
	case *IdentExpr:
		return c.resolveVar(x.Name), true
	case *FieldExpr:
		base, ok := c.emitVal(x.X)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("%s.%s", base, leanSanitizeIdent(x.Field)), true
	case *StructLitExpr:
		sd, ok := c.pureStructs[x.TypeName]
		if !ok {
			return "", false
		}
		byName := map[string]Expr{}
		for _, fl := range x.Fields {
			byName[fl.Name] = fl.Value
		}
		var parts []string
		for _, fld := range sd.Fields {
			var fv string
			if e, ok := byName[fld.Name]; ok {
				var fok bool
				fv, fok = c.emitVal(e)
				if !fok {
					return "", false
				}
				fv = leanCoerceNarrowInt(e, fv, c.exprIntTypeName(e), fld.Type.Name)
			} else if fld.Type.Name == "bool" {
				fv = "false"
			} else {
				fv = "0"
			}
			parts = append(parts, fmt.Sprintf("%s := %s", leanSanitizeIdent(fld.Name), fv))
		}
		return fmt.Sprintf("{ %s : %s }", strings.Join(parts, ", "), leanSanitizeIdent(sd.Name)), true
	case *UnaryExpr:
		if x.Op == "-" {
			sub, ok := c.emitVal(x.X)
			if !ok {
				return "", false
			}
			return fmt.Sprintf("(- %s)", sub), true
		}
		if x.Op == "!" {
			p, ok := c.emitProp(x.X)
			if !ok {
				return "", false
			}
			return fmt.Sprintf("(if %s then false else true)", p), true
		}
		return "", false
	case *BinaryExpr:
		switch x.Op {
		case "+", "-":
			l, lok := c.emitVal(x.Left)
			r, rok := c.emitVal(x.Right)
			if !lok || !rok {
				return "", false
			}
			return fmt.Sprintf("(%s %s %s)", l, x.Op, r), true
		case "*":
			// Linear in Lean 4 `omega`: at least one side must be an integer constant.
			_, lConst := x.Left.(*IntLitExpr)
			_, rConst := x.Right.(*IntLitExpr)
			if !lConst && !rConst {
				return "", false
			}
			l, lok := c.emitVal(x.Left)
			r, rok := c.emitVal(x.Right)
			if !lok || !rok {
				return "", false
			}
			return fmt.Sprintf("(%s * %s)", l, r), true
		case "/", "%":
			// Positive constant divisor is linear in Lean 4 `omega`; use Int.tdiv/Int.tmod
			// to match Aion/C11 truncated-toward-zero semantics (NOT Euclidean Int `/` `%`).
			rc, rConst := x.Right.(*IntLitExpr)
			if !rConst || rc.Val <= 0 {
				return "", false
			}
			l, lok := c.emitVal(x.Left)
			if !lok {
				return "", false
			}
			if x.Op == "/" {
				return fmt.Sprintf("(Int.tdiv %s %d)", l, rc.Val), true
			}
			return fmt.Sprintf("(Int.tmod %s %d)", l, rc.Val), true
		case "==", "!=", "<", "<=", ">", ">=", "&&", "||", "==>":
			p, ok := c.emitProp(x)
			if !ok {
				return "", false
			}
			return fmt.Sprintf("(if %s then true else false)", p), true
		}
		return "", false
	case *CallExpr:
		if x.Callee == "old" && len(x.Args) == 1 {
			saved := c.useOld
			c.useOld = true
			out, ok := c.emitVal(x.Args[0].Expr)
			c.useOld = saved
			return out, ok
		}
		if x.Callee == "ite" && len(x.Args) == 3 {
			cond, ok1 := c.emitProp(x.Args[0].Expr)
			a, ok2 := c.emitVal(x.Args[1].Expr)
			b, ok3 := c.emitVal(x.Args[2].Expr)
			if ok1 && ok2 && ok3 {
				return fmt.Sprintf("(if %s then %s else %s)", cond, a, b), true
			}
			return "", false
		}
		if x.Callee == "declassify" && len(x.Args) == 1 {
			return c.emitVal(x.Args[0].Expr)
		}
		if isIntCast(c.file, x) {
			v, ok := c.emitVal(x.Args[0].Expr)
			return leanCoerceNarrowInt(x.Args[0].Expr, v, c.exprIntTypeName(x.Args[0].Expr), x.Callee), ok
		}
		if defNm, ok := c.defNames[x.Callee]; ok {
			callee := c.provedFns[x.Callee]
			args := make([]string, 0, len(x.Args))
			pIdx := 0
			for _, a := range x.Args {
				av, aok := c.emitVal(a.Expr)
				if !aok {
					return "", false
				}
				if callee != nil {
					for pIdx < len(callee.Params) && callee.Params[pIdx].Ghost {
						pIdx++
					}
					if pIdx < len(callee.Params) {
						av = leanCoerceNarrowInt(a.Expr, av, c.exprIntTypeName(a.Expr), callee.Params[pIdx].Type.Name)
						pIdx++
					}
				}
				args = append(args, av)
			}
			if len(args) == 0 {
				return defNm, true
			}
			return fmt.Sprintf("(%s %s)", defNm, strings.Join(args, " ")), true
		}
		return "", false
	}
	return "", false
}

type leanFrame struct {
	stmts []Stmt
	ctx   *leanExprCtx
}

func (c *leanExprCtx) structFieldTypeName(base, field string) string {
	if ty, ok := c.varTypes[base]; ok {
		if sd, okS := c.structs[ty.Name]; okS {
			for _, fld := range sd.Fields {
				if fld.Name == field {
					return fld.Type.Name
				}
			}
		}
	}
	return ""
}

// leanLowerStmts translates a pure acyclic Aion statement list into a pure Lean 4 expression
// while preserving exact lexical block scoping at arbitrary nesting depth via an explicit frame stack.
func leanLowerStmts(stmts []Stmt, ctx *leanExprCtx, ind string, branchBudget int) (string, bool) {
	return leanLowerFrames([]leanFrame{{stmts: stmts, ctx: ctx}}, ind, branchBudget)
}

func leanLowerFrames(frames []leanFrame, ind string, branchBudget int) (string, bool) {
	for len(frames) > 0 && len(frames[0].stmts) == 0 {
		frames = frames[1:]
	}
	if len(frames) == 0 {
		return "", false
	}
	top := frames[0]
	st := top.stmts[0]
	rest := top.stmts[1:]
	cur := top.ctx
	outerFrames := frames[1:]

	nextWith := func(nextCtx *leanExprCtx) []leanFrame {
		nf := make([]leanFrame, 0, 1+len(outerFrames))
		nf = append(nf, leanFrame{stmts: rest, ctx: nextCtx})
		nf = append(nf, outerFrames...)
		return nf
	}

	switch s := st.(type) {
	case *GhostBlockStmt:
		return leanLowerFrames(nextWith(cur), ind, branchBudget)
	case *VarDeclStmt:
		if s.Ghost {
			return leanLowerFrames(nextWith(cur), ind, branchBudget)
		}
		val, ok := cur.emitVal(s.Init)
		if !ok {
			return "", false
		}
		var declTy TypeRef
		if s.Type != nil {
			declTy = *s.Type
			val = leanCoerceNarrowInt(s.Init, val, cur.exprIntTypeName(s.Init), declTy.Name)
		} else if cur.file != nil && cur.file.ExprTypes != nil {
			if ty, okT := cur.file.ExprTypes[s.Init]; okT {
				declTy = ty
			}
		}
		childCtx := cur.cloneForScope()
		leanNm := leanSanitizeIdent(s.Name)
		if _, exists := cur.varMap[s.Name]; exists || len(outerFrames) > 0 {
			if childCtx.freshID != nil {
				*childCtx.freshID++
				if len(outerFrames) > 0 {
					leanNm = fmt.Sprintf("%s__b%d", leanNm, *childCtx.freshID)
				} else {
					leanNm = fmt.Sprintf("%s__s%d", leanNm, *childCtx.freshID)
				}
			}
		}
		childCtx.varMap[s.Name] = leanNm
		if declTy.Name != "" {
			childCtx.varTypes[s.Name] = declTy
		}
		body, ok := leanLowerFrames(nextWith(childCtx), ind, branchBudget)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("%slet %s := %s\n%s", ind, leanNm, val, body), true
	case *AssignStmt:
		val, ok := cur.emitVal(s.Value)
		if !ok {
			return "", false
		}
		if dstTy, okT := cur.varTypes[s.Name]; okT {
			val = leanCoerceNarrowInt(s.Value, val, cur.exprIntTypeName(s.Value), dstTy.Name)
		}
		leanNm := cur.resolveVar(s.Name)
		body, ok := leanLowerFrames(nextWith(cur), ind, branchBudget)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("%slet %s := %s\n%s", ind, leanNm, val, body), true
	case *FieldAssignStmt:
		val, ok := cur.emitVal(s.Value)
		if !ok {
			return "", false
		}
		if fldTy := cur.structFieldTypeName(s.Base, s.Field); fldTy != "" {
			val = leanCoerceNarrowInt(s.Value, val, cur.exprIntTypeName(s.Value), fldTy)
		}
		base := cur.resolveVar(s.Base)
		body, ok := leanLowerFrames(nextWith(cur), ind, branchBudget)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("%slet %s := { %s with %s := %s }\n%s", ind, base, base, leanSanitizeIdent(s.Field), val, body), true
	case *ReturnStmt:
		if len(s.Values) > 1 {
			return "", false
		}
		if s.Value == nil {
			if cur.mutParam != "" {
				return fmt.Sprintf("%s%s", ind, cur.resolveVar(cur.mutParam)), true
			}
			return fmt.Sprintf("%s()", ind), true
		}
		rv, ok := cur.emitVal(s.Value)
		if !ok {
			return "", false
		}
		rv = leanCoerceNarrowInt(s.Value, rv, cur.exprIntTypeName(s.Value), cur.retType.Name)
		if cur.mutParam != "" {
			return fmt.Sprintf("%s(%s, %s)", ind, cur.resolveVar(cur.mutParam), rv), true
		}
		return fmt.Sprintf("%s%s", ind, rv), true
	case *IfStmt:
		if branchBudget <= 0 {
			return "", false
		}
		cond, ok := cur.emitProp(s.Cond)
		if !ok {
			return "", false
		}
		tail := nextWith(cur)
		var tFrames, eFrames []leanFrame
		if stmtsAlwaysReturn(s.Then) {
			tFrames = []leanFrame{{stmts: s.Then, ctx: cur.cloneForScope()}}
		} else {
			tFrames = make([]leanFrame, 0, 1+len(tail))
			tFrames = append(tFrames, leanFrame{stmts: s.Then, ctx: cur.cloneForScope()})
			tFrames = append(tFrames, tail...)
		}
		tBody, tok := leanLowerFrames(tFrames, ind+"  ", branchBudget-1)
		if !tok {
			return "", false
		}
		if stmtsAlwaysReturn(s.Else) {
			eFrames = []leanFrame{{stmts: s.Else, ctx: cur.cloneForScope()}}
		} else {
			eFrames = make([]leanFrame, 0, 1+len(tail))
			eFrames = append(eFrames, leanFrame{stmts: s.Else, ctx: cur.cloneForScope()})
			eFrames = append(eFrames, tail...)
		}
		eBody, eok := leanLowerFrames(eFrames, ind+"  ", branchBudget-1)
		if !eok {
			return "", false
		}
		return fmt.Sprintf("%sif %s then\n%s\n%selse\n%s", ind, cond, tBody, ind, eBody), true
	default:
		return "", false
	}
}

// leanLowerSafeProp translates the same pure acyclic statement list into a Lean 4 `Prop`
// asserting that EVERY fixed-width arithmetic operation and callee precondition evaluated
// along any feasible path stays safe, preserving exact lexical scoping via an explicit frame stack.
func leanLowerSafeProp(stmts []Stmt, ctx *leanExprCtx, ind string, branchBudget int) (string, bool) {
	return leanLowerSafeFrames([]leanFrame{{stmts: stmts, ctx: ctx}}, ind, branchBudget)
}

func leanLowerSafeFrames(frames []leanFrame, ind string, branchBudget int) (string, bool) {
	for len(frames) > 0 && len(frames[0].stmts) == 0 {
		frames = frames[1:]
	}
	if len(frames) == 0 {
		return ind + "True", true
	}
	top := frames[0]
	st := top.stmts[0]
	rest := top.stmts[1:]
	cur := top.ctx
	outerFrames := frames[1:]

	nextWith := func(nextCtx *leanExprCtx) []leanFrame {
		nf := make([]leanFrame, 0, 1+len(outerFrames))
		nf = append(nf, leanFrame{stmts: rest, ctx: nextCtx})
		nf = append(nf, outerFrames...)
		return nf
	}

	switch s := st.(type) {
	case *GhostBlockStmt:
		return leanLowerSafeFrames(nextWith(cur), ind, branchBudget)
	case *VarDeclStmt:
		if s.Ghost {
			return leanLowerSafeFrames(nextWith(cur), ind, branchBudget)
		}
		var checks []string
		if !cur.collectExprOverflowProps(s.Init, &checks) {
			return "", false
		}
		val, ok := cur.emitVal(s.Init)
		if !ok {
			return "", false
		}
		var declTy TypeRef
		if s.Type != nil {
			declTy = *s.Type
			val = leanCoerceNarrowInt(s.Init, val, cur.exprIntTypeName(s.Init), declTy.Name)
		} else if cur.file != nil && cur.file.ExprTypes != nil {
			if ty, okT := cur.file.ExprTypes[s.Init]; okT {
				declTy = ty
			}
		}
		childCtx := cur.cloneForScope()
		leanNm := leanSanitizeIdent(s.Name)
		if _, exists := cur.varMap[s.Name]; exists || len(outerFrames) > 0 {
			if childCtx.freshID != nil {
				*childCtx.freshID++
				leanNm = fmt.Sprintf("%s__ov%d", leanNm, *childCtx.freshID)
			}
		}
		childCtx.varMap[s.Name] = leanNm
		if declTy.Name != "" {
			childCtx.varTypes[s.Name] = declTy
		}
		tail, ok := leanLowerSafeFrames(nextWith(childCtx), ind, branchBudget)
		if !ok {
			return "", false
		}
		tailStr := strings.TrimSpace(tail)
		if tailStr == "True" {
			if len(checks) == 0 {
				return ind + "True", true
			}
			return ind + "(" + strings.Join(checks, " ∧ ") + ")", true
		}
		prefix := ""
		if len(checks) > 0 {
			prefix = strings.Join(checks, " ∧ ") + " ∧ "
		}
		return fmt.Sprintf("%s(%s(let %s := %s; %s))", ind, prefix, leanNm, val, tailStr), true
	case *AssignStmt:
		var checks []string
		if !cur.collectExprOverflowProps(s.Value, &checks) {
			return "", false
		}
		val, ok := cur.emitVal(s.Value)
		if !ok {
			return "", false
		}
		if dstTy, okT := cur.varTypes[s.Name]; okT {
			val = leanCoerceNarrowInt(s.Value, val, cur.exprIntTypeName(s.Value), dstTy.Name)
		}
		leanNm := cur.resolveVar(s.Name)
		tail, ok := leanLowerSafeFrames(nextWith(cur), ind, branchBudget)
		if !ok {
			return "", false
		}
		tailStr := strings.TrimSpace(tail)
		if tailStr == "True" {
			if len(checks) == 0 {
				return ind + "True", true
			}
			return ind + "(" + strings.Join(checks, " ∧ ") + ")", true
		}
		prefix := ""
		if len(checks) > 0 {
			prefix = strings.Join(checks, " ∧ ") + " ∧ "
		}
		return fmt.Sprintf("%s(%s(let %s := %s; %s))", ind, prefix, leanNm, val, tailStr), true
	case *FieldAssignStmt:
		var checks []string
		if !cur.collectExprOverflowProps(s.Value, &checks) {
			return "", false
		}
		val, ok := cur.emitVal(s.Value)
		if !ok {
			return "", false
		}
		if fldTy := cur.structFieldTypeName(s.Base, s.Field); fldTy != "" {
			val = leanCoerceNarrowInt(s.Value, val, cur.exprIntTypeName(s.Value), fldTy)
		}
		base := cur.resolveVar(s.Base)
		tail, ok := leanLowerSafeFrames(nextWith(cur), ind, branchBudget)
		if !ok {
			return "", false
		}
		tailStr := strings.TrimSpace(tail)
		if tailStr == "True" {
			if len(checks) == 0 {
				return ind + "True", true
			}
			return ind + "(" + strings.Join(checks, " ∧ ") + ")", true
		}
		prefix := ""
		if len(checks) > 0 {
			prefix = strings.Join(checks, " ∧ ") + " ∧ "
		}
		return fmt.Sprintf("%s(%s(let %s := { %s with %s := %s }; %s))", ind, prefix, base, base, leanSanitizeIdent(s.Field), val, tailStr), true
	case *ReturnStmt:
		if len(s.Values) > 1 {
			return "", false
		}
		var checks []string
		if s.Value != nil {
			if !cur.collectExprOverflowProps(s.Value, &checks) {
				return "", false
			}
		}
		if len(checks) == 0 {
			return ind + "True", true
		}
		return ind + "(" + strings.Join(checks, " ∧ ") + ")", true
	case *IfStmt:
		if branchBudget <= 0 {
			return "", false
		}
		var condChecks []string
		if !cur.collectExprOverflowProps(s.Cond, &condChecks) {
			return "", false
		}
		cond, ok := cur.emitProp(s.Cond)
		if !ok {
			return "", false
		}
		tail := nextWith(cur)
		var tFrames, eFrames []leanFrame
		if stmtsAlwaysReturn(s.Then) {
			tFrames = []leanFrame{{stmts: s.Then, ctx: cur.cloneForScope()}}
		} else {
			tFrames = make([]leanFrame, 0, 1+len(tail))
			tFrames = append(tFrames, leanFrame{stmts: s.Then, ctx: cur.cloneForScope()})
			tFrames = append(tFrames, tail...)
		}
		tProp, tok := leanLowerSafeFrames(tFrames, ind, branchBudget-1)
		if !tok {
			return "", false
		}
		if stmtsAlwaysReturn(s.Else) {
			eFrames = []leanFrame{{stmts: s.Else, ctx: cur.cloneForScope()}}
		} else {
			eFrames = make([]leanFrame, 0, 1+len(tail))
			eFrames = append(eFrames, leanFrame{stmts: s.Else, ctx: cur.cloneForScope()})
			eFrames = append(eFrames, tail...)
		}
		eProp, eok := leanLowerSafeFrames(eFrames, ind, branchBudget-1)
		if !eok {
			return "", false
		}
		tStr := strings.TrimSpace(tProp)
		eStr := strings.TrimSpace(eProp)
		var branchStr string
		switch {
		case tStr == "True" && eStr == "True":
			if len(condChecks) == 0 {
				return ind + "True", true
			}
			return ind + "(" + strings.Join(condChecks, " ∧ ") + ")", true
		case tStr == "True":
			branchStr = fmt.Sprintf("(¬(%s) → %s)", cond, eStr)
		case eStr == "True":
			branchStr = fmt.Sprintf("(%s → %s)", cond, tStr)
		default:
			branchStr = fmt.Sprintf("((%s → %s) ∧ (¬(%s) → %s))", cond, tStr, cond, eStr)
		}
		if len(condChecks) > 0 {
			return fmt.Sprintf("%s(%s ∧ %s)", ind, strings.Join(condChecks, " ∧ "), branchStr), true
		}
		return ind + branchStr, true
	default:
		return "", false
	}
}

func stmtsAlwaysReturn(ss []Stmt) bool {
	for _, st := range ss {
		switch s := st.(type) {
		case *ReturnStmt:
			return true
		case *IfStmt:
			if len(s.Else) > 0 && stmtsAlwaysReturn(s.Then) && stmtsAlwaysReturn(s.Else) {
				return true
			}
		}
	}
	return false
}

func leanExprOf(ex Expr) string {
	if ex == nil {
		return "True"
	}
	switch x := ex.(type) {
	case *IntLitExpr:
		if x.Val < 0 {
			return fmt.Sprintf("(%d)", x.Val)
		}
		return fmt.Sprintf("%d", x.Val)
	case *BoolLitExpr:
		if x.Val {
			return "true"
		}
		return "false"
	case *IdentExpr:
		return leanSanitizeIdent(x.Name)
	case *FieldExpr:
		return fmt.Sprintf("%s.%s", leanExprOf(x.X), leanSanitizeIdent(x.Field))
	case *UnaryExpr:
		if x.Op == "!" {
			return fmt.Sprintf("(¬ %s)", leanExprOf(x.X))
		}
		return fmt.Sprintf("(- %s)", leanExprOf(x.X))
	case *BinaryExpr:
		l := leanExprOf(x.Left)
		r := leanExprOf(x.Right)
		switch x.Op {
		case "&&":
			return fmt.Sprintf("(%s ∧ %s)", l, r)
		case "||":
			return fmt.Sprintf("(%s ∨ %s)", l, r)
		case "==>":
			return fmt.Sprintf("(%s → %s)", l, r)
		case "==":
			return fmt.Sprintf("(%s = %s)", l, r)
		case "!=":
			return fmt.Sprintf("(%s ≠ %s)", l, r)
		default:
			return fmt.Sprintf("(%s %s %s)", l, x.Op, r)
		}
	case *CallExpr:
		if x.Callee == "old" && len(x.Args) == 1 {
			return leanExprOf(x.Args[0].Expr)
		}
		if x.Callee == "len" && len(x.Args) == 1 {
			return fmt.Sprintf("((%s).length : Int)", leanExprOf(x.Args[0].Expr))
		}
		args := make([]string, 0, len(x.Args))
		for _, a := range x.Args {
			args = append(args, leanExprOf(a.Expr))
		}
		if len(args) == 0 {
			return leanSanitizeIdent(x.Callee)
		}
		return fmt.Sprintf("(%s %s)", leanSanitizeIdent(x.Callee), strings.Join(args, " "))
	default:
		return "True"
	}
}

type leanExportSummary struct {
	ManifestPath string
	ProvedCount  int
	SorryCount   int
	SkippedCount int
}

// exportLeanFile generates a Lean 4 proof file AND a companion `.lean-manifest.json`.
// For every function in the pure linear fragment, it emits an executable Lean 4 `def`,
// a real zero-`sorry` `theorem ... := by ...` proved by Lean 4 core (`dsimp`/`split`/`omega`/`decide`,
// ZERO Mathlib), and `#print axioms <thm>`, recording `"proof_status": "proved_no_sorry"`.
func exportLeanFile(f *File, outLeanPath string) (string, error) {
	sum, err := exportLeanFileWithOptions(f, outLeanPath, false)
	if err != nil {
		return "", err
	}
	return sum.ManifestPath, nil
}

func exportLeanFileWithOptions(f *File, outLeanPath string, onlyProved bool) (*leanExportSummary, error) {
	if err := os.MkdirAll(filepath.Dir(outLeanPath), 0o755); err != nil {
		return nil, err
	}
	structs := map[string]*StructDecl{}
	pureStructs := map[string]*StructDecl{}
	for _, sd := range f.Structs {
		if sd.Imported {
			continue
		}
		structs[sd.Name] = sd
		isPure := true
		for _, fld := range sd.Fields {
			if !isViperIntType(fld.Type.Name) && fld.Type.Name != "bool" {
				isPure = false
				break
			}
		}
		if isPure {
			pureStructs[sd.Name] = sd
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "/-!\n  Auto-generated Lean 4 proofs exported by Aion (`--export-lean`).\n")
	fmt.Fprintf(&b, "  Source: %s | Package: %s\n", f.Path, f.Package)
	fmt.Fprintf(&b, "  Zero Mathlib dependency — independently checkable with `lean %s`.\n-/\n\n", filepath.Base(outLeanPath))
	fmt.Fprintf(&b, "set_option maxRecDepth 2000\n\n")
	ns := "AionProofs"
	if f.Package != "" {
		ns = "Aion_" + viperSanitizeRaw(f.Package)
	}
	fmt.Fprintf(&b, "namespace %s\n\n", ns)

	emittedStructs := map[string]bool{}
	for _, sd := range f.Structs {
		if sd.Imported {
			continue
		}
		canEmitStruct := true
		for _, fld := range sd.Fields {
			if !leanTypeSupportedForSkeleton(fld.Type, structs) {
				canEmitStruct = false
				break
			}
		}
		if !canEmitStruct {
			continue
		}
		emittedStructs[sd.Name] = true
		sname := leanSanitizeIdent(sd.Name)
		fmt.Fprintf(&b, "structure %s where\n", sname)
		for _, fld := range sd.Fields {
			fmt.Fprintf(&b, "  %s : %s\n", leanSanitizeIdent(fld.Name), leanTypeOf(fld.Type))
		}
		fmt.Fprintf(&b, "  deriving Repr, DecidableEq\n\n")
		if len(sd.Invariants) > 0 {
			invCtx := &leanExprCtx{
				structs:     structs,
				pureStructs: pureStructs,
				varTypes:    map[string]TypeRef{sd.Invariants[0].Binder: {Name: sd.Name}},
			}
			var clauses []string
			binder := leanSanitizeIdent(sd.Invariants[0].Binder)
			for _, inv := range sd.Invariants {
				if p, ok := invCtx.emitProp(inv.Expr); ok {
					clauses = append(clauses, p)
				} else {
					clauses = append(clauses, leanExprOf(inv.Expr))
				}
			}
			fmt.Fprintf(&b, "def %s_inv (%s : %s) : Prop :=\n  %s\n\n",
				sname, binder, sname, strings.Join(clauses, " ∧ "))
		}
	}

	type manifestPremise struct {
		Name        string `json:"name"`
		LeanTheorem string `json:"lean_theorem"`
		ProofStatus string `json:"proof_status"` // "proved_no_sorry" | "skeleton_sorry"
		SHA256      string `json:"sha256"`
	}
	var premises []manifestPremise
	var skipped []string
	defNames := map[string]string{}
	provedFns := map[string]*FnDecl{}
	provedCnt := 0
	sorryCnt := 0

	for _, fn := range f.Funcs {
		if fn.Imported || fn.ExternABI != "" || fn.Ghost || len(fn.Contracts) == 0 {
			continue
		}
		var reqExprs, ensExprs []Expr
		for _, ct := range fn.Contracts {
			switch ct.Kind {
			case "requires":
				reqExprs = append(reqExprs, ct.Expr)
			case "ensures":
				ensExprs = append(ensExprs, ct.Expr)
			case "preserves":
				reqExprs = append(reqExprs, ct.Expr)
				ensExprs = append(ensExprs, ct.Expr)
			}
		}
		if len(ensExprs) == 0 {
			continue
		}

		leanFnName := leanSanitizeIdent(fn.Name)
		thmName := leanFnName + "_spec"

		// Check if fn is eligible for executable `def` + real zero-`sorry` Lean 4 proof!
		canProve := len(fn.RetTypes) <= 1 && (fn.RetType.Name == "" || fn.RetType.Name == "void" || leanTypeSupportedForDef(fn.RetType, pureStructs))
		mutParamName := ""
		mutParamStruct := ""
		varTypes := map[string]TypeRef{}
		for _, p := range fn.Params {
			if p.Ghost {
				continue
			}
			varTypes[p.Name] = p.Type
			if !leanTypeSupportedForDef(p.Type, pureStructs) {
				canProve = false
			}
			if p.Mode == ModeMut {
				if _, isStruct := pureStructs[p.Type.Name]; isStruct && mutParamName == "" {
					mutParamName = p.Name
					mutParamStruct = p.Type.Name
				} else {
					canProve = false
				}
			}
		}
		if fn.RetType.Name != "" && fn.RetType.Name != "void" {
			varTypes["result"] = fn.RetType
		}

		if canProve {
			fid := 0
			initVarMap := map[string]string{}
			for _, p := range fn.Params {
				if !p.Ghost {
					initVarMap[p.Name] = leanSanitizeIdent(p.Name)
				}
			}
			ctx := &leanExprCtx{
				file:        f,
				structs:     structs,
				pureStructs: pureStructs,
				defNames:    defNames,
				provedFns:   provedFns,
				varTypes:    varTypes,
				varMap:      initVarMap,
				freshID:     &fid,
				mutParam:    mutParamName,
				retType:     fn.RetType,
			}
			bodyExpr, bodyOK := leanLowerStmts(fn.Body, ctx, "  ", 6)
			ovfProp, ovfOK := leanLowerSafeProp(fn.Body, ctx.cloneForScope(), "", 6)
			if bodyOK && ovfOK {
				var reqProps, ensProps []string
				contractsOK := true
				for _, r := range reqExprs {
					rp, ok := ctx.emitProp(r)
					if !ok {
						contractsOK = false
						break
					}
					reqProps = append(reqProps, rp)
				}
				ctx.inEnsures = true
				var ensOvfProps []string
				for _, e := range ensExprs {
					if !ctx.collectExprOverflowProps(e, &ensOvfProps) {
						contractsOK = false
						break
					}
					ep, ok := ctx.emitProp(e)
					if !ok {
						contractsOK = false
						break
					}
					ensProps = append(ensProps, ep)
				}
				ctx.inEnsures = false
				if strings.TrimSpace(ovfProp) != "" && strings.TrimSpace(ovfProp) != "True" {
					ensProps = append(ensProps, strings.TrimSpace(ovfProp))
				}
				ensProps = append(ensProps, ensOvfProps...)

				if contractsOK {
					var paramDecls []string
					var paramApps []string
					var invHyps []string
					var dsimpNames []string
					dsimpNames = append(dsimpNames, leanFnName)
					seenDsimp := map[string]bool{leanFnName: true}
					// Unfold any previously exported pure helper definitions referenced by this function
					// (e.g. `vote_strictly_newer`, `is_supermajority`) so the Lean 4 kernel discharges
					// composed state-machine proofs with zero `sorry`.
					var helperNames []string
					for _, hn := range defNames {
						if !seenDsimp[hn] {
							helperNames = append(helperNames, hn)
						}
					}
					sort.Strings(helperNames)
					for _, hn := range helperNames {
						if strings.Contains(bodyExpr, hn) || strings.Contains(strings.Join(ensProps, " "), hn) || strings.Contains(strings.Join(reqProps, " "), hn) {
							dsimpNames = append(dsimpNames, hn)
							seenDsimp[hn] = true
						}
					}
					seenInv := map[string]bool{}
					for _, p := range fn.Params {
						if p.Ghost {
							continue
						}
						pn := leanSanitizeIdent(p.Name)
						paramDecls = append(paramDecls, fmt.Sprintf("(%s : %s)", pn, leanTypeOf(p.Type)))
						paramApps = append(paramApps, pn)
						// Exact fixed-width integer domain bounds for all scalar parameters.
						if bprop, okB := leanIntBoundsProp(p.Type.Name, pn); okB {
							invHyps = append(invHyps, fmt.Sprintf("(h_bounds_%s : %s)", pn, bprop))
						}
						if sd, ok := pureStructs[p.Type.Name]; ok {
							for _, fld := range sd.Fields {
								if bprop, okB := leanIntBoundsProp(fld.Type.Name, pn+"."+leanSanitizeIdent(fld.Name)); okB {
									invHyps = append(invHyps, fmt.Sprintf("(h_bounds_%s_%s : %s)", pn, leanSanitizeIdent(fld.Name), bprop))
								}
							}
						}
						if sd, ok := pureStructs[p.Type.Name]; ok && len(sd.Invariants) > 0 {
							invFn := leanSanitizeIdent(sd.Name) + "_inv"
							invHyps = append(invHyps, fmt.Sprintf("(h_inv_%s : %s %s)", pn, invFn, pn))
							if !seenInv[invFn] {
								seenInv[invFn] = true
								dsimpNames = append(dsimpNames, invFn)
							}
						}
					}
					allEnsStr := strings.Join(ensProps, " ")
					var invNames []string
					for _, sd := range pureStructs {
						if len(sd.Invariants) > 0 {
							invNames = append(invNames, leanSanitizeIdent(sd.Name)+"_inv")
						}
					}
					sort.Strings(invNames)
					for _, invFn := range invNames {
						if !seenInv[invFn] && strings.Contains(allEnsStr, invFn) {
							seenInv[invFn] = true
							dsimpNames = append(dsimpNames, invFn)
						}
					}

					retTy := leanTypeOf(fn.RetType)
					defRetTy := retTy
					if mutParamName != "" {
						stTy := leanSanitizeIdent(mutParamStruct)
						if fn.RetType.Name == "" || fn.RetType.Name == "void" {
							defRetTy = stTy
						} else {
							defRetTy = fmt.Sprintf("%s × %s", stTy, retTy)
						}
					}

					var block strings.Builder
					fmt.Fprintf(&block, "def %s %s : %s :=\n%s\n\n",
						leanFnName, strings.Join(paramDecls, " "), defRetTy, bodyExpr)

					fmt.Fprintf(&block, "theorem %s %s", thmName, strings.Join(paramDecls, " "))
					for _, ih := range invHyps {
						fmt.Fprintf(&block, "\n    %s", ih)
					}
					if len(reqProps) > 0 {
						fmt.Fprintf(&block, "\n    (h_pre : %s)", strings.Join(reqProps, " ∧ "))
					}
					app := leanFnName
					if len(paramApps) > 0 {
						app = leanFnName + " " + strings.Join(paramApps, " ")
					}
					if mutParamName != "" {
						mp := leanSanitizeIdent(mutParamName)
						if sd, ok := pureStructs[mutParamStruct]; ok && len(sd.Invariants) > 0 {
							invFn := leanSanitizeIdent(sd.Name) + "_inv"
							ensProps = append(ensProps, fmt.Sprintf("%s %s_post", invFn, mp))
						}
						if fn.RetType.Name == "" || fn.RetType.Name == "void" {
							fmt.Fprintf(&block, " :\n    let %s_post := %s\n    %s := by\n",
								mp, app, strings.Join(ensProps, " ∧ "))
						} else {
							fmt.Fprintf(&block, " :\n    let __res := %s\n    let %s_post := __res.1\n    let result := __res.2\n    %s := by\n",
								app, mp, strings.Join(ensProps, " ∧ "))
						}
					} else {
						fmt.Fprintf(&block, " :\n    let result := %s\n    %s := by\n",
							app, strings.Join(ensProps, " ∧ "))
					}
					fmt.Fprintf(&block, "  unfold %s\n", leanFnName)
					fmt.Fprintf(&block, "  repeat (split <;> try dsimp only at *)\n")
					fmt.Fprintf(&block, "  all_goals try dsimp only [%s] at *\n", strings.Join(dsimpNames, ", "))
					fmt.Fprintf(&block, "  all_goals repeat (first | trivial | omega | decide | (split <;> try dsimp only at *) | intro _ | apply And.intro | (simp_all <;> omega))\n\n")
					fmt.Fprintf(&block, "#print axioms %s\n\n", thmName)

					stmt := block.String()
					b.WriteString(stmt)
					defNames[fn.Name] = leanFnName
					provedFns[fn.Name] = fn
					provedCnt++

					h := sha256.Sum256([]byte(stmt))
					premises = append(premises, manifestPremise{
						Name:        fn.Name,
						LeanTheorem: ns + "." + thmName,
						ProofStatus: "proved_no_sorry",
						SHA256:      hex.EncodeToString(h[:]),
					})
					continue
				}
			}
		}

		// Fallback: outside the pure linear Lean 4 fragment (e.g. interface dispatch, closures,
		// nonlinear multiplication, loops, or slices/maps — verified by Viper Silicon/Carbon).
		sigValid := len(fn.RetTypes) <= 1 && leanTypeSupportedForSkeleton(fn.RetType, structs)
		for _, p := range fn.Params {
			if !leanTypeSupportedForSkeleton(p.Type, structs) {
				sigValid = false
			}
		}
		if onlyProved || !sigValid {
			fmt.Fprintf(&b, "-- Skipped (outside pure linear Lean 4 fragment; verified by Viper Silicon/Carbon): %s\n\n", fn.Name)
			skipped = append(skipped, fn.Name)
			continue
		}

		// Valid Lean signature when skeletons are allowed: emit honest `skeleton_sorry`!
		var params []string
		for _, p := range fn.Params {
			params = append(params, fmt.Sprintf("(%s : %s)", leanSanitizeIdent(p.Name), leanTypeOf(p.Type)))
		}
		var reqs, enss []string
		for _, r := range reqExprs {
			reqs = append(reqs, leanExprOf(r))
		}
		for _, e := range ensExprs {
			enss = append(enss, leanExprOf(e))
		}
		retTy := leanTypeOf(fn.RetType)
		var sig strings.Builder
		fmt.Fprintf(&sig, "theorem %s %s (result : %s)", thmName, strings.Join(params, " "), retTy)
		if len(reqs) > 0 {
			fmt.Fprintf(&sig, "\n    (h_pre : %s)", strings.Join(reqs, " ∧ "))
		}
		fmt.Fprintf(&sig, " :\n    %s := by\n  sorry\n\n", strings.Join(enss, " ∧ "))
		stmt := sig.String()
		b.WriteString(stmt)
		sorryCnt++

		h := sha256.Sum256([]byte(stmt))
		premises = append(premises, manifestPremise{
			Name:        fn.Name,
			LeanTheorem: ns + "." + thmName,
			ProofStatus: "skeleton_sorry",
			SHA256:      hex.EncodeToString(h[:]),
		})
	}
	fmt.Fprintf(&b, "end %s\n", ns)

	if err := os.WriteFile(outLeanPath, []byte(b.String()), 0o644); err != nil {
		return nil, err
	}

	manifestPath := strings.TrimSuffix(outLeanPath, filepath.Ext(outLeanPath)) + ".lean-manifest.json"
	manifestDoc := struct {
		Source       string            `json:"source"`
		LeanFile     string            `json:"lean_file"`
		ProvedCount  int               `json:"proved_count"`
		SorryCount   int               `json:"sorry_count"`
		SkippedCount int               `json:"skipped_count"`
		Premises     []manifestPremise `json:"premises"`
		Skipped      []string          `json:"skipped,omitempty"`
		Axioms       []string          `json:"axioms"`
	}{
		Source:       f.Path,
		LeanFile:     outLeanPath,
		ProvedCount:  provedCnt,
		SorryCount:   sorryCnt,
		SkippedCount: len(skipped),
		Premises:     premises,
		Skipped:      skipped,
		Axioms:       []string{},
	}
	mb, err := json.MarshalIndent(manifestDoc, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(manifestPath, append(mb, '\n'), 0o644); err != nil {
		return nil, err
	}
	return &leanExportSummary{
		ManifestPath: manifestPath,
		ProvedCount:  provedCnt,
		SorryCount:   sorryCnt,
		SkippedCount: len(skipped),
	}, nil
}

// verifyLeanFile runs the real Lean 4 kernel (`lean <path>`) and fails closed on ANY
// non-zero exit code, missing theorem, or `sorry` / `sorryAx` usage.
func verifyLeanFile(leanPath, explicitLeanBin string) (string, error) {
	leanBin, _ := findLeanBinary(explicitLeanBin)
	if leanBin == "" {
		return "", fmt.Errorf("E311_VIPER_LEAN_FAILED: Lean 4 compiler not found (run `aionc viper-setup --lean` or set AION_LEAN)")
	}
	raw, err := os.ReadFile(leanPath)
	if err != nil {
		return "", fmt.Errorf("E311_VIPER_LEAN_FAILED: read %s: %w", leanPath, err)
	}
	src := string(raw)
	if !strings.Contains(src, "theorem ") {
		return "", fmt.Errorf("E311_VIPER_LEAN_FAILED: %s contains 0 Lean 4 theorems to verify", leanPath)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, leanBin, leanPath)
	outBytes, runErr := cmd.CombinedOutput()
	outStr := strings.TrimSpace(string(outBytes))
	if runErr != nil {
		return outStr, fmt.Errorf("E311_VIPER_LEAN_FAILED: Lean 4 kernel rejected %s: %v\n%s", leanPath, runErr, outStr)
	}
	if strings.Contains(outStr, "declaration uses 'sorry'") || strings.Contains(outStr, "sorryAx") {
		return outStr, fmt.Errorf("E311_VIPER_LEAN_FAILED: Lean 4 kernel reported incomplete proof (`sorry` / `sorryAx`) in %s:\n%s", leanPath, outStr)
	}
	return outStr, nil
}
