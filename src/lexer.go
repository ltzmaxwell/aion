package main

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
	TokDot         // .
	TokSemi
	TokArrow    // ->
	TokFatArrow // =>
	TokPlus
	TokPlusPlus   // ++
	TokPlusAssign // +=
	TokMinus
	TokMinusMinus  // --
	TokMinusAssign // -=
	TokStar
	TokSlash
	TokPercent
	TokAssign  // =
	TokEq      // ==
	TokNeq     // !=
	TokLt      // <
	TokLe      // <=
	TokGt      // >
	TokGe      // >=
	TokAnd     // &&
	TokOr      // ||
	TokBang    // !
	TokBitAnd  // &
	TokBitOr   // |
	TokBitXor  // ^
	TokShl     // <<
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
}

func lex(src string) []Token {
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

		// String literal (supports \n, \r, \t, \", \\ escapes)
		if ch == '"' {
			advance()
			var sb []byte
			for i < n && src[i] != '"' && src[i] != '\n' {
				if src[i] == '\\' && i+1 < n && src[i+1] != '\n' {
					escLine, escCol := line, col
					advance()
					esc := advance()
					switch esc {
					case 'n':
						sb = append(sb, '\n')
					case 'r':
						sb = append(sb, '\r')
					case 't':
						sb = append(sb, '\t')
					case '"':
						sb = append(sb, '"')
					case '\\':
						sb = append(sb, '\\')
					default:
						bad(escLine, escCol, "unknown escape \\%c in string literal", esc)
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
			case "+=":
				kind = TokPlusAssign
			case "-=":
				kind = TokMinusAssign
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
