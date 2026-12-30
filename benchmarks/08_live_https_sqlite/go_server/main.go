// Parity Go HTTPS + SQLite3 ledger server matching
// `case-studies/verified-ledger-service/server/main.ao` for apples-to-apples
// benchmarking (`benchmarks/08_live_https_sqlite/`).
//
// Uses the system `libsqlite3` via minimal cgo (`--sqlite-mode delete-full|wal-full|wal-normal`,
// `PRAGMA fullfsync=ON`, `psow=0` via `SQLITE_OPEN_URI`, `locking_mode=EXCLUSIVE` in WAL modes,
// `wal_autocheckpoint=1000`, `foreign_keys=ON`, `temp_store=MEMORY`),
// single Mutex-serialized connection, TLS 1.3 + HTTP/1.1 keep-alive,
// and matching JSON REST + idempotency semantics.
package main

/*
#cgo LDFLAGS: -lsqlite3
#include <sqlite3.h>
#include <stdlib.h>

static int go_sqlite_exec(sqlite3* db, const char* sql) {
    return sqlite3_exec(db, sql, NULL, NULL, NULL);
}
static int go_sqlite_bind_text(sqlite3_stmt* st, int idx, const char* s, int n) {
    return sqlite3_bind_text(st, idx, s, n, SQLITE_TRANSIENT);
}
static int go_sqlite_checkpoint_truncate(sqlite3* db, int* nLog, int* nCkpt) {
    return sqlite3_wal_checkpoint_v2(db, "main", SQLITE_CHECKPOINT_TRUNCATE, nLog, nCkpt);
}
static int go_sqlite_get_psow(sqlite3* db) {
    int psow = -1;
    if (sqlite3_file_control(db, "main", SQLITE_FCNTL_POWERSAFE_OVERWRITE, &psow) != SQLITE_OK) {
        return -1;
    }
    return psow;
}
*/
import "C"

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	maxBalance = int64(1000000000000)
	maxAmount  = int64(100000000000)
	maxFeeBps  = int64(10000)
)

type sqliteDB struct {
	mu sync.Mutex
	db *C.sqlite3
}

func openSQLite(path, mode string) (*sqliteDB, string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, "", err
	}
	u := &url.URL{Scheme: "file", Path: filepath.ToSlash(absPath), RawQuery: "psow=0"}
	cpath := C.CString(u.String())
	defer C.free(unsafe.Pointer(cpath))
	var db *C.sqlite3
	rc := C.sqlite3_open_v2(cpath, &db, C.SQLITE_OPEN_READWRITE|C.SQLITE_OPEN_CREATE|C.SQLITE_OPEN_FULLMUTEX|C.SQLITE_OPEN_URI, nil)
	if rc != C.SQLITE_OK || db == nil {
		if db != nil {
			C.sqlite3_close_v2(db)
		}
		return nil, "", fmt.Errorf("sqlite3_open_v2 failed: %d", int(rc))
	}
	C.sqlite3_busy_timeout(db, 5000)

	var pragmas string
	switch mode {
	case "delete-full":
		pragmas = "PRAGMA temp_store = MEMORY; PRAGMA foreign_keys = ON; PRAGMA fullfsync = ON; PRAGMA synchronous = FULL; PRAGMA journal_mode = DELETE;"
	case "wal-full":
		pragmas = "PRAGMA locking_mode = EXCLUSIVE; PRAGMA temp_store = MEMORY; PRAGMA foreign_keys = ON; PRAGMA fullfsync = ON; PRAGMA synchronous = FULL; PRAGMA wal_autocheckpoint = 1000; PRAGMA journal_mode = WAL; BEGIN EXCLUSIVE; COMMIT;"
	case "wal-normal":
		pragmas = "PRAGMA locking_mode = EXCLUSIVE; PRAGMA temp_store = MEMORY; PRAGMA foreign_keys = ON; PRAGMA fullfsync = ON; PRAGMA synchronous = NORMAL; PRAGMA wal_autocheckpoint = 1000; PRAGMA journal_mode = WAL; BEGIN EXCLUSIVE; COMMIT;"
	default:
		C.sqlite3_close_v2(db)
		return nil, "", fmt.Errorf("unknown --sqlite-mode %q", mode)
	}
	cprag := C.CString(pragmas)
	rc = C.go_sqlite_exec(db, cprag)
	C.free(unsafe.Pointer(cprag))
	if rc != C.SQLITE_OK {
		C.sqlite3_close_v2(db)
		return nil, "", fmt.Errorf("pragma init failed: %d", int(rc))
	}
	s := &sqliteDB{db: db}
	queryText := func(q string) string {
		st, err := s.prepare(q)
		if err != nil {
			return "unknown"
		}
		defer C.sqlite3_finalize(st)
		if C.sqlite3_step(st) == C.SQLITE_ROW {
			return C.GoString((*C.char)(unsafe.Pointer(C.sqlite3_column_text(st, 0))))
		}
		return "unknown"
	}
	queryInt := func(q string) int64 {
		st, err := s.prepare(q)
		if err != nil {
			return -1
		}
		defer C.sqlite3_finalize(st)
		if C.sqlite3_step(st) == C.SQLITE_ROW {
			return int64(C.sqlite3_column_int64(st, 0))
		}
		return -1
	}
	summary := fmt.Sprintf(
		"journal_mode=%s locking_mode=%s synchronous=%d wal_autocheckpoint=%d",
		queryText("PRAGMA journal_mode;"),
		queryText("PRAGMA locking_mode;"),
		queryInt("PRAGMA synchronous;"),
		queryInt("PRAGMA wal_autocheckpoint;"),
	)
	fmt.Printf("GO_SQLITE_VFS fullfsync=%d psow=%d\n", queryInt("PRAGMA fullfsync;"), int(C.go_sqlite_get_psow(db)))
	for _, ddl := range []string{
		"CREATE TABLE IF NOT EXISTS accounts (name TEXT PRIMARY KEY, balance INTEGER NOT NULL CHECK(balance >= 0))",
		"CREATE TABLE IF NOT EXISTS transfers (id INTEGER PRIMARY KEY AUTOINCREMENT, idempotency_key TEXT UNIQUE NOT NULL, src TEXT NOT NULL, dst TEXT NOT NULL, amount INTEGER NOT NULL, fee INTEGER NOT NULL)",
		"CREATE TABLE IF NOT EXISTS idempotency_keys (key TEXT PRIMARY KEY, req_fingerprint TEXT NOT NULL, response_json TEXT NOT NULL)",
		"INSERT OR IGNORE INTO accounts (name, balance) VALUES ('treasury', 0)",
	} {
		if err := s.execSimple(ddl); err != nil {
			s.close()
			return nil, "", err
		}
	}
	return s, summary, nil
}

func (s *sqliteDB) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		C.sqlite3_close_v2(s.db)
		s.db = nil
	}
}

func (s *sqliteDB) execSimple(sql string) error {
	cs := C.CString(sql)
	defer C.free(unsafe.Pointer(cs))
	if rc := C.go_sqlite_exec(s.db, cs); rc != C.SQLITE_OK {
		return fmt.Errorf("sqlite exec %q failed: %d", sql, int(rc))
	}
	return nil
}

func (s *sqliteDB) prepare(sql string) (*C.sqlite3_stmt, error) {
	cs := C.CString(sql)
	defer C.free(unsafe.Pointer(cs))
	var st *C.sqlite3_stmt
	if rc := C.sqlite3_prepare_v2(s.db, cs, C.int(len(sql)), &st, nil); rc != C.SQLITE_OK || st == nil {
		return nil, fmt.Errorf("prepare failed: %d", int(rc))
	}
	return st, nil
}

func bindText(st *C.sqlite3_stmt, idx int, val string) {
	cs := C.CString(val)
	defer C.free(unsafe.Pointer(cs))
	C.go_sqlite_bind_text(st, C.int(idx), cs, C.int(len(val)))
}

func (s *sqliteDB) getBalanceLocked(name string) (int64, bool, error) {
	st, err := s.prepare("SELECT balance FROM accounts WHERE name = ?")
	if err != nil {
		return 0, false, err
	}
	defer C.sqlite3_finalize(st)
	bindText(st, 1, name)
	rc := C.sqlite3_step(st)
	if rc == C.SQLITE_ROW {
		return int64(C.sqlite3_column_int64(st, 0)), true, nil
	}
	if rc == C.SQLITE_DONE {
		return 0, false, nil
	}
	return 0, false, fmt.Errorf("step failed: %d", int(rc))
}

func validIdent(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		ok := (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '-' || b == '_'
		if !ok {
			return false
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func main() {
	sqliteModeFlag := flag.String("sqlite-mode", "", "SQLite durability mode: delete-full|wal-full|wal-normal")
	flag.Parse()
	sqliteMode := strings.TrimSpace(*sqliteModeFlag)
	if sqliteMode == "" {
		sqliteMode = strings.TrimSpace(os.Getenv("LEDGER_SQLITE_MODE"))
	}
	if sqliteMode == "" {
		sqliteMode = "delete-full"
	}

	dataDir := strings.TrimSpace(os.Getenv("LEDGER_DATA_DIR"))
	if dataDir == "" {
		dataDir = "."
	}
	tok := strings.TrimSpace(os.Getenv("LEDGER_API_TOKEN"))
	if tok == "" {
		raw, err := os.ReadFile(filepath.Join(dataDir, "api_token.txt"))
		if err == nil {
			tok = strings.TrimSpace(string(raw))
		}
	}
	if tok == "" {
		fmt.Fprintln(os.Stderr, "missing LEDGER_API_TOKEN")
		os.Exit(1)
	}
	tokBytes := []byte(tok)

	cert, err := tls.LoadX509KeyPair(filepath.Join(dataDir, "cert.pem"), filepath.Join(dataDir, "key.pem"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "load keypair: %v\n", err)
		os.Exit(1)
	}

	store, pragmaSummary, err := openSQLite(filepath.Join(dataDir, "ledger.db"), sqliteMode)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open sqlite: %v\n", err)
		os.Exit(1)
	}
	defer store.close()
	fmt.Printf("SQLITE_PRAGMAS %s\n", pragmaSummary)

	checkAuth := func(r *http.Request) bool {
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			return false
		}
		got := []byte(h[7:])
		return subtle.ConstantTimeCompare(tokBytes, got) == 1
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, `{"status":"ok"}`)
	})
	mux.HandleFunc("/accounts", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, `{"error":"method_not_allowed"}`)
			return
		}
		if !checkAuth(r) {
			writeJSON(w, 401, `{"error":"unauthorized"}`)
			return
		}
		var req struct {
			Name    string `json:"name"`
			Balance int64  `json:"balance"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, 400, `{"error":"invalid_json"}`)
			return
		}
		if !validIdent(req.Name) || req.Name == "treasury" || req.Balance < 0 || req.Balance > maxBalance {
			writeJSON(w, 400, `{"error":"invalid_account_params"}`)
			return
		}
		store.mu.Lock()
		defer store.mu.Unlock()
		_, exists, err := store.getBalanceLocked(req.Name)
		if err != nil {
			writeJSON(w, 500, `{"error":"db_query_failed"}`)
			return
		}
		if exists {
			writeJSON(w, 409, `{"error":"account_exists"}`)
			return
		}
		st, err := store.prepare("INSERT INTO accounts (name, balance) VALUES (?, ?)")
		if err != nil {
			writeJSON(w, 500, `{"error":"insert_failed"}`)
			return
		}
		bindText(st, 1, req.Name)
		C.sqlite3_bind_int64(st, 2, C.sqlite3_int64(req.Balance))
		rc := C.sqlite3_step(st)
		C.sqlite3_finalize(st)
		if rc != C.SQLITE_DONE {
			writeJSON(w, 500, `{"error":"insert_failed"}`)
			return
		}
		writeJSON(w, 201, fmt.Sprintf(`{"name":"%s","balance":%d}`, req.Name, req.Balance))
	})
	mux.HandleFunc("/accounts/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, 405, `{"error":"method_not_allowed"}`)
			return
		}
		if !checkAuth(r) {
			writeJSON(w, 401, `{"error":"unauthorized"}`)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/accounts/")
		if !validIdent(name) {
			writeJSON(w, 400, `{"error":"invalid_account_name"}`)
			return
		}
		store.mu.Lock()
		bal, exists, err := store.getBalanceLocked(name)
		store.mu.Unlock()
		if err != nil {
			writeJSON(w, 500, `{"error":"db_query_failed"}`)
			return
		}
		if !exists {
			writeJSON(w, 404, `{"error":"account_not_found"}`)
			return
		}
		writeJSON(w, 200, fmt.Sprintf(`{"name":"%s","balance":%d}`, name, bal))
	})
	mux.HandleFunc("/transfer", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, `{"error":"method_not_allowed"}`)
			return
		}
		if !checkAuth(r) {
			writeJSON(w, 401, `{"error":"unauthorized"}`)
			return
		}
		var req struct {
			IdempotencyKey *string `json:"idempotency_key"`
			From           *string `json:"from"`
			To             *string `json:"to"`
			Amount         *int64  `json:"amount"`
			FeeBps         *int64  `json:"fee_bps"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, 400, `{"error":"invalid_json"}`)
			return
		}
		if req.IdempotencyKey == nil || req.From == nil || req.To == nil || req.Amount == nil || req.FeeBps == nil {
			writeJSON(w, 400, `{"error":"missing_fields"}`)
			return
		}
		ikey, fromName, toName, amount, feeBps := *req.IdempotencyKey, *req.From, *req.To, *req.Amount, *req.FeeBps
		if !validIdent(ikey) || !validIdent(fromName) || !validIdent(toName) ||
			fromName == toName || fromName == "treasury" || toName == "treasury" {
			writeJSON(w, 400, `{"error":"invalid_transfer_parties"}`)
			return
		}
		reqFP := fmt.Sprintf("%s|%s|%d|%d", fromName, toName, amount, feeBps)

		store.mu.Lock()
		defer store.mu.Unlock()
		if err := store.execSimple("BEGIN IMMEDIATE"); err != nil {
			writeJSON(w, 503, `{"error":"db_busy"}`)
			return
		}
		rollback := func() { _ = store.execSimple("ROLLBACK") }

		// Check idempotency key
		st, err := store.prepare("SELECT req_fingerprint, response_json FROM idempotency_keys WHERE key = ?")
		if err != nil {
			rollback()
			writeJSON(w, 500, `{"error":"idempotency_lookup_failed"}`)
			return
		}
		bindText(st, 1, ikey)
		rc := C.sqlite3_step(st)
		if rc == C.SQLITE_ROW {
			savedFP := C.GoString((*C.char)(unsafe.Pointer(C.sqlite3_column_text(st, 0))))
			savedResp := C.GoString((*C.char)(unsafe.Pointer(C.sqlite3_column_text(st, 1))))
			C.sqlite3_finalize(st)
			rollback()
			if savedFP == reqFP {
				writeJSON(w, 200, savedResp)
			} else {
				writeJSON(w, 409, `{"error":"idempotency_key_conflict"}`)
			}
			return
		}
		C.sqlite3_finalize(st)

		srcBal, srcOk, e1 := store.getBalanceLocked(fromName)
		dstBal, dstOk, e2 := store.getBalanceLocked(toName)
		trBal, trOk, e3 := store.getBalanceLocked("treasury")
		if e1 != nil || e2 != nil || e3 != nil || !trOk {
			rollback()
			writeJSON(w, 500, `{"error":"balance_load_failed"}`)
			return
		}
		if !srcOk || !dstOk {
			rollback()
			writeJSON(w, 404, `{"error":"account_not_found"}`)
			return
		}
		if amount <= 0 || amount > maxAmount || feeBps < 0 || feeBps > maxFeeBps {
			rollback()
			writeJSON(w, 400, `{"error":"transfer_rejected"}`)
			return
		}
		fee := (amount * feeBps) / 10000
		totalDebit := amount + fee
		if srcBal < totalDebit || dstBal > maxBalance-amount || trBal > maxBalance-fee {
			rollback()
			writeJSON(w, 400, `{"error":"transfer_rejected"}`)
			return
		}
		newSrc, newDst, newTr := srcBal-totalDebit, dstBal+amount, trBal+fee

		updateBal := func(name string, bal int64) bool {
			u, uerr := store.prepare("UPDATE accounts SET balance = ? WHERE name = ?")
			if uerr != nil {
				return false
			}
			defer C.sqlite3_finalize(u)
			C.sqlite3_bind_int64(u, 1, C.sqlite3_int64(bal))
			bindText(u, 2, name)
			return C.sqlite3_step(u) == C.SQLITE_DONE
		}
		if !updateBal(fromName, newSrc) || !updateBal(toName, newDst) || !updateBal("treasury", newTr) {
			rollback()
			writeJSON(w, 500, `{"error":"write_failed"}`)
			return
		}
		insTx, ierr := store.prepare("INSERT INTO transfers (idempotency_key, src, dst, amount, fee) VALUES (?, ?, ?, ?, ?)")
		if ierr != nil {
			rollback()
			writeJSON(w, 500, `{"error":"write_failed"}`)
			return
		}
		bindText(insTx, 1, ikey)
		bindText(insTx, 2, fromName)
		bindText(insTx, 3, toName)
		C.sqlite3_bind_int64(insTx, 4, C.sqlite3_int64(amount))
		C.sqlite3_bind_int64(insTx, 5, C.sqlite3_int64(fee))
		txRC := C.sqlite3_step(insTx)
		C.sqlite3_finalize(insTx)
		if txRC != C.SQLITE_DONE {
			rollback()
			writeJSON(w, 500, `{"error":"write_failed"}`)
			return
		}
		respJSON := fmt.Sprintf(`{"ok":true,"idempotency_key":"%s","fee":%d,"from_balance":%d,"to_balance":%d,"treasury_balance":%d}`,
			ikey, fee, newSrc, newDst, newTr)
		insKey, kerr := store.prepare("INSERT INTO idempotency_keys (key, req_fingerprint, response_json) VALUES (?, ?, ?)")
		if kerr != nil {
			rollback()
			writeJSON(w, 500, `{"error":"write_failed"}`)
			return
		}
		bindText(insKey, 1, ikey)
		bindText(insKey, 2, reqFP)
		bindText(insKey, 3, respJSON)
		keyRC := C.sqlite3_step(insKey)
		C.sqlite3_finalize(insKey)
		if keyRC != C.SQLITE_DONE {
			rollback()
			writeJSON(w, 500, `{"error":"write_failed"}`)
			return
		}
		if err := store.execSimple("COMMIT"); err != nil {
			rollback()
			writeJSON(w, 500, `{"error":"commit_failed"}`)
			return
		}
		writeJSON(w, 200, respJSON)
	})
	mux.HandleFunc("/audit", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(r) {
			writeJSON(w, 401, `{"error":"unauthorized"}`)
			return
		}
		store.mu.Lock()
		defer store.mu.Unlock()
		queryI64 := func(q string) (int64, error) {
			st, err := store.prepare(q)
			if err != nil {
				return 0, err
			}
			defer C.sqlite3_finalize(st)
			if C.sqlite3_step(st) != C.SQLITE_ROW {
				return 0, fmt.Errorf("no row")
			}
			return int64(C.sqlite3_column_int64(st, 0)), nil
		}
		tot, e1 := queryI64("SELECT COALESCE(SUM(balance), 0) FROM accounts")
		cnt, e2 := queryI64("SELECT COUNT(*) FROM transfers")
		icSt, e3 := store.prepare("PRAGMA integrity_check")
		if e1 != nil || e2 != nil || e3 != nil {
			if icSt != nil {
				C.sqlite3_finalize(icSt)
			}
			writeJSON(w, 500, `{"error":"db_error"}`)
			return
		}
		ic := "error"
		if C.sqlite3_step(icSt) == C.SQLITE_ROW {
			ic = C.GoString((*C.char)(unsafe.Pointer(C.sqlite3_column_text(icSt, 0))))
		}
		C.sqlite3_finalize(icSt)
		writeJSON(w, 200, fmt.Sprintf(`{"total_supply":%d,"transfers":%d,"integrity":"%s"}`, tot, cnt, ic))
	})
	mux.HandleFunc("/checkpoint", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, `{"error":"method_not_allowed"}`)
			return
		}
		if !checkAuth(r) {
			writeJSON(w, 401, `{"error":"unauthorized"}`)
			return
		}
		store.mu.Lock()
		defer store.mu.Unlock()
		var nLog, nCkpt C.int
		rc := C.go_sqlite_checkpoint_truncate(store.db, &nLog, &nCkpt)
		if rc != C.SQLITE_OK {
			writeJSON(w, 500, `{"error":"checkpoint_failed"}`)
			return
		}
		writeJSON(w, 200, fmt.Sprintf(`{"ok":true,"log_frames":%d,"checkpointed_frames":%d}`, int(nLog), int(nCkpt)))
	})
	mux.HandleFunc("/transfers/batch", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, `{"error":"method_not_allowed"}`)
			return
		}
		if !checkAuth(r) {
			writeJSON(w, 401, `{"error":"unauthorized"}`)
			return
		}
		var req struct {
			BatchID string `json:"batch_id"`
			From    string `json:"from"`
			To      string `json:"to"`
			Amount  int64  `json:"amount"`
			FeeBps  int64  `json:"fee_bps"`
			Count   int64  `json:"count"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, 400, `{"error":"invalid_json"}`)
			return
		}
		if !validIdent(req.BatchID) || !validIdent(req.From) || !validIdent(req.To) || req.From == req.To || req.From == "treasury" || req.To == "treasury" || req.Count <= 0 || req.Count > 1000 {
			writeJSON(w, 400, `{"error":"invalid_batch_params"}`)
			return
		}
		store.mu.Lock()
		defer store.mu.Unlock()
		if err := store.execSimple("BEGIN IMMEDIATE"); err != nil {
			writeJSON(w, 500, `{"error":"begin_failed"}`)
			return
		}
		rollback := func() { _ = store.execSimple("ROLLBACK") }
		srcBal, srcOK, e1 := store.getBalanceLocked(req.From)
		dstBal, dstOK, e2 := store.getBalanceLocked(req.To)
		trBal, trOK, e3 := store.getBalanceLocked("treasury")
		if e1 != nil || e2 != nil || e3 != nil {
			rollback()
			writeJSON(w, 500, `{"error":"db_query_failed"}`)
			return
		}
		if !srcOK || !dstOK || !trOK {
			rollback()
			writeJSON(w, 404, `{"error":"account_not_found"}`)
			return
		}
		for i := int64(0); i < req.Count; i++ {
			if req.Amount <= 0 || req.Amount > maxAmount || req.FeeBps < 0 || req.FeeBps > maxFeeBps {
				rollback()
				writeJSON(w, 500, `{"error":"batch_write_failed"}`)
				return
			}
			fee := (req.Amount * req.FeeBps) / 10000
			debit := req.Amount + fee
			if srcBal < debit || dstBal+req.Amount > maxBalance || trBal+fee > maxBalance {
				rollback()
				writeJSON(w, 500, `{"error":"batch_write_failed"}`)
				return
			}
			srcBal -= debit
			dstBal += req.Amount
			trBal += fee
			insTx, ierr := store.prepare("INSERT INTO transfers (idempotency_key, src, dst, amount, fee) VALUES (?, ?, ?, ?, ?)")
			if ierr != nil {
				rollback()
				writeJSON(w, 500, `{"error":"batch_write_failed"}`)
				return
			}
			bindText(insTx, 1, fmt.Sprintf("%s-%d", req.BatchID, i))
			bindText(insTx, 2, req.From)
			bindText(insTx, 3, req.To)
			C.sqlite3_bind_int64(insTx, 4, C.sqlite3_int64(req.Amount))
			C.sqlite3_bind_int64(insTx, 5, C.sqlite3_int64(fee))
			rc := C.sqlite3_step(insTx)
			C.sqlite3_finalize(insTx)
			if rc != C.SQLITE_DONE {
				rollback()
				writeJSON(w, 500, `{"error":"batch_write_failed"}`)
				return
			}
		}
		upd := func(name string, bal int64) bool {
			st, err := store.prepare("UPDATE accounts SET balance = ? WHERE name = ?")
			if err != nil {
				return false
			}
			defer C.sqlite3_finalize(st)
			C.sqlite3_bind_int64(st, 1, C.sqlite3_int64(bal))
			bindText(st, 2, name)
			return C.sqlite3_step(st) == C.SQLITE_DONE
		}
		if !upd(req.From, srcBal) || !upd(req.To, dstBal) || !upd("treasury", trBal) {
			rollback()
			writeJSON(w, 500, `{"error":"batch_write_failed"}`)
			return
		}
		if err := store.execSimple("COMMIT"); err != nil {
			rollback()
			writeJSON(w, 500, `{"error":"commit_failed"}`)
			return
		}
		writeJSON(w, 200, fmt.Sprintf(`{"ok":true,"count":%d}`, req.Count))
	})

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		os.Exit(1)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	tlsLn := tls.NewListener(ln, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
	})
	srv := &http.Server{Handler: mux}

	shutdownDone := make(chan struct{})
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		close(shutdownDone)
	}()

	_ = os.WriteFile(filepath.Join(dataDir, "port.txt"), []byte(strconv.Itoa(port)), 0o600)
	if err := srv.Serve(tlsLn); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "serve: %v\n", err)
		os.Exit(1)
	}
	<-shutdownDone
	fmt.Printf("SHUTDOWN_OK sqlite=%s\n", C.GoString(C.sqlite3_libversion()))
}
