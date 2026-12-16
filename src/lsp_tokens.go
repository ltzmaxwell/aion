package main

import (
	"reflect"
	"strings"
)

type srcPos struct{ Line, Col int }

func (p srcPos) before(q srcPos) bool {
	return p.Line < q.Line || (p.Line == q.Line && p.Col < q.Col)
}

// docTokens is the token list of one text with the block each token is in.
type docTokens struct {
	list  []Token
	index map[srcPos]int
	open  []int // index of the innermost `{` around each token, or -1
	close map[int]int
}

func newDocTokens(text string) docTokens {
	t := docTokens{list: lex(text), index: map[srcPos]int{}, close: map[int]int{}}
	var stack []int
	t.open = make([]int, len(t.list))
	for i, tok := range t.list {
		t.index[srcPos{tok.Span.Line, tok.Span.Col}] = i
		t.open[i] = -1
		if tok.Kind == TokRBrace && len(stack) > 0 {
			t.close[stack[len(stack)-1]] = i
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			t.open[i] = stack[len(stack)-1]
		}
		if tok.Kind == TokLBrace {
			stack = append(stack, i)
		}
	}
	return t
}

// at finds the token that starts at sp.
func (t docTokens) at(sp Span) (int, bool) {
	if sp.Line <= 0 {
		return 0, false
	}
	i, ok := t.index[srcPos{sp.Line, sp.Col}]
	return i, ok
}

// after returns the span of the nth token after the one at sp.
func (t docTokens) after(sp Span, n int) Span {
	i, ok := t.at(sp)
	if !ok || i+n >= len(t.list) {
		return Span{}
	}
	return t.list[i+n].Span
}

// scopeEnd returns where the name declared at token i stops being visible. A
// name followed by `:=`, a type or `=` lives to the end of its block; one
// declared in a header (parameter, match binding, `with`) to the end of the body.
func (t docTokens) scopeEnd(i int) srcPos {
	end := func(j int) srcPos {
		if j < 0 || j >= len(t.list) {
			return srcPos{1 << 30, 0}
		}
		return srcPos{t.list[j].Span.Line, t.list[j].Span.Col}
	}
	depth := 0
	header := false
	for j := i - 1; j >= 0 && t.open[j] == t.open[i] && !header; j-- {
		switch t.list[j].Kind {
		case TokRParen:
			depth++
		case TokLParen:
			depth--
			header = depth < 0
		case TokLBrace, TokRBrace:
			j = 0
		}
	}
	prev := func(n int) string {
		if i-n >= 0 {
			return t.list[i-n].Text
		}
		return ""
	}
	header = header || prev(1) == "with" || (prev(1) == "mut" && prev(2) == "with") || t.open[i] < 0
	if header {
		for j := i + 1; j < len(t.list); j++ {
			if t.list[j].Kind == TokLBrace && t.open[j] == t.open[i] {
				return end(t.closeOf(j))
			}
			if t.list[j].Kind == TokRBrace && t.open[j] != t.open[i] {
				break
			}
		}
	}
	if t.open[i] < 0 {
		return end(-1)
	}
	stop := t.closeOf(t.open[i])
	for j := i + 1; j < stop && j < len(t.list); j++ {
		if t.open[j] == t.open[i] && t.list[j].Kind == TokIdent && (t.list[j].Text == "case" || t.list[j].Text == "default") {
			return end(j)
		}
	}
	return end(stop)
}

func (t docTokens) closeOf(open int) int {
	if c, ok := t.close[open]; ok {
		return c
	}
	return len(t.list)
}

// moveToText returns the tree of good with every position moved to where the
// same line is in text. Places on changed lines get no position at all, so
// nothing is ever looked up or edited at a stale one.
func moveToText(path, good, text string) *File {
	f, d := parseFile(path, good)
	if d != nil {
		return nil
	}
	old, cur := strings.Split(good, "\n"), strings.Split(text, "\n")
	head := 0
	for head < len(old) && head < len(cur) && old[head] == cur[head] {
		head++
	}
	tail := 0
	for tail < len(old)-head && tail < len(cur)-head && old[len(old)-1-tail] == cur[len(cur)-1-tail] {
		tail++
	}
	move := func(sp Span) Span {
		switch {
		case sp.Line <= head:
			return sp
		case sp.Line > len(old)-tail:
			sp.Line += len(cur) - len(old)
			return sp
		}
		return Span{}
	}
	moveSpans(reflect.ValueOf(f), move, map[uintptr]bool{})
	return f
}

var spanType = reflect.TypeOf(Span{})

func moveSpans(v reflect.Value, move func(Span) Span, seen map[uintptr]bool) {
	switch v.Kind() {
	case reflect.Ptr:
		// A node may be shared: `x += 1` reads and writes one expression.
		if !v.IsNil() && !seen[v.Pointer()] {
			seen[v.Pointer()] = true
			moveSpans(v.Elem(), move, seen)
		}
	case reflect.Interface:
		if !v.IsNil() {
			moveSpans(v.Elem(), move, seen)
		}
	case reflect.Slice:
		// Two nodes may also share one slice of type arguments.
		if v.Len() == 0 || seen[v.Pointer()] {
			return
		}
		seen[v.Pointer()] = true
		for i := 0; i < v.Len(); i++ {
			moveSpans(v.Index(i), move, seen)
		}
	case reflect.Struct:
		if v.Type() == spanType {
			v.Set(reflect.ValueOf(move(v.Interface().(Span))))
			return
		}
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).PkgPath == "" {
				moveSpans(v.Field(i), move, seen)
			}
		}
	}
}
