package incstore

import (
	"os"
	"path/filepath"
	"testing"

	"aionc/internal/ast"
	"aionc/internal/cert"
	"aionc/internal/ir"
)

func TestResolveCacheRootRejectsInsideProject(t *testing.T) {
	proj := t.TempDir()
	inside := filepath.Join(proj, ".aion")
	outside := t.TempDir()

	findMod := func(string) (string, bool) { return proj, true }

	t.Setenv("AION_CACHE_DIR", inside)
	if got := ResolveCacheRoot(filepath.Join(proj, "main.ao"), findMod); got != "" {
		t.Fatalf("expected empty cache root when AION_CACHE_DIR is inside project, got %q", got)
	}

	t.Setenv("AION_CACHE_DIR", "relative/cache")
	if got := ResolveCacheRoot(filepath.Join(proj, "main.ao"), findMod); got != "" {
		t.Fatalf("expected empty cache root for relative AION_CACHE_DIR, got %q", got)
	}

	t.Setenv("AION_CACHE_DIR", outside)
	if got := ResolveCacheRoot(filepath.Join(proj, "main.ao"), nil); got != "" {
		t.Fatalf("expected empty cache root when findModRoot is nil (fail-closed), got %q", got)
	}
	if got := ResolveCacheRoot(filepath.Join(proj, "main.ao"), findMod); got != outside {
		t.Fatalf("ResolveCacheRoot = %q, want %q", got, outside)
	}
	if OpenWithCache(filepath.Join(proj, "main.ao"), false, findMod) != nil {
		t.Fatalf("OpenWithCache(..., false, ...) must return nil")
	}
}

func TestIncStoreRoundTripAndCorruptRecovery(t *testing.T) {
	s := &IncStore{Root: t.TempDir()}

	// Prove entry round-trip & corrupt recovery
	s.PutProve("k1", &CachedProveEntry{
		Fn:          "add",
		FnLine:      10,
		Obligations: []cert.Obligation{{Fn: "add", Status: "proven"}},
	})
	got, ok := s.LookupProve("k1")
	if !ok || got.Fn != "add" || len(got.Obligations) != 1 {
		t.Fatalf("LookupProve(k1) = (%+v, %v)", got, ok)
	}
	if err := os.WriteFile(s.ProvePath("k1"), []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.LookupProve("k1"); ok {
		t.Fatalf("expected corrupt prove cache entry to be ignored")
	}

	// Viper entry only persists "verified"
	s.PutViper("v_bad", &CachedViperEntry{Fn: "f", Backend: "silicon", Verdict: "failed"})
	if _, ok := s.LookupViper("v_bad"); ok {
		t.Fatalf("non-verified viper verdict must not be cached")
	}
	s.PutViper("v_ok", &CachedViperEntry{Fn: "f", Backend: "silicon", Verdict: "verified"})
	if gotV, ok := s.LookupViper("v_ok"); !ok || gotV.Verdict != "verified" {
		t.Fatalf("LookupViper(v_ok) = (%+v, %v)", gotV, ok)
	}

	// Test entry only persists "pass" with 0 leaks
	s.PutTest("t_leak", &CachedTestEntry{Fn: "test_a", Status: "pass", Leaks: 1})
	if _, ok := s.LookupTest("t_leak"); ok {
		t.Fatalf("leaking test must not be cached")
	}
	s.PutTest("t_ok", &CachedTestEntry{Fn: "test_a", Pkg: "main", Status: "pass", Leaks: 0})
	if gotT, ok := s.LookupTest("t_ok"); !ok || gotT.Status != "pass" {
		t.Fatalf("LookupTest(t_ok) = (%+v, %v)", gotT, ok)
	}

	st := s.Stats()
	if st.ProveEntries != 1 || st.ViperEntries != 1 || st.TestEntries != 1 {
		t.Fatalf("unexpected Stats(): %+v", st)
	}
}

func TestBuildDefGraphCanonicalAndSelective(t *testing.T) {
	mkFile := func(valA, valB int64) *ir.File {
		f := ir.NewFile("demo.ao", "main")
		f.Funcs = []*ast.FnDecl{
			{
				Name:    "fnA",
				RetType: ast.TypeRef{Name: "i64"},
				Body:    []ast.Stmt{&ast.ReturnStmt{Value: &ast.IntLitExpr{Val: valA}}},
			},
			{
				Name:    "fnB",
				RetType: ast.TypeRef{Name: "i64"},
				Body:    []ast.Stmt{&ast.ReturnStmt{Value: &ast.IntLitExpr{Val: valB}}},
			},
		}
		return f
	}
	dg1 := BuildDefGraph(mkFile(1, 2))
	dg2 := BuildDefGraph(mkFile(1, 99))
	if dg1.ProveKey("fnA") != dg2.ProveKey("fnA") {
		t.Fatalf("unrelated edit to fnB invalidated fnA ProveKey")
	}
	if dg1.ProveKey("fnB") == dg2.ProveKey("fnB") {
		t.Fatalf("edit to fnB did not change fnB ProveKey")
	}
}
