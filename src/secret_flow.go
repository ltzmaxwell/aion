package main

import (
	"fmt"
	"strings"
)

// Phase 14B: Static Information-Flow & Non-Interference Checker for `@secret` data.
// Enforces that `@secret`-annotated parameters, local variables, and struct fields cannot leak
// directly, via variable/struct/slice smuggling, or via implicit control flow (branching on a secret)
// into capability sinks (`Net`, `Dir`, `Env`), IO/print builtins, public `mut` outputs, or return values
// without passing through an explicit cryptographic (`sha256`, `ed25519_sign`, `ed25519_pubkey`)
// or audited `declassify(...)` boundary.

func isSecretDeclassifyBuiltin(name string) bool {
	switch name {
	case "declassify", "sha256", "sha256_hex", "sha256_bytes", "ed25519_sign", "ed25519_pubkey":
		return true
	}
	return false
}

func isSecretLeakSinkBuiltin(name string) bool {
	if strings.HasPrefix(name, "print_") || strings.HasPrefix(name, "file_") ||
		strings.HasPrefix(name, "http_") || strings.HasPrefix(name, "tcp_") ||
		strings.HasPrefix(name, "udp_") || strings.HasPrefix(name, "net_") ||
		strings.HasPrefix(name, "env_") {
		return true
	}
	switch name {
	case "chan_send", "chan_send_str", "chan_try_send", "exec_cmd", "write_stdout":
		return true
	}
	return false
}

func (c *Checker) structFieldIsSecret(structName, fieldName string) bool {
	sd, ok := c.structs[structName]
	if !ok {
		return false
	}
	for _, f := range sd.Fields {
		if f.Name == fieldName {
			return f.Secret
		}
	}
	return false
}

func (c *Checker) anyStructHasSecret() bool {
	for _, sd := range c.structs {
		for _, fld := range sd.Fields {
			if fld.Secret {
				return true
			}
		}
	}
	return false
}

func (c *Checker) fnHasAnySecret(fn *FnDecl) bool {
	if c.anyStructHasSecret() {
		return true
	}
	for _, p := range fn.Params {
		if p.Secret {
			return true
		}
	}
	found := false
	var walk func([]Stmt)
	var walkExpr func(Expr)
	walkExpr = func(e Expr) {
		if e == nil || found {
			return
		}
		switch ex := e.(type) {
		case *FnLitExpr:
			for _, p := range ex.Params {
				if p.Secret {
					found = true
					return
				}
			}
			walk(ex.Body)
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *FieldExpr:
			walkExpr(ex.X)
		case *IndexExpr:
			walkExpr(ex.BaseExpr)
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *SliceExpr:
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		case *CallExpr:
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		}
	}
	walk = func(ss []Stmt) {
		for _, st := range ss {
			if found {
				return
			}
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Secret {
					found = true
					return
				}
				walkExpr(s.Init)
			case *MultiVarDeclStmt:
				walkExpr(s.Init)
			case *MultiAssignStmt:
				walkExpr(s.Init)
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
			case *ExprStmt:
				walkExpr(s.Expr)
			case *IfStmt:
				walkExpr(s.Cond)
				walk(s.Then)
				walk(s.Else)
			case *WhileStmt:
				walkExpr(s.Cond)
				walk(s.Body)
			case *RegionStmt:
				walk(s.Body)
			case *WithStmt:
				walkExpr(s.Target)
				walk(s.Body)
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					walk(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						walkExpr(v)
					}
					walk(sc.Body)
				}
			case *DeferStmt:
				walk([]Stmt{s.Stmt})
			}
		}
	}
	walk(fn.Body)
	return found
}

// checkSecretFlow validates non-interference for all `@secret` values inside fn.
func (c *Checker) checkSecretFlow(fn *FnDecl) *Diagnostic {
	if fn == nil || fn.Imported || fn.ExternABI != "" || fn.Ghost {
		return nil
	}
	if !c.fnHasAnySecret(fn) {
		return nil
	}

	secretVars := map[string]bool{}
	varTypes := map[string]TypeRef{}
	for _, p := range fn.Params {
		varTypes[p.Name] = p.Type
		if p.Secret {
			secretVars[p.Name] = true
		}
	}

	var exprIsSecret func(Expr) bool
	exprIsSecret = func(e Expr) bool {
		if e == nil {
			return false
		}
		switch x := e.(type) {
		case *IdentExpr:
			return secretVars[x.Name]
		case *UnaryExpr:
			return exprIsSecret(x.X)
		case *BinaryExpr:
			return exprIsSecret(x.Left) || exprIsSecret(x.Right)
		case *FieldExpr:
			if ty, ok := c.exprTypes[x.X]; ok {
				sn := ty.Name
				if sn == "Ref" {
					sn = ty.DType
				}
				if c.structFieldIsSecret(sn, x.Field) {
					return true
				}
			} else if id, ok := x.X.(*IdentExpr); ok {
				if ty, ok2 := varTypes[id.Name]; ok2 {
					sn := ty.Name
					if sn == "Ref" {
						sn = ty.DType
					}
					if c.structFieldIsSecret(sn, x.Field) {
						return true
					}
				}
			}
			return exprIsSecret(x.X)
		case *IndexExpr:
			if secretVars[x.Base] {
				return true
			}
			if exprIsSecret(x.BaseExpr) || exprIsSecret(x.Index) {
				return true
			}
			for _, r := range x.Rest {
				if exprIsSecret(r) {
					return true
				}
			}
		case *SliceExpr:
			if secretVars[x.Base] {
				return true
			}
			return exprIsSecret(x.Lo) || exprIsSecret(x.Hi)
		case *StructLitExpr:
			// A struct literal is only marked wholesale-secret if a secret flows into a non-secret field
			// (which is caught explicitly below); reading individual `@secret` fields is handled by FieldExpr.
			return false
		case *CallExpr:
			if isSecretDeclassifyBuiltin(x.Callee) {
				return false
			}
			if secretVars[x.Callee] {
				return true
			}
			if x.Callee == "len" || x.Callee == "is_nil" {
				// Length/nil-ness of secret slice/ref can also leak secret info if derived from secret value.
				for _, a := range x.Args {
					if exprIsSecret(a.Expr) {
						return true
					}
				}
				return false
			}
			for _, a := range x.Args {
				if exprIsSecret(a.Expr) {
					return true
				}
			}
		}
		return false
	}

	var checkStmts func(ss []Stmt, secretPC bool) *Diagnostic
	var checkExprSinks func(e Expr, secretPC bool) *Diagnostic
	checkExprSinks = func(e Expr, secretPC bool) *Diagnostic {
		if e == nil {
			return nil
		}
		switch x := e.(type) {
		case *FnLitExpr:
			savedVars := make(map[string]bool, len(secretVars))
			for k, v := range secretVars {
				savedVars[k] = v
			}
			savedTypes := make(map[string]TypeRef, len(varTypes))
			for k, v := range varTypes {
				savedTypes[k] = v
			}
			for _, p := range x.Params {
				varTypes[p.Name] = p.Type
				if p.Secret {
					secretVars[p.Name] = true
				} else {
					delete(secretVars, p.Name)
				}
			}
			d := checkStmts(x.Body, secretPC)
			secretVars = savedVars
			varTypes = savedTypes
			return d
		case *UnaryExpr:
			return checkExprSinks(x.X, secretPC)
		case *BinaryExpr:
			if d := checkExprSinks(x.Left, secretPC); d != nil {
				return d
			}
			return checkExprSinks(x.Right, secretPC)
		case *FieldExpr:
			return checkExprSinks(x.X, secretPC)
		case *IndexExpr:
			if d := checkExprSinks(x.BaseExpr, secretPC); d != nil {
				return d
			}
			if d := checkExprSinks(x.Index, secretPC); d != nil {
				return d
			}
			for _, r := range x.Rest {
				if d := checkExprSinks(r, secretPC); d != nil {
					return d
				}
			}
		case *SliceExpr:
			if d := checkExprSinks(x.Lo, secretPC); d != nil {
				return d
			}
			return checkExprSinks(x.Hi, secretPC)
		case *StructLitExpr:
			sd := c.structs[x.TypeName]
			for i, fld := range x.Fields {
				if d := checkExprSinks(fld.Value, secretPC); d != nil {
					return d
				}
				fname := fld.Name
				if fname == "" && sd != nil && i < len(sd.Fields) {
					fname = sd.Fields[i].Name
				}
				if sd != nil && !c.structFieldIsSecret(sd.Name, fname) && exprIsSecret(fld.Value) {
					return &Diagnostic{
						ErrorCode:     "E109_SECRET_FLOW_LEAK",
						File:          c.file,
						Span:          x.Span,
						Message:       fmt.Sprintf("cannot smuggle `@secret` value into non-secret field `%s.%s`", sd.Name, fname),
						SuggestedEdit: fmt.Sprintf("annotate field `%s` with `@secret` or pass through `sha256`/`ed25519_sign`/`declassify`", fname),
					}
				}
			}
		case *CallExpr:
			for _, a := range x.Args {
				if d := checkExprSinks(a.Expr, secretPC); d != nil {
					return d
				}
			}
			if isSecretDeclassifyBuiltin(x.Callee) {
				return nil
			}
			// Check capability and interface method calls: Net.*, Dir.*, IO.*, Exec.*, OS.*, and interface dynamic dispatch.
			if dot := strings.IndexByte(x.Callee, '.'); dot > 0 {
				recv := x.Callee[:dot]
				meth := x.Callee[dot+1:]
				if rty, ok := varTypes[recv]; ok && isCapType(rty.Name) {
					if secretPC {
						return &Diagnostic{
							ErrorCode:     "E109_SECRET_FLOW_LEAK",
							File:          c.file,
							Span:          x.Span,
							Message:       fmt.Sprintf("implicit secret control flow cannot invoke capability sink `%s.%s`", rty.Name, meth),
							SuggestedEdit: "move capability calls out of `@secret`-dependent branches or audit with `declassify(...)`",
						}
					}
					for _, a := range x.Args {
						if exprIsSecret(a.Expr) {
							return &Diagnostic{
								ErrorCode:     "E109_SECRET_FLOW_LEAK",
								File:          c.file,
								Span:          a.Span,
								Message:       fmt.Sprintf("`@secret` value cannot flow into capability sink `%s.%s`", rty.Name, meth),
								SuggestedEdit: "hash/sign with `sha256`/`ed25519_sign` or explicitly audit with `declassify(...)`",
							}
						}
					}
				} else if ok {
					if _, isIface := c.ifaces[rty.Name]; isIface {
						if secretPC {
							return &Diagnostic{
								ErrorCode:     "E109_SECRET_FLOW_LEAK",
								File:          c.file,
								Span:          x.Span,
								Message:       fmt.Sprintf("implicit secret control flow cannot invoke interface method `%s.%s`", rty.Name, meth),
								SuggestedEdit: "move interface dispatch out of `@secret`-dependent branches or audit with `declassify(...)`",
							}
						}
						for _, a := range x.Args {
							if exprIsSecret(a.Expr) {
								return &Diagnostic{
									ErrorCode:     "E109_SECRET_FLOW_LEAK",
									File:          c.file,
									Span:          a.Span,
									Message:       fmt.Sprintf("`@secret` value cannot flow into interface method `%s.%s`", rty.Name, meth),
									SuggestedEdit: "call a concrete function with an `@secret` parameter or audit with `declassify(...)`",
								}
							}
						}
					}
				}
			}
			// Ambient IO / network / print / chan sinks
			if isSecretLeakSinkBuiltin(x.Callee) {
				if secretPC {
					return &Diagnostic{
						ErrorCode:     "E109_SECRET_FLOW_LEAK",
						File:          c.file,
						Span:          x.Span,
						Message:       fmt.Sprintf("implicit secret control flow cannot invoke output sink %q", x.Callee),
						SuggestedEdit: "avoid branching on `@secret` data around output sinks",
					}
				}
				for _, a := range x.Args {
					if exprIsSecret(a.Expr) {
						return &Diagnostic{
							ErrorCode:     "E109_SECRET_FLOW_LEAK",
							File:          c.file,
							Span:          a.Span,
							Message:       fmt.Sprintf("`@secret` value cannot flow into output sink %q", x.Callee),
							SuggestedEdit: "never log/write raw secrets; use `sha256`/`ed25519_sign` or explicit `declassify(...)`",
						}
					}
				}
			}
			// Mutating a non-secret slice/map via push/map_set/map_del with a secret key or element
			if (x.Callee == "push" || x.Callee == "map_set" || x.Callee == "map_del") && len(x.Args) >= 2 {
				if rid := rootIdent(x.Args[0].Expr); rid != nil && !secretVars[rid.Name] {
					argSecret := secretPC
					for _, a := range x.Args[1:] {
						if exprIsSecret(a.Expr) {
							argSecret = true
							break
						}
					}
					if argSecret {
						return &Diagnostic{
							ErrorCode:     "E109_SECRET_FLOW_LEAK",
							File:          c.file,
							Span:          x.Span,
							Message:       fmt.Sprintf("cannot smuggle `@secret` value into non-secret container %q via %s", rid.Name, x.Callee),
							SuggestedEdit: fmt.Sprintf("annotate %q with `@secret` or declassify the value explicitly", rid.Name),
						}
					}
				}
			}
			// Passing a secret argument into a user function's non-@secret parameter,
			// or mutating a non-secret binding via a `mut` parameter under secretPC.
			if callee, ok := c.funcs[x.Callee]; ok && !callee.Ghost {
				for i, a := range x.Args {
					if i < len(callee.Params) {
						if !callee.Params[i].Secret && exprIsSecret(a.Expr) {
							return &Diagnostic{
								ErrorCode:     "E109_SECRET_FLOW_LEAK",
								File:          c.file,
								Span:          a.Span,
								Message:       fmt.Sprintf("cannot pass `@secret` value to non-secret parameter %q of %q", callee.Params[i].Name, callee.Name),
								SuggestedEdit: fmt.Sprintf("mark parameter %q as `@secret` or pass through `sha256`/`ed25519_sign`/`declassify`", callee.Params[i].Name),
							}
						}
						if secretPC && (callee.Params[i].Mode == ModeMut || a.Mode == ModeMut) {
							if rid := rootIdent(a.Expr); rid != nil && !secretVars[rid.Name] {
								return &Diagnostic{
									ErrorCode:     "E109_SECRET_FLOW_LEAK",
									File:          c.file,
									Span:          a.Span,
									Message:       fmt.Sprintf("implicit secret control flow cannot mutate non-secret binding %q via `mut` parameter of %q", rid.Name, callee.Name),
									SuggestedEdit: fmt.Sprintf("declare %q with `@secret` or avoid mutating public state inside `@secret`-dependent branches", rid.Name),
								}
							}
						}
					}
				}
			} else if fty, ok := varTypes[x.Callee]; ok && fty.Name == "Func" {
				if secretPC {
					return &Diagnostic{
						ErrorCode:     "E109_SECRET_FLOW_LEAK",
						File:          c.file,
						Span:          x.Span,
						Message:       fmt.Sprintf("implicit secret control flow cannot invoke indirect function value %q", x.Callee),
						SuggestedEdit: "move indirect closure calls out of `@secret`-dependent branches or audit with `declassify(...)`",
					}
				}
				for _, a := range x.Args {
					if exprIsSecret(a.Expr) {
						return &Diagnostic{
							ErrorCode:     "E109_SECRET_FLOW_LEAK",
							File:          c.file,
							Span:          a.Span,
							Message:       fmt.Sprintf("cannot pass `@secret` value to indirect function value %q", x.Callee),
							SuggestedEdit: "call a named function with an `@secret` parameter or declassify explicitly",
						}
					}
				}
			}
		}
		return nil
	}

	checkStmts = func(ss []Stmt, secretPC bool) *Diagnostic {
		for _, st := range ss {
			switch s := st.(type) {
			case *GhostBlockStmt:
				continue
			case *VarDeclStmt:
				if s.Ghost {
					continue
				}
				if d := checkExprSinks(s.Init, secretPC); d != nil {
					return d
				}
				if s.Type != nil {
					varTypes[s.Name] = *s.Type
				} else if ty, ok := c.exprTypes[s.Init]; ok {
					varTypes[s.Name] = ty
				}
				if s.Secret || secretPC || exprIsSecret(s.Init) {
					secretVars[s.Name] = true
				}
			case *MultiVarDeclStmt:
				if d := checkExprSinks(s.Init, secretPC); d != nil {
					return d
				}
				var retTypes []TypeRef
				if ce, ok := s.Init.(*CallExpr); ok {
					if bRets, bok := c.builtinMultiRetTypes(ce); bok {
						retTypes = bRets
					} else if callee, fok := c.funcs[ce.Callee]; fok {
						retTypes = callee.RetTypes
					}
				}
				tainted := secretPC || exprIsSecret(s.Init)
				for i, nm := range s.Names {
					if nm == "_" {
						continue
					}
					if i < len(retTypes) {
						varTypes[nm] = retTypes[i]
					}
					if tainted {
						secretVars[nm] = true
					}
				}
			case *MultiAssignStmt:
				if d := checkExprSinks(s.Init, secretPC); d != nil {
					return d
				}
				tainted := secretPC || exprIsSecret(s.Init)
				if tainted {
					for _, nm := range s.Names {
						if nm != "_" && !secretVars[nm] {
							return &Diagnostic{
								ErrorCode:     "E109_SECRET_FLOW_LEAK",
								File:          c.file,
								Span:          s.Span,
								Message:       fmt.Sprintf("cannot flow `@secret` data (or secret branch) into non-secret variable %q", nm),
								SuggestedEdit: fmt.Sprintf("declare %q with `@secret` or explicitly audit with `declassify(...)`", nm),
							}
						}
					}
				}
			case *AssignStmt:
				if d := checkExprSinks(s.Value, secretPC); d != nil {
					return d
				}
				if !secretVars[s.Name] && (secretPC || exprIsSecret(s.Value)) {
					return &Diagnostic{
						ErrorCode:     "E109_SECRET_FLOW_LEAK",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("cannot flow `@secret` data (or secret branch) into non-secret variable %q", s.Name),
						SuggestedEdit: fmt.Sprintf("declare %q with `@secret` or explicitly audit with `declassify(...)`", s.Name),
					}
				}
			case *FieldAssignStmt:
				if d := checkExprSinks(s.Value, secretPC); d != nil {
					return d
				}
				isSecretField := secretVars[s.Base]
				if ty, ok := varTypes[s.Base]; ok {
					sn := ty.Name
					if sn == "Ref" {
						sn = ty.DType
					}
					if c.structFieldIsSecret(sn, s.Field) {
						isSecretField = true
					}
				}
				if !isSecretField && (secretPC || exprIsSecret(s.Value)) {
					return &Diagnostic{
						ErrorCode:     "E109_SECRET_FLOW_LEAK",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("cannot flow `@secret` data into non-secret field `%s.%s`", s.Base, s.Field),
						SuggestedEdit: "mark the target field `@secret` or declassify explicitly",
					}
				}
			case *IndexAssignStmt:
				if d := checkExprSinks(s.Index, secretPC); d != nil {
					return d
				}
				if d := checkExprSinks(s.Value, secretPC); d != nil {
					return d
				}
				if !secretVars[s.Base] && (secretPC || exprIsSecret(s.Value) || exprIsSecret(s.Index)) {
					return &Diagnostic{
						ErrorCode:     "E109_SECRET_FLOW_LEAK",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("cannot flow `@secret` data into non-secret slice %q", s.Base),
						SuggestedEdit: fmt.Sprintf("declare %q with `@secret` or declassify explicitly", s.Base),
					}
				}
			case *ReturnStmt:
				if len(s.Values) > 0 {
					for _, v := range s.Values {
						if d := checkExprSinks(v, secretPC); d != nil {
							return d
						}
						if exprIsSecret(v) || secretPC {
							return &Diagnostic{
								ErrorCode:     "E109_SECRET_FLOW_LEAK",
								File:          c.file,
								Span:          s.Span,
								Message:       fmt.Sprintf("cannot return `@secret` value directly from %q", fn.Name),
								SuggestedEdit: "return a cryptographic digest/signature (`sha256`/`ed25519_sign`) or explicitly `declassify(...)`",
							}
						}
					}
				} else if s.Value != nil {
					if d := checkExprSinks(s.Value, secretPC); d != nil {
						return d
					}
					if exprIsSecret(s.Value) || secretPC {
						return &Diagnostic{
							ErrorCode:     "E109_SECRET_FLOW_LEAK",
							File:          c.file,
							Span:          s.Span,
							Message:       fmt.Sprintf("cannot return `@secret` value directly from %q", fn.Name),
							SuggestedEdit: "return a cryptographic digest/signature (`sha256`/`ed25519_sign`) or explicitly `declassify(...)`",
						}
					}
				} else if secretPC {
					return &Diagnostic{
						ErrorCode:     "E109_SECRET_FLOW_LEAK",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("implicit secret control flow cannot execute early return in %q", fn.Name),
						SuggestedEdit: "avoid returning early inside `@secret`-dependent branches or explicitly `declassify(...)`",
					}
				}
			case *BreakStmt:
				if secretPC {
					return &Diagnostic{
						ErrorCode:     "E109_SECRET_FLOW_LEAK",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("implicit secret control flow cannot execute `break` in %q", fn.Name),
						SuggestedEdit: "avoid breaking loops on `@secret` conditions or explicitly `declassify(...)`",
					}
				}
			case *ContinueStmt:
				if secretPC {
					return &Diagnostic{
						ErrorCode:     "E109_SECRET_FLOW_LEAK",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("implicit secret control flow cannot execute `continue` in %q", fn.Name),
						SuggestedEdit: "avoid continuing loops on `@secret` conditions or explicitly `declassify(...)`",
					}
				}
			case *IfStmt:
				if d := checkExprSinks(s.Cond, secretPC); d != nil {
					return d
				}
				subPC := secretPC || exprIsSecret(s.Cond)
				if d := checkStmts(s.Then, subPC); d != nil {
					return d
				}
				if d := checkStmts(s.Else, subPC); d != nil {
					return d
				}
			case *WhileStmt:
				if d := checkExprSinks(s.Cond, secretPC); d != nil {
					return d
				}
				subPC := secretPC || exprIsSecret(s.Cond)
				if d := checkStmts(s.Body, subPC); d != nil {
					return d
				}
			case *MatchStmt:
				if d := checkExprSinks(s.Expr, secretPC); d != nil {
					return d
				}
				subPC := secretPC || exprIsSecret(s.Expr)
				for _, arm := range s.Arms {
					if d := checkStmts(arm.Body, subPC); d != nil {
						return d
					}
				}
			case *SwitchStmt:
				if d := checkExprSinks(s.Expr, secretPC); d != nil {
					return d
				}
				subPC := secretPC || exprIsSecret(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						if d := checkExprSinks(v, subPC); d != nil {
							return d
						}
						if exprIsSecret(v) {
							subPC = true
						}
					}
					if d := checkStmts(sc.Body, subPC); d != nil {
						return d
					}
				}
			case *RegionStmt:
				if d := checkStmts(s.Body, secretPC); d != nil {
					return d
				}
			case *WithStmt:
				if d := checkExprSinks(s.Target, secretPC); d != nil {
					return d
				}
				prevTy, hadTy := varTypes[s.Name]
				prevSec, hadSec := secretVars[s.Name]
				if tty, ok := c.exprTypes[s.Target]; ok && tty.Name != "" {
					if tty.Name == "Mutex" && tty.DType != "" {
						varTypes[s.Name] = c.elemTypeFromKey(tty.DType, s.Span)
					} else {
						varTypes[s.Name] = tty
					}
				}
				if exprIsSecret(s.Target) {
					secretVars[s.Name] = true
				} else {
					delete(secretVars, s.Name)
				}
				d := checkStmts(s.Body, secretPC)
				if hadTy {
					varTypes[s.Name] = prevTy
				} else {
					delete(varTypes, s.Name)
				}
				if hadSec {
					secretVars[s.Name] = prevSec
				} else {
					delete(secretVars, s.Name)
				}
				if d != nil {
					return d
				}
			case *DeferStmt:
				if d := checkStmts([]Stmt{s.Stmt}, secretPC); d != nil {
					return d
				}
			case *ExprStmt:
				if d := checkExprSinks(s.Expr, secretPC); d != nil {
					return d
				}
			}
		}
		return nil
	}

	return checkStmts(fn.Body, false)
}
