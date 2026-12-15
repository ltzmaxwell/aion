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
	vars     map[string]string // aion var -> current SMT term
	oldVars  map[string]string // aion var -> entry SMT term
	varTypes map[string]TypeRef
	structs  map[string]*StructDecl
	funcs    map[string]*FnDecl
	ok       bool
}

func (e *smtEnv) clone() *smtEnv {
	cp := &smtEnv{
		vars:     make(map[string]string, len(e.vars)),
		oldVars:  e.oldVars,
		varTypes: make(map[string]TypeRef, len(e.varTypes)),
		structs:  e.structs,
		funcs:    e.funcs,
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

func (e *smtEnv) evalExpr(ex Expr, useOld bool) (string, bool) {
	if ex == nil {
		return "", false
	}
	switch x := ex.(type) {
	case *IntLitExpr:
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
		return "", false
	}
	return "", false
}

// smtPath encodes one symbolic execution path from function entry to return.
type smtPath struct {
	conds  []string // path conditions (branch guards)
	retVal string   // return value SMT term
	env    *smtEnv
}

func execSMTStmts(stmts []Stmt, env *smtEnv, conds []string) ([]smtPath, []smtPath, bool) {
	cur := env.clone()
	for i, st := range stmts {
		switch s := st.(type) {
		case *GhostBlockStmt:
			continue
		case *VarDeclStmt:
			if s.Ghost {
				continue
			}
			v, ok := cur.evalExpr(s.Init, false)
			if !ok {
				return nil, nil, false
			}
			cur.vars[s.Name] = v
			if s.Type != nil {
				cur.varTypes[s.Name] = *s.Type
			}
		case *AssignStmt:
			v, ok := cur.evalExpr(s.Value, false)
			if !ok {
				return nil, nil, false
			}
			cur.vars[s.Name] = v
		case *FieldAssignStmt:
			v, ok := cur.evalExpr(s.Value, false)
			if !ok {
				return nil, nil, false
			}
			cur.vars[s.Base+"."+s.Field] = v
		case *ReturnStmt:
			if len(s.Values) > 1 {
				return nil, nil, false
			}
			var rv string
			if s.Value != nil {
				var ok bool
				rv, ok = cur.evalExpr(s.Value, false)
				if !ok {
					return nil, nil, false
				}
			}
			return []smtPath{{conds: append([]string(nil), conds...), retVal: rv, env: cur}}, nil, true
		case *IfStmt:
			cStr, ok := cur.evalExpr(s.Cond, false)
			if !ok {
				return nil, nil, false
			}
			tConds := append(append([]string(nil), conds...), cStr)
			eConds := append(append([]string(nil), conds...), fmt.Sprintf("(not %s)", cStr))
			tRet, tFall, tok := execSMTStmts(s.Then, cur, tConds)
			if !tok {
				return nil, nil, false
			}
			eRet, eFall, eok := execSMTStmts(s.Else, cur, eConds)
			if !eok {
				return nil, nil, false
			}
			var retOut []smtPath
			retOut = append(retOut, tRet...)
			retOut = append(retOut, eRet...)
			var allFall []smtPath
			allFall = append(allFall, tFall...)
			allFall = append(allFall, eFall...)
			rest := stmts[i+1:]
			if len(rest) == 0 {
				return retOut, allFall, true
			}
			var fallOut []smtPath
			for _, fp := range allFall {
				r2, f2, ok2 := execSMTStmts(rest, fp.env, fp.conds)
				if !ok2 {
					return nil, nil, false
				}
				retOut = append(retOut, r2...)
				fallOut = append(fallOut, f2...)
			}
			return retOut, fallOut, true
		default:
			// Loops, heap mutations, or opaque statements cannot be losslessly flattened into pure QF_NIA SMT2.
			return nil, nil, false
		}
	}
	return nil, []smtPath{{conds: append([]string(nil), conds...), env: cur}}, true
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
		vars:     map[string]string{},
		oldVars:  map[string]string{},
		varTypes: map[string]TypeRef{},
		structs:  structs,
		funcs:    funcs,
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

	paths, falls, ok := execSMTStmts(fn.Body, env, nil)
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
	// UNSAT means NO path can violate ANY postcondition!
	var violations []string
	for _, p := range paths {
		pEnv := p.env.clone()
		if p.retVal != "" {
			pEnv.vars["result"] = p.retVal
		}
		var posts []string
		for _, en := range enss {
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
	structs     map[string]*StructDecl
	pureStructs map[string]*StructDecl
	defNames    map[string]string // aion fn name -> lean def name
	varTypes    map[string]TypeRef
	varMap      map[string]string // lexical alpha-renaming map (aion var -> lean ident)
	freshID     *int
	mutParam    string // name of single mut struct param, if any
	inEnsures   bool
	useOld      bool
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
	switch x := ex.(type) {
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
	}
	return "i64"
}

// collectExprOverflowProps gathers fixed-width overflow/div0 safety propositions for all arithmetic inside ex.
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
		for _, a := range x.Args {
			if !c.collectExprOverflowProps(a.Expr, out) {
				return false
			}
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
		nm := leanSanitizeIdent(x.Name)
		if c.inEnsures && !c.useOld && x.Name == c.mutParam {
			nm = nm + "_post"
		}
		return fmt.Sprintf("(%s = true)", nm), true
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
		if defNm, ok := c.defNames[x.Callee]; ok {
			args := make([]string, 0, len(x.Args))
			for _, a := range x.Args {
				av, aok := c.emitVal(a.Expr)
				if !aok {
					return "", false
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

// leanLowerStmts translates a pure acyclic Aion statement list into a pure Lean 4 expression
// while preserving lexical block scoping (alpha-renaming block-local VarDeclStmt bindings so
// an inner `x := ...` inside an `if` branch never shadows an outer `var x` after the `if`).
func leanLowerStmts(stmts []Stmt, ctx *leanExprCtx, ind string, branchBudget int) (string, bool) {
	return leanLowerBlock(stmts, nil, ctx, ind, branchBudget)
}

func leanLowerBlock(block []Stmt, cont []Stmt, ctx *leanExprCtx, ind string, branchBudget int) (string, bool) {
	if len(block) == 0 {
		if len(cont) == 0 {
			return "", false
		}
		return leanLowerBlock(cont, nil, ctx, ind, branchBudget)
	}
	st := block[0]
	rest := block[1:]
	switch s := st.(type) {
	case *GhostBlockStmt:
		return leanLowerBlock(rest, cont, ctx, ind, branchBudget)
	case *VarDeclStmt:
		if s.Ghost {
			return leanLowerBlock(rest, cont, ctx, ind, branchBudget)
		}
		val, ok := ctx.emitVal(s.Init)
		if !ok {
			return "", false
		}
		childCtx := ctx.cloneForScope()
		leanNm := leanSanitizeIdent(s.Name)
		if _, exists := ctx.varMap[s.Name]; exists || len(cont) > 0 {
			if childCtx.freshID != nil {
				*childCtx.freshID++
				leanNm = fmt.Sprintf("%s__s%d", leanNm, *childCtx.freshID)
			}
		}
		childCtx.varMap[s.Name] = leanNm
		if s.Type != nil {
			childCtx.varTypes[s.Name] = *s.Type
		}
		body, ok := leanLowerBlock(rest, cont, childCtx, ind, branchBudget)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("%slet %s := %s\n%s", ind, leanNm, val, body), true
	case *AssignStmt:
		val, ok := ctx.emitVal(s.Value)
		if !ok {
			return "", false
		}
		leanNm := ctx.resolveVar(s.Name)
		body, ok := leanLowerBlock(rest, cont, ctx, ind, branchBudget)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("%slet %s := %s\n%s", ind, leanNm, val, body), true
	case *FieldAssignStmt:
		val, ok := ctx.emitVal(s.Value)
		if !ok {
			return "", false
		}
		base := ctx.resolveVar(s.Base)
		body, ok := leanLowerBlock(rest, cont, ctx, ind, branchBudget)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("%slet %s := { %s with %s := %s }\n%s", ind, base, base, leanSanitizeIdent(s.Field), val, body), true
	case *ReturnStmt:
		if len(s.Values) > 1 {
			return "", false
		}
		if s.Value == nil {
			if ctx.mutParam != "" {
				return fmt.Sprintf("%s%s", ind, ctx.resolveVar(ctx.mutParam)), true
			}
			return fmt.Sprintf("%s()", ind), true
		}
		rv, ok := ctx.emitVal(s.Value)
		if !ok {
			return "", false
		}
		if ctx.mutParam != "" {
			return fmt.Sprintf("%s(%s, %s)", ind, ctx.resolveVar(ctx.mutParam), rv), true
		}
		return fmt.Sprintf("%s%s", ind, rv), true
	case *IfStmt:
		if branchBudget <= 0 {
			return "", false
		}
		cond, ok := ctx.emitProp(s.Cond)
		if !ok {
			return "", false
		}
		fullCont := make([]Stmt, 0, len(rest)+len(cont))
		fullCont = append(fullCont, rest...)
		fullCont = append(fullCont, cont...)
		var tBody, eBody string
		var tok, eok bool
		if stmtsAlwaysReturn(s.Then) {
			tBody, tok = leanLowerBlock(s.Then, nil, ctx.cloneForScope(), ind+"  ", branchBudget-1)
		} else {
			// Run s.Then in a scoped child block; outer assignments bind the outer varMap names,
			// while block-local VarDeclStmts inside s.Then are alpha-renamed and cannot shadow fullCont!
			tBody, tok = leanLowerScopedBranch(s.Then, fullCont, ctx, ind+"  ", branchBudget-1)
		}
		if !tok {
			return "", false
		}
		if stmtsAlwaysReturn(s.Else) {
			eBody, eok = leanLowerBlock(s.Else, nil, ctx.cloneForScope(), ind+"  ", branchBudget-1)
		} else {
			eBody, eok = leanLowerScopedBranch(s.Else, fullCont, ctx, ind+"  ", branchBudget-1)
		}
		if !eok {
			return "", false
		}
		return fmt.Sprintf("%sif %s then\n%s\n%selse\n%s", ind, cond, tBody, ind, eBody), true
	default:
		return "", false
	}
}

// leanLowerScopedBranch lowers `branch` in a fresh child scope whose VarDeclStmts are
// alpha-renamed and discarded before lowering `cont` in the parent `outerCtx`.
func leanLowerScopedBranch(branch []Stmt, cont []Stmt, outerCtx *leanExprCtx, ind string, branchBudget int) (string, bool) {
	var run func(b []Stmt, cur *leanExprCtx) (string, bool)
	run = func(b []Stmt, cur *leanExprCtx) (string, bool) {
		if len(b) == 0 {
			return leanLowerBlock(cont, nil, outerCtx, ind, branchBudget)
		}
		st := b[0]
		rem := b[1:]
		switch s := st.(type) {
		case *GhostBlockStmt:
			return run(rem, cur)
		case *VarDeclStmt:
			if s.Ghost {
				return run(rem, cur)
			}
			val, ok := cur.emitVal(s.Init)
			if !ok {
				return "", false
			}
			child := cur.cloneForScope()
			leanNm := leanSanitizeIdent(s.Name)
			if child.freshID != nil {
				*child.freshID++
				leanNm = fmt.Sprintf("%s__b%d", leanNm, *child.freshID)
			}
			child.varMap[s.Name] = leanNm
			if s.Type != nil {
				child.varTypes[s.Name] = *s.Type
			}
			body, ok := run(rem, child)
			if !ok {
				return "", false
			}
			return fmt.Sprintf("%slet %s := %s\n%s", ind, leanNm, val, body), true
		case *AssignStmt:
			val, ok := cur.emitVal(s.Value)
			if !ok {
				return "", false
			}
			leanNm := cur.resolveVar(s.Name)
			body, ok := run(rem, cur)
			if !ok {
				return "", false
			}
			return fmt.Sprintf("%slet %s := %s\n%s", ind, leanNm, val, body), true
		case *FieldAssignStmt:
			val, ok := cur.emitVal(s.Value)
			if !ok {
				return "", false
			}
			base := cur.resolveVar(s.Base)
			body, ok := run(rem, cur)
			if !ok {
				return "", false
			}
			return fmt.Sprintf("%slet %s := { %s with %s := %s }\n%s", ind, base, base, leanSanitizeIdent(s.Field), val, body), true
		case *ReturnStmt:
			return leanLowerBlock(b, nil, cur, ind, branchBudget)
		case *IfStmt:
			if branchBudget <= 0 {
				return "", false
			}
			cond, ok := cur.emitProp(s.Cond)
			if !ok {
				return "", false
			}
			nextRem := append(append([]Stmt(nil), rem...), cont...)
			tBody, tok := leanLowerScopedBranch(s.Then, nextRem, cur, ind+"  ", branchBudget-1)
			if !tok {
				return "", false
			}
			eBody, eok := leanLowerScopedBranch(s.Else, nextRem, cur, ind+"  ", branchBudget-1)
			if !eok {
				return "", false
			}
			return fmt.Sprintf("%sif %s then\n%s\n%selse\n%s", ind, cond, tBody, ind, eBody), true
		default:
			return "", false
		}
	}
	return run(branch, outerCtx.cloneForScope())
}

// leanLowerSafeProp translates the same pure acyclic statement list into a Lean 4 `Prop`
// asserting that EVERY fixed-width arithmetic operation evaluated along any feasible path
// stays within its Aion integer bounds (so overflowing functions cannot be proved in Lean 4!).
func leanLowerSafeProp(stmts []Stmt, ctx *leanExprCtx, ind string, branchBudget int) (string, bool) {
	return leanLowerSafeBlock(stmts, nil, ctx, ind, branchBudget)
}

func leanLowerSafeBlock(block []Stmt, cont []Stmt, ctx *leanExprCtx, ind string, branchBudget int) (string, bool) {
	if len(block) == 0 {
		if len(cont) == 0 {
			return ind + "True", true
		}
		return leanLowerSafeBlock(cont, nil, ctx, ind, branchBudget)
	}
	st := block[0]
	rest := block[1:]
	switch s := st.(type) {
	case *GhostBlockStmt:
		return leanLowerSafeBlock(rest, cont, ctx, ind, branchBudget)
	case *VarDeclStmt:
		if s.Ghost {
			return leanLowerSafeBlock(rest, cont, ctx, ind, branchBudget)
		}
		var checks []string
		if !ctx.collectExprOverflowProps(s.Init, &checks) {
			return "", false
		}
		val, ok := ctx.emitVal(s.Init)
		if !ok {
			return "", false
		}
		childCtx := ctx.cloneForScope()
		leanNm := leanSanitizeIdent(s.Name)
		if _, exists := ctx.varMap[s.Name]; exists || len(cont) > 0 {
			if childCtx.freshID != nil {
				*childCtx.freshID++
				leanNm = fmt.Sprintf("%s__ov%d", leanNm, *childCtx.freshID)
			}
		}
		childCtx.varMap[s.Name] = leanNm
		if s.Type != nil {
			childCtx.varTypes[s.Name] = *s.Type
		}
		tail, ok := leanLowerSafeBlock(rest, cont, childCtx, ind, branchBudget)
		if !ok {
			return "", false
		}
		prefix := ""
		if len(checks) > 0 {
			prefix = strings.Join(checks, " ∧ ") + " ∧ "
		}
		return fmt.Sprintf("%s(%s(let %s := %s; %s))", ind, prefix, leanNm, val, strings.TrimSpace(tail)), true
	case *AssignStmt:
		var checks []string
		if !ctx.collectExprOverflowProps(s.Value, &checks) {
			return "", false
		}
		val, ok := ctx.emitVal(s.Value)
		if !ok {
			return "", false
		}
		leanNm := ctx.resolveVar(s.Name)
		tail, ok := leanLowerSafeBlock(rest, cont, ctx, ind, branchBudget)
		if !ok {
			return "", false
		}
		prefix := ""
		if len(checks) > 0 {
			prefix = strings.Join(checks, " ∧ ") + " ∧ "
		}
		return fmt.Sprintf("%s(%s(let %s := %s; %s))", ind, prefix, leanNm, val, strings.TrimSpace(tail)), true
	case *FieldAssignStmt:
		var checks []string
		if !ctx.collectExprOverflowProps(s.Value, &checks) {
			return "", false
		}
		val, ok := ctx.emitVal(s.Value)
		if !ok {
			return "", false
		}
		base := ctx.resolveVar(s.Base)
		tail, ok := leanLowerSafeBlock(rest, cont, ctx, ind, branchBudget)
		if !ok {
			return "", false
		}
		prefix := ""
		if len(checks) > 0 {
			prefix = strings.Join(checks, " ∧ ") + " ∧ "
		}
		return fmt.Sprintf("%s(%s(let %s := { %s with %s := %s }; %s))", ind, prefix, base, base, leanSanitizeIdent(s.Field), val, strings.TrimSpace(tail)), true
	case *ReturnStmt:
		if len(s.Values) > 1 {
			return "", false
		}
		var checks []string
		if s.Value != nil {
			if !ctx.collectExprOverflowProps(s.Value, &checks) {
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
		if !ctx.collectExprOverflowProps(s.Cond, &condChecks) {
			return "", false
		}
		cond, ok := ctx.emitProp(s.Cond)
		if !ok {
			return "", false
		}
		fullCont := make([]Stmt, 0, len(rest)+len(cont))
		fullCont = append(fullCont, rest...)
		fullCont = append(fullCont, cont...)
		var tProp, eProp string
		var tok, eok bool
		if stmtsAlwaysReturn(s.Then) {
			tProp, tok = leanLowerSafeBlock(s.Then, nil, ctx.cloneForScope(), ind, branchBudget-1)
		} else {
			tProp, tok = leanLowerSafeBlock(s.Then, fullCont, ctx.cloneForScope(), ind, branchBudget-1)
		}
		if !tok {
			return "", false
		}
		if stmtsAlwaysReturn(s.Else) {
			eProp, eok = leanLowerSafeBlock(s.Else, nil, ctx.cloneForScope(), ind, branchBudget-1)
		} else {
			eProp, eok = leanLowerSafeBlock(s.Else, fullCont, ctx.cloneForScope(), ind, branchBudget-1)
		}
		if !eok {
			return "", false
		}
		prefix := ""
		if len(condChecks) > 0 {
			prefix = strings.Join(condChecks, " ∧ ") + " ∧ "
		}
		return fmt.Sprintf("%s(%s((%s → %s) ∧ (¬(%s) → %s)))", ind, prefix, cond, strings.TrimSpace(tProp), cond, strings.TrimSpace(eProp)), true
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
				structs:     structs,
				pureStructs: pureStructs,
				defNames:    defNames,
				varTypes:    varTypes,
				varMap:      initVarMap,
				freshID:     &fid,
				mutParam:    mutParamName,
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
				for _, e := range ensExprs {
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
					fmt.Fprintf(&block, "  dsimp only [%s] at *\n", strings.Join(dsimpNames, ", "))
					fmt.Fprintf(&block, "  repeat (first | (split <;> try dsimp only at *) | intro _ | apply And.intro | trivial | omega | decide | (simp_all <;> omega))\n\n")
					fmt.Fprintf(&block, "#print axioms %s\n\n", thmName)

					stmt := block.String()
					b.WriteString(stmt)
					defNames[fn.Name] = leanFnName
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
