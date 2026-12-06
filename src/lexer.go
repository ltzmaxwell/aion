package main

import (
	"unicode"
)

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
	TokArrow      // ->
	TokFatArrow   // =>
	TokPlus
	TokPlusPlus   // ++
	TokPlusAssign // +=
	TokMinus
	TokMinusMinus  // --
	TokMinusAssign // -=
	TokStar
	TokSlash
	TokPercent
	TokAssign // =
	TokEq     // ==
	TokNeq    // !=
	TokLt     // <
	TokLe     // <=
	TokGt     // >
	TokGe     // >=
	TokAnd    // &&
	TokOr     // ||
	TokBang   // !
	TokBitAnd // &
	TokBitOr  // |
	TokBitXor // ^
	TokShl    // <<
	TokShr    // >>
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
		if unicode.IsLetter(rune(ch)) || ch == '_' {
			start := i
			for i < n && (unicode.IsLetter(rune(src[i])) || unicode.IsDigit(rune(src[i])) || src[i] == '_') {
				advance()
			}
			toks = append(toks, Token{
				Kind: TokIdent,
				Text: src[start:i],
				Span: Span{Line: startLine, Col: startCol, EndCol: col},
			})
			continue
		}

		// Integer or float literal (1, 1.0, 1e-6, 2.5e3)
		if unicode.IsDigit(rune(ch)) {
			start := i
			kind := TokInt
			for i < n && unicode.IsDigit(rune(src[i])) {
				advance()
			}
			if i+1 < n && src[i] == '.' && unicode.IsDigit(rune(src[i+1])) {
				kind = TokFloat
				advance()
				for i < n && unicode.IsDigit(rune(src[i])) {
					advance()
				}
			}
			if i < n && (src[i] == 'e' || src[i] == 'E') {
				j := i + 1
				if j < n && (src[j] == '-' || src[j] == '+') {
					j++
				}
				if j < n && unicode.IsDigit(rune(src[j])) {
					kind = TokFloat
					for i < j {
						advance()
					}
					for i < n && unicode.IsDigit(rune(src[i])) {
						advance()
					}
				}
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
				if src[i] == '\\' && i+1 < n {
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
						sb = append(sb, '\\', esc)
					}
					continue
				}
				sb = append(sb, advance())
			}
			text := string(sb)
			if i < n && src[i] == '"' {
				advance()
			}
			toks = append(toks, Token{
				Kind: TokString,
				Text: text,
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
		default:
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
