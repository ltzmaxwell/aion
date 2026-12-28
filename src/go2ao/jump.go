package go2ao

import (
	"go/ast"
	"go/token"
)

// Aion has no labels. `break L` out of more than one statement sets a flag and leaves the inner
// statement; after each one on the way the flag is asked again.

// frame is a statement that `break` leaves.
type frame struct {
	label   string
	loop    bool
	flag    string          // the variable: 1 to leave the statement, 2 to go on with its next pass
	cont    bool            // some jump wants the next pass
	through map[*frame]bool // outer statements that a jump in here goes to
}

// within writes one statement that `break` can leave.
func (t *translator) within(loop bool, write func()) {
	f := &frame{label: t.label, loop: loop, through: map[*frame]bool{}}
	t.label = ""
	start := t.out.Len()
	t.frames = append(t.frames, f)
	write()
	t.frames = t.frames[:len(t.frames)-1]
	if f.flag != "" {
		text := t.out.String()
		t.out.Reset()
		t.out.WriteString(text[:start])
		t.line("var %s i64 = 0", f.flag)
		t.out.WriteString(text[start:])
	}
	for i := len(t.frames) - 1; i >= 0; i-- {
		to := t.frames[i]
		if !f.through[to] {
			continue
		}
		if i < len(t.frames)-1 {
			t.frames[len(t.frames)-1].through[to] = true
			t.line("if %s != 0 {", to.flag)
		} else {
			if to.cont {
				t.line("if %s == 2 {", to.flag)
				t.depth++
				t.line("%s = 0", to.flag)
				t.loops[len(t.loops)-1]()
				t.line("continue")
				t.depth--
				t.line("}")
			}
			t.line("if %s == 1 {", to.flag)
		}
		t.line("    break")
		t.line("}")
	}
}

func (t *translator) branch(s *ast.BranchStmt) {
	switch s.Tok {
	case token.GOTO:
		t.no(s, "goto")
	case token.FALLTHROUGH:
		t.no(s, "fallthrough")
	}
	if s.Label != nil {
		if t.loose {
			t.no(s, "label")
		}
		inner := true // no other statement that this kind of jump leaves lies between
		for i := len(t.frames) - 1; t.frames[i].label != s.Label.Name; i-- {
			inner = inner && s.Tok == token.CONTINUE && !t.frames[i].loop
		}
		if !inner {
			t.jump(s)
			return
		}
	}
	if s.Tok == token.CONTINUE {
		t.loops[len(t.loops)-1]()
	}
	t.line("%s", s.Tok)
}

func (t *translator) jump(s *ast.BranchStmt) {
	i := len(t.frames) - 1
	for t.frames[i].label != s.Label.Name {
		i--
	}
	to, how := t.frames[i], 1
	if to.flag == "" {
		to.flag = t.temp()
	}
	if s.Tok == token.CONTINUE {
		to.cont, how = true, 2
	}
	t.frames[len(t.frames)-1].through[to] = true
	t.line("%s = %d", to.flag, how)
	t.line("break")
}
