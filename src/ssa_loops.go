package main

import (
	"fmt"
	"strings"
)

// countingLoop is the shape `for i < N { body; i = i + k }` with a literal k > 0.
type countingLoop struct {
	iv    string
	bound Expr
	incl  bool // `i <= N`
	step  int64
	body  []Stmt // without proof-only statements and without the increment
	why   string // why the increment does not close every turn, "" when it does
}

func asCountingLoop(ws *WhileStmt) *countingLoop {
	bin, ok := ws.Cond.(*BinaryExpr)
	if !ok {
		return nil
	}
	ivSide, bound := bin.Left, bin.Right
	if bin.Op == ">" || bin.Op == ">=" {
		ivSide, bound = bin.Right, bin.Left
	} else if bin.Op != "<" && bin.Op != "<=" {
		return nil
	}
	id, ok := ivSide.(*IdentExpr)
	if !ok {
		return nil
	}
	cl := &countingLoop{iv: id.Name, bound: bound, incl: strings.HasSuffix(bin.Op, "=")}
	body := runtimeStmts(ws.Body)
	at := -1
	for i, st := range body {
		if as, ok := st.(*AssignStmt); ok && as.Name == cl.iv {
			if k := stepOf(as.Value, cl.iv); k > 0 {
				at, cl.step = i, k
			}
		}
	}
	if at < 0 {
		return nil
	}
	if at != len(body)-1 {
		cl.why = fmt.Sprintf("line %d: %s must be increased in the last statement of the loop", body[at].StmtSpan().Line, cl.iv)
	}
	cl.body = append(append([]Stmt{}, body[:at]...), body[at+1:]...)
	return cl
}

// stepOf returns k for `iv + k` and `k + iv`, 0 for anything else.
func stepOf(e Expr, iv string) int64 {
	b, ok := e.(*BinaryExpr)
	if !ok || b.Op != "+" {
		return 0
	}
	l, r := b.Left, b.Right
	if _, isLit := l.(*IntLitExpr); isLit {
		l, r = r, l
	}
	id, ok := l.(*IdentExpr)
	k, ok2 := r.(*IntLitExpr)
	if !ok || !ok2 || id.Name != iv || k.Unsigned {
		return 0
	}
	return k.Val
}

// runtimeStmts drops proof-only statements, which no back end emits.
func runtimeStmts(stmts []Stmt) []Stmt {
	var out []Stmt
	for _, st := range stmts {
		switch s := st.(type) {
		case *GhostBlockStmt:
			continue
		case *VarDeclStmt:
			if s.Ghost {
				continue
			}
		}
		out = append(out, st)
	}
	return out
}

// classifyWhileLoop labels a counting loop: `parallel` when no turn can see what another turn did,
// `reduction` for a plain running sum, `sequential` for everything that is not provably one of those.
func classifyWhileLoop(ws *WhileStmt) *SSALoop {
	cl := asCountingLoop(ws)
	if cl == nil {
		return nil
	}
	sc := scanLoop(cl)
	lp := &SSALoop{
		IndVar:   cl.iv,
		InitVal:  "?",
		UpperVal: formatExprShort(cl.bound),
		Step:     cl.step,
		Kind:     "sequential",
		Why:      sc.why,
		Reads:    sortedKeys(sc.reads),
		Writes:   sortedKeys(sc.writes),
		Stmt:     ws,
	}
	if sc.why == "" && sc.sum != "" {
		lp.Kind, lp.ReduceVar, lp.ReduceOp = "reduction", sc.sum, "add"
		lp.Why = fmt.Sprintf("%s adds up over all turns", sc.sum)
	} else if sc.why == "" && len(sc.writes) > 0 {
		lp.Kind = "parallel"
	} else if sc.why == "" {
		lp.Why = "the loop writes no slice"
	}
	return lp
}

// keepUnshared withdraws `parallel` when two slices of the loop may be views of the same memory:
// only parameters are known to be apart.
func (lp *SSALoop) keepUnshared(params []SSAParam) {
	names := map[string]bool{}
	for _, n := range append(append([]string{}, lp.Reads...), lp.Writes...) {
		names[n] = true
	}
	for _, p := range params {
		delete(names, p.Name)
	}
	total := len(lp.Reads) + len(lp.Writes)
	if lp.Kind == "parallel" && len(names) > 0 && total > 1 {
		lp.Kind = "sequential"
		lp.Why = fmt.Sprintf("%s may share memory with another slice", strings.Join(sortedKeys(names), ", "))
	}
}

// loopStart finds the value iv has when the loop after `before` begins.
func loopStart(before []Stmt, iv string) string {
	for i := len(before) - 1; i >= 0; i-- {
		switch s := before[i].(type) {
		case *VarDeclStmt:
			if s.Name == iv {
				return formatExprShort(s.Init)
			}
		case *AssignStmt:
			if s.Name == iv {
				return formatExprShort(s.Value)
			}
		case *GhostBlockStmt:
		default:
			return "?"
		}
	}
	return "?"
}

// loopScan looks for anything that could carry a value from one turn of a loop to another.
type loopScan struct {
	iv     string
	reads  map[string]bool
	writes map[string]bool
	sum    string // the one outer variable that only ever adds, when there is one
	why    string

	scopes   []map[string]bool
	declared map[string]bool
	adds     map[string]int // `v = v + e` on an outer v
	uses     map[string]int // all reads of a name
	inner    int            // depth of loops inside the scanned loop
}

func scanLoop(cl *countingLoop) *loopScan {
	s := &loopScan{iv: cl.iv, why: cl.why, reads: map[string]bool{}, writes: map[string]bool{},
		declared: map[string]bool{}, adds: map[string]int{}, uses: map[string]int{}}
	collectIndexWrites(cl.body, s.writes)
	s.stmts(cl.body)
	boundScan := &loopScan{writes: s.writes, reads: map[string]bool{}, declared: map[string]bool{}, uses: map[string]int{}}
	boundScan.expr(cl.bound)
	if s.why == "" {
		s.why = boundScan.why
	}
	line := cl.bound.ExprSpan().Line
	for _, name := range sortedCountKeys(s.adds) {
		if boundScan.uses[name] > 0 {
			s.fail(line, "the loop's limit depends on %s, which the loop changes", name)
		}
	}
	for _, name := range sortedKeys(boundScan.reads) {
		if s.writes[name] {
			s.fail(line, "the loop's limit reads %s, which the loop writes", name)
		}
	}
	if boundScan.uses[cl.iv] > 0 {
		s.fail(line, "the loop's limit depends on %s", cl.iv)
	}
	for _, name := range sortedKeys(s.writes) {
		if s.declared[name] {
			s.fail(line, "the loop declares a second %s", name)
		}
	}
	if s.declared[cl.iv] {
		s.fail(line, "the loop declares a second %s", cl.iv)
	}
	if len(s.adds) == 1 && s.why == "" {
		for name, n := range s.adds {
			if s.uses[name] == n && len(s.writes) == 0 {
				s.sum = name
			} else {
				s.fail(line, "%s carries a value from one turn to the next", name)
			}
		}
	} else if len(s.adds) > 1 {
		s.fail(line, "%s carry values from one turn to the next", strings.Join(sortedCountKeys(s.adds), ", "))
	}
	return s
}

func sortedCountKeys(m map[string]int) []string {
	set := map[string]bool{}
	for k := range m {
		set[k] = true
	}
	return sortedKeys(set)
}

func collectIndexWrites(stmts []Stmt, into map[string]bool) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *IndexAssignStmt:
			into[s.Base] = true
		case *IfStmt:
			collectIndexWrites(s.Then, into)
			collectIndexWrites(s.Else, into)
		case *WhileStmt:
			collectIndexWrites(s.Body, into)
		}
	}
}

func (s *loopScan) fail(line int, format string, args ...any) {
	if s.why == "" {
		s.why = fmt.Sprintf("line %d: ", line) + fmt.Sprintf(format, args...)
	}
}

func (s *loopScan) isLocal(name string) bool {
	for _, sc := range s.scopes {
		if sc[name] {
			return true
		}
	}
	return false
}

func (s *loopScan) stmts(list []Stmt) {
	s.scopes = append(s.scopes, map[string]bool{})
	defer func() { s.scopes = s.scopes[:len(s.scopes)-1] }()
	for _, st := range runtimeStmts(list) {
		line := st.StmtSpan().Line
		switch x := st.(type) {
		case *VarDeclStmt:
			s.expr(x.Init)
			s.scopes[len(s.scopes)-1][x.Name] = true
			s.declared[x.Name] = true
		case *AssignStmt:
			s.expr(x.Value)
			switch {
			case s.isLocal(x.Name):
			case x.Name == s.iv:
				s.fail(line, "%s is changed inside the loop", s.iv)
			case isSelfAdd(x):
				s.adds[x.Name]++
			default:
				s.fail(line, "%s carries a value from one turn to the next", x.Name)
			}
		case *IndexAssignStmt:
			s.expr(x.Index)
			s.expr(x.Value)
			if !s.isIV(x.Index) || len(x.Rest) > 0 {
				s.fail(line, "only %s[%s] may be written, so that no two turns write the same place", x.Base, s.iv)
			}
		case *IfStmt:
			s.expr(x.Cond)
			s.stmts(x.Then)
			s.stmts(x.Else)
		case *WhileStmt:
			s.expr(x.Cond)
			s.inner++
			s.stmts(x.Body)
			s.inner--
		case *BreakStmt:
			if s.inner == 0 {
				s.fail(line, "break stops the turns that come after it")
			}
		case *ContinueStmt:
			if s.inner == 0 {
				s.fail(line, "continue skips the increase of %s", s.iv)
			}
		case *ReturnStmt:
			s.fail(line, "return stops the turns that come after it")
		case *ExprStmt:
			s.expr(x.Expr)
		default:
			s.fail(line, "this kind of statement is not analysed (%s)", nodeName(st))
		}
	}
}

func isSelfAdd(a *AssignStmt) bool {
	b, ok := a.Value.(*BinaryExpr)
	if !ok || b.Op != "+" {
		return false
	}
	id, ok := b.Left.(*IdentExpr)
	return ok && id.Name == a.Name
}

func (s *loopScan) isIV(e Expr) bool {
	id, ok := e.(*IdentExpr)
	return ok && s.iv != "" && id.Name == s.iv
}

func (s *loopScan) expr(e Expr) {
	switch x := e.(type) {
	case nil, *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *StrLitExpr, *NilLitExpr:
	case *IdentExpr:
		s.uses[x.Name]++
		if s.writes[x.Name] {
			s.fail(x.Span.Line, "%s is used as a whole while the loop writes it", x.Name)
		}
	case *UnaryExpr:
		s.expr(x.X)
	case *BinaryExpr:
		s.expr(x.Left)
		s.expr(x.Right)
	case *IndexExpr:
		if x.BaseExpr != nil || len(x.Rest) > 0 {
			s.fail(x.Span.Line, "only plain slices can be read")
			return
		}
		s.reads[x.Base] = true
		s.expr(x.Index)
		if s.writes[x.Base] && !s.isIV(x.Index) {
			s.fail(x.Span.Line, "%s is read at a place that another turn may write", x.Base)
		}
	case *CallExpr:
		if x.Callee == "len" && len(x.Args) == 1 {
			if _, ok := x.Args[0].Expr.(*IdentExpr); ok {
				return
			}
		}
		for _, a := range x.Args {
			s.expr(a.Expr)
		}
		if !kernelCalls[x.Callee] {
			s.fail(x.Span.Line, "calls %s, which may depend on other turns", x.Callee)
		}
	default:
		s.fail(e.ExprSpan().Line, "this kind of expression is not analysed (%s)", nodeName(e))
	}
}

// nodeName turns *ast.MatchStmt (or *main.MatchStmt) into "match".
func nodeName(n any) string {
	t := fmt.Sprintf("%T", n)
	if dot := strings.LastIndexByte(t, '.'); dot >= 0 {
		t = t[dot+1:]
	}
	t = strings.TrimPrefix(t, "*")
	return strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(t, "Stmt"), "Expr"))
}

// kernelCalls are the built-ins that only compute a value from their arguments.
var kernelCalls = map[string]bool{
	"len": true, "sqrt": true, "rsqrt": true, "exp": true, "log": true, "cos": true, "sin": true, "pow": true,
	"f32": true, "f64": true, "i8": true, "i16": true, "i32": true, "i64": true, "u8": true, "u16": true, "u32": true, "u64": true,
}
