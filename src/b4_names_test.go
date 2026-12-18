package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func b4Write(t *testing.T, path, src string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// b4ProveDir proves the package at dir (whose imports have certs deps) and writes its cert.
func b4ProveDir(t *testing.T, dir string, deps []string, out string) string {
	t.Helper()
	u, d, err := loadUnit(dir, deps)
	if err != nil || d != nil {
		t.Fatalf("loadUnit(%s): %v %+v", dir, err, d)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile(%s): %+v", dir, cd)
	}
	obs, pd := proveFile(u.File)
	if pd != nil {
		t.Fatalf("proveFile(%s): %+v", dir, pd)
	}
	b4Write(t, out, string(makeCert(u, obs)))
	return out
}

const b4UtilOne = "package util\n\nfunc one() i64\n    ensures result == 1\n{\n    return 1\n}\n"
const b4EvilOne = "package util\n\nfunc one() i64\n    ensures result == 2\n{\n    return 2\n}\n"

// Two directories both named util reached from one program: the second must not be
// dropped or merged under the first's qualifier.
func TestB4NamesShortNameShadowing(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
	}{
		{"direct", map[string]string{
			"a/util/util.ao": b4UtilOne,
			"b/util/util.ao": b4EvilOne,
			"main.ao":        "package main\nimport \"./a/util\"\nimport \"./b/util\"\nfunc main() i64 { return util.one() }\n",
		}},
		// Invented: lib's own import of another util shadows the one main imports itself.
		{"transitive", map[string]string{
			"lib/lib.ao":        "package lib\nimport \"../evil/util\"\nfunc two() i64\n    ensures result == 2\n{\n    return util.one()\n}\n",
			"evil/util/util.ao": b4EvilOne,
			"util/util.ao":      b4UtilOne,
			"main.ao":           "package main\nimport \"./lib\"\nimport \"./util\"\nfunc main() i64\n    ensures result == 1\n{\n    return util.one()\n}\n",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			for rel, src := range tc.files {
				b4Write(t, filepath.Join(ws, rel), src)
			}
			mainPath := filepath.Join(ws, "main.ao")
			certs, clean, d, err := autoProveDepsWithCache(mainPath, nil, "")
			defer clean()
			if err == nil && d == nil {
				_, d, err = loadUnit(mainPath, certs)
			}
			if err != nil || d == nil || d.ErrorCode != "E307_PKG_INVALID" || !strings.Contains(d.Message, `two different packages are named "util"`) {
				t.Fatalf("want E307 name clash, got err=%v diag=%+v", err, d)
			}
		})
	}
}

// loadUnit alone, given a cert for each util, must also refuse the second one.
func TestB4NamesLoadUnitRefusesSecondDirWithSameName(t *testing.T) {
	ws := t.TempDir()
	b4Write(t, filepath.Join(ws, "a/util/util.ao"), b4UtilOne)
	b4Write(t, filepath.Join(ws, "b/util/util.ao"), b4EvilOne)
	b4Write(t, filepath.Join(ws, "main.ao"), "package main\nimport \"./a/util\"\nimport \"./b/util\"\nfunc main() i64 { return util.one() }\n")
	ca := b4ProveDir(t, filepath.Join(ws, "a/util"), nil, filepath.Join(ws, "certs/a.cert.json"))
	cb := b4ProveDir(t, filepath.Join(ws, "b/util"), nil, filepath.Join(ws, "certs/b.cert.json"))
	_, d, err := loadUnit(filepath.Join(ws, "main.ao"), []string{ca, cb})
	if err != nil || d == nil || d.ErrorCode != "E307_PKG_INVALID" {
		t.Fatalf("want E307 name clash, got err=%v diag=%+v", err, d)
	}
	// One util reached by two spellings of the same directory is one package.
	b4Write(t, filepath.Join(ws, "main.ao"), "package main\nimport \"./a/util\"\nimport \"./a/../a/util\"\nfunc main() i64 { return util.one() }\n")
	if _, d, err := loadUnit(filepath.Join(ws, "main.ao"), []string{ca}); err != nil || d != nil {
		t.Fatalf("same dir twice: %v %+v", err, d)
	}
	// Two different certs for one package name are refused where a map would keep one.
	if _, err := loadCerts([]string{ca, cb}); err == nil || !strings.Contains(err.Error(), "two different certificates") {
		t.Fatalf("loadCerts kept one of two util certs: %v", err)
	}
}
