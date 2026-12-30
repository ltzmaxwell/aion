package main

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestImportAllStdlibNoCollisions imports every stdlib package at once and verifies
// zero E307_PKG_INVALID or E312_TYPE_NAME_CLASH collisions across the whole stdlib.
func TestImportAllStdlibNoCollisions(t *testing.T) {
	t.Parallel()
	stdRoot := filepath.Join("stdlib")
	var pkgs []string
	err := filepath.WalkDir(stdRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || path == stdRoot {
			return err
		}
		entries, rerr := os.ReadDir(path)
		if rerr != nil {
			return rerr
		}
		hasSrc := false
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".ao") && !strings.HasSuffix(e.Name(), "_test.ao") {
				hasSrc = true
				break
			}
		}
		if !hasSrc {
			return nil
		}
		rel, rerr := filepath.Rel(stdRoot, path)
		if rerr != nil {
			return rerr
		}
		pkgs = append(pkgs, "std/"+filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk stdlib: %v", err)
	}
	sort.Strings(pkgs)
	if len(pkgs) < 50 {
		t.Fatalf("expected at least 50 stdlib packages, found %d", len(pkgs))
	}

	var sb strings.Builder
	sb.WriteString("package main\n\n")
	for _, p := range pkgs {
		sb.WriteString("import \"" + p + "\"\n")
	}
	sb.WriteString("\nfunc main() i64 {\n\treturn 0\n}\n")

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "aion.mod"), []byte("module testall\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	autoCerts, clean, diag, err := autoProveDepsKeyed(context.Background(), mainPath, nil, "", nil, nil, nil)
	if err != nil || diag != nil {
		t.Fatalf("autoProveDepsKeyed for all %d stdlib packages failed: err=%v diag=%+v", len(pkgs), err, diag)
	}
	defer clean()
	u, diag, err := loadUnit(mainPath, autoCerts)
	if err != nil || diag != nil {
		t.Fatalf("importing all %d stdlib packages failed: err=%v diag=%+v", len(pkgs), err, diag)
	}
	if d := checkAndLower(u.File); d != nil {
		t.Fatalf("checkAndLower with all %d stdlib packages failed: %+v", len(pkgs), d)
	}
}

// TestStdTestingHelpersFailLoudly verifies every new std/testing assertion helper fails
// on bad input with the expected diagnostic message.
func TestStdTestingHelpersFailLoudly(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
		want string
	}{
		{"fail", `_ = testing.Fail("boom")`, "FAIL boom"},
		{"eq_u64_max", `_ = testing.EqU64(u64(18446744073709551615), u64(1), "max")`, "18446744073709551615"},
		{"eq_f64", `_ = testing.EqF64(1.0, 2.0, "f")`, "FAIL f"},
		{"near_f64_nan", `_ = testing.NearF64(f64_nan(), f64_nan(), 0.1, "nan")`, "FAIL nan"},
		{"near_f64_infs", `_ = testing.NearF64(f64_inf(1), f64_inf(-1), 0.1, "inf")`, "FAIL inf"},
		{"eq_i64_slice", `_ = testing.EqI64Slice([]i64{1, 2}, []i64{1, 3}, "is")`, "FAIL is"},
		{"eq_str_slice", `_ = testing.EqStrSlice([]str{"a"}, []str{"b"}, "ss")`, "FAIL ss"},
		{"eq_f64_slice", `_ = testing.EqF64Slice([]f64{1.0}, []f64{2.0}, "fs")`, "FAIL fs"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "aion.mod"), []byte("module tfail\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "tfail.ao"), []byte("package tfail\nfunc Dummy() i64 { return 0 }\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			src := "package tfail\nimport \"std/testing\"\nfunc test_fail() {\n    " + tc.body + "\n}\n"
			tp := filepath.Join(dir, "tfail_test.ao")
			if err := os.WriteFile(tp, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			res := runSingleTestGroup([]string{tp}, nil, nil, "", nil, nil, TestRunConfig{})
			if !res.failed || res.diag != nil || res.numTests != 1 {
				t.Fatalf("expected runtime assertion failure for %s, got %+v", tc.name, res)
			}
			if !strings.Contains(res.stderr+res.stdout+res.errMsg, tc.want) {
				t.Fatalf("expected message containing %q, got stderr=%q stdout=%q err=%q", tc.want, res.stderr, res.stdout, res.errMsg)
			}
		})
	}
}
