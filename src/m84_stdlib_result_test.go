package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestM84StdlibNoLegacyErrorReturns is the static CI guard enforcing Sprint 1b (M84):
// no exported stdlib function, method, or interface method outside `std/errors` may
// return a bare `errors.Error` or a multi-value tuple containing `errors.Error`.
// Fallible stdlib APIs must return `Result[T, errors.Error]` (or streaming
// `io.ReadResult` / `io.WriteResult` where partial data + EOF/error semantics apply).
func TestM84StdlibNoLegacyErrorReturns(t *testing.T) {
	stdlibRoot := filepath.Join("stdlib")
	checkedFiles := 0
	foundTomlParse := false

	isBareErrorsError := func(tr TypeRef) bool {
		return tr.Name == "errors.Error" || tr.Name == "Error"
	}
	var hasNestedIllegalError func(tr TypeRef) bool
	hasNestedIllegalError = func(tr TypeRef) bool {
		if isBareErrorsError(tr) {
			return true
		}
		// Result[T, errors.Error] is the sanctioned carrier; inspect T recursively and forbid errors.Error inside Option/Slice/etc.
		if tr.Name == "Result" && len(tr.TypeArgs) == 2 {
			return hasNestedIllegalError(tr.TypeArgs[0])
		}
		for _, ta := range tr.TypeArgs {
			if hasNestedIllegalError(ta) {
				return true
			}
		}
		return false
	}

	err := filepath.WalkDir(stdlibRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(path, ".ao") || strings.HasSuffix(path, "_test.ao") {
			return nil
		}
		rel, err := filepath.Rel(stdlibRoot, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if strings.HasPrefix(relSlash, "errors/") {
			return nil
		}
		srcBytes, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f, diag := parseFile(path, string(srcBytes))
		if diag != nil {
			t.Fatalf("parse %s failed: %s: %s", path, diag.ErrorCode, diag.Message)
		}
		checkedFiles++

		checkRet := func(owner string, ret TypeRef, rets []TypeRef) {
			if len(rets) > 1 {
				for _, rt := range rets {
					if hasNestedIllegalError(rt) {
						t.Errorf("%s: %s returns legacy multi-value tuple with %s; must return Result[T, errors.Error]", relSlash, owner, rt.Name)
					}
				}
				return
			}
			if hasNestedIllegalError(ret) {
				t.Errorf("%s: %s returns legacy error carrier %+v; must return Result[T, errors.Error]", relSlash, owner, ret)
			}
		}

		for _, fn := range f.Funcs {
			base := fn.Name
			if dot := strings.LastIndexByte(base, '.'); dot >= 0 {
				base = base[dot+1:]
			}
			if !isPublic(base) {
				continue
			}
			checkRet("func "+fn.Name, fn.RetType, fn.RetTypes)

			if relSlash == "toml/toml.ao" && fn.Name == "Parse" {
				foundTomlParse = true
				if fn.RetType.Name != "Result" || len(fn.RetType.TypeArgs) != 2 || fn.RetType.TypeArgs[1].Name != "errors.Error" {
					t.Errorf("toml/toml.ao: Parse must return Result[TomlDoc, errors.Error], got %+v (rets=%+v)", fn.RetType, fn.RetTypes)
				}
			}
		}

		for _, iface := range f.Interfaces {
			if !isPublic(iface.Name) {
				continue
			}
			for _, m := range iface.Methods {
				if !isPublic(m.Name) {
					continue
				}
				checkRet("interface "+iface.Name+"."+m.Name, m.RetType, m.RetTypes)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk stdlib: %v", err)
	}
	if checkedFiles < 40 {
		t.Fatalf("expected >= 40 stdlib .ao files scanned, got %d", checkedFiles)
	}
	if !foundTomlParse {
		t.Fatalf("did not find toml.Parse during stdlib scan")
	}
}

func runM84Program(t *testing.T, src string, strictCaps bool) (string, *Diagnostic) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	certs, cleanup, d, err := autoProveDeps(path, nil)
	if err != nil {
		t.Fatalf("autoProveDeps: %v", err)
	}
	if d != nil {
		return "", d
	}
	t.Cleanup(cleanup)
	u, d, err := loadUnit(path, certs)
	if err != nil {
		t.Fatalf("loadUnit: %v", err)
	}
	if d != nil {
		return "", d
	}
	if d := checkAndLowerCaps(u.File, strictCaps); d != nil {
		return "", d
	}
	out, runErr, _, _ := compileAndRunConformance(t, path, certs, strictCaps, false, "")
	if runErr != nil {
		t.Fatalf("compileAndRunConformance: %v\noutput:\n%s", runErr, out)
	}
	return out, nil
}

// TestM84CloserInterfaceGenericResult verifies that `io.Closer` (`Close() Result[Unit, errors.Error]`)
// monomorphizes generic Result in interface methods and composes with `?`.
func TestM84CloserInterfaceGenericResult(t *testing.T) {
	src := `package main
import "std/errors"
import "std/io"

type Resource struct {
    closed bool
}

func (r mut Resource) Close() Result[Unit, errors.Error] {
    r.closed = true
    return Result[Unit, errors.Error].Ok(Unit{})
}

func shutdown(c io.Closer) Result[Unit, errors.Error] {
    c.Close()?
    return Result[Unit, errors.Error].Ok(Unit{})
}

func main(o OS) i64 {
    out := o.io()
    var r = new(Resource{closed: false})
    match shutdown(r) {
        Ok(_) => {
            assert(r.closed, "closer ran")
            _ = out.println("CLOSER_OK")
            return 0
        }
        Err(_) => { return 1 }
    }
}
`
	out, d := runM84Program(t, src, true)
	if d != nil {
		t.Fatalf("unexpected diagnostic: %s: %s", d.ErrorCode, d.Message)
	}
	if !strings.Contains(out, "CLOSER_OK") {
		t.Fatalf("expected CLOSER_OK, got: %q", out)
	}
}

// TestM84TryRefWithDeferUnderStrictCaps verifies that top-level `?` on non-zeroable types
// (such as capability `Dir`, `Ref[fs.File]`, slices) preserves top-level scopeDepth == 1 so
// `defer` can reference BOTH the `?` result itself (`sub`) and subsequent locals (`wf`, `log`,
// closure-captured bindings) under `--strict-caps` with 0 leaks.
func TestM84TryRefWithDeferUnderStrictCaps(t *testing.T) {
	tmpDir := t.TempDir()
	src := `package main
import "std/errors"
import "std/fs"
import "std/io"

func roundtrip(d Dir) Result[str, errors.Error] {
    fs.MkdirAll(d, "sub")?
    sub := fs.Sub(d, "sub")?
    defer _ = fs.Remove(sub, "defer_tmp.txt")

    var log []i64 = make([]i64, 0)
    defer push(mut log, 42)

    tag := "m84-defer-ok"
    make_tag := func() str { return tag }
    defer assert(len(tag) > 0, "closure-captured var stays in scope for defer")

    fs.WriteFile(sub, "defer_tmp.txt", "ephemeral")?

    var wf = fs.Create(sub, "defer_m84.txt")?
    defer _ = wf.Close()
    _ = io.WriteString(wf, make_tag())?
    wf.Fsync()?
    wf.Close()?

    var rf = fs.Open(sub, "defer_m84.txt")?
    defer _ = rf.Close()
    raw := io.ReadAll(mut rf)?
    return Result[str, errors.Error].Ok(bytes_to_str(raw))
}

func main(o OS) i64 {
    out := o.io()
    d := o.dir("` + filepath.ToSlash(tmpDir) + `")
    match roundtrip(d) {
        Ok(s) => {
            assert(s == "m84-defer-ok", "defer roundtrip")
            // Verify defer fs.Remove(sub, "defer_tmp.txt") actually executed on exit!
            match fs.Sub(d, "sub") {
                Ok(sub2) => {
                    assert(!fs.Exists(sub2, "defer_tmp.txt"), "deferred fs.Remove ran")
                }
                Err(_) => { assert(false, "sub exists") }
            }
            _ = out.println("DEFER_OK:" + s)
            return 0
        }
        Err(e) => {
            _ = out.println("ERR:" + e.Error())
            return 1
        }
    }
}
`
	out, d := runM84Program(t, src, true)
	if d != nil {
		t.Fatalf("unexpected diagnostic: %s: %s", d.ErrorCode, d.Message)
	}
	if !strings.Contains(out, "DEFER_OK:m84-defer-ok") {
		t.Fatalf("expected DEFER_OK:m84-defer-ok, got: %q", out)
	}
}

// TestM84TryCrossPackagePrivateStructFields verifies that `?` on a Result returning a
// cross-package struct with private fields does NOT synthesize an illegal struct literal
// referencing private fields (which would fail re-typecheck with E900_INTERNAL_ERROR).
func TestM84TryCrossPackagePrivateStructFields(t *testing.T) {
	dir := t.TempDir()
	libDir := filepath.Join(dir, "privlib")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	libSrc := `package privlib
import "std/errors"

type Handle struct {
    id i64
}

func Open(v i64) Result[Handle, errors.Error] {
    if v < 0 {
        return Result[Handle, errors.Error].Err(errors.Invalid("negative id"))
    }
    return Result[Handle, errors.Error].Ok(Handle{id: v})
}

func (h Handle) ID() i64 {
    return h.id
}
`
	if err := os.WriteFile(filepath.Join(libDir, "privlib.ao"), []byte(libSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	mainSrc := `package main
import "std/errors"
import "./privlib"

func run() Result[i64, errors.Error] {
    h := privlib.Open(77)?
    return Result[i64, errors.Error].Ok(h.ID())
}

func main(o OS) i64 {
    out := o.io()
    match run() {
        Ok(v) => {
            assert(v == 77, "cross-pkg private field struct through ?")
            _ = out.println("PRIV_STRUCT_OK")
            return 0
        }
        Err(_) => { return 1 }
    }
}
`
	mainPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	certs, cleanup, d, err := autoProveDeps(mainPath, nil)
	if err != nil {
		t.Fatalf("autoProveDeps: %v", err)
	}
	if d != nil {
		t.Fatalf("unexpected diagnostic: %s: %s", d.ErrorCode, d.Message)
	}
	t.Cleanup(cleanup)
	out, runErr, _, _ := compileAndRunConformance(t, mainPath, certs, true, false, "")
	if runErr != nil {
		t.Fatalf("compileAndRunConformance: %v\noutput:\n%s", runErr, out)
	}
	if !strings.Contains(out, "PRIV_STRUCT_OK") {
		t.Fatalf("expected PRIV_STRUCT_OK, got: %q", out)
	}
}

// TestM84ImportedTryAndStdResultCoexistence verifies:
//   1. Imported stdlib packages using `?` internally (`std/path`, `std/url`, `std/encoding/json`)
//      populate ExprTypes and lower cleanly when imported by another package.
//   2. Importing `std/result` alongside migrated stdlib packages does NOT trigger E318_TYPE_NEEDS_PACKAGE
//      on prelude `Result`/`Option`/`Unit`.
func TestM84ImportedTryAndStdResultCoexistence(t *testing.T) {
	src := `package main
import "std/errors"
import "std/result"
import "std/path"
import "std/url"
import "std/encoding/json"
import "std/encoding/csv"
import "std/toml"

func run_all() Result[str, errors.Error] {
    ok_m := path.Match("/a/*.ao", "/a/main.ao")?
    assert(ok_m, "path.Match")
    u := url.Parse("https://aion.land/x?k=v")?
    q := url.ParseQuery(u.RawQuery)?
    assert(map_get(q, "k") == "v", "url.ParseQuery")
    jv := json.Parse("{\"ok\":true}")?
    assert(jv.IsObject(), "json.Parse")
    rows := csv.ParseAll("a,b\n1,2\n")?
    assert(len(rows) == 2, "csv.ParseAll")
    doc := toml.Parse("name = \"aion\"\n")?
    assert(toml.GetStrOr(doc, "name", "") == "aion", "toml.Parse")
    r := result.OK[i64, str](42)
    assert(result.IsOK(r), "std/result coexists with prelude Result")
    return Result[str, errors.Error].Ok("COEXIST_OK")
}

func main(o OS) i64 {
    out := o.io()
    match run_all() {
        Ok(msg) => {
            _ = out.println(msg)
            return 0
        }
        Err(e) => {
            _ = out.println("ERR:" + e.Error())
            return 1
        }
    }
}
`
	out, d := runM84Program(t, src, true)
	if d != nil {
		t.Fatalf("unexpected diagnostic: %s: %s", d.ErrorCode, d.Message)
	}
	if !strings.Contains(out, "COEXIST_OK") {
		t.Fatalf("expected COEXIST_OK, got: %q", out)
	}
}

// TestM84CapabilityResultPreservationAndAntiForge verifies that `fs.Sub(d, "sub")`
// returns `Result[Dir, errors.Error]`, works with `?`, and that forging `Dir`
// inside `Result[Dir, errors.Error]` without a capability ticket is rejected.
func TestM84CapabilityResultPreservationAndAntiForge(t *testing.T) {
	tmpDir := t.TempDir()
	okSrc := `package main
import "std/errors"
import "std/fs"

func sub_write(root Dir) Result[str, errors.Error] {
    fs.MkdirAll(root, "nested")?
    sub := fs.Sub(root, "nested")?
    fs.WriteFile(sub, "cap.txt", "cap-ok")?
    return fs.ReadFile(sub, "cap.txt")
}

func main(o OS) i64 {
    out := o.io()
    root := o.dir("` + filepath.ToSlash(tmpDir) + `")
    match sub_write(root) {
        Ok(s) => {
            _ = out.println("CAP_SUB:" + s)
            return 0
        }
        Err(_) => { return 1 }
    }
}
`
	out, d := runM84Program(t, okSrc, true)
	if d != nil {
		t.Fatalf("unexpected diagnostic: %s: %s", d.ErrorCode, d.Message)
	}
	if !strings.Contains(out, "CAP_SUB:cap-ok") {
		t.Fatalf("expected CAP_SUB:cap-ok, got: %q", out)
	}

	// Anti-forge: constructing Dir{} inside Result[Dir, errors.Error] must fail under --strict-caps.
	forgeSrc := `package main
import "std/errors"

func forge() Result[Dir, errors.Error] {
    return Result[Dir, errors.Error].Ok(Dir{})
}

func main(o OS) i64 {
    _ = forge()
    return 0
}
`
	_, diag := runM84Program(t, forgeSrc, true)
	if diag == nil {
		t.Fatalf("expected anti-forge error for Result[Dir, errors.Error].Ok(Dir{}), got nil")
	}
	if diag.ErrorCode != "E107_CAPABILITY_FORGE" {
		t.Fatalf("expected E107_CAPABILITY_FORGE, got %s: %s", diag.ErrorCode, diag.Message)
	}
}
