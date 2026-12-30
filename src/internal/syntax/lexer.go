package syntax

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const utf8BOM = "\xef\xbb\xbf"

// Identifiers are ASCII; testing single bytes as runes would split UTF-8 letters apart.
func isIdentStart(ch byte) bool {
	return ch == '_' || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}

// IsIdentByte reports whether b is a valid ASCII identifier character.
func IsIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func isIdentByte(b byte) bool { return IsIdentByte(b) }

func isDigit(ch byte) bool { return ch >= '0' && ch <= '9' }

func isHexDigit(ch byte) bool {
	return isDigit(ch) || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')
}

type TokenKind int

const (
	TokEOF TokenKind = iota
	TokIdent
	TokInt
	TokFloat
	TokString
	TokAt
	TokLParen
	TokRParen
	TokLBrace
	TokRBrace
	TokLBracket
	TokRBracket
	TokComma
	TokColon
	TokColonAssign // :=
	TokOpAssign    // += -= *= /= %= &= |= ^= <<= >>=
	TokDot         // .
	TokSemi
	TokArrow    // ->
	TokFatArrow // =>
	TokPlus
	TokPlusPlus // ++
	TokMinus
	TokMinusMinus // --
	TokStar
	TokSlash
	TokPercent
	TokAssign           // =
	TokEq               // ==
	TokNeq              // !=
	TokLt               // <
	TokLe               // <=
	TokGt               // >
	TokGe               // >=
	TokAnd              // &&
	TokOr               // ||
	TokBang             // !
	TokBitAnd           // &
	TokBitOr            // |
	TokBitXor           // ^
	TokShl              // <<
	TokShr              // >>
	TokImplies          // ==>
	TokQuestion         // ?
	TokQuestionQuestion // ??
	TokBad              // malformed input; Text is the message parseFile reports
)

type Token struct {
	Kind TokenKind
	Text string
	Span Span
	// EndLine is the last line of a string in back quotes, else 0.
	EndLine int
}

func Lex(src string) []Token {
	var toks []Token
	line, col := 1, 1
	i := 0
	n := len(src)
	if strings.HasPrefix(src, utf8BOM) {
		i = len(utf8BOM)
	}

	bad := func(l, c int, format string, args ...any) {
		toks = append(toks, Token{Kind: TokBad, Text: fmt.Sprintf(format, args...), Span: Span{Line: l, Col: c, EndCol: c + 1}})
	}
	advance := func() byte {
		ch := src[i]
		i++
		if ch == '\n' {
			line++
			col = 1
		} else {
			col++
		}
		return ch
	}

	for i < n {
		ch := src[i]
		// Whitespace
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			advance()
			continue
		}
		// Line comment
		if ch == '/' && i+1 < n && src[i+1] == '/' {
			for i < n && src[i] != '\n' {
				advance()
			}
			continue
		}

		startLine, startCol := line, col

		// Identifier / keyword
		if isIdentStart(ch) {
			start := i
			for i < n && isIdentByte(src[i]) {
				advance()
			}
			toks = append(toks, Token{
				Kind: TokIdent,
				Text: src[start:i],
				Span: Span{Line: startLine, Col: startCol, EndCol: col},
			})
			continue
		}

		// Integer or float literal (1, 0xff, 1.0, 1e-6, 2.5e3)
		if isDigit(ch) {
			start := i
			kind := TokInt
			if ch == '0' && i+1 < n && (src[i+1] == 'x' || src[i+1] == 'X') {
				advance()
				advance()
				for i < n && isHexDigit(src[i]) {
					advance()
				}
				if i == start+2 || (i < n && isIdentByte(src[i])) {
					for i < n && isIdentByte(src[i]) {
						advance()
					}
					bad(startLine, startCol, "malformed hexadecimal literal %q", src[start:i])
					continue
				}
				toks = append(toks, Token{
					Kind: TokInt,
					Text: src[start:i],
					Span: Span{Line: startLine, Col: startCol, EndCol: col},
				})
				continue
			}
			for i < n && isDigit(src[i]) {
				advance()
			}
			if i+1 < n && src[i] == '.' && isDigit(src[i+1]) {
				kind = TokFloat
				advance()
				for i < n && isDigit(src[i]) {
					advance()
				}
			}
			if i < n && (src[i] == 'e' || src[i] == 'E') {
				j := i + 1
				if j < n && (src[j] == '-' || src[j] == '+') {
					j++
				}
				if j < n && isDigit(src[j]) {
					kind = TokFloat
					for i < j {
						advance()
					}
					for i < n && isDigit(src[i]) {
						advance()
					}
				}
			}
			if i < n && isIdentByte(src[i]) {
				for i < n && isIdentByte(src[i]) {
					advance()
				}
				bad(startLine, startCol, "malformed number %q", src[start:i])
				continue
			}
			if kind == TokInt && i-start > 1 && ch == '0' {
				bad(startLine, startCol, "integer literal %q has a leading zero (octal is not supported)", src[start:i])
				continue
			}
			toks = append(toks, Token{
				Kind: kind,
				Text: src[start:i],
				Span: Span{Line: startLine, Col: startCol, EndCol: col},
			})
			continue
		}

		// Text in back quotes stands for itself, also over several lines. As in Go, a '\r' is dropped.
		if ch == '`' {
			end := strings.IndexByte(src[i+1:], '`')
			if end < 0 {
				bad(startLine, startCol, "string literal in back quotes is not closed")
				for i < n {
					advance()
				}
				continue
			}
			text := strings.ReplaceAll(src[i+1:i+1+end], "\r", "")
			for k := 0; k < end+2; k++ {
				advance()
			}
			tok := Token{Kind: TokString, Text: text, EndLine: line, Span: Span{Line: startLine, Col: startCol, EndCol: col}}
			if line != startLine {
				tok.Span.EndCol = startCol + 1
			}
			toks = append(toks, tok)
			continue
		}

		// String literal, with the escapes that Go has
		if ch == '"' {
			advance()
			var sb []byte
			for i < n && src[i] != '"' && src[i] != '\n' {
				if src[i] == '\\' && i+1 < n && src[i+1] != '\n' {
					r, wide, rest, err := strconv.UnquoteChar(src[i:], '"')
					if err != nil {
						what := "unknown escape"
						if strings.IndexByte("xuU01234567", src[i+1]) >= 0 {
							what = "wrong number in the escape"
						}
						esc, _ := utf8.DecodeRuneInString(src[i+1:])
						bad(line, col, "%s \\%c in string literal", what, esc)
						advance()
						advance()
						continue
					}
					if wide {
						sb = utf8.AppendRune(sb, r)
					} else {
						sb = append(sb, byte(r))
					}
					for i < n-len(rest) {
						advance()
					}
					continue
				}
				sb = append(sb, advance())
			}
			text := string(sb)
			if i >= n || src[i] != '"' {
				bad(startLine, startCol, "string literal is not closed on its line")
				continue
			}
			advance()
			toks = append(toks, Token{
				Kind: TokString,
				Text: text,
				Span: Span{Line: startLine, Col: startCol, EndCol: col},
			})
			continue
		}

		// Character / byte literal ('a', '\n', '\\', '\'', '\0', '\xHH', '\uHHHH', UTF-8 rune) -> TokInt
		if ch == '\'' {
			advance() // opening '
			val := int64(-1)
			hex := func(digits int) int64 {
				for k := 0; k < digits; k++ {
					if i+k >= n || !isHexDigit(src[i+k]) {
						return -1
					}
				}
				hv, _ := strconv.ParseInt(src[i:i+digits], 16, 64)
				for k := 0; k < digits; k++ {
					advance()
				}
				return hv
			}
			if i+1 < n && src[i] == '\\' && src[i+1] != '\n' {
				advance()
				switch advance() {
				case 'a':
					val = '\a'
				case 'b':
					val = '\b'
				case 'f':
					val = '\f'
				case 'n':
					val = '\n'
				case 'r':
					val = '\r'
				case 't':
					val = '\t'
				case 'v':
					val = '\v'
				case '\\':
					val = '\\'
				case '\'':
					val = '\''
				case '"':
					val = '"'
				case '0':
					val = 0
				case 'x':
					val = hex(2)
				case 'u':
					val = hex(4)
				}
			} else if i < n && src[i] != '\'' && src[i] != '\n' && src[i] != '\\' {
				if r, sz := utf8.DecodeRuneInString(src[i:]); r != utf8.RuneError || sz > 1 {
					val = int64(r)
					for k := 0; k < sz; k++ {
						advance()
					}
				}
			}
			if val < 0 || i >= n || src[i] != '\'' {
				for i < n && src[i] != '\'' && src[i] != '\n' {
					advance()
				}
				if i < n && src[i] == '\'' {
					advance()
				}
				bad(startLine, startCol, "malformed character literal (expected one character or a known escape between single quotes)")
				continue
			}
			advance()
			toks = append(toks, Token{
				Kind: TokInt,
				Text: strconv.FormatInt(val, 10),
				Span: Span{Line: startLine, Col: startCol, EndCol: col},
			})
			continue
		}

		// Three-char operators
		if i+2 < n && src[i:i+3] == "==>" {
			advance()
			advance()
			advance()
			toks = append(toks, Token{
				Kind: TokImplies,
				Text: "==>",
				Span: Span{Line: startLine, Col: startCol, EndCol: col},
			})
			continue
		}
		if i+2 < n && (src[i:i+3] == "<<=" || src[i:i+3] == ">>=") {
			text := src[i : i+3]
			advance()
			advance()
			advance()
			toks = append(toks, Token{Kind: TokOpAssign, Text: text, Span: Span{Line: startLine, Col: startCol, EndCol: col}})
			continue
		}

		// Two-char operators
		if i+1 < n {
			two := src[i : i+2]
			var kind TokenKind
			matched := true
			switch two {
			case ":=":
				kind = TokColonAssign
			case "++":
				kind = TokPlusPlus
			case "--":
				kind = TokMinusMinus
			case "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=":
				kind = TokOpAssign
			case "->":
				kind = TokArrow
			case "=>":
				kind = TokFatArrow
			case "==":
				kind = TokEq
			case "!=":
				kind = TokNeq
			case "<=":
				kind = TokLe
			case ">=":
				kind = TokGe
			case "&&":
				kind = TokAnd
			case "||":
				kind = TokOr
			case "<<":
				kind = TokShl
			case ">>":
				kind = TokShr
			case "??":
				kind = TokQuestionQuestion
			default:
				matched = false
			}
			if matched {
				advance()
				advance()
				toks = append(toks, Token{
					Kind: kind,
					Text: two,
					Span: Span{Line: startLine, Col: startCol, EndCol: col},
				})
				continue
			}
		}

		// Single-char tokens
		advance()
		var kind TokenKind
		switch ch {
		case '@':
			kind = TokAt
		case '(':
			kind = TokLParen
		case ')':
			kind = TokRParen
		case '{':
			kind = TokLBrace
		case '}':
			kind = TokRBrace
		case '[':
			kind = TokLBracket
		case ']':
			kind = TokRBracket
		case ',':
			kind = TokComma
		case ':':
			kind = TokColon
		case '.':
			kind = TokDot
		case ';':
			kind = TokSemi
		case '+':
			kind = TokPlus
		case '-':
			kind = TokMinus
		case '*':
			kind = TokStar
		case '/':
			kind = TokSlash
		case '%':
			kind = TokPercent
		case '=':
			kind = TokAssign
		case '<':
			kind = TokLt
		case '>':
			kind = TokGt
		case '!':
			kind = TokBang
		case '&':
			kind = TokBitAnd
		case '|':
			kind = TokBitOr
		case '^':
			kind = TokBitXor
		case '?':
			kind = TokQuestion
		default:
			r, sz := utf8.DecodeRuneInString(src[i-1:])
			for k := 1; k < sz; k++ {
				advance()
			}
			bad(startLine, startCol, "unexpected character %q", r)
			continue
		}
		toks = append(toks, Token{
			Kind: kind,
			Text: string(ch),
			Span: Span{Line: startLine, Col: startCol, EndCol: col},
		})
	}

	toks = append(toks, Token{Kind: TokEOF, Span: Span{Line: line, Col: col, EndCol: col}})
	return toks
}
