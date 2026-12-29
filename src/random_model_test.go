package main

import (
	"fmt"
	"math"
	"math/big"
	"regexp"
	"sort"
	"strings"
)

// A small second meaning of the language, written from SPEC.md alone: programs are trees that can be
// printed as source text and run here. It shares no code with the compiler.

type mtype struct {
	kind   string // int bool float str slice map struct enum ref iface func
	name   string // as written in a program
	elem   *mtype // of a slice, map or ref; the result of a func
	key    *mtype
	fields []mfield // of a struct; the variants of an enum, with a nil type for no payload
	rules  []string // of a struct; only the compiler knows them, not the machine here
	bits   int
	signed bool
}

type mfield struct {
	name string
	t    *mtype
}

var (
	tI64  = &mtype{kind: "int", name: "i64", bits: 64, signed: true}
	tU8   = &mtype{kind: "int", name: "u8", bits: 8}
	tI32  = &mtype{kind: "int", name: "i32", bits: 32, signed: true}
	tU64  = &mtype{kind: "int", name: "u64", bits: 64}
	tInts = []*mtype{tI64, tU8, tI32, tU64, {kind: "int", name: "i8", bits: 8, signed: true},
		{kind: "int", name: "i16", bits: 16, signed: true}, {kind: "int", name: "u16", bits: 16}, {kind: "int", name: "u32", bits: 32}}
	tBool = &mtype{kind: "bool", name: "bool"}
	tStr  = &mtype{kind: "str", name: "str"}
	tF64  = &mtype{kind: "float", name: "f64", bits: 64}
	tF32  = &mtype{kind: "float", name: "f32", bits: 32}
	tFunc = &mtype{kind: "func", name: "func(i64) i64", elem: tI64}
	tLent = &mtype{kind: "func", name: "scoped func(i64) i64", elem: tI64} // only as a parameter
	tAny  = &mtype{kind: "any", name: "T"}
)

func listOf(t *mtype) *mtype { return &mtype{kind: "slice", name: "[]" + t.name, elem: t} }
func mapOf(k, v *mtype) *mtype {
	return &mtype{kind: "map", name: "Map[" + k.name + ", " + v.name + "]", key: k, elem: v}
}
func refOf(t *mtype) *mtype { return &mtype{kind: "ref", name: "Ref[" + t.name + "]", elem: t} }

func (t *mtype) min() *big.Int {
	if !t.signed {
		return new(big.Int)
	}
	return new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), uint(t.bits-1)))
}

func (t *mtype) max() *big.Int {
	n := t.bits
	if t.signed {
		n--
	}
	return new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), uint(n)), big.NewInt(1))
}

func (t *mtype) fits(v *big.Int) bool { return v.Cmp(t.min()) >= 0 && v.Cmp(t.max()) <= 0 }

func (t *mtype) wrap(v *big.Int) *big.Int {
	m := new(big.Int).Lsh(big.NewInt(1), uint(t.bits))
	r := new(big.Int).Mod(v, m)
	if t.signed && r.Cmp(t.max()) > 0 {
		r.Sub(r, m)
	}
	return r
}

// Values. Numbers, booleans and strings never change; the others belong to one place and are copied.
type mval any
type (
	mlist   struct{ e []mval } // slice or struct
	mmap    struct{ k, v []mval }
	mchoice struct {
		n int
		p mval
	}
	mshared struct { // behind a Ref
		s    *mlist
		lock int // SPEC §5.5: -1 one writer, n > 0 readers
	}
	mclosure struct {
		fn    *mexpr
		home  *menv
		named *mfunc // instead of fn
	}
	mboxed struct { // an interface value
		t *mtype
		v mval
	}
)

func num(n int64) mval { return big.NewInt(n) }

func mcopy(v mval) mval {
	all := func(in []mval) []mval {
		out := make([]mval, len(in))
		for i := range in {
			out[i] = mcopy(in[i])
		}
		return out
	}
	switch x := v.(type) {
	case *mlist:
		return &mlist{all(x.e)}
	case *mmap:
		return &mmap{all(x.k), all(x.v)}
	case *mchoice:
		return &mchoice{x.n, mcopy(x.p)}
	case *mboxed:
		return &mboxed{x.t, mcopy(x.v)}
	}
	return v
}

func (t *mtype) hasZero() bool {
	if t.kind == "enum" {
		if strings.HasPrefix(t.name, "Option[") {
			return true
		}
		return len(t.fields) > 0 && t.fields[0].t == nil
	}
	if t.kind == "struct" {
		for _, f := range t.fields {
			if !f.t.hasZero() {
				return false
			}
		}
	}
	return true
}

func (t *mtype) zero() mval {
	switch t.kind {
	case "int":
		return num(0)
	case "bool":
		return false
	case "str":
		return ""
	case "float":
		return 0.0
	case "slice":
		return &mlist{}
	case "map":
		return &mmap{}
	case "enum":
		if strings.HasPrefix(t.name, "Option[") {
			return &mchoice{1, nil}
		}
		if len(t.fields) > 0 && t.fields[0].t == nil {
			return &mchoice{0, nil}
		}
	case "struct":
		l := &mlist{}
		for _, f := range t.fields {
			l.e = append(l.e, f.t.zero())
		}
		return l
	case "ref":
		return (*mshared)(nil)
	}
	panic("no zero value for " + t.name)
}

func (m *mmap) find(k mval) (int, bool) {
	i := sort.Search(len(m.k), func(i int) bool { return mless(k, m.k[i]) <= 0 })
	return i, i < len(m.k) && mless(k, m.k[i]) == 0
}

// mless is below 0, 0 or above 0.
func mless(a, b mval) int {
	if s, ok := a.(string); ok {
		return strings.Compare(s, b.(string))
	}
	return a.(*big.Int).Cmp(b.(*big.Int))
}

// Expressions and statements. op says which fields are used.
type mexpr struct {
	op   string
	t    *mtype
	a    []*mexpr
	s    string   // a name, an operator
	v    mval     // of a literal
	n    []int    // the fields of a struct literal, in the order written; a field; a variant
	fn   *mfunc   // of a call
	mut  bool     // as an argument: `mut e`
	body []*mstmt // of a closure
	line int      // of a promise; set by the printer
}

type mstmt struct {
	op   string
	s    string
	ss   []string
	t    *mtype
	e    []*mexpr
	b    [][]*mstmt
	n    int
	line int // set by the printer
}

// targets are the places that s stores into.
func (s *mstmt) targets() []*mexpr {
	switch s.op {
	case "set":
		return s.e[:1]
	case "setall":
		return s.e[:s.n]
	}
	return nil
}

type mparam struct {
	name string
	t    *mtype
	mut  bool
}

type mconst struct {
	name string
	t    *mtype
	e    *mexpr
}

type mfunc struct {
	name              string
	generic           bool // it has the type parameter T
	mixes             bool // it has two numbers, and its result tells them apart
	recv              *mparam
	ps                []mparam
	res               []*mtype
	requires, ensures []*mexpr
	body              []*mstmt
	nopanic           bool
	calmLine          int // where the printer put `nopanic`
}

type mprog struct {
	types  []*mtype
	consts []*mconst
	ifcs   []string
	fns    []*mfunc // the last one is f
}

// The printer.

var mlevel = map[string]int{"==>": 0, "??": 1, "||": 2, "&&": 3, "==": 4, "!=": 4, "<": 4, "<=": 4, ">": 4, ">=": 4, "|": 5, "^": 6, "&": 7, "<<": 8, ">>": 8, "+": 9, "-": 9, "*": 10, "/": 10, "%": 10}

type mprinter struct {
	sb   strings.Builder
	line int
	head bool // before the { of a statement: a struct literal needs parentheses there
}

func (p *mprinter) put(depth int, f string, a ...any) {
	s := strings.Repeat("    ", depth) + fmt.Sprintf(f, a...) + "\n"
	p.line += strings.Count(s, "\n")
	p.sb.WriteString(s)
}

func mlit(t *mtype, v mval) string {
	switch x := v.(type) {
	case string:
		return fmt.Sprintf("%q", x)
	case float64:
		s := fmt.Sprintf("%g", x)
		if !strings.ContainsAny(s, ".e") {
			s += ".0"
		}
		return s
	case *big.Int:
		return x.String()
	case bool:
		return fmt.Sprint(x)
	}
	panic(fmt.Sprintf("no literal for %T", v))
}

func (p *mprinter) list(es []*mexpr, depth int) string {
	var out []string
	for _, e := range es {
		s := p.expr(e, depth)
		if e.mut {
			s = "mut " + s
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// expr prints with no more parentheses than SPEC §1.3 and precConflict ask for.
func (p *mprinter) expr(e *mexpr, depth int) string {
	sub := func(x *mexpr, level int, parentOp string, isRight bool) string {
		s := p.expr(x, depth)
		for (x.op == "widen" || x.op == "box") && len(x.a) > 0 {
			x = x.a[0]
		}
		l := 12
		conflict := false
		switch x.op {
		case "bin":
			l = mlevel[x.s]
			conflict = precConflict(parentOp, x.s, isRight)
		case "un":
			l = 11
		case "lit":
			if strings.HasPrefix(s, "-") {
				l = 11
			}
		}
		if l < level || conflict || p.head && level == 12 && (x.op == "struct" || x.op == "tuple") {
			return "(" + s + ")"
		}
		return s
	}
	switch e.op {
	case "lit":
		return mlit(e.t, e.v)
	case "nil":
		return "nil"
	case "var":
		return e.s
	case "old":
		return "old(" + p.expr(e.a[0], depth) + ")"
	case "bin":
		l := mlevel[e.s]
		if e.s == "==>" || e.s == "??" {
			return sub(e.a[0], l+1, e.s, false) + " " + e.s + " " + sub(e.a[1], l, e.s, true)
		}
		return sub(e.a[0], l, e.s, false) + " " + e.s + " " + sub(e.a[1], l+1, e.s, true)
	case "un":
		return e.s + sub(e.a[0], 12, "", false)
	case "try":
		return sub(e.a[0], 12, "", false) + "?"
	case "cast":
		return e.t.name + "(" + p.expr(e.a[0], depth) + ")"
	case "widen", "box":
		return p.expr(e.a[0], depth)
	case "field":
		return sub(e.a[0], 12, "", false) + "." + e.s
	case "index":
		return sub(e.a[0], 12, "", false) + "[" + p.expr(e.a[1], depth) + "]"
	case "slice":
		return e.a[0].s + "[" + p.expr(e.a[1], depth) + ":" + p.expr(e.a[2], depth) + "]"
	case "list":
		return e.t.name + "{" + p.list(e.a, depth) + "}"
	case "make":
		return "make(" + e.t.name + ", " + p.expr(e.a[0], depth) + ")"
	case "makemap":
		return "make(" + e.t.name + ")"
	case "builtin":
		return e.s + "(" + p.list(e.a, depth) + ")"
	case "call":
		if e.fn.generic {
			return e.fn.name + "[" + e.t.name + "](" + p.list(e.a, depth) + ")"
		}
		return e.fn.name + "(" + p.list(e.a, depth) + ")"
	case "const", "name":
		return e.s
	case "method":
		return p.expr(e.a[0], depth) + "." + e.s + "(" + p.list(e.a[1:], depth) + ")"
	case "apply":
		return e.s + "(" + p.list(e.a, depth) + ")"
	case "callnow":
		return p.expr(e.a[0], depth) + "(" + p.list(e.a[1:], depth) + ")"
	case "struct":
		var fs []string
		for i, k := range e.n {
			fs = append(fs, e.t.fields[k].name+": "+p.expr(e.a[i], depth))
		}
		return e.t.name + "{" + strings.Join(fs, ", ") + "}"
	case "tuple":
		return e.t.name + "{" + p.list(e.a, depth) + "}"
	case "new":
		return "new(" + p.expr(e.a[0], depth) + ")"
	case "variant":
		s := e.t.name + "." + e.t.fields[e.n[0]].name
		if len(e.a) > 0 {
			s += "(" + p.expr(e.a[0], depth) + ")"
		}
		return s
	case "func":
		q := &mprinter{line: p.line + 1}
		q.block(e.body, depth+1)
		param := ""
		if e.s != "" {
			param = e.s + " i64"
		}
		return "func(" + param + ") i64 {\n" + q.sb.String() + strings.Repeat("    ", depth) + "}"
	}
	panic("print " + e.op)
}

func (p *mprinter) block(b []*mstmt, depth int) {
	for _, s := range b {
		p.stmt(s, depth)
	}
}

func (p *mprinter) simple(s *mstmt, depth int) string {
	x := func(i int) string { return p.expr(s.e[i], depth) }
	switch s.op {
	case "var":
		if s.t == nil {
			return "var " + s.s + " = " + x(0)
		}
		return "var " + s.s + " " + s.t.name + " = " + x(0)
	case "let":
		return s.s + " := " + x(0)
	case "multi":
		return strings.Join(s.ss, ", ") + " := " + x(0)
	case "multiset":
		return strings.Join(s.ss, ", ") + " = " + x(0)
	case "set":
		if s.s == "++" || s.s == "--" {
			return x(0) + s.s
		}
		return x(0) + " " + s.s + " " + x(1)
	case "setall":
		return p.list(s.e[:s.n], depth) + " = " + p.list(s.e[s.n:], depth)
	case "do":
		return x(0)
	case "drop":
		return "_ = " + x(0)
	case "return":
		return strings.TrimSpace("return " + p.list(s.e, depth))
	case "break", "continue":
		return s.op
	case "defer":
		return "defer " + p.simple(s.b[0][0], depth)
	}
	panic("print " + s.op)
}

func (p *mprinter) stmt(s *mstmt, depth int) {
	s.line = p.line + 1
	cond := func(e *mexpr) string {
		p.head = true
		defer func() { p.head = false }()
		return p.expr(e, depth)
	}
	switch s.op {
	case "if":
		p.put(depth, "if %s {", cond(s.e[0]))
		p.block(s.b[0], depth+1)
		for len(s.b) > 1 && s.n == 1 && len(s.b[1]) == 1 && s.b[1][0].op == "if" { // else if
			s = s.b[1][0]
			s.line = p.line + 1
			p.put(depth, "} else if %s {", cond(s.e[0]))
			p.block(s.b[0], depth+1)
		}
		if len(s.b) > 1 {
			p.put(depth, "} else {")
			p.block(s.b[1], depth+1)
		}
		p.put(depth, "}")
	case "for": // e[1:] are invariants
		p.put(depth, "for %s", cond(s.e[0]))
		for _, inv := range s.e[1:] {
			inv.line = p.line + 1
			p.put(depth+1, "invariant %s", cond(inv))
		}
		p.put(depth, "{")
		p.block(s.b[0], depth+1)
		p.put(depth, "}")
	case "range": // over e[0], which is computed once; ss are the index and the element, or `_`; e[1:] are invariants
		names := strings.Join(s.ss, ", ") + " := "
		if s.ss[1] == "_" {
			names = s.ss[0] + " := "
			if s.ss[0] == "_" {
				names = ""
			}
		}
		p.put(depth, "for %srange %s", names, cond(s.e[0]))
		for _, inv := range s.e[1:] {
			inv.line = p.line + 1
			p.put(depth+1, "invariant %s", cond(inv))
		}
		p.put(depth, "{")
		p.block(s.b[0], depth+1)
		p.put(depth, "}")
	case "switch": // e[0] is the value, or nil; then one expression for each case; a last block without one is the default
		if s.e[0] == nil {
			p.put(depth, "switch {")
		} else {
			p.put(depth, "switch %s {", cond(s.e[0]))
		}
		for i, b := range s.b {
			if i+1 < len(s.e) {
				p.put(depth, "case %s:", cond(s.e[i+1]))
			} else {
				p.put(depth, "default:")
			}
			p.block(b, depth+1)
		}
		p.put(depth, "}")
	case "match": // one block for each variant; ss are the names of the payloads; n variants, then `_`
		p.put(depth, "match %s {", cond(s.e[0]))
		for i, b := range s.b {
			head := "_"
			if i < s.n {
				head = s.t.name + "." + s.t.fields[i].name
				if s.t.fields[i].t != nil {
					head += "(" + s.ss[i] + ")"
				}
			}
			p.put(depth+1, "%s => {", head)
			p.block(b, depth+2)
			p.put(depth+1, "}")
		}
		p.put(depth, "}")
	case "with":
		p.put(depth, "with mut %s := %s {", s.s, cond(s.e[0]))
		p.block(s.b[0], depth+1)
		p.put(depth, "}")
	case "region":
		p.put(depth, "region %s {", s.s)
		p.block(s.b[0], depth+1)
		p.put(depth, "}")
	default:
		p.put(depth, "%s", p.simple(s, depth))
	}
}

func (g *mprog) text() string {
	p := &mprinter{line: 1} // the package line
	for _, t := range g.types {
		word := "type " + t.name + " struct {"
		if t.kind == "enum" {
			word = "enum " + t.name + " {"
		}
		p.put(0, "%s", word)
		for _, f := range t.fields {
			switch {
			case t.kind == "struct":
				p.put(1, "%s %s", f.name, f.t.name)
			case f.t == nil:
				p.put(1, "%s", f.name)
			default:
				p.put(1, "%s(%s)", f.name, f.t.name)
			}
		}
		p.put(0, "}")
		for _, r := range t.rules {
			p.put(0, "invariant (x) %s", r)
		}
	}
	for _, s := range g.ifcs {
		p.put(0, "%s", s)
	}
	for _, c := range g.consts {
		p.put(0, "const %s %s = %s", c.name, c.t.name, p.expr(c.e, 0))
	}
	param := func(x mparam) string {
		if x.mut {
			return "mut " + x.name + " " + x.t.name
		}
		return x.name + " " + x.t.name
	}
	for _, f := range g.fns {
		var ps, rs []string
		for _, x := range f.ps {
			ps = append(ps, param(x))
		}
		for _, r := range f.res {
			rs = append(rs, r.name)
		}
		head, res := "func ", strings.Join(rs, ", ")
		if f.recv != nil {
			word := f.recv.name + " "
			if f.recv.mut {
				word += "mut "
			}
			head += "(" + word + f.recv.t.name + ") "
		}
		if len(rs) > 1 {
			res = "(" + res + ")"
		}
		if res != "" {
			res = " " + res
		}
		open := " {"
		if len(f.requires)+len(f.ensures) > 0 || f.nopanic {
			open = ""
		}
		name := f.name
		if f.generic {
			name += "[T]"
		}
		p.put(0, "%s%s(%s)%s%s", head, name, strings.Join(ps, ", "), res, open)
		for _, c := range f.requires {
			c.line = p.line + 1
			p.put(1, "requires %s", p.expr(c, 1))
		}
		for _, c := range f.ensures {
			c.line = p.line + 1
			p.put(1, "ensures %s", p.expr(c, 1))
		}
		if f.nopanic {
			f.calmLine = p.line + 1
			p.put(1, "nopanic")
		}
		if open == "" {
			p.put(0, "{")
		}
		p.block(f.body, 1)
		p.put(0, "}")
	}
	return p.sb.String()
}

// The interpreter.

type mstop struct{ why string } // the program stops
type mgiveUp struct{}           // too long or too large to be worth running

type menv struct {
	up   *menv
	name string
	v    *mval
}

func (e *menv) with(name string, v mval) *menv { return &menv{e, name, &v} }

func (e *menv) find(name string) *mval {
	for ; e != nil; e = e.up {
		if e.name == name {
			return e.v
		}
	}
	panic("no variable " + name)
}

// captured is what a closure sees of env: its own copy of each variable that it only reads,
// and the variable itself if it changes it (SPEC §5.7).
func captured(lit *mexpr, env *menv) *menv {
	reads, writes := map[string]bool{}, map[string]bool{}
	change := func(e *mexpr) {
		for e.op == "field" || e.op == "index" {
			e = e.a[0]
		}
		if e.op == "var" {
			writes[e.s] = true
		}
	}
	look := func(e *mexpr) {
		if e.op == "var" {
			reads[e.s] = true
		}
		for i, a := range e.a {
			if a.mut || e.op == "method" && i == 0 && e.fn != nil && e.fn.recv.mut {
				change(a)
			}
		}
	}
	eachStmt(lit.body, func(s *mstmt) {
		for _, e := range s.targets() {
			change(e)
		}
		if s.op == "multiset" {
			for _, nm := range s.ss {
				writes[nm] = true
			}
		}
		for _, e := range s.e {
			eachExpr(e, look)
		}
	})
	home, seen := env, map[string]bool{}
	for v := env; v != nil; v = v.up {
		if reads[v.name] && !writes[v.name] && !seen[v.name] {
			home = home.with(v.name, mcopy(*v.v))
		}
		seen[v.name] = true
	}
	return home
}

type mframe struct {
	late []func()
	res  []mval
	olds map[*mexpr]mval
}

type machine struct {
	steps, depth int
	at           *mstmt          // the statement that runs
	passed       map[int]bool    // lines whose statement finished
	broken       map[*mexpr]bool // promises that did not hold
	worked       map[*mexpr]bool // divisions and calls that gave a result
	keep         bool            // record a broken promise, and go on
	methods      map[string]*mfunc
	heap         []*mshared // everything that `new` made
	alarms       []string   // stops in functions that promise none
	loops        []*mloop   // the range loops that run
}

// An mloop reads the list l, which it found at the place at.
type mloop struct {
	at *mval
	l  *mlist
}

// ring says if a Ref still holds itself at the end.
func (m *machine) ring() bool {
	var reach func(v mval, to *mshared, seen map[*mshared]bool) bool
	reach = func(v mval, to *mshared, seen map[*mshared]bool) bool {
		switch x := v.(type) {
		case *mlist:
			for _, e := range x.e {
				if reach(e, to, seen) {
					return true
				}
			}
		case *mchoice:
			return x.p != nil && reach(x.p, to, seen)
		case *mboxed:
			return reach(x.v, to, seen)
		case *mshared:
			if x == nil || x == to || seen[x] {
				return x != nil && x == to
			}
			seen[x] = true
			return reach(x.s, to, seen)
		}
		return false
	}
	for _, r := range m.heap {
		if reach(r.s, r, map[*mshared]bool{}) {
			return true
		}
	}
	return false
}

const ( // what a statement does next
	mnext = iota
	mbreak
	mcontinue
	mreturn
)

func (m *machine) tick() {
	if m.steps++; m.steps > 20000 {
		panic(mgiveUp{})
	}
}

func checked(t *mtype, v *big.Int) mval {
	if !t.fits(v) {
		panic(mstop{"integer overflow"})
	}
	return v
}

func marith(op string, t *mtype, a, b mval) mval {
	if t.kind == "float" {
		return mfloat(op, t, a.(float64), b.(float64))
	}
	x, y := a.(*big.Int), b.(*big.Int)
	z := new(big.Int)
	switch op {
	case "+":
		return checked(t, z.Add(x, y))
	case "-":
		return checked(t, z.Sub(x, y))
	case "*":
		return checked(t, z.Mul(x, y))
	case "/", "%":
		if y.Sign() == 0 {
			panic(mstop{"division by zero"})
		}
		if op == "/" {
			return checked(t, z.Quo(x, y))
		}
		return z.Rem(x, y)
	case "&":
		return z.And(x, y)
	case "|":
		return z.Or(x, y)
	case "^":
		return z.Xor(x, y)
	case "<<", ">>":
		if y.Sign() < 0 || y.Cmp(big.NewInt(64)) >= 0 {
			panic(mstop{"shift count out of range"})
		}
		if op == "<<" {
			return t.wrap(z.Lsh(x, uint(y.Int64())))
		}
		return z.Rsh(x, uint(y.Int64()))
	}
	panic("arith " + op)
}

func mfloat(op string, t *mtype, x, y float64) mval {
	var z float64
	switch op {
	case "+":
		z = x + y
	case "-":
		z = x - y
	case "*":
		z = x * y
	case "/":
		z = x / y
	}
	if t.bits == 32 {
		return float64(float32(z)) // rounding twice is exact for these four operations
	}
	return z
}

func mcompare(op string, a, b mval) bool {
	var c int
	_, n := a.(*big.Int)
	_, g := b.(*big.Int)
	if n != g { // an integer beside a float is never rounded (SPEC §3.4)
		return mcompareExact(op, a, b)
	}
	switch x := a.(type) {
	case float64:
		y := b.(float64)
		if math.IsNaN(x) || math.IsNaN(y) {
			return op == "!="
		}
		if x < y {
			c = -1
		} else if x > y {
			c = 1
		}
	case bool:
		if x != b.(bool) {
			c = 1
		}
	default:
		c = mless(a, b)
	}
	switch op {
	case "==":
		return c == 0
	case "!=":
		return c != 0
	case "<":
		return c < 0
	case "<=":
		return c <= 0
	case ">":
		return c > 0
	}
	return c >= 0
}

func mcompareExact(op string, a, b mval) bool {
	exact := func(v mval) *big.Float {
		if n, ok := v.(*big.Int); ok {
			return new(big.Float).SetPrec(200).SetInt(n)
		}
		f := v.(float64)
		if math.IsNaN(f) {
			return nil
		}
		return new(big.Float).SetPrec(200).SetFloat64(f)
	}
	x, y := exact(a), exact(b)
	if x == nil || y == nil {
		return op == "!="
	}
	return mcompare(op, num(int64(x.Cmp(y))), num(0))
}

func mcast(t *mtype, v mval) mval {
	x, isInt := v.(*big.Int)
	f, _ := v.(float64)
	switch {
	case isInt && t.kind == "int":
		return t.wrap(x)
	case isInt:
		if t.bits == 32 {
			g, _ := new(big.Float).SetInt(x).Float32()
			return float64(g)
		}
		g, _ := new(big.Float).SetInt(x).Float64()
		return g
	case t.kind == "float":
		if t.bits == 32 {
			return float64(float32(f))
		}
		return f
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return num(0)
	}
	z, _ := big.NewFloat(math.Trunc(f)).Int(nil)
	if !t.fits(z) {
		return num(0)
	}
	return z
}

// place evaluates the indices of e now, and finds the variable when the result is called (SPEC §3.5).
func (m *machine) place(e *mexpr, env *menv, fr *mframe) func() *mval {
	switch e.op {
	case "var":
		return func() *mval { return env.find(e.s) }
	case "field":
		base := m.place(e.a[0], env, fr)
		return func() *mval {
			b := base()
			if r, ok := (*b).(*mshared); ok {
				if r == nil {
					panic(mstop{"nil Ref[T] dereference"})
				}
				return &r.s.e[e.n[0]]
			}
			return &(*b).(*mlist).e[e.n[0]]
		}
	case "index":
		base := m.place(e.a[0], env, fr)
		i := m.eval(e.a[1], env, fr).(*big.Int)
		return func() *mval {
			l := (*base()).(*mlist)
			if i.Sign() < 0 || i.Cmp(big.NewInt(int64(len(l.e)))) >= 0 {
				panic(mstop{"out of bounds"})
			}
			return &l.e[i.Int64()]
		}
	}
	v := m.eval(e, env, fr)
	return func() *mval { return &v }
}

// holder is the Ref that a place goes through, if any.
func (m *machine) holder(e *mexpr, env *menv, fr *mframe) *mshared {
	for ; e.op == "field" || e.op == "index"; e = e.a[0] {
		if e.op == "field" && e.a[0].t.kind == "ref" {
			return (*m.place(e.a[0], env, fr)()).(*mshared)
		}
	}
	return nil
}

func takeLock(r *mshared) func() {
	if r == nil {
		return func() {}
	}
	if r.lock != 0 {
		panic(mstop{"exclusivity violation"})
	}
	r.lock = -1
	return func() { r.lock = 0 }
}

func (m *machine) clamp(v mval, n int) int {
	x := v.(*big.Int)
	if x.Sign() < 0 {
		return 0
	}
	if x.Cmp(big.NewInt(int64(n))) > 0 {
		return n
	}
	return int(x.Int64())
}

func (m *machine) eval(e *mexpr, env *menv, fr *mframe) mval {
	m.tick()
	switch e.op {
	case "lit":
		if e.t == tF32 {
			return float64(float32(e.v.(float64)))
		}
		return e.v
	case "nil":
		return (*mshared)(nil)
	case "const":
		return m.eval(e.a[0], nil, fr)
	case "name":
		return &mclosure{named: e.fn}
	case "var":
		return mcopy(*env.find(e.s))
	case "field", "index":
		v := mcopy(*m.place(e, env, fr)())
		if r := m.holder(e, env, fr); r != nil && r.lock < 0 {
			panic(mstop{"exclusivity violation"})
		}
		return v
	case "old":
		return fr.olds[e]
	case "un":
		v := m.eval(e.a[0], env, fr)
		if e.s == "!" {
			return !v.(bool)
		}
		if f, ok := v.(float64); ok {
			return -f
		}
		return checked(e.t, new(big.Int).Neg(v.(*big.Int)))
	case "bin":
		l := m.eval(e.a[0], env, fr)
		if e.s == "??" {
			if c := l.(*mchoice); c.n == 0 {
				return c.p
			}
			return m.eval(e.a[1], env, fr)
		}
		switch {
		case e.s == "&&" && !l.(bool), e.s == "||" && l.(bool):
			return l
		case e.s == "==>" && !l.(bool):
			return true
		}
		r := m.eval(e.a[1], env, fr)
		switch e.s {
		case "&&", "||", "==>":
			return r
		case "==", "!=", "<", "<=", ">", ">=":
			if e.a[0].t.kind == "ref" {
				return (l.(*mshared) == r.(*mshared)) == (e.s == "==")
			}
			return mcompare(e.s, l, r)
		}
		if s, ok := l.(string); ok {
			if len(s) > 4000 {
				panic(mgiveUp{})
			}
			return s + r.(string)
		}
		v := marith(e.s, e.t, l, r)
		m.worked[e] = true
		return v
	case "try":
		c := m.eval(e.a[0], env, fr).(*mchoice)
		if c.n == 0 {
			return c.p
		}
		fr.res = []mval{c}
		panic(mleave{})
	case "cast":
		return mcast(e.t, m.eval(e.a[0], env, fr))
	case "widen":
		return m.eval(e.a[0], env, fr)
	case "slice":
		lo, hi := m.eval(e.a[1], env, fr), m.eval(e.a[2], env, fr)
		l := (*m.place(e.a[0], env, fr)()).(*mlist)
		i, j := m.clamp(lo, len(l.e)), m.clamp(hi, len(l.e))
		if i >= j {
			return &mlist{}
		}
		return mcopy(&mlist{l.e[i:j]})
	case "make":
		n := m.eval(e.a[0], env, fr).(*big.Int)
		if n.Sign() < 0 {
			panic(mstop{""})
		}
		if n.Cmp(big.NewInt(1000)) > 0 {
			panic(mgiveUp{})
		}
		l := &mlist{}
		for i := int64(0); i < n.Int64(); i++ {
			l.e = append(l.e, e.t.elem.zero())
		}
		return l
	case "makemap":
		return &mmap{}
	case "list":
		l := &mlist{}
		for _, a := range e.a {
			l.e = append(l.e, m.eval(a, env, fr))
		}
		return l
	case "struct", "tuple":
		l := &mlist{e: make([]mval, len(e.t.fields))}
		seen := make([]bool, len(e.t.fields))
		for i := range e.a {
			l.e[e.n[i]] = m.eval(e.a[i], env, fr)
			seen[e.n[i]] = true
		}
		for i, f := range e.t.fields {
			if !seen[i] {
				l.e[i] = f.t.zero()
			}
		}
		return l
	case "new":
		r := &mshared{s: m.eval(e.a[0], env, fr).(*mlist)}
		m.heap = append(m.heap, r)
		return r
	case "variant":
		c := &mchoice{n: e.n[0]}
		if len(e.a) > 0 {
			c.p = m.eval(e.a[0], env, fr)
		}
		return c
	case "box":
		return &mboxed{e.a[0].t, m.eval(e.a[0], env, fr)}
	case "func":
		return &mclosure{fn: e, home: captured(e, env)}
	case "apply", "callnow":
		var c *mclosure
		if e.op == "apply" {
			c = (*env.find(e.s)).(*mclosure)
		} else {
			c = m.eval(e.a[0], env, fr).(*mclosure)
		}
		var v mval
		if e.op == "apply" || len(e.a) > 1 {
			v = m.eval(e.a[len(e.a)-1], env, fr)
		}
		if c.named != nil {
			return m.call(c.named, []*mexpr{{op: "lit", t: tI64, v: v}}, env, fr)[0]
		}
		in := &mframe{}
		m.enter()
		m.body(c.fn.body, c.home.with(c.fn.s, v), in)
		m.depth--
		return in.res[0]
	case "builtin":
		return m.builtin(e, env, fr)
	case "call":
		v := m.call(e.fn, e.a, env, fr)[0]
		m.worked[e] = true
		return v
	case "method":
		fn := e.fn
		if fn == nil {
			fn = m.methods[(*m.place(e.a[0], env, fr)()).(*mboxed).t.name+"."+e.s]
		}
		return m.call(fn, e.a, env, fr)[0]
	}
	panic("eval " + e.op)
}

func (m *machine) builtin(e *mexpr, env *menv, fr *mframe) mval {
	var target func() *mval
	var v []mval
	for _, a := range e.a {
		if a.mut {
			target = m.place(a, env, fr)
			v = append(v, nil)
			continue
		}
		v = append(v, m.eval(a, env, fr))
	}
	switch e.s {
	case "len":
		switch x := v[0].(type) {
		case string:
			return num(int64(len(x)))
		case *mlist:
			return num(int64(len(x.e)))
		}
	case "wrap_add", "wrap_sub", "wrap_mul":
		x, y, z := v[0].(*big.Int), v[1].(*big.Int), new(big.Int)
		switch e.s {
		case "wrap_add":
			z.Add(x, y)
		case "wrap_sub":
			z.Sub(x, y)
		default:
			z.Mul(x, y)
		}
		return tI64.wrap(z)
	case "push":
		l := (*target()).(*mlist)
		if len(l.e) > 1000 {
			panic(mgiveUp{})
		}
		l.e = append(l.e, v[1])
		return nil
	case "append":
		l := v[0].(*mlist)
		if len(l.e) > 1000 {
			panic(mgiveUp{})
		}
		return &mlist{append(l.e[:len(l.e):len(l.e)], v[1])}
	case "str_to_bytes":
		l := &mlist{}
		for _, b := range []byte(v[0].(string)) {
			l.e = append(l.e, num(int64(b)))
		}
		return l
	case "bytes_to_str":
		var b []byte
		for _, x := range v[0].(*mlist).e {
			b = append(b, byte(x.(*big.Int).Int64()))
		}
		return string(b)
	case "str_cmp":
		return num(int64(strings.Compare(v[0].(string), v[1].(string))))
	case "str_to_i64":
		d := regexp.MustCompile(`^[ \t\n\v\f\r]*([+-]?[0-9]+)`).FindStringSubmatch(v[0].(string))
		if d == nil {
			return num(0)
		}
		x, _ := new(big.Int).SetString(d[1], 10)
		if x.Cmp(tI64.max()) > 0 {
			return mcopy(tI64.max())
		}
		if x.Cmp(tI64.min()) < 0 {
			return mcopy(tI64.min())
		}
		return x
	case "map_set":
		t := (*target()).(*mmap)
		i, ok := t.find(v[1])
		if !ok {
			t.k = append(t.k[:i:i], append([]mval{v[1]}, t.k[i:]...)...)
			t.v = append(t.v[:i:i], append([]mval{nil}, t.v[i:]...)...)
		}
		t.v[i] = v[2]
		return nil
	case "map_del":
		t := (*target()).(*mmap)
		if i, ok := t.find(v[1]); ok {
			t.k = append(t.k[:i:i], t.k[i+1:]...)
			t.v = append(t.v[:i:i], t.v[i+1:]...)
		}
		return nil
	case "map_get":
		t := v[0].(*mmap)
		if i, ok := t.find(v[1]); ok {
			return t.v[i]
		}
		if !e.t.hasZero() {
			panic(mstop{"map key not found"})
		}
		return e.t.zero()
	case "map_has":
		_, ok := v[0].(*mmap).find(v[1])
		return ok
	case "map_keys":
		return &mlist{v[0].(*mmap).k}
	case "is_nil":
		return v[0].(*mshared) == nil
	case "str_byte":
		s, i := v[0].(string), v[1].(*big.Int)
		if i.Sign() < 0 || i.Cmp(big.NewInt(int64(len(s)))) >= 0 {
			panic(mstop{"out of bounds"})
		}
		return num(int64(s[i.Int64()]))
	case "str_slice":
		s := v[0].(string)
		i, j := m.clamp(v[1], len(s)), m.clamp(v[2], len(s))
		if i >= j {
			return ""
		}
		return s[i:j]
	case "str_find":
		return num(int64(strings.Index(v[0].(string), v[1].(string))))
	case "i64_to_str":
		return v[0].(*big.Int).String()
	case "assert":
		if !v[0].(bool) {
			panic(mstop{"assertion failed"})
		}
		return nil
	}
	panic("builtin " + e.s)
}

func (m *machine) enter() {
	if m.depth++; m.depth > 200 { // far below the limit of SPEC §4.4
		panic(mgiveUp{})
	}
}

func (m *machine) promise(c *mexpr, why string, env *menv, fr *mframe) {
	if m.eval(c, env, fr).(bool) {
		return
	}
	if m.keep {
		m.broken[c] = true
		return
	}
	panic(mstop{why})
}

// through is the object when a method of a struct is called on a Ref.
func (m *machine) through(fn *mfunc, i int, a *mexpr, env *menv) (*mshared, bool) {
	if fn.recv == nil || i > 0 || fn.recv.t.kind != "struct" || a.op != "var" {
		return nil, false
	}
	r, ok := (*env.find(a.s)).(*mshared)
	if ok && r == nil {
		panic(mstop{"nil Ref[T] dereference"})
	}
	return r, ok
}

// call evaluates the arguments in order, then finds the places of the `mut` ones, then runs the body.
func (m *machine) call(fn *mfunc, args []*mexpr, env *menv, fr *mframe) []mval {
	ps := fn.ps
	if fn.recv != nil {
		ps = append([]mparam{*fn.recv}, ps...)
	}
	cells := make([]*mval, len(args))
	places := make([]func() *mval, len(args))
	was := make([]*mlist, len(args))
	var unlock []func()
	for i, a := range args {
		if r, ok := m.through(fn, i, a, env); ok {
			var v mval = r.s
			cells[i] = &v
			if fn.recv.mut {
				unlock = append(unlock, takeLock(r), func() { *r.s = *v.(*mlist) })
			} else if r.lock < 0 {
				panic(mstop{"exclusivity violation"})
			}
			continue
		}
		if ps[i].mut && ps[i].t.kind != "ref" {
			places[i] = m.place(a, env, fr)
			continue
		}
		v := m.eval(a, env, fr)
		if b, ok := v.(*mboxed); ok && ps[i].t.kind != "iface" {
			v = b.v
		}
		if r, ok := v.(*mshared); ok && r != nil { // the call reads it as long as it runs (SPEC §5.5)
			if r.lock < 0 {
				panic(mstop{"exclusivity violation"})
			}
			r.lock++
			unlock = append(unlock, func() { r.lock-- })
		}
		cells[i] = &v
	}
	for i, p := range places {
		if p != nil {
			cells[i] = p()
			was[i], _ = (*cells[i]).(*mlist)
			unlock = append(unlock, takeLock(m.holder(args[i], env, fr)))
		}
	}
	m.enter()
	in := &mframe{olds: map[*mexpr]mval{}}
	var home *menv
	for i, p := range ps {
		home = &menv{home, p.name, cells[i]}
	}
	for _, c := range fn.requires {
		m.promise(c, "precondition failed", home, in)
	}
	if fn.nopanic {
		defer func() {
			r := recover()
			if s, ok := r.(mstop); ok {
				m.alarms = append(m.alarms, fmt.Sprintf("%s is nopanic, but stops: %s", fn.name, s.why))
			}
			if r != nil {
				panic(r)
			}
		}()
	}
	var olds func(e *mexpr)
	olds = func(e *mexpr) {
		if e.op == "old" {
			in.olds[e] = m.eval(e.a[0], home, in)
			return
		}
		for _, a := range e.a {
			olds(a)
		}
	}
	for _, c := range fn.ensures {
		olds(c)
	}
	at := m.at
	m.body(fn.body, home, in)
	for i := len(in.late) - 1; i >= 0; i-- {
		in.late[i]()
	}
	done := home
	if len(in.res) == 1 {
		done = home.with("result", in.res[0])
	}
	for _, c := range fn.ensures {
		m.promise(c, "postcondition failed", done, in)
	}
	for _, f := range unlock {
		f()
	}
	// SPEC §4.4: a loop shows what a `mut` argument did to its list, also a new value.
	for i, p := range places {
		if p != nil {
			for _, lp := range m.loops {
				if l, ok := (*cells[i]).(*mlist); ok && lp.at == cells[i] && lp.l == was[i] {
					lp.l = l
				}
			}
		}
	}
	m.at = at
	m.depth--
	if len(in.res) == 0 {
		return []mval{nil}
	}
	return in.res
}

func (m *machine) block(b []*mstmt, env *menv, fr *mframe) int {
	for _, s := range b {
		m.at = s
		if len(s.ss) > 0 && s.op == "multi" {
			for i, v := range m.call(s.e[0].fn, s.e[0].a, env, fr) {
				if s.ss[i] != "_" {
					env = env.with(s.ss[i], v)
				}
			}
			continue
		}
		if s.op == "var" || s.op == "let" {
			env = env.with(s.s, m.eval(s.e[0], env, fr))
			continue
		}
		if next := m.stmt(s, env, fr); next != mnext {
			return next
		}
	}
	return mnext
}

func (m *machine) stmt(s *mstmt, env *menv, fr *mframe) int {
	m.tick()
	switch s.op {
	case "set":
		if s.s == "++" || s.s == "--" {
			p := m.place(s.e[0], env, fr)()
			m.free(s.e[0], env, fr)
			*p = marith(s.s[:1], s.e[0].t, *p, num(1))
			return mnext
		}
		p := m.place(s.e[0], env, fr)
		v := m.eval(s.e[1], env, fr)
		q := p()
		if t, ok := (*q).(string); ok && s.s != "=" {
			v = t + v.(string)
		} else if s.s != "=" {
			v = marith(strings.TrimSuffix(s.s, "="), s.e[0].t, *q, v)
		}
		m.free(s.e[0], env, fr)
		*q = v
	case "setall":
		var ps []func() *mval
		var vs []mval
		for _, e := range s.targets() {
			ps = append(ps, m.place(e, env, fr))
		}
		for _, e := range s.e[s.n:] {
			vs = append(vs, mcopy(m.eval(e, env, fr)))
		}
		for i, p := range ps {
			q := p()
			m.free(s.e[i], env, fr)
			*q = vs[i]
		}
	case "multiset":
		vs := m.call(s.e[0].fn, s.e[0].a, env, fr)
		for i, n := range s.ss {
			if n != "_" {
				*env.find(n) = vs[i]
			}
		}
	case "do", "drop":
		m.eval(s.e[0], env, fr)
	case "return":
		fr.res = nil
		for _, e := range s.e {
			fr.res = append(fr.res, m.eval(e, env, fr))
		}
		return mreturn
	case "break":
		return mbreak
	case "continue":
		return mcontinue
	case "defer":
		fr.late = append(fr.late, func() { m.at = s; m.stmt(s.b[0][0], env, fr) })
	case "region":
		return m.block(s.b[0], env, fr)
	case "with":
		p := m.place(s.e[0], env, fr)()
		unlock := takeLock(m.holder(s.e[0], env, fr))
		defer unlock()
		return m.block(s.b[0], &menv{env, s.s, p}, fr)
	case "if":
		if m.eval(s.e[0], env, fr).(bool) {
			return m.block(s.b[0], env, fr)
		}
		if len(s.b) > 1 {
			return m.block(s.b[1], env, fr)
		}
	case "for":
		check := func() {
			for _, c := range s.e[1:] {
				m.promise(c, "loop invariant failed", env, fr)
			}
		}
		for check(); m.eval(s.e[0], env, fr).(bool); check() {
			next := m.block(s.b[0], env, fr)
			m.at = s
			if next == mreturn {
				return next
			}
			if next == mbreak {
				check()
				break
			}
		}
	case "range": // SPEC §4.4: the length is read once, a later element shows a change by the body, a new list does not
		at := m.place(s.e[0], env, fr)()
		lp := &mloop{at, (*at).(*mlist)}
		m.loops = append(m.loops, lp)
		defer func(n int) { m.loops = m.loops[:n] }(len(m.loops) - 1)
		n, i := len(lp.l.e), 0
		check := func() {
			for _, c := range s.e[1:] {
				m.promise(c, "loop invariant failed", env.with(s.ss[0], num(int64(i))), fr)
			}
		}
		for check(); i < n; check() {
			m.tick()
			if i >= len(lp.l.e) {
				panic(mstop{"out of bounds"})
			}
			in := env.with(s.ss[0], num(int64(i))).with(s.ss[1], mcopy(lp.l.e[i]))
			next := m.block(s.b[0], in, fr)
			m.at = s
			if next == mreturn {
				return next
			}
			if next == mbreak {
				check()
				break
			}
			i++
		}
	case "switch":
		var v mval = true
		if s.e[0] != nil {
			v = m.eval(s.e[0], env, fr)
		}
		for i, b := range s.b {
			if i+1 < len(s.e) && !mcompare("==", v, m.eval(s.e[i+1], env, fr)) {
				continue
			}
			if next := m.block(b, env, fr); next != mbreak {
				return next
			}
			break
		}
	case "match":
		c := m.eval(s.e[0], env, fr).(*mchoice)
		if c.n >= s.n {
			return m.block(s.b[s.n], env, fr)
		}
		if s.t.fields[c.n].t != nil {
			env = env.with(s.ss[c.n], c.p)
		}
		return m.block(s.b[c.n], env, fr)
	default:
		panic("run " + s.op)
	}
	return mnext
}

// mleave is a `?` that returns from the function.
type mleave struct{}

func (m *machine) body(b []*mstmt, env *menv, fr *mframe) {
	defer func() {
		if x := recover(); x != nil && x != any(mleave{}) {
			panic(x)
		}
	}()
	m.block(b, env, fr)
}

// free stops if a Ref on the way to a written place is borrowed.
func (m *machine) free(e *mexpr, env *menv, fr *mframe) {
	if r := m.holder(e, env, fr); r != nil && r.lock != 0 {
		panic(mstop{"exclusivity violation"})
	}
}

// run calls the last function. ok is false if the run was too long.
func (g *mprog) run(m *machine, args []mval) (res mval, stop *mstop, ok bool) {
	fn := g.fns[len(g.fns)-1]
	var lits []*mexpr
	for i, a := range args {
		lits = append(lits, &mexpr{op: "lit", t: fn.ps[i].t, v: a})
	}
	stop, ok = g.start(m, func() { res = m.call(fn, lits, nil, &mframe{})[0] })
	return res, stop, ok
}

// runFn calls any function; args starts with the receiver, if there is one.
func (g *mprog) runFn(m *machine, fn *mfunc, args []mval) (stop *mstop, ok bool) {
	ps := fn.ps
	if fn.recv != nil {
		ps = append([]mparam{*fn.recv}, ps...)
	}
	var env *menv
	var names []*mexpr
	for i := range args {
		name := fmt.Sprint("in", i)
		env = env.with(name, args[i])
		names = append(names, &mexpr{op: "var", t: ps[i].t, s: name, mut: ps[i].mut})
	}
	return g.start(m, func() { m.call(fn, names, env, &mframe{}) })
}

func (g *mprog) start(m *machine, f func()) (stop *mstop, ok bool) {
	m.worked, m.steps, m.depth, m.methods = map[*mexpr]bool{}, 0, 0, map[string]*mfunc{}
	for _, f := range g.fns {
		if f.recv != nil {
			m.methods[f.recv.t.name+"."+f.name] = f
		}
	}
	defer func() {
		switch x := recover().(type) {
		case nil:
		case mstop:
			stop, ok = &x, true
		case mgiveUp:
			ok = false
		default:
			panic(x)
		}
	}()
	f()
	return nil, true
}
