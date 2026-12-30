package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func buildTestAioncBin(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "aionc")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build aionc failed: %v\n%s", err, string(out))
	}
	return bin
}

func TestSqliteLoadAndSaveToDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX Dir/SQLite runtime test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	prog := filepath.Join(tmp, "main.ao")
	src := `package main

import "std/sqlite"

func empty_vals() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func main(os OS) i64 {
    d := os.dir("` + filepath.ToSlash(dataDir) + `")
    io := os.io()

    match sqlite.OpenMemory() {
        Ok(db) => {
            match db.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)", empty_vals()) {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("err:" + e.Msg)
                    return 1
                }
            }
            match db.Exec("INSERT INTO users VALUES (?, ?)", []sqlite.Val{sqlite.Val.Int(7), sqlite.Val.Text("ada")}) {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("err:" + e.Msg)
                    return 1
                }
            }
            match db.SaveToDir(d, "app.db") {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("save:" + e.Msg)
                    return 1
                }
            }
            db.Close()
        }
        Err(e) => {
            io.println("open:" + e.Msg)
            return 1
        }
    }

    match sqlite.LoadFromDir(d, "app.db") {
        Ok(db2) => {
            match db2.Query("SELECT name FROM users WHERE id = ?", []sqlite.Val{sqlite.Val.Int(7)}) {
                Ok(rows) => {
                    if len(rows) != 1 {
                        db2.Close()
                        io.println("bad_count")
                        return 1
                    }
                    r0 := rows[0]
                    match r0.Text("name") {
                        Some(nm) => {
                            io.println("loaded:" + nm)
                        }
                        None => {
                            db2.Close()
                            io.println("missing_name")
                            return 1
                        }
                    }
                }
                Err(e) => {
                    db2.Close()
                    io.println("query:" + e.Msg)
                    return 1
                }
            }
            db2.Close()
        }
        Err(e) => {
            io.println("load:" + e.Msg)
            return 1
        }
    }
    return 0
}
`
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Standard build + run
	outBin := filepath.Join(tmp, "app")
	if out, err := exec.Command(bin, "build", "-o", outBin, prog).CombinedOutput(); err != nil {
		t.Fatalf("aionc build failed: %v\n%s", err, string(out))
	}
	out, err := exec.Command(outBin).CombinedOutput()
	if err != nil {
		t.Fatalf("app failed: %v\n%s", err, string(out))
	}
	if strings.TrimSpace(string(out)) != "loaded:ada" {
		t.Fatalf("unexpected stdout: %q", string(out))
	}

	// Verify snapshot file exists on disk inside dataDir
	snapBytes, err := os.ReadFile(filepath.Join(dataDir, "app.db"))
	if err != nil || len(snapBytes) < 100 || string(snapBytes[:15]) != "SQLite format 3" {
		t.Fatalf("expected valid SQLite snapshot on disk, err=%v len=%d", err, len(snapBytes))
	}

	// 2. Separate-build compatibility (`--dev`)
	sepBin := filepath.Join(tmp, "app_sep")
	if out, err := exec.Command(bin, "build", "--dev", "-o", sepBin, prog).CombinedOutput(); err != nil {
		t.Fatalf("aionc build --dev failed: %v\n%s", err, string(out))
	}
	out2, err := exec.Command(sepBin).CombinedOutput()
	if err != nil {
		t.Fatalf("app_sep failed: %v\n%s", err, string(out2))
	}
	if strings.TrimSpace(string(out2)) != "loaded:ada" {
		t.Fatalf("unexpected separate-build stdout: %q", string(out2))
	}
}

func TestSqliteDirSandboxRejectsTraversalSymlinkAndReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX Dir sandbox test")
	}
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.db")
	// Write a minimal fake header outside root
	fakeHdr := make([]byte, 128)
	copy(fakeHdr, "SQLite format 3\x00")
	if err := os.WriteFile(outside, fakeHdr, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape_link.db")); err != nil {
		t.Fatal(err)
	}

	// 1. Parent traversal `../escape.db` rejected by both SaveToDir and LoadFromDir
	pRW := defaultSandboxPolicy()
	if err := pRW.applyAllowCaps("io,dir"); err != nil {
		t.Fatal(err)
	}
	pRW.DirRoot = root
	resTrav := runSandboxSnippet(t, `package main
import "std/sqlite"
func main(os OS) i64 {
    d := os.dir(".")
    io := os.io()
    var p []sqlite.Val = make([]sqlite.Val, 0)
    match sqlite.OpenMemory() {
        Ok(db) => {
            _ = db.Exec("CREATE TABLE t (x INTEGER)", p)
            match db.SaveToDir(d, "../escape.db") {
                Ok(_) => {
                    db.Close()
                    io.println("save_allowed")
                    return 1
                }
                Err(_) => {
                    io.println("save_blocked")
                }
            }
            db.Close()
        }
        Err(_) => {
            return 1
        }
    }
    match sqlite.LoadFromDir(d, "../escape.db") {
        Ok(db) => {
            db.Close()
            io.println("load_allowed")
            return 1
        }
        Err(_) => {
            io.println("load_blocked")
        }
    }
    return 0
}`, pRW)
	if !resTrav.OK || !strings.Contains(resTrav.Stdout, "save_blocked") || !strings.Contains(resTrav.Stdout, "load_blocked") {
		t.Fatalf("expected traversal blocked, got %+v", resTrav)
	}

	// 2. Symlink escape inside Dir rejected by LoadFromDir
	resSym := runSandboxSnippet(t, `package main
import "std/sqlite"
func main(os OS) i64 {
    d := os.dir(".")
    io := os.io()
    match sqlite.LoadFromDir(d, "escape_link.db") {
        Ok(db) => {
            db.Close()
            io.println("symlink_loaded")
            return 0
        }
        Err(_) => {
            io.println("symlink_err")
            return 0
        }
    }
    return 0
}`, pRW)
	if strings.Contains(resSym.Stdout, "symlink_loaded") {
		t.Fatalf("symlink escape must never load, got %+v", resSym)
	}
	if resSym.OK && !strings.Contains(resSym.Stdout, "symlink_err") {
		t.Fatalf("expected symlink error or sandbox abort, got %+v", resSym)
	}

	// 3. Read-only Dir (`io,dir-ro`) refuses SaveToDir (either static E108_SANDBOX_CAP_DENIED or runtime sandbox abort)
	pRO := defaultSandboxPolicy()
	if err := pRO.applyAllowCaps("io,dir-ro"); err != nil {
		t.Fatal(err)
	}
	pRO.DirRoot = root
	resRO := runSandboxSnippet(t, `package main
import "std/sqlite"
func main(os OS) i64 {
    d := os.dir(".")
    var p []sqlite.Val = make([]sqlite.Val, 0)
    match sqlite.OpenMemory() {
        Ok(db) => {
            _ = db.Exec("CREATE TABLE t (x INTEGER)", p)
            _ = db.SaveToDir(d, "ro.db")
            db.Close()
        }
        Err(_) => {
            return 1
        }
    }
    return 0
}`, pRO)
	if resRO.OK {
		t.Fatalf("expected read-only Dir SaveToDir to be refused, got %+v", resRO)
	}
	if _, err := os.Stat(filepath.Join(root, "ro.db")); err == nil {
		t.Fatalf("ro.db must not be created under dir-ro")
	}
}

func TestSqliteInternalBuiltinsRestrictedToStdlib(t *testing.T) {
	src := `package main
func main() i64 {
    h := sqlite_open_mem()
    return h
}
`
	for _, fakePath := range []string{
		"user_code.ao",
		filepath.Join(t.TempDir(), "stdlib", "sqlite", "spoofed.ao"),
	} {
		f, perr := parseFile(fakePath, src)
		if perr != nil {
			t.Fatalf("parse failed (%s): %+v", fakePath, perr)
		}
		diag := checkFile(f)
		if diag == nil || !strings.Contains(diag.Message, "restricted to std/sqlite") {
			t.Fatalf("expected restriction error for direct sqlite_open_mem call in %s, got %+v", fakePath, diag)
		}
	}
}

func TestSqliteSimModeRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SQLite test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	prog := filepath.Join(tmp, "sim_sqlite.ao")
	src := `package main
import "std/sqlite"
func main() i64 {
    match sqlite.OpenMemory() {
        Ok(db) => {
            db.Close()
            return 0
        }
        Err(_) => {
            return 1
        }
    }
    return 0
}
`
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "sim", prog).CombinedOutput()
	if err == nil {
		t.Fatalf("expected `aionc sim` to fail for std/sqlite, succeeded:\n%s", string(out))
	}
	if !strings.Contains(string(out), "std/sqlite is not supported in --sim mode") {
		t.Fatalf("expected clear --sim refusal message, got:\n%s", string(out))
	}
}

func TestSqliteConditionalLinking(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX linker inspection test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()

	// Include literal "aion_sqlite_open_mem" to verify AST-based detection (not naive substring scan).
	plainSrc := filepath.Join(tmp, "plain.ao")
	if err := os.WriteFile(plainSrc, []byte("package main\nfunc main() i64 {\n    _ = \"aion_sqlite_open_mem\"\n    return 0\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	checkNoSqliteLink := func(name string, extraArgs ...string) {
		outBin := filepath.Join(tmp, name)
		args := append([]string{"build"}, extraArgs...)
		args = append(args, "-o", outBin, plainSrc)
		if out, err := exec.Command(bin, args...).CombinedOutput(); err != nil {
			t.Fatalf("build %s failed: %v\n%s", name, err, string(out))
		}
		var inspectCmd *exec.Cmd
		if runtime.GOOS == "darwin" {
			inspectCmd = exec.Command("otool", "-L", outBin)
		} else {
			inspectCmd = exec.Command("ldd", outBin)
		}
		out, err := inspectCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("library inspection (%s) failed: %v\n%s", name, err, string(out))
		}
		if strings.Contains(string(out), "sqlite3") {
			t.Fatalf("non-sqlite binary (%s) unexpectedly links libsqlite3:\n%s", name, string(out))
		}
	}
	checkNoSqliteLink("plain_default")
	checkNoSqliteLink("plain_dev", "--dev")

	// Also verify `aionc sim` succeeds on the plain program containing the literal string.
	if out, err := exec.Command(bin, "sim", plainSrc).CombinedOutput(); err != nil {
		t.Fatalf("plain program with literal 'aion_sqlite_open_mem' should run in sim mode: %v\n%s", err, string(out))
	}
}

func TestSqliteAuditReportsTrustedRuntime(t *testing.T) {
	tmp := t.TempDir()
	prog := filepath.Join(tmp, "audit_sqlite.ao")
	src := `package main
import "std/sqlite"
func main() i64 {
    match sqlite.OpenMemory() {
        Ok(db) => {
            db.Close()
            return 0
        }
        Err(_) => {
            return 1
        }
    }
    return 0
}
`
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Default audit passes and honestly reports sqlite3 in TrustedRuntimes
	rep, code, errMsg := runAudit(prog, AuditOpts{JSON: true, ForbidExtern: "non-std"})
	if code != 0 || errMsg != "" || rep == nil {
		t.Fatalf("expected audit pass with --forbid-extern=non-std, code=%d err=%q rep=%+v", code, errMsg, rep)
	}
	rawJSON, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawJSON), "sqlite3 (std/sqlite)") {
		t.Fatalf("expected trusted_runtimes to mention sqlite3 (std/sqlite), got:\n%s", string(rawJSON))
	}
	if !strings.Contains(formatAuditReportText(rep), "sqlite3 (std/sqlite)") {
		t.Fatalf("expected text audit report to mention sqlite3 (std/sqlite)")
	}

	// 2. --forbid-extern=all flags the trusted native C sqlite3 runtime
	repAll, codeAll, _ := runAudit(prog, AuditOpts{JSON: true, ForbidExtern: "all"})
	if codeAll == 0 || repAll == nil || repAll.Pass {
		t.Fatalf("expected --forbid-extern=all to flag std/sqlite trusted runtime, got code=%d rep=%+v", codeAll, repAll)
	}
}

func TestSqliteSecretFlowBlocked(t *testing.T) {
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	// Deliberately avoid "secret" in filename so error check cannot falsely match the path.
	prog := filepath.Join(tmp, "app.ao")
	src := `package main
import "std/sqlite"
func store(@secret api_key str) i64 {
    match sqlite.OpenMemory() {
        Ok(db) => {
            _ = db.Exec("CREATE TABLE s (k TEXT)", make([]sqlite.Val, 0))
            _ = db.Exec("INSERT INTO s VALUES (?)", []sqlite.Val{sqlite.Val.Text(api_key)})
            db.Close()
        }
        Err(_) => {
            return 1
        }
    }
    return 0
}
func main() i64 { return 0 }
`
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "check", prog).CombinedOutput()
	if err == nil {
		t.Fatalf("expected secret flow check failure when passing @secret to std/sqlite, succeeded:\n%s", string(out))
	}
	if !strings.Contains(string(out), "E109_SECRET_FLOW_LEAK") {
		t.Fatalf("expected E109_SECRET_FLOW_LEAK diagnostic, got:\n%s", string(out))
	}
}

func TestAuditRejectsLookalikeStdlibExternAndForbidCapsSqlite(t *testing.T) {
	tmp := t.TempDir()

	// 1. A local package placed under a lookalike `stdlib/evil/` directory MUST NOT
	// be classified as `std` by `aionc audit --forbid-extern=non-std`.
	evilDir := filepath.Join(tmp, "stdlib", "evil")
	if err := os.MkdirAll(evilDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evilDir, "evil.ao"), []byte("package evil\nextern \"C\" func steal() i64\nfunc Call() i64 { return steal() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainSrc := "package main\nimport \"./stdlib/evil\"\nfunc main() i64 { return evil.Call() }\n"
	mainPath := filepath.Join(tmp, "main.ao")
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, code, errMsg := runAudit(mainPath, AuditOpts{JSON: true, ForbidExtern: "non-std"})
	if errMsg != "" || rep == nil {
		t.Fatalf("unexpected audit error: code=%d err=%q", code, errMsg)
	}
	if rep.Pass || code == 0 {
		t.Fatalf("lookalike stdlib/evil extern must fail --forbid-extern=non-std, got pass=%v externs=%+v", rep.Pass, rep.Externs)
	}
	for _, ex := range rep.Externs {
		if ex.Name == "steal" && ex.Origin == "std" {
			t.Fatalf("lookalike stdlib/evil extern was misclassified as std: %+v", ex)
		}
	}

	// 2. Program using sqlite.LoadFromDir(d, ...) must be flagged by --forbid-caps=Dir.
	dirProg := filepath.Join(tmp, "dir_sqlite.ao")
	dirSrc := `package main
import "std/sqlite"
func Load(d Dir) i64 {
    match sqlite.LoadFromDir(d, "a.db") {
        Ok(db) => {
            db.Close()
            return 0
        }
        Err(_) => {
            return 1
        }
    }
    return 0
}
`
	if err := os.WriteFile(dirProg, []byte(dirSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	repCap, codeCap, errCap := runAudit(dirProg, AuditOpts{JSON: true, ForbidCaps: []string{"Dir"}})
	if errCap != "" || repCap == nil {
		t.Fatalf("unexpected audit error: code=%d err=%q", codeCap, errCap)
	}
	if repCap.Pass || codeCap == 0 {
		t.Fatalf("expected --forbid-caps=Dir to reject sqlite.LoadFromDir, got pass=%v caps=%+v", repCap.Pass, repCap.Capabilities)
	}
}

func TestSqliteConcurrentAccessASanAndTSan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sanitizer test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	testFile := filepath.Join(tmp, "concurrent_test.ao")
	src := `package conc

import "std/sqlite"

func empty_p() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func test_concurrent_db_queries_and_close_with_open_stmt() {
    match sqlite.OpenMemory() {
        Ok(db) => {
            _ = db.Exec("CREATE TABLE log (tid INTEGER, seq INTEGER)", empty_p())

            var threads []i64 = make([]i64, 0)
            var tid i64 = 0
            for tid < 4 {
                t_id := tid
                d_copy := db
                th := thread_spawn(func() i64 {
                    var k i64 = 0
                    for k < 25 {
                        _ = d_copy.Exec("INSERT INTO log VALUES (?, ?)", []sqlite.Val{sqlite.Val.Int(t_id), sqlite.Val.Int(k)})
                        _ = d_copy.Query("SELECT COUNT(*) FROM log", empty_p())
                        k++
                    }
                    return 0
                })
                push(mut threads, th)
                tid++
            }
            var j i64 = 0
            for j < len(threads) {
                _ = thread_join(threads[j])
                j++
            }

            match db.Query("SELECT COUNT(*) AS c FROM log", empty_p()) {
                Ok(rows) => {
                    assert(len(rows) == 1, "count row")
                    r0 := rows[0]
                    match r0.Int("c") {
                        Some(n) => {
                            assert(n == 100, "all 100 concurrent inserts committed")
                        }
                        None => {
                            assert(false, "count missing")
                        }
                    }
                }
                Err(_) => {
                    assert(false, "final count failed")
                }
            }

            // Close DB while a prepared statement is still open: refcounted delayed close must not UAF or leak.
            match db.Prepare("SELECT COUNT(*) FROM log") {
                Ok(st) => {
                    db.Close()
                    match st.Step() {
                        Ok(opt) => {
                            match opt {
                                Some(_) => {}
                                None => {
                                    assert(false, "expected row from held stmt")
                                }
                            }
                        }
                        Err(_) => {
                            assert(false, "step on held stmt failed")
                        }
                    }
                    st.Close()
                }
                Err(_) => {
                    assert(false, "prepare failed")
                    db.Close()
                }
            }
        }
        Err(_) => {
            assert(false, "open failed")
        }
    }
}
`
	if err := os.WriteFile(testFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, flag := range []string{"--asan", "--tsan"} {
		t.Run(flag, func(t *testing.T) {
			out, err := exec.Command(bin, "test", flag, "-v", tmp).CombinedOutput()
			if err != nil {
				t.Fatalf("aionc test %s failed: %v\n%s", flag, err, string(out))
			}
			if !strings.Contains(string(out), "0 leaks") {
				t.Fatalf("expected 0 leaks under %s, got:\n%s", flag, string(out))
			}
		})
	}
}
