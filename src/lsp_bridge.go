package main

import (
	"aionc/internal/ast"
	"aionc/internal/cert"
	"aionc/internal/diag"
	"aionc/internal/lsp"
	"fmt"
	"io"
)

// Root package aliases and CompilerBridge wiring for `aionc/internal/lsp`.

type (
	LSPServer                    = lsp.Server
	LSPWorkspace                 = lsp.Workspace
	LSPDoc                       = lsp.Doc
	LSPPackage                   = lsp.Package
	lspTransport                 = lsp.Transport
	LSPFnProofSummary            = lsp.FnProofSummary
	LSPPosition                  = lsp.Position
	LSPRange                     = lsp.Range
	LSPLocation                  = lsp.Location
	LSPLocationLink              = lsp.LocationLink
	LSPDiagnostic                = lsp.DiagnosticItem
	LSPPublishDiagnosticsParams  = lsp.PublishDiagnosticsParams
	LSPHover                     = lsp.Hover
	LSPDocumentSymbol            = lsp.DocumentSymbol
	LSPSymbolInformation         = lsp.SymbolInformation
	LSPInlayHint                 = lsp.InlayHint
	LSPCompletionList            = lsp.CompletionList
	LSPCompletionItem            = lsp.CompletionItem
	LSPWorkspaceEdit             = lsp.WorkspaceEdit
	LSPTextEdit                  = lsp.TextEdit
	LSPCodeLens                  = lsp.CodeLens
	LSPCodeAction                = lsp.CodeAction
	LSPCallHierarchyItem         = lsp.CallHierarchyItem
	LSPCallHierarchyIncomingCall = lsp.CallHierarchyIncoming
	LSPCallHierarchyOutgoingCall = lsp.CallHierarchyOutgoing
	rpcMessage                   = lsp.RPCMessage
	rpcError                     = lsp.RPCError
)

func runLSPServer() int                                         { return lsp.RunServer(mainLSPBridge{}) }
func newLSPTransport(in io.Reader, out io.Writer) *lspTransport { return lsp.NewTransport(in, out) }
func newLSPWorkspace(rootDir string) *LSPWorkspace              { return lsp.NewWorkspace(rootDir, mainLSPBridge{}) }
func newLSPServer(tr *lspTransport, ws *LSPWorkspace, diagOn bool) *LSPServer {
	return lsp.NewServer(tr, ws, diagOn)
}

func pathToURI(path string) string                    { return lsp.PathToURI(path) }
func uriToPath(uri string) string                     { return lsp.URIToPath(uri) }
func spanToLSPRange(lines []string, sp Span) LSPRange { return lsp.SpanToLSPRange(lines, sp) }
func utf16ToByteCol1(line string, utf16Col int) int   { return lsp.UTF16ToByteCol1(line, utf16Col) }
func formatFnSig(fn *FnDecl) string                   { return lsp.FormatFnSig(fn) }
func isImplicitSym(id string) bool                    { return lsp.IsImplicitSym(id) }
func formatFnProofPill(sum LSPFnProofSummary) string {
	return lsp.FormatFnProofPill(sum)
}
func formatFnProofMarkdown(sum LSPFnProofSummary) string {
	return lsp.FormatFnProofMarkdown(sum)
}

type mainLSPBridge struct{}

func (mainLSPBridge) ResolveImportDir(baseDir, impPath string) string {
	return resolveImportDir(baseDir, impPath)
}

func (mainLSPBridge) CapMethodReturn(capType, method string, sp diag.Span) (ast.TypeRef, bool) {
	spec, ok := capMethodLookup(capType, method, sp)
	if !ok {
		return ast.TypeRef{}, false
	}
	return spec.Ret, true
}

func (mainLSPBridge) EvalConsts(decls []*ast.ConstDecl) []*lsp.ConstInfo {
	env := make(map[string]constVal, len(decls))
	out := make([]*lsp.ConstInfo, len(decls))
	for i, cd := range decls {
		cv, ok, _ := evalConstExpr(cd.Init, env, cd.Iota, true)
		if !ok {
			continue
		}
		env[cd.Name] = cv
		ci := &lsp.ConstInfo{Sig: formatConstValSig(cd, cv)}
		switch cv.Kind {
		case ckInt:
			ci.TypeName = "i64"
		case ckFloat:
			ci.TypeName = "f64"
		case ckStr:
			ci.TypeName = "str"
		case ckBool:
			ci.TypeName = "bool"
		}
		out[i] = ci
	}
	return out
}

func (mainLSPBridge) CheckDoc(ws *LSPWorkspace, doc *LSPDoc, wantHints bool) (*diag.Diagnostic, func() map[string]LSPFnProofSummary) {
	merged, d := checkDocCertFreeWithFile(ws, doc)
	if d != nil || !wantHints || merged == nil {
		return d, nil
	}
	docPath := doc.Path
	return nil, func() map[string]LSPFnProofSummary {
		return computeLSPProofHints(merged, docPath)
	}
}

func (mainLSPBridge) VerifyDocViper(ws *LSPWorkspace, doc *LSPDoc, fnName string) (*diag.Diagnostic, *cert.ViperInfo, *diag.Diagnostic, bool) {
	checked, cd := checkDocCertFreeWithFile(ws, doc)
	if cd != nil {
		return cd, nil, nil, false
	}
	if checked == nil {
		return nil, nil, nil, false
	}
	vcfg := defaultViperConfig()
	vcfg.Enabled = true
	vcfg.Incremental = true
	if fnName != "" {
		vcfg.OnlyFns = map[string]bool{fnName: true}
	}
	_, vinfo, _, vdiag := runViperVerify(checked, vcfg)
	return nil, vinfo, vdiag, true
}

func (mainLSPBridge) RunProveAssist(path, text, fnName string, mutateSuggest bool) (*lsp.ProveAssistResult, error) {
	opts := ProveAssistOptions{
		Backend:       "silicon",
		MutateSuggest: mutateSuggest,
		OnlyFns:       map[string]bool{},
	}
	if fnName != "" {
		opts.OnlyFns[fnName] = true
	}
	res, err := runProveAssistSource(path, text, opts)
	if err != nil {
		return nil, err
	}
	return &lsp.ProveAssistResult{
		VerifiedBefore:   res.VerifiedBefore,
		VerifiedAfter:    res.VerifiedAfter,
		LoopInvariants:   res.LoopInvariants,
		EnsuresSuggested: res.EnsuresSuggested,
		BaselineKillRate: res.BaselineKillRate,
		ImprovedKillRate: res.ImprovedKillRate,
		PatchedSource:    res.PatchedSource,
		UnifiedDiff:      res.UnifiedDiff,
		ElapsedMS:        res.ElapsedMS,
	}, nil
}

func formatConstValSig(cd *ConstDecl, cv constVal) string {
	ty := ""
	if cd.Type != nil {
		ty = " " + formatTypeRef(*cd.Type)
	}
	var val string
	switch cv.Kind {
	case ckInt:
		val = fmt.Sprintf(" = %d", cv.IVal)
	case ckFloat:
		if cv.FText != "" {
			val = " = " + cv.FText
		} else {
			val = fmt.Sprintf(" = %g", cv.FVal)
		}
	case ckStr:
		val = fmt.Sprintf(" = %q", cv.SVal)
	case ckBool:
		val = fmt.Sprintf(" = %v", cv.BVal)
	}
	return fmt.Sprintf("const %s%s%s", cd.Name, ty, val)
}
