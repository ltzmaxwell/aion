package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// Canonical comment-preserving formatter for Aion source files (`aionc fmt`).
// Enforces:
//   - 4-space indentation with Go-style switch case alignment and +4 contract clauses
//   - Canonical single-space operator, keyword, punctuation, and bracket spacing
//   - Lossless literal & comment preservation (verbatim raw strings, chars, hex, comments)
//   - Strict idempotence: formatAionSource(formatAionSource(s)) == formatAionSource(s)
//   - Parse validation before AND after formatting so syntax is never corrupted.

type fmtTokKind int

const (
	fTokIdent fmtTokKind = iota
	fTokNumber
	fTokString
	fTokChar
	fTokOp
	fTokPunct
	fTokComment
	fTokNewline
)

type fmtTok struct {
	Kind fmtTokKind
	Raw  string
	Line int
}

func lexForFmt(src string) []fmtTok {
	var toks []fmtTok
	n := len(src)
	i := 0
	line := 1
	for i < n {
		ch := src[i]
		if ch == '\r' {
			i++
			continue
		}
		if ch == '\n' {
			toks = append(toks, fmtTok{Kind: fTokNewline, Raw: "\n", Line: line})
			line++
			i++
			continue
		}
		if ch == ' ' || ch == '\t' {
			i++
			continue
		}
		// Line comment
		if ch == '/' && i+1 < n && src[i+1] == '/' {
			start := i
			for i < n && src[i] != '\n' { // as the compiler reads it; a stray '\r' is dropped, as in gofmt
				i++
			}
			raw := strings.TrimRight(strings.ReplaceAll(src[start:i], "\r", ""), " \t")
			toks = append(toks, fmtTok{Kind: fTokComment, Raw: raw, Line: line})
			continue
		}
		// Identifier / keyword
		if unicode.IsLetter(rune(ch)) || ch == '_' {
			start := i
			for i < n && (unicode.IsLetter(rune(src[i])) || unicode.IsDigit(rune(src[i])) || src[i] == '_') {
				i++
			}
			toks = append(toks, fmtTok{Kind: fTokIdent, Raw: src[start:i], Line: line})
			continue
		}
		// Number literal (decimal, hex 0x..., float 1.0, 1e-6)
		if unicode.IsDigit(rune(ch)) {
			start := i
			if ch == '0' && i+1 < n && (src[i+1] == 'x' || src[i+1] == 'X') {
				i += 2
				for i < n && (unicode.IsDigit(rune(src[i])) || (src[i] >= 'a' && src[i] <= 'f') || (src[i] >= 'A' && src[i] <= 'F')) {
					i++
				}
			} else {
				for i < n && unicode.IsDigit(rune(src[i])) {
					i++
				}
				if i+1 < n && src[i] == '.' && unicode.IsDigit(rune(src[i+1])) {
					i++
					for i < n && unicode.IsDigit(rune(src[i])) {
						i++
					}
				}
				if i < n && (src[i] == 'e' || src[i] == 'E') {
					j := i + 1
					if j < n && (src[j] == '-' || src[j] == '+') {
						j++
					}
					if j < n && unicode.IsDigit(rune(src[j])) {
						i = j
						for i < n && unicode.IsDigit(rune(src[i])) {
							i++
						}
					}
				}
			}
			toks = append(toks, fmtTok{Kind: fTokNumber, Raw: src[start:i], Line: line})
			continue
		}
		// String literal (preserve exact raw text)
		if ch == '"' {
			start := i
			i++
			for i < n && src[i] != '"' && src[i] != '\n' {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				i++
			}
			if i < n && src[i] == '"' {
				i++
			}
			toks = append(toks, fmtTok{Kind: fTokString, Raw: src[start:i], Line: line})
			continue
		}
		if ch == '`' {
			end := strings.IndexByte(src[i+1:], '`')
			raw := src[i:]
			if end >= 0 {
				raw = src[i : i+end+2]
			}
			toks = append(toks, fmtTok{Kind: fTokString, Raw: strings.ReplaceAll(raw, "\r", ""), Line: line})
			line += strings.Count(raw, "\n")
			i += len(raw)
			continue
		}
		// Char literal (preserve exact raw text)
		if ch == '\'' {
			start := i
			i++
			for i < n && src[i] != '\'' && src[i] != '\n' {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				i++
			}
			if i < n && src[i] == '\'' {
				i++
			}
			toks = append(toks, fmtTok{Kind: fTokChar, Raw: src[start:i], Line: line})
			continue
		}
		// 3-char operator
		if i+2 < n && (src[i:i+3] == "==>" || src[i:i+3] == "<<=" || src[i:i+3] == ">>=") {
			toks = append(toks, fmtTok{Kind: fTokOp, Raw: src[i : i+3], Line: line})
			i += 3
			continue
		}
		// 2-char operators
		if i+1 < n {
			two := src[i : i+2]
			switch two {
			case ":=", "??", "++", "--", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "->", "=>", "==", "!=", "<=", ">=", "&&", "||", "<<", ">>":
				toks = append(toks, fmtTok{Kind: fTokOp, Raw: two, Line: line})
				i += 2
				continue
			}
		}
		// Single-char punctuation / operator
		raw := src[i : i+1]
		i++
		switch ch {
		case '(', ')', '{', '}', '[', ']', ',', ':', '.', ';', '@':
			toks = append(toks, fmtTok{Kind: fTokPunct, Raw: raw, Line: line})
		default:
			toks = append(toks, fmtTok{Kind: fTokOp, Raw: raw, Line: line})
		}
	}
	return toks
}

func isBinaryOpStr(s string) bool {
	switch s {
	case "+", "*", "/", "%", "=", ":=", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "<<=", ">>=", "==", "!=", "<", "<=", ">", ">=",
		"&&", "||", "??", "==>", "=>", "->", "|", "^", "&", "<<", ">>":
		return true
	}
	return false
}

func isUnaryPredecessor(prev *fmtTok) bool {
	if prev == nil {
		return true
	}
	if prev.Kind == fTokOp {
		return prev.Raw != "++" && prev.Raw != "--" && prev.Raw != "?"
	}
	if prev.Kind == fTokPunct {
		switch prev.Raw {
		case "(", "[", "{", ",", ":", ";":
			return true
		}
		return false
	}
	if prev.Kind == fTokIdent {
		switch prev.Raw {
		case "return", "if", "for", "while", "switch", "match", "case",
			"requires", "ensures", "invariant", "decreases", "preserves",
			"mut", "move", "borrow", "sink", "else", "in", "defer":
			return true
		}
	}
	return false
}

func isContractKeyword(s string) bool {
	switch s {
	case "requires", "ensures", "invariant", "decreases", "preserves", "nopanic":
		return true
	}
	return false
}

func isSpaceBeforeLParenKeyword(s string) bool {
	switch s {
	case "if", "for", "while", "return", "switch", "match", "case", "const", "import",
		"requires", "ensures", "invariant", "decreases", "preserves",
		"mut", "move", "borrow", "sink", "else", "in", "defer":
		return true
	}
	return false
}

func isMethodReceiverFunc(lineToks []fmtTok, idx int, braceDepth int) bool {
	if braceDepth != 0 || idx+1 >= len(lineToks) {
		return false
	}
	t := lineToks[idx]
	if t.Kind != fTokIdent || (t.Raw != "func" && t.Raw != "fn") {
		return false
	}
	if lineToks[idx+1].Raw != "(" {
		return false
	}
	// Check that this is a top-level declaration (`func` or `pure func` or `@attr func` or `ghost func`).
	for k := 0; k < idx; k++ {
		r := lineToks[k].Raw
		if r != "pure" && r != "kernel" && r != "ghost" && r != "@" && !(k > 0 && lineToks[k-1].Raw == "@") {
			return false
		}
	}
	// Find matching ')' on the same line and check if an identifier (method name) follows.
	depth := 0
	for k := idx + 1; k < len(lineToks); k++ {
		if lineToks[k].Raw == "(" {
			depth++
		} else if lineToks[k].Raw == ")" {
			depth--
			if depth == 0 {
				return k+1 < len(lineToks) && lineToks[k+1].Kind == fTokIdent &&
					!isContractKeyword(lineToks[k+1].Raw) &&
					lineToks[k+1].Raw != "{" && lineToks[k+1].Raw != "->"
			}
		}
	}
	return false
}

func fmtLineTokens(lineToks []fmtTok, braceDepth int, inBracketStack []byte) (string, []byte) {
	if len(lineToks) == 0 {
		return "", inBracketStack
	}
	stack := make([]byte, len(inBracketStack))
	copy(stack, inBracketStack)
	var b strings.Builder

	isCaseLine := lineToks[0].Kind == fTokIdent && (lineToks[0].Raw == "case" || lineToks[0].Raw == "default")
	var prev *fmtTok

	for i := 0; i < len(lineToks); i++ {
		cur := lineToks[i]
		var next *fmtTok
		if i+1 < len(lineToks) {
			next = &lineToks[i+1]
		}

		// Trailing inline comment: separate by one space
		if cur.Kind == fTokComment {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(cur.Raw)
			continue
		}

		needSpace := false
		if prev != nil {
			needSpace = shouldSpaceBetween(lineToks, i-1, i, braceDepth, stack, isCaseLine)
		}
		if needSpace {
			b.WriteByte(' ')
		}
		b.WriteString(cur.Raw)

		// Maintain bracket stack for distinguishing `s[lo:hi]` vs `field: val`
		if cur.Kind == fTokPunct {
			switch cur.Raw {
			case "(", "[", "{":
				open := cur.Raw[0]
				if isSliceLitLBrace(lineToks, i, stack) {
					open = sliceLitOpen
				}
				stack = append(stack, open)
			case ")", "]", "}":
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
		}
		_ = next
		cCopy := cur
		prev = &cCopy
	}
	return b.String(), stack
}

// sliceLitOpen marks the `{` of a slice literal, or of an element without its type, on the bracket stack.
const sliceLitOpen = 'L'

// isSliceLitLBrace: token i opens the elements of `[]T{…}`, or an element `{…}` inside them.
// stack holds what is open before token i.
func isSliceLitLBrace(toks []fmtTok, i int, stack []byte) bool {
	if toks[i].Raw != "{" {
		return false
	}
	if len(stack) > 0 && stack[len(stack)-1] == sliceLitOpen && (i == 0 || toks[i-1].Raw == "," || toks[i-1].Raw == "{") {
		return true
	}
	for k := i - 2; k >= 0; k-- {
		isSliceHead := toks[k].Raw == "[" && toks[k+1].Raw == "]"
		isArrayHead := toks[k].Raw == "[" && k+2 < len(toks) && (toks[k+1].Kind == fTokNumber || toks[k+1].Kind == fTokIdent) && toks[k+2].Raw == "]"
		if (!isSliceHead && !isArrayHead) || skipFmtType(toks, k) != i {
			continue
		}
		if k == 0 {
			return true
		}
		switch p := toks[k-1]; {
		case p.Raw == "]" || p.Raw == ")":
			continue // the inside of `[][]T`, or a result type
		case p.Kind == fTokIdent:
			return p.Raw == "return" || p.Raw == "range" || p.Raw == "old"
		}
		return true
	}
	return false
}

// skipFmtType is the index after the type that starts at token i.
func skipFmtType(toks []fmtTok, i int) int {
	closing := func(i int) int { // after the bracket that closes the one at i
		for depth := 0; i < len(toks); i++ {
			switch toks[i].Raw {
			case "(", "[":
				depth++
			case ")", "]":
				if depth--; depth == 0 {
					return i + 1
				}
			}
		}
		return i
	}
	for i < len(toks) && toks[i].Raw == "[" {
		if i+1 < len(toks) && toks[i+1].Raw == "]" {
			i += 2
		} else if i+2 < len(toks) && (toks[i+1].Kind == fTokNumber || toks[i+1].Kind == fTokIdent) && toks[i+2].Raw == "]" {
			i += 3
		} else {
			break
		}
	}
	if i < len(toks) && toks[i].Raw == "scoped" {
		i++
	}
	if i+1 < len(toks) && toks[i].Raw == "func" && toks[i+1].Raw == "(" {
		if i = closing(i + 1); i < len(toks) && (toks[i].Kind == fTokIdent || toks[i].Raw == "[") {
			return skipFmtType(toks, i)
		}
		if i < len(toks) && toks[i].Raw == "(" { // several results
			return closing(i)
		}
		return i
	}
	for i++; i+1 < len(toks) && toks[i].Raw == "."; {
		i += 2
	}
	if i < len(toks) && toks[i].Raw == "[" {
		i = closing(i)
	}
	return i
}

// insideParens tells whether a `(` or `[` before token i of the line is still open there.
func insideParens(lineToks []fmtTok, i int) bool {
	depth := 0
	for _, t := range lineToks[:i] {
		switch t.Raw {
		case "(", "[":
			depth++
		case ")", "]":
			depth--
		}
	}
	return depth > 0
}

// closesFuncParams tells whether the `)` at i ends the parameters of `func(…)`.
func closesFuncParams(toks []fmtTok, i int) bool {
	depth := 0
	for ; i > 0; i-- {
		switch toks[i].Raw {
		case ")":
			depth++
		case "(":
			if depth--; depth == 0 {
				return toks[i-1].Raw == "func"
			}
		}
	}
	return false
}

func isStructLitLBrace(lineToks []fmtTok, lbraceIdx int, isCaseLine bool) bool {
	if lbraceIdx <= 0 {
		return false
	}
	prev := lineToks[lbraceIdx-1]
	if prev.Raw == ")" || prev.Raw == "=>" {
		return false
	}
	first := lineToks[0].Raw
	if first == "}" && len(lineToks) > 1 { // `} else if a > b {`
		first = lineToks[1].Raw
	}
	if isBlockHeaderKeyword(first) && !insideParens(lineToks, lbraceIdx) || first == "func" || first == "fn" || first == "lemma" || first == "ghost" || first == "pure" || first == "kernel" ||
		first == "@" || first == "type" || first == "enum" || isContractKeyword(first) || isCaseLine {
		return false
	}
	if prev.Raw == "]" {
		// Generic struct literal `Pair[A, B]{...}` (type/enum/with/if headers already returned false above).
		return true
	}
	if prev.Kind != fTokIdent {
		return false
	}
	if isBlockHeaderKeyword(prev.Raw) || prev.Raw == "struct" || prev.Raw == "enum" || prev.Raw == "interface" {
		return false
	}
	// Check if preceded on this line by an inline closure header `func(...) [RetType] {`
	pdepth := 0
	for k := lbraceIdx - 1; k >= 0; k-- {
		r := lineToks[k].Raw
		if r == ")" {
			pdepth++
		} else if r == "(" {
			if pdepth > 0 {
				pdepth--
			} else {
				break
			}
		} else if pdepth == 0 {
			if r == "func" || r == "fn" {
				return false
			}
			if r == "=" || r == ":=" || r == "," || r == ";" {
				break
			}
		}
	}
	return true
}

func shouldSpaceBetween(lineToks []fmtTok, pi, ci int, braceDepth int, stack []byte, isCaseLine bool) bool {
	p := lineToks[pi]
	c := lineToks[ci]

	// No space after opening delimiters or before closing delimiters
	if p.Kind == fTokPunct && (p.Raw == "(" || p.Raw == "[" || p.Raw == "@" || p.Raw == ".") {
		return false
	}
	if c.Kind == fTokPunct && (c.Raw == ")" || c.Raw == "]" || c.Raw == "," || c.Raw == ";" || c.Raw == "." || c.Raw == ":") {
		return false
	}
	// Empty `{}` has no inner space; non-empty inline `{ ... }` gets clean spacing
	if p.Raw == "{" && c.Raw == "}" {
		return false
	}
	if (p.Raw == "{" || c.Raw == "}") && len(stack) > 0 && stack[len(stack)-1] == sliceLitOpen {
		return false
	}
	if p.Raw == "{" {
		return !isStructLitLBrace(lineToks, pi, isCaseLine)
	}
	if c.Raw == "}" {
		// Match whether the matching `{` on this line had inner space.
		depth := 0
		for k := ci - 1; k >= 0; k-- {
			if lineToks[k].Raw == "}" {
				depth++
			} else if lineToks[k].Raw == "{" {
				if depth == 0 {
					return !isStructLitLBrace(lineToks, k, isCaseLine)
				}
				depth--
			}
		}
		return true
	}

	// Space after `,` and `;`
	if p.Raw == "," || p.Raw == ";" {
		return true
	}

	if c.Raw == "{" && isSliceLitLBrace(lineToks, ci, stack) {
		return false
	}

	// Colon spacing: `s[lo:hi]` has no space after `:`, except `[D: dim]` and declaration type bounds `[T: Bound]`;
	// struct field `a: 1` has space after `:`.
	if p.Raw == ":" {
		if len(stack) > 0 && stack[len(stack)-1] == '[' {
			if c.Kind == fTokIdent && c.Raw == "dim" {
				return true
			}
			// Inside a declaration header `func`/`fn`/`type`/`enum` before any `(` or `{`, `[T: Bound]` gets a space.
			hasDeclKw := false
			for k := 0; k < pi; k++ {
				if lineToks[k].Raw == "(" || lineToks[k].Raw == "{" {
					hasDeclKw = false
					break
				}
				if lineToks[k].Kind == fTokIdent && (lineToks[k].Raw == "func" || lineToks[k].Raw == "fn" || lineToks[k].Raw == "type" || lineToks[k].Raw == "enum") {
					hasDeclKw = true
				}
			}
			return hasDeclKw
		}
		return true
	}

	// Postfix `++` / `--` / `?`: no space before, but `x? ?` must not become `x??`
	if c.Raw == "++" || c.Raw == "--" || c.Raw == "?" && p.Raw != "?" {
		return false
	}

	// Unary `!`: no space after `!`
	if p.Raw == "!" {
		return false
	}

	// Unary vs binary `-`
	if p.Raw == "-" {
		var beforeP *fmtTok
		if pi > 0 {
			beforeP = &lineToks[pi-1]
		}
		if isUnaryPredecessor(beforeP) {
			// `- -x` must not become the decrement token `--`.
			return c.Raw == "-" || c.Raw == "--"
		}
		return true
	}
	if c.Raw == "-" {
		// Space before `-` unless after `(`/`[` (already handled above)
		return true
	}

	// Binary operators: space on both sides
	if isBinaryOpStr(p.Raw) || isBinaryOpStr(c.Raw) {
		return true
	}

	// Before `(`: space after keywords, top-level method receiver `func (r T)`, or multi-return `) (T1, T2)`
	if c.Raw == "(" {
		if p.Kind == fTokIdent && isSpaceBeforeLParenKeyword(p.Raw) {
			return true
		}
		if isMethodReceiverFunc(lineToks, pi, braceDepth) {
			return true
		}
		if p.Raw == ")" {
			if closesFuncParams(lineToks, pi) {
				return true
			}
			first := lineToks[0].Raw
			if first == "func" || first == "fn" || first == "pure" || first == "extern" || first == "@" || braceDepth == 1 {
				// Multi-return signature `func divmod(a i64, b i64) (i64, i64)` or interface method `m() (i64, Error)`
				if braceDepth == 0 || (len(lineToks) > ci+1 && lineToks[0].Kind == fTokIdent && !strings.Contains(lineToks[0].Raw, "=")) {
					// Only treat `) (` as multi-return when inside a signature (not a chained call like `get_fn()(1)`)
					if first == "func" || first == "fn" || first == "pure" || first == "extern" || first == "@" {
						return true
					}
				}
			}
		}
		return false
	}

	// Before `[`: space after keywords (`return []u8`, `var x []u8`, `mut xs`), no space after identifier/call/index/slice `xs[i]`, `[]u8`, `Map[K, V]`
	if c.Raw == "[" {
		if p.Kind == fTokIdent {
			switch p.Raw {
			case "var", "let", "return", "mut", "move", "borrow", "sink", "if", "for", "while", "case", "type":
				return true
			}
			// `name []T` in param/field/var decls: `[]` has immediate `]` after `[`!
			if ci+1 < len(lineToks) && lineToks[ci+1].Raw == "]" {
				// Slice type `[]T` after param/field/var/func name: put space (`xs []u8`, `make([]u8, 0)` already handled by `p.Raw == "("`)
				if p.Raw != "]" {
					return true
				}
				// Nested slice `[][]u8` -> no space between `]` and `[`
				return false
			}
			return false
		}
		if p.Raw == ")" {
			// `) []u8` return type!
			if ci+1 < len(lineToks) && lineToks[ci+1].Raw == "]" {
				return true
			}
			return false
		}
		if p.Raw == "]" {
			// `[][]u8` or `a[i][j]` -> no space
			return false
		}
		return false
	}

	// After `]`:
	if p.Raw == "]" {
		// Slice type prefix `[]T`: immediately followed by element type `u8`, `Ref`, `Map`, `Ident` -> NO space!
		if pi > 0 && lineToks[pi-1].Raw == "[" {
			// `[]u8`, `[]MyStruct`, `[]Ref[T]`
			if c.Raw == "{" {
				return true
			}
			return false
		}
		// Generic type args `Pair[A, B]{...}` vs block opener `enum Maybe[T] {` / `with mut x := xs[0] {`
		if c.Raw == "{" {
			return !isStructLitLBrace(lineToks, ci, isCaseLine)
		}
		// Otherwise `Map[K, V] =`, `xs[i] +`, `func f[T](x T)` -> space before identifier/keyword
		return true
	}

	// Before `{`: struct literal `TypeName{...}` has NO space; blocks/decls HAVE space!
	if c.Raw == "{" {
		return !isStructLitLBrace(lineToks, ci, isCaseLine)
	}

	// Default between two adjacent tokens (e.g. `var x i64`, `return 0`, `func main`, `) i64`)
	return true
}

func isBlockHeaderKeyword(s string) bool {
	switch s {
	case "if", "else", "for", "while", "switch", "match", "region", "with", "ghost":
		return true
	}
	return false
}

// formatAionSource formats Aion source text into canonical form.
// Validates syntax with parseFile before and after formatting.
func formatAionSource(filename, src string) (string, *Diagnostic) {
	if _, diag := parseFile(filename, src); diag != nil {
		return "", diag
	}
	toks := lexForFmt(strings.TrimPrefix(src, utf8BOM))

	// Split token stream into lines.
	var lines [][]fmtTok
	var cur []fmtTok
	for _, tk := range toks {
		if tk.Kind == fTokNewline {
			lines = append(lines, cur)
			cur = nil
		} else {
			cur = append(cur, tk)
		}
	}
	if len(cur) > 0 {
		lines = append(lines, cur)
	}

	type openFrame struct {
		ch       byte // '{' or '('
		added    int  // 0 or 1 indent levels contributed by this open delimiter
		isSwitch bool
	}
	var outLines []string
	var openStack []openFrame
	braceDepth := 0
	curIndent := 0
	var bracketStack []byte
	prevBlank := true // strip leading blank lines
	prevEndedWithContOp := false

	for _, lt := range lines {
		if len(lt) == 0 {
			if !prevBlank {
				outLines = append(outLines, "")
				prevBlank = true
			}
			continue
		}
		prevBlank = false

		// Count leading closers (`}` or `)`) to compute this line's effective indent.
		leadClosers := 0
		for _, tk := range lt {
			if tk.Kind == fTokPunct && (tk.Raw == "}" || tk.Raw == ")") {
				leadClosers++
			} else {
				break
			}
		}
		indent := curIndent
		lineBrace := braceDepth
		for k := 0; k < leadClosers && k < len(openStack); k++ {
			fr := openStack[len(openStack)-1-k]
			indent -= fr.added
			if fr.ch == '{' && lineBrace > 0 {
				lineBrace--
			}
		}
		if indent < 0 {
			indent = 0
		}

		first := lt[0]
		inSwitch := false
		for k := len(openStack) - 1; k >= 0; k-- {
			if openStack[k].ch == '{' {
				inSwitch = openStack[k].isSwitch
				break
			}
		}
		isCaseOrDefault := inSwitch && first.Kind == fTokIdent && (first.Raw == "case" || first.Raw == "default")
		if isCaseOrDefault && indent > 0 {
			indent--
		}

		// Contract clauses before a function or loop `{` get +1 indent
		inParen := len(openStack) > 0 && openStack[len(openStack)-1].ch == '('
		if first.Kind == fTokIdent && isContractKeyword(first.Raw) && leadClosers == 0 {
			indent++
		} else if prevEndedWithContOp && !inParen && leadClosers == 0 && first.Kind != fTokComment {
			indent++
		}

		formatted, nextStack := fmtLineTokens(lt, lineBrace, bracketStack)
		bracketStack = nextStack

		if indent > 0 {
			outLines = append(outLines, strings.Repeat("    ", indent)+formatted)
		} else {
			outLines = append(outLines, formatted)
		}

		// Update open delimiter stack: match intra-line pairs first; among net-new
		// unclosed openers on this line, assign `added = 1` to the LAST one (e.g., `{`
		// in `run_scoped(func(...) {`, or `(` in `foo(\n`).
		lineStartsSwitch := first.Kind == fTokIdent && first.Raw == "switch"
		startLen := len(openStack)
		var newIdx []int
		for _, tk := range lt {
			if tk.Kind != fTokPunct {
				continue
			}
			switch tk.Raw {
			case "{", "(":
				sw := false
				if tk.Raw == "{" {
					braceDepth++
					if lineStartsSwitch {
						sw = true
						lineStartsSwitch = false
					}
				}
				openStack = append(openStack, openFrame{ch: tk.Raw[0], added: 0, isSwitch: sw})
				newIdx = append(newIdx, len(openStack)-1)
			case "}", ")":
				if tk.Raw == "}" && braceDepth > 0 {
					braceDepth--
				}
				want := byte('{')
				if tk.Raw == ")" {
					want = '('
				}
				for k := len(openStack) - 1; k >= 0; k-- {
					if openStack[k].ch == want {
						curIndent -= openStack[k].added
						if curIndent < 0 {
							curIndent = 0
						}
						openStack = append(openStack[:k], openStack[k+1:]...)
						if k < startLen {
							startLen--
						}
						// Remove any tracked newIdx >= k and shift indices above k
						filtered := newIdx[:0]
						for _, idx := range newIdx {
							if idx == k {
								continue
							}
							if idx > k {
								idx--
							}
							filtered = append(filtered, idx)
						}
						newIdx = filtered
						break
					}
				}
			}
		}
		if len(newIdx) > 0 {
			last := newIdx[len(newIdx)-1]
			openStack[last].added = 1
			curIndent++
		}

		// Check if the last non-comment token on this line is a line-continuation operator
		prevEndedWithContOp = false
		for k := len(lt) - 1; k >= 0; k-- {
			if lt[k].Kind == fTokComment {
				continue
			}
			switch lt[k].Raw {
			case "+", "&&", "||", "==>", "=":
				prevEndedWithContOp = true
			}
			break
		}
	}

	// Trim trailing blank lines
	for len(outLines) > 0 && outLines[len(outLines)-1] == "" {
		outLines = outLines[:len(outLines)-1]
	}

	res := strings.Join(outLines, "\n") + "\n"
	if _, diag := parseFile(filename, res); diag != nil {
		return "", &Diagnostic{
			ErrorCode: "E001_PARSE_ERROR",
			File:      filename,
			Span:      diag.Span,
			Message:   "formatter internal error: formatted output failed to parse: " + diag.Message,
		}
	}
	return res, nil
}

func collectFmtFiles(targets []string) ([]string, error) {
	var files []string
	seen := map[string]bool{}
	for _, t := range targets {
		st, err := os.Stat(t)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			clean := filepath.Clean(t)
			if !seen[clean] {
				seen[clean] = true
				files = append(files, clean)
			}
			continue
		}
		err = filepath.WalkDir(t, func(p string, d os.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			if d.IsDir() {
				base := d.Name()
				if p != t && (strings.HasPrefix(base, ".") || base == "review" || base == "bin") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(p, ".ao") {
				clean := filepath.Clean(p)
				if !seen[clean] {
					seen[clean] = true
					files = append(files, clean)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	return files, nil
}

func runFmtCLI(args []string) int {
	writeBack := false
	checkOnly := false
	listDiff := false
	asJSON := false
	var targets []string
	for _, a := range args {
		switch a {
		case "-w", "--write":
			writeBack = true
		case "--check", "-l":
			checkOnly = true
		case "-d", "--diff":
			listDiff = true
		case "--json":
			asJSON = true
		case "-h", "--help":
			fmt.Fprintln(os.Stdout, "usage: aionc fmt [-w|--write] [--check] [-d|--diff] <file.ao|dir... | ->")
			return 0
		default:
			if strings.HasPrefix(a, "-") && a != "-" {
				fmt.Fprintf(os.Stderr, "aionc fmt: unknown flag %q\n", a)
				return 2
			}
			targets = append(targets, a)
		}
	}
	if len(targets) == 0 {
		fmt.Fprintln(os.Stderr, "usage: aionc fmt [-w|--write] [--check] [-d|--diff] <file.ao|dir... | ->")
		return 2
	}

	// Single stdin mode: `aionc fmt -`
	if len(targets) == 1 && targets[0] == "-" {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		formatted, diag := formatAionSource("<stdin>", string(raw))
		if diag != nil {
			printDiagnostic(*diag, asJSON)
			return 1
		}
		if checkOnly {
			if formatted != string(raw) {
				fmt.Fprintln(os.Stderr, "<stdin>")
				return 1
			}
			return 0
		}
		fmt.Print(formatted)
		return 0
	}

	files, err := collectFmtFiles(targets)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "aionc fmt: no .ao files found")
		return 2
	}

	unformatted := 0
	for _, path := range files {
		rawBytes, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		raw := string(rawBytes)
		formatted, diag := formatAionSource(path, raw)
		if diag != nil {
			printDiagnostic(*diag, asJSON)
			return 1
		}
		changed := formatted != raw
		if checkOnly {
			if changed {
				fmt.Println(path)
				unformatted++
			}
			continue
		}
		if listDiff {
			if changed {
				fmt.Printf("--- %s (original)\n+++ %s (formatted)\n", path, path)
				origL := strings.Split(raw, "\n")
				fmtL := strings.Split(formatted, "\n")
				maxL := len(origL)
				if len(fmtL) > maxL {
					maxL = len(fmtL)
				}
				for i := 0; i < maxL; i++ {
					var o, n string
					if i < len(origL) {
						o = origL[i]
					}
					if i < len(fmtL) {
						n = fmtL[i]
					}
					if o != n {
						fmt.Printf("L%d - %s\nL%d + %s\n", i+1, o, i+1, n)
					}
				}
			}
			continue
		}
		if writeBack {
			if changed {
				if err := os.WriteFile(path, []byte(formatted), 0o644); err != nil {
					fmt.Fprintln(os.Stderr, err)
					return 2
				}
			}
			continue
		}
		fmt.Print(formatted)
	}
	if checkOnly && unformatted > 0 {
		return 1
	}
	return 0
}
