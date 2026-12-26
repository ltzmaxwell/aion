package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (h *lspTestHarness) callExpectError(method string, params any) (int, string) {
	h.t.Helper()
	h.nextID++
	idRaw := json.RawMessage(fmt.Sprintf("%d", h.nextID))
	req := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  any             `json:"params,omitempty"`
	}{
		JSONRPC: "2.0",
		ID:      idRaw,
		Method:  method,
		Params:  params,
	}
	if err := h.client.writePayload(req); err != nil {
		h.t.Fatalf("write %s failed: %v", method, err)
	}
	for msg := range h.msgs {
		if len(msg.ID) == 0 {
			continue
		}
		if bytes.Equal(msg.ID, idRaw) {
			if msg.Error == nil {
				h.t.Fatalf("expected LSP error on %s, got success result: %v", method, msg.Result)
			}
			return msg.Error.Code, msg.Error.Message
		}
	}
	h.t.Fatalf("server closed before responding to %s", method)
	return 0, ""
}

func TestM87LSPTryAndCoalesceUnwrapping(t *testing.T) {
	tmp := t.TempDir()
	code := `package main

type Config struct {
	Host str
	Port i64
}

func load_cfg() Result[Config, str] {
	return Result[Config, str].Ok(Config{Host: "127.0.0.1", Port: 8080})
}

func maybe_port() Option[i64] {
	return Option[i64].Some(8080)
}

func nested_res() Result[Option[i64], str] {
	return Result[Option[i64], str].Ok(Option[i64].Some(7))
}

func do_work() Result[Unit, str] {
	return Result[Unit, str].Ok(Unit{})
}

func run() Result[i64, str] {
	cfg := load_cfg()?
	port := maybe_port() ?? 9000
	opt := nested_res()?
	u := do_work()?
	_ = opt
	_ = u
	h := cfg.Host
	_ = h
	return Result[i64, str].Ok(port + cfg.Port)
}
`
	filePath := filepath.Join(tmp, "try_demo.ao")
	if err := os.WriteFile(filePath, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	uri := pathToURI(filePath)
	h := startTestLSP(t, tmp)
	_ = h.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        uri,
			"languageId": "aion",
			"version":    1,
			"text":       code,
		},
	})

	// 1. Inlay hints must show unwrapped types (Config, i64, Option[i64], Unit), NOT Result[...].
	var hints []LSPInlayHint
	_ = json.Unmarshal(h.call("textDocument/inlayHint", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range": LSPRange{
			Start: LSPPosition{Line: 0, Character: 0},
			End:   LSPPosition{Line: 40, Character: 0},
		},
	}), &hints)
	labelsByLine := map[int][]string{}
	for _, hint := range hints {
		labelsByLine[hint.Position.Line] = append(labelsByLine[hint.Position.Line], hint.Label)
	}
	cfgLine := findPosInText(t, code, "cfg := load_cfg()?").Line
	portLine := findPosInText(t, code, "port := maybe_port() ?? 9000").Line
	optLine := findPosInText(t, code, "opt := nested_res()?").Line
	uLine := findPosInText(t, code, "u := do_work()?").Line

	checkLineHint := func(line int, want, forbid string) {
		t.Helper()
		joined := strings.Join(labelsByLine[line], " | ")
		if !strings.Contains(joined, want) {
			t.Fatalf("line %d: expected inlay hint containing %q, got %q", line, want, joined)
		}
		if forbid != "" && strings.Contains(joined, forbid) {
			t.Fatalf("line %d: inlay hint must not contain %q, got %q", line, forbid, joined)
		}
	}
	checkLineHint(cfgLine, ": Config", "Result[")
	checkLineHint(portLine, ": i64", "Option[")
	checkLineHint(optLine, ": Option[i64]", "Result[")
	checkLineHint(uLine, ": Unit", "Result[")

	// 2. Hover on `cfg` must show `Config` (unwrapped).
	cfgPos := findPosInText(t, code, "cfg.Host")
	var hov LSPHover
	_ = json.Unmarshal(h.call("textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     cfgPos,
	}), &hov)
	if !strings.Contains(hov.Contents.Value, "Config") || strings.Contains(hov.Contents.Value, "Result[Config") {
		t.Fatalf("expected unwrapped Config hover for cfg, got: %q", hov.Contents.Value)
	}

	// 3. Dot-completion on `cfg.` must offer `Host` and `Port`.
	dotPos := findPosInText(t, code, "cfg.Host")
	dotPos.Character += len("cfg.")
	var comp struct {
		Items []LSPCompletionItem `json:"items"`
	}
	_ = json.Unmarshal(h.call("textDocument/completion", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     dotPos,
	}), &comp)
	foundHost, foundPort := false, false
	for _, it := range comp.Items {
		if it.Label == "Host" {
			foundHost = true
		}
		if it.Label == "Port" {
			foundPort = true
		}
	}
	if !foundHost || !foundPort {
		t.Fatalf("expected Host & Port in cfg. completion, got %+v", comp.Items)
	}

	// 4. Unknown operand in `?` must not panic or emit malformed type.
	badCode := `package main
func broken() i64 {
	x := missing_fn()?
	_ = x
	return 0
}
`
	_ = h.notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": 2},
		"contentChanges": []map[string]any{{"text": badCode}},
	})
	var badHints []LSPInlayHint
	_ = json.Unmarshal(h.call("textDocument/inlayHint", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range": LSPRange{
			Start: LSPPosition{Line: 0, Character: 0},
			End:   LSPPosition{Line: 10, Character: 0},
		},
	}), &badHints)
	for _, bh := range badHints {
		if strings.Contains(bh.Label, "Result[") {
			t.Fatalf("unexpected wrapped Result hint for unknown callee: %+v", bh)
		}
	}
}

func TestM87LSPDeriveJsonDebugAndRenameGuard(t *testing.T) {
	tmp := t.TempDir()
	modelDir := filepath.Join(tmp, "model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	modelCode := `package model

@derive(Json, Debug)
type Account struct {
	ID   i64
	Name str
}

@derive(Json, Debug)
type secret struct {
	Token str
}
`
	if err := os.WriteFile(filepath.Join(modelDir, "model.ao"), []byte(modelCode), 0o644); err != nil {
		t.Fatal(err)
	}

	mainCode := `package main

import "./model"

@derive(Json, Debug)
type User struct {
	Name str
	Age  i64
}

@derive(Json, Debug)
enum Color {
	Red
	Rgb(i64)
}

func demo(u User, c Color, acc model.Account) str {
	s1 := u.to_json()
	s2 := u.debug()
	s3 := c.to_json()
	s4 := acc.to_json()
	res := User_from_json(s1)
	_ = res
	_ = s2
	_ = s3
	_ = s4
	match model.Account_from_json(s4) {
		Ok(a) => { return a.Name }
		Err(_) => { return acc.Name }
	}
}
`
	mainPath := filepath.Join(tmp, "main.ao")
	if err := os.WriteFile(mainPath, []byte(mainCode), 0o644); err != nil {
		t.Fatal(err)
	}
	uri := pathToURI(mainPath)
	h := startTestLSP(t, tmp)
	_ = h.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        uri,
			"languageId": "aion",
			"version":    1,
			"text":       mainCode,
		},
	})

	// 1. Dot-completion on local struct `u.`, enum `c.`, and cross-package struct `acc.`.
	checkDot := func(needle string, want ...string) {
		t.Helper()
		pos := findPosInText(t, mainCode, needle)
		pos.Character += len(needle)
		var comp struct {
			Items []LSPCompletionItem `json:"items"`
		}
		_ = json.Unmarshal(h.call("textDocument/completion", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     pos,
		}), &comp)
		have := map[string]bool{}
		for _, it := range comp.Items {
			have[it.Label] = true
		}
		for _, w := range want {
			if !have[w] {
				t.Fatalf("after %q expected completion %q, got %+v", needle, w, comp.Items)
			}
		}
	}
	checkDot("u.", "to_json", "debug", "Name", "Age")
	checkDot("c.", "to_json", "debug")
	checkDot("acc.", "to_json", "debug", "ID", "Name")

	// 2. Cross-package completion `model.` exposes `Account_from_json` and NOT private `secret_from_json`.
	modelPos := findPosInText(t, mainCode, "model.Account_from_json")
	modelPos.Character += len("model.")
	var pkgComp struct {
		Items []LSPCompletionItem `json:"items"`
	}
	_ = json.Unmarshal(h.call("textDocument/completion", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     modelPos,
	}), &pkgComp)
	hasPubFromJSON, hasPrivFromJSON := false, false
	for _, it := range pkgComp.Items {
		if it.Label == "Account_from_json" {
			hasPubFromJSON = true
		}
		if it.Label == "secret_from_json" {
			hasPrivFromJSON = true
		}
	}
	if !hasPubFromJSON {
		t.Fatalf("expected model.Account_from_json in completion, got %+v", pkgComp.Items)
	}
	if hasPrivFromJSON {
		t.Fatalf("private model.secret_from_json leaked into cross-package completion")
	}

	// 3. Go-to-definition on `u.to_json()` and `User_from_json` lands on `User` type / `@derive`.
	userDeclLine := findPosInText(t, mainCode, "type User struct").Line
	deriveLine := findPosInText(t, mainCode, "@derive(Json, Debug)").Line
	for _, target := range []string{"to_json()", "User_from_json(s1)"} {
		pos := findPosInText(t, mainCode, target)
		var locs []LSPLocationLink
		_ = json.Unmarshal(h.call("textDocument/definition", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     pos,
		}), &locs)
		if len(locs) == 0 {
			t.Fatalf("expected definition location for %q", target)
		}
		gotLine := locs[0].TargetSelectionRange.Start.Line
		if gotLine != deriveLine && gotLine != userDeclLine {
			t.Fatalf("definition for %q landed on line %d, want @derive (%d) or User (%d)", target, gotLine, deriveLine, userDeclLine)
		}
	}

	// 4. documentSymbol must NOT include synthetic derived methods or `<T>_from_json`.
	var syms []LSPDocumentSymbol
	_ = json.Unmarshal(h.call("textDocument/documentSymbol", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	}), &syms)
	for _, s := range syms {
		if s.Name == "User_from_json" || s.Name == "Color_from_json" || s.Name == "to_json" || s.Name == "debug" {
			t.Fatalf("documentSymbol must omit synthetic derived symbol %q", s.Name)
		}
	}

	// 5. Rename guard: refuse renaming derived method, `<T>_from_json`, AND `User` (which has `<T>_from_json` refs).
	for _, target := range []string{"to_json()", "User_from_json(s1)", "User struct"} {
		pos := findPosInText(t, mainCode, target)
		_, msg := h.callExpectError("textDocument/prepareRename", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     pos,
		})
		if msg == "" {
			t.Fatalf("expected non-empty refusal message for prepareRename on %q", target)
		}
	}
}

// What @derive writes for a generic type is known to the editor too, with its type parameters.
func TestLSPDerivedOfGenericTypes(t *testing.T) {
	tmp := t.TempDir()
	code := `package main

@derive(Json, Debug)
type Box[T] struct {
	Item T
}

type User struct {
	Name str
}

func show(b Box[i64]) str {
	return b.to_json()
}

func read(raw str) Result[i64, str] {
	got := Box_from_json[i64](raw)?
	return Result[i64, str].Ok(got.Item)
}
`
	path := filepath.Join(tmp, "main.ao")
	if err := os.WriteFile(path, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	uri := pathToURI(path)
	h := startTestLSP(t, tmp)
	_ = h.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": uri, "languageId": "aion", "version": 1, "text": code},
	})
	at := func(needle string, plus int) map[string]any {
		pos := findPosInText(t, code, needle)
		pos.Character += plus
		return map[string]any{"textDocument": map[string]any{"uri": uri}, "position": pos}
	}
	for _, c := range []struct {
		needle string
		plus   int
		want   string
	}{
		{"to_json()", 1, "to_json() str"},
		{"Box_from_json", 1, "func Box_from_json[T](raw str) Result[Box[T], str]"},
		{"got :=", 1, "Box[i64]"},
		{"got.Item", 5, "T"},
	} {
		var hov LSPHover
		_ = json.Unmarshal(h.call("textDocument/hover", at(c.needle, c.plus)), &hov)
		if !strings.Contains(hov.Contents.Value, c.want) {
			t.Errorf("hover on %q: want %q, got %q", c.needle, c.want, hov.Contents.Value)
		}
	}
	for needle, want := range map[string][]string{"b.": {"Item", "to_json", "debug"}, "got.": {"Item", "to_json", "debug"}} {
		var comp struct {
			Items []LSPCompletionItem `json:"items"`
		}
		_ = json.Unmarshal(h.call("textDocument/completion", at(needle, len(needle))), &comp)
		have := map[string]bool{}
		for _, it := range comp.Items {
			have[it.Label] = true
		}
		for _, w := range want {
			if !have[w] {
				t.Errorf("after %q: no %q in %+v", needle, w, comp.Items)
			}
		}
	}
	if _, msg := h.callExpectError("textDocument/prepareRename", at("Box[T]", 0)); !strings.Contains(msg, "Box_from_json") {
		t.Errorf("rename of Box while Box_from_json is used: %q", msg)
	}
}

func TestM87LSPPreludeResultOptionAndUnit(t *testing.T) {
	tmp := t.TempDir()
	code := `package main

func make_ok() Result[Unit, str] {
	var o Option[i64] = Option[i64].Some(1)
	_ = o
	return Result[Unit, str].Ok(Unit{})
}
`
	filePath := filepath.Join(tmp, "prelude_demo.ao")
	if err := os.WriteFile(filePath, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	uri := pathToURI(filePath)
	h := startTestLSP(t, tmp)
	_ = h.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        uri,
			"languageId": "aion",
			"version":    1,
			"text":       code,
		},
	})

	// 1. Hover on Result, Option, Unit returns prelude docs.
	for _, sym := range []string{"Result", "Option", "Unit"} {
		pos := findPosInText(t, code, sym)
		var hov LSPHover
		_ = json.Unmarshal(h.call("textDocument/hover", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     pos,
		}), &hov)
		if !strings.Contains(hov.Contents.Value, sym) {
			t.Fatalf("expected prelude hover for %q, got %q", sym, hov.Contents.Value)
		}
		// Prelude symbols must refuse rename.
		_, msg := h.callExpectError("textDocument/prepareRename", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     pos,
		})
		if msg == "" {
			t.Fatalf("expected rename refusal for prelude %q", sym)
		}
	}

	// 2. Dot completion on `Result[Unit, str].` and `Option[i64].`.
	checkEnumDot := func(prefix string, want ...string) {
		t.Helper()
		pos := findPosInText(t, code, prefix)
		pos.Character += len(prefix)
		var comp struct {
			Items []LSPCompletionItem `json:"items"`
		}
		_ = json.Unmarshal(h.call("textDocument/completion", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     pos,
		}), &comp)
		have := map[string]bool{}
		for _, it := range comp.Items {
			have[it.Label] = true
		}
		for _, w := range want {
			if !have[w] {
				t.Fatalf("after %q expected variant %q, got %+v", prefix, w, comp.Items)
			}
		}
	}
	checkEnumDot("Result[Unit, str].", "Ok", "Err")
	checkEnumDot("Option[i64].", "Some", "None")
}

func TestM87LSPProofInvisibilityUX(t *testing.T) {
	tmp := t.TempDir()
	code := `package main

func trivial(x i64) i64 {
	return x
}

func rev_sum(xs []i64) i64
	requires len(xs) <= 1000
	ensures result >= 0
{
	var acc i64 = 0
	var i i64 = len(xs) - 1
	for i >= 0
		invariant acc >= 0
	{
		v := xs[i]
		if v >= 0 && v <= 1000 && acc <= 1000000 {
			acc = acc + v
		}
		i = i - 1
	}
	return acc
}
`
	filePath := filepath.Join(tmp, "proof_ux.ao")
	if err := os.WriteFile(filePath, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	uri := pathToURI(filePath)
	h := startTestLSP(t, tmp)
	_ = h.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        uri,
			"languageId": "aion",
			"version":    1,
			"text":       code,
		},
	})

	revLine := findPosInText(t, code, "func rev_sum").Line
	trivLine := findPosInText(t, code, "func trivial").Line

	// Wait up to 3s for background Tier-1 proof hints to populate.
	var foundRevPill string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var hints []LSPInlayHint
		_ = json.Unmarshal(h.call("textDocument/inlayHint", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"range": LSPRange{
				Start: LSPPosition{Line: 0, Character: 0},
				End:   LSPPosition{Line: 25, Character: 0},
			},
		}), &hints)
		for _, hint := range hints {
			if hint.Position.Line == trivLine && (strings.Contains(hint.Label, "proven") || strings.Contains(hint.Label, "elided")) {
				t.Fatalf("trivial function should not receive a proof inlay pill, got %q", hint.Label)
			}
			if hint.Position.Line == revLine && strings.Contains(hint.Label, "elided") {
				foundRevPill = hint.Label
			}
		}
		if foundRevPill != "" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if foundRevPill == "" {
		t.Fatalf("expected Tier-1 proof & elision inlay pill on rev_sum line %d", revLine)
	}
	if !strings.Contains(foundRevPill, "Tier-1") {
		t.Fatalf("expected honest Tier-1 qualifier in proof pill, got %q", foundRevPill)
	}

	// Hover on `rev_sum` must include Tier-1 proof & check-elision breakdown.
	revPos := findPosInText(t, code, "rev_sum")
	var hov LSPHover
	_ = json.Unmarshal(h.call("textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     revPos,
	}), &hov)
	if !strings.Contains(hov.Contents.Value, "Tier-1") || !strings.Contains(hov.Contents.Value, "elided") {
		t.Fatalf("expected Tier-1 proof & elision breakdown in hover, got:\n%s", hov.Contents.Value)
	}

	// CodeLens on `rev_sum` must include live Tier-1 status while preserving `aion.viperVerifyFn`.
	var lenses []LSPCodeLens
	_ = json.Unmarshal(h.call("textDocument/codeLens", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	}), &lenses)
	if len(lenses) != 1 || lenses[0].Command == nil || lenses[0].Command.Command != "aion.viperVerifyFn" {
		t.Fatalf("expected 1 aion.viperVerifyFn CodeLens on rev_sum, got %+v", lenses)
	}
	if !strings.Contains(lenses[0].Command.Title, "elided") {
		t.Fatalf("expected CodeLens title to surface live elision count, got %q", lenses[0].Command.Title)
	}

	// Editing the document with an invalid body clears stale proof hints.
	brokenCode := `package main
func rev_sum(xs []i64) i64 {
	return nope_unknown_ident
}
`
	_ = h.notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": 2},
		"contentChanges": []map[string]any{{"text": brokenCode}},
	})
	var afterHints []LSPInlayHint
	_ = json.Unmarshal(h.call("textDocument/inlayHint", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range": LSPRange{
			Start: LSPPosition{Line: 0, Character: 0},
			End:   LSPPosition{Line: 10, Character: 0},
		},
	}), &afterHints)
	for _, ah := range afterHints {
		if strings.Contains(ah.Label, "elided") || strings.Contains(ah.Label, "proven") {
			t.Fatalf("stale proof hint survived didChange: %+v", ah)
		}
	}
}

func TestM87CountdownLoopInvariantInferencePositive(t *testing.T) {
	// Zero manual `invariant` annotations: automatic countdown relational bound `len(xs) - i >= 1`
	// and constant upper bound `k <= 10` must elide bounds & arithmetic checks cleanly.
	src := `package main

func rev_sum(xs []i64) i64 {
	var acc i64 = 0
	var i i64 = len(xs) - 1
	for i >= 0 {
		v := xs[i]
		if v >= 0 && v <= 1000 && acc >= 0 && acc <= 1000000 {
			acc = acc + v
		}
		i = i - 1
	}
	return acc
}

func const_countdown() i64 {
	var acc i64 = 0
	var k i64 = 10
	for k >= 0 {
		proof_assert(k <= 10)
		sq := k * k
		if acc >= 0 && acc <= 100000 {
			acc = acc + sq
		}
		k = k - 1
	}
	return acc
}

func main() i64 {
	var a []i64 = make([]i64, 4)
	a[0] = 10
	a[1] = 20
	a[2] = 30
	a[3] = 40
	var empty []i64 = make([]i64, 0)
	r1 := rev_sum(a)
	r2 := rev_sum(empty)
	r3 := const_countdown()
	print_i64(r1)
	print_str("\n")
	print_i64(r2)
	print_str("\n")
	print_i64(r3)
	print_str("\n")
	return 0
}
`
	outOpt, errOpt, codeOpt, stats := compileAndRunAion(t, src, false)
	if codeOpt != 0 {
		t.Fatalf("opt run failed (code=%d): stderr=%s", codeOpt, errOpt)
	}
	outNoOpt, errNoOpt, codeNoOpt, _ := compileAndRunAion(t, src, true)
	if codeNoOpt != 0 {
		t.Fatalf("no-opt run failed (code=%d): stderr=%s", codeNoOpt, errNoOpt)
	}
	if outOpt != outNoOpt {
		t.Fatalf("opt vs no-opt mismatch:\nopt:   %q\nnoopt: %q", outOpt, outNoOpt)
	}
	if outOpt != "100\n0\n385\n" {
		t.Fatalf("unexpected output: %q", outOpt)
	}
	if stats.BoundsElided < 1 {
		t.Fatalf("expected automatic countdown loop to elide xs[i] bounds check, got stats=%+v", stats)
	}
}

func TestM87CountdownLoopInvariantSoundnessNegatives(t *testing.T) {
	// 1. Decrement BEFORE indexing must trap on i == -1 (MUST NOT elide bounds check!).
	t.Run("decrement_before_index_must_trap", func(t *testing.T) {
		src := `package main

func bad_rev(xs []i64) i64 {
	var acc i64 = 0
	var i i64 = len(xs) - 1
	for i >= 0 {
		i = i - 1
		v := xs[i]
		if v >= 0 && v <= 100 && acc >= 0 && acc <= 10000 {
			acc = acc + v
		}
	}
	return acc
}

func main() i64 {
	var a []i64 = make([]i64, 2)
	a[0] = 5
	a[1] = 7
	return bad_rev(a)
}
`
		_, _, codeOpt, _ := compileAndRunAion(t, src, false)
		_, _, codeNoOpt, _ := compileAndRunAion(t, src, true)
		if codeOpt == 0 || codeNoOpt == 0 {
			t.Fatalf("expected both opt (%d) and no-opt (%d) to trap on xs[-1]", codeOpt, codeNoOpt)
		}
	})

	// 2. Rebinding/shrinking slice inside countdown loop must NOT assume len(xs) stayed >= i + 1!
	t.Run("shrinking_slice_in_countdown_must_trap", func(t *testing.T) {
		src := `package main

func shrink_rev(xs []i64) i64 {
	var ys []i64 = xs
	var acc i64 = 0
	var i i64 = len(ys) - 1
	for i >= 0 {
		ys = make([]i64, 0)
		v := ys[i]
		if v >= 0 && v <= 100 && acc >= 0 && acc <= 10000 {
			acc = acc + v
		}
		i = i - 1
	}
	return acc
}

func main() i64 {
	var a []i64 = make([]i64, 2)
	a[0] = 5
	a[1] = 7
	return shrink_rev(a)
}
`
		_, _, codeOpt, _ := compileAndRunAion(t, src, false)
		_, _, codeNoOpt, _ := compileAndRunAion(t, src, true)
		if codeOpt == 0 || codeNoOpt == 0 {
			t.Fatalf("expected both opt (%d) and no-opt (%d) to trap after shrinking slice", codeOpt, codeNoOpt)
		}
	})

	// 3. Countdown hitting INT64_MIN must still trap on signed subtraction underflow!
	t.Run("int64_min_underflow_must_trap", func(t *testing.T) {
		src := `package main

func min_countdown() i64 {
	var i i64 = -9223372036854775807
	for i >= -9223372036854775807 - 1 {
		i = i - 1
	}
	return i
}

func main() i64 {
	return min_countdown()
}
`
		_, _, codeOpt, _ := compileAndRunAion(t, src, false)
		_, _, codeNoOpt, _ := compileAndRunAion(t, src, true)
		if codeOpt == 0 || codeNoOpt == 0 {
			t.Fatalf("expected both opt (%d) and no-opt (%d) to trap on INT64_MIN - 1", codeOpt, codeNoOpt)
		}
	})

	// 4. Target variable mutated via `mut` helper inside countdown loop must NOT keep `m - i >= 1`!
	t.Run("mutated_target_in_countdown_must_trap", func(t *testing.T) {
		src := `package main

func reset_zero(mut x i64) {
	x = 0
}

func bad_target(xs []i64) i64 {
	var m i64 = len(xs)
	var i i64 = m - 1
	var acc i64 = 0
	for i >= 0 {
		reset_zero(mut m)
		// If prover wrongly assumed m - i >= 1, it would think m - i - 1 >= 0;
		// at runtime m == 0 so m - i - 1 is negative and must trap on xs[...].
		acc = acc + xs[m - i]
		i = i - 1
	}
	return acc
}

func main() i64 {
	var a []i64 = make([]i64, 3)
	a[0] = 1
	a[1] = 2
	a[2] = 3
	return bad_target(a)
}
`
		_, _, codeOpt, _ := compileAndRunAion(t, src, false)
		_, _, codeNoOpt, _ := compileAndRunAion(t, src, true)
		if codeOpt == 0 || codeNoOpt == 0 {
			t.Fatalf("expected both opt (%d) and no-opt (%d) to trap when target m is mutated", codeOpt, codeNoOpt)
		}
	})
}
