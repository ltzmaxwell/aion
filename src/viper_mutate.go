package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Phase 4: Native Aion AST Spec Mutation Tester (`--viper-mutate`).
// Injects reversible single-site bugs directly into Aion's AST (arithmetic, relational boundaries,
// boolean logic, constant off-by-one, if-guard flips, with-mut writeback drops, match-arm swaps)
// and verifies that the function's specification catches (kills) each mutant under Viper.

type viperMutationSite struct {
	fn     string
	file   string
	span   Span
	kind   string
	before string
	after  string
	apply  func()
	revert func()
}

func collectViperMutationSites(f *File, onlyFns map[string]bool) []viperMutationSite {
	var sites []viperMutationSite

	for _, fn := range f.Funcs {
		if fn.Imported || fn.ExternABI != "" || len(fn.TypeParams) > 0 || fn.Ghost {
			continue
		}
		if len(onlyFns) > 0 && !onlyFns[fn.Name] {
			continue
		}
		if len(onlyFns) == 0 && viperSkipsMain(f, fn) {
			continue
		}
		fnFile := fn.File
		if fnFile == "" {
			fnFile = f.Path
		}

		var walkExpr func(e Expr)
		var walkStmts func(stmts []Stmt)

		walkExpr = func(e Expr) {
			if e == nil {
				return
			}
			switch ex := e.(type) {
			case *BinaryExpr:
				orig := ex.Op
				var repl string
				var kind string
				switch orig {
				case "+":
					repl, kind = "-", "arith_op"
				case "-":
					repl, kind = "+", "arith_op"
				case "*":
					repl, kind = "+", "arith_op"
				case "<":
					repl, kind = "<=", "rel_op"
				case "<=":
					repl, kind = "<", "rel_op"
				case ">":
					repl, kind = ">=", "rel_op"
				case ">=":
					repl, kind = ">", "rel_op"
				case "==":
					repl, kind = "!=", "rel_op"
				case "!=":
					repl, kind = "==", "rel_op"
				case "&&":
					repl, kind = "||", "logic_op"
				case "||":
					repl, kind = "&&", "logic_op"
				}
				if repl != "" {
					node := ex
					r := repl
					o := orig
					sites = append(sites, viperMutationSite{
						fn:     fn.Name,
						file:   fnFile,
						span:   node.Span,
						kind:   kind,
						before: o,
						after:  r,
						apply:  func() { node.Op = r },
						revert: func() { node.Op = o },
					})
				}
				walkExpr(ex.Left)
				walkExpr(ex.Right)

			case *IntLitExpr:
				if !ex.Unsigned {
					orig := ex.Val
					repl := orig + 1
					if orig == 1 {
						repl = 0
					} else if orig == math.MaxInt64 {
						repl = orig - 1
					}
					node := ex
					sites = append(sites, viperMutationSite{
						fn:     fn.Name,
						file:   fnFile,
						span:   node.Span,
						kind:   "const_off_by_one",
						before: strconv.FormatInt(orig, 10),
						after:  strconv.FormatInt(repl, 10),
						apply:  func() { node.Val = repl },
						revert: func() { node.Val = orig },
					})
				}

			case *UnaryExpr:
				walkExpr(ex.X)
			case *FieldExpr:
				walkExpr(ex.X)
			case *IndexExpr:
				walkExpr(ex.BaseExpr)
				walkExpr(ex.Index)
			case *StructLitExpr:
				for _, fld := range ex.Fields {
					walkExpr(fld.Value)
				}
			case *CallExpr:
				if ex.Callee == "proof_assert" {
					return
				}
				for _, a := range ex.Args {
					walkExpr(a.Expr)
				}
			}
		}

		walkStmts = func(stmts []Stmt) {
			for _, st := range stmts {
				switch s := st.(type) {
				case *VarDeclStmt:
					if s.Ghost {
						continue
					}
					walkExpr(s.Init)
				case *GhostBlockStmt:
					continue
				case *AssignStmt:
					walkExpr(s.Value)
				case *FieldAssignStmt:
					walkExpr(s.Value)
				case *IndexAssignStmt:
					walkExpr(s.Index)
					walkExpr(s.Value)
				case *ReturnStmt:
					walkExpr(s.Value)
					for _, v := range s.Values {
						walkExpr(v)
					}
				case *IfStmt:
					// Mutation 5: flip if-guard condition
					node := s
					origCond := node.Cond
					flipped := &UnaryExpr{Op: "!", X: origCond, Span: origCond.exprSpan()}
					sites = append(sites, viperMutationSite{
						fn:     fn.Name,
						file:   fnFile,
						span:   node.Span,
						kind:   "flip_if_guard",
						before: "if cond",
						after:  "if !cond",
						apply:  func() { node.Cond = flipped },
						revert: func() { node.Cond = origCond },
					})
					walkExpr(s.Cond)
					walkStmts(s.Then)
					walkStmts(s.Else)
				case *WhileStmt:
					walkExpr(s.Cond)
					walkStmts(s.Body)
				case *SwitchStmt:
					walkExpr(s.Expr)
					for _, c := range s.Cases {
						walkStmts(c.Body)
					}
				case *MatchStmt:
					// Mutation 6b: swap first two non-wildcard arms if both lack incompatible bindings
					if len(s.Arms) >= 2 && s.Arms[0].Binding == "" && s.Arms[1].Binding == "" {
						node := s
						orig0 := node.Arms[0].Body
						orig1 := node.Arms[1].Body
						sites = append(sites, viperMutationSite{
							fn:     fn.Name,
							file:   fnFile,
							span:   node.Span,
							kind:   "swap_match_arms",
							before: node.Arms[0].Variant + " / " + node.Arms[1].Variant,
							after:  node.Arms[1].Variant + " / " + node.Arms[0].Variant,
							apply: func() {
								node.Arms[0].Body = orig1
								node.Arms[1].Body = orig0
							},
							revert: func() {
								node.Arms[0].Body = orig0
								node.Arms[1].Body = orig1
							},
						})
					}
					for _, arm := range s.Arms {
						walkStmts(arm.Body)
					}
				case *WithStmt:
					// Mutation 6a: drop `with mut` writeback (tests whether specs verify mutation persistence!)
					if s.IsMut {
						node := s
						sites = append(sites, viperMutationSite{
							fn:     fn.Name,
							file:   fnFile,
							span:   node.Span,
							kind:   "drop_with_mut",
							before: "with mut " + node.Name,
							after:  "with " + node.Name + " (no writeback)",
							apply:  func() { node.IsMut = false },
							revert: func() { node.IsMut = true },
						})
					}
					walkStmts(s.Body)
				case *RegionStmt:
					walkStmts(s.Body)
				case *DeferStmt:
					walkStmts([]Stmt{s.Stmt})
				case *ExprStmt:
					walkExpr(s.Expr)
				}
			}
		}

		walkStmts(fn.Body)
	}
	return sites
}

// viperMutantStatus says what the check of a changed program showed. Only a failed proof counts as
// "killed"; a program the solver could not read or finish says nothing about the promises.
func viperMutantStatus(info *ViperInfo, diag *Diagnostic) string {
	if diag == nil {
		if info != nil && info.Verdict == "verified" {
			return "survived"
		}
		return "invalid"
	}
	if diag.ErrorCode == "E311_VIPER_FAILED" && info != nil && viperProofFailed(info.Diagnostics) {
		return "killed"
	}
	msg := strings.ToLower(diag.Message)
	if strings.Contains(msg, "timed out") || strings.Contains(msg, "timeout") {
		return "timed_out"
	}
	return "invalid"
}

// viperProofFailed reports whether the solver understood the program and rejected one of its
// obligations, as opposed to failing to read or finish it.
func viperProofFailed(diags []ViperMappedDiag) bool {
	failed := false
	for _, d := range diags {
		for _, bad := range []string{"Typechecker error", "Parse error", "Consistency error"} {
			if strings.Contains(d.Message, bad) {
				return false
			}
		}
		for _, ok := range []string{"might not hold", "might fail", "might not be preserved", "might not terminate", "insufficient permission"} {
			failed = failed || (strings.Contains(d.Message, ok) && (d.VprLine > 0 || d.Func != ""))
		}
	}
	return failed
}

// runViperMutate runs single-site AST mutation testing on selected functions of `f`
// and returns kill-rate statistics mapped to exact `.ao` coordinates.
func runViperMutate(f *File, cfg ViperConfig) (*ViperMutateInfo, *Diagnostic) {
	sites := collectViperMutationSites(f, cfg.OnlyFns)
	rep := &ViperMutateInfo{
		Total: len(sites),
	}
	if len(sites) == 0 {
		return rep, nil
	}

	limit := len(sites)
	if cfg.MutateLimit > 0 && cfg.MutateLimit < limit {
		limit = cfg.MutateLimit
	}

	for i := 0; i < limit; i++ {
		site := sites[i]
		site.apply()

		subCfg := cfg
		subCfg.Mutate = false
		subCfg.Vacuity = false // baseline already passed vacuity; focus mutant check on killing the bug
		subCfg.SarifOut = ""
		subCfg.OnlyFns = map[string]bool{site.fn: true}

		_, subInfo, _, subDiag := runViperBatch(f, subCfg, nil)
		site.revert()

		outcome := ViperMutantOutcome{
			ID:     fmt.Sprintf("M%03d", i+1),
			Func:   site.fn,
			File:   site.file,
			Line:   site.span.Line,
			Col:    maxInt(1, site.span.Col),
			Kind:   site.kind,
			Before: site.before,
			After:  site.after,
		}
		if subDiag != nil {
			if subDiag.ErrorCode == "E311_VIPER_UNAVAILABLE" {
				return nil, subDiag
			}
			outcome.Reason = subDiag.Message
		}
		outcome.Status = viperMutantStatus(subInfo, subDiag)
		switch outcome.Status {
		case "killed":
			rep.Killed++
		case "survived":
			rep.Survived++
			outcome.Reason = "spec did not reject this mutant (consider strengthening ensures/invariant)"
		case "timed_out":
			rep.TimedOut++
		default:
			rep.Invalid++
		}
		rep.Outcomes = append(rep.Outcomes, outcome)
	}

	rep.Evaluated = rep.Killed + rep.Survived
	if rep.Evaluated > 0 {
		rep.KillRate = float64(rep.Killed) * 100.0 / float64(rep.Evaluated)
	}
	return rep, nil
}
