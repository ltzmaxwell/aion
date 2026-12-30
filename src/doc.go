package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// Track 8b: `aionc doc [--format=md|text] [--all] <pkg|file.ao|std/...>`
// Generates deterministic Markdown or plain-text API documentation from AST declarations,
// leading doc comments, `Send` / `@pure` / `nopanic` markers, and `requires` / `ensures` / `invariant` contracts.

type docPackage struct {
	Name       string
	ImportPath string
	PkgComment string
	Consts     []docConst
	Interfaces []docInterface
	Enums      []docEnum
	Structs    []docStruct
	Funcs      []docFunc
}

type docConst struct {
	Decl    *ConstDecl
	Comment string
}

type docInterface struct {
	Decl    *InterfaceDecl
	Comment string
}

type docEnum struct {
	Decl    *EnumDecl
	Comment string
	Methods []docFunc
}

type docStruct struct {
	Decl    *StructDecl
	Comment string
	Methods []docFunc
}

type docFunc struct {
	Decl    *FnDecl
	Comment string
}

func runDocCLI(args []string) int {
	format := "text"
	showAll := false
	var target string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--all":
			showAll = true
		case a == "--format":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "aionc doc: --format requires md or text")
				return 2
			}
			i++
			format = args[i]
		case strings.HasPrefix(a, "--format="):
			format = strings.TrimPrefix(a, "--format=")
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(os.Stderr, "aionc doc: unknown option %q\n", a)
			return 2
		default:
			if target != "" {
				fmt.Fprintf(os.Stderr, "aionc doc: unexpected extra target %q\n", a)
				return 2
			}
			target = a
		}
	}
	if format != "md" && format != "text" {
		fmt.Fprintf(os.Stderr, "aionc doc: unsupported format %q (expected md or text)\n", format)
		return 2
	}
	if target == "" {
		target = "."
	}
	out, err := generateDocs(target, format, showAll)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aionc doc: %v\n", err)
		return 1
	}
	fmt.Print(out)
	return 0
}

func resolveDocTarget(target string) (files []string, importLabel string, err error) {
	if strings.HasPrefix(target, "std/") {
		wd, _ := os.Getwd()
		dir := resolveImportDir(wd, target)
		if dir == "" {
			return nil, "", fmt.Errorf("cannot resolve standard library package %q", target)
		}
		target = dir
		importLabel = target
		if rel, ok := canonicalStdlibRel(dir); ok {
			importLabel = "std/" + rel
		}
	}
	st, serr := os.Stat(target)
	if serr != nil {
		return nil, "", serr
	}
	if !st.IsDir() {
		if importLabel == "" {
			if rel, ok := canonicalStdlibRel(target); ok {
				dir := filepath.ToSlash(filepath.Dir(rel))
				if dir != "." && dir != "" {
					importLabel = "std/" + dir
				}
			}
		}
		return []string{target}, importLabel, nil
	}
	entries, rerr := os.ReadDir(target)
	if rerr != nil {
		return nil, "", rerr
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".ao") || strings.HasSuffix(name, "_test.ao") {
			continue
		}
		files = append(files, filepath.Join(target, name))
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, "", fmt.Errorf("no non-test .ao files found in %q", target)
	}
	if importLabel == "" {
		if rel, ok := canonicalStdlibRel(target); ok {
			importLabel = "std/" + rel
		}
	}
	return files, importLabel, nil
}

// extractLeadingComment returns the contiguous `//` doc comment block ending on the line
// immediately above `declLine` (1-based).
func extractLeadingComment(lines []string, declLine int) string {
	if declLine <= 1 || declLine-1 > len(lines) {
		return ""
	}
	end := declLine - 2 // 0-based index of line directly above declLine
	// Skip any stacked attribute lines (`@derive(...)`, `@pure`, etc.) directly above declLine.
	for end >= 0 && strings.HasPrefix(strings.TrimSpace(lines[end]), "@") {
		end--
	}
	if end < 0 {
		return ""
	}
	start := end
	for start >= 0 {
		tr := strings.TrimSpace(lines[start])
		if !strings.HasPrefix(tr, "//") {
			break
		}
		start--
	}
	start++
	if start > end {
		return ""
	}
	var out []string
	for i := start; i <= end; i++ {
		tr := strings.TrimSpace(lines[i])
		tr = strings.TrimPrefix(tr, "//")
		if strings.HasPrefix(tr, " ") {
			tr = tr[1:]
		}
		out = append(out, tr)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func extractPackageComment(lines []string) string {
	for idx, raw := range lines {
		tr := strings.TrimSpace(raw)
		if strings.HasPrefix(tr, "package ") {
			return extractLeadingComment(lines, idx+1)
		}
	}
	return ""
}

func isDocExported(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		return unicode.IsUpper(r)
	}
	return false
}

func docMethodShortName(fn *FnDecl) (recvBase, short string) {
	if fn.Recv == nil {
		return "", fn.Name
	}
	if dot := strings.LastIndexByte(fn.Name, '.'); dot >= 0 {
		short = fn.Name[dot+1:]
	} else {
		short = fn.Name
	}
	recvBase = fn.Recv.Type.Name
	if recvBase == "Ref" {
		if len(fn.Recv.Type.Inner) == 1 {
			recvBase = fn.Recv.Type.Inner[0].Name
		} else {
			recvBase = fn.Recv.Type.DType
		}
	}
	return recvBase, short
}

func generateDocs(target, format string, showAll bool) (string, error) {
	files, importLabel, err := resolveDocTarget(target)
	if err != nil {
		return "", err
	}

	var parsed []*File
	fileLines := map[string][]string{}
	pkgName := ""
	pkgComment := ""
	hasAnyExported := false

	for _, fp := range files {
		raw, rerr := os.ReadFile(fp)
		if rerr != nil {
			return "", rerr
		}
		lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
		fileLines[fp] = lines
		f, diag := parseFile(fp, string(raw))
		if diag != nil {
			return "", fmt.Errorf("%s:%d:%d: %s", diag.File, diag.Span.Line, diag.Span.Col, diag.Message)
		}
		if pkgName == "" && f.Package != "" {
			pkgName = f.Package
		}
		if pkgComment == "" {
			pkgComment = extractPackageComment(lines)
		}
		for _, cd := range f.Consts {
			if isDocExported(cd.Name) {
				hasAnyExported = true
			}
		}
		for _, id := range f.Interfaces {
			if isDocExported(id.Name) {
				hasAnyExported = true
			}
		}
		for _, ed := range f.Enums {
			if isDocExported(ed.Name) {
				hasAnyExported = true
			}
		}
		for _, sd := range f.Structs {
			if isDocExported(sd.Name) {
				hasAnyExported = true
			}
		}
		for _, fn := range f.Funcs {
			if fn.Recv == nil && isDocExported(fn.Name) {
				hasAnyExported = true
			}
		}
		parsed = append(parsed, f)
	}
	if pkgName == "" {
		pkgName = strings.TrimSuffix(filepath.Base(files[0]), ".ao")
	}
	includePrivate := showAll || !hasAnyExported

	dp := &docPackage{
		Name:       pkgName,
		ImportPath: importLabel,
		PkgComment: pkgComment,
	}
	structMap := map[string]*docStruct{}
	enumMap := map[string]*docEnum{}

	for _, f := range parsed {
		lines := fileLines[f.Path]
		for _, cd := range f.Consts {
			if !includePrivate && !isDocExported(cd.Name) {
				continue
			}
			dp.Consts = append(dp.Consts, docConst{Decl: cd, Comment: extractLeadingComment(lines, cd.Span.Line)})
		}
		for _, id := range f.Interfaces {
			if !includePrivate && !isDocExported(id.Name) {
				continue
			}
			dp.Interfaces = append(dp.Interfaces, docInterface{Decl: id, Comment: extractLeadingComment(lines, id.Span.Line)})
		}
		for _, ed := range f.Enums {
			if !includePrivate && !isDocExported(ed.Name) {
				continue
			}
			de := docEnum{Decl: ed, Comment: extractLeadingComment(lines, ed.Span.Line)}
			dp.Enums = append(dp.Enums, de)
		}
		for _, sd := range f.Structs {
			if !includePrivate && !isDocExported(sd.Name) {
				continue
			}
			ds := docStruct{Decl: sd, Comment: extractLeadingComment(lines, sd.Span.Line)}
			dp.Structs = append(dp.Structs, ds)
		}
	}

	sort.Slice(dp.Consts, func(i, j int) bool { return dp.Consts[i].Decl.Name < dp.Consts[j].Decl.Name })
	sort.Slice(dp.Interfaces, func(i, j int) bool { return dp.Interfaces[i].Decl.Name < dp.Interfaces[j].Decl.Name })
	sort.Slice(dp.Enums, func(i, j int) bool { return dp.Enums[i].Decl.Name < dp.Enums[j].Decl.Name })
	sort.Slice(dp.Structs, func(i, j int) bool { return dp.Structs[i].Decl.Name < dp.Structs[j].Decl.Name })

	for i := range dp.Structs {
		structMap[dp.Structs[i].Decl.Name] = &dp.Structs[i]
	}
	for i := range dp.Enums {
		enumMap[dp.Enums[i].Decl.Name] = &dp.Enums[i]
	}

	for _, f := range parsed {
		lines := fileLines[f.Path]
		for _, fn := range f.Funcs {
			if fn.Recv != nil {
				recvBase, short := docMethodShortName(fn)
				if !includePrivate && !isDocExported(short) {
					continue
				}
				df := docFunc{Decl: fn, Comment: extractLeadingComment(lines, fn.Span.Line)}
				if ds, ok := structMap[recvBase]; ok {
					ds.Methods = append(ds.Methods, df)
				} else if de, ok := enumMap[recvBase]; ok {
					de.Methods = append(de.Methods, df)
				} else {
					// Keep orphaned methods (e.g. single-file doc whose receiver type lives in a sibling file).
					dp.Funcs = append(dp.Funcs, df)
				}
				continue
			}
			if !includePrivate && !isDocExported(fn.Name) {
				continue
			}
			dp.Funcs = append(dp.Funcs, docFunc{Decl: fn, Comment: extractLeadingComment(lines, fn.Span.Line)})
		}
	}
	sort.Slice(dp.Funcs, func(i, j int) bool { return dp.Funcs[i].Decl.Name < dp.Funcs[j].Decl.Name })
	for i := range dp.Structs {
		sort.Slice(dp.Structs[i].Methods, func(a, b int) bool {
			return dp.Structs[i].Methods[a].Decl.Name < dp.Structs[i].Methods[b].Decl.Name
		})
	}
	for i := range dp.Enums {
		sort.Slice(dp.Enums[i].Methods, func(a, b int) bool {
			return dp.Enums[i].Methods[a].Decl.Name < dp.Enums[i].Methods[b].Decl.Name
		})
	}

	if format == "md" {
		return renderDocMarkdown(dp), nil
	}
	return renderDocText(dp), nil
}

func docFormatTypeParams(tps []string, bounds []TypeParamBound) string {
	if len(tps) == 0 {
		return ""
	}
	bmap := map[string][]string{}
	for _, b := range bounds {
		var bs []string
		for _, tr := range b.Bounds {
			bs = append(bs, formatTypeRef(tr))
		}
		bmap[b.Param] = bs
	}
	var parts []string
	for _, tp := range tps {
		if bs := bmap[tp]; len(bs) > 0 {
			parts = append(parts, tp+": "+strings.Join(bs, " + "))
		} else {
			parts = append(parts, tp)
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func docFormatParam(p Param) string {
	var parts []string
	if p.Ghost {
		parts = append(parts, "ghost")
	}
	if p.Secret {
		parts = append(parts, "@secret")
	}
	if p.Mode == ModeMut {
		parts = append(parts, "mut")
	}
	parts = append(parts, p.Name, formatTypeRef(p.Type))
	return strings.Join(parts, " ")
}

func docFormatFnSig(fn *FnDecl) string {
	var b strings.Builder
	if fn.Attr != "" {
		fmt.Fprintf(&b, "@%s ", fn.Attr)
	}
	if fn.Ghost && !fn.IsLemma {
		b.WriteString("ghost ")
	}
	if fn.ExternABI != "" {
		fmt.Fprintf(&b, "extern %q ", fn.ExternABI)
	}
	if fn.IsLemma {
		b.WriteString("lemma ")
	} else {
		b.WriteString("func ")
	}
	startIdx := 0
	if fn.Recv != nil {
		b.WriteString("(")
		b.WriteString(docFormatParam(*fn.Recv))
		b.WriteString(") ")
		_, short := docMethodShortName(fn)
		b.WriteString(short)
		startIdx = 1
	} else {
		b.WriteString(fn.Name)
	}
	b.WriteString(docFormatTypeParams(fn.TypeParams, fn.TypeParamBounds))
	b.WriteString("(")
	var ps []string
	for i := startIdx; i < len(fn.Params); i++ {
		ps = append(ps, docFormatParam(fn.Params[i]))
	}
	b.WriteString(strings.Join(ps, ", "))
	b.WriteString(")")
	if len(fn.RetTypes) > 1 {
		var rs []string
		for i, rt := range fn.RetTypes {
			s := formatTypeRef(rt)
			if i < len(fn.RetSecret) && fn.RetSecret[i] {
				s = "@secret " + s
			}
			rs = append(rs, s)
		}
		b.WriteString(" (" + strings.Join(rs, ", ") + ")")
	} else if fn.RetType.Name != "" {
		s := formatTypeRef(fn.RetType)
		if len(fn.RetSecret) > 0 && fn.RetSecret[0] {
			s = "@secret " + s
		}
		b.WriteString(" " + s)
	}
	return b.String()
}

func docFormatContracts(cts []Contract) []string {
	var out []string
	for _, ct := range cts {
		switch ct.Kind {
		case "nopanic":
			out = append(out, "nopanic")
		case "nopanic_if":
			out = append(out, "nopanic if "+claimOf(ct.Expr))
		default:
			if ct.Expr != nil {
				out = append(out, ct.Kind+" "+claimOf(ct.Expr))
			} else {
				out = append(out, ct.Kind)
			}
		}
	}
	return out
}

func docFormatConst(cd *ConstDecl) string {
	var b strings.Builder
	b.WriteString("const " + cd.Name)
	if cd.Type != nil {
		b.WriteString(" " + formatTypeRef(*cd.Type))
	}
	if cd.Init != nil {
		b.WriteString(" = " + claimOf(cd.Init))
	}
	return b.String()
}

func docFormatInterface(id *InterfaceDecl) string {
	var b strings.Builder
	if id.IsSend {
		b.WriteString("// Send\n")
	}
	fmt.Fprintf(&b, "type %s interface {\n", id.Name)
	for _, m := range id.Methods {
		b.WriteString("    ")
		if m.Pure {
			b.WriteString("@pure ")
		}
		b.WriteString(m.Name + "(")
		var ps []string
		for _, p := range m.Params {
			ps = append(ps, docFormatParam(p))
		}
		b.WriteString(strings.Join(ps, ", ") + ")")
		if len(m.RetTypes) > 1 {
			var rs []string
			for _, rt := range m.RetTypes {
				rs = append(rs, formatTypeRef(rt))
			}
			b.WriteString(" (" + strings.Join(rs, ", ") + ")")
		} else if m.RetType.Name != "" {
			b.WriteString(" " + formatTypeRef(m.RetType))
		}
		if m.NoPanic {
			b.WriteString(" nopanic")
		}
		for _, cl := range docFormatContracts(m.Contracts) {
			b.WriteString("\n        " + cl)
		}
		b.WriteString("\n")
	}
	b.WriteString("}")
	return b.String()
}

func docFormatEnum(ed *EnumDecl) string {
	var b strings.Builder
	if len(ed.Derives) > 0 {
		fmt.Fprintf(&b, "@derive(%s)\n", strings.Join(ed.Derives, ", "))
	}
	fmt.Fprintf(&b, "type %s%s enum {\n", ed.Name, docFormatTypeParams(ed.TypeParams, ed.TypeParamBounds))
	for _, v := range ed.Variants {
		if v.HasType {
			fmt.Fprintf(&b, "    %s(%s)\n", v.Name, formatTypeRef(v.Type))
		} else {
			fmt.Fprintf(&b, "    %s\n", v.Name)
		}
	}
	b.WriteString("}")
	return b.String()
}

func docFormatStruct(sd *StructDecl) string {
	var b strings.Builder
	if len(sd.Derives) > 0 {
		fmt.Fprintf(&b, "@derive(%s)\n", strings.Join(sd.Derives, ", "))
	}
	fmt.Fprintf(&b, "type %s%s struct {\n", sd.Name, docFormatTypeParams(sd.TypeParams, sd.TypeParamBounds))
	for _, fld := range sd.Fields {
		b.WriteString("    ")
		if fld.Secret {
			b.WriteString("@secret ")
		}
		fmt.Fprintf(&b, "%s %s\n", fld.Name, formatTypeRef(fld.Type))
	}
	b.WriteString("}")
	for _, inv := range sd.Invariants {
		binder := inv.Binder
		if binder == "" {
			binder = "self"
		}
		fmt.Fprintf(&b, " invariant (%s) %s", binder, claimOf(inv.Expr))
	}
	return b.String()
}

func renderDocMarkdown(dp *docPackage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Package `%s`\n\n", dp.Name)
	if dp.ImportPath != "" {
		fmt.Fprintf(&b, "```aion\nimport %q\n```\n\n", dp.ImportPath)
	}
	if dp.PkgComment != "" {
		b.WriteString(dp.PkgComment + "\n\n")
	}
	if len(dp.Consts) > 0 {
		b.WriteString("## Constants\n\n")
		for _, c := range dp.Consts {
			fmt.Fprintf(&b, "```aion\n%s\n```\n", docFormatConst(c.Decl))
			if c.Comment != "" {
				b.WriteString("\n" + c.Comment + "\n")
			}
			b.WriteString("\n")
		}
	}
	if len(dp.Interfaces) > 0 {
		b.WriteString("## Interfaces\n\n")
		for _, it := range dp.Interfaces {
			if it.Decl.IsSend {
				fmt.Fprintf(&b, "### `type %s` (`Send`)\n\n", it.Decl.Name)
			} else {
				fmt.Fprintf(&b, "### `type %s`\n\n", it.Decl.Name)
			}
			if it.Comment != "" {
				b.WriteString(it.Comment + "\n\n")
			}
			fmt.Fprintf(&b, "```aion\n%s\n```\n\n", docFormatInterface(it.Decl))
		}
	}
	if len(dp.Enums) > 0 {
		b.WriteString("## Enums\n\n")
		for _, en := range dp.Enums {
			fmt.Fprintf(&b, "### `type %s`\n\n", en.Decl.Name)
			if en.Comment != "" {
				b.WriteString(en.Comment + "\n\n")
			}
			fmt.Fprintf(&b, "```aion\n%s\n```\n\n", docFormatEnum(en.Decl))
			for _, m := range en.Methods {
				writeDocFnMarkdown(&b, m, "####")
			}
		}
	}
	if len(dp.Structs) > 0 {
		b.WriteString("## Types\n\n")
		for _, st := range dp.Structs {
			fmt.Fprintf(&b, "### `type %s`\n\n", st.Decl.Name)
			if st.Comment != "" {
				b.WriteString(st.Comment + "\n\n")
			}
			fmt.Fprintf(&b, "```aion\n%s\n```\n\n", docFormatStruct(st.Decl))
			for _, m := range st.Methods {
				writeDocFnMarkdown(&b, m, "####")
			}
		}
	}
	if len(dp.Funcs) > 0 {
		b.WriteString("## Functions\n\n")
		for _, fn := range dp.Funcs {
			writeDocFnMarkdown(&b, fn, "###")
		}
	}
	return b.String()
}

func writeDocFnMarkdown(b *strings.Builder, df docFunc, heading string) {
	sig := docFormatFnSig(df.Decl)
	cts := docFormatContracts(df.Decl.Contracts)
	fmt.Fprintf(b, "%s `%s`\n\n", heading, df.Decl.Name)
	b.WriteString("```aion\n" + sig)
	for _, cl := range cts {
		b.WriteString("\n    " + cl)
	}
	b.WriteString("\n```\n")
	if df.Comment != "" {
		b.WriteString("\n" + df.Comment + "\n")
	}
	b.WriteString("\n")
}

func renderDocText(dp *docPackage) string {
	var b strings.Builder
	if dp.ImportPath != "" {
		fmt.Fprintf(&b, "package %s // import %q\n", dp.Name, dp.ImportPath)
	} else {
		fmt.Fprintf(&b, "package %s\n", dp.Name)
	}
	if dp.PkgComment != "" {
		b.WriteString("\n")
		for _, ln := range strings.Split(dp.PkgComment, "\n") {
			b.WriteString("    " + ln + "\n")
		}
	}
	if len(dp.Consts) > 0 {
		b.WriteString("\nCONSTANTS\n\n")
		for _, c := range dp.Consts {
			b.WriteString(docFormatConst(c.Decl) + "\n")
			if c.Comment != "" {
				for _, ln := range strings.Split(c.Comment, "\n") {
					b.WriteString("    " + ln + "\n")
				}
			}
			b.WriteString("\n")
		}
	}
	if len(dp.Interfaces) > 0 {
		b.WriteString("\nINTERFACES\n\n")
		for _, it := range dp.Interfaces {
			b.WriteString(docFormatInterface(it.Decl) + "\n")
			if it.Comment != "" {
				for _, ln := range strings.Split(it.Comment, "\n") {
					b.WriteString("    " + ln + "\n")
				}
			}
			b.WriteString("\n")
		}
	}
	if len(dp.Enums) > 0 {
		b.WriteString("\nENUMS\n\n")
		for _, en := range dp.Enums {
			b.WriteString(docFormatEnum(en.Decl) + "\n")
			if en.Comment != "" {
				for _, ln := range strings.Split(en.Comment, "\n") {
					b.WriteString("    " + ln + "\n")
				}
			}
			b.WriteString("\n")
			for _, m := range en.Methods {
				writeDocFnText(&b, m)
			}
		}
	}
	if len(dp.Structs) > 0 {
		b.WriteString("\nTYPES\n\n")
		for _, st := range dp.Structs {
			b.WriteString(docFormatStruct(st.Decl) + "\n")
			if st.Comment != "" {
				for _, ln := range strings.Split(st.Comment, "\n") {
					b.WriteString("    " + ln + "\n")
				}
			}
			b.WriteString("\n")
			for _, m := range st.Methods {
				writeDocFnText(&b, m)
			}
		}
	}
	if len(dp.Funcs) > 0 {
		b.WriteString("\nFUNCTIONS\n\n")
		for _, fn := range dp.Funcs {
			writeDocFnText(&b, fn)
		}
	}
	return b.String()
}

func writeDocFnText(b *strings.Builder, df docFunc) {
	b.WriteString(docFormatFnSig(df.Decl) + "\n")
	for _, cl := range docFormatContracts(df.Decl.Contracts) {
		b.WriteString("    " + cl + "\n")
	}
	if df.Comment != "" {
		for _, ln := range strings.Split(df.Comment, "\n") {
			b.WriteString("    " + ln + "\n")
		}
	}
	b.WriteString("\n")
}
