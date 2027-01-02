package syntax

import (
	"fmt"
	"hash/fnv"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const MaxParseDepth = 256

type Parser struct {
	file                   string
	toks                   []Token
	pos                    int
	imports                map[string]bool
	locals                 []string // the locals in scope; one may hide an imported package
	noStructLit            bool
	allowFuncTypeContracts bool
	depth                  int
	fnStart                int                  // the token that opens the body of the current function
	closures               []*FnLitExpr         // those of the current function so far
	inLoop                 int                  // loops and closures of the current function around this point
	litRet                 TypeRef              // what the closure around this point returns
	pending                []Stmt               // temporaries the current statement needs declared before it
	targetCalls            bool                 // the target of an assignment calls a function
	paren                  map[*BinaryExpr]bool // binary nodes wrapped in explicit parentheses
}

// bind puts a local name in scope; reset `locals` to its old length to end the scope.
func (p *Parser) bind(name string) { p.locals = append(p.locals, name) }

// parseClause parses the condition of a contract. In an `ensures`, `result` is the returned value,
// also in a file that imports a package of that name.
func (p *Parser) parseClause(kind string) (Expr, *Diagnostic) {
	if kind == "ensures" {
		defer p.endScope(len(p.locals))
		p.bind("result")
	}
	return p.parseCondExpr()
}

func (p *Parser) endScope(n int) { p.locals = p.locals[:n] }

// isPackage tells whether name means an imported package here.
func (p *Parser) isPackage(name string) bool {
	return p.imports[name] && !slices.Contains(p.locals, name)
}

func (p *Parser) enterDepth(sp Span) *Diagnostic {
	p.depth++
	if p.depth > MaxParseDepth {
		return &Diagnostic{
			ErrorCode: "E001_PARSE_ERROR",
			File:      p.file,
			Span:      sp,
			Message:   fmt.Sprintf("nesting depth exceeds maximum limit (%d)", MaxParseDepth),
		}
	}
	return nil
}

func ParseFile(path, src string) (*File, *Diagnostic) {
	p := &Parser{file: path, toks: Lex(src), imports: map[string]bool{}}
	f := &File{Path: path}
	for _, t := range p.toks {
		if t.Kind == TokBad {
			return nil, p.fail(t.Span, "E001_PARSE_ERROR", t.Text)
		}
	}

	if p.peek().Kind == TokIdent && p.peek().Text == "package" {
		p.next()
		pkgTok, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		f.Package = pkgTok.Text
	}
	for p.peek().Kind == TokIdent && p.peek().Text == "import" {
		kw := p.next()
		group := p.peek().Kind == TokLParen
		if group {
			p.next()
		}
		for !group || p.peek().Kind != TokRParen {
			pathTok, err := p.expectKind(TokString, "import path")
			if err != nil {
				return nil, err
			}
			impName := filepath.Base(pathTok.Text)
			p.imports[impName] = true
			if i := slices.IndexFunc(f.Imports, func(m Import) bool { return m.Path == pathTok.Text }); i >= 0 {
				return nil, p.fail(pathTok.Span, "E307_PKG_INVALID", fmt.Sprintf(
					"%q is already imported on line %d", pathTok.Text, f.Imports[i].PathSpan.Line))
			}
			f.Imports = append(f.Imports, Import{Path: pathTok.Text, Name: impName, Span: kw.Span, PathSpan: pathTok.Span})
			if !group {
				break
			}
			if next := p.peek(); next.Kind == TokString && next.Span.Line == p.prevLine() {
				return nil, p.fail(next.Span, "E001_PARSE_ERROR", "write each import path on its own line")
			}
		}
		if group {
			p.next()
		}
	}

	for p.peek().Kind != TokEOF {
		if p.peek().Kind == TokIdent && p.peek().Text == "const" {
			cds, err := p.parseConstDecls()
			if err != nil {
				return nil, err
			}
			for _, cd := range cds {
				cd.Pkg = f.Package
				cd.File = p.file
				f.Consts = append(f.Consts, cd)
			}
			continue
		}
		var derives []string
		var deriveSpan Span
		if p.peek().Kind == TokAt && p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "derive" {
			deriveSpan = p.next().Span // '@'
			p.next()                   // 'derive'
			if _, err := p.expectKind(TokLParen, "("); err != nil {
				return nil, err
			}
			for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
				dt, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				switch dt.Text {
				case "Json", "Debug":
					derives = append(derives, dt.Text)
				default:
					return nil, p.fail(dt.Span, "E001_PARSE_ERROR", fmt.Sprintf("unknown @derive target %q (supported: Json, Debug)", dt.Text))
				}
				if err := p.listSep(TokRParen); err != nil {
					return nil, err
				}
			}
			if _, err := p.expectKind(TokRParen, ")"); err != nil {
				return nil, err
			}
			if len(derives) == 0 {
				return nil, p.fail(deriveSpan, "E001_PARSE_ERROR", "@derive(...) requires at least one target (Json, Debug)")
			}
		}
		if p.peek().Kind == TokIdent && p.peek().Text == "enum" {
			ed, err := p.parseEnum()
			if err != nil {
				return nil, err
			}
			ed.Derives = derives
			ed.DeriveSpan = deriveSpan
			ed.Pkg = f.Package
			ed.File = p.file
			f.Enums = append(f.Enums, ed)
			continue
		}
		if p.peek().Kind == TokIdent && p.peek().Text == "type" {
			kindKw := p.peekTypeDeclKind()
			if kindKw == "enum" {
				p.next() // type
				ed, err := p.parseEnumAfterType()
				if err != nil {
					return nil, err
				}
				ed.Derives = derives
				ed.DeriveSpan = deriveSpan
				ed.Pkg = f.Package
				ed.File = p.file
				f.Enums = append(f.Enums, ed)
				continue
			}
			if kindKw == "interface" {
				if len(derives) > 0 {
					return nil, p.fail(deriveSpan, "E001_PARSE_ERROR", "@derive(...) is only supported on struct and enum declarations, not interfaces")
				}
				id, err := p.parseInterface()
				if err != nil {
					return nil, err
				}
				id.Pkg = f.Package
				id.File = p.file
				f.Interfaces = append(f.Interfaces, id)
				continue
			}
			sd, err := p.parseStruct()
			if err != nil {
				return nil, err
			}
			sd.Derives = derives
			sd.DeriveSpan = deriveSpan
			sd.Pkg = f.Package
			sd.File = p.file
			f.Structs = append(f.Structs, sd)
			continue
		}
		if len(derives) > 0 {
			return nil, p.fail(deriveSpan, "E001_PARSE_ERROR", "@derive(...) must appear directly before a struct or enum declaration")
		}
		fn, err := p.parseFn()
		if err != nil {
			return nil, err
		}
		fn.Pkg = f.Package
		fn.File = p.file
		f.Funcs = append(f.Funcs, fn)
	}
	return f, nil
}

func (p *Parser) peek() Token {
	if p.pos >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[p.pos]
}

func (p *Parser) peekAt(off int) Token {
	idx := p.pos + off
	if idx >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[idx]
}

func (p *Parser) next() Token {
	t := p.peek()
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}

func (p *Parser) fail(sp Span, code, msg string) *Diagnostic {
	return &Diagnostic{ErrorCode: code, File: p.file, Span: sp, Message: msg}
}

func (p *Parser) expectKind(k TokenKind, want string) (Token, *Diagnostic) {
	t := p.peek()
	if t.Kind != k {
		return t, p.fail(t.Span, "E001_PARSE_ERROR", fmt.Sprintf("expected %s, got %q", want, t.Text))
	}
	return p.next(), nil
}

// prevLine is the line of the token just consumed.
func (p *Parser) prevLine() int {
	if p.pos == 0 {
		return 0
	}
	return max(p.toks[p.pos-1].Span.Line, p.toks[p.pos-1].EndLine)
}

// listSep consumes the comma between two list items; only the last item may go without one.
func (p *Parser) listSep(closing TokenKind) *Diagnostic {
	if p.peek().Kind == TokComma {
		p.next()
		return nil
	}
	if p.peek().Kind == closing {
		return nil
	}
	want := "')'"
	if closing == TokRBracket {
		want = "']'"
	}
	return p.fail(p.peek().Span, "E001_PARSE_ERROR", fmt.Sprintf("expected ',' or %s, got %q", want, p.peek().Text))
}

func (p *Parser) expectIdent() (Token, *Diagnostic) {
	return p.expectKind(TokIdent, "identifier")
}

func (p *Parser) expectKeyword(kw string) (Token, *Diagnostic) {
	t := p.peek()
	if t.Kind != TokIdent || t.Text != kw {
		return t, p.fail(t.Span, "E001_PARSE_ERROR", fmt.Sprintf("expected keyword %q, got %q", kw, t.Text))
	}
	return p.next(), nil
}

func isContractKeywordStart(t Token) bool {
	return t.Kind == TokIdent && (t.Text == "requires" || t.Text == "ensures" || t.Text == "preserves" || t.Text == "decreases" || t.Text == "nopanic" || t.Text == "may_abort")
}

func isReturnStopKeyword(s string) bool {
	switch s {
	case "requires", "ensures", "preserves", "decreases", "nopanic", "may_abort", "func", "fn", "pure", "extern", "export", "type", "enum", "ghost", "lemma":
		return true
	}
	return false
}

func (p *Parser) parseConstSpec(iotaVal int64, lastType *TypeRef, lastInit Expr) (*ConstDecl, *TypeRef, Expr, *Diagnostic) {
	nm, err := p.expectIdent()
	if err != nil {
		return nil, nil, nil, err
	}
	nameLine := nm.Span.Line
	var ty *TypeRef
	var initExpr Expr
	if p.peek().Kind == TokAssign {
		p.next()
		initExpr, err = p.parseExpr()
		if err != nil {
			return nil, nil, nil, err
		}
		lastType = nil
		lastInit = initExpr
	} else if p.peek().Span.Line == nameLine && p.peek().Kind != TokRParen && p.peek().Kind != TokSemi && p.peek().Kind != TokEOF {
		tr, terr := p.parseType()
		if terr != nil {
			return nil, nil, nil, terr
		}
		ty = &tr
		if p.peek().Kind == TokAssign {
			p.next()
			initExpr, err = p.parseExpr()
			if err != nil {
				return nil, nil, nil, err
			}
			lastType = ty
			lastInit = initExpr
		} else {
			if lastInit == nil {
				return nil, nil, nil, p.fail(nm.Span, "E001_PARSE_ERROR", fmt.Sprintf("missing value in const declaration %q", nm.Text))
			}
			initExpr = lastInit
		}
	} else {
		if lastInit == nil {
			return nil, nil, nil, p.fail(nm.Span, "E001_PARSE_ERROR", fmt.Sprintf("missing value in const declaration %q", nm.Text))
		}
		ty = lastType
		initExpr = lastInit
	}
	if p.peek().Kind == TokSemi {
		p.next()
	}
	return &ConstDecl{Name: nm.Text, Type: ty, Init: initExpr, Iota: iotaVal, Span: nm.Span}, lastType, lastInit, nil
}

func (p *Parser) parseConstDecls() ([]*ConstDecl, *Diagnostic) {
	p.next() // 'const'
	var out []*ConstDecl
	if p.peek().Kind == TokLParen {
		p.next() // '('
		var iotaVal int64
		var lastType *TypeRef
		var lastInit Expr
		for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
			if p.peek().Kind == TokSemi {
				p.next()
				continue
			}
			cd, lt, li, err := p.parseConstSpec(iotaVal, lastType, lastInit)
			if err != nil {
				return nil, err
			}
			lastType = lt
			lastInit = li
			out = append(out, cd)
			iotaVal++
		}
		if _, err := p.expectKind(TokRParen, ")"); err != nil {
			return nil, err
		}
		return out, nil
	}
	cd, _, _, err := p.parseConstSpec(0, nil, nil)
	if err != nil {
		return nil, err
	}
	return []*ConstDecl{cd}, nil
}

func (p *Parser) peekTypeDeclKind() string {
	// Handles `type Name struct`, `type Name[T, U] struct`, `type Name[T] enum`, etc.
	off := 2
	if p.peekAt(off).Kind == TokLBracket {
		depth := 0
		for p.peekAt(off).Kind != TokEOF {
			if p.peekAt(off).Kind == TokLBracket {
				depth++
			} else if p.peekAt(off).Kind == TokRBracket {
				depth--
				if depth == 0 {
					off++
					break
				}
			}
			off++
		}
	}
	if p.peekAt(off).Kind == TokIdent {
		return p.peekAt(off).Text
	}
	return ""
}

func (p *Parser) parseTypeBoundRef() (TypeRef, *Diagnostic) {
	id, err := p.expectIdent()
	if err != nil {
		return TypeRef{}, err
	}
	name := id.Text
	sp := id.Span
	var msp Span
	if p.peek().Kind == TokDot {
		p.next()
		sub, err := p.expectIdent()
		if err != nil {
			return TypeRef{}, err
		}
		name += "." + sub.Text
		msp = sub.Span
	}
	return TypeRef{Name: name, Span: sp, MemberSpan: msp}, nil
}

func (p *Parser) parseTypeParams() ([]string, []TypeParamBound, *Diagnostic) {
	if _, err := p.expectKind(TokLBracket, "["); err != nil {
		return nil, nil, err
	}
	var params []string
	var bounds []TypeParamBound
	for p.peek().Kind != TokRBracket && p.peek().Kind != TokEOF {
		if p.peek().Kind == TokIdent && p.peek().Text == "const" {
			p.next()
			tp, err := p.expectIdent()
			if err != nil {
				return nil, nil, err
			}
			params = append(params, tp.Text)
			if p.peek().Kind == TokIdent && isIntType(p.peek().Text) {
				p.next()
			}
		} else {
			tp, err := p.expectIdent()
			if err != nil {
				return nil, nil, err
			}
			params = append(params, tp.Text)
			if p.peek().Kind == TokColon {
				p.next()
				var bs []TypeRef
				b, err := p.parseTypeBoundRef()
				if err != nil {
					return nil, nil, err
				}
				bs = append(bs, b)
				for p.peek().Kind == TokPlus {
					p.next()
					b2, err := p.parseTypeBoundRef()
					if err != nil {
						return nil, nil, err
					}
					bs = append(bs, b2)
				}
				bounds = append(bounds, TypeParamBound{Param: tp.Text, Bounds: bs})
			} else if p.peek().Kind == TokIdent && (p.peek().Text == "any" || p.peek().Text == "comparable") {
				// Allow optional Go-style constraint `T any` or `T comparable`
				bt := p.next()
				if bt.Text == "comparable" {
					bounds = append(bounds, TypeParamBound{Param: tp.Text, Bounds: []TypeRef{{Name: "comparable", Span: bt.Span}}})
				}
			}
		}
		if err := p.listSep(TokRBracket); err != nil {
			return nil, nil, err
		}
	}
	if _, err := p.expectKind(TokRBracket, "]"); err != nil {
		return nil, nil, err
	}
	return params, bounds, nil
}

func (p *Parser) parseEnum() (*EnumDecl, *Diagnostic) {
	kw, err := p.expectKeyword("enum")
	if err != nil {
		return nil, err
	}
	nameTok, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	var tparams []string
	var tbounds []TypeParamBound
	if p.peek().Kind == TokLBracket {
		tparams, tbounds, err = p.parseTypeParams()
		if err != nil {
			return nil, err
		}
	}
	return p.parseEnumBody(nameTok.Text, tparams, tbounds, kw.Span, nameTok.Span)
}

func (p *Parser) parseEnumAfterType() (*EnumDecl, *Diagnostic) {
	nameTok, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	var tparams []string
	var tbounds []TypeParamBound
	if p.peek().Kind == TokLBracket {
		tparams, tbounds, err = p.parseTypeParams()
		if err != nil {
			return nil, err
		}
	}
	if _, err := p.expectKeyword("enum"); err != nil {
		return nil, err
	}
	return p.parseEnumBody(nameTok.Text, tparams, tbounds, nameTok.Span, nameTok.Span)
}

func (p *Parser) parseEnumBody(name string, tparams []string, tbounds []TypeParamBound, sp, nameSpan Span) (*EnumDecl, *Diagnostic) {
	if _, err := p.expectKind(TokLBrace, "{"); err != nil {
		return nil, err
	}
	ed := &EnumDecl{Name: name, TypeParams: tparams, TypeParamBounds: tbounds, Span: sp, NameSpan: nameSpan}
	for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
		vTok, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		v := EnumVariant{Name: vTok.Text, Span: vTok.Span}
		if p.peek().Kind == TokLParen {
			p.next()
			ty, err := p.parseType()
			if err != nil {
				return nil, err
			}
			if _, err := p.expectKind(TokRParen, ")"); err != nil {
				return nil, err
			}
			v.HasType = true
			v.Type = ty
		}
		ed.Variants = append(ed.Variants, v)
		if p.peek().Kind == TokComma || p.peek().Kind == TokSemi {
			p.next()
		}
	}
	rb, err := p.expectKind(TokRBrace, "}")
	if err != nil {
		return nil, err
	}
	ed.EndSpan = rb.Span
	return ed, nil
}

func (p *Parser) parseStruct() (*StructDecl, *Diagnostic) {
	kw, err := p.expectKeyword("type")
	if err != nil {
		return nil, err
	}
	nameTok, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	var tparams []string
	var tbounds []TypeParamBound
	if p.peek().Kind == TokLBracket {
		tparams, tbounds, err = p.parseTypeParams()
		if err != nil {
			return nil, err
		}
	}
	if _, err := p.expectKeyword("struct"); err != nil {
		return nil, err
	}
	if _, err := p.expectKind(TokLBrace, "{"); err != nil {
		return nil, err
	}
	sd := &StructDecl{Name: nameTok.Text, TypeParams: tparams, TypeParamBounds: tbounds, Span: kw.Span, NameSpan: nameTok.Span}
	for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
		fSecret := false
		if p.peek().Kind == TokAt && p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "secret" {
			p.next()
			p.next()
			fSecret = true
		}
		fName, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		if p.peek().Kind == TokColon {
			p.next()
		}
		fTy, err := p.parseType()
		if err != nil {
			return nil, err
		}
		sd.Fields = append(sd.Fields, StructField{Name: fName.Text, Type: fTy, Secret: fSecret, Span: fName.Span})
		if p.peek().Kind == TokComma || p.peek().Kind == TokSemi {
			p.next()
		}
	}
	rb, err := p.expectKind(TokRBrace, "}")
	if err != nil {
		return nil, err
	}
	sd.EndSpan = rb.Span
	// Optional struct-level type invariants: `invariant (c) c.count >= 0`
	for p.peek().Kind == TokIdent && p.peek().Text == "invariant" {
		it := p.next()
		if _, err := p.expectKind(TokLParen, "("); err != nil {
			return nil, err
		}
		bTok, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		if _, err := p.expectKind(TokRParen, ")"); err != nil {
			return nil, err
		}
		scope := len(p.locals)
		p.bind(bTok.Text)
		ie, err := p.parseCondExpr()
		p.endScope(scope)
		if err != nil {
			return nil, err
		}
		sd.Invariants = append(sd.Invariants, StructInvariant{
			Binder: bTok.Text,
			Expr:   ie,
			Span:   it.Span,
		})
	}
	return sd, nil
}

func (p *Parser) parseInterface() (*InterfaceDecl, *Diagnostic) {
	kw, err := p.expectKeyword("type")
	if err != nil {
		return nil, err
	}
	nameTok, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	if _, err := p.expectKeyword("interface"); err != nil {
		return nil, err
	}
	if _, err := p.expectKind(TokLBrace, "{"); err != nil {
		return nil, err
	}
	id := &InterfaceDecl{Name: nameTok.Text, Span: kw.Span, NameSpan: nameTok.Span}
	for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
		if p.peek().Kind == TokIdent && p.peek().Text == "Send" && p.peekAt(1).Kind != TokLParen {
			tok := p.next()
			if id.IsSend {
				return nil, &Diagnostic{
					ErrorCode: "E001_PARSE_ERROR",
					File:      p.file,
					Span:      tok.Span,
					Message:   fmt.Sprintf("duplicate `Send` marker in interface %q", id.Name),
				}
			}
			if p.peek().Kind == TokSemi {
				p.next()
			}
			id.IsSend = true
			continue
		}
		mPure := false
		if p.peek().Kind == TokAt && p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "pure" {
			return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", "`@pure` was removed: use `pure` instead (e.g., `pure Method(...)`)")
		} else if p.peek().Kind == TokIdent && p.peek().Text == "pure" && p.peekAt(1).Kind == TokIdent {
			p.next()
			mPure = true
		}
		mName, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		if _, err := p.expectKind(TokLParen, "("); err != nil {
			return nil, err
		}
		var params []Param
		for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
			psp := p.peek().Span
			pm := ModeValue
			if p.peek().Kind == TokIdent {
				switch p.peek().Text {
				case "mut":
					pm = ModeMut
					p.next()
				case "move":
					pm = ModeSink
					p.next()
				case "borrow":
					return nil, p.fail(psp, "E001_PARSE_ERROR", "`borrow` pass mode was removed: read-only borrow is the default, so omit `borrow`")
				case "sink":
					return nil, p.fail(psp, "E001_PARSE_ERROR", "`sink` pass mode was removed: use `move` instead")
				}
			}
			// Either `name Type` or unnamed `Type`
			var pname string
			var pNameSpan Span
			var pty TypeRef
			isGenericTypeStart := p.peekAt(1).Kind == TokLBracket && p.peekAt(2).Kind != TokRBracket
			if p.peek().Kind == TokIdent && p.peek().Text != "func" && p.peek().Text != "scoped" &&
				p.peekAt(1).Kind != TokComma && p.peekAt(1).Kind != TokRParen && p.peekAt(1).Kind != TokDot && !isGenericTypeStart {
				nm := p.next()
				pname = nm.Text
				pNameSpan = nm.Span
				if p.peek().Kind == TokColon {
					p.next()
				}
				pty, err = p.parseType()
				if err != nil {
					return nil, err
				}
			} else {
				pname = fmt.Sprintf("p%d", len(params))
				pty, err = p.parseType()
				if err != nil {
					return nil, err
				}
			}
			params = append(params, Param{Mode: pm, Name: pname, Type: pty, Span: psp, NameSpan: pNameSpan})
			if err := p.listSep(TokRParen); err != nil {
				return nil, err
			}
		}
		if _, err := p.expectKind(TokRParen, ")"); err != nil {
			return nil, err
		}
		m := IfaceMethod{Name: mName.Text, Pure: mPure, Params: params, Span: mName.Span}
		scope := len(p.locals)
		for _, pm := range params {
			p.bind(pm.Name)
		}
		// Optional return type(s) on same line before next method or '}'
		if p.peek().Kind == TokArrow {
			return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", "`->` return arrow was removed: write the return type directly without `->`")
		}
		if p.peek().Kind == TokLParen {
			p.next()
			for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
				rt, err := p.parseType()
				if err != nil {
					return nil, err
				}
				m.RetTypes = append(m.RetTypes, rt)
				if err := p.listSep(TokRParen); err != nil {
					return nil, err
				}
			}
			if _, err := p.expectKind(TokRParen, ")"); err != nil {
				return nil, err
			}
			if len(m.RetTypes) == 1 {
				m.RetType = m.RetTypes[0]
				m.RetTypes = nil
			}
		} else if p.peek().Kind != TokRBrace && p.peek().Kind != TokSemi && p.peek().Span.Line == mName.Span.Line && !isContractKeywordStart(p.peek()) {
			rt, err := p.parseType()
			if err != nil {
				return nil, err
			}
			m.RetType = rt
		}
		for p.peek().Kind == TokIdent && (p.peek().Text == "requires" || p.peek().Text == "ensures" || p.peek().Text == "preserves" || p.peek().Text == "nopanic") {
			ckw := p.next()
			if ckw.Text == "nopanic" {
				m.NoPanic = true
				continue
			}
			cexpr, err := p.parseClause(ckw.Text)
			if err != nil {
				return nil, err
			}
			m.Contracts = append(m.Contracts, Contract{Kind: ckw.Text, Expr: cexpr, Span: ckw.Span})
		}
		p.endScope(scope)
		id.Methods = append(id.Methods, m)
		if p.peek().Kind == TokSemi {
			p.next()
		}
	}
	rb, err := p.expectKind(TokRBrace, "}")
	if err != nil {
		return nil, err
	}
	id.EndSpan = rb.Span
	return id, nil
}

// parseResult reads one result type of fn, with an optional `@secret` before it.
func (p *Parser) parseResult(fn *FnDecl) *Diagnostic {
	secret := p.peek().Kind == TokAt && p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "secret"
	if secret {
		p.next()
		p.next()
	}
	rt, err := p.parseType()
	if err != nil {
		return err
	}
	fn.RetTypes, fn.RetSecret = append(fn.RetTypes, rt), append(fn.RetSecret, secret)
	return nil
}

func (p *Parser) parseFn() (*FnDecl, *Diagnostic) {
	fn := &FnDecl{Span: p.peek().Span}
	if p.peek().Kind == TokIdent && p.peek().Text == "ghost" {
		fn.Ghost = true
		p.next()
	}
	if p.peek().Kind == TokAt {
		atSpan := p.peek().Span
		p.next()
		attr, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		if attr.Text == "pure" {
			return nil, p.fail(atSpan, "E001_PARSE_ERROR", "`@pure` was removed: use `pure func` instead")
		}
		fn.Attr = attr.Text
	} else if p.peek().Kind == TokIdent && p.peek().Text == "pure" {
		fn.Attr = p.next().Text
	}
	if p.peek().Kind == TokIdent && p.peek().Text == "ghost" {
		fn.Ghost = true
		p.next()
	}
	if p.peek().Kind == TokIdent && p.peek().Text == "extern" {
		p.next()
		abiTok, err := p.expectKind(TokString, "ABI string")
		if err != nil {
			return nil, err
		}
		fn.ExternABI = abiTok.Text
	}
	if p.peek().Kind == TokIdent && p.peek().Text == "export" {
		p.next()
		abiTok, err := p.expectKind(TokString, "ABI string")
		if err != nil {
			return nil, err
		}
		fn.ExportABI = abiTok.Text
		if p.peek().Kind == TokIdent && p.peek().Text == "may_abort" {
			p.next()
			fn.ExportMayAbort = true
		}
	}
	if p.peek().Kind == TokIdent && p.peek().Text == "lemma" {
		fn.IsLemma = true
		fn.Ghost = true
		p.next()
	} else if p.peek().Kind == TokIdent && p.peek().Text == "func" {
		p.next()
	} else if p.peek().Kind == TokIdent && p.peek().Text == "fn" {
		return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", "`fn` was removed: use `func` instead")
	} else {
		return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", fmt.Sprintf("expected \"func\" or \"lemma\", got %q", p.peek().Text))
	}
	// Optional Go/Gno-style method receiver: func (v mut Vault) name(...) or func (mut v Vault) name(...) or func (v Vault) name(...)
	if p.peek().Kind == TokLParen {
		p.next()
		rsp := p.peek().Span
		rmode := ModeValue
		if p.peek().Kind == TokIdent && p.peek().Text == "mut" {
			rmode = ModeMut
			p.next()
		}
		rname, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		if p.peek().Kind == TokIdent && p.peek().Text == "mut" {
			rmode = ModeMut
			p.next()
		}
		if p.peek().Kind == TokColon {
			p.next()
		}
		rty, err := p.parseType()
		if err != nil {
			return nil, err
		}
		if _, err := p.expectKind(TokRParen, ")"); err != nil {
			return nil, err
		}
		recv := Param{Mode: rmode, Name: rname.Text, Type: rty, Span: rsp, NameSpan: rname.Span}
		fn.Recv = &recv
		fn.Params = append(fn.Params, recv)
	}
	nameTok, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	fn.NameSpan = nameTok.Span
	if fn.Recv != nil {
		fn.Name = MethodName(fn.Recv.Type, nameTok.Text)
		if fn.Recv.Type.Name == "Ref" {
			if len(fn.Recv.Type.Inner) == 1 {
				for _, ta := range fn.Recv.Type.Inner[0].TypeArgs {
					fn.TypeParams = append(fn.TypeParams, ta.Name)
				}
			}
		} else {
			for _, ta := range fn.Recv.Type.TypeArgs {
				fn.TypeParams = append(fn.TypeParams, ta.Name)
			}
		}
	} else {
		fn.Name = nameTok.Text
	}
	if p.peek().Kind == TokLBracket {
		tparams, tbounds, err := p.parseTypeParams()
		if err != nil {
			return nil, err
		}
		fn.TypeParams = append(fn.TypeParams, tparams...)
		fn.TypeParamBounds = append(fn.TypeParamBounds, tbounds...)
	}

	if _, err := p.expectKind(TokLParen, "("); err != nil {
		return nil, err
	}
	for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
		pm := ModeValue
		isGhostParam := false
		isSecretParam := false
		sp := p.peek().Span
		if p.peek().Kind == TokAt && p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "secret" {
			isSecretParam = true
			p.next()
			p.next()
		}
		if p.peek().Kind == TokIdent && p.peek().Text == "ghost" {
			isGhostParam = true
			p.next()
		}
		if p.peek().Kind == TokIdent {
			switch p.peek().Text {
			case "borrow":
				return nil, p.fail(sp, "E001_PARSE_ERROR", "`borrow` pass mode was removed: read-only borrow is the default, so omit `borrow`")
			case "mut":
				pm = ModeMut
				p.next()
			case "sink":
				return nil, p.fail(sp, "E001_PARSE_ERROR", "`sink` pass mode was removed: use `move` instead")
			case "move":
				pm = ModeSink
				p.next()
			}
		}
		if p.peek().Kind == TokAt && p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "secret" {
			isSecretParam = true
			p.next()
			p.next()
		}
		pname, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		names := []Token{pname}
		if p.peek().Kind == TokColon {
			p.next()
		} else {
			for p.peek().Kind == TokComma {
				p.next()
				nextName, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				names = append(names, nextName)
			}
		}
		prevAllowFnC := p.allowFuncTypeContracts
		p.allowFuncTypeContracts = true
		ty, err := p.parseType()
		p.allowFuncTypeContracts = prevAllowFnC
		if err != nil {
			return nil, err
		}
		for i, nm := range names {
			psp := nm.Span
			if i == 0 {
				psp = sp
			}
			fn.Params = append(fn.Params, Param{Mode: pm, Ghost: isGhostParam, Secret: isSecretParam, Name: nm.Text, Type: ty, Span: psp, NameSpan: nm.Span})
		}
		if err := p.listSep(TokRParen); err != nil {
			return nil, err
		}
	}
	rpTok, err := p.expectKind(TokRParen, ")")
	if err != nil {
		return nil, err
	}
	defer p.endScope(len(p.locals))
	if fn.Recv != nil {
		p.bind(fn.Recv.Name)
	}
	for _, pm := range fn.Params {
		p.bind(pm.Name)
	}

	if p.peek().Kind == TokArrow {
		return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", "`->` return arrow was removed: write the return type directly without `->`")
	}
	if p.peek().Kind == TokLParen {
		p.next()
		for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
			if err := p.parseResult(fn); err != nil {
				return nil, err
			}
			if err := p.listSep(TokRParen); err != nil {
				return nil, err
			}
		}
		if _, err := p.expectKind(TokRParen, ")"); err != nil {
			return nil, err
		}
	} else if p.peek().Kind == TokAt || p.peek().Kind == TokLBracket ||
		(p.peek().Kind == TokIdent && (!isReturnStopKeyword(p.peek().Text) ||
			(p.peek().Text == "func" && p.peekAt(1).Kind == TokLParen) ||
			(p.peek().Text == "scoped" && p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "func"))) {
		if err := p.parseResult(fn); err != nil {
			return nil, err
		}
	}
	if len(fn.RetTypes) == 1 {
		fn.RetType = fn.RetTypes[0]
		fn.RetTypes = nil
	}
	if !slices.Contains(fn.RetSecret, true) {
		fn.RetSecret = nil
	}

	// Optional inline contracts: requires / ensures / preserves / decreases / nopanic [if C] / may_abort
	for p.peek().Kind == TokIdent && (p.peek().Text == "requires" || p.peek().Text == "ensures" || p.peek().Text == "preserves" || p.peek().Text == "decreases" || p.peek().Text == "nopanic" || p.peek().Text == "may_abort") {
		kw := p.next()
		if kw.Text == "may_abort" {
			if fn.ExportABI == "" {
				return nil, p.fail(kw.Span, "E001_PARSE_ERROR", "`may_abort` is only valid on an `export \"C\"` function")
			}
			fn.ExportMayAbort = true
			continue
		}
		if kw.Text == "nopanic" {
			if p.peek().Kind == TokIdent && p.peek().Text == "if" {
				p.next()
				condExpr, err := p.parseCondExpr()
				if err != nil {
					return nil, err
				}
				fn.Contracts = append(fn.Contracts, Contract{Kind: "nopanic_if", Expr: condExpr, Span: kw.Span})
			} else {
				fn.Contracts = append(fn.Contracts, Contract{Kind: "nopanic", Span: kw.Span})
			}
			continue
		}
		expr, err := p.parseClause(kw.Text)
		if err != nil {
			return nil, err
		}
		fn.Contracts = append(fn.Contracts, Contract{Kind: kw.Text, Expr: expr, Span: kw.Span})
	}

	if fn.ExportABI != "" {
		why := ""
		switch {
		case fn.ExportABI != "C":
			why = fmt.Sprintf("export %q is unknown: only export \"C\" exists", fn.ExportABI)
		case fn.ExternABI != "":
			why = "a function cannot be both extern and export"
		case fn.Ghost || fn.IsLemma:
			why = "an export \"C\" function cannot be ghost or a lemma"
		case fn.Recv != nil:
			why = "an export \"C\" function cannot be a method: C has none"
		case len(fn.TypeParams) > 0:
			why = "an export \"C\" function cannot have type parameters: C has none"
		}
		if why != "" {
			return nil, p.fail(fn.NameSpan, "E001_PARSE_ERROR", why)
		}
	}

	if fn.ExternABI != "" {
		why := ""
		switch {
		case fn.ExternABI != "C":
			why = fmt.Sprintf("extern %q is unknown: only extern \"C\" exists", fn.ExternABI)
		case fn.Recv != nil:
			why = "an extern \"C\" function cannot be a method: C has none"
		case len(fn.TypeParams) > 0:
			why = "an extern \"C\" function cannot have type parameters: C has none"
		}
		if why != "" {
			return nil, p.fail(fn.NameSpan, "E001_PARSE_ERROR", why)
		}
		fn.EndSpan = rpTok.Span
		return fn, nil
	}

	p.fnStart, p.closures, p.inLoop = p.pos, nil, 0
	body, err := p.parseBlock()
	if err != nil {
		return nil, err
	}
	fn.Body = body
	if p.pos > 0 {
		fn.EndSpan = p.toks[p.pos-1].Span
	}
	return fn, nil
}

// methodName is what the method m of a receiver type is called.
func MethodName(recv TypeRef, m string) string {
	if recv.Name == "Ref" {
		copyTexts.Store("Ref_"+recv.DType, "Ref["+recv.DType+"]")
		return "Ref_" + recv.DType + "." + m
	}
	return recv.Name + "." + m
}

// MakeCallee is the function that `make(t, …)` calls.
func MakeCallee(t TypeRef) string {
	switch {
	case t.Name == "Map" && (t.DType == "str:i64" || t.DType == "str:str"):
		return "make_map_" + strings.ReplaceAll(t.DType, ":", "_")
	case t.Name == "Map":
		return "make_map:" + t.DType
	case t.Name == "Chan":
		return "make_chan:" + t.DType
	case t.Name == "Mutex":
		return "make_mutex:" + t.DType
	}
	return "make_slice_" + t.DType
}

// needPackage refuses the type `pkg.name` when pkg does not mean an imported package here.
func (p *Parser) needPackage(pkg Token, name string) *Diagnostic {
	if p.isPackage(pkg.Text) {
		return nil
	}
	if p.imports[pkg.Text] {
		d := p.fail(pkg.Span, "E200_TYPE_ERROR", fmt.Sprintf("%q is a variable here, so `%s.%s` is not a type", pkg.Text, pkg.Text, name))
		d.SuggestedEdit = "give the variable another name"
		return d
	}
	d := p.fail(pkg.Span, "E200_TYPE_ERROR", fmt.Sprintf("package %q is not imported in this file", pkg.Text))
	d.SuggestedEdit = "add an import of the package that has the type " + name
	return d
}

func (p *Parser) parseType() (TypeRef, *Diagnostic) {
	if err := p.enterDepth(p.peek().Span); err != nil {
		return TypeRef{}, err
	}
	defer func() { p.depth-- }()
	if p.peek().Kind == TokLBracket {
		lb := p.next()
		if p.peek().Kind == TokRBracket {
			p.next()
			elem, err := p.parseType()
			if err != nil {
				return TypeRef{}, err
			}
			dt := containerElemKey(elem)
			elemCopy := elem
			return TypeRef{Name: "Slice", DType: dt, Inner: []*TypeRef{&elemCopy}, Span: lb.Span}, nil
		}
		var arrLen int64
		var arrLenName string
		switch p.peek().Kind {
		case TokInt:
			nt := p.next()
			val, perr := strconv.ParseInt(strings.ReplaceAll(nt.Text, "_", ""), 0, 64)
			if perr != nil || val < 0 {
				return TypeRef{}, p.fail(nt.Span, "E200_TYPE_ERROR", fmt.Sprintf("invalid fixed array length %q: must be a non-negative integer constant", nt.Text))
			}
			arrLen = val
		case TokIdent:
			arrLenName = p.next().Text
		default:
			return TypeRef{}, p.fail(p.peek().Span, "E001_PARSE_ERROR", fmt.Sprintf("expected ']' or non-negative array length constant, got %q", p.peek().Text))
		}
		if _, err := p.expectKind(TokRBracket, "]"); err != nil {
			return TypeRef{}, err
		}
		elem, err := p.parseType()
		if err != nil {
			return TypeRef{}, err
		}
		elemCopy := elem
		arrTy := TypeRef{
			Name:         "Array",
			ArrayLen:     arrLen,
			ArrayLenName: arrLenName,
			Inner:        []*TypeRef{&elemCopy},
			Span:         lb.Span,
		}
		arrTy.DType = innerKey(arrTy)
		return arrTy, nil
	}
	t, err := p.expectIdent()
	if err != nil {
		return TypeRef{}, err
	}
	// Function type: `func(T1, T2) R` or PR #6580-style `scoped func(T1, T2) R`
	if (t.Text == "scoped" && p.peek().Kind == TokIdent && p.peek().Text == "func") || (t.Text == "func" && p.peek().Kind == TokLParen) {
		scoped := false
		if t.Text == "scoped" {
			scoped = true
			p.next() // consume `func`
		}
		if _, err := p.expectKind(TokLParen, "("); err != nil {
			return TypeRef{}, err
		}
		var fnParams []TypeRef
		var fnParamNames []string
		for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
			// Support both named `func(x i64)` and unnamed `func(i64)` parameter forms.
			isGenericStart := p.peekAt(1).Kind == TokLBracket && p.peekAt(2).Kind != TokRBracket
			pName := fmt.Sprintf("arg%d", len(fnParams))
			if p.peek().Kind == TokIdent && p.peek().Text != "scoped" && p.peek().Text != "func" &&
				p.peekAt(1).Kind != TokComma && p.peekAt(1).Kind != TokRParen && p.peekAt(1).Kind != TokDot && !isGenericStart {
				pName = p.next().Text
				if p.peek().Kind == TokColon {
					p.next()
				}
			}
			prevAllow := p.allowFuncTypeContracts
			p.allowFuncTypeContracts = false
			pt, err := p.parseType()
			p.allowFuncTypeContracts = prevAllow
			if err != nil {
				return TypeRef{}, err
			}
			fnParams = append(fnParams, pt)
			fnParamNames = append(fnParamNames, pName)
			if err := p.listSep(TokRParen); err != nil {
				return TypeRef{}, err
			}
		}
		if _, err := p.expectKind(TokRParen, ")"); err != nil {
			return TypeRef{}, err
		}
		var fnRet *TypeRef
		if p.peek().Kind == TokArrow {
			return TypeRef{}, p.fail(p.peek().Span, "E001_PARSE_ERROR", "`->` return arrow was removed: write the return type directly without `->`")
		} else if p.peek().Span.Line == p.prevLine() && p.peek().Kind == TokLParen {
			prevAllow := p.allowFuncTypeContracts
			p.allowFuncTypeContracts = false
			rt, err := p.parseResultTypes()
			p.allowFuncTypeContracts = prevAllow
			if err != nil {
				return TypeRef{}, err
			}
			if !isVoid(rt) {
				fnRet = &rt
			}
		} else if p.peek().Span.Line == p.prevLine() && (p.peek().Kind == TokLBracket ||
			(p.peek().Kind == TokIdent && p.peek().Text == "func" && p.peekAt(1).Kind == TokLParen) ||
			(p.peek().Kind == TokIdent && !isReturnStopKeyword(p.peek().Text) && p.peek().Text != "requires" && p.peek().Text != "ensures")) {
			prevAllow := p.allowFuncTypeContracts
			p.allowFuncTypeContracts = false
			rt, err := p.parseType()
			p.allowFuncTypeContracts = prevAllow
			if err != nil {
				return TypeRef{}, err
			}
			fnRet = &rt
		}
		var fnContracts []Contract
		if p.allowFuncTypeContracts {
			defer p.endScope(len(p.locals))
			for _, nm := range fnParamNames {
				p.bind(nm)
			}
			for p.peek().Kind == TokIdent && (p.peek().Text == "requires" || p.peek().Text == "ensures") {
				ckw := p.next()
				cexpr, err := p.parseClause(ckw.Text)
				if err != nil {
					return TypeRef{}, err
				}
				if fnRet != nil {
					cexpr = p.resultNames(cexpr, *fnRet)
				}
				fnContracts = append(fnContracts, Contract{Kind: ckw.Text, Expr: cexpr, Span: ckw.Span})
			}
		}
		return TypeRef{Name: "Func", Scoped: scoped, FnParams: fnParams, FnParamNames: fnParamNames, FnRet: fnRet, FnContracts: fnContracts, Span: t.Span}, nil
	}
	ref := TypeRef{Name: t.Text, Span: t.Span}
	if p.peek().Kind == TokDot {
		p.next()
		name, err := p.expectIdent()
		if err != nil {
			return TypeRef{}, err
		}
		if err := p.needPackage(t, name.Text); err != nil {
			return TypeRef{}, err
		}
		ref.Name, ref.MemberSpan = t.Text+"."+name.Text, name.Span
	}
	if t.Text == "Ref" && p.peek().Kind == TokLBracket {
		p.next()
		inner, err := p.parseType()
		if err != nil {
			return TypeRef{}, err
		}
		if _, err := p.expectKind(TokRBracket, "]"); err != nil {
			return TypeRef{}, err
		}
		ref.DType = inner.Name
		innerCopy := inner
		ref.Inner = []*TypeRef{&innerCopy}
		return ref, nil
	}
	if (t.Text == "Chan" || t.Text == "Mutex") && p.peek().Kind == TokLBracket {
		p.next()
		inner, err := p.parseType()
		if err != nil {
			return TypeRef{}, err
		}
		if _, err := p.expectKind(TokRBracket, "]"); err != nil {
			return TypeRef{}, err
		}
		ref.DType = containerElemKey(inner)
		innerCopy := inner
		ref.Inner = []*TypeRef{&innerCopy}
		// Optional resource invariant: `Mutex[i64] invariant (v) v >= 0` or `Chan[i64] invariant (m) m > 0`
		if p.peek().Kind == TokIdent && p.peek().Text == "invariant" && p.peekAt(1).Kind == TokLParen {
			it := p.next()
			p.next() // '('
			bTok, err := p.expectIdent()
			if err != nil {
				return TypeRef{}, err
			}
			if _, err := p.expectKind(TokRParen, ")"); err != nil {
				return TypeRef{}, err
			}
			scope := len(p.locals)
			p.bind(bTok.Text)
			ie, err := p.parseCondExpr()
			p.endScope(scope)
			if err != nil {
				return TypeRef{}, err
			}
			ref.ResourceInv = &StructInvariant{Binder: bTok.Text, Expr: ie, Span: it.Span}
		}
		return ref, nil
	}
	if t.Text == "Map" && p.peek().Kind == TokLBracket {
		p.next()
		kt, err := p.parseType()
		if err != nil {
			return TypeRef{}, err
		}
		if _, err := p.expectKind(TokComma, ","); err != nil {
			return TypeRef{}, err
		}
		vt, err := p.parseType()
		if err != nil {
			return TypeRef{}, err
		}
		if _, err := p.expectKind(TokRBracket, "]"); err != nil {
			return TypeRef{}, err
		}
		ref.Inner = []*TypeRef{&kt, &vt}
		ref.DType = innerKey(ref)
		return ref, nil
	}
	if p.peek().Kind == TokLBracket && p.peekAt(1).Kind != TokRBracket {
		p.next()
		for p.peek().Kind != TokRBracket && p.peek().Kind != TokEOF {
			if p.peek().Kind == TokInt {
				tok := p.next()
				val, perr := strconv.ParseInt(tok.Text, 0, 64)
				if perr != nil {
					return TypeRef{}, p.fail(tok.Span, "E001_PARSE_ERROR", fmt.Sprintf("invalid constant type argument %q", tok.Text))
				}
				ref.TypeArgs = append(ref.TypeArgs, TypeRef{Name: "#const:" + strconv.FormatInt(val, 10), Span: tok.Span})
			} else {
				ta, err := p.parseType()
				if err != nil {
					return TypeRef{}, err
				}
				ref.TypeArgs = append(ref.TypeArgs, ta)
			}
			if err := p.listSep(TokRBracket); err != nil {
				return TypeRef{}, err
			}
		}
		if _, err := p.expectKind(TokRBracket, "]"); err != nil {
			return TypeRef{}, err
		}
	}
	return ref, nil
}

// appendStmt parses one statement and appends it after any temporaries it needs.
func (p *Parser) appendStmt(list []Stmt) ([]Stmt, *Diagnostic) {
	saved := p.pending
	p.pending = nil
	defer func() { p.pending = saved }()
	st, err := p.parseStmt()
	if err != nil {
		return nil, err
	}
	switch s := st.(type) {
	case *VarDeclStmt:
		p.bind(s.Name)
	case *MultiVarDeclStmt:
		for _, nm := range s.Names {
			p.bind(nm)
		}
	case *ConstDeclStmt:
		for _, cd := range s.Decls {
			p.bind(cd.Name)
		}
	}
	return append(append(list, p.pending...), st), nil
}

// declareEach reads the rest of `a, b := x, y`, whose first value began at token from. It gives one
// declaration for each name; a value that a later one could change or hide waits in a helper variable.
func (p *Parser) declareEach(names []string, spans []Span, val Expr, from int) (Stmt, *Diagnostic) {
	vals, starts := []Expr{val}, []int{from}
	for p.peek().Kind == TokComma {
		p.next()
		starts = append(starts, p.pos)
		v, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		vals = append(vals, v)
	}
	if len(vals) != len(names) {
		return nil, p.fail(spans[0], "E200_TYPE_ERROR", fmt.Sprintf("%d names but %d values", len(names), len(vals)))
	}
	later := func(i int) bool {
		return i+1 < len(starts) && slices.ContainsFunc(p.toks[starts[i+1]:p.pos], func(t Token) bool {
			return t.Kind == TokIdent && t.Text == names[i]
		})
	}
	var waiting []Stmt
	for i, nm := range names {
		sp := spans[i]
		if nm == "_" {
			p.pending = append(p.pending, &AssignStmt{Name: nm, Value: vals[i], Span: sp})
			continue
		}
		p.bind(nm)
		if later(i) {
			waiting = append(waiting, &VarDeclStmt{Name: nm, Init: p.hoistOnce(vals[i]), Span: sp, NameSpan: sp})
			continue
		}
		p.pending = append(p.pending, &VarDeclStmt{Name: nm, Init: vals[i], Span: sp, NameSpan: sp})
	}
	all := append(p.pending, waiting...)
	last := len(all) - 1
	p.pending = all[:last]
	return all[last], nil
}

// unusedName changes name until the source has no word like it.
func (p *Parser) unusedName(name string) string {
	for i := 0; i < len(p.toks); i++ {
		if p.toks[i].Kind == TokIdent && p.toks[i].Text == name {
			name, i = name+"_", -1
		}
	}
	return name
}

// tempName names a temporary, which messages show as the text it stands for. That text is part
// of the name (as a hash), since two files may have a temporary at the same place.
func (p *Parser) tempName(shown string, sp Span, k int) string {
	h := fnv.New32a()
	h.Write([]byte(shown))
	name := p.unusedName(fmt.Sprintf("tmp%s%d%04d%02d%06d", shadowMark, sp.Line, sp.Col, k, h.Sum32()%1000000))
	internalNames.Store(name, shown)
	return name
}

// hoist stores e in a fresh temporary declared before the current statement.
func (p *Parser) hoist(e Expr) Expr {
	sp := e.ExprSpan()
	name := p.tempName(claimOf(e), sp, len(p.pending))
	p.pending = append(p.pending, &VarDeclStmt{OrderTemp: true, Name: name, Init: e, Span: sp, NameSpan: sp})
	return &IdentExpr{Name: name, Span: sp}
}

// hoistOnce is hoist for a value that one assignment stores and nothing else reads.
func (p *Parser) hoistOnce(e Expr) Expr {
	x := p.hoist(e)
	p.pending[len(p.pending)-1].(*VarDeclStmt).OneUse = true
	return x
}

// exprCalls reports whether evaluating e runs user code (casts and len do not).
func exprCalls(e Expr) bool {
	found := false
	visitExpr(e, func(x Expr) {
		if ce, ok := x.(*CallExpr); ok && ce.Callee != "len" && !isNumType(ce.Callee) {
			found = true
		}
	}, nil)
	return found
}

// exprReadsInside reports whether e reads a field or an element.
func exprReadsInside(e Expr) bool {
	found := false
	visitExpr(e, func(x Expr) {
		switch x.(type) {
		case *FieldExpr, *IndexExpr:
			found = true
		}
	}, nil)
	return found
}

func exprMentions(e Expr, name string) bool {
	found := false
	visitExpr(e, func(x Expr) { found = found || exprBaseName(x) == name }, nil)
	return found
}

// targetIndexes lists the indexes in an assignment target, from left to right.
func targetIndexes(lhs Expr) []*Expr {
	var idx []*Expr
	var find func(e Expr)
	find = func(e Expr) {
		switch x := e.(type) {
		case *IndexExpr:
			find(x.BaseExpr)
			idx = append(idx, &x.Index)
			for i := range x.Rest {
				idx = append(idx, &x.Rest[i])
			}
		case *FieldExpr:
			find(x.X)
		}
	}
	find(lhs)
	return idx
}

// onceTarget hoists the indexes of an assignment target that must run once and in source
// order: each one that calls, and those before it. later says a call follows the target.
func (p *Parser) onceTarget(lhs Expr, later bool) {
	idx := targetIndexes(lhs)
	last := len(idx) - 1
	for !later && last >= 0 && !exprCalls(*idx[last]) {
		last--
	}
	p.targetCalls = p.targetCalls || last >= 0 && slices.ContainsFunc(idx, func(e *Expr) bool { return exprCalls(*e) })
	for i := 0; i <= last; i++ {
		if _, lit := (*idx[i]).(*IntLitExpr); !lit {
			*idx[i] = p.hoist(*idx[i])
		}
	}
}

// assignInner lowers an assignment inside a field or element (`a.b.c = v`, `a.b[i] = v`) to a
// `with mut` projection of base; store builds the assignment to the projection's name.
func (p *Parser) assignInner(target, base Expr, idx *Expr, val Expr, sp Span, store func(name string, val Expr) Stmt) (Stmt, *Diagnostic) {
	root := rootIdent(base)
	if root == nil {
		return nil, p.fail(sp, "E001_PARSE_ERROR", "only a variable, or a field or element of one, can be assigned to")
	}
	p.onceTarget(target, exprCalls(val))
	if idx != nil && exprMentions(*idx, root.Name) {
		*idx = p.hoist(*idx)
	}
	if exprCalls(val) || exprMentions(val, root.Name) || exprReadsInside(val) {
		val = p.hoistOnce(val) // while base is held, a Ref to the same object cannot be read
	}
	name := p.tempName(claimOf(base), sp, 99)
	at := target.ExprSpan()
	return &WithStmt{Name: name, IsMut: true, Assign: true, Target: base, Body: []Stmt{store(name, val)}, Span: at, NameSpan: at}, nil
}

func (p *Parser) parseBlock() ([]Stmt, *Diagnostic) {
	defer func(prev bool) { p.noStructLit = prev }(p.noStructLit)
	p.noStructLit = false // also for a closure in the header of an `if`
	if err := p.enterDepth(p.peek().Span); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	if _, err := p.expectKind(TokLBrace, "{"); err != nil {
		return nil, err
	}
	defer p.endScope(len(p.locals))
	var stmts []Stmt
	for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
		var err *Diagnostic
		if stmts, err = p.appendStmt(stmts); err != nil {
			return nil, err
		}
	}
	if _, err := p.expectKind(TokRBrace, "}"); err != nil {
		return nil, err
	}
	return stmts, nil
}

// parseLoopContracts parses the `invariant` and `decreases` lines between a loop header and its body.
func (p *Parser) parseLoopContracts() (invs, decs []Contract, err *Diagnostic) {
	for p.peek().Kind == TokIdent && (p.peek().Text == "invariant" || p.peek().Text == "decreases") {
		it := p.next()
		ie, err := p.parseCondExpr()
		if err != nil {
			return nil, nil, err
		}
		if it.Text == "decreases" {
			decs = append(decs, Contract{Kind: "decreases", Expr: ie, Span: it.Span})
		} else {
			invs = append(invs, Contract{Kind: "invariant", Expr: ie, Span: it.Span})
		}
	}
	return invs, decs, nil
}

func (p *Parser) parseCondExpr() (Expr, *Diagnostic) {
	prev := p.noStructLit
	p.noStructLit = true
	e, err := p.parseExpr()
	p.noStructLit = prev
	return e, err
}

func (p *Parser) makeAssign(lhs Expr, val Expr, sp Span) (Stmt, *Diagnostic) {
	switch x := lhs.(type) {
	case *IdentExpr:
		return &AssignStmt{Name: x.Name, Value: val, Span: x.Span}, nil
	case *IndexExpr:
		if x.BaseExpr != nil {
			if len(x.Rest) > 0 {
				return nil, p.fail(sp, "E001_PARSE_ERROR", "invalid assignment target")
			}
			return p.assignInner(x, x.BaseExpr, &x.Index, val, sp, func(name string, val Expr) Stmt {
				return &IndexAssignStmt{Base: name, Index: x.Index, Value: val, Span: x.Span}
			})
		}
		return &IndexAssignStmt{Base: x.Base, Index: x.Index, Rest: x.Rest, Value: val, Span: x.Span}, nil
	case *FieldExpr:
		id, ok := x.X.(*IdentExpr)
		if !ok {
			return p.assignInner(x, x.X, nil, val, sp, func(name string, val Expr) Stmt {
				return &FieldAssignStmt{Base: name, Field: x.Field, Value: val, Span: x.Span, FieldSpan: x.FieldSpan}
			})
		}
		return &FieldAssignStmt{Base: id.Name, Field: x.Field, Value: val, Span: x.Span, FieldSpan: x.FieldSpan}, nil
	default:
		return nil, p.fail(sp, "E001_PARSE_ERROR", "invalid assignment target")
	}
}

func (p *Parser) parseStmt() (Stmt, *Diagnostic) {
	t := p.peek()
	if t.Kind == TokAt && p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "secret" {
		p.next() // '@'
		p.next() // 'secret'
		if p.peek().Kind == TokIdent && p.peek().Text == "let" && p.peekAt(1).Kind != TokColonAssign {
			return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", "`let` was removed: use `@secret x := v`, or `@secret var x T = v` when an explicit type is needed")
		}
		if p.peek().Kind == TokIdent && p.peek().Text == "var" {
			p.next()
			name, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			var ty *TypeRef
			if p.peek().Kind == TokColon {
				p.next()
				tr, err := p.parseType()
				if err != nil {
					return nil, err
				}
				ty = &tr
			} else if p.peek().Kind != TokAssign {
				tr, err := p.parseType()
				if err != nil {
					return nil, err
				}
				ty = &tr
			}
			if _, err := p.expectKind(TokAssign, "="); err != nil {
				return nil, err
			}
			initExpr, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			return &VarDeclStmt{Mutable: true, Secret: true, Name: name.Text, Type: ty, Init: initExpr, Span: t.Span, NameSpan: name.Span}, nil
		}
		if p.peek().Kind == TokIdent && p.peekAt(1).Kind == TokColonAssign {
			name := p.next()
			p.next() // :=
			val, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			return &VarDeclStmt{Mutable: false, Secret: true, Name: name.Text, Init: val, Span: t.Span, NameSpan: name.Span}, nil
		}
		return nil, p.fail(t.Span, "E001_PARSE_ERROR", "`@secret` must precede a `var` or `:=` variable declaration")
	}
	if t.Kind == TokIdent {
		switch t.Text {
		case "ghost":
			if p.peekAt(1).Kind == TokLBrace {
				p.next() // consume `ghost`
				body, err := p.parseBlock()
				if err != nil {
					return nil, err
				}
				return &GhostBlockStmt{Body: body, Span: t.Span}, nil
			}
			if p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "let" && p.peekAt(2).Kind != TokColonAssign {
				return nil, p.fail(p.peekAt(1).Span, "E001_PARSE_ERROR", "`let` was removed: use `ghost x := v`, or `ghost var x T = v` when an explicit type is needed")
			}
			if p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "var" {
				p.next() // consume `ghost`
				p.next() // consume `var`
				name, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				var ty *TypeRef
				if p.peek().Kind == TokColon {
					p.next()
					tr, err := p.parseType()
					if err != nil {
						return nil, err
					}
					ty = &tr
				} else if p.peek().Kind != TokAssign {
					tr, err := p.parseType()
					if err != nil {
						return nil, err
					}
					ty = &tr
				}
				if _, err := p.expectKind(TokAssign, "="); err != nil {
					return nil, err
				}
				initExpr, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				return &VarDeclStmt{Mutable: true, Ghost: true, Name: name.Text, Type: ty, Init: initExpr, Span: t.Span, NameSpan: name.Span}, nil
			}
			if p.peekAt(1).Kind == TokIdent && p.peekAt(2).Kind == TokColonAssign {
				p.next() // consume `ghost`
				name := p.next()
				p.next() // :=
				val, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				return &VarDeclStmt{Mutable: false, Ghost: true, Name: name.Text, Init: val, Span: t.Span, NameSpan: name.Span}, nil
			}

		case "let":
			if p.peekAt(1).Kind == TokIdent && p.peekAt(1).Span.Line == t.Span.Line {
				return nil, p.fail(t.Span, "E001_PARSE_ERROR", "`let` was removed: use `x := v`, or `var x T = v` when an explicit type is needed")
			}

		case "var":
			p.next()
			name, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			var ty *TypeRef
			if p.peek().Kind == TokColon {
				p.next()
				tr, err := p.parseType()
				if err != nil {
					return nil, err
				}
				ty = &tr
			} else if p.peek().Kind != TokAssign {
				tr, err := p.parseType()
				if err != nil {
					return nil, err
				}
				ty = &tr
			}
			if _, err := p.expectKind(TokAssign, "="); err != nil {
				return nil, err
			}
			initExpr, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			return &VarDeclStmt{Mutable: true, Name: name.Text, Type: ty, Init: initExpr, Span: t.Span, NameSpan: name.Span}, nil

		case "return":
			p.next()
			if p.peek().Kind == TokRBrace || p.peek().Kind == TokSemi || p.peek().Kind == TokEOF || p.peek().Span.Line > t.Span.Line {
				return &ReturnStmt{Span: t.Span}, nil
			}
			val, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if p.peek().Kind == TokComma {
				vals := []Expr{val}
				for p.peek().Kind == TokComma {
					p.next()
					v2, err := p.parseExpr()
					if err != nil {
						return nil, err
					}
					vals = append(vals, v2)
				}
				ret := &ReturnStmt{Values: vals, Span: t.Span}
				if ResultsTemplate(p.litRet.Name) != nil {
					return ret, p.packResults(ret, p.litRet)
				}
				return ret, nil
			}
			ret := &ReturnStmt{Value: val, Span: t.Span}
			if ResultsTemplate(p.litRet.Name) != nil {
				return ret, p.packResults(ret, p.litRet)
			}
			return ret, nil

		case "if":
			p.next()
			cond, err := p.parseCondExpr()
			if err != nil {
				return nil, err
			}
			thenB, err := p.parseBlock()
			if err != nil {
				return nil, err
			}
			var elseB []Stmt
			if p.peek().Kind == TokIdent && p.peek().Text == "else" {
				p.next()
				if p.peek().Kind == TokIdent && p.peek().Text == "if" {
					elif, err := p.parseStmt()
					if err != nil {
						return nil, err
					}
					elseB = []Stmt{elif}
				} else {
					elseB, err = p.parseBlock()
					if err != nil {
						return nil, err
					}
				}
			}
			return &IfStmt{Cond: cond, Then: thenB, Else: elseB, Span: t.Span}, nil

		case "while":
			nt := p.peekAt(1)
			isIdentStmt := false
			switch nt.Kind {
			case TokColonAssign, TokAssign, TokOpAssign, TokPlusPlus, TokMinusMinus, TokLBracket, TokDot, TokComma:
				isIdentStmt = true
			case TokLParen:
				// Distinguish a call statement `while(x)` from a C-style `while (cond) { ... }` loop.
				depth := 0
				j := 1
				for {
					tk := p.peekAt(j)
					if tk.Kind == TokEOF {
						break
					}
					if tk.Kind == TokLParen {
						depth++
					} else if tk.Kind == TokRParen {
						depth--
						if depth == 0 {
							after := p.peekAt(j + 1)
							isLoopAfter := after.Kind == TokLBrace ||
								(after.Kind == TokIdent && (after.Text == "invariant" || after.Text == "decreases"))
							if !isLoopAfter {
								isIdentStmt = true
							}
							break
						}
					}
					j++
				}
			}
			if !isIdentStmt {
				return nil, p.fail(t.Span, "E001_PARSE_ERROR", "`while` was removed: use `for cond { ... }` instead")
			}

		case "for":
			p.next()
			if p.rangeAhead() {
				return p.parseRange(t.Span)
			}
			cond, err := p.parseCondExpr()
			if err != nil {
				return nil, err
			}
			switch nt := p.peek(); {
			case nt.Kind == TokColonAssign:
				return nil, p.fail(nt.Span, "E001_PARSE_ERROR", "a `for` header has only a condition: write `var i = 0` before the loop and `i++` in its body, or `for i, x := range xs`")
			case nt.Kind == TokIdent && nt.Text == "in":
				return nil, p.fail(nt.Span, "E001_PARSE_ERROR", "write `for i, x := range xs` to run over a slice")
			}
			invs, decs, err := p.parseLoopContracts()
			if err != nil {
				return nil, err
			}
			p.inLoop++
			body, err := p.parseBlock()
			p.inLoop--
			if err != nil {
				return nil, err
			}
			return &WhileStmt{Cond: cond, Invariants: invs, Decreases: decs, Body: body, Span: t.Span}, nil

		case "const":
			cds, err := p.parseConstDecls()
			if err != nil {
				return nil, err
			}
			return &ConstDeclStmt{Decls: cds, Span: t.Span}, nil

		case "switch":
			p.next()
			var scrut Expr
			if p.peek().Kind != TokLBrace {
				var err *Diagnostic
				scrut, err = p.parseCondExpr()
				if err != nil {
					return nil, err
				}
			}
			if _, err := p.expectKind(TokLBrace, "{"); err != nil {
				return nil, err
			}
			var cases []SwitchCase
			for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
				csp := p.peek().Span
				if p.peek().Kind == TokIdent && p.peek().Text == "case" {
					p.next()
					var vals []Expr
					for {
						v, err := p.parseExpr()
						if err != nil {
							return nil, err
						}
						vals = append(vals, v)
						if p.peek().Kind == TokComma {
							p.next()
							continue
						}
						break
					}
					if _, err := p.expectKind(TokColon, ":"); err != nil {
						return nil, err
					}
					var body []Stmt
					scope := len(p.locals)
					for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF &&
						!(p.peek().Kind == TokIdent && (p.peek().Text == "case" || p.peek().Text == "default")) {
						var err *Diagnostic
						if body, err = p.appendStmt(body); err != nil {
							return nil, err
						}
					}
					p.endScope(scope)
					cases = append(cases, SwitchCase{Values: vals, Body: body, Span: csp})
				} else if p.peek().Kind == TokIdent && p.peek().Text == "default" {
					p.next()
					if _, err := p.expectKind(TokColon, ":"); err != nil {
						return nil, err
					}
					var body []Stmt
					scope := len(p.locals)
					for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF &&
						!(p.peek().Kind == TokIdent && (p.peek().Text == "case" || p.peek().Text == "default")) {
						var err *Diagnostic
						if body, err = p.appendStmt(body); err != nil {
							return nil, err
						}
					}
					p.endScope(scope)
					cases = append(cases, SwitchCase{Default: true, Body: body, Span: csp})
				} else {
					return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", fmt.Sprintf("expected 'case' or 'default' in switch, got %q", p.peek().Text))
				}
			}
			if _, err := p.expectKind(TokRBrace, "}"); err != nil {
				return nil, err
			}
			return &SwitchStmt{Expr: scrut, Cases: cases, Span: t.Span}, nil

		case "match":
			p.next()
			scrut, err := p.parseCondExpr()
			if err != nil {
				return nil, err
			}
			if _, err := p.expectKind(TokLBrace, "{"); err != nil {
				return nil, err
			}
			var arms []MatchArm
			for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
				asp := p.peek().Span
				arm := MatchArm{Span: asp}
				vTok, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				if vTok.Text == "_" {
					arm.Wildcard = true
				} else {
					vName := vTok.Text
					arm.VariantSpan = vTok.Span
					// `pkg.E.V`, `pkg.E[T].V`: only after a type can a dot or a bracket follow.
					if p.peek().Kind == TokDot && p.peekAt(1).Kind == TokIdent && (p.peekAt(2).Kind == TokDot || p.peekAt(2).Kind == TokLBracket) {
						p.next()
						if err := p.needPackage(vTok, p.peek().Text); err != nil {
							return nil, err
						}
						arm.EnumMemberSpan = p.peek().Span
						vName += "." + p.next().Text
					}
					if p.peek().Kind == TokLBracket {
						if targs, ok := p.tryParseTypeArgs(); ok {
							arm.EnumTypeArgs = targs
						}
					}
					if p.peek().Kind == TokDot {
						p.next()
						sub, err := p.expectIdent()
						if err != nil {
							return nil, err
						}
						arm.EnumName = vName
						arm.EnumSpan = vTok.Span
						vName = sub.Text
						arm.VariantSpan = sub.Span
					}
					arm.Variant = vName
					if p.peek().Kind == TokLParen {
						p.next()
						bTok, err := p.expectIdent()
						if err != nil {
							return nil, err
						}
						if _, err := p.expectKind(TokRParen, ")"); err != nil {
							return nil, err
						}
						arm.Binding = bTok.Text
						arm.BindingSpan = bTok.Span
					}
				}
				if _, err := p.expectKind(TokFatArrow, "=>"); err != nil {
					return nil, err
				}
				scope := len(p.locals)
				p.bind(arm.Binding)
				if p.peek().Kind == TokLBrace {
					body, err := p.parseBlock()
					if err != nil {
						return nil, err
					}
					arm.Body = body
				} else {
					if arm.Body, err = p.appendStmt(nil); err != nil {
						return nil, err
					}
				}
				p.endScope(scope)
				if p.peek().Kind == TokComma {
					p.next()
				}
				arms = append(arms, arm)
			}
			if _, err := p.expectKind(TokRBrace, "}"); err != nil {
				return nil, err
			}
			return &MatchStmt{Expr: scrut, Arms: arms, Span: t.Span}, nil

		case "break":
			p.next()
			return &BreakStmt{Span: t.Span}, nil

		case "continue":
			p.next()
			return &ContinueStmt{Span: t.Span}, nil

		case "defer":
			p.next()
			p.targetCalls = false
			sub, err := p.appendStmt(nil)
			if err != nil {
				return nil, err
			}
			// A `range` loop and an assignment may need helper variables; those belong to the deferred code.
			if _, decl := sub[len(sub)-1].(*VarDeclStmt); len(sub) > 1 && !decl && !p.targetCalls {
				sub = []Stmt{&IfStmt{Cond: &BoolLitExpr{Val: true, Span: t.Span}, Then: sub, Span: t.Span}}
			}
			if len(sub) != 1 {
				return nil, p.fail(t.Span, "E001_PARSE_ERROR", "a deferred assignment cannot call a function in its target; assign the index to a variable first")
			}
			if _, nested := sub[0].(*DeferStmt); nested {
				return nil, p.fail(t.Span, "E001_PARSE_ERROR", "defer defer: one `defer` is enough")
			}
			return &DeferStmt{Stmt: sub[0], Span: t.Span}, nil

		case "region":
			p.next()
			rname, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			body, err := p.parseBlock()
			if err != nil {
				return nil, err
			}
			return &RegionStmt{Name: rname.Text, Body: body, Span: t.Span}, nil

		case "with":
			// Scoped projection: `with [mut] name := target { body }`
			// Only parse as `with` statement when followed by `mut ident :=` or `ident :=`.
			isWith := false
			if p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "mut" && p.peekAt(2).Kind == TokIdent && p.peekAt(3).Kind == TokColonAssign {
				isWith = true
			} else if p.peekAt(1).Kind == TokIdent && p.peekAt(2).Kind == TokColonAssign {
				isWith = true
			}
			if isWith {
				p.next() // consume `with`
				isMut := false
				if p.peek().Kind == TokIdent && p.peek().Text == "mut" && p.peekAt(1).Kind == TokIdent && p.peekAt(2).Kind == TokColonAssign {
					isMut = true
					p.next()
				}
				vname, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				if _, err := p.expectKind(TokColonAssign, "':='"); err != nil {
					return nil, err
				}
				target, err := p.parseCondExpr()
				if err != nil {
					return nil, err
				}
				scope := len(p.locals)
				p.bind(vname.Text)
				body, err := p.parseBlock()
				p.endScope(scope)
				if err != nil {
					return nil, err
				}
				return &WithStmt{Name: vname.Text, IsMut: isMut, Target: target, Body: body, Span: t.Span, NameSpan: vname.Span}, nil
			}
		}
	}

	// Multi-return destructuring: `a, b := expr` or `a, b = expr`
	if t.Kind == TokIdent && p.peekAt(1).Kind == TokComma {
		k := 0
		okMulti := true
		for {
			if p.peekAt(k).Kind != TokIdent {
				okMulti = false
				break
			}
			k++
			if p.peekAt(k).Kind == TokComma {
				k++
				continue
			}
			break
		}
		if okMulti && (p.peekAt(k).Kind == TokColonAssign || p.peekAt(k).Kind == TokAssign) {
			var names []string
			var nameSpans []Span
			for {
				id := p.next()
				names = append(names, id.Text)
				nameSpans = append(nameSpans, id.Span)
				if p.peek().Kind == TokComma {
					p.next()
					continue
				}
				break
			}
			op := p.next()
			from := p.pos
			val, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if op.Kind == TokColonAssign && p.peek().Kind == TokComma {
				return p.declareEach(names, nameSpans, val, from)
			}
			if op.Kind == TokColonAssign {
				return &MultiVarDeclStmt{Mutable: false, Names: names, NameSpans: nameSpans, Init: val, Span: t.Span}, nil
			}
			targets := make([]Expr, len(names))
			for i, nm := range names {
				targets[i] = &IdentExpr{Name: nm, Span: nameSpans[i]}
			}
			vals, err := p.moreValues(val, len(targets))
			if err != nil {
				return nil, err
			}
			if len(vals) == 1 {
				return &MultiAssignStmt{Names: names, NameSpans: nameSpans, Init: val, Span: t.Span}, nil
			}
			return p.assignEach(targets, vals)
		}
	}

	// Short immutable declaration: ident := expr
	if t.Kind == TokIdent && p.peekAt(1).Kind == TokColonAssign {
		name := p.next()
		p.next() // :=
		val, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		return &VarDeclStmt{Mutable: false, Name: name.Text, Init: val, Span: name.Span, NameSpan: name.Span}, nil
	}

	e, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	switch p.peek().Kind {
	case TokComma:
		if !isTarget(e) {
			break
		}
		targets := []Expr{e}
		for p.peek().Kind == TokComma {
			p.next()
			if e, err = p.parseExpr(); err != nil {
				return nil, err
			}
			targets = append(targets, e)
		}
		if _, err := p.expectKind(TokAssign, "="); err != nil {
			return nil, err
		}
		val, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		vals, err := p.moreValues(val, len(targets))
		if err != nil {
			return nil, err
		}
		return p.assignEach(targets, vals)
	case TokAssign:
		op := p.next()
		val, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		return p.makeAssign(e, val, op.Span)
	case TokOpAssign:
		op := p.next()
		rhs, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.onceTarget(e, exprCalls(rhs))
		val := &BinaryExpr{Op: strings.TrimSuffix(op.Text, "="), Left: copyExpr(e), Right: rhs, Span: op.Span, RightFirst: true}
		return p.makeAssign(e, val, op.Span)
	case TokPlusPlus, TokMinusMinus:
		op := p.next()
		binOp := "+"
		if op.Kind == TokMinusMinus {
			binOp = "-"
		}
		p.onceTarget(e, false)
		val := &BinaryExpr{Op: binOp, Left: copyExpr(e), Right: &IntLitExpr{Val: 1, Span: op.Span}, Span: op.Span}
		return p.makeAssign(e, val, op.Span)
	}
	return &ExprStmt{Expr: e, Span: e.ExprSpan()}, nil
}

func (p *Parser) parseExpr() (Expr, *Diagnostic) {
	if err := p.enterDepth(p.peek().Span); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	return p.parseImplies()
}

func (p *Parser) parseImplies() (Expr, *Diagnostic) {
	if err := p.enterDepth(p.peek().Span); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	left, err := p.parseCoalesce()
	if err != nil {
		return nil, err
	}
	if p.peek().Kind == TokImplies {
		op := p.next()
		// Right-associative: `a ==> b ==> c` parses as `a ==> (b ==> c)`
		right, err := p.parseImplies()
		if err != nil {
			return nil, err
		}
		return &BinaryExpr{Op: op.Text, Left: left, Right: right, Span: op.Span}, nil
	}
	return left, nil
}

func (p *Parser) parseCoalesce() (Expr, *Diagnostic) {
	if err := p.enterDepth(p.peek().Span); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	left, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().Kind == TokQuestionQuestion {
		op := p.next()
		// Right-associative: `a ?? b ?? c` parses as `a ?? (b ?? c)`
		right, err := p.parseCoalesce()
		if err != nil {
			return nil, err
		}
		return &CoalesceExpr{Left: left, Right: right, Span: op.Span}, nil
	}
	return left, nil
}

func (p *Parser) parseOr() (Expr, *Diagnostic) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().Kind == TokOr {
		op := p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op.Text, Left: left, Right: right, Span: op.Span}
	}
	return left, nil
}

func (p *Parser) parseAnd() (Expr, *Diagnostic) {
	left, err := p.parseCmp()
	if err != nil {
		return nil, err
	}
	for p.peek().Kind == TokAnd {
		op := p.next()
		right, err := p.parseCmp()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op.Text, Left: left, Right: right, Span: op.Span}
	}
	return left, nil
}

func (p *Parser) parseCmp() (Expr, *Diagnostic) {
	left, err := p.parseBitOr()
	if err != nil {
		return nil, err
	}
	for {
		k := p.peek().Kind
		if k != TokEq && k != TokNeq && k != TokLt && k != TokLe && k != TokGt && k != TokGe {
			break
		}
		op := p.next()
		right, err := p.parseBitOr()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op.Text, Left: left, Right: right, Span: op.Span}
	}
	return left, nil
}

func (p *Parser) parseBitOr() (Expr, *Diagnostic) {
	left, err := p.parseBitXor()
	if err != nil {
		return nil, err
	}
	for p.peek().Kind == TokBitOr {
		op := p.next()
		right, err := p.parseBitXor()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op.Text, Left: left, Right: right, Span: op.Span}
	}
	if err := p.checkBitArithPrec(left); err != nil {
		return nil, err
	}
	return left, nil
}

func (p *Parser) parseBitXor() (Expr, *Diagnostic) {
	left, err := p.parseBitAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().Kind == TokBitXor {
		op := p.next()
		right, err := p.parseBitAnd()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op.Text, Left: left, Right: right, Span: op.Span}
	}
	return left, nil
}

func (p *Parser) parseBitAnd() (Expr, *Diagnostic) {
	left, err := p.parseShift()
	if err != nil {
		return nil, err
	}
	for p.peek().Kind == TokBitAnd {
		op := p.next()
		right, err := p.parseShift()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op.Text, Left: left, Right: right, Span: op.Span}
	}
	return left, nil
}

func (p *Parser) parseShift() (Expr, *Diagnostic) {
	left, err := p.parseAdd()
	if err != nil {
		return nil, err
	}
	for p.peek().Kind == TokShl || p.peek().Kind == TokShr {
		op := p.next()
		right, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op.Text, Left: left, Right: right, Span: op.Span}
	}
	return left, nil
}

func (p *Parser) parseAdd() (Expr, *Diagnostic) {
	left, err := p.parseMul()
	if err != nil {
		return nil, err
	}
	for p.peek().Kind == TokPlus || p.peek().Kind == TokMinus {
		op := p.next()
		right, err := p.parseMul()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op.Text, Left: left, Right: right, Span: op.Span}
	}
	return left, nil
}

func (p *Parser) parseMul() (Expr, *Diagnostic) {
	left, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for p.peek().Kind == TokStar || p.peek().Kind == TokSlash || p.peek().Kind == TokPercent {
		op := p.next()
		right, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op.Text, Left: left, Right: right, Span: op.Span}
	}
	return left, nil
}

func (p *Parser) parsePrimary() (Expr, *Diagnostic) {
	if err := p.enterDepth(p.peek().Span); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	t := p.peek()
	var expr Expr
	switch t.Kind {
	case TokInt:
		p.next()
		if v, err := strconv.ParseInt(t.Text, 0, 64); err == nil {
			expr = &IntLitExpr{Val: v, UVal: uint64(v), Span: t.Span}
		} else if uv, err := strconv.ParseUint(t.Text, 0, 64); err == nil {
			expr = &IntLitExpr{Val: int64(uv), UVal: uv, Unsigned: true, Span: t.Span}
		} else {
			return nil, p.fail(t.Span, "E001_PARSE_ERROR", fmt.Sprintf("integer literal %q overflows 64-bit integer", t.Text))
		}
	case TokFloat:
		p.next()
		clean := strings.ReplaceAll(t.Text, "_", "")
		v, ferr := strconv.ParseFloat(clean, 64)
		if ferr != nil {
			return nil, p.fail(t.Span, "E001_PARSE_ERROR", fmt.Sprintf("float literal %q is out of range for f64", t.Text))
		}
		expr = &FloatLitExpr{Val: v, Text: clean, Span: t.Span}
	case TokString:
		p.next()
		expr = &StrLitExpr{Val: t.Text, Span: t.Span}
	case TokMinus:
		p.next()
		x, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		switch lit := x.(type) {
		case *IntLitExpr:
			if lit.Unsigned {
				if lit.UVal == 1<<63 {
					lit.Val = -1 << 63
					lit.UVal = 0
					lit.Unsigned = false
					return lit, nil
				}
				return nil, &Diagnostic{
					ErrorCode: "E001_PARSE_ERROR",
					File:      p.file,
					Span:      t.Span,
					Message:   fmt.Sprintf("integer literal -%d overflows i64", lit.UVal),
				}
			}
			if lit.Val == -1<<63 {
				return nil, p.fail(t.Span, "E001_PARSE_ERROR", "negating -9223372036854775808 overflows i64")
			}
			lit.Val = -lit.Val
			return lit, nil
		case *FloatLitExpr:
			lit.Val = -lit.Val
			if strings.HasPrefix(lit.Text, "-") {
				lit.Text = lit.Text[1:]
			} else {
				lit.Text = "-" + lit.Text
			}
			return lit, nil
		}
		return &UnaryExpr{Op: "-", X: x, Span: t.Span}, nil
	case TokBang:
		p.next()
		x, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: "!", X: x, Span: t.Span}, nil
	case TokIdent:
		p.next()
		if t.Text == "func" && p.peek().Kind == TokLParen {
			p.next()
			var params []Param
			for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
				psp := p.peek().Span
				pm := ModeValue
				if p.peek().Kind == TokIdent {
					switch p.peek().Text {
					case "mut":
						pm = ModeMut
						p.next()
					case "move":
						pm = ModeSink
						p.next()
					case "borrow":
						return nil, p.fail(psp, "E001_PARSE_ERROR", "`borrow` pass mode was removed: read-only borrow is the default, so omit `borrow`")
					case "sink":
						return nil, p.fail(psp, "E001_PARSE_ERROR", "`sink` pass mode was removed: use `move` instead")
					}
				}
				nm, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				if p.peek().Kind == TokColon {
					p.next()
				}
				pty, err := p.parseType()
				if err != nil {
					return nil, err
				}
				params = append(params, Param{Mode: pm, Name: nm.Text, Type: pty, Span: psp})
				if err := p.listSep(TokRParen); err != nil {
					return nil, err
				}
			}
			if _, err := p.expectKind(TokRParen, ")"); err != nil {
				return nil, err
			}
			var rty TypeRef
			if p.peek().Kind == TokArrow {
				return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", "`->` return arrow was removed: write the return type directly without `->`")
			} else if p.peek().Kind == TokLParen {
				var err *Diagnostic
				rty, err = p.parseResultTypes()
				if err != nil {
					return nil, err
				}
			} else if p.peek().Kind != TokLBrace && !isContractKeywordStart(p.peek()) {
				var err *Diagnostic
				rty, err = p.parseType()
				if err != nil {
					return nil, err
				}
			}
			scope := len(p.locals)
			for _, pm := range params {
				p.bind(pm.Name)
			}
			var litContracts []Contract
			for p.peek().Kind == TokIdent && (p.peek().Text == "requires" || p.peek().Text == "ensures") {
				ckw := p.next()
				cexpr, err := p.parseClause(ckw.Text)
				if err != nil {
					return nil, err
				}
				litContracts = append(litContracts, Contract{Kind: ckw.Text, Expr: p.resultNames(cexpr, rty), Span: ckw.Span})
			}
			outer := p.litRet
			p.inLoop, p.litRet = p.inLoop+1, rty
			body, err := p.parseBlock()
			p.inLoop, p.litRet = p.inLoop-1, outer
			p.endScope(scope)
			if err != nil {
				return nil, err
			}
			fl := &FnLitExpr{Params: params, RetType: rty, Contracts: litContracts, Body: body, Span: t.Span}
			p.closures = append(p.closures, fl)
			expr = fl
			break
		}
		if (t.Text == "forall" || t.Text == "exists") && p.peek().Kind == TokIdent &&
			(p.peekAt(1).Kind == TokColon || p.peekAt(1).Kind == TokComma || (p.peekAt(1).Kind == TokIdent && p.peekAt(1).Text == "in")) {
			q := &QuantExpr{Kind: t.Text, Span: t.Span}
			v1, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			q.KeyVar = v1.Text
			if p.peek().Kind == TokComma {
				p.next()
				v2, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				q.ValVar = v2.Text
				if _, err := p.expectKeyword("in"); err != nil {
					return nil, err
				}
				col, err := p.parseCondExpr()
				if err != nil {
					return nil, err
				}
				q.Collection = col
			} else if p.peek().Kind == TokIdent && p.peek().Text == "in" {
				p.next()
				col, err := p.parseCondExpr()
				if err != nil {
					return nil, err
				}
				q.Collection = col
			} else if p.peek().Kind == TokColon {
				p.next()
				vt, err := p.parseType()
				if err != nil {
					return nil, err
				}
				q.VarType = &vt
			}
			defer p.endScope(len(p.locals))
			p.bind(q.KeyVar)
			p.bind(q.ValVar)
			if p.peek().Kind == TokIdent && p.peek().Text == "where" {
				p.next()
				w, err := p.parseCondExpr()
				if err != nil {
					return nil, err
				}
				q.Where = w
			}
			if _, err := p.expectKind(TokColon, ":"); err != nil {
				return nil, err
			}
			body, err := p.parseCondExpr()
			if err != nil {
				return nil, err
			}
			q.Body = body
			return q, nil
		}
		switch t.Text {
		case "true", "false":
			expr = &BoolLitExpr{Val: t.Text == "true", Span: t.Span}
		case "nil":
			expr = &NilLitExpr{Span: t.Span}
		default:
			expr = &IdentExpr{Name: t.Text, Span: t.Span}
		}
	case TokLParen:
		p.next()
		prev := p.noStructLit
		p.noStructLit = false
		e, err := p.parseExpr()
		p.noStructLit = prev
		if err != nil {
			return nil, err
		}
		if _, err := p.expectKind(TokRParen, ")"); err != nil {
			return nil, err
		}
		if b, ok := e.(*BinaryExpr); ok {
			if p.paren == nil {
				p.paren = map[*BinaryExpr]bool{}
			}
			p.paren[b] = true
		}
		expr = e
	case TokLBracket:
		isSlice := p.peekAt(1).Kind == TokRBracket
		isArray := (p.peekAt(1).Kind == TokInt || p.peekAt(1).Kind == TokIdent) && p.peekAt(2).Kind == TokRBracket
		if !isSlice && !isArray {
			return nil, p.fail(t.Span, "E001_PARSE_ERROR", "a slice is written with the type of its elements: `[]i64{1, 2}`")
		}
		ty, err := p.parseType()
		if err != nil {
			return nil, err
		}
		if p.peek().Kind == TokLParen && ty.Name == "Slice" && ty.DType == "u8" {
			return nil, p.fail(t.Span, "E001_PARSE_ERROR", "a type is not a function here: to turn a str into bytes, write `str_to_bytes(s)`")
		}
		if p.peek().Kind != TokLBrace {
			return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", fmt.Sprintf("expected '{' with the elements after %s, got %q", formatTypeRef(ty), p.peek().Text))
		}
		if ty.Name == "Array" {
			if expr, err = p.parseArrayLit(ty, t.Span); err != nil {
				return nil, err
			}
		} else {
			if expr, err = p.parseSliceLit(ty, t.Span); err != nil {
				return nil, err
			}
		}
	default:
		return nil, p.fail(t.Span, "E001_PARSE_ERROR", fmt.Sprintf("unexpected token %q", t.Text))
	}

	// Postfix chain, also after a literal: .field, pkg.fn, callee(...), base[...], Struct{...}
	for {
		switch p.peek().Kind {
		case TokDot:
			p.next()
			fld, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			if id, ok := expr.(*IdentExpr); ok && p.isPackage(id.Name) {
				expr = &IdentExpr{Name: id.Name + "." + fld.Text, Span: id.Span, MemberSpan: fld.Span}
			} else {
				expr = &FieldExpr{X: expr, Field: fld.Text, Span: expr.ExprSpan(), FieldSpan: fld.Span}
			}
		case TokLParen:
			callee := ""
			calleeSpan := expr.ExprSpan()
			var memberSpan Span
			var callTypeArgs []TypeRef
			if id, ok := expr.(*IdentExpr); ok {
				callee = id.Name
				calleeSpan = id.Span
				memberSpan = id.MemberSpan
				callTypeArgs = id.TypeArgs
			} else if fe, ok := expr.(*FieldExpr); ok {
				if baseID, ok2 := fe.X.(*IdentExpr); ok2 {
					callee = baseID.Name + "." + fe.Field
					calleeSpan = baseID.Span
					memberSpan = fe.FieldSpan
					callTypeArgs = baseID.TypeArgs
				}
			}
			// A parenthesis on the next line starts a new statement, it does not continue this one.
			if p.peek().Span.Line != p.prevLine() {
				return expr, nil
			}
			var args []CallArg
			if callee == "" {
				recv := expr
				callee = ".()"
				if fe, ok := expr.(*FieldExpr); ok {
					recv, callee, memberSpan = fe.X, "."+fe.Field, fe.FieldSpan
				}
				args = []CallArg{{Expr: recv, Span: calleeSpan}}
			}
			p.next()
			prev := p.noStructLit
			p.noStructLit = false
			// Go-style `make([]T, n)`, `make(Map[K, V])`, `make(Chan[T], cap)`, `make(Mutex[T], init)`
			var makeType *TypeRef
			if callee == "make" && (p.peek().Kind == TokLBracket || (p.peek().Kind == TokIdent && (p.peek().Text == "Map" || p.peek().Text == "Chan" || p.peek().Text == "Mutex"))) {
				ty, err := p.parseType()
				if err != nil {
					p.noStructLit = prev
					return nil, err
				}
				tyCopy := ty
				makeType = &tyCopy
				callee = MakeCallee(ty)
				if p.peek().Kind == TokComma {
					p.next()
				}
			}
			for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
				mode := ModeValue
				sp := p.peek().Span
				if p.peek().Kind == TokIdent {
					nextTok := p.peekAt(1)
					isArgStart := nextTok.Span.Line == p.peek().Span.Line &&
						(nextTok.Kind == TokIdent || nextTok.Kind == TokInt || nextTok.Kind == TokFloat ||
							nextTok.Kind == TokString || nextTok.Kind == TokBang ||
							(nextTok.Kind == TokLBracket && p.peekAt(2).Kind == TokRBracket))
					switch p.peek().Text {
					case "borrow":
						if isArgStart {
							p.noStructLit = prev
							return nil, p.fail(sp, "E001_PARSE_ERROR", "`borrow` pass mode was removed: read-only borrow is the default, so omit `borrow`")
						}
					case "mut":
						mode = ModeMut
						p.next()
					case "sink":
						if isArgStart {
							p.noStructLit = prev
							return nil, p.fail(sp, "E001_PARSE_ERROR", "`sink` pass mode was removed: use `move` instead")
						}
					case "move":
						mode = ModeSink
						p.next()
					}
				}
				argExpr, err := p.parseExpr()
				if err != nil {
					p.noStructLit = prev
					return nil, err
				}
				args = append(args, CallArg{Mode: mode, Expr: argExpr, Span: sp})
				if err := p.listSep(TokRParen); err != nil {
					p.noStructLit = prev
					return nil, err
				}
			}
			p.noStructLit = prev
			rpTok, err := p.expectKind(TokRParen, ")")
			if err != nil {
				return nil, err
			}
			expr = &CallExpr{Callee: callee, TypeArgs: callTypeArgs, Args: args, Span: calleeSpan, MemberSpan: memberSpan, EndSpan: rpTok.Span, MakeType: makeType}
		case TokLBracket:
			// As in Go, a line that starts with `[` does not index the value on the line above.
			if p.peek().Span.Line != p.prevLine() {
				if p.peekAt(1).Kind == TokRBracket { // `[]T{…}` is a value of its own
					return expr, nil
				}
				return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", "a line that starts with `[` does not continue the line above: to index or cut that value, write the `[` on the same line, right after it")
			}
			id, isIdent := expr.(*IdentExpr)
			// A local is never generic, so `Items[1].X` and `fs[i](x)` index it. `{` can only follow a type.
			isLocal := isIdent && slices.Contains(p.locals, id.Name)
			if isIdent && len(id.TypeArgs) == 0 && p.peekAt(1).Kind != TokColon && p.peekAt(1).Kind != TokRBracket {
				savePos := p.pos
				if targs, ok := p.tryParseTypeArgs(); ok {
					nxt := p.peek().Kind
					if nxt == TokLBrace && p.noStructLit && p.isLitInHeader() {
						return nil, p.litInHeader(TypeRef{Name: id.Name, TypeArgs: targs}, id.Span)
					}
					if nxt == TokLBrace && !p.noStructLit || !isLocal && (nxt == TokLParen || nxt == TokDot && isCapitalizedTypeIdent(id.Name)) {
						idCopy := *id
						idCopy.TypeArgs = targs
						expr = &idCopy
						continue
					}
				}
				p.pos = savePos
			}
			baseName := ""
			var baseExpr Expr
			baseSpan := expr.ExprSpan()
			if isIdent {
				baseName = id.Name
			} else {
				baseExpr = expr
			}
			p.next()
			prev := p.noStructLit
			p.noStructLit = false
			if p.peek().Kind == TokColon {
				p.next()
				var hi Expr
				if p.peek().Kind != TokRBracket {
					var err *Diagnostic
					hi, err = p.parseExpr()
					if err != nil {
						p.noStructLit = prev
						return nil, err
					}
				}
				p.noStructLit = prev
				if _, err := p.expectKind(TokRBracket, "]"); err != nil {
					return nil, err
				}
				expr = SliceOf(baseName, baseExpr, nil, hi, baseSpan)
				continue
			}
			idx, err := p.parseExpr()
			if err != nil {
				p.noStructLit = prev
				return nil, err
			}
			if p.peek().Kind == TokColon {
				p.next()
				var hi Expr
				if p.peek().Kind != TokRBracket {
					hi, err = p.parseExpr()
					if err != nil {
						p.noStructLit = prev
						return nil, err
					}
				}
				p.noStructLit = prev
				if _, err := p.expectKind(TokRBracket, "]"); err != nil {
					return nil, err
				}
				expr = SliceOf(baseName, baseExpr, idx, hi, baseSpan)
				continue
			}
			var rest []Expr
			for p.peek().Kind == TokComma {
				p.next()
				e, err := p.parseExpr()
				if err != nil {
					p.noStructLit = prev
					return nil, err
				}
				rest = append(rest, e)
			}
			p.noStructLit = prev
			if _, err := p.expectKind(TokRBracket, "]"); err != nil {
				return nil, err
			}
			expr = &IndexExpr{Base: baseName, BaseExpr: baseExpr, Index: idx, Rest: rest, Span: baseSpan}
		case TokQuestion:
			// `5 ? 1` is no use of `?`: a number or a text never has an error to pass on.
			if k := p.toks[p.pos-1].Kind; k == TokInt || k == TokFloat || k == TokString {
				return expr, nil
			}
			q := p.next()
			expr = &TryExpr{X: expr, Span: q.Span}
		case TokLBrace:
			id, ok := expr.(*IdentExpr)
			if ok && p.noStructLit && p.isLitInHeader() {
				return nil, p.litInHeader(TypeRef{Name: id.Name, TypeArgs: id.TypeArgs}, id.Span)
			}
			if !ok || p.noStructLit {
				return expr, nil
			}
			lit, err := p.parseStructLit(id)
			if err != nil {
				return nil, err
			}
			expr = lit
		default:
			return expr, nil
		}
	}
}

// isLitInHeader tells whether the `{` ahead, where a body starts, was meant as a struct literal:
// it opens with `X:`, or its line goes on after the `}` as only a value can.
func (p *Parser) isLitInHeader() bool {
	if p.peekAt(1).Kind == TokIdent && p.peekAt(2).Kind == TokColon {
		return p.peekAt(1).Text != "default"
	}
	open, depth := p.peek().Span.Line, 0
	for i := 0; p.peekAt(i).Kind != TokEOF && p.peekAt(i).Span.Line == open; i++ {
		switch p.peekAt(i).Kind {
		case TokLBrace:
			depth++
		case TokRBrace:
			if depth--; depth == 0 {
				after := p.peekAt(i + 1)
				return after.Span.Line == open && slices.Contains([]TokenKind{TokDot, TokEq, TokNeq, TokAnd, TokOr, TokLBrace}, after.Kind)
			}
		}
	}
	return false
}

func (p *Parser) litInHeader(ty TypeRef, sp Span) *Diagnostic {
	name := formatTypeRef(ty)
	return p.fail(sp, "E001_PARSE_ERROR", fmt.Sprintf("`%s{…}` needs parentheses here, because this `{` would start a body: write `(%s{…})`", name, name))
}

// parseSliceLit parses the `{a, b}` of a slice of type ty. An element that is a slice or a struct
// may leave out its type, as in Go: `[]P{{X: 1}}`.
func (p *Parser) parseSliceLit(ty TypeRef, sp Span) (Expr, *Diagnostic) {
	p.next() // {
	prev := p.noStructLit
	p.noStructLit = false
	defer func() { p.noStructLit = prev }()
	elem := *ty.Inner[0]
	var args []CallArg
	for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
		at := p.peek().Span
		e, err := p.parseElement(elem)
		if err != nil {
			return nil, err
		}
		if p.peek().Kind == TokColon {
			return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", "a slice literal lists its elements in order; an index before an element is not supported")
		}
		args = append(args, CallArg{Expr: e, Span: at})
		if p.peek().Kind == TokComma {
			p.next()
		} else if p.peek().Kind != TokRBrace && p.peek().Span.Line == p.prevLine() {
			return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", fmt.Sprintf("expected ',' or '}', got %q", p.peek().Text))
		}
	}
	end, err := p.expectKind(TokRBrace, "}")
	if err != nil {
		return nil, err
	}
	return &CallExpr{Callee: sliceLit, MakeType: &ty, Args: args, Span: sp, EndSpan: end.Span}, nil
}

// parseArrayLit parses the `{a, b}` of a fixed-size array of type ty.
func (p *Parser) parseArrayLit(ty TypeRef, sp Span) (Expr, *Diagnostic) {
	e, err := p.parseSliceLit(ty, sp)
	if err != nil {
		return nil, err
	}
	e.(*CallExpr).Callee = arrayLit
	return e, nil
}

// parseElement parses one element of a slice or array literal whose elements have type elem.
func (p *Parser) parseElement(elem TypeRef) (Expr, *Diagnostic) {
	at := p.peek().Span
	if p.peek().Kind != TokLBrace {
		return p.parseExpr()
	}
	if err := p.enterDepth(at); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	if elem.Name == "Slice" {
		return p.parseSliceLit(elem, at)
	}
	if elem.Name == "Array" {
		return p.parseArrayLit(elem, at)
	}
	if isBuiltinType(elem.Name) {
		return nil, p.fail(at, "E001_PARSE_ERROR", fmt.Sprintf("write the element out: `{…}` alone stands for a struct or a slice, not for %s", formatTypeRef(elem)))
	}
	return p.parseStructLit(&IdentExpr{Name: elem.Name, TypeArgs: elem.TypeArgs, Span: at})
}

// parseStructLit parses the `{ … }` of a struct literal of type id.
func (p *Parser) parseStructLit(id *IdentExpr) (Expr, *Diagnostic) {
	p.next()
	prev := p.noStructLit
	p.noStructLit = false
	var fields []StructLitField
	for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
		fsp := p.peek().Span
		fname := ""
		var fNameSpan Span
		if p.peek().Kind == TokIdent && p.peekAt(1).Kind == TokColon {
			nt := p.next()
			fname = nt.Text
			fNameSpan = nt.Span
			p.next() // :
		}
		val, err := p.parseExpr()
		if err != nil {
			p.noStructLit = prev
			return nil, err
		}
		fields = append(fields, StructLitField{Name: fname, Value: val, Span: fsp, NameSpan: fNameSpan})
		if p.peek().Kind == TokComma {
			p.next()
		} else if p.peek().Kind != TokRBrace && p.peek().Span.Line == p.prevLine() {
			p.noStructLit = prev
			return nil, p.fail(p.peek().Span, "E001_PARSE_ERROR", fmt.Sprintf("expected ',' or '}', got %q", p.peek().Text))
		}
	}
	p.noStructLit = prev
	if _, err := p.expectKind(TokRBrace, "}"); err != nil {
		return nil, err
	}
	return &StructLitExpr{TypeName: id.Name, TypeArgs: id.TypeArgs, Fields: fields, Span: id.Span, MemberSpan: id.MemberSpan}, nil
}

// sliceOf builds `base[lo:hi]`; on a base that is not a variable it is a call that
// monomorphizeFile resolves once types are known, like `.()` and `.method`.
func SliceOf(base string, baseExpr, lo, hi Expr, sp Span) Expr {
	if baseExpr == nil {
		return &SliceExpr{Base: base, Lo: lo, Hi: hi, Span: sp}
	}
	if lo == nil {
		lo = &IntLitExpr{Span: sp}
	}
	args := []CallArg{{Expr: baseExpr, Span: sp}, {Expr: lo, Span: sp}}
	if hi != nil {
		args = append(args, CallArg{Expr: hi, Span: sp})
	}
	return &CallExpr{Callee: ".[:]", Args: args, Span: sp, EndSpan: sp}
}

func isCapitalizedTypeIdent(name string) bool {
	if idx := strings.LastIndexByte(name, '.'); idx >= 0 {
		name = name[idx+1:]
	}
	return len(name) > 0 && name[0] >= 'A' && name[0] <= 'Z'
}

func (p *Parser) tryParseTypeArgs() ([]TypeRef, bool) {
	save := p.pos
	if p.peek().Kind != TokLBracket {
		return nil, false
	}
	p.next() // [
	var targs []TypeRef
	for p.peek().Kind != TokRBracket && p.peek().Kind != TokEOF {
		if p.peek().Kind == TokInt {
			tok := p.next()
			val, perr := strconv.ParseInt(tok.Text, 0, 64)
			if perr != nil {
				p.pos = save
				return nil, false
			}
			targs = append(targs, TypeRef{Name: "#const:" + strconv.FormatInt(val, 10), Span: tok.Span})
		} else {
			ta, err := p.parseType()
			if err != nil {
				p.pos = save
				return nil, false
			}
			targs = append(targs, ta)
		}
		if p.peek().Kind == TokComma {
			p.next()
		} else {
			break
		}
	}
	if len(targs) == 0 || p.peek().Kind != TokRBracket {
		p.pos = save
		return nil, false
	}
	p.next() // ]
	return targs, true
}
