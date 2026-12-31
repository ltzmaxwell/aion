package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

const twoConfigs = `package main

import "./netlib"
import "./disklib"

type Both struct {
    net netlib.Config
    disk disklib.Config
}

func pick(m netlib.Mode) i64 {
    match m {
        netlib.Mode.Fast(n) => { return n }
        netlib.Mode.Slow => { return 0 }
    }
}

func main() i64 {
    b := Both{net: netlib.Config{Port: 1}, disk: disklib.Config{Path: "x", Size: 200}}
    made := netlib.New(7)
    fast := netlib.Mode.Fast(2)
    slow := disklib.Mode.Slow
    all := b.net.Total() + made.Total() + made.Port + b.disk.Size
    return all + pick(fast)
}
`

func editorOn(t *testing.T, root, file string) (*LSPServer, func(needle string, skip int) json.RawMessage) {
	t.Helper()
	srv := newLSPServer(nil, newLSPWorkspace(root), false)
	srv.WS().IndexWorkspace()
	doc := srv.WS().Doc(filepath.Join(root, file))
	if doc == nil {
		t.Fatalf("%s is not indexed", file)
	}
	return srv, func(needle string, skip int) json.RawMessage {
		pos := findPosInText(t, doc.Text, needle)
		pos.Character += skip
		raw, _ := json.Marshal(map[string]any{"textDocument": map[string]any{"uri": doc.URI}, "position": pos,
			"context": map[string]any{"includeDeclaration": true}})
		return raw
	}
}

func TestEditorKeepsSameNamedTypesApart(t *testing.T) {
	root := writeTree(t, map[string]string{"netlib/netlib.ao": netLib, "disklib/disklib.ao": diskLib, "main.ao": twoConfigs})
	srv, at := editorOn(t, root, "main.ao")
	for _, tc := range []struct {
		needle string
		skip   int
		pkg    string
		line   string // the declaration it goes to
	}{
		{"netlib.Config", 7, "netlib", "type Config struct"},
		{"disklib.Config", 8, "disklib", "type Config struct"},
		{"netlib.Mode)", 7, "netlib", "enum Mode"},
		{"netlib.Mode.Fast(n)", 7, "netlib", "enum Mode"},
		{"netlib.Mode.Fast(n)", 12, "netlib", "enum Mode"},
		{"netlib.Mode.Slow", 12, "netlib", "enum Mode"},
		{"netlib.Config{", 7, "netlib", "type Config struct"},
		{"Size: 200", 0, "disklib", "Size i64"},
		{"netlib.Mode.Fast(2)", 7, "netlib", "enum Mode"},
		{"netlib.Mode.Fast(2)", 12, "netlib", "enum Mode"},
		{"disklib.Mode.Slow", 8, "disklib", "enum Mode"},
		{"disklib.Mode.Slow", 13, "disklib", "enum Mode"},
		{"b.net.Total", 6, "netlib", "func (c Config) Total"},
		{"made.Total", 5, "netlib", "func (c Config) Total"},
		{"made.Port", 5, "netlib", "Port i64"},
		{"b.net.Total", 2, "main", "net netlib.Config"},
		{"b.disk.Size", 7, "disklib", "Size i64"},
	} {
		links := srv.HandleDefinition(at(tc.needle, tc.skip))
		if len(links) != 1 {
			t.Errorf("%s+%d: %d definitions", tc.needle, tc.skip, len(links))
			continue
		}
		path := uriToPath(links[0].TargetURI)
		got := srv.WS().Doc(path).Lines[links[0].TargetSelectionRange.Start.Line]
		if filepath.Base(path) != tc.pkg+".ao" || !strings.Contains(got, tc.line) {
			t.Errorf("%s+%d goes to %s: %q, want %s: %q", tc.needle, tc.skip, filepath.Base(path), got, tc.pkg, tc.line)
		}
	}
	for needle, pkg := range map[string]string{"made :=": "netlib", "fast :=": "netlib", "slow :=": "disklib"} {
		links := srv.HandleTypeDefinition(at(needle, 0))
		if len(links) != 1 || filepath.Base(uriToPath(links[0].TargetURI)) != pkg+".ao" {
			t.Errorf("type of %q: %+v, want one in %s", needle, links, pkg)
		}
	}
	if h := srv.HandleHover(at("made :=", 0)); h == nil || !strings.Contains(h.Contents.Value, "netlib.Config") {
		t.Errorf("hover does not say whose Config it is: %+v", h)
	}
	refs := srv.HandleReferences(at("netlib.Config", 7))
	for _, r := range refs {
		if strings.HasSuffix(r.URI, "disklib.ao") {
			t.Errorf("netlib.Config is said to be used in disklib")
		}
	}
	if len(refs) < 5 {
		t.Errorf("only %d uses of netlib.Config", len(refs))
	}
}

func TestEditorCompletesTypesOfAPackage(t *testing.T) {
	for _, tc := range []struct{ body, want, not string }{
		{"disklib.Mode.", "Slow", "Config"},
		{"made.", "Port", "Size"},
		{"netlib.", "Config", "state"},
	} {
		text := strings.Replace(twoConfigs, "    fast := netlib.Mode.Fast(2)\n", "    fast := netlib.Mode.Fast(2)\n    "+tc.body+"\n", 1)
		root := writeTree(t, map[string]string{"netlib/netlib.ao": netLib, "disklib/disklib.ao": diskLib, "main.ao": twoConfigs})
		srv, _ := editorOn(t, root, "main.ao")
		path := filepath.Join(root, "main.ao")
		srv.WS().OpenOrUpdateDoc(path, text, 2, true)
		pos := findPosInText(t, text, "    "+tc.body+"\n")
		pos.Character += 4 + len(tc.body)
		raw, _ := json.Marshal(map[string]any{"textDocument": map[string]any{"uri": srv.WS().Doc(path).URI}, "position": pos})
		got := map[string]bool{}
		for _, it := range srv.HandleCompletion(raw).Items {
			got[it.Label] = true
		}
		if !got[tc.want] || got[tc.not] {
			t.Errorf("after %q: %v, want %s and no %s", tc.body, got, tc.want, tc.not)
		}
	}
}

func TestRenameOneOfTwoSameNamedTypes(t *testing.T) {
	tree := map[string]string{"netlib/netlib.ao": netLib, "disklib/disklib.ao": diskLib, "main.ao": twoConfigs}
	for _, from := range []struct{ file, at string }{{"netlib/netlib.ao", "Config struct"}, {"main.ao", "Config\n    disk"}} {
		got, why := renameIn(t, writeTree(t, tree), nil, from.file, from.at, "Settings")
		if why != "" {
			t.Fatalf("from %s: %s", from.file, why)
		}
		if want := strings.ReplaceAll(twoConfigs, "netlib.Config", "netlib.Settings"); got["main.ao"] != want {
			t.Errorf("from %s: main.ao is\n%s", from.file, got["main.ao"])
		}
		if want := strings.ReplaceAll(netLib, "Config", "Settings"); got["netlib/netlib.ao"] != want {
			t.Errorf("from %s: netlib.ao is\n%s", from.file, got["netlib/netlib.ao"])
		}
		if text, touched := got["disklib/disklib.ao"]; touched {
			t.Errorf("from %s: disklib.ao is\n%s", from.file, text)
		}
	}
	// The other library already has this name: no clash, each has its own.
	tree["disklib/disklib.ao"] = strings.ReplaceAll(diskLib, "Mode", "Speed")
	if _, why := renameIn(t, writeTree(t, map[string]string{"netlib/netlib.ao": netLib, "disklib/disklib.ao": tree["disklib/disklib.ao"]}),
		nil, "netlib/netlib.ao", "Mode {", "Speed"); why != "" {
		t.Errorf("a type named like one of another package: %s", why)
	}
}
