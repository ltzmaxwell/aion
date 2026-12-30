//go:build !windows

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"aionc/internal/cruntime"
)

func TestSqliteOpenInDirACIDReopenAndSerialize(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX Dir-confined SQLite VFS test")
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
import "std/strconv"

func empty_vals() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func main(os OS) i64 {
    d := os.dir("` + filepath.ToSlash(dataDir) + `")
    io := os.io()

    // 1. Open on-disk DB, create schema, insert in explicit transaction, test SaveToDir live guard & backup Serialize.
    match sqlite.OpenInDir(d, "app.db") {
        Ok(db) => {
            match db.Exec("CREATE TABLE ledger (id INTEGER PRIMARY KEY, owner TEXT, bal INTEGER)", empty_vals()) {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("ddl:" + e.Msg)
                    return 1
                }
            }
            match db.Begin() {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("begin:" + e.Msg)
                    return 1
                }
            }
            match db.Exec("INSERT INTO ledger VALUES (?, ?, ?)", []sqlite.Val{sqlite.Val.Int(1), sqlite.Val.Text("alice"), sqlite.Val.Int(500)}) {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("ins1:" + e.Msg)
                    return 1
                }
            }
            match db.Exec("INSERT INTO ledger VALUES (?, ?, ?)", []sqlite.Val{sqlite.Val.Int(2), sqlite.Val.Text("bob"), sqlite.Val.Int(300)}) {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("ins2:" + e.Msg)
                    return 1
                }
            }
            match db.Commit() {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("commit:" + e.Msg)
                    return 1
                }
            }

            // SaveToDir onto the live open DB file MUST be refused.
            match db.SaveToDir(d, "app.db") {
                Ok(_) => {
                    db.Close()
                    io.println("live_overwrite_allowed")
                    return 1
                }
                Err(_) => {
                    io.println("live_overwrite_blocked")
                }
            }

            // SaveToDir onto a separate backup path MUST succeed via sqlite3_backup.
            match db.SaveToDir(d, "backup.db") {
                Ok(_) => { io.println("backup_ok") }
                Err(e) => {
                    db.Close()
                    io.println("backup_err:" + e.Msg)
                    return 1
                }
            }

            // Serialize on-disk DB and round-trip into memory DB.
            match db.Serialize() {
                Ok(snap) => {
                    match sqlite.OpenBytes(snap) {
                        Ok(mem) => {
                            match mem.Query("SELECT SUM(bal) AS s FROM ledger", empty_vals()) {
                                Ok(rows) => {
                                    if len(rows) == 1 {
                                        r0 := rows[0]
                                        match r0.Int("s") {
                                            Some(sum) => { io.println("mem_sum:" + strconv.Itoa(sum)) }
                                            None => {
                                                mem.Close()
                                                db.Close()
                                                return 1
                                            }
                                        }
                                    }
                                }
                                Err(e) => {
                                    mem.Close()
                                    db.Close()
                                    io.println("memq:" + e.Msg)
                                    return 1
                                }
                            }
                            mem.Close()
                        }
                        Err(e) => {
                            db.Close()
                            io.println("openbytes:" + e.Msg)
                            return 1
                        }
                    }
                }
                Err(e) => {
                    db.Close()
                    io.println("ser:" + e.Msg)
                    return 1
                }
            }

            // Authorizer still blocks ATTACH / journal_mode=WAL on on-disk DBs.
            match db.Exec("PRAGMA journal_mode = WAL", empty_vals()) {
                Ok(_) => {
                    db.Close()
                    io.println("wal_pragma_allowed")
                    return 1
                }
                Err(_) => { io.println("wal_pragma_blocked") }
            }
            match db.Exec("ATTACH DATABASE '/tmp/escape.db' AS ext", empty_vals()) {
                Ok(_) => {
                    db.Close()
                    io.println("attach_allowed")
                    return 1
                }
                Err(_) => { io.println("attach_blocked") }
            }

            db.Close()
        }
        Err(e) => {
            io.println("open1:" + e.Msg)
            return 1
        }
    }

    // 2. Reopen read-only and verify rows + integrity_check + write refusal.
    match sqlite.OpenInDirReadOnly(d, "app.db") {
        Ok(ro) => {
            match ro.Query("PRAGMA integrity_check", empty_vals()) {
                Ok(rows) => {
                    if len(rows) == 1 {
                        r0 := rows[0]
                        match r0.At(0) {
                            Some(v) => {
                                match v.AsText() {
                                    Some(txt) => { io.println("integrity:" + txt) }
                                    None => {
                                        ro.Close()
                                        return 1
                                    }
                                }
                            }
                            None => {
                                ro.Close()
                                return 1
                            }
                        }
                    }
                }
                Err(e) => {
                    ro.Close()
                    io.println("ic:" + e.Msg)
                    return 1
                }
            }
            match ro.Query("SELECT SUM(bal) AS total FROM ledger", empty_vals()) {
                Ok(rows) => {
                    if len(rows) == 1 {
                        r0 := rows[0]
                        match r0.Int("total") {
                            Some(tot) => { io.println("ro_total:" + strconv.Itoa(tot)) }
                            None => {
                                ro.Close()
                                return 1
                            }
                        }
                    }
                }
                Err(e) => {
                    ro.Close()
                    io.println("roq:" + e.Msg)
                    return 1
                }
            }
            match ro.Exec("INSERT INTO ledger VALUES (3, 'mallory', 999)", empty_vals()) {
                Ok(_) => {
                    ro.Close()
                    io.println("ro_write_allowed")
                    return 1
                }
                Err(_) => { io.println("ro_write_blocked") }
            }
            ro.Close()
        }
        Err(e) => {
            io.println("open_ro:" + e.Msg)
            return 1
        }
    }
    return 0
}
`
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	runOnce := func(name string, extraArgs ...string) {
		_ = os.Remove(filepath.Join(dataDir, "app.db"))
		_ = os.Remove(filepath.Join(dataDir, "backup.db"))
		outBin := filepath.Join(tmp, name)
		args := append([]string{"build"}, extraArgs...)
		args = append(args, "-o", outBin, prog)
		if out, err := exec.Command(bin, args...).CombinedOutput(); err != nil {
			t.Fatalf("build %s failed: %v\n%s", name, err, string(out))
		}
		out, err := exec.Command(outBin).CombinedOutput()
		if err != nil {
			t.Fatalf("run %s failed: %v\n%s", name, err, string(out))
		}
		s := string(out)
		for _, want := range []string{
			"live_overwrite_blocked",
			"backup_ok",
			"mem_sum:800",
			"wal_pragma_blocked",
			"attach_blocked",
			"integrity:ok",
			"ro_total:800",
			"ro_write_blocked",
		} {
			if !strings.Contains(s, want) {
				t.Fatalf("%s missing %q in output:\n%s", name, want, s)
			}
		}
		// Verify 0600 permissions on created DB file
		info, err := os.Stat(filepath.Join(dataDir, "app.db"))
		if err != nil {
			t.Fatalf("stat app.db: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected app.db mode 0600, got %o", info.Mode().Perm())
		}
	}

	runOnce("dir_default")
	runOnce("dir_dev", "--dev")
}

func TestSqliteOpenInDirSymlinkHardlinkFifoWALAndHotJournal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX Dir-confined SQLite security test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	outsideDir := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Build a small helper Aion binary that opens a given relative DB path in dataDir,
	// optionally in RO mode, and optionally executes a write.
	helperSrc := `package main

import "std/sqlite"

func empty_vals() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func main(os OS) i64 {
    args := os.args()
    io := os.io()
    if len(args) < 3 {
        io.println("usage")
        return 2
    }
    mode := args[1]
    rel := args[2]
    d := os.dir("` + filepath.ToSlash(dataDir) + `")
    if mode == "ro" {
        match sqlite.OpenInDirReadOnly(d, rel) {
            Ok(db) => {
                match db.Query("SELECT COUNT(*) FROM t", empty_vals()) {
                    Ok(_) => {
                        db.Close()
                        io.println("ok_ro")
                        return 0
                    }
                    Err(e) => {
                        db.Close()
                        io.println("err_query:" + e.Msg)
                        return 1
                    }
                }
            }
            Err(e) => {
                io.println("err_open:" + e.Msg)
                return 1
            }
        }
    }
    if mode == "seed" {
        match sqlite.OpenInDir(d, rel) {
            Ok(db) => {
                _ = db.Exec("CREATE TABLE IF NOT EXISTS t (x INTEGER)", empty_vals())
                match db.Exec("INSERT INTO t VALUES (1)", empty_vals()) {
                    Ok(_) => {
                        db.Close()
                        io.println("ok_seed")
                        return 0
                    }
                    Err(e) => {
                        db.Close()
                        io.println("err_write:" + e.Msg)
                        return 1
                    }
                }
            }
            Err(e) => {
                io.println("err_open:" + e.Msg)
                return 1
            }
        }
    }
    if mode == "write" {
        match sqlite.OpenInDir(d, rel) {
            Ok(db) => {
                match db.Exec("INSERT INTO t VALUES (2)", empty_vals()) {
                    Ok(_) => {
                        db.Close()
                        io.println("ok_write")
                        return 0
                    }
                    Err(e) => {
                        db.Close()
                        io.println("err_write:" + e.Msg)
                        return 1
                    }
                }
            }
            Err(e) => {
                io.println("err_open:" + e.Msg)
                return 1
            }
        }
    }
    if mode == "save" {
        match sqlite.OpenMemory() {
            Ok(mem) => {
                _ = mem.Exec("CREATE TABLE t (x INTEGER)", empty_vals())
                match mem.SaveToDir(d, rel) {
                    Ok(_) => {
                        mem.Close()
                        io.println("ok_save")
                        return 0
                    }
                    Err(e) => {
                        mem.Close()
                        io.println("err_save:" + e.Msg)
                        return 1
                    }
                }
            }
            Err(e) => {
                io.println("err_open:" + e.Msg)
                return 1
            }
        }
    }
    return 2
}
`
	helperPath := filepath.Join(tmp, "helper.ao")
	helperBin := filepath.Join(tmp, "helper")
	if err := os.WriteFile(helperPath, []byte(helperSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "build", "-o", helperBin, helperPath).CombinedOutput(); err != nil {
		t.Fatalf("build helper failed: %v\n%s", err, string(out))
	}

	// 1. Pre-planted symlink at db path -> rejected, outside target untouched.
	outsideTarget := filepath.Join(outsideDir, "victim.txt")
	if err := os.WriteFile(outsideTarget, []byte("DO_NOT_TOUCH"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideTarget, filepath.Join(dataDir, "sym.db")); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(helperBin, "seed", "sym.db").CombinedOutput(); err == nil {
		t.Fatalf("expected symlink db open to fail, succeeded:\n%s", string(out))
	}
	got, _ := os.ReadFile(outsideTarget)
	if string(got) != "DO_NOT_TOUCH" {
		t.Fatalf("outside symlink target was modified: %q", string(got))
	}

	// 2. Pre-planted symlink at <leaf>-journal on a NON-EMPTY DB -> rejected, target untouched.
	if out, err := exec.Command(helperBin, "seed", "real.db").CombinedOutput(); err != nil {
		t.Fatalf("seed real.db failed: %v\n%s", err, string(out))
	}
	journalVictim := filepath.Join(outsideDir, "journal_victim.txt")
	if err := os.WriteFile(journalVictim, []byte("KEEP_ME"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(journalVictim, filepath.Join(dataDir, "real.db-journal")); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(helperBin, "write", "real.db").CombinedOutput(); err == nil {
		t.Fatalf("expected symlink journal attack to fail, succeeded:\n%s", string(out))
	}
	gotJ, _ := os.ReadFile(journalVictim)
	if string(gotJ) != "KEEP_ME" {
		t.Fatalf("outside journal symlink target was modified: %q", string(gotJ))
	}
	_ = os.Remove(filepath.Join(dataDir, "real.db-journal"))

	// 3. Hard link (st_nlink > 1) -> rejected.
	hardOrig := filepath.Join(outsideDir, "hard_orig.db")
	rawReal, err := os.ReadFile(filepath.Join(dataDir, "real.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hardOrig, rawReal, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(hardOrig, filepath.Join(dataDir, "hard.db")); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(helperBin, "write", "hard.db").CombinedOutput(); err == nil {
		t.Fatalf("expected hard-linked db to be rejected, succeeded:\n%s", string(out))
	}

	// 4. Pre-planted FIFO -> rejected promptly without blocking.
	fifoPath := filepath.Join(dataDir, "pipe.db")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatal(err)
	}
	fifoDone := make(chan error, 1)
	go func() {
		_, err := exec.Command(helperBin, "seed", "pipe.db").CombinedOutput()
		fifoDone <- err
	}()
	select {
	case err := <-fifoDone:
		if err == nil {
			t.Fatalf("expected FIFO db to be rejected, succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("OpenInDir hung on FIFO path instead of rejecting with O_NONBLOCK")
	}

	// 5. WAL-mode on-disk DB (header bytes 18/19 == 2) -> rejected cleanly on both RW and RO.
	walBytes := append([]byte(nil), rawReal...)
	walBytes[18] = 2
	walBytes[19] = 2
	if err := os.WriteFile(filepath.Join(dataDir, "wal.db"), walBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"write", "ro"} {
		out, err := exec.Command(helperBin, mode, "wal.db").CombinedOutput()
		if err == nil || !strings.Contains(string(out), "WAL-mode") {
			t.Fatalf("expected WAL-mode rejection in mode=%s, err=%v out=%s", mode, err, string(out))
		}
	}

	// 6. Unrecovered hot journal -> OpenInDirReadOnly rejects cleanly, SaveToDir refuses to overwrite,
	//    and OpenInDir RW recovers cleanly.
	hotDB := filepath.Join(dataDir, "hot.db")
	if err := os.WriteFile(hotDB, rawReal, 0o600); err != nil {
		t.Fatal(err)
	}
	// Construct a valid SQLite rollback journal header (magic + sector=512 + pagesize=4096)
	// so SQLite genuinely treats it as an unrecovered hot journal.
	hotJournal := make([]byte, 512)
	copy(hotJournal[0:8], []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7})
	nPages := len(rawReal) / 4096
	hotJournal[19] = byte(nPages)
	hotJournal[22] = 0x02 // 512
	hotJournal[26] = 0x10 // 4096
	if err := os.WriteFile(hotDB+"-journal", hotJournal, 0o600); err != nil {
		t.Fatal(err)
	}
	// SaveToDir must refuse to overwrite a DB that has an existing rollback journal!
	outSave, errSave := exec.Command(helperBin, "save", "hot.db").CombinedOutput()
	if errSave == nil || !strings.Contains(string(outSave), "err_save:") {
		t.Fatalf("expected SaveToDir to refuse overwriting journaled DB, err=%v out=%s", errSave, string(outSave))
	}
	// SaveToDir must also refuse when ONLY <leaf>-journal exists (without <leaf> yet).
	if err := os.WriteFile(filepath.Join(dataDir, "orphan.db-journal"), hotJournal, 0o600); err != nil {
		t.Fatal(err)
	}
	outOrphan, errOrphan := exec.Command(helperBin, "save", "orphan.db").CombinedOutput()
	if errOrphan == nil || !strings.Contains(string(outOrphan), "err_save:") {
		t.Fatalf("expected SaveToDir to refuse overwriting path with orphan journal, err=%v out=%s", errOrphan, string(outOrphan))
	}
	_ = os.Remove(filepath.Join(dataDir, "orphan.db-journal"))

	outRO, errRO := exec.Command(helperBin, "ro", "hot.db").CombinedOutput()
	if errRO == nil || !strings.Contains(string(outRO), "hot journal") {
		t.Fatalf("expected hot-journal rejection on OpenInDirReadOnly, err=%v out=%s", errRO, string(outRO))
	}
	if outRW, errRW := exec.Command(helperBin, "write", "hot.db").CombinedOutput(); errRW != nil {
		t.Fatalf("expected OpenInDir RW to recover hot journal cleanly, err=%v out=%s", errRW, string(outRW))
	}

	// 7. Traversal `../escape.db` and symlinked parent subdir return Result.Err (exit 1, NOT signal/crash!).
	if err := os.Symlink(outsideDir, filepath.Join(dataDir, "linkdir")); err != nil {
		t.Fatal(err)
	}
	for _, badRel := range []string{"../escape.db", "/tmp/abs.db", "linkdir/a.db", "real.db-journal"} {
		cmd := exec.Command(helperBin, "seed", badRel)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected %q to be rejected, succeeded:\n%s", badRel, string(out))
		}
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
			t.Fatalf("expected clean Result.Err (exit 1) for %q, got exit=%d out=%s", badRel, cmd.ProcessState.ExitCode(), string(out))
		}
		if !strings.Contains(string(out), "err_open:") {
			t.Fatalf("expected clean err_open message for %q, got:\n%s", badRel, string(out))
		}
	}
}

func TestSqliteOpenInDirReadOnlyAndSandbox(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sandbox test")
	}
	root := t.TempDir()

	// 1. Writable sandbox (`io,dir`) runs OpenInDir CRUD + commit cleanly (also tests Linux seccomp allowlist!).
	pRW := defaultSandboxPolicy()
	if err := pRW.applyAllowCaps("io,dir"); err != nil {
		t.Fatal(err)
	}
	pRW.DirRoot = root
	resRW := runSandboxSnippet(t, `package main
import "std/sqlite"
func main(os OS) i64 {
    d := os.dir(".")
    io := os.io()
    var p []sqlite.Val = make([]sqlite.Val, 0)
    match sqlite.OpenInDir(d, "sandbox.db") {
        Ok(db) => {
            _ = db.Exec("CREATE TABLE kv (k TEXT PRIMARY KEY, v INTEGER)", p)
            _ = db.Exec("INSERT INTO kv VALUES (?, ?)", []sqlite.Val{sqlite.Val.Text("ok"), sqlite.Val.Int(42)})
            db.Close()
            io.println("rw_ok")
            return 0
        }
        Err(e) => {
            io.println("rw_err:" + e.Msg)
            return 1
        }
    }
    return 0
}`, pRW)
	if !resRW.OK || !strings.Contains(resRW.Stdout, "rw_ok") {
		t.Fatalf("expected writable sandbox OpenInDir to succeed, got %+v", resRW)
	}

	// 2. Read-only sandbox (`io,dir-ro`) statically DENIES sqlite.OpenInDir with E108_SANDBOX_CAP_DENIED.
	pRO := defaultSandboxPolicy()
	if err := pRO.applyAllowCaps("io,dir-ro"); err != nil {
		t.Fatal(err)
	}
	pRO.DirRoot = root
	resDeny := runSandboxSnippet(t, `package main
import "std/sqlite"
func main(os OS) i64 {
    d := os.dir(".")
    match sqlite.OpenInDir(d, "sandbox.db") {
        Ok(db) => {
            db.Close()
            return 0
        }
        Err(_) => { return 1 }
    }
    return 0
}`, pRO)
	if resDeny.OK || (resDeny.Diagnostic == nil && !strings.Contains(resDeny.Stderr+resDeny.Stdout, "E108_SANDBOX_CAP_DENIED")) ||
		(resDeny.Diagnostic != nil && !strings.Contains(resDeny.Diagnostic.Error(), "E108_SANDBOX_CAP_DENIED")) {
		t.Fatalf("expected static E108_SANDBOX_CAP_DENIED for OpenInDir under dir-ro, got %+v", resDeny)
	}

	// 3. Read-only sandbox (`io,dir-ro`) ALLOWS sqlite.OpenInDirReadOnly and reads rows cleanly.
	resAllowRO := runSandboxSnippet(t, `package main
import "std/sqlite"
import "std/strconv"
func main(os OS) i64 {
    d := os.dir(".")
    io := os.io()
    var p []sqlite.Val = make([]sqlite.Val, 0)
    match sqlite.OpenInDirReadOnly(d, "sandbox.db") {
        Ok(db) => {
            match db.Query("SELECT v FROM kv WHERE k = ?", []sqlite.Val{sqlite.Val.Text("ok")}) {
                Ok(rows) => {
                    if len(rows) == 1 {
                        r0 := rows[0]
                        match r0.Int("v") {
                            Some(n) => { io.println("ro_val:" + strconv.Itoa(n)) }
                            None => {
                                db.Close()
                                return 1
                            }
                        }
                    }
                }
                Err(e) => {
                    db.Close()
                    io.println("qerr:" + e.Msg)
                    return 1
                }
            }
            match db.Exec("INSERT INTO kv VALUES ('bad', 99)", p) {
                Ok(_) => {
                    db.Close()
                    io.println("write_leaked")
                    return 1
                }
                Err(_) => { io.println("write_denied") }
            }
            db.Close()
            return 0
        }
        Err(e) => {
            io.println("ro_err:" + e.Msg)
            return 1
        }
    }
    return 0
}`, pRO)
	if !resAllowRO.OK || !strings.Contains(resAllowRO.Stdout, "ro_val:42") || !strings.Contains(resAllowRO.Stdout, "write_denied") {
		t.Fatalf("expected dir-ro OpenInDirReadOnly to succeed and block writes, got %+v", resAllowRO)
	}
}

func TestSqliteOpenInDirTwoProcessLockAndStockCli(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX multi-process locking test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Build lock-test binary with `hold`, `contend`, and `verify` subcommands.
	src := `package main

import "std/sqlite"
import "std/strconv"

func empty_vals() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func main(os OS) i64 {
    args := os.args()
    io := os.io()
    d := os.dir("` + filepath.ToSlash(dataDir) + `")
    mode := args[1]

    if mode == "init" {
        match sqlite.OpenInDir(d, "lock.db") {
            Ok(db) => {
                _ = db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY, src TEXT)", empty_vals())
                db.Close()
                return 0
            }
            Err(e) => {
                io.println("init:" + e.Msg)
                return 1
            }
        }
    }

    if mode == "hold" {
        clk := os.clock()
        match sqlite.OpenInDir(d, "lock.db") {
            Ok(db) => {
                match db.Exec("BEGIN EXCLUSIVE", empty_vals()) {
                    Ok(_) => {}
                    Err(e) => {
                        db.Close()
                        io.println("begin:" + e.Msg)
                        return 1
                    }
                }
                match db.Exec("INSERT INTO items VALUES (1, 'holder')", empty_vals()) {
                    Ok(_) => {}
                    Err(e) => {
                        db.Close()
                        io.println("ins:" + e.Msg)
                        return 1
                    }
                }
                io.println("LOCKED")
                var spins i64 = 0
                for d.exists("release.flag") == 0 && spins < 500 {
                    _ = clk.sleep_ms(10)
                    spins++
                }
                match db.Commit() {
                    Ok(_) => {}
                    Err(e) => {
                        db.Close()
                        io.println("commit:" + e.Msg)
                        return 1
                    }
                }
                db.Close()
                io.println("COMMITTED")
                return 0
            }
            Err(e) => {
                io.println("open:" + e.Msg)
                return 1
            }
        }
    }

    if mode == "contend" {
        match sqlite.OpenInDir(d, "lock.db") {
            Ok(db) => {
                _ = db.SetBusyTimeout(50)
                match db.Begin() {
                    Ok(_) => {
                        _ = db.Exec("INSERT INTO items VALUES (2, 'contender')", empty_vals())
                        _ = db.Commit()
                        db.Close()
                        io.println("ACQUIRED")
                        return 0
                    }
                    Err(e) => {
                        db.Close()
                        if sqlite.IsBusy(e) {
                            io.println("BUSY")
                            return 10
                        }
                        io.println("OTHER:" + e.Msg)
                        return 1
                    }
                }
            }
            Err(e) => {
                if sqlite.IsBusy(e) {
                    io.println("BUSY")
                    return 10
                }
                io.println("OPEN_ERR:" + e.Msg)
                return 1
            }
        }
    }

    if mode == "count" {
        match sqlite.OpenInDirReadOnly(d, "lock.db") {
            Ok(db) => {
                match db.Query("SELECT COUNT(*) AS c FROM items", empty_vals()) {
                    Ok(rows) => {
                        if len(rows) == 1 {
                            r0 := rows[0]
                            match r0.Int("c") {
                                Some(n) => { io.println("COUNT:" + strconv.Itoa(n)) }
                                None => {
                                    db.Close()
                                    return 1
                                }
                            }
                        }
                    }
                    Err(e) => {
                        db.Close()
                        io.println("cnt:" + e.Msg)
                        return 1
                    }
                }
                db.Close()
                return 0
            }
            Err(e) => {
                io.println("open_cnt:" + e.Msg)
                return 1
            }
        }
    }

    return 2
}
`
	prog := filepath.Join(tmp, "locktest.ao")
	lockBin := filepath.Join(tmp, "locktest")
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "build", "-o", lockBin, prog).CombinedOutput(); err != nil {
		t.Fatalf("build locktest failed: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(lockBin, "init").CombinedOutput(); err != nil {
		t.Fatalf("init failed: %v\n%s", err, string(out))
	}

	// 1. Two-process Aion contention: process A holds EXCLUSIVE lock, process B gets sqlite.IsBusy == true.
	holder := exec.Command(lockBin, "hold")
	holderOut, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(holderOut)
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != "LOCKED" {
		_ = holder.Process.Kill()
		t.Fatalf("holder failed to reach LOCKED state: %q", scanner.Text())
	}

	contendCmd := exec.Command(lockBin, "contend")
	contendOut, contendErr := contendCmd.CombinedOutput()
	if contendErr == nil || !strings.Contains(string(contendOut), "BUSY") {
		_ = holder.Process.Kill()
		t.Fatalf("expected BUSY from contending process while lock held, err=%v out=%s", contendErr, string(contendOut))
	}

	// Release holder via flag file and wait for clean commit.
	if err := os.WriteFile(filepath.Join(dataDir, "release.flag"), []byte("go"), 0o600); err != nil {
		_ = holder.Process.Kill()
		t.Fatal(err)
	}
	if err := holder.Wait(); err != nil {
		t.Fatalf("holder wait failed: %v", err)
	}

	// Contender now succeeds and inserts row 2.
	if out, err := exec.Command(lockBin, "contend").CombinedOutput(); err != nil || !strings.Contains(string(out), "ACQUIRED") {
		t.Fatalf("expected contender to succeed after release, err=%v out=%s", err, string(out))
	}
	if out, err := exec.Command(lockBin, "count").CombinedOutput(); err != nil || !strings.Contains(string(out), "COUNT:2") {
		t.Fatalf("expected COUNT:2 after both commits, err=%v out=%s", err, string(out))
	}

	// 2. Stock sqlite3 CLI interoperability (if installed): stock sqlite3 holds EXCLUSIVE lock -> Aion sees BUSY;
	//    after stock sqlite3 commits, Aion & stock sqlite3 both verify integrity_check == ok.
	if cliPath, err := exec.LookPath("sqlite3"); err == nil {
		dbFile := filepath.Join(dataDir, "lock.db")
		cli := exec.Command(cliPath, dbFile)
		cliIn, err := cli.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		cliOut, err := cli.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cli.Start(); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(cliIn, "BEGIN EXCLUSIVE;\nINSERT INTO items VALUES (3, 'cli');\nSELECT 'CLI_LOCKED';\n")
		cliScan := bufio.NewScanner(cliOut)
		if !cliScan.Scan() || strings.TrimSpace(cliScan.Text()) != "CLI_LOCKED" {
			_ = cli.Process.Kill()
			t.Fatalf("stock sqlite3 failed to lock DB: %q", cliScan.Text())
		}

		// Aion contender must observe BUSY against stock sqlite3's POSIX lock!
		outB, errB := exec.Command(lockBin, "contend").CombinedOutput()
		if errB == nil || !strings.Contains(string(outB), "BUSY") {
			_ = cli.Process.Kill()
			t.Fatalf("expected BUSY against stock sqlite3 EXCLUSIVE lock, err=%v out=%s", errB, string(outB))
		}

		_, _ = io.WriteString(cliIn, "COMMIT;\n.quit\n")
		_ = cliIn.Close()
		if err := cli.Wait(); err != nil {
			t.Fatalf("stock sqlite3 wait failed: %v", err)
		}

		// Aion reads all 3 rows cleanly, and stock sqlite3 verifies integrity_check.
		if out, err := exec.Command(lockBin, "count").CombinedOutput(); err != nil || !strings.Contains(string(out), "COUNT:3") {
			t.Fatalf("expected COUNT:3 after stock sqlite3 commit, err=%v out=%s", err, string(out))
		}
		icOut, icErr := exec.Command(cliPath, dbFile, "PRAGMA integrity_check;").CombinedOutput()
		if icErr != nil || strings.TrimSpace(string(icOut)) != "ok" {
			t.Fatalf("stock sqlite3 integrity_check failed: err=%v out=%q", icErr, string(icOut))
		}
	}
}

func TestSqliteOpenInDirKill9Durability(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SIGKILL durability test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	src := `package main

import "std/sqlite"
import "std/strconv"

func empty_vals() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func main(os OS) i64 {
    args := os.args()
    io := os.io()
    d := os.dir("` + filepath.ToSlash(dataDir) + `")
    mode := args[1]

    if mode == "writer" {
        match sqlite.OpenInDir(d, "crash.db") {
            Ok(db) => {
                _ = db.Exec("CREATE TABLE commits (id INTEGER PRIMARY KEY, payload TEXT)", empty_vals())
                var i i64 = 1
                for i <= 10000 {
                    match db.Begin() {
                        Ok(_) => {}
                        Err(e) => {
                            db.Close()
                            io.println("b:" + e.Msg)
                            return 1
                        }
                    }
                    match db.Exec("INSERT INTO commits VALUES (?, ?)", []sqlite.Val{sqlite.Val.Int(i), sqlite.Val.Text("durable_payload_row")}) {
                        Ok(_) => {}
                        Err(e) => {
                            db.Close()
                            io.println("ins:" + e.Msg)
                            return 1
                        }
                    }
                    match db.Commit() {
                        Ok(_) => {}
                        Err(e) => {
                            db.Close()
                            io.println("c:" + e.Msg)
                            return 1
                        }
                    }
                    io.println("COMMIT:" + strconv.Itoa(i))
                    i++
                }
                db.Close()
                return 0
            }
            Err(e) => {
                io.println("open:" + e.Msg)
                return 1
            }
        }
    }

    if mode == "verify" {
        match sqlite.OpenInDir(d, "crash.db") {
            Ok(db) => {
                match db.Query("PRAGMA integrity_check", empty_vals()) {
                    Ok(rows) => {
                        if len(rows) == 1 {
                            r0 := rows[0]
                            match r0.At(0) {
                                Some(v) => {
                                    match v.AsText() {
                                        Some(s) => { io.println("IC:" + s) }
                                        None => {
                                            db.Close()
                                            return 1
                                        }
                                    }
                                }
                                None => {
                                    db.Close()
                                    return 1
                                }
                            }
                        }
                    }
                    Err(e) => {
                        db.Close()
                        io.println("ic:" + e.Msg)
                        return 1
                    }
                }
                match db.Query("SELECT COUNT(*) AS c, COALESCE(MAX(id), 0) AS m FROM commits", empty_vals()) {
                    Ok(rows) => {
                        if len(rows) == 1 {
                            r0 := rows[0]
                            var cnt i64 = 0
                            var mx i64 = 0
                            match r0.Int("c") {
                                Some(v) => { cnt = v }
                                None => {}
                            }
                            match r0.Int("m") {
                                Some(v) => { mx = v }
                                None => {}
                            }
                            io.println("STATS:" + strconv.Itoa(cnt) + ":" + strconv.Itoa(mx))
                        }
                    }
                    Err(e) => {
                        db.Close()
                        io.println("st:" + e.Msg)
                        return 1
                    }
                }
                db.Close()
                return 0
            }
            Err(e) => {
                io.println("vopen:" + e.Msg)
                return 1
            }
        }
    }
    return 2
}
`
	prog := filepath.Join(tmp, "crash.ao")
	crashBin := filepath.Join(tmp, "crashbin")
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "build", "-o", crashBin, prog).CombinedOutput(); err != nil {
		t.Fatalf("build crashbin failed: %v\n%s", err, string(out))
	}

	cmd := exec.Command(crashBin, "writer")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	var lastCommitted int64
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "COMMIT:") {
			id, err := strconv.ParseInt(strings.TrimPrefix(line, "COMMIT:"), 10, 64)
			if err == nil {
				lastCommitted = id
				if lastCommitted >= 15 {
					_ = cmd.Process.Signal(syscall.SIGKILL)
					break
				}
			}
		}
	}
	_ = cmd.Wait()
	if lastCommitted < 15 {
		t.Fatalf("expected at least 15 commits before SIGKILL, got %d", lastCommitted)
	}

	// Reopen after SIGKILL: integrity_check == ok, and all committed IDs survived!
	vOut, vErr := exec.Command(crashBin, "verify").CombinedOutput()
	if vErr != nil {
		t.Fatalf("verify after SIGKILL failed: %v\n%s", vErr, string(vOut))
	}
	s := string(vOut)
	if !strings.Contains(s, "IC:ok") {
		t.Fatalf("expected IC:ok after SIGKILL, got:\n%s", s)
	}
	var gotCnt, gotMax int64
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(line, "STATS:") {
			parts := strings.Split(strings.TrimSpace(line), ":")
			if len(parts) == 3 {
				gotCnt, _ = strconv.ParseInt(parts[1], 10, 64)
				gotMax, _ = strconv.ParseInt(parts[2], 10, 64)
			}
		}
	}
	if gotCnt < lastCommitted || gotMax < lastCommitted {
		t.Fatalf("committed rows lost after SIGKILL: reported=%d survived_cnt=%d survived_max=%d", lastCommitted, gotCnt, gotMax)
	}
}

// TestSqliteOpenInDirFaultInjectedSyncDurability compiles the exact production
// `cruntime.Sqlite` VFS code against a simulated volatile-vs-durable storage
// harness that drops all unsynced file writes and unsynced parent-dir entries on
// power cut. It verifies:
//  1. Normal VFS survives power cut after commit AND recovers cleanly at every
//     intermediate I/O step during a subsequent transaction.
//  2. Negative control 1 (disabling file fsync) is caught by the power-cut check.
//  3. Negative control 2 (disabling parent-dir fsync) is caught by the power-cut check.
func TestSqliteOpenInDirFaultInjectedSyncDurability(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fault-injection VFS test")
	}
	tmp := t.TempDir()
	harnessPath := filepath.Join(tmp, "vfs_fault_harness.c")

	harnessPrefix := `#define _GNU_SOURCE 1
#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <stdarg.h>
#include <string.h>
#include <pthread.h>
#include <sqlite3.h>
#include <ctype.h>
#include <fcntl.h>
#include <sys/stat.h>
#include <sys/time.h>
#include <unistd.h>
#include <errno.h>

#define AION_GLOBAL static
#define AION_INIT(x) = x

typedef struct { const char* data; int64_t len; } AionStr;
typedef struct { uint8_t* data; int64_t len; int64_t cap; } AionSliceU8Header;
typedef AionSliceU8Header* AionSliceU8;
typedef struct AionCapDirObj {
    int64_t dir_id;
    int root_fd;
    int32_t readonly;
    AionStr root;
    AionStr sub_rel;
    struct AionCapDirObj* anchor;
} AionCapDirObj;
typedef AionCapDirObj* AionCapDir;

static int64_t aion_live_allocs = 0;
static void aion_mem_track_add(int64_t n) { (void)n; }
static void aion_mem_track_sub(int64_t n) { (void)n; }
static AionStr aion_str_lit(const char* s) { AionStr r; r.data = s; r.len = (int64_t)strlen(s); return r; }
static AionStr aion_str_alloc(int64_t n) {
    char* p = (char*)calloc(1, (size_t)n + 1);
    AionStr r; r.data = p; r.len = n; return r;
}
static AionSliceU8 AionSliceU8_new(int64_t n) {
    AionSliceU8 s = (AionSliceU8)calloc(1, sizeof(AionSliceU8Header));
    s->data = (uint8_t*)calloc(1, (size_t)(n > 0 ? n : 1));
    s->len = n; s->cap = n; return s;
}

// --- Volatile vs Durable power-cut storage simulator ---
#define SIM_MAX_FILES 16
#define SIM_MAX_FDS   64

typedef struct {
    int used;
    char name[128];
    int vol_exists;
    int dur_exists;
    uint8_t* vol_buf;
    size_t vol_len;
    uint8_t* dur_buf;
    size_t dur_len;
} SimFile;

typedef struct {
    int fd;
    int is_dir;
    int file_idx;
} SimFdMap;

static SimFile sim_files[SIM_MAX_FILES];
static SimFdMap sim_fds[SIM_MAX_FDS];
static int sim_dir_fd = -1;
static char sim_vol_dir[512];
static char sim_crash_dir[512];
static int sim_check_every_step = 0;
static int sim_step_checks = 0;
static int sim_step_failures = 0;
static int sim_file_sync_count = 0;
static int sim_dir_sync_count = 0;

static int sim_find_or_alloc_file(const char* name, int create) {
    for (int i = 0; i < SIM_MAX_FILES; i++) {
        if (sim_files[i].used && strcmp(sim_files[i].name, name) == 0) return i;
    }
    if (!create) return -1;
    for (int i = 0; i < SIM_MAX_FILES; i++) {
        if (!sim_files[i].used) {
            memset(&sim_files[i], 0, sizeof(SimFile));
            sim_files[i].used = 1;
            snprintf(sim_files[i].name, sizeof(sim_files[i].name), "%s", name);
            return i;
        }
    }
    return -1;
}

static void sim_track_fd(int fd, int is_dir, int file_idx) {
    for (int i = 0; i < SIM_MAX_FDS; i++) {
        if (sim_fds[i].fd == 0 || sim_fds[i].fd == fd) {
            sim_fds[i].fd = fd;
            sim_fds[i].is_dir = is_dir;
            sim_fds[i].file_idx = file_idx;
            return;
        }
    }
}

static SimFdMap* sim_lookup_fd(int fd) {
    for (int i = 0; i < SIM_MAX_FDS; i++) {
        if (sim_fds[i].fd == fd) return &sim_fds[i];
    }
    return NULL;
}

static void sim_untrack_fd(int fd) {
    for (int i = 0; i < SIM_MAX_FDS; i++) {
        if (sim_fds[i].fd == fd) {
            sim_fds[i].fd = 0;
            sim_fds[i].is_dir = 0;
            sim_fds[i].file_idx = -1;
        }
    }
}

// Reconstruct durable-only disk image (simulating sudden power loss) and verify
// stock SQLite recovery produces integrity_check == ok and expected row count in [min_rows, max_rows].
static int sim_verify_powercut(int min_rows, int max_rows) {
    char db_path[640], j_path[640];
    snprintf(db_path, sizeof(db_path), "%s/app.db", sim_crash_dir);
    snprintf(j_path, sizeof(j_path), "%s/app.db-journal", sim_crash_dir);
    unlink(db_path);
    unlink(j_path);

    int wrote_db = 0;
    for (int i = 0; i < SIM_MAX_FILES; i++) {
        if (!sim_files[i].used || !sim_files[i].dur_exists) continue;
        char p[640];
        snprintf(p, sizeof(p), "%s/%s", sim_crash_dir, sim_files[i].name);
        FILE* fp = fopen(p, "wb");
        if (!fp) return 0;
        if (sim_files[i].dur_len > 0 && sim_files[i].dur_buf) {
            fwrite(sim_files[i].dur_buf, 1, sim_files[i].dur_len, fp);
        }
        fclose(fp);
        if (strcmp(sim_files[i].name, "app.db") == 0) wrote_db = 1;
    }
    if (!wrote_db) return 0;

    sqlite3* rdb = NULL;
    if (sqlite3_open_v2(db_path, &rdb, SQLITE_OPEN_READWRITE, NULL) != SQLITE_OK || !rdb) {
        if (rdb) sqlite3_close(rdb);
        return 0;
    }
    sqlite3_stmt* st = NULL;
    int ok = 0;
    if (sqlite3_prepare_v2(rdb, "PRAGMA integrity_check;", -1, &st, NULL) == SQLITE_OK &&
        sqlite3_step(st) == SQLITE_ROW) {
        const unsigned char* txt = sqlite3_column_text(st, 0);
        if (txt && strcmp((const char*)txt, "ok") == 0) ok = 1;
    }
    if (st) sqlite3_finalize(st);
    if (!ok) { sqlite3_close(rdb); return 0; }

    st = NULL;
    int rows = -1;
    if (sqlite3_prepare_v2(rdb, "SELECT COUNT(*) FROM t;", -1, &st, NULL) == SQLITE_OK &&
        sqlite3_step(st) == SQLITE_ROW) {
        rows = sqlite3_column_int(st, 0);
    }
    if (st) sqlite3_finalize(st);
    sqlite3_close(rdb);
    return (rows >= min_rows && rows <= max_rows) ? 1 : 0;
}

static void sim_maybe_check_intermediate(void) {
    if (!sim_check_every_step) return;
    sim_step_checks++;
    if (!sim_verify_powercut(1, 2)) {
        sim_step_failures++;
    }
}

static int sim_openat(int dirfd, const char* path, int flags, ...) {
    mode_t mode = 0;
    if (flags & O_CREAT) {
        va_list ap;
        va_start(ap, flags);
        mode = (mode_t)va_arg(ap, int);
        va_end(ap);
    }
    int fd = openat(dirfd, path, flags, mode);
    if (fd >= 0 && dirfd == sim_dir_fd && strchr(path, '/') == NULL) {
        int idx = sim_find_or_alloc_file(path, 1);
        if (idx >= 0) {
            if (flags & O_CREAT) {
                sim_files[idx].vol_exists = 1;
            }
            sim_track_fd(fd, 0, idx);
        }
    }
    return fd;
}

static ssize_t sim_pwrite(int fd, const void* buf, size_t count, off_t offset) {
    ssize_t n = pwrite(fd, buf, count, offset);
    if (n > 0) {
        SimFdMap* m = sim_lookup_fd(fd);
        if (m && !m->is_dir && m->file_idx >= 0) {
            SimFile* sf = &sim_files[m->file_idx];
            size_t end = (size_t)offset + (size_t)n;
            if (end > sf->vol_len) {
                uint8_t* nb = (uint8_t*)realloc(sf->vol_buf, end);
                if (nb) {
                    memset(nb + sf->vol_len, 0, end - sf->vol_len);
                    sf->vol_buf = nb;
                    sf->vol_len = end;
                }
            }
            if (sf->vol_buf && end <= sf->vol_len) {
                memcpy(sf->vol_buf + offset, buf, (size_t)n);
            }
            sim_maybe_check_intermediate();
        }
    }
    return n;
}

static int sim_ftruncate(int fd, off_t length) {
    int rc = ftruncate(fd, length);
    if (rc == 0) {
        SimFdMap* m = sim_lookup_fd(fd);
        if (m && !m->is_dir && m->file_idx >= 0) {
            SimFile* sf = &sim_files[m->file_idx];
            sf->vol_len = (size_t)length;
            if (sf->vol_len > 0) {
                sf->vol_buf = (uint8_t*)realloc(sf->vol_buf, sf->vol_len);
            }
            sim_maybe_check_intermediate();
        }
    }
    return rc;
}

static void sim_commit_sync_fd(int fd) {
    SimFdMap* m = sim_lookup_fd(fd);
    if (!m) return;
    if (m->is_dir) {
        sim_dir_sync_count++;
#ifndef AION_TEST_DISABLE_DIRSYNC
        for (int i = 0; i < SIM_MAX_FILES; i++) {
            if (sim_files[i].used) {
                sim_files[i].dur_exists = sim_files[i].vol_exists;
            }
        }
#endif
        sim_maybe_check_intermediate();
    } else if (m->file_idx >= 0) {
        sim_file_sync_count++;
#ifndef AION_TEST_DISABLE_FSYNC
        SimFile* sf = &sim_files[m->file_idx];
        free(sf->dur_buf);
        sf->dur_buf = NULL;
        sf->dur_len = sf->vol_len;
        if (sf->dur_len > 0) {
            sf->dur_buf = (uint8_t*)malloc(sf->dur_len);
            memcpy(sf->dur_buf, sf->vol_buf, sf->dur_len);
        }
#endif
        sim_maybe_check_intermediate();
    }
}

static int sim_fsync(int fd) {
    int rc = fsync(fd);
    if (rc == 0) sim_commit_sync_fd(fd);
    return rc;
}

static int sim_fcntl(int fd, int cmd, ...) {
    va_list ap;
    va_start(ap, cmd);
    int rc = 0;
#ifdef F_FULLFSYNC
    if (cmd == F_FULLFSYNC) {
        va_end(ap);
        rc = fcntl(fd, F_FULLFSYNC);
        if (rc == 0) sim_commit_sync_fd(fd);
        return rc;
    }
#endif
    if (cmd == F_GETFL) {
        va_end(ap);
        return fcntl(fd, cmd);
    }
#ifdef F_OFD_SETLK
    if (cmd == F_OFD_SETLK || cmd == F_OFD_GETLK || cmd == F_SETLK || cmd == F_GETLK) {
#else
    if (cmd == F_SETLK || cmd == F_GETLK) {
#endif
        void* p = va_arg(ap, void*);
        va_end(ap);
        return fcntl(fd, cmd, p);
    }
    int arg = va_arg(ap, int);
    va_end(ap);
    rc = fcntl(fd, cmd, arg);
    if (cmd == F_DUPFD_CLOEXEC && rc >= 0) {
        SimFdMap* m = sim_lookup_fd(fd);
        if (m) {
            sim_track_fd(rc, m->is_dir, m->file_idx);
            if (m->is_dir) sim_dir_fd = rc;
        }
    }
    return rc;
}

static int sim_unlinkat(int dirfd, const char* path, int flags) {
    int rc = unlinkat(dirfd, path, flags);
    if (rc == 0 && dirfd == sim_dir_fd) {
        int idx = sim_find_or_alloc_file(path, 0);
        if (idx >= 0) {
            sim_files[idx].vol_exists = 0;
            sim_maybe_check_intermediate();
        }
    }
    return rc;
}

static int sim_close(int fd) {
    sim_untrack_fd(fd);
    return close(fd);
}

#define openat    sim_openat
#define pwrite    sim_pwrite
#define ftruncate sim_ftruncate
#define fsync     sim_fsync
#define fcntl     sim_fcntl
#define unlinkat  sim_unlinkat
#define close     sim_close
`

	harnessSuffix := `
#undef openat
#undef pwrite
#undef ftruncate
#undef fsync
#undef fcntl
#undef unlinkat
#undef close

int main(int argc, char** argv) {
    if (argc < 3) return 2;
    snprintf(sim_vol_dir, sizeof(sim_vol_dir), "%s", argv[1]);
    snprintf(sim_crash_dir, sizeof(sim_crash_dir), "%s", argv[2]);

    int root_fd = open(sim_vol_dir, O_RDONLY | O_DIRECTORY | O_CLOEXEC);
    if (root_fd < 0) return 3;
    sim_dir_fd = root_fd;
    sim_track_fd(root_fd, 1, -1);

    AionCapDirObj cap;
    memset(&cap, 0, sizeof(cap));
    cap.dir_id = 1;
    cap.root_fd = root_fd;
    cap.readonly = 0;
    cap.root = aion_str_lit(sim_vol_dir);

    int64_t h = aion_sqlite_open_dir(&cap, aion_str_lit("app.db"));
    if (h < 0) {
        fprintf(stderr, "open_dir failed: %s\n", aion_sqlite_tls_err);
        return 4;
    }

    int64_t s1 = aion_sqlite_prepare(h, aion_str_lit("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)"));
    if (s1 < 0 || aion_sqlite_step(s1) != 101) { fprintf(stderr, "ddl failed\n"); return 5; }
    aion_sqlite_finalize(s1);

    int64_t s2 = aion_sqlite_prepare(h, aion_str_lit("INSERT INTO t VALUES (1, 'one')"));
    if (s2 < 0 || aion_sqlite_step(s2) != 101) { fprintf(stderr, "ins1 failed\n"); return 6; }
    aion_sqlite_finalize(s2);

    // Power cut right after Tx 1 commit: MUST contain row 1 in durable state!
    if (!sim_verify_powercut(1, 1)) {
        fprintf(stderr, "POWERCUT_TX1_FAILED (file_syncs=%d dir_syncs=%d)\n", sim_file_sync_count, sim_dir_sync_count);
        return 10;
    }

    // Tx 2: verify power cut at EVERY intermediate I/O step recovers cleanly to 1 or 2 rows.
    sim_check_every_step = 1;
    int64_t s3 = aion_sqlite_prepare(h, aion_str_lit("INSERT INTO t VALUES (2, 'two')"));
    if (s3 < 0 || aion_sqlite_step(s3) != 101) { fprintf(stderr, "ins2 failed\n"); return 7; }
    aion_sqlite_finalize(s3);
    sim_check_every_step = 0;

    if (sim_step_failures != 0 || sim_step_checks == 0) {
        fprintf(stderr, "INTERMEDIATE_POWERCUT_FAILED checks=%d failures=%d\n", sim_step_checks, sim_step_failures);
        return 11;
    }

    // Power cut right after Tx 2 commit: MUST contain both rows 1 and 2!
    if (!sim_verify_powercut(2, 2)) {
        fprintf(stderr, "POWERCUT_TX2_FAILED\n");
        return 12;
    }

    aion_sqlite_close(h);
    close(root_fd);
    printf("FAULT_INJECT_OK file_syncs=%d dir_syncs=%d step_checks=%d\n",
           sim_file_sync_count, sim_dir_sync_count, sim_step_checks);
    return 0;
}
`

	var buf bytes.Buffer
	buf.WriteString(harnessPrefix)
	// Strip duplicate top #includes from cruntime.Sqlite so #define wrappers apply cleanly.
	for _, line := range strings.Split(cruntime.Sqlite, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#include <") {
			continue
		}
		buf.WriteString(line)
		buf.WriteByte('\n')
	}
	buf.WriteString(harnessSuffix)
	if err := os.WriteFile(harnessPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	cc := "cc"
	if envCC := os.Getenv("CC"); envCC != "" {
		cc = envCC
	}

	runVariant := func(name string, extraFlags ...string) (string, error) {
		outBin := filepath.Join(tmp, name)
		args := []string{"-O1", harnessPath, "-o", outBin}
		args = append(args, extraFlags...)
		args = append(args, "-lsqlite3", "-lpthread")
		if cOut, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
			t.Fatalf("compile %s failed: %v\n%s", name, err, string(cOut))
		}
		volDir := filepath.Join(tmp, name+"_vol")
		crashDir := filepath.Join(tmp, name+"_crash")
		_ = os.MkdirAll(volDir, 0o755)
		_ = os.MkdirAll(crashDir, 0o755)
		runOut, runErr := exec.Command(outBin, volDir, crashDir).CombinedOutput()
		return string(runOut), runErr
	}

	// 1. Real VFS passes every power-cut assertion (post-Tx1, every intermediate Tx2 step, post-Tx2).
	outOK, errOK := runVariant("vfs_real")
	if errOK != nil || !strings.Contains(outOK, "FAULT_INJECT_OK") {
		t.Fatalf("real aion_dir VFS failed fault-injected sync durability: err=%v out=%s", errOK, outOK)
	}

	// 2. Negative control 1: disabling file fsync MUST be caught!
	outNoFsync, errNoFsync := runVariant("vfs_no_fsync", "-DAION_TEST_DISABLE_FSYNC")
	if errNoFsync == nil || !strings.Contains(outNoFsync, "POWERCUT_TX1_FAILED") {
		t.Fatalf("fault harness failed to catch disabled file fsync! err=%v out=%s", errNoFsync, outNoFsync)
	}

	// 3. Negative control 2: disabling parent-dir fsync MUST be caught!
	outNoDirSync, errNoDirSync := runVariant("vfs_no_dirsync", "-DAION_TEST_DISABLE_DIRSYNC")
	if errNoDirSync == nil || !strings.Contains(outNoDirSync, "POWERCUT_TX1_FAILED") {
		t.Fatalf("fault harness failed to catch disabled parent-dir fsync! err=%v out=%s", errNoDirSync, outNoDirSync)
	}
}

func TestSqliteOpenInDirConcurrentASanAndTSan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sanitizer test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	testFile := filepath.Join(tmp, "dir_conc.ao")
	src := fmt.Sprintf(`package main

import "std/sqlite"

func empty_p() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func main(os OS) i64 {
    d := os.dir("%s")
    io := os.io()
    sp := os.spawn()
    match sqlite.OpenInDir(d, "conc.db") {
        Ok(init_db) => {
            _ = init_db.Exec("CREATE TABLE IF NOT EXISTS events (tid INTEGER, seq INTEGER)", empty_p())
            _ = init_db.Exec("DELETE FROM events", empty_p())
            init_db.Close()
        }
        Err(e) => {
            io.println("init open failed: " + e.Msg)
            return 1
        }
    }

    var threads []i64 = make([]i64, 0)
    var tid i64 = 0
    for tid < 4 {
        t_id := tid
        th := sp.run(func() i64 {
            match sqlite.OpenInDir(d, "conc.db") {
                Ok(db) => {
                    _ = db.SetBusyTimeout(10000)
                    var k i64 = 0
                    for k < 10 {
                        match db.Exec("INSERT INTO events VALUES (?, ?)", []sqlite.Val{sqlite.Val.Int(t_id), sqlite.Val.Int(k)}) {
                            Ok(_) => {}
                            Err(_) => {
                                db.Close()
                                return 1
                            }
                        }
                        _ = db.Query("SELECT COUNT(*) FROM events", empty_p())
                        k++
                    }
                    db.Close()
                    return 0
                }
                Err(_) => { return 1 }
            }
            return 0
        })
        push(mut threads, th)
        tid++
    }

    var j i64 = 0
    for j < len(threads) {
        rc := sp.join(threads[j])
        if rc != 0 {
            io.println("worker thread failed")
            return 1
        }
        j++
    }

    match sqlite.OpenInDirReadOnly(d, "conc.db") {
        Ok(ro) => {
            match ro.Query("SELECT COUNT(*) AS c FROM events", empty_p()) {
                Ok(rows) => {
                    if len(rows) != 1 {
                        ro.Close()
                        io.println("bad row count")
                        return 1
                    }
                    r0 := rows[0]
                    match r0.Int("c") {
                        Some(n) => {
                            if n != 40 {
                                ro.Close()
                                io.println("expected 40 rows")
                                return 1
                            }
                        }
                        None => {
                            ro.Close()
                            return 1
                        }
                    }
                }
                Err(e) => {
                    ro.Close()
                    io.println("count query failed: " + e.Msg)
                    return 1
                }
            }
            // Close on-disk DB while stmt still held -> refcounted mount + db release must not UAF or leak.
            match ro.Prepare("SELECT COUNT(*) FROM events") {
                Ok(st) => {
                    ro.Close()
                    match st.Step() {
                        Ok(opt) => {
                            match opt {
                                Some(_) => {}
                                None => {
                                    st.Close()
                                    io.println("expected row from held on-disk stmt")
                                    return 1
                                }
                            }
                        }
                        Err(e) => {
                            st.Close()
                            io.println("held on-disk stmt step failed: " + e.Msg)
                            return 1
                        }
                    }
                    st.Close()
                }
                Err(e) => {
                    ro.Close()
                    io.println("prep failed: " + e.Msg)
                    return 1
                }
            }
        }
        Err(e) => {
            io.println("ro open failed: " + e.Msg)
            return 1
        }
    }
    io.println("CONC_OK")
    return 0
}
`, filepath.ToSlash(dataDir))

	if err := os.WriteFile(testFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, flag := range []string{"--asan", "--tsan"} {
		t.Run(flag, func(t *testing.T) {
			outBin := filepath.Join(tmp, "dir_conc_"+strings.TrimPrefix(flag, "--"))
			if out, err := exec.Command(bin, "build", flag, "-o", outBin, testFile).CombinedOutput(); err != nil {
				t.Fatalf("aionc build %s failed: %v\n%s", flag, err, string(out))
			}
			runCmd := exec.Command(outBin)
			runCmd.Env = append(os.Environ(), "AION_CHECK_LEAKS=1", "ASAN_OPTIONS=detect_leaks=0:halt_on_error=1")
			out, err := runCmd.CombinedOutput()
			if err != nil {
				t.Fatalf("run %s failed: %v\n%s", flag, err, string(out))
			}
			if !strings.Contains(string(out), "CONC_OK") {
				t.Fatalf("expected CONC_OK under %s, got:\n%s", flag, string(out))
			}
		})
	}
}
