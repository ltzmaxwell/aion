package main

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The first part of `a[i] = v`, or of `a, b[i] = v, w`, whose indexes and values come first.
var insideIndex = regexp.MustCompile(`^\s*[\w.]+(\[|, ([^:]|:[^=])*$)`)

var rangeHead = regexp.MustCompile(`^\s*for (.* := )?range `)

// useEverything makes a random program use each of its variables, on the lines it already has:
// `_ = x` goes before the statement after the one that declares x, and a name that has no such
// place becomes `_`.
func useEverything(src string) string {
	f, d := parseFile("p.ao", src)
	if d != nil {
		return src // its own test reports that
	}
	uniqueLocalNames(f)
	unused := map[Span]string{}
	for _, d := range unusedVars(f) {
		unused[d.Span] = strings.TrimPrefix(d.Message, "declared and not used: ")
	}
	type edit struct {
		at      Span
		cut     int
		put     string
		inOrder int
	}
	var edits []edit
	lines := strings.Split(src, "\n")
	use := func(names []Span, next []Stmt, ghost bool) {
		for _, at := range names {
			name, ok := unused[at]
			if !ok || rangeNames.MatchString(lines[at.Line-1][:at.Col-1]) || len(next) == 0 || next[0].StmtSpan().Line < at.Line {
				continue
			}
			put := "_ = " + name + " "
			if ghost {
				put = "ghost { " + put + "} "
			}
			to := next[0].StmtSpan()
			visitExprs(next[:1], func(e Expr) { // the span of `a[…]--` may be on its last line
				if sp := e.ExprSpan(); sp.Line > at.Line && sp.Line < to.Line {
					to = Span{Line: sp.Line, Col: 1 + len(lines[sp.Line-1]) - len(strings.TrimLeft(lines[sp.Line-1], " \t"))}
				}
			})
			if before := lines[to.Line-1][:to.Col-1]; insideIndex.MatchString(before) || rangeHead.MatchString(before) {
				to.Col = len(before) - len(strings.TrimLeft(before, " \t")) + 1
			}
			edits = append(edits, edit{to, 0, put, len(edits)})
			delete(unused, at)
		}
	}
	eachBlock(f, func(b []Stmt) {
		for i, st := range b {
			switch s := st.(type) {
			case *VarDeclStmt:
				use([]Span{s.NameSpan}, b[i+1:], s.Ghost)
			case *MultiVarDeclStmt:
				use(s.NameSpans, b[i+1:], false)
			}
		}
	})
	for at, name := range unused {
		edits = append(edits, edit{at, len(name), "_", len(edits)})
	}
	sort.Slice(edits, func(i, j int) bool {
		a, b := edits[i], edits[j]
		if a.at != b.at {
			return a.at.Line > b.at.Line || a.at.Line == b.at.Line && a.at.Col > b.at.Col
		}
		if (a.cut > 0) != (b.cut > 0) {
			return a.cut > 0
		}
		return a.inOrder < b.inOrder
	})
	for _, e := range edits {
		l, c := lines[e.at.Line-1], e.at.Col-1
		lines[e.at.Line-1] = l[:c] + e.put + l[c+e.cut:]
	}
	return strings.Join(lines, "\n")
}

var rangeNames = regexp.MustCompile(`for\s+(\w+\s*,\s*)?$`)

// eachBlock calls do for every list of statements in f, closures included.
func eachBlock(f *File, do func([]Stmt)) {
	for _, fn := range f.Funcs {
		do(fn.Body)
		visitStmts(fn.Body, func(e Expr) {
			if c, ok := e.(*FnLitExpr); ok {
				do(c.Body)
			}
		}, func(st Stmt) {
			switch s := st.(type) {
			case *IfStmt:
				do(s.Then)
				do(s.Else)
			case *WhileStmt:
				do(s.Body)
			case *RegionStmt:
				do(s.Body)
			case *GhostBlockStmt:
				do(s.Body)
			case *WithStmt:
				do(s.Body)
			case *SwitchStmt:
				for _, c := range s.Cases {
					do(c.Body)
				}
			case *MatchStmt:
				for _, a := range s.Arms {
					do(a.Body)
				}
			}
		})
	}
}

func TestUseEverything(t *testing.T) {
	src := `func f() (i64, i64) { return 1, 2 }
func g() i64 { return 0 }
func main() i64 {
    x := 1
    a, b := f() var c = 2
    c = b
    if c == 1 { d := 1 }
    e := []i64{1}
    u := 1
    e[g()] += b
    for i, y := range []i64{1} { print_i64(1) }
    return 0
}
`
	want := `func f() (i64, i64) { return 1, 2 }
func g() i64 { return 0 }
func main() i64 {
    x := 1
    _ = x a, b := f() _ = a var c = 2
    c = b
    if c == 1 { _ := 1 }
    e := []i64{1}
    u := 1
    _ = u e[g()] += b
    for _, _ := range []i64{1} { print_i64(1) }
    return 0
}
`
	if got := useEverything(src); got != want {
		t.Fatalf("got\n%s", got)
	}
}
