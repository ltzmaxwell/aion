package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// JSON-RPC 2.0 framing over stdio for `aionc lsp`.

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type lspTransport struct {
	r  *bufio.Reader
	w  *bufio.Writer
	mu sync.Mutex
}

func newLSPTransport(in io.Reader, out io.Writer) *lspTransport {
	return &lspTransport{
		r: bufio.NewReaderSize(in, 64*1024),
		w: bufio.NewWriterSize(out, 64*1024),
	}
}

// badMessage is a message that cannot be used; the ones after it still can.
type badMessage struct {
	code int
	text string
}

func (e *badMessage) Error() string { return e.text }

const maxLSPMessage = 1 << 28

func (t *lspTransport) ReadMessage() (*rpcMessage, error) {
	contentLength := -1
	var bad error
	for {
		line, err := t.r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		// After a bad header its body is read as a line that ends in the next header.
		if i := strings.LastIndex(strings.ToLower(line), "content-length:"); i > 0 {
			line = line[i:]
		}
		if colon := strings.IndexByte(line, ':'); colon > 0 {
			key := strings.ToLower(strings.TrimSpace(line[:colon]))
			val := strings.TrimSpace(line[colon+1:])
			if key == "content-length" {
				n, err := strconv.Atoi(val)
				if err != nil || n < 0 || n > maxLSPMessage {
					bad = &badMessage{-32700, fmt.Sprintf("invalid Content-Length %q", val)}
					continue
				}
				contentLength, bad = n, nil
			}
		}
	}
	if bad != nil {
		return nil, bad
	}
	if contentLength < 0 {
		return nil, &badMessage{-32700, "missing Content-Length header"}
	}
	buf := make([]byte, contentLength)
	if _, err := io.ReadFull(t.r, buf); err != nil {
		return nil, err
	}
	var msg rpcMessage
	if err := json.Unmarshal(buf, &msg); err != nil {
		code := -32700
		if json.Valid(buf) {
			code = -32600 // JSON, but not a request
		}
		return nil, &badMessage{code, err.Error()}
	}
	return &msg, nil
}

func (t *lspTransport) writePayload(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, err := fmt.Fprintf(t.w, "Content-Length: %d\r\n\r\n", len(b)); err != nil {
		return err
	}
	if _, err := t.w.Write(b); err != nil {
		return err
	}
	return t.w.Flush()
}

func (t *lspTransport) WriteResponse(id json.RawMessage, result any) error {
	resp := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}
	return t.writePayload(resp)
}

func (t *lspTransport) WriteError(id json.RawMessage, code int, msg string) error {
	resp := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *rpcError       `json:"error"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: msg},
	}
	return t.writePayload(resp)
}

func (t *lspTransport) WriteNotification(method string, params any) error {
	notif := struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
	}{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	return t.writePayload(notif)
}

// LSP 3.17 core types

type LSPPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type LSPRange struct {
	Start LSPPosition `json:"start"`
	End   LSPPosition `json:"end"`
}

type LSPLocation struct {
	URI   string   `json:"uri"`
	Range LSPRange `json:"range"`
}

type LSPLocationLink struct {
	OriginSelectionRange *LSPRange `json:"originSelectionRange,omitempty"`
	TargetURI            string    `json:"targetUri"`
	TargetRange          LSPRange  `json:"targetRange"`
	TargetSelectionRange LSPRange  `json:"targetSelectionRange"`
}

type LSPDiagnostic struct {
	Range    LSPRange `json:"range"`
	Severity int      `json:"severity"` // 1=Error, 2=Warning, 3=Info, 4=Hint
	Code     string   `json:"code,omitempty"`
	Source   string   `json:"source,omitempty"`
	Message  string   `json:"message"`
}

type LSPPublishDiagnosticsParams struct {
	URI         string          `json:"uri"`
	Diagnostics []LSPDiagnostic `json:"diagnostics"`
}

type LSPMarkupContent struct {
	Kind  string `json:"kind"` // "markdown" | "plaintext"
	Value string `json:"value"`
}

type LSPHover struct {
	Contents LSPMarkupContent `json:"contents"`
	Range    *LSPRange        `json:"range,omitempty"`
}

// SymbolKind values per LSP 3.17
const (
	SymKindFile      = 1
	SymKindModule    = 2
	SymKindPackage   = 4
	SymKindMethod    = 6
	SymKindField     = 8
	SymKindEnum      = 10
	SymKindInterface = 11
	SymKindFunction  = 12
	SymKindVariable  = 13
	SymKindConstant  = 14
	SymKindEnumMem   = 22
	SymKindStruct    = 23
)

type LSPDocumentSymbol struct {
	Name           string              `json:"name"`
	Detail         string              `json:"detail,omitempty"`
	Kind           int                 `json:"kind"`
	Range          LSPRange            `json:"range"`
	SelectionRange LSPRange            `json:"selectionRange"`
	Children       []LSPDocumentSymbol `json:"children,omitempty"`
}

type LSPSymbolInformation struct {
	Name          string      `json:"name"`
	Kind          int         `json:"kind"`
	Location      LSPLocation `json:"location"`
	ContainerName string      `json:"containerName,omitempty"`
}

const (
	HighlightText  = 1
	HighlightRead  = 2
	HighlightWrite = 3
)

type LSPDocumentHighlight struct {
	Range LSPRange `json:"range"`
	Kind  int      `json:"kind"`
}

type LSPCallHierarchyItem struct {
	Name           string   `json:"name"`
	Kind           int      `json:"kind"`
	Detail         string   `json:"detail,omitempty"`
	URI            string   `json:"uri"`
	Range          LSPRange `json:"range"`
	SelectionRange LSPRange `json:"selectionRange"`
	Data           any      `json:"data,omitempty"`
}

type LSPCallHierarchyIncomingCall struct {
	From       LSPCallHierarchyItem `json:"from"`
	FromRanges []LSPRange           `json:"fromRanges"`
}

type LSPCallHierarchyOutgoingCall struct {
	To         LSPCallHierarchyItem `json:"to"`
	FromRanges []LSPRange           `json:"fromRanges"`
}

// CompletionItemKind values per LSP 3.17
const (
	CompKindMethod    = 2
	CompKindFunction  = 3
	CompKindField     = 5
	CompKindVariable  = 6
	CompKindInterface = 8
	CompKindModule    = 9
	CompKindEnum      = 13
	CompKindKeyword   = 14
	CompKindEnumMem   = 20
	CompKindConstant  = 21
	CompKindStruct    = 22
	CompKindTypeParam = 25
)

type LSPCompletionItem struct {
	Label         string            `json:"label"`
	Kind          int               `json:"kind,omitempty"`
	Detail        string            `json:"detail,omitempty"`
	Documentation *LSPMarkupContent `json:"documentation,omitempty"`
	SortText      string            `json:"sortText,omitempty"`
}

type LSPCompletionList struct {
	IsIncomplete bool                `json:"isIncomplete"`
	Items        []LSPCompletionItem `json:"items"`
}

type LSPParameterInformation struct {
	Label string `json:"label"`
}

type LSPSignatureInformation struct {
	Label           string                    `json:"label"`
	Documentation   *LSPMarkupContent         `json:"documentation,omitempty"`
	Parameters      []LSPParameterInformation `json:"parameters,omitempty"`
	ActiveParameter int                       `json:"activeParameter"`
}

type LSPSignatureHelp struct {
	Signatures      []LSPSignatureInformation `json:"signatures"`
	ActiveSignature int                       `json:"activeSignature"`
	ActiveParameter int                       `json:"activeParameter"`
}

type LSPInlayHint struct {
	Position     LSPPosition `json:"position"`
	Label        string      `json:"label"`
	Kind         int         `json:"kind,omitempty"` // 1=Type, 2=Parameter
	PaddingLeft  bool        `json:"paddingLeft,omitempty"`
	PaddingRight bool        `json:"paddingRight,omitempty"`
}

type LSPTextEdit struct {
	Range   LSPRange `json:"range"`
	NewText string   `json:"newText"`
}

type LSPWorkspaceEdit struct {
	Changes map[string][]LSPTextEdit `json:"changes,omitempty"`
}

type LSPPrepareRenameResult struct {
	Range       LSPRange `json:"range"`
	Placeholder string   `json:"placeholder"`
}

type LSPFoldingRange struct {
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
	Kind      string `json:"kind,omitempty"` // "comment" | "imports" | "region"
}

type LSPCommand struct {
	Title     string `json:"title"`
	Command   string `json:"command"`
	Arguments []any  `json:"arguments,omitempty"`
}

type LSPCodeLens struct {
	Range   LSPRange    `json:"range"`
	Command *LSPCommand `json:"command,omitempty"`
	Data    any         `json:"data,omitempty"`
}

// URI <-> filesystem path helpers

func uriToPath(uri string) string {
	if !strings.HasPrefix(uri, "file://") {
		return filepath.Clean(uri)
	}
	u, err := url.Parse(uri)
	if err != nil {
		return filepath.Clean(strings.TrimPrefix(uri, "file://"))
	}
	p := u.Path
	if decoded, err := url.PathUnescape(p); err == nil {
		p = decoded
	}
	return filepath.Clean(p)
}

func pathToURI(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	return u.String()
}

// Line/column conversion between 1-based UTF-8 byte spans (aionc lexer) and 0-based UTF-16 LSP positions.

func utf16RuneLen(r rune) int {
	if r >= 0x10000 {
		return 2
	}
	return 1
}

func byteColToUTF16(line string, col1 int) int {
	if col1 <= 1 {
		return 0
	}
	target := col1 - 1
	if target > len(line) {
		target = len(line)
	}
	u16 := 0
	for i, r := range line {
		if i >= target {
			break
		}
		u16 += utf16RuneLen(r)
	}
	return u16
}

func utf16ToByteCol1(line string, char0 int) int {
	if char0 <= 0 {
		return 1
	}
	u16 := 0
	for i, r := range line {
		if u16 >= char0 {
			return i + 1
		}
		u16 += utf16RuneLen(r)
	}
	return len(line) + 1
}

func spanToLSPRange(lines []string, sp Span) LSPRange {
	line0 := sp.Line - 1
	if line0 < 0 {
		line0 = 0
	}
	lineText := ""
	if line0 < len(lines) {
		lineText = lines[line0]
	}
	startChar := byteColToUTF16(lineText, sp.Col)
	endCol := sp.EndCol
	if endCol <= sp.Col {
		endCol = sp.Col + 1
	}
	endChar := byteColToUTF16(lineText, endCol)
	return LSPRange{
		Start: LSPPosition{Line: line0, Character: startChar},
		End:   LSPPosition{Line: line0, Character: endChar},
	}
}

func spansToLSPRange(lines []string, startSp, endSp Span) LSPRange {
	if endSp.Line <= 0 {
		return spanToLSPRange(lines, startSp)
	}
	rStart := spanToLSPRange(lines, startSp)
	rEnd := spanToLSPRange(lines, endSp)
	if rEnd.End.Line < rStart.Start.Line || (rEnd.End.Line == rStart.Start.Line && rEnd.End.Character < rStart.Start.Character) {
		return rStart
	}
	return LSPRange{Start: rStart.Start, End: rEnd.End}
}
