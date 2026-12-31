package lsp

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Clean exported aliases and constructors for callers outside package lsp.

type (
	Server                   = LSPServer
	Workspace                = LSPWorkspace
	Doc                      = LSPDoc
	Package                  = LSPPackage
	Transport                = lspTransport
	FnProofSummary           = LSPFnProofSummary
	Position                 = LSPPosition
	Range                    = LSPRange
	Location                 = LSPLocation
	LocationLink             = LSPLocationLink
	DiagnosticItem           = LSPDiagnostic
	PublishDiagnosticsParams = LSPPublishDiagnosticsParams
	Hover                    = LSPHover
	DocumentSymbol           = LSPDocumentSymbol
	SymbolInformation        = LSPSymbolInformation
	InlayHint                = LSPInlayHint
	CompletionList           = LSPCompletionList
	CompletionItem           = LSPCompletionItem
	WorkspaceEdit            = LSPWorkspaceEdit
	TextEdit                 = LSPTextEdit
	CodeLens                 = LSPCodeLens
	CodeAction               = LSPCodeAction
	CallHierarchyItem        = LSPCallHierarchyItem
	CallHierarchyIncoming    = LSPCallHierarchyIncomingCall
	CallHierarchyOutgoing    = LSPCallHierarchyOutgoingCall
	DocTokens                = docTokens
	RPCMessage               = rpcMessage
	RPCError                 = rpcError
)

func NewTransport(in io.Reader, out io.Writer) *Transport { return newLSPTransport(in, out) }

func NewWorkspace(rootDir string, bridge CompilerBridge) *Workspace {
	ws := newLSPWorkspace(rootDir)
	ws.bridge = bridge
	return ws
}

func NewServer(tr *Transport, ws *Workspace, diagOn bool) *Server {
	return &LSPServer{
		tr:     tr,
		ws:     ws,
		diagOn: diagOn,
	}
}

func RunServer(bridge CompilerBridge) int {
	srv := NewServer(NewTransport(os.Stdin, os.Stdout), NewWorkspace("", bridge), true)
	return srv.Serve()
}

func PathToURI(path string) string                  { return pathToURI(path) }
func URIToPath(uri string) string                   { return uriToPath(uri) }
func SpanToLSPRange(lines []string, sp Span) Range  { return spanToLSPRange(lines, sp) }
func UTF16ToByteCol1(line string, utf16Col int) int { return utf16ToByteCol1(line, utf16Col) }
func FormatFnSig(fn *FnDecl) string                 { return formatFnSig(fn) }
func IsImplicitSym(id string) bool                  { return isImplicitSym(id) }
func FormatFnProofPill(sum FnProofSummary) string   { return formatFnProofPill(sum) }
func FormatFnProofMarkdown(sum FnProofSummary) string {
	return formatFnProofMarkdown(sum)
}

func (t *lspTransport) WritePayload(v any) error { return t.writePayload(v) }

func (t *lspTransport) WriteRaw(raw string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, err := t.w.WriteString(raw); err != nil {
		return err
	}
	return t.w.Flush()
}

func (s *LSPServer) WS() *Workspace { return s.ws }

func (s *LSPServer) Rename(uri string, pos Position, newName string) (*WorkspaceEdit, string) {
	return s.rename(uri, pos, newName)
}

func (s *LSPServer) HandleDefinition(raw json.RawMessage) []LocationLink {
	return s.handleDefinition(raw)
}

func (s *LSPServer) HandleTypeDefinition(raw json.RawMessage) []LocationLink {
	return s.handleTypeDefinition(raw)
}

func (s *LSPServer) HandleHover(raw json.RawMessage) *Hover {
	return s.handleHover(raw)
}

func (s *LSPServer) HandleReferences(raw json.RawMessage) []Location {
	return s.handleReferences(raw)
}

func (s *LSPServer) HandleCompletion(raw json.RawMessage) CompletionList {
	return s.handleCompletion(raw)
}

func (s *LSPServer) HandleCodeAction(raw json.RawMessage) []CodeAction {
	return s.handleCodeAction(raw)
}

func (s *LSPServer) HandleExecuteCommand(raw json.RawMessage) map[string]any {
	return s.handleExecuteCommand(raw)
}

func (ws *LSPWorkspace) Doc(path string) *Doc {
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	return ws.docs[filepath.Clean(path)]
}

func (ws *LSPWorkspace) CapMethods() map[string]*SymDef {
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	return ws.capMeths
}

func (ws *LSPWorkspace) ResolveImportDir(baseDir, impPath string) string {
	return ws.resolveImportDirWS(baseDir, impPath)
}

// PackageSnapshot returns the package name, directory, and file texts for docPath under read lock.
func (ws *LSPWorkspace) PackageSnapshot(docPath string) (pkgName, pkgDir string, texts map[string]string, ok bool) {
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	pkg := ws.pkgs[ws.filePkg[docPath]]
	if pkg == nil {
		return "", "", nil, false
	}
	texts = make(map[string]string, len(pkg.Files))
	for p, d := range pkg.Files {
		texts[p] = d.Text
	}
	return pkg.Name, pkg.Dir, texts, true
}

// ReadPackageTexts returns the non-test file texts of dir, preferring open editor buffers over disk.
func (ws *LSPWorkspace) ReadPackageTexts(dir string, diskPaths []string) map[string]string {
	out := make(map[string]string, len(diskPaths))
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	for _, p := range diskPaths {
		if doc := ws.docs[p]; doc != nil && doc.Open {
			out[p] = doc.Text
		} else if raw, err := os.ReadFile(p); err == nil {
			out[p] = string(raw)
		}
	}
	for p, doc := range ws.docs {
		if doc.Open && filepath.Dir(p) == dir && !strings.HasSuffix(p, "_test.ao") {
			out[p] = doc.Text
		}
	}
	return out
}

func (d *LSPDoc) EffectiveAST() *File { return d.effectiveAST() }

func (t docTokens) List() []Token          { return t.list }
func (t docTokens) At(sp Span) (int, bool) { return t.at(sp) }
