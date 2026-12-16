package main

import (
	"bytes"
	"fmt"
)

// deferSite is one `defer` in the source. The deferred statement runs when the function exits,
// with the values its variables have then.
type deferSite struct {
	node *DeferStmt
	loop Stmt // outermost enclosing loop, or nil
}

func (g *cgen) scanDefers(body []Stmt) {
	g.defers, g.deferList, g.deferOpen = nil, false, 0
	var walk func(ss []Stmt, loop Stmt)
	walk = func(ss []Stmt, loop Stmt) {
		for _, st := range ss {
			switch s := st.(type) {
			case *DeferStmt:
				g.defers = append(g.defers, deferSite{s, loop})
				g.deferList = g.deferList || loop != nil
			case *IfStmt:
				walk(s.Then, loop)
				walk(s.Else, loop)
			case *WhileStmt:
				if loop == nil {
					walk(s.Body, s)
				} else {
					walk(s.Body, loop)
				}
			case *RegionStmt:
				walk(s.Body, loop)
			case *WithStmt:
				walk(s.Body, loop)
			case *MatchStmt:
				for _, arm := range s.Arms {
					walk(arm.Body, loop)
				}
			case *SwitchStmt:
				for _, sc := range s.Cases {
					walk(sc.Body, loop)
				}
			}
		}
	}
	walk(body, nil)
}

func (g *cgen) declareDefers(buf *bytes.Buffer) {
	if g.deferList {
		buf.WriteString("    AionDefers _defs = {0};\n")
		return
	}
	for i := range g.defers {
		fmt.Fprintf(buf, "    int _def_%d = 0;\n", i)
	}
}

func (g *cgen) registerDefer(s *DeferStmt, indent string) {
	if g.inDefer {
		g.fail(s.Span, "a deferred statement cannot contain `defer`")
		return
	}
	for i, d := range g.defers {
		if d.node != s {
			continue
		}
		g.deferOpen = max(g.deferOpen, i+1)
		if g.deferList {
			fmt.Fprintf(g.buf, "%saion_defers_push(&_defs, %d);\n", indent, i)
		} else {
			fmt.Fprintf(g.buf, "%s_def_%d = 1;\n", indent, i)
		}
	}
}

// openLoopDefers marks every defer of a loop as possible from its start: an earlier pass may have registered it.
func (g *cgen) openLoopDefers(loop Stmt) {
	for i, d := range g.defers {
		if d.loop == loop {
			g.deferOpen = max(g.deferOpen, i+1)
		}
	}
}

// emitDefers runs the registered defers, last first. Only function-level names are visible to them.
func (g *cgen) emitDefers(indent string) {
	if g.inDefer || g.deferOpen == 0 {
		return
	}
	g.inDefer = true
	saved := g.scopes
	g.scopes = saved[:1:1]
	if g.deferList {
		fmt.Fprintf(g.buf, "%swhile (_defs.n > 0) {\n%s    switch (_defs.ids[--_defs.n]) {\n", indent, indent)
	}
	for i := g.deferOpen - 1; i >= 0; i-- {
		if g.deferList {
			fmt.Fprintf(g.buf, "%s    case %d: {\n", indent, i)
			g.block([]Stmt{g.defers[i].node.Stmt}, indent+"        ", "", true)
			fmt.Fprintf(g.buf, "%s        break;\n%s    }\n", indent, indent)
			continue
		}
		fmt.Fprintf(g.buf, "%sif (_def_%d) {\n", indent, i)
		g.block([]Stmt{g.defers[i].node.Stmt}, indent+"    ", "", true)
		fmt.Fprintf(g.buf, "%s}\n", indent)
	}
	if g.deferList {
		fmt.Fprintf(g.buf, "%s    }\n%s}\n%saion_defers_free(&_defs);\n", indent, indent, indent)
	}
	g.scopes = saved
	g.inDefer = false
}
