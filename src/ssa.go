package main

import (
	"fmt"
	"sort"
	"strings"
)

// Typed SSA Mid-Level IR (M74)
// Sits between Aion's checked/proven HIR and all codegen targets (C11, Metal, MLIR, CUDA).
// Preserves MVS non-aliasing (`noalias` on `mut` slices from E102 exclusivity),
// Perceus RC in-place reuse hints (`@reuse_inplace`), and structured parallel/reduction loop info.

type SSAModule struct {
	Package string
	Funcs   []*SSAFunc
}

type SSAParam struct {
	Name         string
	Type         string // "i64", "f32", "f64", "bool", "slice:f32", "slice:u8", "slice:i64", ...
	Mode         PassMode
	NoAlias      bool
	ReuseInPlace bool
}

type SSAInstr struct {
	Res  string
	Op   string
	Type string
	Args []string
	Attr string
}

type SSABlock struct {
	Label  string
	Instrs []SSAInstr
}

type SSALoop struct {
	IndVar      string
	InitVal     string
	UpperVal    string
	Step        int64
	Kind        string // "parallel", "reduction", "sequential"
	ReduceVar   string
	ReduceOp    string // "add", "max"
	Reads       []string
	Writes      []string
	Stmt        *WhileStmt
}

type SSAFunc struct {
	Name        string
	Attr        string // "", "pure", "kernel", "simd"
	Params      []SSAParam
	RetType     string
	Blocks      []*SSABlock
	Loops       []*SSALoop
	Contracts   []Contract
	SourceFn    *FnDecl
	HasParallel bool
}

func typeRefToSSAType(t TypeRef) string {
	switch t.Name {
	case "", "void":
		return "void"
	case "Slice":
		if t.DType != "" {
			return "slice:" + t.DType
		}
		if len(t.Inner) == 1 {
			return "slice:" + typeRefToSSAType(*t.Inner[0])
		}
		return "slice:i64"
	case "Ref":
		if t.DType != "" {
			return "ref:" + t.DType
		}
		return "ref:any"
	case "Map":
		return "map:" + t.DType
	default:
		return t.Name
	}
}

type ssaBuilder struct {
	fn       *SSAFunc
	cur      *SSABlock
	nextVal  int
	nextBlk  int
	varTypes map[string]string
	varVals  map[string]string
}

func (b *ssaBuilder) fresh(prefix string) string {
	b.nextVal++
	return fmt.Sprintf("%%%s%d", prefix, b.nextVal)
}

func (b *ssaBuilder) emit(res, op, ty string, args ...string) string {
	b.cur.Instrs = append(b.cur.Instrs, SSAInstr{Res: res, Op: op, Type: ty, Args: args})
	return res
}

func (b *ssaBuilder) emitAttr(res, op, ty, attr string, args ...string) string {
	b.cur.Instrs = append(b.cur.Instrs, SSAInstr{Res: res, Op: op, Type: ty, Args: args, Attr: attr})
	return res
}

func buildSSAModule(f *File) *SSAModule {
	mod := &SSAModule{Package: f.Package}
	for _, fn := range f.Funcs {
		if fn.Imported || fn.ExternABI != "" || len(fn.TypeParams) > 0 {
			continue
		}
		sf := lowerFnToSSA(fn)
		analyzeSSAMemoryAndLoops(sf)
		mod.Funcs = append(mod.Funcs, sf)
	}
	return mod
}

func lowerFnToSSA(fn *FnDecl) *SSAFunc {
	sf := &SSAFunc{
		Name:      fn.Name,
		Attr:      fn.Attr,
		RetType:   typeRefToSSAType(fn.RetType),
		Contracts: fn.Contracts,
		SourceFn:  fn,
	}
	entry := &SSABlock{Label: "entry"}
	sf.Blocks = append(sf.Blocks, entry)

	b := &ssaBuilder{
		fn:       sf,
		cur:      entry,
		varTypes: map[string]string{},
		varVals:  map[string]string{},
	}
	for _, p := range fn.Params {
		st := typeRefToSSAType(p.Type)
		sp := SSAParam{
			Name: p.Name,
			Type: st,
			Mode: p.Mode,
			// Aion static E102_MUT_ALIAS law guarantees mut slice params never alias any other param!
			NoAlias:      p.Mode == ModeMut && strings.HasPrefix(st, "slice:"),
			ReuseInPlace: p.Mode == ModeMut && strings.HasPrefix(st, "slice:"),
		}
		sf.Params = append(sf.Params, sp)
		b.varTypes[p.Name] = st
		b.varVals[p.Name] = "%" + p.Name
	}
	b.lowerStmts(fn.Body)
	return sf
}

func (b *ssaBuilder) lowerStmts(stmts []Stmt) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			v, ty := b.lowerExpr(s.Init)
			if s.Type != nil && s.Type.Name != "" {
				ty = typeRefToSSAType(*s.Type)
			}
			b.varTypes[s.Name] = ty
			if s.Mutable {
				slot := b.fresh(s.Name + "_")
				b.emitAttr(slot, "alloca_init", ty, "mut", v)
				b.varVals[s.Name] = slot
			} else {
				b.varVals[s.Name] = v
			}
		case *AssignStmt:
			v, ty := b.lowerExpr(s.Value)
			if oldTy, ok := b.varTypes[s.Name]; ok {
				ty = oldTy
			}
			slot := b.varVals[s.Name]
			if slot == "" {
				slot = "%" + s.Name
			}
			b.emit("", "assign", ty, slot, v)
		case *IndexAssignStmt:
			idx, _ := b.lowerExpr(s.Index)
			val, vty := b.lowerExpr(s.Value)
			base := b.varVals[s.Base]
			if base == "" {
				base = "%" + s.Base
			}
			attr := ""
			for _, p := range b.fn.Params {
				if p.Name == s.Base && p.ReuseInPlace {
					attr = "@reuse_inplace noalias"
					break
				}
			}
			b.emitAttr("", "store", vty, attr, base, idx, val)
		case *IfStmt:
			cond, _ := b.lowerExpr(s.Cond)
			b.emit("", "if_begin", "void", cond)
			b.lowerStmts(s.Then)
			if len(s.Else) > 0 {
				b.emit("", "if_else", "void")
				b.lowerStmts(s.Else)
			}
			b.emit("", "if_end", "void")
		case *WhileStmt:
			lp := classifyWhileLoop(s, b.varVals)
			if lp != nil {
				b.fn.Loops = append(b.fn.Loops, lp)
			}
			cond, _ := b.lowerExpr(s.Cond)
			attr := "loop"
			if lp != nil {
				attr = fmt.Sprintf("loop:%s iv=%s step=%d", lp.Kind, lp.IndVar, lp.Step)
			}
			b.emitAttr("", "loop_begin", "void", attr, cond)
			b.lowerStmts(s.Body)
			b.emit("", "loop_end", "void")
		case *RegionStmt:
			b.emitAttr("", "region_enter", "void", s.Name)
			b.lowerStmts(s.Body)
			b.emitAttr("", "region_exit", "void", s.Name)
		case *ReturnStmt:
			if s.Value != nil {
				v, ty := b.lowerExpr(s.Value)
				b.emit("", "ret", ty, v)
			} else if len(s.Values) > 0 {
				var vs []string
				for _, ve := range s.Values {
					v, _ := b.lowerExpr(ve)
					vs = append(vs, v)
				}
				b.emit("", "ret_multi", "tuple", vs...)
			} else {
				b.emit("", "ret", "void")
			}
		case *ExprStmt:
			b.lowerExpr(s.Expr)
		}
	}
}

func (b *ssaBuilder) lowerExpr(e Expr) (string, string) {
	if e == nil {
		return "0", "void"
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		return b.emit(b.fresh("c"), "const_i64", "i64", fmt.Sprintf("%d", ex.Val)), "i64"
	case *FloatLitExpr:
		return b.emit(b.fresh("f"), "const_f32", "f32", ex.Text), "f32"
	case *BoolLitExpr:
		if ex.Val {
			return b.emit(b.fresh("b"), "const_bool", "bool", "true"), "bool"
		}
		return b.emit(b.fresh("b"), "const_bool", "bool", "false"), "bool"
	case *StrLitExpr:
		return b.emit(b.fresh("s"), "const_str", "str", fmt.Sprintf("%q", ex.Val)), "str"
	case *IdentExpr:
		ty := b.varTypes[ex.Name]
		if ty == "" {
			ty = "i64"
		}
		v := b.varVals[ex.Name]
		if v == "" {
			v = "%" + ex.Name
		}
		return v, ty
	case *UnaryExpr:
		x, ty := b.lowerExpr(ex.X)
		return b.emit(b.fresh("u"), "unary_"+ex.Op, ty, x), ty
	case *BinaryExpr:
		l, lty := b.lowerExpr(ex.Left)
		r, rty := b.lowerExpr(ex.Right)
		resTy := lty
		if rty == "f32" || rty == "f64" {
			resTy = rty
		}
		switch ex.Op {
		case "==", "!=", "<", "<=", ">", ">=", "&&", "||":
			resTy = "bool"
		}
		return b.emit(b.fresh("v"), ssaBinOp(ex.Op, resTy), resTy, l, r), resTy
	case *IndexExpr:
		var base, bty string
		if ex.BaseExpr != nil {
			base, bty = b.lowerExpr(ex.BaseExpr)
		} else {
			base = b.varVals[ex.Base]
			if base == "" {
				base = "%" + ex.Base
			}
			bty = b.varTypes[ex.Base]
		}
		idx, _ := b.lowerExpr(ex.Index)
		ety := strings.TrimPrefix(bty, "slice:")
		if ety == bty || ety == "" {
			ety = "f32"
		}
		return b.emit(b.fresh("ld"), "load", ety, base, idx), ety
	case *CallExpr:
		var args []string
		var firstTy string
		for i, a := range ex.Args {
			av, at := b.lowerExpr(a.Expr)
			if i == 0 {
				firstTy = at
			}
			args = append(args, av)
		}
		rty := "i64"
		switch ex.Callee {
		case "f32", "exp", "sqrt", "rsqrt", "cos", "sin", "log", "pow":
			rty = "f32"
			if firstTy == "f64" {
				rty = "f64"
			}
		case "f64":
			rty = "f64"
		case "len":
			rty = "i64"
		}
		all := append([]string{"@" + ex.Callee}, args...)
		return b.emit(b.fresh("call"), "call", rty, all...), rty
	}
	return b.emit(b.fresh("x"), "opaque", "i64"), "i64"
}

func ssaBinOp(op, ty string) string {
	isFloat := ty == "f32" || ty == "f64"
	switch op {
	case "+":
		if isFloat {
			return "fadd"
		}
		return "add"
	case "-":
		if isFloat {
			return "fsub"
		}
		return "sub"
	case "*":
		if isFloat {
			return "fmul"
		}
		return "mul"
	case "/":
		if isFloat {
			return "fdiv"
		}
		return "div"
	case "%":
		return "rem"
	default:
		return "cmp_" + op
	}
}

// classifyWhileLoop detects structured counting loops `for i < N { ...; i = i + 1 }`
// and classifies them as `parallel` (independent element writes `out[i] = ...`) vs `reduction` (`acc = acc + ...`).
func classifyWhileLoop(ws *WhileStmt, _ map[string]string) *SSALoop {
	bin, ok := ws.Cond.(*BinaryExpr)
	if !ok || (bin.Op != "<" && bin.Op != "<=") {
		return nil
	}
	ivIdent, ok := bin.Left.(*IdentExpr)
	if !ok {
		return nil
	}
	iv := ivIdent.Name
	step := int64(0)
	reads := map[string]bool{}
	writes := map[string]bool{}
	reduceVar := ""
	reduceOp := ""
	hasLoopCarriedDep := false

	var scan func(stmts []Stmt)
	scan = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *AssignStmt:
				if s.Name == iv {
					if b, ok := s.Value.(*BinaryExpr); ok && b.Op == "+" {
						if li, ok := b.Left.(*IdentExpr); ok && li.Name == iv {
							if k, ok := b.Right.(*IntLitExpr); ok {
								step = k.Val
							}
						}
					}
				} else if b, ok := s.Value.(*BinaryExpr); ok && b.Op == "+" {
					if li, ok := b.Left.(*IdentExpr); ok && li.Name == s.Name {
						reduceVar = s.Name
						reduceOp = "add"
					}
				}
				scanExprReads(s.Value, reads)
			case *IndexAssignStmt:
				writes[s.Base] = true
				scanExprReads(s.Index, reads)
				scanExprReads(s.Value, reads)
				if reads[s.Base] {
					// Check if read & write use identical index `iv` (safe in-place elementwise!)
					if id, ok := s.Index.(*IdentExpr); !ok || id.Name != iv {
						hasLoopCarriedDep = true
					}
				}
			case *VarDeclStmt:
				scanExprReads(s.Init, reads)
			case *IfStmt:
				scanExprReads(s.Cond, reads)
				scan(s.Then)
				scan(s.Else)
			case *WhileStmt:
				hasLoopCarriedDep = true
				scan(s.Body)
			}
		}
	}
	scan(ws.Body)
	if step <= 0 {
		return nil
	}
	kind := "sequential"
	if reduceVar != "" && len(writes) == 0 {
		kind = "reduction"
	} else if len(writes) > 0 && !hasLoopCarriedDep {
		kind = "parallel"
	}
	rList := sortedKeys(reads)
	wList := sortedKeys(writes)
	return &SSALoop{
		IndVar:    iv,
		InitVal:   "0",
		UpperVal:  exprSummary(bin.Right),
		Step:      step,
		Kind:      kind,
		ReduceVar: reduceVar,
		ReduceOp:  reduceOp,
		Reads:     rList,
		Writes:    wList,
		Stmt:      ws,
	}
}

func scanExprReads(e Expr, reads map[string]bool) {
	if e == nil {
		return
	}
	switch x := e.(type) {
	case *IndexExpr:
		if x.Base != "" {
			reads[x.Base] = true
		}
		scanExprReads(x.BaseExpr, reads)
		scanExprReads(x.Index, reads)
	case *BinaryExpr:
		scanExprReads(x.Left, reads)
		scanExprReads(x.Right, reads)
	case *UnaryExpr:
		scanExprReads(x.X, reads)
	case *CallExpr:
		for _, a := range x.Args {
			scanExprReads(a.Expr, reads)
		}
	}
}

func exprSummary(e Expr) string {
	switch x := e.(type) {
	case *IdentExpr:
		return x.Name
	case *IntLitExpr:
		return fmt.Sprintf("%d", x.Val)
	case *BinaryExpr:
		return fmt.Sprintf("(%s %s %s)", exprSummary(x.Left), x.Op, exprSummary(x.Right))
	default:
		return "N"
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func analyzeSSAMemoryAndLoops(sf *SSAFunc) {
	for _, lp := range sf.Loops {
		if lp.Kind == "parallel" {
			sf.HasParallel = true
		}
	}
}

// FormatSSA renders a human- and tool-readable Typed SSA dump (`aionc emit-ssa`).
func FormatSSA(mod *SSAModule) string {
	var b strings.Builder
	fmt.Fprintf(&b, "; Aion Typed SSA IR (package %s)\n\n", mod.Package)
	for _, fn := range mod.Funcs {
		if fn.Attr != "" {
			fmt.Fprintf(&b, "@%s ", fn.Attr)
		}
		var ps []string
		for _, p := range fn.Params {
			ann := ""
			if p.NoAlias {
				ann += " noalias"
			}
			if p.ReuseInPlace {
				ann += " @reuse_inplace"
			}
			ps = append(ps, fmt.Sprintf("%%%s: %s%s", p.Name, p.Type, ann))
		}
		fmt.Fprintf(&b, "func @%s(%s) -> %s {\n", fn.Name, strings.Join(ps, ", "), fn.RetType)
		for _, blk := range fn.Blocks {
			fmt.Fprintf(&b, "%s:\n", blk.Label)
			for _, ins := range blk.Instrs {
				attr := ""
				if ins.Attr != "" {
					attr = " ; " + ins.Attr
				}
				if ins.Res != "" {
					fmt.Fprintf(&b, "  %s = %s %s : %s%s\n", ins.Res, ins.Op, strings.Join(ins.Args, ", "), ins.Type, attr)
				} else {
					fmt.Fprintf(&b, "  %s %s : %s%s\n", ins.Op, strings.Join(ins.Args, ", "), ins.Type, attr)
				}
			}
		}
		if len(fn.Loops) > 0 {
			for i, lp := range fn.Loops {
				fmt.Fprintf(&b, "  ; loop#%d kind=%s iv=%s bound=%s step=%d reads=[%s] writes=[%s]\n",
					i, lp.Kind, lp.IndVar, lp.UpperVal, lp.Step, strings.Join(lp.Reads, ","), strings.Join(lp.Writes, ","))
			}
		}
		b.WriteString("}\n\n")
	}
	return b.String()
}
