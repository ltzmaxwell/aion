package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type LSPServer struct {
	tr       *lspTransport
	ws       *LSPWorkspace
	shutdown bool
	diagOn   bool
}

func runLSPServer() int {
	srv := &LSPServer{
		tr:     newLSPTransport(os.Stdin, os.Stdout),
		ws:     newLSPWorkspace(""),
		diagOn: true,
	}
	return srv.Serve()
}

func (s *LSPServer) Serve() int {
	for {
		msg, err := s.tr.ReadMessage()
		if err != nil {
			if err == io.EOF {
				if s.shutdown {
					return 0
				}
				return 0
			}
			return 1
		}
		if msg.Method == "" {
			continue
		}
		if msg.Method == "exit" {
			if s.shutdown {
				return 0
			}
			return 1
		}
		s.handleMessage(msg)
	}
}

func (s *LSPServer) handleMessage(msg *rpcMessage) {
	isReq := len(msg.ID) > 0 && string(msg.ID) != "null"
	reply := func(res any, errCode int, errMsg string) {
		if !isReq {
			return
		}
		if errMsg != "" {
			_ = s.tr.WriteError(msg.ID, errCode, errMsg)
			return
		}
		_ = s.tr.WriteResponse(msg.ID, res)
	}

	switch msg.Method {
	case "initialize":
		res := s.handleInitialize(msg.Params)
		reply(res, 0, "")
	case "initialized":
		s.ws.IndexWorkspace()
	case "shutdown":
		s.shutdown = true
		reply(nil, 0, "")
	case "$/cancelRequest", "$/setTrace", "workspace/didChangeConfiguration":
		// ignored gracefully
	case "textDocument/didOpen":
		s.handleDidOpen(msg.Params)
	case "textDocument/didChange":
		s.handleDidChange(msg.Params)
	case "textDocument/didSave":
		s.handleDidSave(msg.Params)
	case "textDocument/didClose":
		s.handleDidClose(msg.Params)
	case "workspace/didChangeWatchedFiles":
		s.handleDidChangeWatchedFiles(msg.Params)
	case "textDocument/definition":
		reply(s.handleDefinition(msg.Params), 0, "")
	case "textDocument/typeDefinition":
		reply(s.handleTypeDefinition(msg.Params), 0, "")
	case "textDocument/implementation":
		reply(s.handleImplementation(msg.Params), 0, "")
	case "textDocument/references":
		reply(s.handleReferences(msg.Params), 0, "")
	case "textDocument/hover":
		reply(s.handleHover(msg.Params), 0, "")
	case "textDocument/documentSymbol":
		reply(s.handleDocumentSymbol(msg.Params), 0, "")
	case "workspace/symbol":
		reply(s.handleWorkspaceSymbol(msg.Params), 0, "")
	case "textDocument/documentHighlight":
		reply(s.handleDocumentHighlight(msg.Params), 0, "")
	case "textDocument/prepareCallHierarchy":
		reply(s.handlePrepareCallHierarchy(msg.Params), 0, "")
	case "callHierarchy/incomingCalls":
		reply(s.handleIncomingCalls(msg.Params), 0, "")
	case "callHierarchy/outgoingCalls":
		reply(s.handleOutgoingCalls(msg.Params), 0, "")
	case "textDocument/completion":
		reply(s.handleCompletion(msg.Params), 0, "")
	case "textDocument/signatureHelp":
		reply(s.handleSignatureHelp(msg.Params), 0, "")
	case "textDocument/inlayHint":
		reply(s.handleInlayHint(msg.Params), 0, "")
	case "textDocument/prepareRename":
		reply(s.handlePrepareRename(msg.Params), 0, "")
	case "textDocument/rename":
		reply(s.handleRename(msg.Params), 0, "")
	case "textDocument/foldingRange":
		reply(s.handleFoldingRange(msg.Params), 0, "")
	case "textDocument/codeLens":
		reply(s.handleCodeLens(msg.Params), 0, "")
	case "textDocument/codeAction":
		reply(s.handleCodeAction(msg.Params), 0, "")
	case "workspace/executeCommand":
		reply(s.handleExecuteCommand(msg.Params), 0, "")
	default:
		if isReq {
			reply(nil, -32601, fmt.Sprintf("method not supported: %s", msg.Method))
		}
	}
}

func (s *LSPServer) handleInitialize(raw json.RawMessage) map[string]any {
	var params struct {
		RootURI          string `json:"rootUri"`
		RootPath         string `json:"rootPath"`
		WorkspaceFolders []struct {
			URI  string `json:"uri"`
			Name string `json:"name"`
		} `json:"workspaceFolders"`
	}
	_ = json.Unmarshal(raw, &params)
	root := ""
	if len(params.WorkspaceFolders) > 0 && params.WorkspaceFolders[0].URI != "" {
		root = uriToPath(params.WorkspaceFolders[0].URI)
	} else if params.RootURI != "" {
		root = uriToPath(params.RootURI)
	} else if params.RootPath != "" {
		root = params.RootPath
	} else if wd, err := os.Getwd(); err == nil {
		root = wd
	}
	s.ws = newLSPWorkspace(root)

	return map[string]any{
		"capabilities": map[string]any{
			"textDocumentSync": map[string]any{
				"openClose": true,
				"change":    1, // Full document sync
				"save":      map[string]any{"includeText": true},
			},
			"definitionProvider":        true,
			"typeDefinitionProvider":    true,
			"implementationProvider":    true,
			"referencesProvider":        true,
			"hoverProvider":             true,
			"documentSymbolProvider":    true,
			"workspaceSymbolProvider":   true,
			"documentHighlightProvider": true,
			"callHierarchyProvider":     true,
			"completionProvider": map[string]any{
				"triggerCharacters": []string{"."},
			},
			"signatureHelpProvider": map[string]any{
				"triggerCharacters": []string{"(", ","},
			},
			"inlayHintProvider": true,
			"renameProvider": map[string]any{
				"prepareProvider": true,
			},
			"foldingRangeProvider": true,
			"codeLensProvider": map[string]any{
				"resolveProvider": false,
			},
			"codeActionProvider": true,
			"executeCommandProvider": map[string]any{
				"commands": []string{"aion.viperVerifyFn", "aion.viperVerifyFile", "aion.viperAssistFn"},
			},
		},
		"serverInfo": map[string]any{
			"name":    "aionc-lsp",
			"version": "0.1.0",
		},
	}
}

// Document lifecycle

func (s *LSPServer) handleDidOpen(raw json.RawMessage) {
	var p struct {
		TextDocument struct {
			URI     string `json:"uri"`
			Version int    `json:"version"`
			Text    string `json:"text"`
		} `json:"textDocument"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	path := uriToPath(p.TextDocument.URI)
	doc := s.ws.OpenOrUpdateDoc(path, p.TextDocument.Text, p.TextDocument.Version, true)
	s.publishDiagnostics(doc, true)
}

func (s *LSPServer) handleDidChange(raw json.RawMessage) {
	var p struct {
		TextDocument struct {
			URI     string `json:"uri"`
			Version int    `json:"version"`
		} `json:"textDocument"`
		ContentChanges []struct {
			Text string `json:"text"`
		} `json:"contentChanges"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || len(p.ContentChanges) == 0 {
		return
	}
	path := uriToPath(p.TextDocument.URI)
	text := p.ContentChanges[len(p.ContentChanges)-1].Text
	doc := s.ws.OpenOrUpdateDoc(path, text, p.TextDocument.Version, true)
	// Always run fast parse diagnostics; run full semantic check on change for smaller files
	s.publishDiagnostics(doc, len(text) < 150000)
}

func (s *LSPServer) handleDidSave(raw json.RawMessage) {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Text *string `json:"text"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	path := uriToPath(p.TextDocument.URI)
	if p.Text != nil {
		doc := s.ws.OpenOrUpdateDoc(path, *p.Text, 0, true)
		s.publishDiagnostics(doc, true)
		return
	}
	s.ws.mu.RLock()
	doc := s.ws.docs[filepath.Clean(path)]
	s.ws.mu.RUnlock()
	if doc != nil {
		s.publishDiagnostics(doc, true)
	}
}

func (s *LSPServer) handleDidClose(raw json.RawMessage) {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	path := uriToPath(p.TextDocument.URI)
	s.ws.CloseDoc(path)
	_ = s.tr.WriteNotification("textDocument/publishDiagnostics", LSPPublishDiagnosticsParams{
		URI:         p.TextDocument.URI,
		Diagnostics: []LSPDiagnostic{},
	})
}

func (s *LSPServer) handleDidChangeWatchedFiles(raw json.RawMessage) {
	var p struct {
		Changes []struct {
			URI  string `json:"uri"`
			Type int    `json:"type"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	s.ws.mu.Lock()
	defer s.ws.mu.Unlock()
	for _, ch := range p.Changes {
		path := uriToPath(ch.URI)
		if !strings.HasSuffix(path, ".ao") {
			continue
		}
		if doc, ok := s.ws.docs[path]; ok && doc.Open {
			continue
		}
		if ch.Type == 3 { // Deleted
			delete(s.ws.docs, path)
			continue
		}
		if d := s.ws.loadDocFromDiskLocked(path); d != nil {
			s.ws.rebuildPackageForFileLocked(path)
		}
	}
}

// Live Diagnostics (parse + cert-free semantic check)

func (s *LSPServer) publishDiagnostics(doc *LSPDoc, runChecker bool) {
	if !s.diagOn || doc == nil {
		return
	}
	diags := make([]LSPDiagnostic, 0)
	if doc.ParseDiag != nil {
		diags = append(diags, compilerDiagToLSP(doc.Lines, doc.ParseDiag))
	} else if runChecker {
		if cd := s.checkDocCertFree(doc); cd != nil {
			// Only surface diagnostics belonging to this file (or when file matches/is dir)
			if cd.File == "" || filepath.Clean(cd.File) == filepath.Clean(doc.Path) || filepath.Clean(cd.File) == filepath.Dir(doc.Path) {
				diags = append(diags, compilerDiagToLSP(doc.Lines, cd))
			}
		}
	}
	_ = s.tr.WriteNotification("textDocument/publishDiagnostics", LSPPublishDiagnosticsParams{
		URI:         doc.URI,
		Diagnostics: diags,
	})
}

func compilerDiagToLSP(lines []string, d *Diagnostic) LSPDiagnostic {
	msg := d.Message
	if d.SuggestedEdit != "" {
		msg += "\nHint: " + d.SuggestedEdit
	}
	return LSPDiagnostic{
		Range:    spanToLSPRange(lines, d.Span),
		Severity: 1,
		Code:     d.ErrorCode,
		Source:   "aionc",
		Message:  msg,
	}
}

// checkDocCertFree merges the package and its source imports without requiring `.cert.json`
// and runs `resolveConsts` + `checkFileEx` on a fresh parsed copy so it never mutates LSP ASTs.
func (s *LSPServer) checkDocCertFree(doc *LSPDoc) *Diagnostic {
	_, d := s.checkDocCertFreeWithFile(doc)
	return d
}

func (s *LSPServer) checkDocCertFreeWithFile(doc *LSPDoc) (*File, *Diagnostic) {
	s.ws.mu.RLock()
	pkgKey := s.ws.filePkg[doc.Path]
	pkg := s.ws.pkgs[pkgKey]
	if pkg == nil {
		s.ws.mu.RUnlock()
		return nil, nil
	}
	// Snapshot source texts of the package and its transitive imports
	type pkgSnap struct {
		dir      string
		name     string
		isSingle bool
		files    map[string]string
		imports  []Import
	}
	snaps := make(map[string]*pkgSnap)
	var snapPkg func(p *LSPPackage)
	snapPkg = func(p *LSPPackage) {
		if p == nil || snaps[p.Key] != nil {
			return
		}
		ps := &pkgSnap{
			dir:      p.Dir,
			name:     p.Name,
			isSingle: p.Key == doc.Path,
			files:    make(map[string]string, len(p.Files)),
			imports:  append([]Import{}, p.Imports...),
		}
		for fpath, fd := range p.Files {
			ps.files[fpath] = fd.Text
		}
		snaps[p.Key] = ps
		for _, dep := range p.ImportsByName {
			snapPkg(dep)
		}
	}
	snapPkg(pkg)
	rootDir := s.ws.rootDir
	s.ws.mu.RUnlock()

	parseSnap := func(ps *pkgSnap) (*File, *Diagnostic) {
		merged := &File{Path: doc.Path, Package: ps.name}
		var paths []string
		for p := range ps.files {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		seenImp := map[string]bool{}
		for _, p := range paths {
			f, d := parseFile(p, ps.files[p])
			if d != nil {
				return nil, d
			}
			for _, imp := range f.Imports {
				if !seenImp[imp.Path] {
					seenImp[imp.Path] = true
					merged.Imports = append(merged.Imports, imp)
				}
			}
			merged.Consts = append(merged.Consts, f.Consts...)
			merged.Structs = append(merged.Structs, f.Structs...)
			merged.Enums = append(merged.Enums, f.Enums...)
			merged.Interfaces = append(merged.Interfaces, f.Interfaces...)
			merged.Funcs = append(merged.Funcs, f.Funcs...)
		}
		return merged, nil
	}

	rootSnap := snaps[pkgKey]
	if rootSnap == nil {
		return nil, nil
	}
	merged, d := parseSnap(rootSnap)
	if d != nil {
		return nil, d
	}

	loaded := map[string]bool{}
	var mergeDep func(baseDir string, imp Import) *Diagnostic
	mergeDep = func(baseDir string, imp Import) *Diagnostic {
		if loaded[imp.Name] {
			return nil
		}
		depDir := resolveImportDir(baseDir, imp.Path)
		if strings.HasPrefix(imp.Path, "std/") && rootDir != "" {
			cand := filepath.Join(rootDir, "src", "stdlib", strings.TrimPrefix(imp.Path, "std/"))
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				depDir = cand
			}
		}
		if abs, err := filepath.Abs(depDir); err == nil {
			depDir = abs
		}
		ds := snaps[depDir]
		if ds == nil {
			return nil
		}
		dep, dd := parseSnap(ds)
		if dd != nil {
			return nil // don't fail current file due to broken dep
		}
		loaded[imp.Name] = true
		for _, sub := range dep.Imports {
			if sd := mergeDep(depDir, sub); sd != nil {
				return sd
			}
		}
		origConsts := dep.Consts
		var withSubConsts []*ConstDecl
		for _, cd := range merged.Consts {
			if strings.Contains(cd.Name, ".") {
				withSubConsts = append(withSubConsts, cd)
			}
		}
		dep.Consts = append(withSubConsts, origConsts...)
		_ = resolveConsts(dep)
		dep.Consts = origConsts
		qualify(dep, imp.Name)

		seenC := map[string]bool{}
		for _, cd := range merged.Consts {
			seenC[cd.Name] = true
		}
		for _, cd := range dep.Consts {
			qn := imp.Name + "." + cd.Name
			if !seenC[qn] {
				seenC[qn] = true
				merged.Consts = append(merged.Consts, &ConstDecl{
					Name: qn, Type: cd.Type, Init: cd.Init, Iota: cd.Iota, Span: cd.Span, Pkg: cd.Pkg, Imported: true,
				})
			}
		}
		seenS := map[string]bool{}
		for _, sd := range merged.Structs {
			seenS[sd.Name] = true
		}
		for _, sd := range dep.Structs {
			sd.Imported = true
			if !seenS[sd.Name] {
				seenS[sd.Name] = true
				merged.Structs = append(merged.Structs, sd)
			}
		}
		seenE := map[string]bool{}
		for _, ed := range merged.Enums {
			seenE[ed.Name] = true
		}
		for _, ed := range dep.Enums {
			ed.Imported = true
			if !seenE[ed.Name] {
				seenE[ed.Name] = true
				merged.Enums = append(merged.Enums, ed)
			}
		}
		seenI := map[string]bool{}
		for _, id := range merged.Interfaces {
			seenI[id.Name] = true
		}
		for _, id := range dep.Interfaces {
			id.Imported = true
			if !seenI[id.Name] {
				seenI[id.Name] = true
				merged.Interfaces = append(merged.Interfaces, id)
			}
		}
		seenF := map[string]bool{}
		for _, fn := range merged.Funcs {
			seenF[fn.Name] = true
		}
		for _, fn := range dep.Funcs {
			if !seenF[fn.Name] {
				seenF[fn.Name] = true
				merged.Funcs = append(merged.Funcs, fn)
			}
		}
		return nil
	}

	for _, imp := range merged.Imports {
		if dd := mergeDep(rootSnap.dir, imp); dd != nil {
			return nil, dd
		}
	}
	if cd := resolveConsts(merged); cd != nil {
		return nil, cd
	}
	strict := hasOSMain(merged)
	if mod, ok := findAionMod(doc.Path); ok && mod.StrictCaps {
		strict = true
	}
	// Check only functions defined in doc.Path to keep diagnostics focused and fast!
	// Temporarily mark functions from sibling files as Imported so checkFileEx skips re-checking them,
	// while still making their signatures available for calls from doc.Path.
	for _, fn := range merged.Funcs {
		if fn.File != "" && filepath.Clean(fn.File) != filepath.Clean(doc.Path) {
			fn.Imported = true
		}
	}
	if cd := checkFileEx(merged, strict); cd != nil {
		return nil, cd
	}
	return merged, nil
}

// Core resolution helpers

func (s *LSPServer) getDocAndPkg(uri string) (*LSPDoc, *LSPPackage) {
	path := uriToPath(uri)
	s.ws.mu.RLock()
	doc := s.ws.docs[path]
	var pkg *LSPPackage
	if doc != nil {
		pkg = s.ws.pkgs[s.ws.filePkg[path]]
	}
	s.ws.mu.RUnlock()
	if doc != nil && pkg != nil {
		return doc, pkg
	}
	// Lazily load from disk if not yet indexed
	s.ws.mu.Lock()
	defer s.ws.mu.Unlock()
	doc = s.ws.loadDocFromDiskLocked(path)
	if doc == nil {
		return nil, nil
	}
	s.ws.loadDirSiblingsLocked(filepath.Dir(path))
	s.ws.rebuildPackageForFileLocked(path)
	return doc, s.ws.pkgs[s.ws.filePkg[path]]
}

func findOccAt(doc *LSPDoc, pos LSPPosition) *SymOcc {
	if doc == nil || doc.Analysis == nil {
		return nil
	}
	line1 := pos.Line + 1
	lineText := ""
	if pos.Line >= 0 && pos.Line < len(doc.Lines) {
		lineText = doc.Lines[pos.Line]
	}
	col1 := utf16ToByteCol1(lineText, pos.Character)

	var best *SymOcc
	bestWidth := 1 << 30
	for i := range doc.Analysis.Occs {
		occ := &doc.Analysis.Occs[i]
		if occ.Span.Line != line1 {
			continue
		}
		endCol := occ.Span.EndCol
		if endCol <= occ.Span.Col {
			endCol = occ.Span.Col + 1
		}
		if col1 >= occ.Span.Col && col1 <= endCol {
			w := endCol - occ.Span.Col
			if w < bestWidth || (w == bestWidth && !occ.IsDecl) {
				bestWidth = w
				best = occ
			}
		}
	}
	return best
}

func (s *LSPServer) resolveSymDefLocked(doc *LSPDoc, symID string) *SymDef {
	if symID == "" {
		return nil
	}
	if strings.HasPrefix(symID, "local:") {
		if doc != nil && doc.Analysis != nil {
			if d, ok := doc.Analysis.LocalDefs[symID]; ok {
				return d
			}
		}
		for _, d := range s.ws.docs {
			if d.Analysis != nil {
				if def, ok := d.Analysis.LocalDefs[symID]; ok {
					return def
				}
			}
		}
		return nil
	}
	if strings.HasPrefix(symID, "pkg:") {
		if hash := strings.IndexByte(symID, '#'); hash > 4 {
			pkgKey := symID[4:hash]
			if pkg, ok := s.ws.pkgs[pkgKey]; ok {
				if def, ok2 := pkg.Defs[symID]; ok2 {
					return def
				}
			}
		}
		return nil
	}
	if strings.HasPrefix(symID, "import:") {
		dir := strings.TrimPrefix(symID, "import:")
		return s.importDefLocked(dir)
	}
	if strings.HasPrefix(symID, "builtin:") {
		name := strings.TrimPrefix(symID, "builtin:")
		return s.ws.builtins[name]
	}
	if strings.HasPrefix(symID, "cap:") {
		name := strings.TrimPrefix(symID, "cap:")
		return s.ws.capTypes[name]
	}
	if strings.HasPrefix(symID, "capmethod:") {
		key := strings.TrimPrefix(symID, "capmethod:")
		return s.ws.capMeths[key]
	}
	return nil
}

func (s *LSPServer) importDefLocked(dir string) *SymDef {
	pkg := s.ws.pkgs[dir]
	pkgName := filepath.Base(dir)
	targetFile := ""
	if pkg != nil {
		pkgName = pkg.Name
		var paths []string
		for p := range pkg.Files {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		// Prefer `<pkgName>.ao` if present
		for _, p := range paths {
			if filepath.Base(p) == pkgName+".ao" {
				targetFile = p
				break
			}
		}
		if targetFile == "" && len(paths) > 0 {
			targetFile = paths[0]
		}
	}
	if targetFile == "" {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".ao") && !strings.HasSuffix(e.Name(), "_test.ao") {
					targetFile = filepath.Join(dir, e.Name())
					break
				}
			}
		}
	}
	docStr := fmt.Sprintf("Aion package `%s` (`%s`)", pkgName, dir)
	if pkg != nil {
		docStr += fmt.Sprintf("\n\n%d file(s), %d func(s), %d struct(s)", len(pkg.Files), len(pkg.Funcs), len(pkg.Structs))
	}
	return &SymDef{
		ID:        "import:" + dir,
		Kind:      SymImport,
		Name:      pkgName,
		Detail:    fmt.Sprintf("package %s", pkgName),
		PkgDir:    dir,
		PkgName:   pkgName,
		File:      targetFile,
		Span:      Span{Line: 1, Col: 1, EndCol: 1},
		NameSpan:  Span{Line: 1, Col: 1, EndCol: 1},
		EndSpan:   Span{Line: 1, Col: 1, EndCol: 1},
		Doc:       docStr,
		ImportDir: dir,
	}
}

func (s *LSPServer) defToLocationLinkLocked(originDoc *LSPDoc, originSpan Span, def *SymDef) *LSPLocationLink {
	if def == nil || def.File == "" {
		return nil
	}
	targetDoc := s.ws.docs[filepath.Clean(def.File)]
	var targetLines []string
	if targetDoc != nil {
		targetLines = targetDoc.Lines
	}
	selSpan := def.NameSpan
	if selSpan.Line == 0 {
		selSpan = def.Span
	}
	targetSel := spanToLSPRange(targetLines, selSpan)
	targetRange := spansToLSPRange(targetLines, def.Span, def.EndSpan)
	if targetRange.Start.Line == 0 && targetRange.End.Line == 0 && def.Span.Line > 1 {
		targetRange = targetSel
	}
	var originRange *LSPRange
	if originDoc != nil && originSpan.Line > 0 {
		r := spanToLSPRange(originDoc.Lines, originSpan)
		originRange = &r
	}
	return &LSPLocationLink{
		OriginSelectionRange: originRange,
		TargetURI:            pathToURI(def.File),
		TargetRange:          targetRange,
		TargetSelectionRange: targetSel,
	}
}

func (s *LSPServer) defToLocationLocked(def *SymDef) *LSPLocation {
	if def == nil || def.File == "" {
		return nil
	}
	targetDoc := s.ws.docs[filepath.Clean(def.File)]
	var targetLines []string
	if targetDoc != nil {
		targetLines = targetDoc.Lines
	}
	selSpan := def.NameSpan
	if selSpan.Line == 0 {
		selSpan = def.Span
	}
	return &LSPLocation{
		URI:   pathToURI(def.File),
		Range: spanToLSPRange(targetLines, selSpan),
	}
}

// 1. Go to Definition (`textDocument/definition`)

func (s *LSPServer) handleDefinition(raw json.RawMessage) []LSPLocationLink {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Position     LSPPosition                      `json:"position"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	occ := findOccAt(doc, p.Position)
	if occ == nil {
		return nil
	}
	def := s.resolveSymDefLocked(doc, occ.SymID)
	if def == nil || def.File == "" {
		return nil
	}
	link := s.defToLocationLinkLocked(doc, occ.Span, def)
	if link == nil {
		return nil
	}
	return []LSPLocationLink{*link}
}

// 2. Go to Type Definition (`textDocument/typeDefinition`)

func (s *LSPServer) handleTypeDefinition(raw json.RawMessage) []LSPLocationLink {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Position     LSPPosition                      `json:"position"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, pkg := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil || pkg == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	occ := findOccAt(doc, p.Position)
	if occ == nil {
		return nil
	}
	ty := occ.Type
	if ty.Name == "" {
		if def := s.resolveSymDefLocked(doc, occ.SymID); def != nil {
			ty = def.Type
		}
	}
	typeName := unwrapNamedType(ty)
	if typeName == "" {
		return nil
	}
	var target *SymDef
	if sd := pkg.lookupStruct(typeName); sd != nil {
		target = sd
	} else if ed := pkg.lookupEnum(typeName); ed != nil {
		target = ed
	} else if id := pkg.lookupInterface(typeName); id != nil {
		target = id
	}
	if target == nil {
		return nil
	}
	if link := s.defToLocationLinkLocked(doc, occ.Span, target); link != nil {
		return []LSPLocationLink{*link}
	}
	return nil
}

func unwrapNamedType(ty TypeRef) string {
	switch ty.Name {
	case "Ref":
		return ty.DType
	case "Slice":
		if strings.HasPrefix(ty.DType, "Ref:") {
			return strings.TrimPrefix(ty.DType, "Ref:")
		}
		return ty.DType
	case "Map":
		vt := mapValTypeFromDType(ty.DType)
		return unwrapNamedType(vt)
	default:
		return ty.Name
	}
}

// 3. Go to Implementation (`textDocument/implementation`)

func (s *LSPServer) structSatisfiesInterfaceLocked(structDef *SymDef, ifaceDef *SymDef) bool {
	if structDef == nil || ifaceDef == nil || ifaceDef.IfaceDecl == nil {
		return false
	}
	if len(ifaceDef.IfaceDecl.Methods) == 0 {
		return false
	}
	// Collect all methods on structDef.Name across the workspace
	structPkg := s.ws.pkgs[structDef.PkgDir]
	for _, im := range ifaceDef.IfaceDecl.Methods {
		found := false
		if structPkg != nil {
			if mfn := structPkg.lookupMethod(structDef.Name, im.Name); mfn != nil && mfn.FnDecl != nil && len(mfn.FnDecl.Params)-1 == len(im.Params) {
				found = true
			}
		}
		if !found {
			for _, pkg := range s.ws.pkgs {
				if mfn := pkg.lookupMethod(structDef.Name, im.Name); mfn != nil && mfn.FnDecl != nil && len(mfn.FnDecl.Params)-1 == len(im.Params) {
					found = true
					break
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (s *LSPServer) handleImplementation(raw json.RawMessage) []LSPLocation {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Position     LSPPosition                      `json:"position"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	occ := findOccAt(doc, p.Position)
	if occ == nil {
		return nil
	}
	def := s.resolveSymDefLocked(doc, occ.SymID)
	if def == nil {
		return nil
	}
	var locs []LSPLocation
	seen := map[string]bool{}
	addLoc := func(d *SymDef) {
		if d == nil || seen[d.ID] {
			return
		}
		seen[d.ID] = true
		if loc := s.defToLocationLocked(d); loc != nil {
			locs = append(locs, *loc)
		}
	}

	switch def.Kind {
	case SymInterface:
		for _, pkg := range s.ws.pkgs {
			for _, sd := range pkg.Structs {
				if s.structSatisfiesInterfaceLocked(sd, def) {
					addLoc(sd)
				}
			}
		}
	case SymIfaceMethod:
		ifacePkg := s.ws.pkgs[def.PkgDir]
		var ifaceDef *SymDef
		if ifacePkg != nil {
			ifaceDef = ifacePkg.Interfaces[def.Container]
		}
		if ifaceDef != nil {
			for _, pkg := range s.ws.pkgs {
				for _, sd := range pkg.Structs {
					if s.structSatisfiesInterfaceLocked(sd, ifaceDef) {
						if mfn := pkg.lookupMethod(sd.Name, def.Name); mfn != nil {
							addLoc(mfn)
						}
					}
				}
			}
		}
	case SymStruct:
		for _, pkg := range s.ws.pkgs {
			for _, id := range pkg.Interfaces {
				if s.structSatisfiesInterfaceLocked(def, id) {
					addLoc(id)
				}
			}
		}
	case SymMethod:
		for _, pkg := range s.ws.pkgs {
			for _, id := range pkg.Interfaces {
				if im, ok := pkg.IfaceMethods[id.Name+"."+def.Name]; ok {
					addLoc(im)
				}
			}
		}
	}
	return locs
}

// 4. Find All References (`textDocument/references`)

func (s *LSPServer) handleReferences(raw json.RawMessage) []LSPLocation {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Position     LSPPosition                      `json:"position"`
		Context      struct {
			IncludeDeclaration bool `json:"includeDeclaration"`
		} `json:"context"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	occ := findOccAt(doc, p.Position)
	if occ == nil {
		return nil
	}
	targetID := occ.SymID
	var locs []LSPLocation

	scanDoc := func(d *LSPDoc) {
		if d == nil || d.Analysis == nil {
			return
		}
		for _, o := range d.Analysis.Occs {
			if o.SymID != targetID {
				continue
			}
			if o.IsDecl && !p.Context.IncludeDeclaration {
				continue
			}
			locs = append(locs, LSPLocation{
				URI:   d.URI,
				Range: spanToLSPRange(d.Lines, o.Span),
			})
		}
	}

	if strings.HasPrefix(targetID, "local:") {
		scanDoc(doc)
	} else {
		var paths []string
		for fp := range s.ws.docs {
			paths = append(paths, fp)
		}
		sort.Strings(paths)
		for _, fp := range paths {
			scanDoc(s.ws.docs[fp])
		}
	}
	return locs
}

// 5. Hover (`textDocument/hover`)

func (s *LSPServer) handleHover(raw json.RawMessage) *LSPHover {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Position     LSPPosition                      `json:"position"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, pkg := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	occ := findOccAt(doc, p.Position)
	if occ == nil {
		return nil
	}
	def := s.resolveSymDefLocked(doc, occ.SymID)
	if def == nil {
		return nil
	}

	var md strings.Builder
	// Code block with signature / declaration
	code := def.Detail
	if def.FnDecl != nil && len(def.FnDecl.Contracts) > 0 {
		var cLines []string
		cLines = append(cLines, code)
		for _, ct := range def.FnDecl.Contracts {
			cLines = append(cLines, fmt.Sprintf("    %s %s", ct.Kind, formatExprShort(ct.Expr)))
		}
		code = strings.Join(cLines, "\n")
	}
	md.WriteString("```aion\n")
	md.WriteString(code)
	md.WriteString("\n```")

	// Location / package context (just like gopls)
	if def.PkgName != "" && def.Kind != SymLocal && def.Kind != SymImport {
		fileHint := ""
		if def.File != "" {
			fileHint = " — `" + filepath.Base(def.File) + "`"
		}
		md.WriteString(fmt.Sprintf("\n\n*package `%s`%s*", def.PkgName, fileHint))
	}

	// Doc comments
	if def.Doc != "" {
		md.WriteString("\n\n---\n\n")
		md.WriteString(def.Doc)
	}

	// For structs, list methods defined on this type
	if def.Kind == SymStruct && pkg != nil {
		meths := pkg.methodsForType(def.Name)
		if defPkg := s.ws.pkgs[def.PkgDir]; defPkg != nil && defPkg != pkg {
			meths = defPkg.methodsForType(def.Name)
		}
		if len(meths) > 0 {
			var names []string
			for _, m := range meths {
				names = append(names, "`"+m.Name+"`")
			}
			sort.Strings(names)
			md.WriteString("\n\n**Methods:** " + strings.Join(names, ", "))
		}
	}

	rng := spanToLSPRange(doc.Lines, occ.Span)
	return &LSPHover{
		Contents: LSPMarkupContent{
			Kind:  "markdown",
			Value: md.String(),
		},
		Range: &rng,
	}
}

// 6. Document Symbols (`textDocument/documentSymbol`)

func (s *LSPServer) handleDocumentSymbol(raw json.RawMessage) []LSPDocumentSymbol {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	ast := doc.effectiveAST()
	if ast == nil {
		return []LSPDocumentSymbol{}
	}

	var syms []LSPDocumentSymbol
	for _, cd := range ast.Consts {
		r := spanToLSPRange(doc.Lines, cd.Span)
		syms = append(syms, LSPDocumentSymbol{
			Name:           cd.Name,
			Detail:         formatConstSig(cd),
			Kind:           SymKindConstant,
			Range:          r,
			SelectionRange: r,
		})
	}
	for _, sd := range ast.Structs {
		nsp := sd.NameSpan
		if nsp.Line == 0 {
			nsp = sd.Span
		}
		var children []LSPDocumentSymbol
		for _, fld := range sd.Fields {
			fr := spanToLSPRange(doc.Lines, fld.Span)
			children = append(children, LSPDocumentSymbol{
				Name:           fld.Name,
				Detail:         formatTypeRef(fld.Type),
				Kind:           SymKindField,
				Range:          fr,
				SelectionRange: fr,
			})
		}
		syms = append(syms, LSPDocumentSymbol{
			Name:           sd.Name,
			Detail:         "struct",
			Kind:           SymKindStruct,
			Range:          spansToLSPRange(doc.Lines, sd.Span, sd.EndSpan),
			SelectionRange: spanToLSPRange(doc.Lines, nsp),
			Children:       children,
		})
	}
	for _, ed := range ast.Enums {
		nsp := ed.NameSpan
		if nsp.Line == 0 {
			nsp = ed.Span
		}
		var children []LSPDocumentSymbol
		for _, v := range ed.Variants {
			vr := spanToLSPRange(doc.Lines, v.Span)
			detail := ""
			if v.HasType {
				detail = formatTypeRef(v.Type)
			}
			children = append(children, LSPDocumentSymbol{
				Name:           v.Name,
				Detail:         detail,
				Kind:           SymKindEnumMem,
				Range:          vr,
				SelectionRange: vr,
			})
		}
		syms = append(syms, LSPDocumentSymbol{
			Name:           ed.Name,
			Detail:         "enum",
			Kind:           SymKindEnum,
			Range:          spansToLSPRange(doc.Lines, ed.Span, ed.EndSpan),
			SelectionRange: spanToLSPRange(doc.Lines, nsp),
			Children:       children,
		})
	}
	for _, iface := range ast.Interfaces {
		nsp := iface.NameSpan
		if nsp.Line == 0 {
			nsp = iface.Span
		}
		var children []LSPDocumentSymbol
		for idx := range iface.Methods {
			m := &iface.Methods[idx]
			mr := spanToLSPRange(doc.Lines, m.Span)
			children = append(children, LSPDocumentSymbol{
				Name:           m.Name,
				Detail:         formatIfaceMethodSig(iface.Name, m),
				Kind:           SymKindMethod,
				Range:          mr,
				SelectionRange: mr,
			})
		}
		syms = append(syms, LSPDocumentSymbol{
			Name:           iface.Name,
			Detail:         "interface",
			Kind:           SymKindInterface,
			Range:          spansToLSPRange(doc.Lines, iface.Span, iface.EndSpan),
			SelectionRange: spanToLSPRange(doc.Lines, nsp),
			Children:       children,
		})
	}
	for _, fn := range ast.Funcs {
		nsp := fn.NameSpan
		if nsp.Line == 0 {
			nsp = fn.Span
		}
		kind := SymKindFunction
		name := fn.Name
		if fn.Recv != nil {
			kind = SymKindMethod
			if dot := strings.LastIndexByte(fn.Name, '.'); dot >= 0 {
				name = fmt.Sprintf("(%s).%s", formatTypeRef(fn.Recv.Type), fn.Name[dot+1:])
			}
		}
		syms = append(syms, LSPDocumentSymbol{
			Name:           name,
			Detail:         formatFnSig(fn),
			Kind:           kind,
			Range:          spansToLSPRange(doc.Lines, fn.Span, fn.EndSpan),
			SelectionRange: spanToLSPRange(doc.Lines, nsp),
		})
	}

	sort.Slice(syms, func(i, j int) bool {
		if syms[i].Range.Start.Line != syms[j].Range.Start.Line {
			return syms[i].Range.Start.Line < syms[j].Range.Start.Line
		}
		return syms[i].Range.Start.Character < syms[j].Range.Start.Character
	})
	return syms
}

// 7. Workspace Symbols (`workspace/symbol`)

func (s *LSPServer) handleWorkspaceSymbol(raw json.RawMessage) []LSPSymbolInformation {
	var p struct {
		Query string `json:"query"`
	}
	_ = json.Unmarshal(raw, &p)
	q := strings.ToLower(strings.TrimSpace(p.Query))

	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()

	type scored struct {
		score int
		info  LSPSymbolInformation
	}
	var results []scored
	seen := map[string]bool{}

	for _, pkg := range s.ws.pkgs {
		for _, def := range pkg.Defs {
			if seen[def.ID] || def.File == "" {
				continue
			}
			// Skip fields unless user explicitly types a query
			if def.Kind == SymField && q == "" {
				continue
			}
			seen[def.ID] = true
			lowName := strings.ToLower(def.Name)
			fullLow := strings.ToLower(def.Container + "." + def.Name)
			sc := matchScore(q, lowName, fullLow)
			if sc < 0 {
				continue
			}
			loc := s.defToLocationLocked(def)
			if loc == nil {
				continue
			}
			results = append(results, scored{
				score: sc,
				info: LSPSymbolInformation{
					Name:          def.Name,
					Kind:          symKindToLSP(def.Kind),
					Location:      *loc,
					ContainerName: def.Container,
				},
			})
		}
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].score != results[j].score {
			return results[i].score > results[j].score
		}
		return results[i].info.Name < results[j].info.Name
	})
	limit := 200
	if len(results) < limit {
		limit = len(results)
	}
	out := make([]LSPSymbolInformation, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, results[i].info)
	}
	return out
}

func matchScore(query, name, fullName string) int {
	if query == "" {
		return 10
	}
	if name == query {
		return 100
	}
	if strings.HasPrefix(name, query) {
		return 80
	}
	if strings.Contains(name, query) {
		return 60
	}
	if strings.Contains(fullName, query) {
		return 40
	}
	// Subsequence fuzzy match
	qi := 0
	for i := 0; i < len(name) && qi < len(query); i++ {
		if name[i] == query[qi] {
			qi++
		}
	}
	if qi == len(query) {
		return 20
	}
	return -1
}

func symKindToLSP(k SymKind) int {
	switch k {
	case SymFunc:
		return SymKindFunction
	case SymMethod, SymIfaceMethod:
		return SymKindMethod
	case SymStruct:
		return SymKindStruct
	case SymField:
		return SymKindField
	case SymEnum:
		return SymKindEnum
	case SymVariant:
		return SymKindEnumMem
	case SymInterface:
		return SymKindInterface
	case SymConst:
		return SymKindConstant
	case SymLocal:
		return SymKindVariable
	case SymImport:
		return SymKindPackage
	default:
		return SymKindVariable
	}
}

// 8. Document Highlights (`textDocument/documentHighlight`)

func (s *LSPServer) handleDocumentHighlight(raw json.RawMessage) []LSPDocumentHighlight {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Position     LSPPosition                      `json:"position"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	occ := findOccAt(doc, p.Position)
	if occ == nil || doc.Analysis == nil {
		return nil
	}
	var out []LSPDocumentHighlight
	for _, o := range doc.Analysis.Occs {
		if o.SymID != occ.SymID {
			continue
		}
		kind := HighlightRead
		if o.IsWrite {
			kind = HighlightWrite
		}
		out = append(out, LSPDocumentHighlight{
			Range: spanToLSPRange(doc.Lines, o.Span),
			Kind:  kind,
		})
	}
	return out
}

// 9. Call Hierarchy (`prepareCallHierarchy`, `incomingCalls`, `outgoingCalls`)

func (s *LSPServer) defToCallHierarchyItemLocked(def *SymDef) *LSPCallHierarchyItem {
	if def == nil || def.File == "" {
		return nil
	}
	if def.Kind != SymFunc && def.Kind != SymMethod && def.Kind != SymIfaceMethod {
		return nil
	}
	targetDoc := s.ws.docs[filepath.Clean(def.File)]
	var lines []string
	if targetDoc != nil {
		lines = targetDoc.Lines
	}
	nsp := def.NameSpan
	if nsp.Line == 0 {
		nsp = def.Span
	}
	display := def.Name
	if def.Kind == SymMethod || def.Kind == SymIfaceMethod {
		display = def.Container + "." + def.Name
	}
	return &LSPCallHierarchyItem{
		Name:           display,
		Kind:           symKindToLSP(def.Kind),
		Detail:         def.PkgName,
		URI:            pathToURI(def.File),
		Range:          spansToLSPRange(lines, def.Span, def.EndSpan),
		SelectionRange: spanToLSPRange(lines, nsp),
		Data:           def.ID,
	}
}

func (s *LSPServer) handlePrepareCallHierarchy(raw json.RawMessage) []LSPCallHierarchyItem {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Position     LSPPosition                      `json:"position"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	occ := findOccAt(doc, p.Position)
	if occ == nil {
		return nil
	}
	def := s.resolveSymDefLocked(doc, occ.SymID)
	item := s.defToCallHierarchyItemLocked(def)
	if item == nil {
		return nil
	}
	return []LSPCallHierarchyItem{*item}
}

func (s *LSPServer) handleIncomingCalls(raw json.RawMessage) []LSPCallHierarchyIncomingCall {
	var p struct {
		Item LSPCallHierarchyItem `json:"item"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	targetID, _ := p.Item.Data.(string)
	if targetID == "" {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()

	grouped := make(map[string][]LSPRange)
	var order []string
	for _, d := range s.ws.docs {
		if d.Analysis == nil {
			continue
		}
		for _, o := range d.Analysis.Occs {
			if !o.IsCall || o.SymID != targetID || o.InFnID == "" {
				continue
			}
			if _, ok := grouped[o.InFnID]; !ok {
				order = append(order, o.InFnID)
			}
			grouped[o.InFnID] = append(grouped[o.InFnID], spanToLSPRange(d.Lines, o.Span))
		}
	}
	sort.Strings(order)
	out := make([]LSPCallHierarchyIncomingCall, 0, len(order))
	for _, callerID := range order {
		callerDef := s.resolveSymDefLocked(nil, callerID)
		item := s.defToCallHierarchyItemLocked(callerDef)
		if item == nil {
			continue
		}
		out = append(out, LSPCallHierarchyIncomingCall{
			From:       *item,
			FromRanges: grouped[callerID],
		})
	}
	return out
}

func (s *LSPServer) handleOutgoingCalls(raw json.RawMessage) []LSPCallHierarchyOutgoingCall {
	var p struct {
		Item LSPCallHierarchyItem `json:"item"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	callerID, _ := p.Item.Data.(string)
	if callerID == "" {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()

	callerDef := s.resolveSymDefLocked(nil, callerID)
	if callerDef == nil || callerDef.File == "" {
		return nil
	}
	doc := s.ws.docs[filepath.Clean(callerDef.File)]
	if doc == nil || doc.Analysis == nil {
		return nil
	}
	grouped := make(map[string][]LSPRange)
	var order []string
	for _, o := range doc.Analysis.Occs {
		if !o.IsCall || o.InFnID != callerID {
			continue
		}
		if strings.HasPrefix(o.SymID, "builtin:") || strings.HasPrefix(o.SymID, "capmethod:") {
			continue
		}
		if _, ok := grouped[o.SymID]; !ok {
			order = append(order, o.SymID)
		}
		grouped[o.SymID] = append(grouped[o.SymID], spanToLSPRange(doc.Lines, o.Span))
	}
	out := make([]LSPCallHierarchyOutgoingCall, 0, len(order))
	for _, calleeID := range order {
		calleeDef := s.resolveSymDefLocked(doc, calleeID)
		item := s.defToCallHierarchyItemLocked(calleeDef)
		if item == nil {
			continue
		}
		out = append(out, LSPCallHierarchyOutgoingCall{
			To:         *item,
			FromRanges: grouped[calleeID],
		})
	}
	return out
}

// 10. Completion (`textDocument/completion`)

func (s *LSPServer) handleCompletion(raw json.RawMessage) LSPCompletionList {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Position     LSPPosition                      `json:"position"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return LSPCompletionList{Items: []LSPCompletionItem{}}
	}
	doc, pkg := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil || pkg == nil {
		return LSPCompletionList{Items: []LSPCompletionItem{}}
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()

	lineText := ""
	if p.Position.Line >= 0 && p.Position.Line < len(doc.Lines) {
		lineText = doc.Lines[p.Position.Line]
	}
	col1 := utf16ToByteCol1(lineText, p.Position.Character)
	byteOff := col1 - 1
	if byteOff > len(lineText) {
		byteOff = len(lineText)
	}
	prefix := lineText[:byteOff]

	// Check for dot-completion: `...<chain>.<partial>`
	if chain, partial, isDot := extractDotChain(prefix); isDot && len(chain) > 0 {
		items := s.dotCompletionsLocked(doc, pkg, p.Position.Line+1, chain, partial)
		return LSPCompletionList{IsIncomplete: false, Items: items}
	}

	// Identifier completion
	partial := extractIdentSuffix(prefix)
	lowPartial := strings.ToLower(partial)
	var items []LSPCompletionItem
	seen := map[string]bool{}
	add := func(label string, kind int, detail, docStr, sortPfx string) {
		if seen[label] {
			return
		}
		if lowPartial != "" && !strings.Contains(strings.ToLower(label), lowPartial) {
			return
		}
		seen[label] = true
		var docObj *LSPMarkupContent
		if docStr != "" {
			docObj = &LSPMarkupContent{Kind: "markdown", Value: docStr}
		}
		items = append(items, LSPCompletionItem{
			Label:         label,
			Kind:          kind,
			Detail:        detail,
			Documentation: docObj,
			SortText:      sortPfx + label,
		})
	}

	// 1. Locals in enclosing function
	line1 := p.Position.Line + 1
	if doc.Analysis != nil {
		for _, lv := range doc.Analysis.Locals {
			if lv.FnStart <= line1 && (lv.FnEnd == 0 || line1 <= lv.FnEnd) && lv.DeclLine <= line1 {
				add(lv.Name, CompKindVariable, formatTypeRef(lv.Type), "", "0_")
			}
		}
	}
	// 2. Imported package names
	for impName, dep := range pkg.ImportsByName {
		add(impName, CompKindModule, fmt.Sprintf("package %s", dep.Name), "", "1_")
	}
	// 3. Package functions, structs, enums, interfaces, consts
	for _, fn := range pkg.Funcs {
		if fn.Kind == SymFunc {
			add(fn.Name, CompKindFunction, fn.Detail, fn.Doc, "2_")
		}
	}
	for _, sd := range pkg.Structs {
		add(sd.Name, CompKindStruct, "struct", sd.Doc, "2_")
	}
	for _, ed := range pkg.Enums {
		add(ed.Name, CompKindEnum, "enum", ed.Doc, "2_")
	}
	for _, id := range pkg.Interfaces {
		add(id.Name, CompKindInterface, "interface", id.Doc, "2_")
	}
	for _, cd := range pkg.Consts {
		add(cd.Name, CompKindConstant, cd.Detail, cd.Doc, "2_")
	}
	// 4. Builtins & capabilities
	for name, b := range s.ws.builtins {
		add(name, CompKindFunction, b.Detail, b.Doc, "3_")
	}
	for name, ct := range s.ws.capTypes {
		add(name, CompKindStruct, ct.Detail, ct.Doc, "3_")
	}
	// 5. Keywords
	for _, kw := range []string{
		"package", "import", "func", "type", "struct", "enum", "interface", "const",
		"var", "let", "if", "else", "for", "while", "switch", "case", "default",
		"match", "return", "break", "continue", "defer", "region", "with",
		"mut", "move", "borrow", "sink", "scoped", "pure", "extern",
		"requires", "ensures", "invariant", "true", "false", "nil", "Ref", "Map",
	} {
		add(kw, CompKindKeyword, "keyword", "", "4_")
	}

	sort.Slice(items, func(i, j int) bool { return items[i].SortText < items[j].SortText })
	return LSPCompletionList{IsIncomplete: false, Items: items}
}

func (s *LSPServer) dotCompletionsLocked(doc *LSPDoc, pkg *LSPPackage, line1 int, chain []string, partial string) []LSPCompletionItem {
	lowPartial := strings.ToLower(partial)
	var items []LSPCompletionItem
	seen := map[string]bool{}
	add := func(label string, kind int, detail, docStr, sortPfx string) {
		if seen[label] {
			return
		}
		if lowPartial != "" && !strings.Contains(strings.ToLower(label), lowPartial) {
			return
		}
		seen[label] = true
		var docObj *LSPMarkupContent
		if docStr != "" {
			docObj = &LSPMarkupContent{Kind: "markdown", Value: docStr}
		}
		items = append(items, LSPCompletionItem{
			Label:         label,
			Kind:          kind,
			Detail:        detail,
			Documentation: docObj,
			SortText:      sortPfx + label,
		})
	}

	root := chain[0]
	// Case 1: Imported package (`avl.`)
	if len(chain) == 1 {
		if dep, ok := pkg.ImportsByName[root]; ok {
			for _, fn := range dep.Funcs {
				if fn.Kind == SymFunc {
					add(fn.Name, CompKindFunction, fn.Detail, fn.Doc, "0_")
				}
			}
			for _, sd := range dep.Structs {
				add(sd.Name, CompKindStruct, "struct", sd.Doc, "1_")
			}
			for _, ed := range dep.Enums {
				add(ed.Name, CompKindEnum, "enum", ed.Doc, "1_")
			}
			for _, id := range dep.Interfaces {
				add(id.Name, CompKindInterface, "interface", id.Doc, "1_")
			}
			for _, cd := range dep.Consts {
				add(cd.Name, CompKindConstant, cd.Detail, cd.Doc, "1_")
			}
			sort.Slice(items, func(i, j int) bool { return items[i].SortText < items[j].SortText })
			return items
		}
		// Case 2: Enum (`MyEnum.`)
		if ed := pkg.lookupEnum(root); ed != nil && ed.EnumDecl != nil {
			for _, v := range ed.EnumDecl.Variants {
				detail := ed.Name + "." + v.Name
				if v.HasType {
					detail += "(" + formatTypeRef(v.Type) + ")"
				}
				add(v.Name, CompKindEnumMem, detail, "", "0_")
			}
			return items
		}
	}

	// Case 3: Local variable chain (`m.` or `m.store.`)
	var curTy TypeRef
	if doc.Analysis != nil {
		// Pick closest preceding local declaration of `root` in the enclosing function
		bestDecl := -1
		for _, lv := range doc.Analysis.Locals {
			if lv.Name == root && lv.FnStart <= line1 && (lv.FnEnd == 0 || line1 <= lv.FnEnd) && lv.DeclLine <= line1 {
				if lv.DeclLine >= bestDecl {
					bestDecl = lv.DeclLine
					curTy = lv.Type
				}
			}
		}
	}
	for i := 1; i < len(chain) && curTy.Name != ""; i++ {
		sn := unwrapRefTypeName(curTy)
		if fd := pkg.lookupField(sn, chain[i]); fd != nil {
			curTy = fd.Type
		} else {
			curTy = TypeRef{}
		}
	}
	if curTy.Name == "" {
		return items
	}
	// Capability methods (`os.`, `dir.`, `net.`, etc.)
	if isCapType(curTy.Name) {
		for _, cm := range s.ws.capMeths {
			if cm.Container == curTy.Name {
				add(cm.Name, CompKindMethod, cm.Detail, cm.Doc, "0_")
			}
		}
		sort.Slice(items, func(i, j int) bool { return items[i].SortText < items[j].SortText })
		return items
	}
	// Interface methods
	if iface := pkg.lookupInterface(curTy.Name); iface != nil && iface.IfaceDecl != nil {
		for idx := range iface.IfaceDecl.Methods {
			m := &iface.IfaceDecl.Methods[idx]
			add(m.Name, CompKindMethod, formatIfaceMethodSig(iface.Name, m), "", "0_")
		}
		sort.Slice(items, func(i, j int) bool { return items[i].SortText < items[j].SortText })
		return items
	}
	// Struct fields + methods (auto-deref Ref[T])
	sn := unwrapRefTypeName(curTy)
	if sd := pkg.lookupStruct(sn); sd != nil && sd.StructDecl != nil {
		for _, fld := range sd.StructDecl.Fields {
			add(fld.Name, CompKindField, formatTypeRef(fld.Type), "", "0_")
		}
		for _, m := range pkg.methodsForType(sn) {
			add(m.Name, CompKindMethod, m.Detail, m.Doc, "1_")
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].SortText < items[j].SortText })
	return items
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func extractIdentSuffix(prefix string) string {
	i := len(prefix)
	for i > 0 && isIdentByte(prefix[i-1]) {
		i--
	}
	return prefix[i:]
}

func extractDotChain(prefix string) (chain []string, partial string, ok bool) {
	// Trim trailing partial identifier
	i := len(prefix)
	for i > 0 && isIdentByte(prefix[i-1]) {
		i--
	}
	partial = prefix[i:]
	if i == 0 || prefix[i-1] != '.' {
		return nil, "", false
	}
	// Walk backward across `ident.ident.` segments
	end := i - 1
	var rev []string
	for {
		j := end
		for j > 0 && isIdentByte(prefix[j-1]) {
			j--
		}
		if j == end {
			break
		}
		rev = append(rev, prefix[j:end])
		if j > 0 && prefix[j-1] == '.' {
			end = j - 1
			continue
		}
		break
	}
	if len(rev) == 0 {
		return nil, "", false
	}
	chain = make([]string, len(rev))
	for k := range rev {
		chain[k] = rev[len(rev)-1-k]
	}
	return chain, partial, true
}

// 11. Signature Help (`textDocument/signatureHelp`)

func (s *LSPServer) handleSignatureHelp(raw json.RawMessage) *LSPSignatureHelp {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Position     LSPPosition                      `json:"position"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, pkg := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil || pkg == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()

	lineText := ""
	if p.Position.Line >= 0 && p.Position.Line < len(doc.Lines) {
		lineText = doc.Lines[p.Position.Line]
	}
	col1 := utf16ToByteCol1(lineText, p.Position.Character)
	byteOff := col1 - 1
	if byteOff > len(lineText) {
		byteOff = len(lineText)
	}
	prefix := lineText[:byteOff]

	// Scan backward to find unmatched '(' and count commas at depth 0
	depth := 0
	commas := 0
	openIdx := -1
	inStr := false
	for i := len(prefix) - 1; i >= 0; i-- {
		ch := prefix[i]
		if ch == '"' {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		switch ch {
		case ')':
			depth++
		case '(':
			if depth == 0 {
				openIdx = i
			} else {
				depth--
			}
		case ',':
			if depth == 0 {
				commas++
			}
		}
		if openIdx >= 0 {
			break
		}
	}
	if openIdx <= 0 {
		return nil
	}
	beforeParen := strings.TrimRight(prefix[:openIdx], " \t")
	callee := ""
	var fnDef *SymDef
	if chain, last, isDot := extractDotChain(beforeParen); isDot && len(chain) == 1 && last != "" {
		lhs, rhs := chain[0], last
		if dep, ok := pkg.ImportsByName[lhs]; ok {
			fnDef = dep.Funcs[rhs]
		} else if doc.Analysis != nil {
			line1 := p.Position.Line + 1
			for _, lv := range doc.Analysis.Locals {
				if lv.Name == lhs && lv.FnStart <= line1 && (lv.FnEnd == 0 || line1 <= lv.FnEnd) && lv.DeclLine <= line1 {
					if isCapType(lv.Type.Name) {
						fnDef = s.ws.capMeths[lv.Type.Name+"."+rhs]
					} else {
						fnDef = pkg.lookupMethod(unwrapRefTypeName(lv.Type), rhs)
					}
					break
				}
			}
		}
	} else {
		callee = extractIdentSuffix(beforeParen)
		if callee != "" {
			if f, ok := pkg.Funcs[callee]; ok {
				fnDef = f
			} else if b, ok := s.ws.builtins[callee]; ok {
				fnDef = b
			}
		}
	}
	if fnDef == nil {
		return nil
	}

	var params []LSPParameterInformation
	if fnDef.FnDecl != nil {
		start := 0
		if fnDef.FnDecl.Recv != nil {
			start = 1
		}
		for i := start; i < len(fnDef.FnDecl.Params); i++ {
			params = append(params, LSPParameterInformation{Label: formatParam(fnDef.FnDecl.Params[i])})
		}
	}
	active := commas
	if len(params) > 0 && active >= len(params) {
		active = len(params) - 1
	}
	var docObj *LSPMarkupContent
	if fnDef.Doc != "" {
		docObj = &LSPMarkupContent{Kind: "markdown", Value: fnDef.Doc}
	}
	return &LSPSignatureHelp{
		Signatures: []LSPSignatureInformation{{
			Label:           fnDef.Detail,
			Documentation:   docObj,
			Parameters:      params,
			ActiveParameter: active,
		}},
		ActiveSignature: 0,
		ActiveParameter: active,
	}
}

// 12. Inlay Hints (`textDocument/inlayHint`)

func (s *LSPServer) handleInlayHint(raw json.RawMessage) []LSPInlayHint {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Range        LSPRange                         `json:"range"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	if doc.Analysis == nil {
		return []LSPInlayHint{}
	}
	startLine1 := p.Range.Start.Line + 1
	endLine1 := p.Range.End.Line + 1
	var hints []LSPInlayHint
	for _, h := range doc.Analysis.Inlays {
		if h.Span.Line < startLine1 || h.Span.Line > endLine1 {
			continue
		}
		tyStr := formatTypeRef(h.Type)
		if tyStr == "" {
			continue
		}
		r := spanToLSPRange(doc.Lines, h.Span)
		hints = append(hints, LSPInlayHint{
			Position:    r.End,
			Label:       ": " + tyStr,
			Kind:        1, // Type
			PaddingLeft: false,
		})
	}
	return hints
}

// 13. Rename (`textDocument/prepareRename`, `textDocument/rename`)

func (s *LSPServer) handlePrepareRename(raw json.RawMessage) *LSPPrepareRenameResult {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Position     LSPPosition                      `json:"position"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	occ := findOccAt(doc, p.Position)
	if occ == nil {
		return nil
	}
	if strings.HasPrefix(occ.SymID, "builtin:") || strings.HasPrefix(occ.SymID, "cap:") ||
		strings.HasPrefix(occ.SymID, "capmethod:") || strings.HasPrefix(occ.SymID, "import:") {
		return nil
	}
	return &LSPPrepareRenameResult{
		Range:       spanToLSPRange(doc.Lines, occ.Span),
		Placeholder: occ.Name,
	}
}

func (s *LSPServer) handleRename(raw json.RawMessage) *LSPWorkspaceEdit {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
		Position     LSPPosition                      `json:"position"`
		NewName      string                           `json:"newName"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.NewName == "" {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	occ := findOccAt(doc, p.Position)
	if occ == nil {
		return nil
	}
	targetID := occ.SymID
	if strings.HasPrefix(targetID, "builtin:") || strings.HasPrefix(targetID, "cap:") ||
		strings.HasPrefix(targetID, "capmethod:") || strings.HasPrefix(targetID, "import:") {
		return nil
	}

	changes := make(map[string][]LSPTextEdit)
	addFromDoc := func(d *LSPDoc) {
		if d == nil || d.Analysis == nil {
			return
		}
		for _, o := range d.Analysis.Occs {
			if o.SymID == targetID {
				changes[d.URI] = append(changes[d.URI], LSPTextEdit{
					Range:   spanToLSPRange(d.Lines, o.Span),
					NewText: p.NewName,
				})
			}
		}
	}
	if strings.HasPrefix(targetID, "local:") {
		addFromDoc(doc)
	} else {
		for _, d := range s.ws.docs {
			addFromDoc(d)
		}
	}
	return &LSPWorkspaceEdit{Changes: changes}
}

// 14. Folding Ranges (`textDocument/foldingRange`)

func (s *LSPServer) handleFoldingRange(raw json.RawMessage) []LSPFoldingRange {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()

	var ranges []LSPFoldingRange
	ast := doc.effectiveAST()
	if ast != nil {
		if len(ast.Imports) >= 2 {
			first := ast.Imports[0].Span.Line - 1
			last := ast.Imports[len(ast.Imports)-1].Span.Line - 1
			if last > first {
				ranges = append(ranges, LSPFoldingRange{StartLine: first, EndLine: last, Kind: "imports"})
			}
		}
		for _, sd := range ast.Structs {
			if sd.EndSpan.Line > sd.Span.Line {
				ranges = append(ranges, LSPFoldingRange{StartLine: sd.Span.Line - 1, EndLine: sd.EndSpan.Line - 1})
			}
		}
		for _, ed := range ast.Enums {
			if ed.EndSpan.Line > ed.Span.Line {
				ranges = append(ranges, LSPFoldingRange{StartLine: ed.Span.Line - 1, EndLine: ed.EndSpan.Line - 1})
			}
		}
		for _, id := range ast.Interfaces {
			if id.EndSpan.Line > id.Span.Line {
				ranges = append(ranges, LSPFoldingRange{StartLine: id.Span.Line - 1, EndLine: id.EndSpan.Line - 1})
			}
		}
		for _, fn := range ast.Funcs {
			if fn.EndSpan.Line > fn.Span.Line {
				ranges = append(ranges, LSPFoldingRange{StartLine: fn.Span.Line - 1, EndLine: fn.EndSpan.Line - 1})
			}
		}
	}

	// Multi-line comment blocks
	cStart := -1
	for i, line := range doc.Lines {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			if cStart < 0 {
				cStart = i
			}
		} else {
			if cStart >= 0 && i-1 > cStart {
				ranges = append(ranges, LSPFoldingRange{StartLine: cStart, EndLine: i - 1, Kind: "comment"})
			}
			cStart = -1
		}
	}
	if cStart >= 0 && len(doc.Lines)-1 > cStart {
		ranges = append(ranges, LSPFoldingRange{StartLine: cStart, EndLine: len(doc.Lines) - 1, Kind: "comment"})
	}

	return ranges
}

// 15. Native Viper Verification CodeLens (`textDocument/codeLens`) & Commands (`workspace/executeCommand`)

func fnHasViperSpec(fn *FnDecl) bool {
	if fn == nil || fn.ExternABI != "" || len(fn.Body) == 0 {
		return false
	}
	if len(fn.Contracts) > 0 {
		return true
	}
	var hasInv func(stmts []Stmt) bool
	hasInv = func(stmts []Stmt) bool {
		for _, st := range stmts {
			switch s := st.(type) {
			case *WhileStmt:
				if len(s.Invariants) > 0 || len(s.Decreases) > 0 {
					return true
				}
				if hasInv(s.Body) {
					return true
				}
			case *IfStmt:
				if hasInv(s.Then) || hasInv(s.Else) {
					return true
				}
			case *WithStmt:
				if hasInv(s.Body) {
					return true
				}
			case *MatchStmt:
				for _, arm := range s.Arms {
					if hasInv(arm.Body) {
						return true
					}
				}
			case *SwitchStmt:
				for _, c := range s.Cases {
					if hasInv(c.Body) {
						return true
					}
				}
			case *RegionStmt:
				if hasInv(s.Body) {
					return true
				}
			}
		}
		return false
	}
	return hasInv(fn.Body)
}

func (s *LSPServer) handleCodeLens(raw json.RawMessage) []LSPCodeLens {
	var p struct {
		TextDocument struct{ URI string `json:"uri"` } `json:"textDocument"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()

	ast := doc.effectiveAST()
	if ast == nil {
		return nil
	}
	lenses := make([]LSPCodeLens, 0)
	for _, fn := range ast.Funcs {
		if !fnHasViperSpec(fn) {
			continue
		}
		r := spanToLSPRange(doc.Lines, fn.Span)
		lenses = append(lenses, LSPCodeLens{
			Range: r,
			Command: &LSPCommand{
				Title:     "Verify with Viper",
				Command:   "aion.viperVerifyFn",
				Arguments: []any{doc.URI, fn.Name},
			},
		})
	}
	return lenses
}

func (s *LSPServer) handleExecuteCommand(raw json.RawMessage) map[string]any {
	var p struct {
		Command   string `json:"command"`
		Arguments []any  `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return map[string]any{"ok": false, "error": "invalid executeCommand params"}
	}
	if p.Command != "aion.viperVerifyFn" && p.Command != "aion.viperVerifyFile" && p.Command != "aion.viperAssistFn" {
		return map[string]any{"ok": false, "error": "unknown command: " + p.Command}
	}
	if len(p.Arguments) < 1 {
		return map[string]any{"ok": false, "error": "missing document URI argument"}
	}
	uri, ok := p.Arguments[0].(string)
	if !ok || uri == "" {
		return map[string]any{"ok": false, "error": "invalid document URI argument"}
	}
	if p.Command == "aion.viperAssistFn" {
		doc, _ := s.getDocAndPkg(uri)
		if doc == nil {
			return map[string]any{"ok": false, "error": "document not open: " + uri}
		}
		fnName := ""
		if len(p.Arguments) >= 2 {
			if sArg, ok := p.Arguments[1].(string); ok {
				fnName = sArg
			}
		}
		mutSugg := false
		if len(p.Arguments) >= 3 {
			if bArg, ok := p.Arguments[2].(bool); ok {
				mutSugg = bArg
			}
		}
		opts := ProveAssistOptions{
			Backend:       "silicon",
			MutateSuggest: mutSugg,
			OnlyFns:       map[string]bool{},
		}
		if fnName != "" {
			opts.OnlyFns[fnName] = true
		}
		res, err := runProveAssistSource(doc.Path, doc.Text, opts)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{
			"ok":                 res.VerifiedAfter,
			"verified_before":    res.VerifiedBefore,
			"verified_after":     res.VerifiedAfter,
			"loop_invariants":    res.LoopInvariants,
			"ensures_suggested":  res.EnsuresSuggested,
			"baseline_kill_rate": res.BaselineKillRate,
			"improved_kill_rate": res.ImprovedKillRate,
			"patched_source":     res.PatchedSource,
			"unified_diff":       res.UnifiedDiff,
			"elapsed_ms":         res.ElapsedMS,
		}
	}
	fnName := ""
	if p.Command == "aion.viperVerifyFn" {
		if len(p.Arguments) < 2 {
			return map[string]any{"ok": false, "error": "missing function name argument"}
		}
		if sArg, ok := p.Arguments[1].(string); ok {
			fnName = sArg
		}
	}
	doc, _ := s.getDocAndPkg(uri)
	if doc == nil {
		return map[string]any{"ok": false, "error": "document not open: " + uri}
	}
	if doc.ParseDiag != nil {
		s.publishDiagnostics(doc, false)
		return map[string]any{
			"ok":         false,
			"verdict":    "parse_error",
			"error_code": doc.ParseDiag.ErrorCode,
			"message":    doc.ParseDiag.Message,
		}
	}
	checked, cd := s.checkDocCertFreeWithFile(doc)
	if cd != nil {
		if s.diagOn {
			_ = s.tr.WriteNotification("textDocument/publishDiagnostics", LSPPublishDiagnosticsParams{
				URI:         doc.URI,
				Diagnostics: []LSPDiagnostic{compilerDiagToLSP(doc.Lines, cd)},
			})
		}
		return map[string]any{
			"ok":         false,
			"verdict":    "check_error",
			"error_code": cd.ErrorCode,
			"message":    cd.Message,
		}
	}
	if checked == nil {
		return map[string]any{"ok": false, "error": "failed to typecheck document"}
	}

	vcfg := defaultViperConfig()
	vcfg.Enabled = true
	vcfg.Incremental = true
	if fnName != "" {
		vcfg.OnlyFns = map[string]bool{fnName: true}
	}
	_, vinfo, _, vdiag := runViperVerify(checked, vcfg)

	lspDiags := make([]LSPDiagnostic, 0)
	if vinfo != nil && len(vinfo.Diagnostics) > 0 {
		for _, vd := range vinfo.Diagnostics {
			msg := vd.Message
			if len(vd.Counterexample) > 0 {
				if cexBytes, err := json.Marshal(vd.Counterexample); err == nil {
					msg += "\nCounterexample: " + string(cexBytes)
				}
			}
			if vd.Hint != "" {
				msg += "\nHint: " + vd.Hint
			}
			code := "E311_VIPER_FAILED"
			if vdiag != nil && vdiag.ErrorCode != "" {
				code = vdiag.ErrorCode
			}
			lspDiags = append(lspDiags, LSPDiagnostic{
				Range:    spanToLSPRange(doc.Lines, Span{Line: vd.Line, Col: maxInt(1, vd.Col), EndCol: vd.EndCol}),
				Severity: 1,
				Code:     code,
				Source:   "aionc-viper",
				Message:  msg,
			})
		}
	} else if vdiag != nil {
		ld := compilerDiagToLSP(doc.Lines, vdiag)
		ld.Source = "aionc-viper"
		lspDiags = append(lspDiags, ld)
	}
	if s.diagOn {
		_ = s.tr.WriteNotification("textDocument/publishDiagnostics", LSPPublishDiagnosticsParams{
			URI:         doc.URI,
			Diagnostics: lspDiags,
		})
	}

	res := map[string]any{
		"ok":          vdiag == nil,
		"diagnostics": lspDiags,
	}
	if vinfo != nil {
		res["verdict"] = vinfo.Verdict
		res["backend"] = vinfo.Backend
		res["verified_fns"] = vinfo.VerifiedFns
	}
	if vdiag != nil {
		res["error_code"] = vdiag.ErrorCode
		res["message"] = vdiag.Message
	}
	return res
}

type LSPCodeAction struct {
	Title   string      `json:"title"`
	Kind    string      `json:"kind,omitempty"`
	Command *LSPCommand `json:"command,omitempty"`
}

func (s *LSPServer) handleCodeAction(raw json.RawMessage) []LSPCodeAction {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Range LSPRange `json:"range"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc, _ := s.getDocAndPkg(p.TextDocument.URI)
	if doc == nil {
		return nil
	}
	s.ws.mu.RLock()
	defer s.ws.mu.RUnlock()
	ast := doc.effectiveAST()
	if ast == nil {
		return nil
	}
	targetLine := p.Range.Start.Line + 1 // 1-based
	var targetFn *FnDecl
	for i, fn := range ast.Funcs {
		if fn.Imported || fn.ExternABI != "" || fn.Ghost {
			continue
		}
		startLine := fn.Span.Line
		endLine := len(doc.Lines) + 1
		if i+1 < len(ast.Funcs) && ast.Funcs[i+1].Span.Line > startLine {
			endLine = ast.Funcs[i+1].Span.Line - 1
		}
		if targetLine >= startLine && targetLine <= endLine {
			targetFn = fn
			break
		}
	}
	if targetFn == nil {
		return nil
	}
	actions := make([]LSPCodeAction, 0, 2)
	if len(collectFnLoops(targetFn)) > 0 {
		actions = append(actions, LSPCodeAction{
			Title: "Synthesize Viper loop invariants for " + targetFn.Name,
			Kind:  "quickfix",
			Command: &LSPCommand{
				Title:     "Synthesize Viper loop invariants for " + targetFn.Name,
				Command:   "aion.viperAssistFn",
				Arguments: []any{doc.URI, targetFn.Name, false},
			},
		})
	}
	if fnHasViperSpec(targetFn) {
		actions = append(actions, LSPCodeAction{
			Title: "Strengthen ensures (mutation-guided) for " + targetFn.Name,
			Kind:  "quickfix",
			Command: &LSPCommand{
				Title:     "Strengthen ensures (mutation-guided) for " + targetFn.Name,
				Command:   "aion.viperAssistFn",
				Arguments: []any{doc.URI, targetFn.Name, true},
			},
		})
	}
	return actions
}
