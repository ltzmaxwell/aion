package viperemit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	Files          []string
	Skipped        []string
	Untranslatable []exportSkip
}

// exportSkip names a function left out of an export and why.
type exportSkip struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// untranslatableErr makes the command fail when a promise could not be written in the target
// language. Functions whose body is outside the supported subset are only listed as skipped.
func untranslatableErr(target string, skips []exportSkip) error {
	if len(skips) == 0 {
		return nil
	}
	parts := make([]string, len(skips))
	for i, s := range skips {
		parts[i] = s.Name + " (" + s.Reason + ")"
	}
	return fmt.Errorf("E311_EXPORT_UNTRANSLATABLE: %s export left out %d function(s) whose promises it cannot state: %s",
		target, len(skips), sourceNames(strings.Join(parts, "; ")))
}

// exportComment makes s safe inside a one-line comment and a Lean block comment.
func exportComment(s string) string {
	return strings.NewReplacer("\n", " ", "\r", " ", "-/", "- /", "/-", "/ -").Replace(sourceNames(s))
}

// uniqueNames hands out names that are not in use yet.
type uniqueNames map[string]bool

func (u uniqueNames) pick(base string) string {
	nm := base
	for i := 2; u[nm]; i++ {
		nm = fmt.Sprintf("%s__%d", base, i)
	}
	u[nm] = true
	return nm
}

func (u uniqueNames) clone() uniqueNames {
	cp := make(uniqueNames, len(u))
	for k := range u {
		cp[k] = true
	}
	return cp
}

func smtIntBoundsExpr(varName, tyName string) string {
	switch tyName {
	case "i8":
		return fmt.Sprintf("(and (<= (- 128) %s) (<= %s 127))", varName, varName)
	case "u8":
		return fmt.Sprintf("(and (<= 0 %s) (<= %s 255))", varName, varName)
	case "i16":
		return fmt.Sprintf("(and (<= (- 32768) %s) (<= %s 32767))", varName, varName)
	case "u16":
		return fmt.Sprintf("(and (<= 0 %s) (<= %s 65535))", varName, varName)
	case "i32":
		return fmt.Sprintf("(and (<= (- 2147483648) %s) (<= %s 2147483647))", varName, varName)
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
	size     *int // text written so far for this function, shared by all paths
}

// smtMaxSize bounds the text written for one function: a variable stands for its whole formula
// and each branch doubles the paths, so a short body can need more memory than there is.
const smtMaxSize = 256 << 20

// grow counts n more bytes and reports whether the function still fits.
func (e *smtEnv) grow(n int) bool {
	*e.size += n
	return *e.size <= smtMaxSize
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
		size:     e.size,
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
	if e.file != nil && e.file.Meaning != nil {
		if am := e.file.Meaning.Arith[ex]; am != nil && isViperIntType(am.IntType) {
			return am.IntType
		}
		if cx, ok := ex.(*CallExpr); ok {
			if cm := e.file.Meaning.Casts[cx]; cm != nil && isViperIntType(cm.DstType) {
				return cm.DstType
			}
		}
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
			am := e.file.Meaning.Arith[x]
			if am == nil {
				return false
			}
			if am.Mode == ArithChecked && am.OverflowCheck != nil {
				val, ok := e.evalExpr(x, useOld)
				if !ok {
					return false
				}
				if bnd := smtIntBoundsExpr(val, am.IntType); bnd != "" {
					*checks = append(*checks, bnd)
				}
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
		switch x.Op {
		case "+", "-", "*", "/", "%":
			am := e.file.Meaning.Arith[x]
			if am == nil {
				return false
			}
			if am.DivZeroCheck != nil {
				rStr, rok := e.evalExpr(x.Right, useOld)
				if !rok {
					return false
				}
				*checks = append(*checks, fmt.Sprintf("(not (= %s 0))", rStr))
			}
			if am.Mode == ArithChecked && am.OverflowCheck != nil {
				if x.Op == "/" && isViperSignedInt(am.IntType) {
					lStr, lok := e.evalExpr(x.Left, useOld)
					rStr, rok := e.evalExpr(x.Right, useOld)
					if !lok || !rok {
						return false
					}
					*checks = append(*checks, fmt.Sprintf("(not (and (= %s %s) (= %s (- 1))))", lStr, smtIntMinExpr(am.IntType), rStr))
				}
				val, ok := e.evalExpr(x, useOld)
				if !ok {
					return false
				}
				if bnd := smtIntBoundsExpr(val, am.IntType); bnd != "" {
					*checks = append(*checks, bnd)
				}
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
		if cm := e.file.Meaning.Casts[x]; cm != nil && len(x.Args) == 1 {
			if cm.Mode == CastFloatToIntZero || !isViperIntType(cm.DstType) {
				return false
			}
			if !e.collectOverflowChecks(x.Args[0].Expr, useOld, checks) {
				return false
			}
			if cm.Mode == CastExactFit {
				v, ok := e.evalExpr(x.Args[0].Expr, useOld)
				if !ok {
					return false
				}
				if bnd := smtIntBoundsExpr(v, cm.DstType); bnd != "" {
					*checks = append(*checks, bnd)
				}
			}
			return true
		}
		return false
	}
	return true
}

func (e *smtEnv) evalExpr(ex Expr, useOld bool) (string, bool) {
	s, ok := e.evalTerm(ex, useOld)
	if !ok || !e.grow(len(s)) {
		return "", false
	}
	return s, true
}

func (e *smtEnv) evalTerm(ex Expr, useOld bool) (string, bool) {
	if ex == nil {
		return "", false
	}
	switch x := ex.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			return strconv.FormatUint(x.UVal, 10), true
		}
		if x.Val < 0 {
			return fmt.Sprintf("(- %s)", strconv.FormatInt(x.Val, 10)[1:]), true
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
		if cm := e.file.Meaning.Casts[x]; cm != nil && len(x.Args) == 1 && isViperIntType(cm.DstType) && cm.Mode != CastFloatToIntZero {
			v, ok := e.evalExpr(x.Args[0].Expr, useOld)
			if !ok {
				return "", false
			}
			if cm.Mode == CastIntWidening || cm.Mode == CastExactFit {
				return v, true
			}
			return smtCoerceNarrowInt(x.Args[0].Expr, v, cm.SrcType, cm.DstType), true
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
	if !env.grow(1024) { // the copies below
		return nil, nil, false
	}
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

// emitFnSMT2 writes the query for fn. ok is false when fn is left out; then untranslatable is set
// if its body is supported but one of its promises is not.
func emitFnSMT2(f *File, fn *FnDecl, structs map[string]*StructDecl, funcs map[string]*FnDecl) (smt string, untranslatable string, ok bool) {
	if fn.Imported || fn.ExternABI != "" || fn.Ghost || len(fn.RetTypes) > 1 {
		return "", "", false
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
		return "", "", false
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
		size:     new(int),
	}
	defer func() {
		if !ok && *env.size > smtMaxSize {
			untranslatable = "its formula is too large"
		}
	}()

	var b strings.Builder
	b.WriteString(smtExportHeader)
	fmt.Fprintf(&b, "; Source: %s | Function: %s\n", exportComment(f.Path), fn.Name)
	fmt.Fprintf(&b, "; Verify independently: z3 %s.smt2  (expected: unsat)\n", fn.Name)
	fmt.Fprintf(&b, "(set-logic ALL)\n\n")

	var entryInvs []string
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
					return "", "", false
				}
				sym := fmt.Sprintf("p_%s.%s", p.Name, fld.Name) // no source name contains a dot
				fmt.Fprintf(&b, "(declare-const %s %s)\n", sym, fsort)
				if bnd := smtIntBoundsExpr(sym, fld.Type.Name); bnd != "" {
					fmt.Fprintf(&b, "(assert %s)\n", bnd)
				}
				key := p.Name + "." + fld.Name
				env.vars[key] = sym
				env.oldVars[key] = sym
			}
			env.varTypes[p.Name] = p.Type
			for _, inv := range sd.Invariants {
				ie, invOK := env.structInvariant(sd, inv, p.Name, nil)
				if !invOK {
					untranslatable = "invariant of " + sd.Name
				}
				entryInvs = append(entryInvs, ie)
			}
		} else {
			return "", "", false
		}
	}

	paths, falls, ok := execSMTStmts(fn.Body, env, nil, nil)
	if !ok {
		return "", "", false
	}
	if len(falls) > 0 {
		if fn.RetType.Name != "" && fn.RetType.Name != "void" {
			return "", "", false
		}
		paths = append(paths, falls...)
	}
	if len(paths) == 0 {
		return "", "", false
	}
	if untranslatable != "" {
		return "", untranslatable, false
	}
	for _, ie := range entryInvs {
		fmt.Fprintf(&b, "(assert %s)\n", ie)
	}
	for _, r := range reqs {
		rs, ok := env.evalExpr(r, false)
		if !ok {
			return "", "a requires clause", false
		}
		fmt.Fprintf(&b, "(assert %s)\n", rs)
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
				return "", "an ensures clause", false
			}
			es, ok := pEnv.evalExpr(en, false)
			if !ok {
				return "", "an ensures clause", false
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
					ie, invOK := pEnv.structInvariant(sd, inv, param.Name, &posts)
					if !invOK {
						return "", "invariant of " + sd.Name, false
					}
					posts = append(posts, ie)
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
		if !env.grow(len(violations[len(violations)-1])) {
			return "", "", false
		}
	}

	fmt.Fprintf(&b, "\n; Negated verification condition (UNSAT proves all postconditions hold on all paths)\n")
	if len(violations) == 1 {
		fmt.Fprintf(&b, "(assert %s)\n", violations[0])
	} else {
		fmt.Fprintf(&b, "(assert (or %s))\n", strings.Join(violations, "\n            "))
	}
	fmt.Fprintf(&b, "(check-sat)\n")
	return b.String(), "", true
}

// structInvariant evaluates one invariant of sd on the struct variable nm; the overflow checks of
// the invariant itself are added to checks when given.
func (e *smtEnv) structInvariant(sd *StructDecl, inv StructInvariant, nm string, checks *[]string) (string, bool) {
	invEnv := e.clone()
	invEnv.vars = map[string]string{}
	invEnv.varTypes = map[string]TypeRef{inv.Binder: {Name: sd.Name}}
	for _, fld := range sd.Fields {
		invEnv.vars[inv.Binder+"."+fld.Name] = e.vars[nm+"."+fld.Name]
	}
	if checks != nil && !invEnv.collectOverflowChecks(inv.Expr, false, checks) {
		return "", false
	}
	return invEnv.evalExpr(inv.Expr, false)
}

// exportSMT2Dir writes one standalone `.smt2` VC file per encodable contracted function in f.
func exportSMT2Dir(f *File, outDir string) (*smtExportResult, error) {
	if _, err := requireMeaning(f, "export-smt2"); err != nil {
		return nil, err
	}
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
	fileNames := uniqueNames{}
	for _, fn := range f.Funcs {
		if fn.Imported || fn.ExternABI != "" || fn.Ghost {
			continue
		}
		// Compared in lower case, because some file systems ignore case.
		base := fn.Name
		for i := 2; fileNames[strings.ToLower(base)]; i++ {
			base = fmt.Sprintf("%s__%d", fn.Name, i)
		}
		fileNames[strings.ToLower(base)] = true
		outPath := filepath.Join(outDir, base+".smt2")
		smt, untranslatable, ok := emitFnSMT2(f, fn, structs, funcs)
		if !ok {
			if len(fn.Contracts) > 0 {
				res.Skipped = append(res.Skipped, fn.Name)
			}
			if untranslatable != "" {
				res.Untranslatable = append(res.Untranslatable, exportSkip{fn.Name, untranslatable})
			}
			// A file from an earlier export must not stand for a function that is skipped now.
			if old, err := os.ReadFile(outPath); err == nil && strings.HasPrefix(string(old), smtExportHeader) {
				if err := os.Remove(outPath); err != nil {
					return nil, err
				}
			}
			continue
		}
		if err := os.WriteFile(outPath, []byte(smt), 0o644); err != nil {
			return nil, err
		}
		res.Files = append(res.Files, outPath)
	}
	sort.Strings(res.Files)
	sort.Strings(res.Skipped)
	doc := struct {
		Source         string       `json:"source"`
		Exported       []string     `json:"exported"`
		Skipped        []string     `json:"skipped,omitempty"`
		Untranslatable []exportSkip `json:"untranslatable,omitempty"`
	}{Source: f.Path, Exported: []string{}, Skipped: res.Skipped, Untranslatable: res.Untranslatable}
	for _, p := range res.Files {
		doc.Exported = append(doc.Exported, filepath.Base(p))
	}
	mb, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(outDir, "smt2-manifest.json"), append(mb, '\n'), 0o644); err != nil {
		return nil, err
	}
	return res, untranslatableErr("SMT-LIB2", res.Untranslatable)
}

const smtExportHeader = "; Independent SMT-LIB2 Verification Condition exported by Aion\n"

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

func (n *leanNames) typeOf(t TypeRef) string {
	switch t.Name {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		return "Int"
	case "bool":
		return "Bool"
	case "str":
		return "String"
	case "Slice":
		return fmt.Sprintf("(List %s)", n.typeOf(parseElemKeyToTypeRef(t.DType)))
	case "void", "":
		return "Unit"
	default:
		return n.structs[t.Name]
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
	entryMap    map[string]string // names as they were on entry, for contracts and old()
	postName    string            // Lean name of mutParam's value on exit
	names       uniqueNames       // every Lean name visible in the current theorem
	tbl         *leanNames
}

// leanNames maps source names to Lean names, one to one.
type leanNames struct {
	globals    uniqueNames
	structs    map[string]string // struct -> Lean structure
	fields     map[string]string // field -> Lean field, shared by all structs
	invs       map[string]string // struct -> Lean invariant definition
	opaqueInvs map[string]bool   // structs whose invariant cannot be stated in Lean
}

func newLeanNames(f *File) *leanNames {
	t := &leanNames{globals: uniqueNames{"result": true, "__res": true}, structs: map[string]string{},
		fields: map[string]string{}, invs: map[string]string{}, opaqueInvs: map[string]bool{}}
	usedFields := uniqueNames{}
	for _, sd := range f.Structs {
		if sd.Imported {
			continue
		}
		t.structs[sd.Name] = t.globals.pick(leanSanitizeIdent(sd.Name))
		t.invs[sd.Name] = t.globals.pick(leanSanitizeIdent(sd.Name) + "_inv")
		for _, fld := range sd.Fields {
			if t.fields[fld.Name] == "" {
				t.fields[fld.Name] = usedFields.pick(leanSanitizeIdent(fld.Name))
			}
		}
	}
	return t
}

// mentionsOpaqueInv reports a struct in t whose invariant could not be stated.
func (t *leanNames) mentionsOpaqueInv(ty TypeRef) string {
	if t.opaqueInvs[ty.Name] {
		return ty.Name
	}
	if ty.Name == "Slice" {
		return t.mentionsOpaqueInv(parseElemKeyToTypeRef(ty.DType))
	}
	return ""
}

// invProp is the invariant of struct type ty applied to v, or "".
func (c *leanExprCtx) invProp(ty TypeRef, v string) string {
	if sd, ok := c.pureStructs[ty.Name]; ok && len(sd.Invariants) > 0 {
		return fmt.Sprintf("(%s (%s))", c.tbl.invs[sd.Name], v)
	}
	return ""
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

func (c *leanExprCtx) resolveVar(name string) (string, bool) {
	if c.inEnsures && !c.useOld && name == c.mutParam {
		return c.postName, true
	}
	if c.inEnsures && name == "result" {
		return "result", true
	}
	names := c.varMap
	if c.inEnsures || c.useOld {
		names = c.entryMap
	}
	nm, ok := names[name]
	return nm, ok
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
	if c.file != nil && c.file.Meaning != nil {
		if am := c.file.Meaning.Arith[ex]; am != nil && isViperIntType(am.IntType) {
			return am.IntType
		}
		if cx, ok := ex.(*CallExpr); ok {
			if cm := c.file.Meaning.Casts[cx]; cm != nil && isViperIntType(cm.DstType) {
				return cm.DstType
			}
		}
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
			am := c.file.Meaning.Arith[x]
			if am == nil {
				return false
			}
			if am.Mode == ArithChecked && am.OverflowCheck != nil {
				val, ok := c.emitVal(x)
				if !ok {
					return false
				}
				if prop, okB := leanIntBoundsProp(am.IntType, val); okB {
					*out = append(*out, prop)
				}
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
		if x.Op == "+" || x.Op == "-" || x.Op == "*" || x.Op == "/" || x.Op == "%" {
			am := c.file.Meaning.Arith[x]
			if am == nil {
				return false
			}
			if am.DivZeroCheck != nil {
				rVal, rok := c.emitVal(x.Right)
				if !rok {
					return false
				}
				*out = append(*out, fmt.Sprintf("(%s ≠ 0)", rVal))
			}
			if am.Mode == ArithChecked && am.OverflowCheck != nil {
				val, ok := c.emitVal(x)
				if !ok {
					return false
				}
				if prop, okB := leanIntBoundsProp(am.IntType, val); okB {
					*out = append(*out, prop)
				}
			}
		}
	case *StructLitExpr:
		for _, fl := range x.Fields {
			if !c.collectExprOverflowProps(fl.Value, out) {
				return false
			}
		}
		// A struct must satisfy its invariant as soon as it is built.
		v, ok := c.emitVal(x)
		if !ok {
			return false
		}
		if p := c.invProp(TypeRef{Name: x.TypeName}, v); p != "" {
			*out = append(*out, p)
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
		if cm := c.file.Meaning.Casts[x]; cm != nil && len(x.Args) == 1 {
			if cm.Mode == CastFloatToIntZero || !isViperIntType(cm.DstType) {
				return false
			}
			if !c.collectExprOverflowProps(x.Args[0].Expr, out) {
				return false
			}
			if cm.Mode == CastExactFit {
				v, ok := c.emitVal(x.Args[0].Expr)
				if !ok {
					return false
				}
				if prop, okB := leanIntBoundsProp(cm.DstType, v); okB {
					*out = append(*out, prop)
				}
			}
			return true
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
			names:       c.names,
			tbl:         c.tbl,
		}
		calleeCtx.entryMap = calleeCtx.varMap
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
					if bprop, okB := leanIntBoundsProp(fld.Type.Name, fmt.Sprintf("(%s).%s", av, c.tbl.fields[fld.Name])); okB {
						*out = append(*out, bprop)
					}
				}
				if p := c.invProp(p.Type, av); p != "" {
					*out = append(*out, p)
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
		return "", false
	}
	switch x := ex.(type) {
	case *BoolLitExpr:
		if x.Val {
			return "True", true
		}
		return "False", true
	case *IdentExpr:
		nm, ok := c.resolveVar(x.Name)
		return fmt.Sprintf("(%s = true)", nm), ok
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
		return c.resolveVar(x.Name)
	case *FieldExpr:
		base, ok := c.emitVal(x.X)
		if !ok || c.tbl.fields[x.Field] == "" {
			return "", false
		}
		return fmt.Sprintf("%s.%s", base, c.tbl.fields[x.Field]), true
	case *StructLitExpr:
		sd, ok := c.pureStructs[x.TypeName]
		if !ok {
			return "", false
		}
		byName := map[string]Expr{}
		for i, fl := range x.Fields {
			name := fl.Name
			if name == "" {
				if i >= len(sd.Fields) {
					return "", false
				}
				name = sd.Fields[i].Name
			}
			byName[name] = fl.Value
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
			parts = append(parts, fmt.Sprintf("%s := %s", c.tbl.fields[fld.Name], fv))
		}
		return fmt.Sprintf("{ %s : %s }", strings.Join(parts, ", "), c.tbl.structs[sd.Name]), true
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
		if cm := c.file.Meaning.Casts[x]; cm != nil && len(x.Args) == 1 && isViperIntType(cm.DstType) && cm.Mode != CastFloatToIntZero {
			v, ok := c.emitVal(x.Args[0].Expr)
			if !ok {
				return "", false
			}
			if cm.Mode == CastIntWidening || cm.Mode == CastExactFit {
				return v, true
			}
			return leanCoerceNarrowInt(x.Args[0].Expr, v, cm.SrcType, cm.DstType), true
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
		leanNm = cur.names.pick(leanNm)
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
		leanNm, known := cur.resolveVar(s.Name)
		if !known {
			return "", false
		}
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
		base, known := cur.resolveVar(s.Base)
		if !known || cur.tbl.fields[s.Field] == "" {
			return "", false
		}
		body, ok := leanLowerFrames(nextWith(cur), ind, branchBudget)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("%slet %s := { %s with %s := %s }\n%s", ind, base, base, cur.tbl.fields[s.Field], val, body), true
	case *ReturnStmt:
		if len(s.Values) > 1 {
			return "", false
		}
		if s.Value == nil {
			if cur.mutParam != "" {
				return ind + cur.varMap[cur.mutParam], true
			}
			return fmt.Sprintf("%s()", ind), true
		}
		rv, ok := cur.emitVal(s.Value)
		if !ok {
			return "", false
		}
		rv = leanCoerceNarrowInt(s.Value, rv, cur.exprIntTypeName(s.Value), cur.retType.Name)
		if cur.mutParam != "" {
			return fmt.Sprintf("%s(%s, %s)", ind, cur.varMap[cur.mutParam], rv), true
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
		leanNm = cur.names.pick(leanNm)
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
		leanNm, known := cur.resolveVar(s.Name)
		if !known {
			return "", false
		}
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
		base, known := cur.resolveVar(s.Base)
		if !known || cur.tbl.fields[s.Field] == "" {
			return "", false
		}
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
		return fmt.Sprintf("%s(%s(let %s := { %s with %s := %s }; %s))", ind, prefix, base, base, cur.tbl.fields[s.Field], val, tailStr), true
	case *ReturnStmt:
		if len(s.Values) > 1 {
			return "", false
		}
		var checks []string
		if s.Value != nil {
			if !cur.collectExprOverflowProps(s.Value, &checks) {
				return "", false
			}
			rv, ok := cur.emitVal(s.Value)
			if !ok {
				return "", false
			}
			if p := cur.invProp(cur.retType, rv); p != "" {
				checks = append(checks, p)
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

// skeletonExpr writes a promise for a theorem that is left unproved. It covers a few operations more
// than emitVal, and fails on anything it cannot state exactly.
func (c *leanExprCtx) skeletonExpr(ex Expr) (string, bool) {
	isTrue := func(e Expr, s string) string {
		if c.isBoolExpr(e) {
			switch e.(type) {
			case *BoolLitExpr, *IdentExpr, *FieldExpr:
				return "(" + s + " = true)"
			}
		}
		return s
	}
	switch x := ex.(type) {
	case *IntLitExpr, *BoolLitExpr, *IdentExpr:
		return c.emitVal(x)
	case *FieldExpr:
		base, ok := c.skeletonExpr(x.X)
		return base + "." + c.tbl.fields[x.Field], ok && c.tbl.fields[x.Field] != ""
	case *UnaryExpr:
		sub, ok := c.skeletonExpr(x.X)
		switch x.Op {
		case "!":
			return fmt.Sprintf("(¬ %s)", isTrue(x.X, sub)), ok
		case "-":
			return fmt.Sprintf("(- %s)", sub), ok
		}
	case *BinaryExpr:
		l, lok := c.skeletonExpr(x.Left)
		r, rok := c.skeletonExpr(x.Right)
		if !lok || !rok {
			return "", false
		}
		ops := map[string]string{"&&": "∧", "||": "∨", "==>": "→", "==": "=", "!=": "≠"}
		switch x.Op {
		case "&&", "||", "==>":
			return fmt.Sprintf("(%s %s %s)", isTrue(x.Left, l), ops[x.Op], isTrue(x.Right, r)), true
		case "==", "!=":
			return fmt.Sprintf("(%s %s %s)", l, ops[x.Op], r), true
		}
		if !c.isIntExpr(x.Left) || !c.isIntExpr(x.Right) {
			return "", false
		}
		switch x.Op {
		case "<", "<=", ">", ">=", "+", "-", "*":
			return fmt.Sprintf("(%s %s %s)", l, x.Op, r), true
		case "/":
			return fmt.Sprintf("(Int.tdiv %s %s)", l, r), true
		case "%":
			return fmt.Sprintf("(Int.tmod %s %s)", l, r), true
		}
	case *CallExpr:
		// `len` of a string counts bytes, while Lean counts characters.
		if x.Callee == "len" && len(x.Args) == 1 {
			id, isVar := x.Args[0].Expr.(*IdentExpr)
			if !isVar || c.varTypes[id.Name].Name != "Slice" {
				return "", false
			}
			arg, ok := c.emitVal(id)
			return fmt.Sprintf("((%s).length : Int)", arg), ok
		}
		return c.emitVal(x)
	}
	return "", false
}

// isIntExpr reports whether ex is known to be an integer.
func (c *leanExprCtx) isIntExpr(ex Expr) bool {
	if c.file != nil {
		if ty, ok := c.file.ExprTypes[ex]; ok {
			return isViperIntType(ty.Name)
		}
	}
	switch x := ex.(type) {
	case *IntLitExpr:
		return true
	case *IdentExpr:
		return isViperIntType(c.varTypes[x.Name].Name)
	case *FieldExpr:
		id, ok := x.X.(*IdentExpr)
		return ok && isViperIntType(c.structFieldTypeName(id.Name, x.Field))
	case *UnaryExpr:
		return x.Op == "-" && c.isIntExpr(x.X)
	case *BinaryExpr:
		switch x.Op {
		case "+", "-", "*", "/", "%":
			return c.isIntExpr(x.Left) && c.isIntExpr(x.Right)
		}
	case *CallExpr:
		return x.Callee == "len"
	}
	return false
}

type leanExportSummary struct {
	ManifestPath   string
	ProvedCount    int // theorems with a generated proof; they count once verifyLeanFile accepts the file
	SorryCount     int
	SkippedCount   int
	Untranslatable []exportSkip
}

type leanManifestPremise struct {
	Name        string `json:"name"`
	LeanTheorem string `json:"lean_theorem"`
	ProofStatus string `json:"proof_status"` // "unchecked" until Lean accepts it, then "proved_no_sorry"; or "skeleton_sorry"
	SHA256      string `json:"sha256"`
}

type leanManifest struct {
	Source         string                `json:"source"`
	LeanFile       string                `json:"lean_file"`
	LeanSHA256     string                `json:"lean_sha256"`
	ProvedCount    int                   `json:"proved_count"`
	UncheckedCount int                   `json:"unchecked_count"`
	SorryCount     int                   `json:"sorry_count"`
	SkippedCount   int                   `json:"skipped_count"`
	Premises       []leanManifestPremise `json:"premises"`
	Skipped        []string              `json:"skipped,omitempty"`
	Untranslatable []exportSkip          `json:"untranslatable,omitempty"`
	Axioms         []string              `json:"axioms"`
}

func leanManifestPath(leanPath string) string {
	return strings.TrimSuffix(leanPath, filepath.Ext(leanPath)) + ".lean-manifest.json"
}

// leanLeavesOut lists stops from checkKindTable that Lean 4's unbounded Int model omits.
var leanLeavesOut = checkKindMsgsFor(func(k CheckKindInfo) bool { return k.LeanLeftOut })

// leanModelsStop reports whether Lean checks for the stop with this message.
func leanModelsStop(msg string) bool {
	for _, s := range leanLeavesOut {
		if strings.Contains(msg, s) {
			return false
		}
	}
	return true
}

func writeLeanManifest(path string, doc leanManifest) error {
	mb, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(mb, '\n'), 0o644)
}

// exportLeanFile generates a Lean 4 proof file AND a companion `.lean-manifest.json`.
// For every function in the pure linear fragment, it emits an executable Lean 4 `def`,
// a `theorem ... := by ...` with a Lean 4 core proof script (`dsimp`/`split`/`omega`/`decide`, no
// Mathlib), and `#print axioms <thm>`. The manifest says "unchecked" until verifyLeanFile accepts it.
func exportLeanFile(f *File, outLeanPath string) (string, error) {
	sum, err := exportLeanFileWithOptions(f, outLeanPath, false)
	if sum == nil {
		return "", err
	}
	return sum.ManifestPath, err
}

func exportLeanFileWithOptions(f *File, outLeanPath string, onlyProved bool) (*leanExportSummary, error) {
	if _, err := requireMeaning(f, "export-lean"); err != nil {
		return nil, err
	}
	if fileUsesArrays(f) {
		if err := os.MkdirAll(filepath.Dir(outLeanPath), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(outLeanPath, []byte("/-! fixed-size arrays [N]T are not yet supported by the Lean 4 exporter -/\n"), 0o644); err != nil {
			return nil, err
		}
		reasons := []exportSkip{{Name: f.Package, Reason: "fixed-size arrays [N]T are not yet supported by the Lean 4 exporter"}}
		return &leanExportSummary{Untranslatable: reasons}, untranslatableErr("Lean 4", reasons)
	}
	if err := os.MkdirAll(filepath.Dir(outLeanPath), 0o755); err != nil {
		return nil, err
	}
	text, doc := leanExport(f, f.Path, outLeanPath, onlyProved)
	if err := os.WriteFile(outLeanPath, []byte(text), 0o644); err != nil {
		return nil, err
	}
	manifestPath := leanManifestPath(outLeanPath)
	if err := writeLeanManifest(manifestPath, doc); err != nil {
		return nil, err
	}
	return &leanExportSummary{
		ManifestPath:   manifestPath,
		ProvedCount:    doc.UncheckedCount,
		SorryCount:     doc.SorryCount,
		SkippedCount:   doc.SkippedCount,
		Untranslatable: doc.Untranslatable,
	}, untranslatableErr("Lean 4", doc.Untranslatable)
}

// leanExport returns the Lean text for f and its manifest. `source` is the path written in the header.
func leanExport(f *File, source, outLeanPath string, onlyProved bool) (string, leanManifest) {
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
	fmt.Fprintf(&b, "  Source: %s | Package: %s\n", exportComment(source), f.Package)
	fmt.Fprintf(&b, "  Zero Mathlib dependency — independently checkable with `lean %s`.\n", exportComment(filepath.Base(outLeanPath)))
	fmt.Fprintf(&b, "  Not modelled: a verified theorem may still stop with \"%s\".\n-/\n\n", strings.Join(leanLeavesOut, `", "`))
	fmt.Fprintf(&b, "set_option maxRecDepth 2000\n\n")
	ns := "AionProofs"
	if f.Package != "" {
		ns = "Aion_" + viperSanitizeRaw(f.Package)
	}
	fmt.Fprintf(&b, "namespace %s\n\n", ns)

	tbl := newLeanNames(f)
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
			tbl.opaqueInvs[sd.Name] = len(sd.Invariants) > 0
			continue
		}
		sname := tbl.structs[sd.Name]
		fmt.Fprintf(&b, "structure %s where\n", sname)
		for _, fld := range sd.Fields {
			fmt.Fprintf(&b, "  %s : %s\n", tbl.fields[fld.Name], tbl.typeOf(fld.Type))
		}
		fmt.Fprintf(&b, "  deriving Repr, DecidableEq\n\n")
		for _, fld := range sd.Fields {
			if inner := tbl.mentionsOpaqueInv(fld.Type); inner != "" || len(structInvsOf(structs, fld.Type)) > 0 {
				tbl.opaqueInvs[sd.Name] = true // the invariant of an inner struct is not carried along
			}
		}
		if len(sd.Invariants) > 0 && !tbl.opaqueInvs[sd.Name] {
			var clauses []string
			for _, inv := range sd.Invariants {
				invCtx := &leanExprCtx{
					file: f, structs: structs, pureStructs: pureStructs, tbl: tbl, names: uniqueNames{},
					varTypes: map[string]TypeRef{inv.Binder: {Name: sd.Name}},
					varMap:   map[string]string{inv.Binder: "self"},
				}
				var checks []string // evaluating the invariant must not overflow either
				p, ok := invCtx.emitProp(inv.Expr)
				if !ok {
					p, ok = invCtx.skeletonExpr(inv.Expr)
				} else if invCtx.collectExprOverflowProps(inv.Expr, &checks) {
					clauses = append(clauses, checks...)
				}
				if !ok {
					tbl.opaqueInvs[sd.Name] = true
				}
				clauses = append(clauses, p)
			}
			if !tbl.opaqueInvs[sd.Name] {
				fmt.Fprintf(&b, "def %s (self : %s) : Prop :=\n  %s\n\n", tbl.invs[sd.Name], sname, strings.Join(clauses, " ∧ "))
			}
		}
	}

	var premises []leanManifestPremise
	var skipped []string
	var untranslatable []exportSkip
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

		leanFnName := tbl.globals.pick(leanSanitizeIdent(fn.Name))
		thmName := tbl.globals.pick(leanFnName + "_spec")
		names := tbl.globals.clone()
		opaque := ""
		if inner := tbl.mentionsOpaqueInv(fn.RetType); inner != "" {
			opaque = "invariant of " + inner
		}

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
			if inner := tbl.mentionsOpaqueInv(p.Type); inner != "" {
				opaque = "invariant of " + inner
			}
			if p.Name == "result" {
				opaque = "a parameter named result"
			}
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

		initVarMap := map[string]string{}
		for _, p := range fn.Params {
			if !p.Ghost {
				initVarMap[p.Name] = names.pick(leanSanitizeIdent(p.Name))
			}
		}
		postName := ""
		if mutParamName != "" {
			postName = names.pick(initVarMap[mutParamName] + "_post")
		}
		skipReason := ""
		if canProve {
			fid := 0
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
				entryMap:    initVarMap,
				postName:    postName,
				names:       names.clone(),
				tbl:         tbl,
			}
			bodyExpr, bodyOK := leanLowerStmts(fn.Body, ctx.cloneForScope(), "  ", 6)
			safeCtx := ctx.cloneForScope()
			safeCtx.names = names.clone()
			ovfProp, ovfOK := leanLowerSafeProp(fn.Body, safeCtx, "", 6)
			bodyOK = bodyOK && ovfOK
			// A struct-valued local also needs its invariant to be known.
			if bodyOK && opaque == "" {
				astWalk{expr: func(e Expr) {
					if lit, isLit := e.(*StructLitExpr); isLit && tbl.opaqueInvs[lit.TypeName] {
						opaque = "invariant of " + lit.TypeName
					}
				}}.stmts(fn.Body)
			}
			if bodyOK && opaque != "" {
				skipReason = opaque
			} else if bodyOK {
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
				if !contractsOK {
					skipReason = "a contract clause"
				}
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
						pn := initVarMap[p.Name]
						paramDecls = append(paramDecls, fmt.Sprintf("(%s : %s)", pn, tbl.typeOf(p.Type)))
						paramApps = append(paramApps, pn)
						// Exact fixed-width integer domain bounds for all scalar parameters.
						if bprop, okB := leanIntBoundsProp(p.Type.Name, pn); okB {
							invHyps = append(invHyps, fmt.Sprintf("(%s : %s)", names.pick("h_bounds_"+pn), bprop))
						}
						if sd, ok := pureStructs[p.Type.Name]; ok {
							for _, fld := range sd.Fields {
								if bprop, okB := leanIntBoundsProp(fld.Type.Name, pn+"."+tbl.fields[fld.Name]); okB {
									invHyps = append(invHyps, fmt.Sprintf("(%s : %s)", names.pick("h_bounds_"+pn+"_"+tbl.fields[fld.Name]), bprop))
								}
							}
						}
						if sd, ok := pureStructs[p.Type.Name]; ok && len(sd.Invariants) > 0 {
							invFn := tbl.invs[sd.Name]
							invHyps = append(invHyps, fmt.Sprintf("(%s : %s %s)", names.pick("h_inv_"+pn), invFn, pn))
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
							invNames = append(invNames, tbl.invs[sd.Name])
						}
					}
					sort.Strings(invNames)
					for _, invFn := range invNames {
						if !seenInv[invFn] && strings.Contains(allEnsStr, invFn) {
							seenInv[invFn] = true
							dsimpNames = append(dsimpNames, invFn)
						}
					}

					retTy := tbl.typeOf(fn.RetType)
					defRetTy := retTy
					if mutParamName != "" {
						stTy := tbl.structs[mutParamStruct]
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
						fmt.Fprintf(&block, "\n    (%s : %s)", names.pick("h_pre"), strings.Join(reqProps, " ∧ "))
					}
					app := leanFnName
					if len(paramApps) > 0 {
						app = leanFnName + " " + strings.Join(paramApps, " ")
					}
					if mutParamName != "" {
						if p := ctx.invProp(TypeRef{Name: mutParamStruct}, postName); p != "" {
							ensProps = append(ensProps, p)
						}
						if fn.RetType.Name == "" || fn.RetType.Name == "void" {
							fmt.Fprintf(&block, " :\n    let %s := %s\n    %s := by\n",
								postName, app, strings.Join(ensProps, " ∧ "))
						} else {
							fmt.Fprintf(&block, " :\n    let __res := %s\n    let %s := __res.1\n    let result := __res.2\n    %s := by\n",
								app, postName, strings.Join(ensProps, " ∧ "))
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
					premises = append(premises, leanManifestPremise{
						Name:        fn.Name,
						LeanTheorem: ns + "." + thmName,
						ProofStatus: "unchecked",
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
		// A skeleton has one value per variable, so it cannot speak about values before and after.
		skel := &leanExprCtx{file: f, structs: structs, pureStructs: pureStructs, defNames: defNames, provedFns: provedFns,
			varTypes: varTypes, varMap: initVarMap, entryMap: initVarMap, names: names, tbl: tbl}
		var reqs, enss []string
		// Such a function is only listed as skipped, with or without --verify-lean.
		noSkeleton := ""
		if !onlyProved && sigValid {
			for _, p := range fn.Params {
				if p.Mode == ModeMut || p.Type.Name == "Ref" {
					noSkeleton = "a promise about a mut parameter"
				}
			}
			for _, p := range fn.Params {
				if sd := structs[p.Type.Name]; sd != nil && len(sd.Invariants) > 0 && !tbl.opaqueInvs[sd.Name] {
					reqs = append(reqs, fmt.Sprintf("(%s %s)", tbl.invs[sd.Name], initVarMap[p.Name]))
				}
			}
			for i, cl := range append(append([]Expr(nil), reqExprs...), ensExprs...) {
				skel.inEnsures = i >= len(reqExprs)
				p, ok := skel.skeletonExpr(cl)
				if !ok {
					noSkeleton = "a contract clause"
					break
				}
				if skel.inEnsures {
					enss = append(enss, p)
				} else {
					reqs = append(reqs, p)
				}
			}
			if opaque != "" {
				skipReason = opaque
			}
		}
		if onlyProved || !sigValid || skipReason != "" || noSkeleton != "" {
			why := "outside pure linear Lean 4 fragment; verified by Viper Silicon/Carbon"
			if noSkeleton != "" {
				why = "cannot state " + noSkeleton
			}
			if skipReason != "" {
				why = "cannot state " + skipReason
				untranslatable = append(untranslatable, exportSkip{fn.Name, skipReason})
			}
			fmt.Fprintf(&b, "-- Skipped (%s): %s\n\n", why, fn.Name)
			skipped = append(skipped, fn.Name)
			continue
		}

		// Valid Lean signature when skeletons are allowed: emit honest `skeleton_sorry`!
		var params []string
		for _, p := range fn.Params {
			params = append(params, fmt.Sprintf("(%s : %s)", initVarMap[p.Name], tbl.typeOf(p.Type)))
		}
		retTy := tbl.typeOf(fn.RetType)
		var sig strings.Builder
		fmt.Fprintf(&sig, "theorem %s %s (result : %s)", thmName, strings.Join(params, " "), retTy)
		if len(reqs) > 0 {
			fmt.Fprintf(&sig, "\n    (%s : %s)", names.pick("h_pre"), strings.Join(reqs, " ∧ "))
		}
		fmt.Fprintf(&sig, " :\n    %s := by\n  sorry\n\n", strings.Join(enss, " ∧ "))
		stmt := sig.String()
		b.WriteString(stmt)
		sorryCnt++

		h := sha256.Sum256([]byte(stmt))
		premises = append(premises, leanManifestPremise{
			Name:        fn.Name,
			LeanTheorem: ns + "." + thmName,
			ProofStatus: "skeleton_sorry",
			SHA256:      hex.EncodeToString(h[:]),
		})
	}
	fmt.Fprintf(&b, "end %s\n", ns)

	sum256 := sha256.Sum256([]byte(b.String()))
	return b.String(), leanManifest{
		Source:         source,
		LeanFile:       outLeanPath,
		LeanSHA256:     hex.EncodeToString(sum256[:]),
		UncheckedCount: provedCnt,
		SorryCount:     sorryCnt,
		SkippedCount:   len(skipped),
		Premises:       premises,
		Skipped:        skipped,
		Untranslatable: untranslatable,
		Axioms:         []string{},
	}
}

// structInvsOf returns the invariants of the struct held by ty, directly or in a slice.
func structInvsOf(structs map[string]*StructDecl, ty TypeRef) []StructInvariant {
	if ty.Name == "Slice" {
		return structInvsOf(structs, parseElemKeyToTypeRef(ty.DType))
	}
	if sd := structs[ty.Name]; sd != nil {
		return sd.Invariants
	}
	return nil
}

var (
	reLeanPrintAxioms = regexp.MustCompile(`(?m)^#print axioms (\S+)\s*$`)
	reLeanAxiomsUsed  = regexp.MustCompile(`'([^']+)' depends on axioms: \[([^\]]*)\]`)
	reLeanNoAxioms    = regexp.MustCompile(`'([^']+)' does not depend on any axioms`)
)

// leanAxiomReport checks that Lean reported every theorem the file asks about, each resting only on
// Lean's own standard axioms.
func leanAxiomReport(src, out string) error {
	reported := map[string]bool{}
	for _, m := range reLeanNoAxioms.FindAllStringSubmatch(out, -1) {
		reported[m[1]] = true
	}
	for _, m := range reLeanAxiomsUsed.FindAllStringSubmatch(out, -1) {
		for _, ax := range strings.Split(m[2], ",") {
			switch strings.TrimSpace(ax) {
			case "propext", "Classical.choice", "Quot.sound":
			default:
				return fmt.Errorf("theorem %s rests on %s", m[1], strings.TrimSpace(ax))
			}
		}
		reported[m[1]] = true
	}
	for _, m := range reLeanPrintAxioms.FindAllStringSubmatch(src, -1) {
		found := reported[m[1]]
		for nm := range reported {
			found = found || strings.HasSuffix(nm, "."+m[1])
		}
		if !found {
			return fmt.Errorf("Lean did not report on theorem %s", m[1])
		}
	}
	return nil
}

// markLeanProved records in the companion manifest, if it belongs to src, that Lean accepted it.
func markLeanProved(leanPath string, src []byte) error {
	raw, err := os.ReadFile(leanManifestPath(leanPath))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var doc leanManifest
	sum := sha256.Sum256(src)
	if err := json.Unmarshal(raw, &doc); err != nil || doc.LeanSHA256 != hex.EncodeToString(sum[:]) {
		return nil
	}
	for i := range doc.Premises {
		if doc.Premises[i].ProofStatus == "unchecked" {
			doc.Premises[i].ProofStatus = "proved_no_sorry"
			doc.ProvedCount++
			doc.UncheckedCount--
		}
	}
	return writeLeanManifest(leanManifestPath(leanPath), doc)
}

// checkedByLean reports why doc does not match the proofs exported from f; on a match it returns
// the Lean text doc describes. Its proof_status is only a claim: leanRecheck must still run Lean.
func (doc *leanManifest) checkedByLean(f *File) (string, error) {
	if _, err := requireMeaning(f, "verify-lean"); err != nil {
		return "", err
	}
	if doc.SorryCount != 0 || doc.UncheckedCount != 0 {
		return "", fmt.Errorf("Lean has not checked every premise (unchecked=%d, sorry=%d); export again with --verify-lean", doc.UncheckedCount, doc.SorryCount)
	}
	for _, p := range doc.Premises {
		if p.ProofStatus != "proved_no_sorry" {
			return "", fmt.Errorf("Lean has not checked premise %q (proof_status %q); export again with --verify-lean", p.Name, p.ProofStatus)
		}
	}
	for _, onlyProved := range []bool{true, false} {
		text, want := leanExport(f, doc.Source, doc.LeanFile, onlyProved)
		if want.LeanSHA256 != doc.LeanSHA256 || len(want.Premises) != len(doc.Premises) {
			continue
		}
		same := doc.ProvedCount == len(doc.Premises) && len(doc.Axioms) == 0
		for i, p := range want.Premises {
			q := doc.Premises[i]
			same = same && p.Name == q.Name && p.LeanTheorem == q.LeanTheorem && p.SHA256 == q.SHA256
		}
		if same {
			return text, nil
		}
	}
	return "", fmt.Errorf("the manifest was made from a different source; export again with --verify-lean")
}

// leanRecheck runs the Lean kernel now on text, copied to a private temp dir so the file on disk
// cannot change between the check and the run.
func leanRecheck(text string) error {
	dir, err := os.MkdirTemp("", "aion-lean-recheck-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "Recheck.lean")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		return err
	}
	_, err = verifyLeanFile(p, "")
	return err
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
	if strings.Contains(outStr, "declaration uses 'sorry'") || strings.Contains(outStr, "declaration uses `sorry`") || strings.Contains(outStr, "sorryAx") {
		return outStr, fmt.Errorf("E311_VIPER_LEAN_FAILED: Lean 4 kernel reported incomplete proof (`sorry` / `sorryAx`) in %s:\n%s", leanPath, outStr)
	}
	if err := leanAxiomReport(src, outStr); err != nil {
		return outStr, fmt.Errorf("E311_VIPER_LEAN_FAILED: %s: %v\n%s", leanPath, err, outStr)
	}
	return outStr, markLeanProved(leanPath, raw)
}
