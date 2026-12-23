package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Rename applies its edits to a copy of the workspace first. The edits are
// sent only if every name still means what it meant before; else rename says why not.

var fixedWords = wordSet(`
	package import const type struct enum interface invariant func fn lemma pure ghost extern
	requires ensures preserves decreases nopanic if else while for in let var return switch case
	default match break continue defer region with mut borrow sink move scoped forall exists where
	true false nil iota any comparable secret assert assume
	old unchanged has ite owns reads ownsAll readsAll view unfold fold result
	Slice Map Ref Chan Mutex Func Cap OS Dir Net Clock Rand Spawn IO
	append args_get args_len bytes_to_str cap cos csprng_bytes declassify exp is_nil len log make
	new pow print println proof_assert push rsqrt sin sqrt i64_to_str sha256_hex`)

// Aion names reach the generated C unchanged, so C's own words are unusable.
var cWords = wordSet(`
	auto char do double enum extern float goto inline int long register restrict short signed
	sizeof static struct typedef union unsigned void volatile bool asm typeof main
	NULL EOF errno stdin stdout stderr assert offsetof va_arg va_start va_end isnan isinf isfinite
	signbit INFINITY NAN HUGE_VAL CHAR_BIT complex I unix linux`)

var builtinFamily = regexp.MustCompile(
	`^(chan|mutex|map|str|file|dir|tcp|net|thread|slice|make|sig|env|print|wrap|ed25519|f32|f64|aion|Aion)_|^Aion|^__|__s[0-9]+$|_(MAX|MIN)$`)

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// badNewName says why name cannot be given to anything, or returns "".
func (ws *LSPWorkspace) badNewName(name string) string {
	toks := lex(name)
	if len(toks) == 0 || toks[0].Kind != TokIdent || toks[0].Text != name || (len(toks) > 1 && toks[1].Kind != TokEOF) {
		return fmt.Sprintf("%q is not a valid name", name)
	}
	switch {
	case name == "_":
		return "`_` discards a value and cannot be used as a name"
	case fixedWords[name] || ws.builtins[name] != nil || ws.capTypes[name] != nil || builtinFamily.MatchString(name):
		return fmt.Sprintf("%q is reserved by Aion", name)
	case cWords[name]:
		return fmt.Sprintf("%q is reserved in the C code that Aion generates", name)
	}
	return ""
}

// view is one state of the workspace in which names can be compared.
type renameView struct {
	s    *LSPServer
	ws   *LSPWorkspace
	sees map[string]map[string]bool // package key -> keys of packages compiled with it
}

func newRenameView(s *LSPServer, docs map[string]*LSPDoc) *renameView {
	ws := &LSPWorkspace{
		rootDir: s.ws.rootDir, docs: docs, pkgs: map[string]*LSPPackage{}, filePkg: map[string]string{},
		builtins: s.ws.builtins, capTypes: s.ws.capTypes, capMeths: s.ws.capMeths,
	}
	// Linking an import may load more files, whose own imports need linking too.
	for n := -1; n != len(ws.docs); {
		n = len(ws.docs)
		ws.rebuildAllPackagesLocked()
	}
	return &renameView{s: &LSPServer{ws: ws}, ws: ws, sees: ws.compiledTogether()}
}

// compiledTogether gives, per package, the packages whose names it can use:
// itself, the files a test file tests, and all direct and indirect imports.
func (ws *LSPWorkspace) compiledTogether() map[string]map[string]bool {
	sees := make(map[string]map[string]bool, len(ws.pkgs))
	for key, pkg := range ws.pkgs {
		set := map[string]bool{}
		var walk func(p *LSPPackage)
		walk = func(p *LSPPackage) {
			if set[p.Key] {
				return
			}
			set[p.Key] = true
			for _, d := range p.Files {
				own, _ := pkgKeyForDoc(d)
				set[own] = true
			}
			for _, dep := range p.ImportsByName {
				walk(dep)
			}
		}
		walk(pkg)
		sees[key] = set
	}
	return sees
}

// declares tells if a type or interface of p has a method of this name.
func (p *LSPPackage) declares(method string) bool {
	for nm := range p.IfaceMethods {
		if strings.HasSuffix(nm, "."+method) {
			return true
		}
	}
	for nm := range p.Funcs {
		if strings.HasSuffix(nm, "."+method) {
			return true
		}
	}
	return false
}

// docsAroundLocked copies the files that a rename of something declared in the
// package key can touch, with everything they import. A method (empty for other
// names) ties packages together through the interfaces and types that have it.
func (ws *LSPWorkspace) docsAroundLocked(key, method string) map[string]*LSPDoc {
	sees := ws.compiledTogether()
	need := map[string]bool{key: true}
	add := func(set map[string]bool) {
		for k := range set {
			need[k] = true
		}
	}
	for todo := []string{key}; len(todo) > 0; todo = todo[1:] {
		for _, set := range sees {
			if !set[todo[0]] {
				continue
			}
			for k := range set {
				if p := ws.pkgs[k]; method != "" && !need[k] && p != nil && p.declares(method) {
					todo = append(todo, k)
				}
			}
			add(set)
		}
	}
	// A directory is always loaded whole.
	dirs := map[string]bool{}
	for n := -1; n != len(dirs); {
		n = len(dirs)
		for p, d := range ws.docs {
			own, _ := pkgKeyForDoc(d)
			unread := method != "" && d.ParseDiag != nil && d.mentions(method)
			if need[own] || unread || dirs[filepath.Dir(p)] {
				dirs[filepath.Dir(p)] = true
				add(sees[own])
			}
		}
	}
	out := map[string]*LSPDoc{}
	for p, d := range ws.docs {
		if dirs[filepath.Dir(p)] {
			c := *d
			out[p] = &c
		}
	}
	return out
}

func (d *LSPDoc) mentions(name string) bool {
	for _, t := range d.Toks.list {
		if t.Kind == TokIdent && t.Text == name {
			return true
		}
	}
	return false
}

func copyDocs(docs map[string]*LSPDoc) map[string]*LSPDoc {
	out := make(map[string]*LSPDoc, len(docs))
	for p, d := range docs {
		c := *d
		out[p] = &c
	}
	return out
}

// declarations maps each symbol to the tokens that declare it.
func (v *renameView) declarations() map[string][]string {
	out := map[string][]string{}
	for p, d := range v.ws.docs {
		if d.Analysis == nil {
			continue
		}
		for _, o := range d.Analysis.Occs {
			if i, ok := d.Toks.at(o.Span); ok && o.IsDecl {
				out[o.SymID] = append(out[o.SymID], fmt.Sprintf("%s#%d", p, i))
			}
		}
	}
	for _, at := range out {
		sort.Strings(at)
	}
	return out
}

// meanings gives, per token of d, what the token refers to. It names the
// declaration by token number, which a rename does not change.
func (v *renameView) meanings(d *LSPDoc, decls map[string][]string) []string {
	out := make([]string, len(d.Toks.list))
	if d.Analysis == nil {
		return out
	}
	for _, o := range d.Analysis.Occs {
		i, ok := d.Toks.at(o.Span)
		if !ok {
			continue
		}
		switch at := decls[o.SymID]; {
		case len(at) > 0:
			out[i] = strings.Join(at, " ")
		case strings.HasPrefix(o.SymID, "local:"):
			out[i] = "result"
		default:
			out[i] = o.SymID
		}
	}
	return out
}

// implementations lists every {type, interface} pair that some package can use.
func (v *renameView) implementations() map[[2]string][2]*SymDef {
	out := map[[2]string][2]*SymDef{}
	together := map[[2]string]bool{}
	for _, set := range v.sees {
		for a := range set {
			for b := range set {
				together[[2]string{a, b}] = true
			}
		}
	}
	var structs, ifaces []*SymDef
	for _, pkg := range v.ws.pkgs {
		for _, sd := range pkg.Structs {
			structs = append(structs, sd)
		}
		for _, id := range pkg.Interfaces {
			ifaces = append(ifaces, id)
		}
	}
	for _, id := range ifaces {
		for _, sd := range structs {
			key := [2]string{sd.ID, id.ID}
			if _, done := out[key]; !done && together[[2]string{symPkgKey(sd.ID), symPkgKey(id.ID)}] && v.s.structSatisfiesInterfaceLocked(sd, id) {
				out[key] = [2]*SymDef{sd, id}
			}
		}
	}
	return out
}

func symPkgKey(id string) string {
	id = strings.TrimPrefix(id, "pkg:")
	if i := strings.IndexByte(id, '#'); i >= 0 {
		return id[:i]
	}
	return ""
}

// renameGroup is target plus the methods that must keep the same name because
// a type implements an interface through them.
func (v *renameView) renameGroup(target *SymDef) map[string]*SymDef {
	group := map[string]*SymDef{target.ID: target}
	if target.Kind != SymMethod && target.Kind != SymIfaceMethod {
		return group
	}
	impls := v.implementations()
	for grew := true; grew; {
		grew = false
		for _, pair := range impls {
			sp, ip := v.ws.pkgs[symPkgKey(pair[0].ID)], v.ws.pkgs[symPkgKey(pair[1].ID)]
			if sp == nil || ip == nil {
				continue
			}
			m, im := sp.lookupMethod(pair[0].Name, target.Name), ip.IfaceMethods[pair[1].Name+"."+target.Name]
			if m == nil || im == nil || (group[m.ID] == nil) == (group[im.ID] == nil) {
				continue
			}
			group[m.ID], group[im.ID] = m, im
			grew = true
		}
	}
	return group
}

// scopeOf lists the files where target can be named, and for a local the lines.
func (v *renameView) scopeOf(doc *LSPDoc, group map[string]*SymDef) (docs []*LSPDoc, from, to int) {
	from, to = 1, 1<<30
	for id, def := range group {
		if def.Kind == SymLocal {
			if ast := doc.AST; ast != nil {
				for _, fn := range ast.Funcs {
					if fn.Span.Line <= def.Span.Line && def.Span.Line <= fn.EndSpan.Line {
						from, to = fn.Span.Line, fn.EndSpan.Line
					}
				}
			}
			return []*LSPDoc{doc}, from, to
		}
		for _, d := range v.ws.docs {
			own, _ := pkgKeyForDoc(d)
			if v.sees[own][symPkgKey(id)] {
				docs = append(docs, d)
			}
		}
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].Path < docs[j].Path })
	uniq := docs[:0]
	for i, d := range docs {
		if i == 0 || docs[i-1] != d {
			uniq = append(uniq, d)
		}
	}
	return uniq, from, to
}

func (v *renameView) place(d *LSPDoc, sp Span) string {
	p := d.Path
	if rel, err := filepath.Rel(v.ws.rootDir, p); v.ws.rootDir != "" && err == nil && !strings.HasPrefix(rel, "..") {
		p = rel
	}
	return fmt.Sprintf("%s:%d:%d", p, sp.Line, sp.Col)
}

// unknownUse finds a token spelled like one of names that the index could not
// tie to a declaration, so nobody can say whether it must be renamed.
func (v *renameView) unknownUse(d *LSPDoc, known []string, from, to int, names ...string) string {
	for i, t := range d.Toks.list {
		if t.Kind != TokIdent || known[i] != "" || t.Span.Line < from || t.Span.Line > to {
			continue
		}
		if i > 0 && (d.Toks.list[i-1].Text == "package" || d.Toks.list[i-1].Text == "region") {
			continue
		}
		for _, nm := range names {
			if t.Text == nm {
				return fmt.Sprintf("cannot tell what %q at %s refers to", nm, v.place(d, t.Span))
			}
		}
	}
	return ""
}

// clash says why newName is already taken next to def, or returns "".
func (v *renameView) clash(def *SymDef, newName string) string {
	key := symPkgKey(def.ID)
	taken := func(what string) string { return fmt.Sprintf("%s %q already exists", what, newName) }
	for _, pkg := range v.ws.pkgs {
		if !v.sees[pkg.Key][key] && !(def.Kind == SymLocal && v.ws.filePkg[def.File] == pkg.Key) {
			continue
		}
		own := pkg.Key == key || pkg.Files[def.File] != nil
		if !own {
			continue // names of a package are its own
		}
		switch def.Kind {
		case SymField, SymMethod:
			for _, c := range []string{def.Container, "Ref_" + def.Container} {
				if pkg.Fields[c+"."+newName] != nil || pkg.Funcs[c+"."+newName] != nil {
					return taken("a field or method")
				}
			}
			if pkg.lookupField(def.Container, newName) != nil || pkg.lookupMethod(def.Container, newName) != nil {
				return taken("a field or method")
			}
		case SymVariant:
			if pkg.lookupVariant(def.Container, newName) != nil {
				return taken("a variant")
			}
		case SymIfaceMethod:
			if pkg.lookupIfaceMethod(def.Container, newName) != nil {
				return taken("a method")
			}
		case SymLocal:
			if pkg.ImportsByName[newName] != nil || pkg.ImportDirs[newName] != "" {
				return taken("an import named")
			}
			if pkg.lookupType(newName) != nil {
				return taken("a type named")
			}
		default:
			if pkg.ImportsByName[newName] != nil || pkg.ImportDirs[newName] != "" {
				return taken("an import named")
			}
			if pkg.Funcs[newName] != nil || pkg.Consts[newName] != nil {
				return taken("a declaration named")
			}
			if pkg.lookupType(newName) != nil {
				return taken("a type named")
			}
		}
	}
	return ""
}

func isImplicitSym(id string) bool {
	for _, p := range []string{"builtin:", "cap:", "capmethod:", "import:", "prelude:"} {
		if strings.HasPrefix(id, p) {
			return true
		}
	}
	return false
}

// renameTarget finds what is at pos and says why it cannot be renamed, if so.
func (s *LSPServer) renameTarget(doc *LSPDoc, pos LSPPosition) (*SymOcc, *SymDef, string) {
	if doc.ParseDiag != nil {
		return nil, nil, fmt.Sprintf("cannot rename while the file has a syntax error (line %d: %s)", doc.ParseDiag.Span.Line, doc.ParseDiag.Message)
	}
	occ := findOccAt(doc, pos)
	if occ == nil {
		return nil, nil, "there is no name to rename here"
	}
	def := s.resolveSymDefLocked(doc, occ.SymID)
	switch {
	case isImplicitSym(occ.SymID) || def == nil || def.File == "":
		return nil, nil, fmt.Sprintf("%q is not declared in this program", occ.Name)
	case def.Derived:
		return nil, nil, fmt.Sprintf("%q is generated by @derive and has a fixed name", def.Name)
	case def.Kind == SymLocal && def.Name == "result" && !isDeclaredLocal(doc, def.ID):
		return nil, nil, "`result` is the returned value and has a fixed name"
	case def.Kind == SymFunc && def.Name == "main":
		return nil, nil, "`main` is where the program starts and has a fixed name"
	case def.FnDecl != nil && def.FnDecl.ExternABI != "":
		return nil, nil, fmt.Sprintf("%q is an extern function: its name is fixed by the library", def.Name)
	case def.Kind != SymLocal && s.ws.rootDir != "" && !strings.HasPrefix(def.File, strings.TrimSuffix(s.ws.rootDir, "/")+"/"):
		return nil, nil, fmt.Sprintf("%q is declared outside this workspace, in %s", def.Name, def.File)
	}
	if why := s.derivedJsonRenameBlockLocked(def); why != "" {
		return nil, nil, why
	}
	return occ, def, ""
}

// derivedJsonRenameBlockLocked refuses renaming a `@derive(Json)` struct or enum
// while any file in the workspace references its generated `<T>_from_json` function.
func (s *LSPServer) derivedJsonRenameBlockLocked(def *SymDef) string {
	hasDerivedJson := (def.Kind == SymStruct && def.StructDecl != nil && slices.Contains(def.StructDecl.Derives, "Json")) ||
		(def.Kind == SymEnum && def.EnumDecl != nil && slices.Contains(def.EnumDecl.Derives, "Json"))
	if !hasDerivedJson {
		return ""
	}
	pkgKey := symPkgKey(def.ID)
	fjName := def.Name + "_from_json"
	fjID := fmt.Sprintf("pkg:%s#func:%s", pkgKey, fjName)
	if pkg := s.ws.pkgs[pkgKey]; pkg != nil {
		if fjDef := pkg.Defs[fjID]; fjDef == nil || !fjDef.Derived {
			return ""
		}
	}
	for _, d := range s.ws.docs {
		if d.Analysis == nil {
			continue
		}
		for _, o := range d.Analysis.Occs {
			if o.SymID == fjID {
				return fmt.Sprintf("cannot rename %q while @derive(Json) function %q is referenced at %s:%d", def.Name, fjName, filepath.Base(d.Path), o.Span.Line)
			}
		}
	}
	return ""
}

func isDeclaredLocal(doc *LSPDoc, id string) bool {
	for _, o := range doc.Analysis.Occs {
		if o.SymID == id && o.IsDecl {
			return true
		}
	}
	return false
}

// mayUse tells, from its words alone, if broken file d belongs to the package
// of home or imports it.
func mayUse(d, home *LSPDoc) bool {
	dir := filepath.Dir(home.Path)
	key, _ := pkgKeyForDoc(d)
	homeKey, homeName := pkgKeyForDoc(home)
	if key == homeKey || (filepath.Dir(d.Path) == dir && isTestFile(d.Path) && homeName != "main") {
		return true
	}
	for i, t := range d.Toks.list {
		if i > 0 && t.Kind == TokString && filepath.Base(strings.Trim(t.Text, `"`)) == filepath.Base(dir) {
			return true
		}
	}
	return false
}

// refreshFromDiskLocked brings every file that is not open up to date.
func (ws *LSPWorkspace) refreshFromDiskLocked() {
	stale := false
	for _, p := range aoFilesUnder(ws.rootDir) {
		old := ws.docs[p]
		stale = ws.loadDocFromDiskLocked(p) != old || stale
	}
	for p, d := range ws.docs {
		if d.Open {
			continue
		}
		now := ws.loadDocFromDiskLocked(p)
		if now == nil {
			delete(ws.docs, p)
		}
		stale = stale || now != d
	}
	if stale {
		ws.rebuildAllPackagesLocked()
	}
}

// rename returns the edits that give the name at pos a new spelling, or the
// reason why that would change the program.
func (s *LSPServer) rename(uri string, pos LSPPosition, newName string) (*LSPWorkspaceEdit, string) {
	doc, _ := s.getDocAndPkg(uri)
	if doc == nil {
		return nil, "the file is not part of this workspace"
	}
	s.ws.mu.Lock()
	s.ws.refreshFromDiskLocked()
	doc = s.ws.docs[doc.Path]
	if doc == nil {
		s.ws.mu.Unlock()
		return nil, "the file is not part of this workspace"
	}
	_, target, why := s.renameTarget(doc, pos)
	if why != "" {
		s.ws.mu.Unlock()
		return nil, why
	}
	home := s.ws.docs[target.File]
	if home == nil {
		home = doc
	}
	homeKey, _ := pkgKeyForDoc(home)
	method := ""
	if target.Kind == SymMethod || target.Kind == SymIfaceMethod {
		method = target.Name
	}
	before := newRenameView(s, s.ws.docsAroundLocked(homeKey, method))
	s.ws.mu.Unlock()

	doc = before.ws.docs[doc.Path]
	if doc == nil {
		return nil, "the file is not part of this workspace"
	}
	occ, target, why := before.s.renameTarget(doc, pos)
	if why != "" {
		return nil, why
	}
	if why := before.ws.badNewName(newName); why != "" {
		return nil, why
	}
	oldName := occ.Name
	if newName == oldName {
		return &LSPWorkspaceEdit{Changes: map[string][]LSPTextEdit{}}, ""
	}

	group := before.renameGroup(target)
	for _, def := range group {
		if _, _, why := before.s.renameTargetDef(def); why != "" {
			return nil, why
		}
		if why := before.clash(def, newName); why != "" {
			return nil, why
		}
		if def.Kind == SymFunc && isTestFile(def.File) && isTestName(oldName) != isTestName(newName) {
			return nil, fmt.Sprintf("only functions named test_* or Test* run as tests; %q and %q differ in that", oldName, newName)
		}
		// Refuse renaming a @derive(Json) type while derived `<T>_from_json` is referenced.
		if hasDerivedJson := (def.Kind == SymStruct && def.StructDecl != nil && slices.Contains(def.StructDecl.Derives, "Json")) ||
			(def.Kind == SymEnum && def.EnumDecl != nil && slices.Contains(def.EnumDecl.Derives, "Json")); hasDerivedJson {
			fjName := def.Name + "_from_json"
			fjID := fmt.Sprintf("pkg:%s#func:%s", symPkgKey(def.ID), fjName)
			for _, d := range before.ws.docs {
				if d.Analysis == nil {
					continue
				}
				for _, o := range d.Analysis.Occs {
					if o.SymID == fjID {
						return nil, fmt.Sprintf("cannot rename %q while @derive(Json) function %q is referenced at %s", def.Name, fjName, before.place(d, o.Span))
					}
				}
			}
		}
	}

	docs, from, to := before.scopeOf(doc, group)
	homes := []*LSPDoc{home}
	for _, def := range group {
		if h := before.ws.docs[def.File]; h != nil {
			homes = append(homes, h)
		}
	}
	for _, d := range before.ws.docs {
		if target.Kind == SymLocal || d.ParseDiag == nil || !d.mentions(oldName) {
			continue
		}
		for _, h := range homes {
			if mayUse(d, h) {
				return nil, fmt.Sprintf("%s has a syntax error and may use %q", before.place(d, d.ParseDiag.Span), oldName)
			}
		}
	}

	decls := before.declarations()
	for id := range group {
		if len(decls[id]) > 1 {
			return nil, fmt.Sprintf("%q is declared more than once", oldName)
		}
	}
	edits := map[string][]LSPTextEdit{}
	after := copyDocs(before.ws.docs)
	for _, d := range docs {
		if why := before.unknownUse(d, before.meanings(d, decls), from, to, oldName, newName); why != "" {
			return nil, why
		}
		var at []int
		own, _ := pkgKeyForDoc(d)
		for _, o := range d.Analysis.Occs {
			if i, ok := d.Toks.at(o.Span); ok && group[o.SymID] != nil {
				if k := group[o.SymID].Kind; k != SymLocal && k != SymVariant && isPublic(oldName) && !isPublic(newName) && own != symPkgKey(o.SymID) && !before.ws.testsPackage(d, symPkgKey(o.SymID)) {
					return nil, fmt.Sprintf("%s uses it from another package, so the name must start with a capital letter", before.place(d, o.Span))
				}
				at = append(at, i)
			}
		}
		if len(at) == 0 {
			continue
		}
		sort.Ints(at)
		lines := append([]string{}, d.Lines...)
		for k := len(at) - 1; k >= 0; k-- {
			sp := d.Toks.list[at[k]].Span
			line := lines[sp.Line-1]
			end := sp.Col - 1 + len(oldName)
			if end > len(line) || line[sp.Col-1:end] != oldName {
				return nil, fmt.Sprintf("cannot tell what is at %s", before.place(d, sp))
			}
			lines[sp.Line-1] = line[:sp.Col-1] + newName + line[end:]
			sp.EndCol = end + 1
			edits[d.URI] = append(edits[d.URI], LSPTextEdit{Range: spanToLSPRange(d.Lines, sp), NewText: newName})
		}
		c := after[d.Path]
		c.Open = true // the checker must read this text, not the file
		before.ws.parseAndUpdateDocLocked(c, strings.Join(lines, "\n"))
		if c.ParseDiag != nil {
			return nil, fmt.Sprintf("the result would not parse: %s", c.ParseDiag.Message)
		}
	}

	if why := before.sameProgram(newRenameView(s, after), docs, edits, oldName, newName); why != "" {
		return nil, why
	}
	return &LSPWorkspaceEdit{Changes: edits}, ""
}

// renameTargetDef applies the rules of renameTarget to a declaration.
func (s *LSPServer) renameTargetDef(def *SymDef) (*SymOcc, *SymDef, string) {
	if def.Kind != SymLocal && s.ws.rootDir != "" && !strings.HasPrefix(def.File, strings.TrimSuffix(s.ws.rootDir, "/")+"/") {
		return nil, nil, fmt.Sprintf("%q is also declared outside this workspace, in %s", def.Name, def.File)
	}
	return nil, def, ""
}

// sameProgram says how the edited workspace differs in meaning, or returns "".
func (v *renameView) sameProgram(after *renameView, scope []*LSPDoc, edits map[string][]LSPTextEdit, oldName, newName string) string {
	was, is := v.declarations(), after.declarations()
	for p, d := range v.ws.docs {
		e := after.ws.docs[p]
		if e == nil || len(e.Toks.list) != len(d.Toks.list) {
			return fmt.Sprintf("the result would change %s", p)
		}
		a, b := v.meanings(d, was), after.meanings(e, is)
		for i := range a {
			if a[i] != b[i] {
				return fmt.Sprintf("%q would refer to something else at %s", e.Toks.list[i].Text, v.place(d, d.Toks.list[i].Span))
			}
		}
	}
	kept := map[[2]string]bool{}
	names := func(m map[[2]string][2]*SymDef, w *renameView, decls map[string][]string) map[[2]string]bool {
		out := map[[2]string]bool{}
		for k := range m {
			out[[2]string{strings.Join(decls[k[0]], " "), strings.Join(decls[k[1]], " ")}] = true
		}
		return out
	}
	kept = names(after.implementations(), after, is)
	for pair := range names(v.implementations(), v, was) {
		if !kept[pair] {
			return "a type would no longer implement its interface"
		}
	}
	// One file per package is enough for files that only use the name.
	done := map[string]bool{}
	for _, d := range scope {
		own, _ := pkgKeyForDoc(d)
		if len(edits[d.URI]) == 0 && done[own] {
			continue
		}
		done[own] = true
		e := after.s.checkDocCertFree(after.ws.docs[d.Path])
		if e == nil {
			continue
		}
		if b := v.s.checkDocCertFree(d); b == nil || b.ErrorCode != e.ErrorCode || b.Span.Line != e.Span.Line {
			return fmt.Sprintf("the result would not compile: %s: %s", v.place(d, e.Span), e.withSourceNames().Message)
		}
	}
	return ""
}
