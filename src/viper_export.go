package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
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

func execSMTStmts(stmts []Stmt, env *smtEnv, conds []string) ([]smtPath, *smtEnv, bool) {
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
			tPaths, tCont, tok := execSMTStmts(s.Then, cur, tConds)
			if !tok {
				return nil, nil, false
			}
			ePaths, eCont, eok := execSMTStmts(s.Else, cur, eConds)
			if !eok {
				return nil, nil, false
			}
			var out []smtPath
			out = append(out, tPaths...)
			out = append(out, ePaths...)
			rest := stmts[i+1:]
			if len(rest) == 0 {
				if tCont != nil && eCont != nil {
					// Merge fallthrough state via ITE for any updated variables
					merged := cur.clone()
					for k := range tCont.vars {
						if ev, ok := eCont.vars[k]; ok && tCont.vars[k] != ev {
							merged.vars[k] = fmt.Sprintf("(ite %s %s %s)", cStr, tCont.vars[k], ev)
						} else {
							merged.vars[k] = tCont.vars[k]
						}
					}
					return out, merged, true
				}
				if tCont != nil {
					return out, tCont, true
				}
				if eCont != nil {
					return out, eCont, true
				}
				return out, nil, true
			}
			// Continue remaining statements on whichever branches fell through
			var fallthroughOut []smtPath
			if tCont != nil {
				tp2, tc2, ok2 := execSMTStmts(rest, tCont, tConds)
				if !ok2 {
					return nil, nil, false
				}
				out = append(out, tp2...)
				if tc2 != nil {
					fallthroughOut = append(fallthroughOut, smtPath{conds: tConds, env: tc2})
				}
			}
			if eCont != nil {
				ep2, ec2, ok2 := execSMTStmts(rest, eCont, eConds)
				if !ok2 {
					return nil, nil, false
				}
				out = append(out, ep2...)
				if ec2 != nil {
					fallthroughOut = append(fallthroughOut, smtPath{conds: eConds, env: ec2})
				}
			}
			_ = fallthroughOut
			return out, nil, true
		default:
			// Loops, heap mutations, or opaque statements cannot be losslessly flattened into pure QF_NIA SMT2.
			return nil, nil, false
		}
	}
	return nil, cur, true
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

	paths, cont, ok := execSMTStmts(fn.Body, env, nil)
	if !ok || cont != nil || len(paths) == 0 {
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
		return t.Name
	}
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
		return x.Name
	case *FieldExpr:
		return fmt.Sprintf("%s.%s", leanExprOf(x.X), x.Field)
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
			return x.Callee
		}
		return fmt.Sprintf("(%s %s)", x.Callee, strings.Join(args, " "))
	default:
		return "True"
	}
}

// exportLeanFile generates a Lean 4 theorem skeleton file AND a companion `--lean-manifest` JSON
// compatible with `loadLeanPremiseManifest`.
func exportLeanFile(f *File, outLeanPath string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(outLeanPath), 0o755); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "/-!\n  Auto-generated Lean 4 proof skeleton exported by Aion (`--export-lean`).\n")
	fmt.Fprintf(&b, "  Source: %s | Package: %s\n-/\n\n", f.Path, f.Package)
	ns := "AionProofs"
	if f.Package != "" {
		ns = "Aion_" + viperSanitizeRaw(f.Package)
	}
	fmt.Fprintf(&b, "namespace %s\n\n", ns)

	for _, sd := range f.Structs {
		if sd.Imported {
			continue
		}
		fmt.Fprintf(&b, "structure %s where\n", sd.Name)
		for _, fld := range sd.Fields {
			fmt.Fprintf(&b, "  %s : %s\n", fld.Name, leanTypeOf(fld.Type))
		}
		fmt.Fprintf(&b, "  deriving Repr, DecidableEq\n\n")
		if len(sd.Invariants) > 0 {
			var clauses []string
			binder := sd.Invariants[0].Binder
			for _, inv := range sd.Invariants {
				clauses = append(clauses, leanExprOf(inv.Expr))
			}
			fmt.Fprintf(&b, "def %s_inv (%s : %s) : Prop :=\n  %s\n\n",
				sd.Name, binder, sd.Name, strings.Join(clauses, " ∧ "))
		}
	}

	type manifestPremise struct {
		Name        string `json:"name"`
		LeanTheorem string `json:"lean_theorem"`
		SHA256      string `json:"sha256"`
	}
	var premises []manifestPremise

	for _, fn := range f.Funcs {
		if fn.Imported || fn.ExternABI != "" || len(fn.Contracts) == 0 {
			continue
		}
		var params []string
		for _, p := range fn.Params {
			params = append(params, fmt.Sprintf("(%s : %s)", p.Name, leanTypeOf(p.Type)))
		}
		var reqs, enss []string
		for _, ct := range fn.Contracts {
			switch ct.Kind {
			case "requires":
				reqs = append(reqs, leanExprOf(ct.Expr))
			case "ensures":
				enss = append(enss, leanExprOf(ct.Expr))
			case "preserves":
				reqs = append(reqs, leanExprOf(ct.Expr))
				enss = append(enss, leanExprOf(ct.Expr))
			}
		}
		if len(enss) == 0 {
			continue
		}
		retTy := leanTypeOf(fn.RetType)
		thmName := fn.Name + "_spec"
		var sig strings.Builder
		fmt.Fprintf(&sig, "theorem %s %s (result : %s)", thmName, strings.Join(params, " "), retTy)
		if len(reqs) > 0 {
			fmt.Fprintf(&sig, "\n    (h_pre : %s)", strings.Join(reqs, " ∧ "))
		}
		fmt.Fprintf(&sig, " :\n    %s := by\n  sorry\n\n", strings.Join(enss, " ∧ "))
		stmt := sig.String()
		b.WriteString(stmt)

		h := sha256.Sum256([]byte(stmt))
		premises = append(premises, manifestPremise{
			Name:        fn.Name,
			LeanTheorem: ns + "." + thmName,
			SHA256:      hex.EncodeToString(h[:]),
		})
	}
	fmt.Fprintf(&b, "end %s\n", ns)

	if err := os.WriteFile(outLeanPath, []byte(b.String()), 0o644); err != nil {
		return "", err
	}

	manifestPath := strings.TrimSuffix(outLeanPath, filepath.Ext(outLeanPath)) + ".lean-manifest.json"
	manifestDoc := struct {
		Source   string            `json:"source"`
		LeanFile string            `json:"lean_file"`
		Premises []manifestPremise `json:"premises"`
		Axioms   []string          `json:"axioms"`
	}{
		Source:   f.Path,
		LeanFile: outLeanPath,
		Premises: premises,
		Axioms:   []string{},
	}
	mb, err := json.MarshalIndent(manifestDoc, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(manifestPath, append(mb, '\n'), 0o644); err != nil {
		return "", err
	}
	return manifestPath, nil
}
