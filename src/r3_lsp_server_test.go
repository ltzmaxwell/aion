package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func docAt(path string, pos LSPPosition) map[string]any {
	return map[string]any{
		"textDocument": map[string]any{"uri": pathToURI(path)},
		"position":     map[string]any{"line": pos.Line, "character": pos.Character},
	}
}

func completionLabels(t *testing.T, h *lspTestHarness, path string, pos LSPPosition) string {
	t.Helper()
	var list struct {
		Items []LSPCompletionItem `json:"items"`
	}
	if err := json.Unmarshal(h.call("textDocument/completion", docAt(path, pos)), &list); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range list.Items {
		out = append(out, it.Label)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// An error must stay visible while the file is edited, whatever its size.
func TestLSPLargeFileKeepsErrors(t *testing.T) {
	var b strings.Builder
	b.WriteString("package main\nfunc main() i64 {\n    return missing\n}\n")
	for i := 0; b.Len() < 200000; i++ {
		fmt.Fprintf(&b, "func f%d(x i64) i64 { return x } // padding padding padding padding\n", i)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "big.ao")
	h := startTestLSP(t, dir)
	openDoc(h, path, b.String())
	if d := nextDiags(h, path); len(d) != 1 {
		t.Fatalf("on open: %v", d)
	}
	changeDoc(h, path, b.String()+"// edited\n")
	if d := nextDiags(h, path); len(d) != 1 {
		t.Fatalf("after an edit: %v", d)
	}
}

// An edit that breaks or repairs another open file must be shown there.
func TestLSPRechecksOpenFilesThatUseTheEditedOne(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"shop/a.ao":      "package shop\nfunc price() i64 {\n    var n i64 = base()\n    return n + 1\n}\n",
		"shop/b.ao":      "package shop\nfunc base() i64 { return 41 }\n",
		"shop/b_test.ao": "package shop\nfunc test_base() {\n    var n i64 = base()\n    assert(n == 41)\n}\n",
		"main.ao":        "package main\nimport \"./shop\"\nfunc main() i64 {\n    var n i64 = shop.base()\n    return n - 41\n}\n",
	})
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	h := startTestLSP(t, dir)
	b := filepath.Join(dir, "shop/b.ao")
	users := []string{"main.ao", "shop/a.ao", "shop/b_test.ao"}
	for _, name := range append(users, "shop/b.ao") {
		openDoc(h, filepath.Join(dir, name), read(name))
		if d := nextDiags(h, filepath.Join(dir, name)); len(d) != 0 {
			t.Fatalf("%s: %v", name, d)
		}
	}
	changeDoc(h, b, strings.Replace(read("shop/b.ao"), "i64 { return 41 }", "str { return \"41\" }", 1))
	for _, name := range users {
		if d := nextDiags(h, filepath.Join(dir, name)); len(d) != 1 {
			t.Errorf("%s after the edit: %v", name, d)
		}
	}
	// Closing without saving brings the old text back.
	h.notify("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": pathToURI(b)}})
	for _, name := range users {
		if d := nextDiags(h, filepath.Join(dir, name)); len(d) != 0 {
			t.Errorf("%s after closing: %v", name, d)
		}
	}
	// Other programs change files too.
	if err := os.WriteFile(b, []byte("package shop\nfunc base() str { return \"41\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.notify("workspace/didChangeWatchedFiles", map[string]any{"changes": []map[string]any{{"uri": pathToURI(b), "type": 2}}})
	if d := nextDiags(h, filepath.Join(dir, "shop/a.ao")); len(d) != 1 {
		t.Errorf("after a change on disk: %v", d)
	}
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	h.notify("workspace/didChangeWatchedFiles", map[string]any{"changes": []map[string]any{{"uri": pathToURI(b), "type": 3}}})
	var found []map[string]any
	if err := json.Unmarshal(h.call("workspace/symbol", map[string]any{"query": "base"}), &found); err != nil {
		t.Fatal(err)
	}
	for _, sym := range found {
		if sym["name"] == "base" {
			t.Errorf("a deleted file still offers %v", sym)
		}
	}
}

func TestLSPCompletionFollowsBlocks(t *testing.T) {
	src := `package main
type P struct { px i64 }
type Q struct { qx i64 }
func main() i64 {
    v := P{px: 1}
    if v.px == 1 {
        v := Q{qx: 2}
        inner := v.qx
        print_i64(inner)
    }
    print_i64(v.px)
    return 0
}
func g(abc P) i64 {
    return abc.px
}
`
	dir := t.TempDir()
	path := filepath.Join(dir, "a.ao")
	h := startTestLSP(t, dir)
	openDoc(h, path, src)
	after := func(text, needle string) LSPPosition {
		p := findPosInText(t, text, needle)
		p.Character += len(needle)
		return p
	}
	if got := completionLabels(t, h, path, after(src, "print_i64(v.")); got != "px" {
		t.Errorf("after the block: %q, want px", got)
	}
	if got := completionLabels(t, h, path, after(src, "inner := v.")); got != "qx" {
		t.Errorf("inside the block: %q, want qx", got)
	}
	half := strings.Replace(src, "print_i64(v.px)", "print_i64(v.", 1)
	changeDoc(h, path, half)
	if got := completionLabels(t, h, path, after(half, "print_i64(v.")); got != "px" {
		t.Errorf("half-typed: %q, want px", got)
	}
	// A line added above must not shift what the rest of the file means.
	moved := strings.Replace(src, "    print_i64(v.px)", "\n\n    print_i64(v.", 1)
	changeDoc(h, path, moved)
	if got := completionLabels(t, h, path, after(moved, "print_i64(v.")); got != "px" {
		t.Errorf("half-typed below new lines: %q, want px", got)
	}
	changeDoc(h, path, src)
	if got := completionLabels(t, h, path, after(src, "    print_i64(")); strings.Contains(" "+got+" ", " abc ") {
		t.Errorf("a parameter of another function is offered: %q", got)
	}
	end := findPosInText(t, src, "    return 0")
	if got := completionLabels(t, h, path, end); strings.Contains(" "+got+" ", " inner ") {
		t.Errorf("a name of an ended block is offered: %q", got)
	}
}

func TestLSPCompoundAssignmentIsOneReference(t *testing.T) {
	src := "package main\nfunc main() i64 {\n    var acc i64 = 1\n    acc += 5\n    return acc - 6\n}\n"
	dir := t.TempDir()
	path := filepath.Join(dir, "a.ao")
	h := startTestLSP(t, dir)
	openDoc(h, path, src)
	p := docAt(path, findPosInText(t, src, "acc"))
	p["context"] = map[string]any{"includeDeclaration": true}
	var locs []LSPLocation
	if err := json.Unmarshal(h.call("textDocument/references", p), &locs); err != nil {
		t.Fatal(err)
	}
	if len(locs) != 3 {
		t.Errorf("%d references, want 3: %v", len(locs), locs)
	}
}

// Positions of the last valid text must not be used on a newer one.
func TestLSPReferencesInBrokenText(t *testing.T) {
	src := "package main\nfunc pay(amount i64, fee i64) i64 {\n    total := amount - fee\n    return total\n}\n"
	broken := strings.Replace(src, "    total :=", "    base := (\n    total :=", 1)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.ao")
	h := startTestLSP(t, dir)
	openDoc(h, path, src)
	changeDoc(h, path, broken)
	p := docAt(path, findPosInText(t, broken, "amount"))
	p["context"] = map[string]any{"includeDeclaration": true}
	var locs []LSPLocation
	if err := json.Unmarshal(h.call("textDocument/references", p), &locs); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(broken, "\n")
	for _, l := range locs {
		if got := lines[l.Range.Start.Line][l.Range.Start.Character:l.Range.End.Character]; got != "amount" {
			t.Errorf("line %d: %q", l.Range.Start.Line+1, got)
		}
	}
	if len(locs) != 2 {
		t.Errorf("%d references, want 2", len(locs))
	}
}

func TestLSPSurvivesBadMessages(t *testing.T) {
	for name, raw := range map[string]string{
		"not JSON":           "Content-Length: 5\r\n\r\n{\"a\":",
		"not an object":      "Content-Length: 5\r\n\r\n[1,2]",
		"wrong field type":   "Content-Length: 12\r\n\r\n{\"method\":7}",
		"negative length":    "Content-Length: -4\r\n\r\n",
		"length not number":  "Content-Length: many\r\n\r\n{\"jsonrpc\":\"2.0\"}",
		"huge length":        "Content-Length: 99999999999999\r\n\r\n",
		"no length":          "X-Other: 1\r\n\r\n",
		"params of any kind": "Content-Length: 60\r\n\r\n" + fmt.Sprintf("%-60s", `{"jsonrpc":"2.0","method":"textDocument/didOpen","params":7}`),
	} {
		raw := raw
		t.Run(name, func(t *testing.T) {
			h := startTestLSP(t, t.TempDir())
			if _, err := h.client.w.WriteString(raw); err != nil {
				t.Fatal(err)
			}
			if err := h.client.w.Flush(); err != nil {
				t.Fatal(err)
			}
			if h.call("workspace/symbol", map[string]any{"query": "x"}) == nil {
				t.Fatal("no answer after the bad message")
			}
		})
	}
}
