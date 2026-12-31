//go:build !windows

package main

import (
	"bufio"
	"fmt"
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

func cruntimeSqliteForTest() string { return cruntime.Sqlite }

func TestSqliteWALPersistenceCheckpointZeroShmAndRoundtrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX Dir-confined SQLite VFS test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	prog := filepath.Join(tmp, "wal_main.ao")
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

    // 1. Invalid and 64-bit-overflowing options must fail cleanly (no 32-bit truncation).
    match sqlite.OpenInDirWithOptions(d, "bad.db", sqlite.OpenOptions{JournalMode: 99, SyncMode: 0}) {
        Ok(db) => {
            db.Close()
            io.println("expected invalid journal mode failure")
            return 1
        }
        Err(_) => {}
    }
    match sqlite.OpenInDirWithOptions(d, "bad.db", sqlite.OpenOptions{JournalMode: 1, SyncMode: 99}) {
        Ok(db) => {
            db.Close()
            io.println("expected invalid sync mode failure")
            return 1
        }
        Err(_) => {}
    }
    match sqlite.OpenInDirWithOptions(d, "bad.db", sqlite.OpenOptions{JournalMode: 4294967297, SyncMode: 0}) {
        Ok(db) => {
            db.Close()
            io.println("expected 64-bit truncated journal mode failure")
            return 1
        }
        Err(_) => {}
    }
    match sqlite.OpenInDirWithOptions(d, "bad.db", sqlite.OpenOptions{JournalMode: 1, SyncMode: 4294967297}) {
        Ok(db) => {
            db.Close()
            io.println("expected 64-bit truncated sync mode failure")
            return 1
        }
        Err(_) => {}
    }

    // 2. Open with Exclusive WAL + SYNC_FULL, verify effective PRAGMAs and batched writes.
    match sqlite.OpenInDirWithOptions(d, "wal_full.db", sqlite.OpenOptions{
        JournalMode: sqlite.JOURNAL_WAL,
        SyncMode: sqlite.SYNC_FULL,
    }) {
        Ok(db) => {
            match db.PragmaSummary() {
                Ok(ps) => {
                    io.println("FULL_PRAGMAS:" + ps)
                }
                Err(e) => {
                    db.Close()
                    io.println("pragma_full:" + e.Msg)
                    return 1
                }
            }
            match db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY, v INTEGER)", empty_vals()) {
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
            var i i64 = 1
            for i <= 200 {
                match db.Exec("INSERT INTO items VALUES (?, ?)", []sqlite.Val{sqlite.Val.Int(i), sqlite.Val.Int(i * 10)}) {
                    Ok(_) => {}
                    Err(e) => {
                        db.Close()
                        io.println("ins:" + e.Msg)
                        return 1
                    }
                }
                i++
            }
            match db.Commit() {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("commit:" + e.Msg)
                    return 1
                }
            }

            // 3. Serialize -> OpenBytes round-trip from live WAL DB (patches bytes 18/19 to 1).
            match db.Serialize() {
                Ok(snap) => {
                    match sqlite.OpenBytes(snap) {
                        Ok(mem) => {
                            match mem.QueryOne("SELECT COUNT(*) AS c, SUM(v) AS s FROM items", empty_vals()) {
                                Ok(opt) => {
                                    match opt {
                                        Some(r) => {
                                            match r.Int("c") {
                                                Some(c) => {
                                                    if c != 200 {
                                                        mem.Close()
                                                        db.Close()
                                                        io.println("snap_count:" + strconv.Itoa(c))
                                                        return 1
                                                    }
                                                }
                                                None => {
                                                    mem.Close()
                                                    db.Close()
                                                    return 1
                                                }
                                            }
                                        }
                                        None => {
                                            mem.Close()
                                            db.Close()
                                            return 1
                                        }
                                    }
                                }
                                Err(e) => {
                                    mem.Close()
                                    db.Close()
                                    io.println("snap_q:" + e.Msg)
                                    return 1
                                }
                            }
                            mem.Close()
                        }
                        Err(e) => {
                            db.Close()
                            io.println("open_bytes_from_wal:" + e.Msg)
                            return 1
                        }
                    }
                }
                Err(e) => {
                    db.Close()
                    io.println("serialize_wal:" + e.Msg)
                    return 1
                }
            }

            // 4. Invalid checkpoint mode rejected with non-empty message; CHECKPOINT_TRUNCATE succeeds.
            match db.Checkpoint(99) {
                Ok(_) => {
                    db.Close()
                    io.println("expected invalid ckpt mode")
                    return 1
                }
                Err(e) => {
                    if len(e.Msg) == 0 {
                        db.Close()
                        io.println("expected non-empty error message for invalid ckpt mode")
                        return 1
                    }
                    io.println("BAD_CKPT_ERR:" + e.Msg)
                }
            }
            match db.Checkpoint(sqlite.CHECKPOINT_TRUNCATE) {
                Ok(ci) => {
                    io.println("CKPT_TRUNC:" + strconv.Itoa(ci.LogFrames) + "," + strconv.Itoa(ci.CheckpointedFrames))
                }
                Err(e) => {
                    db.Close()
                    io.println("ckpt:" + e.Msg)
                    return 1
                }
            }

            // 5. Write one more row so -wal is non-empty when we test SaveToDir refusal.
            match db.Exec("INSERT INTO items VALUES (?, ?)", []sqlite.Val{sqlite.Val.Int(201), sqlite.Val.Int(2010)}) {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("ins201:" + e.Msg)
                    return 1
                }
            }
            match sqlite.OpenMemory() {
                Ok(mem) => {
                    _ = mem.Exec("CREATE TABLE x (a INTEGER)", empty_vals())
                    match mem.SaveToDir(d, "wal_full.db") {
                        Ok(_) => {
                            mem.Close()
                            db.Close()
                            io.println("expected SaveToDir to refuse live/wal target")
                            return 1
                        }
                        Err(_) => {}
                    }
                    mem.Close()
                }
                Err(_) => {}
            }
            db.Close()
        }
        Err(e) => {
            io.println("open_wal_full:" + e.Msg)
            return 1
        }
    }

    // 6. Open with Exclusive WAL + SYNC_NORMAL, verify synchronous=1.
    match sqlite.OpenInDirWithOptions(d, "wal_norm.db", sqlite.OpenOptions{
        JournalMode: sqlite.JOURNAL_WAL,
        SyncMode: sqlite.SYNC_NORMAL,
    }) {
        Ok(db) => {
            match db.PragmaSummary() {
                Ok(ps) => {
                    io.println("NORM_PRAGMAS:" + ps)
                }
                Err(e) => {
                    db.Close()
                    io.println("pragma_norm:" + e.Msg)
                    return 1
                }
            }
            match db.Exec("CREATE TABLE k (id INTEGER PRIMARY KEY)", empty_vals()) {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("norm_ddl:" + e.Msg)
                    return 1
                }
            }
            match db.Exec("INSERT INTO k VALUES (?)", []sqlite.Val{sqlite.Val.Int(7)}) {
                Ok(_) => {}
                Err(e) => {
                    db.Close()
                    io.println("norm_ins:" + e.Msg)
                    return 1
                }
            }
            db.Close()
        }
        Err(e) => {
            io.println("open_wal_norm:" + e.Msg)
            return 1
        }
    }

    // 7. Default OpenInDir and OpenInDirReadOnly MUST still refuse WAL database.
    match sqlite.OpenInDir(d, "wal_full.db") {
        Ok(db) => {
            db.Close()
            io.println("expected default OpenInDir to refuse WAL")
            return 1
        }
        Err(_) => {}
    }
    match sqlite.OpenInDirReadOnly(d, "wal_full.db") {
        Ok(db) => {
            db.Close()
            io.println("expected OpenInDirReadOnly to refuse WAL")
            return 1
        }
        Err(_) => {}
    }

    // 8. Convert WAL -> DELETE via OpenInDirWithOptions(JOURNAL_DELETE, SYNC_FULL), then verify default OpenInDir + ReadOnly succeed.
    match sqlite.OpenInDirWithOptions(d, "wal_full.db", sqlite.OpenOptions{
        JournalMode: sqlite.JOURNAL_DELETE,
        SyncMode: sqlite.SYNC_FULL,
    }) {
        Ok(db) => {
            match db.PragmaSummary() {
                Ok(ps) => {
                    io.println("CONV_PRAGMAS:" + ps)
                }
                Err(e) => {
                    db.Close()
                    io.println("pragma_conv:" + e.Msg)
                    return 1
                }
            }
            db.Close()
        }
        Err(e) => {
            io.println("conv_delete:" + e.Msg)
            return 1
        }
    }
    match sqlite.OpenInDir(d, "wal_full.db") {
        Ok(db) => {
            match db.QueryOne("SELECT COUNT(*) AS c FROM items", empty_vals()) {
                Ok(opt) => {
                    match opt {
                        Some(r) => {
                            match r.Int("c") {
                                Some(c) => {
                                    if c != 201 {
                                        db.Close()
                                        io.println("after_conv_count:" + strconv.Itoa(c))
                                        return 1
                                    }
                                }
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
                Err(e) => {
                    db.Close()
                    io.println("after_conv_q:" + e.Msg)
                    return 1
                }
            }
            db.Close()
        }
        Err(e) => {
            io.println("reopen_default_after_conv:" + e.Msg)
            return 1
        }
    }
    match sqlite.OpenInDirReadOnly(d, "wal_full.db") {
        Ok(ro) => {
            ro.Close()
        }
        Err(e) => {
            io.println("ro_after_conv:" + e.Msg)
            return 1
        }
    }

    io.println("WAL_ROUNDTRIP_OK")
    return 0
}
`
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	outBin := filepath.Join(tmp, "wal_main")
	if out, err := exec.Command(bin, "build", "-o", outBin, prog).CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, string(out))
	}
	out, err := exec.Command(outBin).CombinedOutput()
	if err != nil {
		t.Fatalf("run failed: %v\n%s", err, string(out))
	}
	s := string(out)
	for _, want := range []string{
		"FULL_PRAGMAS:journal_mode=wal locking_mode=exclusive synchronous=2 wal_autocheckpoint=1000",
		"NORM_PRAGMAS:journal_mode=wal locking_mode=exclusive synchronous=1 wal_autocheckpoint=1000",
		"CONV_PRAGMAS:journal_mode=delete locking_mode=normal synchronous=2",
		"BAD_CKPT_ERR:invalid SQLite checkpoint mode",
		"CKPT_TRUNC:0,0",
		"WAL_ROUNDTRIP_OK",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in output:\n%s", want, s)
		}
	}
	// Assert zero -shm files created anywhere in dataDir.
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "-shm") {
			t.Fatalf("unexpected -shm file created in Exclusive WAL mode: %s", e.Name())
		}
	}

	// Verify SaveToDir refuses when a leftover -wal companion exists OR when targeting
	// a SQLite companion filename (*-wal, *-journal, *-shm) directly, AND verify that a
	// non-WAL database beside a stale non-empty -wal file is refused on open.
	leftoverDB := filepath.Join(dataDir, "leftover.db")
	leftoverWal := filepath.Join(dataDir, "leftover.db-wal")
	if err := os.WriteFile(leftoverDB, []byte("placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leftoverWal, []byte("walbytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Copy the converted DELETE-mode wal_full.db and plant a stale non-empty -wal beside it.
	cleanBytes, err := os.ReadFile(filepath.Join(dataDir, "wal_full.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "stale_nonwal.db"), cleanBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "stale_nonwal.db-wal"), []byte("stale-wal-frames"), 0o600); err != nil {
		t.Fatal(err)
	}
	saveProg := filepath.Join(tmp, "save_guard.ao")
	saveSrc := `package main

import "std/sqlite"

func empty_vals() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func main(os OS) i64 {
    d := os.dir("` + filepath.ToSlash(dataDir) + `")
    io := os.io()
    // Stale non-empty -wal beside a non-WAL DB must be refused by both OpenInDir and OpenInDirWithOptions(WAL).
    match sqlite.OpenInDir(d, "stale_nonwal.db") {
        Ok(db) => {
            db.Close()
            io.println("STALE_WAL_OPEN_IN_DIR_ALLOWED")
            return 1
        }
        Err(_) => {}
    }
    match sqlite.OpenInDirWithOptions(d, "stale_nonwal.db", sqlite.OpenOptions{JournalMode: sqlite.JOURNAL_WAL, SyncMode: sqlite.SYNC_FULL}) {
        Ok(db) => {
            db.Close()
            io.println("STALE_WAL_OPEN_OPTS_ALLOWED")
            return 1
        }
        Err(_) => {}
    }
    match sqlite.OpenMemory() {
        Ok(m) => {
            _ = m.Exec("CREATE TABLE t (x INTEGER)", empty_vals())
            for _, target := range []str{
                "leftover.db",
                "leftover.db/",
                "any.db-wal",
                "any.db-wal/",
                "any.db-WAL",
                "any.db-WAL/",
                "any.db-journal",
                "any.db-Journal/",
                "any.db-shm",
                "any.db-SHM/",
            } {
                match m.SaveToDir(d, target) {
                    Ok(_) => {
                        m.Close()
                        io.println("SHOULD_HAVE_REFUSED:" + target)
                        return 1
                    }
                    Err(_) => {}
                }
            }
            m.Close()
            io.println("SAVE_REFUSED_WAL_OK")
            return 0
        }
        Err(_) => {
            return 1
        }
    }
    return 1
}
`
	if err := os.WriteFile(saveProg, []byte(saveSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	saveBin := filepath.Join(tmp, "save_guard")
	if out, err := exec.Command(bin, "build", "-o", saveBin, saveProg).CombinedOutput(); err != nil {
		t.Fatalf("build save_guard: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(saveBin).CombinedOutput(); err != nil || !strings.Contains(string(out), "SAVE_REFUSED_WAL_OK") {
		t.Fatalf("save_guard failed: %v\n%s", err, string(out))
	}
}

func TestSqliteWALExclusiveLockContentionAndStockCli(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX Dir-confined SQLite VFS test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Holder binary: opens WAL DB, checks same-process second opener fails with ERR_BUSY,
	// verifies -wal grows and CHECKPOINT_TRUNCATE shrinks -wal to 0 bytes while open,
	// writes a row, prints READY, waits on release.flag, closes cleanly, prints CLOSED.
	holderSrc := `package main

import "std/sqlite"
import "std/fs"

func empty_vals() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func main(os OS) i64 {
    d := os.dir("` + filepath.ToSlash(dataDir) + `")
    io := os.io()
    clk := os.clock()
    opts := sqlite.OpenOptions{JournalMode: sqlite.JOURNAL_WAL, SyncMode: sqlite.SYNC_FULL}
    match sqlite.OpenInDirWithOptions(d, "excl.db", opts) {
        Ok(db1) => {
            match db1.Exec("CREATE TABLE t (x INTEGER)", empty_vals()) {
                Ok(_) => {}
                Err(e) => {
                    db1.Close()
                    io.println("ddl:" + e.Msg)
                    return 1
                }
            }
            match db1.Exec("INSERT INTO t VALUES (?)", []sqlite.Val{sqlite.Val.Int(42)}) {
                Ok(_) => {}
                Err(e) => {
                    db1.Close()
                    io.println("ins:" + e.Msg)
                    return 1
                }
            }
            // Same-process second opener must fail with ERR_BUSY.
            match sqlite.OpenInDirWithOptions(d, "excl.db", opts) {
                Ok(db2) => {
                    db2.Close()
                    db1.Close()
                    io.println("same_proc_should_fail")
                    return 1
                }
                Err(e) => {
                    if !sqlite.IsBusy(e) {
                        db1.Close()
                        io.println("same_proc_not_busy:" + e.Msg)
                        return 1
                    }
                }
            }
            // Verify excl.db-wal is non-empty BEFORE CHECKPOINT_TRUNCATE, then shrinks to 0 bytes AFTER.
            wal_before := d.file_size("excl.db-wal")
            if wal_before <= 0 {
                db1.Close()
                io.println("expected non-empty excl.db-wal before checkpoint")
                return 1
            }
            match db1.Checkpoint(sqlite.CHECKPOINT_TRUNCATE) {
                Ok(_) => {}
                Err(e) => {
                    db1.Close()
                    io.println("ckpt:" + e.Msg)
                    return 1
                }
            }
            wal_after := d.file_size("excl.db-wal")
            if wal_after != 0 {
                db1.Close()
                io.println("expected excl.db-wal to shrink to 0 bytes after CHECKPOINT_TRUNCATE")
                return 1
            }
            io.println("READY")
            var waited i64 = 0
            for waited < 600 {
                if fs.Exists(d, "release.flag") {
                    break
                }
                clk.sleep_ms(50)
                waited++
            }
            db1.Close()
            io.println("CLOSED")
            return 0
        }
        Err(e) => {
            io.println("open1:" + e.Msg)
            return 1
        }
    }
    return 1
}
`
	holderFile := filepath.Join(tmp, "holder.ao")
	if err := os.WriteFile(holderFile, []byte(holderSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	holderBin := filepath.Join(tmp, "holder")
	if out, err := exec.Command(bin, "build", "-o", holderBin, holderFile).CombinedOutput(); err != nil {
		t.Fatalf("build holder: %v\n%s", err, string(out))
	}

	contenderSrc := `package main

import "std/sqlite"

func main(os OS) i64 {
    d := os.dir("` + filepath.ToSlash(dataDir) + `")
    io := os.io()
    opts := sqlite.OpenOptions{JournalMode: sqlite.JOURNAL_WAL, SyncMode: sqlite.SYNC_FULL}
    match sqlite.OpenInDirWithOptions(d, "excl.db", opts) {
        Ok(db) => {
            db.Close()
            io.println("CONTENDER_UNEXPECTED_OK")
            return 1
        }
        Err(e) => {
            if sqlite.IsBusy(e) {
                io.println("CONTENDER_BUSY_OK")
                return 0
            }
            io.println("CONTENDER_OTHER_ERR:" + e.Msg)
            return 1
        }
    }
    return 1
}
`
	contenderFile := filepath.Join(tmp, "contender.ao")
	if err := os.WriteFile(contenderFile, []byte(contenderSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	contenderBin := filepath.Join(tmp, "contender")
	if out, err := exec.Command(bin, "build", "-o", contenderBin, contenderFile).CombinedOutput(); err != nil {
		t.Fatalf("build contender: %v\n%s", err, string(out))
	}

	cmd := exec.Command(holderBin)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.WriteFile(filepath.Join(dataDir, "release.flag"), []byte("1"), 0o600)
		_ = cmd.Wait()
	}()

	scanner := bufio.NewScanner(stdout)
	ready := false
	for scanner.Scan() {
		line := scanner.Text()
		if line == "READY" {
			ready = true
			break
		}
		t.Fatalf("unexpected holder line before READY: %s", line)
	}
	if !ready {
		t.Fatalf("holder never printed READY")
	}

	// Assert zero -shm while live WAL connection is open, and -wal exists at exactly 0 bytes.
	if _, err := os.Lstat(filepath.Join(dataDir, "excl.db-shm")); !os.IsNotExist(err) {
		t.Fatalf("unexpected excl.db-shm exists while holder is open")
	}
	wst, err := os.Stat(filepath.Join(dataDir, "excl.db-wal"))
	if err != nil {
		t.Fatalf("expected excl.db-wal to exist while open after CHECKPOINT_TRUNCATE: %v", err)
	}
	if wst.Size() != 0 {
		t.Fatalf("expected excl.db-wal to be truncated to 0 bytes, got %d", wst.Size())
	}

	// Cross-process second Aion opener must get ERR_BUSY.
	out, err := exec.Command(contenderBin).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "CONTENDER_BUSY_OK") {
		t.Fatalf("cross-process contender failed: %v\n%s", err, string(out))
	}

	// Stock sqlite3 CLI (if installed) must be locked out while open, then succeed after close.
	sqliteCLI, cliErr := exec.LookPath("sqlite3")
	if cliErr == nil {
		cliOut, err := exec.Command(sqliteCLI, "-cmd", ".timeout 100", filepath.Join(dataDir, "excl.db"), "SELECT x FROM t;").CombinedOutput()
		if err == nil {
			t.Fatalf("expected stock sqlite3 CLI to be blocked by EXCLUSIVE lock, got:\n%s", string(cliOut))
		}
	}

	// Signal holder to close and wait.
	if err := os.WriteFile(filepath.Join(dataDir, "release.flag"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	closed := false
	for scanner.Scan() {
		if scanner.Text() == "CLOSED" {
			closed = true
			break
		}
	}
	if err := cmd.Wait(); err != nil || !closed {
		t.Fatalf("holder did not exit cleanly: err=%v closed=%v", err, closed)
	}

	if cliErr == nil {
		cliOut, err := exec.Command(sqliteCLI, filepath.Join(dataDir, "excl.db"), "SELECT x FROM t;").CombinedOutput()
		if err != nil || strings.TrimSpace(string(cliOut)) != "42" {
			t.Fatalf("expected stock sqlite3 CLI to read 42 after Close, err=%v out=%q", err, string(cliOut))
		}
	}
}

func TestSqliteWALSymlinkHardlinkFifoAndDirRoDenial(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX Dir-confined SQLite VFS test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Pre-planted symlink, hardlink, and FIFO at <rel>-wal.
	decoy := filepath.Join(tmp, "decoy.txt")
	if err := os.WriteFile(decoy, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(decoy, filepath.Join(dataDir, "sym.db-wal")); err != nil {
		t.Fatal(err)
	}
	hlOrig := filepath.Join(dataDir, "hl_orig")
	if err := os.WriteFile(hlOrig, []byte("hl"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(hlOrig, filepath.Join(dataDir, "hl.db-wal")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dataDir, "fifo.db-wal"), 0o600); err != nil {
		t.Fatal(err)
	}

	trapSrc := `package main

import "std/sqlite"

func main(os OS) i64 {
    d := os.dir("` + filepath.ToSlash(dataDir) + `")
    io := os.io()
    opts := sqlite.OpenOptions{JournalMode: sqlite.JOURNAL_WAL, SyncMode: sqlite.SYNC_FULL}
    for _, name := range []str{"sym.db", "hl.db", "fifo.db"} {
        match sqlite.OpenInDirWithOptions(d, name, opts) {
            Ok(db) => {
                db.Close()
                io.println("TRAP_ACCEPTED:" + name)
                return 1
            }
            Err(_) => {}
        }
    }
    io.println("TRAPS_REJECTED_OK")
    return 0
}
`
	trapFile := filepath.Join(tmp, "traps.ao")
	if err := os.WriteFile(trapFile, []byte(trapSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	trapBin := filepath.Join(tmp, "traps")
	if out, err := exec.Command(bin, "build", "-o", trapBin, trapFile).CombinedOutput(); err != nil {
		t.Fatalf("build traps: %v\n%s", err, string(out))
	}
	out, err := exec.Command(trapBin).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "TRAPS_REJECTED_OK") {
		t.Fatalf("traps test failed: %v\n%s", err, string(out))
	}

	// 2. Static `io,dir-ro` sandbox policy MUST reject OpenInDirWithOptions with E108_SANDBOX_CAP_DENIED.
	pRO := defaultSandboxPolicy()
	if err := pRO.ApplyAllowCaps("io,dir-ro"); err != nil {
		t.Fatal(err)
	}
	pRO.DirRoot = dataDir
	resDeny := runSandboxSnippet(t, `package main
import "std/sqlite"
func main(os OS) i64 {
    d := os.dir(".")
    opts := sqlite.OpenOptions{JournalMode: sqlite.JOURNAL_WAL, SyncMode: sqlite.SYNC_FULL}
    match sqlite.OpenInDirWithOptions(d, "ro.db", opts) {
        Ok(db) => {
            db.Close()
            return 0
        }
        Err(_) => {
            return 2
        }
    }
    return 0
}`, pRO)
	if resDeny.OK || (resDeny.Diagnostic == nil && !strings.Contains(resDeny.Stderr+resDeny.Stdout, "E108_SANDBOX_CAP_DENIED")) ||
		(resDeny.Diagnostic != nil && !strings.Contains(resDeny.Diagnostic.Error(), "E108_SANDBOX_CAP_DENIED")) {
		t.Fatalf("expected static E108_SANDBOX_CAP_DENIED for OpenInDirWithOptions under dir-ro, got %+v", resDeny)
	}

	// 3. Runtime d->readonly guard MUST also refuse aion_sqlite_open_dir_opts with -2 (ERR_PERMISSION)
	// even if invoked directly in C bypassing the static checker.
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler for runtime d->readonly check")
	}
	cHarness := filepath.Join(tmp, "ro_runtime.c")
	cSrc := `#define _GNU_SOURCE
#include <stdio.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <pthread.h>
#include <fcntl.h>
#include <unistd.h>
#include <sys/stat.h>

#define AION_GLOBAL static
#define AION_INIT(...) = __VA_ARGS__
static int64_t aion_live_allocs = 0;
static void aion_mem_track_add(int64_t n) { (void)n; }
static void aion_mem_track_sub(int64_t n) { (void)n; }
typedef struct { const char* data; int64_t len; } AionStr;
static inline AionStr aion_str_lit(const char* s) { AionStr r = {s, (int64_t)strlen(s)}; return r; }
static inline AionStr aion_str_alloc(int64_t n) { char* p = (char*)calloc(1, (size_t)n + 1); AionStr r = {p, n}; return r; }
typedef struct { int64_t rc; uint8_t* data; int64_t len; int64_t cap; } AionSliceU8Body;
typedef AionSliceU8Body* AionSliceU8;
static inline AionSliceU8 AionSliceU8_new(int64_t n) {
    AionSliceU8 s = (AionSliceU8)calloc(1, sizeof(AionSliceU8Body));
    s->data = (uint8_t*)calloc(1, (size_t)(n > 0 ? n : 1));
    s->len = n; s->cap = n;
    return s;
}
typedef struct AionCapDirBody {
    int64_t rc;
    AionStr root;
    int32_t readonly;
    int32_t dir_id;
    int root_fd;
    struct AionCapDirBody* anchor;
    AionStr sub_rel;
} AionCapDirBody;
typedef AionCapDirBody* AionCapDir;
static int aion_cap_dir_fd(AionCapDir d) { return d ? d->root_fd : -1; }
` + cruntimeSqliteForTest() + `
int main(void) {
    int rfd = open("` + filepath.ToSlash(dataDir) + `", O_RDONLY | O_DIRECTORY);
    if (rfd < 0) return 2;
    AionCapDirBody cap = {0};
    cap.root = aion_str_lit("` + filepath.ToSlash(dataDir) + `");
    cap.readonly = 1;
    cap.dir_id = 1;
    cap.root_fd = rfd;
    int64_t rc = aion_sqlite_open_dir_opts(&cap, aion_str_lit("rt_ro.db"), 1, 0);
    close(rfd);
    if (rc != -2) {
        fprintf(stderr, "expected -2 (ERR_PERMISSION), got %lld (%s)\n", (long long)rc, aion_sqlite_tls_err);
        return 1;
    }
    printf("RUNTIME_RO_DENIED_OK\n");
    return 0;
}
`
	if err := os.WriteFile(cHarness, []byte(cSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	roBin := filepath.Join(tmp, "ro_runtime")
	if out, err := exec.Command(cc, "-O1", cHarness, "-lsqlite3", "-lpthread", "-o", roBin).CombinedOutput(); err != nil {
		t.Fatalf("compile ro_runtime: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(roBin).CombinedOutput(); err != nil || !strings.Contains(string(out), "RUNTIME_RO_DENIED_OK") {
		t.Fatalf("ro_runtime failed: %v\n%s", err, string(out))
	}
}

// TestSqliteWALKill9Recovery verifies process-crash (SIGKILL) recovery for both
// WAL+SYNC_FULL and WAL+SYNC_NORMAL: committed WAL frames survive sudden process
// termination and pass `PRAGMA integrity_check` == "ok" with zero `-shm` file.
// Note: SIGKILL tests OS-level process crash durability, not hardware power-loss.
func TestSqliteWALKill9Recovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SIGKILL test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()

	for _, syncCase := range []struct {
		name          string
		syncExpr      string
		reopenJMode   string
		expectDefault bool
	}{
		{"wal_full", "sqlite.SYNC_FULL", "sqlite.JOURNAL_WAL", false},
		{"wal_normal", "sqlite.SYNC_NORMAL", "sqlite.JOURNAL_WAL", false},
		{"wal_crash_to_delete", "sqlite.SYNC_FULL", "sqlite.JOURNAL_DELETE", true},
	} {
		t.Run(syncCase.name, func(t *testing.T) {
			dataDir := filepath.Join(tmp, syncCase.name)
			if err := os.MkdirAll(dataDir, 0o755); err != nil {
				t.Fatal(err)
			}
			writerSrc := fmt.Sprintf(`package main

import "std/sqlite"
import "std/strconv"

func empty_vals() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func main(os OS) i64 {
    d := os.dir("%s")
    io := os.io()
    opts := sqlite.OpenOptions{JournalMode: sqlite.JOURNAL_WAL, SyncMode: %s}
    match sqlite.OpenInDirWithOptions(d, "crash.db", opts) {
        Ok(db) => {
            _ = db.Exec("CREATE TABLE log (id INTEGER PRIMARY KEY, payload TEXT)", empty_vals())
            var i i64 = 1
            for i <= 5000 {
                match db.Exec("INSERT INTO log VALUES (?, ?)", []sqlite.Val{sqlite.Val.Int(i), sqlite.Val.Text("row-" + strconv.Itoa(i))}) {
                    Ok(_) => {}
                    Err(_) => {
                        return 1
                    }
                }
                if i == 50 {
                    io.println("COMMITTED_50")
                }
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
    return 1
}
`, filepath.ToSlash(dataDir), syncCase.syncExpr)
			writerFile := filepath.Join(tmp, syncCase.name+"_writer.ao")
			if err := os.WriteFile(writerFile, []byte(writerSrc), 0o644); err != nil {
				t.Fatal(err)
			}
			writerBin := filepath.Join(tmp, syncCase.name+"_writer")
			if out, err := exec.Command(bin, "build", "-o", writerBin, writerFile).CombinedOutput(); err != nil {
				t.Fatalf("build writer: %v\n%s", err, string(out))
			}

			cmd := exec.Command(writerBin)
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			sc := bufio.NewScanner(stdout)
			got50 := false
			for sc.Scan() {
				if sc.Text() == "COMMITTED_50" {
					got50 = true
					break
				}
			}
			if !got50 {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("writer never reached COMMITTED_50")
			}
			time.Sleep(10 * time.Millisecond)
			_ = syscall.Kill(cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()

			if _, err := os.Lstat(filepath.Join(dataDir, "crash.db-shm")); !os.IsNotExist(err) {
				t.Fatalf("unexpected crash.db-shm after SIGKILL")
			}

			// Verify crash.db-wal actually exists and is non-empty after SIGKILL before recovery.
			wst, werr := os.Stat(filepath.Join(dataDir, "crash.db-wal"))
			if werr != nil || wst.Size() <= 0 {
				t.Fatalf("expected non-empty crash.db-wal after SIGKILL, err=%v st=%+v", werr, wst)
			}

			verifySrc := fmt.Sprintf(`package main

import "std/sqlite"
import "std/strconv"

func empty_vals() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func main(os OS) i64 {
    d := os.dir("%s")
    io := os.io()
    opts := sqlite.OpenOptions{JournalMode: %s, SyncMode: sqlite.SYNC_FULL}
    match sqlite.OpenInDirWithOptions(d, "crash.db", opts) {
        Ok(db) => {
            match db.QueryOne("PRAGMA integrity_check", empty_vals()) {
                Ok(opt) => {
                    match opt {
                        Some(r) => {
                            match r.At(0) {
                                Some(v) => {
                                    match v.AsText() {
                                        Some(s) => {
                                            if s != "ok" {
                                                db.Close()
                                                io.println("INTEGRITY_BAD:" + s)
                                                return 1
                                            }
                                        }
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
                        None => {
                            db.Close()
                            return 1
                        }
                    }
                }
                Err(e) => {
                    db.Close()
                    io.println("ic_err:" + e.Msg)
                    return 1
                }
            }
            match db.QueryOne("SELECT COUNT(*) AS c FROM log", empty_vals()) {
                Ok(opt) => {
                    match opt {
                        Some(r) => {
                            match r.Int("c") {
                                Some(c) => {
                                    io.println("RECOVERED_ROWS:" + strconv.Itoa(c))
                                    db.Close()
                                    if c < 50 {
                                        return 1
                                    }
                                    return 0
                                }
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
                Err(e) => {
                    db.Close()
                    io.println("cnt_err:" + e.Msg)
                    return 1
                }
            }
        }
        Err(e) => {
            io.println("reopen_err:" + e.Msg)
            return 1
        }
    }
    return 1
}
`, filepath.ToSlash(dataDir), syncCase.reopenJMode)
			verifyFile := filepath.Join(tmp, syncCase.name+"_verify.ao")
			if err := os.WriteFile(verifyFile, []byte(verifySrc), 0o644); err != nil {
				t.Fatal(err)
			}
			verifyBin := filepath.Join(tmp, syncCase.name+"_verify")
			if out, err := exec.Command(bin, "build", "-o", verifyBin, verifyFile).CombinedOutput(); err != nil {
				t.Fatalf("build verify: %v\n%s", err, string(out))
			}
			vOut, err := exec.Command(verifyBin).CombinedOutput()
			if err != nil {
				t.Fatalf("verify failed: %v\n%s", err, string(vOut))
			}
			s := strings.TrimSpace(string(vOut))
			if !strings.HasPrefix(s, "RECOVERED_ROWS:") {
				t.Fatalf("unexpected verify output: %q", s)
			}
			n, _ := strconv.Atoi(strings.TrimPrefix(s, "RECOVERED_ROWS:"))
			if n < 50 {
				t.Fatalf("recovered only %d rows (< 50)", n)
			}
			if syncCase.expectDefault {
				// Confirm default OpenInDir now opens the converted DB cleanly without WAL refusal.
				defFile := filepath.Join(tmp, syncCase.name+"_def.ao")
				defSrc := fmt.Sprintf(`package main
import "std/sqlite"
func main(os OS) i64 {
    d := os.dir("%s")
    match sqlite.OpenInDir(d, "crash.db") {
        Ok(db) => {
            db.Close()
            return 0
        }
        Err(_) => {
            return 1
        }
    }
    return 1
}
`, filepath.ToSlash(dataDir))
				if err := os.WriteFile(defFile, []byte(defSrc), 0o644); err != nil {
					t.Fatal(err)
				}
				defBin := filepath.Join(tmp, syncCase.name+"_def")
				if out, err := exec.Command(bin, "build", "-o", defBin, defFile).CombinedOutput(); err != nil {
					t.Fatalf("build def: %v\n%s", err, string(out))
				}
				if out, err := exec.Command(defBin).CombinedOutput(); err != nil {
					t.Fatalf("default OpenInDir after crash->DELETE failed: %v\n%s", err, string(out))
				}
			}
			t.Logf("%s: SIGKILL recovered %d committed rows cleanly (integrity_check=ok)", syncCase.name, n)
		})
	}
}

func TestSqliteWALConcurrentASanAndTSan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sanitizer test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	testFile := filepath.Join(tmp, "wal_conc.ao")
	src := fmt.Sprintf(`package main

import "std/sqlite"

func empty_vals() []sqlite.Val {
    var p []sqlite.Val = make([]sqlite.Val, 0)
    return p
}

func main(os OS) i64 {
    d := os.dir("%s")
    io := os.io()
    sp := os.spawn()
    opts := sqlite.OpenOptions{JournalMode: sqlite.JOURNAL_WAL, SyncMode: sqlite.SYNC_NORMAL}
    match sqlite.OpenInDirWithOptions(d, "conc_wal.db", opts) {
        Ok(db) => {
            _ = db.Exec("CREATE TABLE events (id INTEGER PRIMARY KEY AUTOINCREMENT, worker INTEGER, seq INTEGER)", empty_vals())
            var db_mu Mutex[sqlite.DB] = make(Mutex[sqlite.DB], db)
            var threads []i64 = make([]i64, 0)
            var w i64 = 0
            for w < 4 {
                wid := w
                th := sp.run(func() i64 {
                    var s i64 = 0
                    for s < 15 {
                        with mut conn := db_mu {
                            _ = conn.Exec("INSERT INTO events (worker, seq) VALUES (?, ?)", []sqlite.Val{sqlite.Val.Int(wid), sqlite.Val.Int(s)})
                            if s == 7 {
                                _ = conn.Checkpoint(sqlite.CHECKPOINT_PASSIVE)
                            }
                        }
                        s++
                    }
                    return 0
                })
                push(mut threads, th)
                w++
            }
            var j i64 = 0
            for j < len(threads) {
                if sp.join(threads[j]) != 0 {
                    io.println("worker failed")
                    return 1
                }
                j++
            }
            with mut conn := db_mu {
                match conn.Checkpoint(sqlite.CHECKPOINT_TRUNCATE) {
                    Ok(_) => {}
                    Err(e) => {
                        io.println("ckpt:" + e.Msg)
                        return 1
                    }
                }
                match conn.Serialize() {
                    Ok(snap) => {
                        if len(snap) < 100 {
                            io.println("short_snap")
                            return 1
                        }
                    }
                    Err(e) => {
                        io.println("ser:" + e.Msg)
                        return 1
                    }
                }
                match conn.QueryOne("SELECT COUNT(*) AS c FROM events", empty_vals()) {
                    Ok(opt) => {
                        match opt {
                            Some(r) => {
                                match r.Int("c") {
                                    Some(c) => {
                                        if c != 60 {
                                            io.println("bad_count")
                                            return 1
                                        }
                                    }
                                    None => {
                                        return 1
                                    }
                                }
                            }
                            None => {
                                return 1
                            }
                        }
                    }
                    Err(_) => {
                        return 1
                    }
                }
                conn.Close()
            }
            io.println("WAL_CONC_OK")
            return 0
        }
        Err(e) => {
            io.println("open:" + e.Msg)
            return 1
        }
    }
    return 1
}
`, filepath.ToSlash(dataDir))
	if err := os.WriteFile(testFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, flag := range []string{"--asan", "--tsan"} {
		t.Run(flag, func(t *testing.T) {
			_ = os.Remove(filepath.Join(dataDir, "conc_wal.db"))
			_ = os.Remove(filepath.Join(dataDir, "conc_wal.db-wal"))
			outBin := filepath.Join(tmp, "wal_conc_"+strings.TrimPrefix(flag, "--"))
			if out, err := exec.Command(bin, "build", flag, "-o", outBin, testFile).CombinedOutput(); err != nil {
				t.Fatalf("build %s failed: %v\n%s", flag, err, string(out))
			}
			runCmd := exec.Command(outBin)
			runCmd.Env = append(os.Environ(), "AION_CHECK_LEAKS=1", "ASAN_OPTIONS=detect_leaks=0:halt_on_error=1")
			out, err := runCmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "WAL_CONC_OK") {
				t.Fatalf("run %s failed: %v\n%s", flag, err, string(out))
			}
		})
	}
}
