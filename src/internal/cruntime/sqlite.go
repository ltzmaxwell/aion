package cruntime

// Sqlite provides the capability-isolated in-memory + snapshot SQLite3 C runtime
// for `std/sqlite`. It is emitted and linked (`-lsqlite3`) ONLY when a program
// references `aion_sqlite_*` symbols, and is explicitly rejected in `--sim` mode.
const Sqlite = `
#include <sqlite3.h>
#include <ctype.h>

#ifndef AION_SQLITE_MAX_DBS
#define AION_SQLITE_MAX_DBS 256
#endif
#ifndef AION_SQLITE_MAX_STMTS
#define AION_SQLITE_MAX_STMTS 1024
#endif
#ifndef AION_SQLITE_MAX_SNAPSHOT_BYTES
#define AION_SQLITE_MAX_SNAPSHOT_BYTES (256LL * 1024LL * 1024LL)
#endif

typedef struct AionSqliteDB {
    pthread_mutex_t mu;
    sqlite3* db;
    uint32_t gen;
    int32_t refs;
    int32_t closing;
    char last_err[512];
} AionSqliteDB;

typedef struct AionSqliteStmt {
    int64_t db_handle;
    AionSqliteDB* db_obj;
    sqlite3_stmt* stmt;
    uint32_t gen;
    int32_t refs;
    int32_t closing;
} AionSqliteStmt;

AION_GLOBAL pthread_mutex_t aion_sqlite_tbl_mu AION_INIT(PTHREAD_MUTEX_INITIALIZER);
AION_GLOBAL AionSqliteDB* aion_sqlite_dbs[AION_SQLITE_MAX_DBS] AION_INIT({0});
AION_GLOBAL uint32_t aion_sqlite_db_gens[AION_SQLITE_MAX_DBS] AION_INIT({0});
AION_GLOBAL AionSqliteStmt* aion_sqlite_stmts[AION_SQLITE_MAX_STMTS] AION_INIT({0});
AION_GLOBAL uint32_t aion_sqlite_stmt_gens[AION_SQLITE_MAX_STMTS] AION_INIT({0});

static inline int64_t aion_sqlite_pack_handle(int slot, uint32_t gen) {
    return (((int64_t)gen) << 16) | (int64_t)(slot + 1);
}

static inline int aion_sqlite_unpack_handle(int64_t handle, int max_slots, int* out_slot, uint32_t* out_gen) {
    if (handle <= 0) return 0;
    uint64_t u = (uint64_t)handle;
    int slot = (int)(u & 0xFFFFULL) - 1;
    uint64_t gen = u >> 16;
    if (slot < 0 || slot >= max_slots || gen == 0 || gen > 0x7FFFFFFFULL) return 0;
    *out_slot = slot;
    *out_gen = (uint32_t)gen;
    return 1;
}

static inline uint32_t aion_sqlite_next_gen(uint32_t cur) {
    uint32_t nxt = cur + 1U;
    if (nxt == 0U || nxt > 0x7FFFFFFFU) nxt = 1U;
    return nxt;
}

AION_GLOBAL _Thread_local char aion_sqlite_tls_err[512] AION_INIT({0});

static void aion_sqlite_set_tls_err(const char* msg) {
    if (!msg) msg = "sqlite error";
    snprintf(aion_sqlite_tls_err, sizeof(aion_sqlite_tls_err), "%s", msg);
}

static void aion_sqlite_set_db_err(AionSqliteDB* h, const char* msg) {
    if (!msg) msg = "sqlite error";
    if (h) {
        snprintf(h->last_err, sizeof(h->last_err), "%s", msg);
    }
    aion_sqlite_set_tls_err(msg);
}

static int aion_sqlite_strcasecmp(const char* a, const char* b) {
    if (!a || !b) return a == b ? 0 : 1;
    while (*a && *b) {
        int ca = tolower((unsigned char)*a);
        int cb = tolower((unsigned char)*b);
        if (ca != cb) return ca - cb;
        a++; b++;
    }
    return tolower((unsigned char)*a) - tolower((unsigned char)*b);
}

static int aion_sqlite_pragma_allowed(const char* name, const char* arg) {
    if (!name) return 0;
    // Safe read-only metadata / integrity pragmas (no value argument allowed)
    static const char* const ro_pragmas[] = {
        "table_info", "table_list", "table_xinfo",
        "index_list", "index_info", "index_xinfo",
        "integrity_check", "quick_check", "foreign_key_check",
        NULL
    };
    for (int i = 0; ro_pragmas[i] != NULL; i++) {
        if (aion_sqlite_strcasecmp(name, ro_pragmas[i]) == 0) {
            return 1;
        }
    }
    // Safe in-memory behavioral pragmas (read or set)
    static const char* const rw_pragmas[] = {
        "foreign_keys", "user_version", "application_id",
        "recursive_triggers", "case_sensitive_like",
        NULL
    };
    for (int i = 0; rw_pragmas[i] != NULL; i++) {
        if (aion_sqlite_strcasecmp(name, rw_pragmas[i]) == 0) {
            (void)arg;
            return 1;
        }
    }
    return 0;
}

static int aion_sqlite_authorizer(
    void* userdata,
    int action,
    const char* arg1,
    const char* arg2,
    const char* db_name,
    const char* trigger_or_view
) {
    (void)userdata;
    (void)trigger_or_view;
    // Strictly confine all schema access to "main" or "temp" in-memory databases.
    if (db_name != NULL && db_name[0] != '\0' &&
        strcmp(db_name, "main") != 0 && strcmp(db_name, "temp") != 0) {
        return SQLITE_DENY;
    }
    switch (action) {
    case SQLITE_ATTACH:
    case SQLITE_DETACH:
        // Blocks ATTACH, DETACH, VACUUM, and VACUUM INTO (all trigger SQLITE_ATTACH).
        return SQLITE_DENY;
    case SQLITE_PRAGMA:
        return aion_sqlite_pragma_allowed(arg1, arg2) ? SQLITE_OK : SQLITE_DENY;
    case SQLITE_FUNCTION:
        if (arg2 != NULL && aion_sqlite_strcasecmp(arg2, "load_extension") == 0) {
            return SQLITE_DENY;
        }
        return SQLITE_OK;
    default:
        return SQLITE_OK;
    }
}

static AionSqliteDB* aion_sqlite_db_acquire(int64_t handle) {
    int slot = 0;
    uint32_t gen = 0;
    if (!aion_sqlite_unpack_handle(handle, AION_SQLITE_MAX_DBS, &slot, &gen)) return NULL;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    AionSqliteDB* h = aion_sqlite_dbs[slot];
    if (h != NULL && !h->closing && h->gen == gen) {
        h->refs++;
    } else {
        h = NULL;
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);
    return h;
}

static void aion_sqlite_db_release(AionSqliteDB* h) {
    if (!h) return;
    int should_free = 0;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    h->refs--;
    if (h->refs == 0 && h->closing) {
        should_free = 1;
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);
    if (should_free) {
        if (h->db) {
            sqlite3_close_v2(h->db);
            h->db = NULL;
        }
        pthread_mutex_destroy(&h->mu);
        aion_mem_track_sub((int64_t)sizeof(AionSqliteDB));
        __atomic_sub_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
        free(h);
    }
}

static AionSqliteStmt* aion_sqlite_stmt_acquire(int64_t sh) {
    int slot = 0;
    uint32_t gen = 0;
    if (!aion_sqlite_unpack_handle(sh, AION_SQLITE_MAX_STMTS, &slot, &gen)) return NULL;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    AionSqliteStmt* s = aion_sqlite_stmts[slot];
    if (s != NULL && !s->closing && s->gen == gen) {
        s->refs++;
    } else {
        s = NULL;
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);
    return s;
}

static void aion_sqlite_stmt_release(AionSqliteStmt* s) {
    if (!s) return;
    int should_free = 0;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    s->refs--;
    if (s->refs == 0 && s->closing) {
        should_free = 1;
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);
    if (should_free) {
        AionSqliteDB* parent = s->db_obj;
        if (parent) {
            pthread_mutex_lock(&parent->mu);
            if (s->stmt) {
                sqlite3_finalize(s->stmt);
                s->stmt = NULL;
            }
            pthread_mutex_unlock(&parent->mu);
            aion_sqlite_db_release(parent);
        } else if (s->stmt) {
            sqlite3_finalize(s->stmt);
            s->stmt = NULL;
        }
        aion_mem_track_sub((int64_t)sizeof(AionSqliteStmt));
        __atomic_sub_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
        free(s);
    }
}

static int aion_sqlite_verify_quick_check(sqlite3* db, char* errbuf, size_t errcap) {
    sqlite3_stmt* st = NULL;
    int rc = sqlite3_prepare_v2(db, "PRAGMA quick_check;", -1, &st, NULL);
    if (rc != SQLITE_OK || !st) {
        snprintf(errbuf, errcap, "sqlite quick_check prepare failed: %s", sqlite3_errmsg(db));
        if (st) sqlite3_finalize(st);
        return 0;
    }
    rc = sqlite3_step(st);
    int ok = 0;
    if (rc == SQLITE_ROW) {
        const unsigned char* txt = sqlite3_column_text(st, 0);
        if (txt && strcmp((const char*)txt, "ok") == 0) {
            ok = 1;
        } else {
            snprintf(errbuf, errcap, "sqlite snapshot corrupt: %s", txt ? (const char*)txt : "unknown");
        }
    } else {
        snprintf(errbuf, errcap, "sqlite quick_check failed: %s", sqlite3_errmsg(db));
    }
    sqlite3_finalize(st);
    return ok;
}

static int64_t aion_sqlite_open_common(const uint8_t* snap_ptr, int64_t snap_len, int has_snap) {
    if (has_snap) {
        if (snap_len < 100 || snap_ptr == NULL) {
            aion_sqlite_set_tls_err("invalid SQLite snapshot: shorter than 100-byte header");
            return -1;
        }
        if (snap_len > AION_SQLITE_MAX_SNAPSHOT_BYTES) {
            aion_sqlite_set_tls_err("invalid SQLite snapshot: exceeds 256 MiB limit");
            return -1;
        }
        if (memcmp(snap_ptr, "SQLite format 3\0", 16) != 0) {
            aion_sqlite_set_tls_err("invalid SQLite snapshot: bad magic header");
            return -1;
        }
        // Reject WAL-mode snapshots cleanly (header bytes 18 and 19: 1=legacy, 2=WAL).
        if (snap_ptr[18] == 2 || snap_ptr[19] == 2) {
            aion_sqlite_set_tls_err("WAL-mode SQLite snapshot is not supported by LoadFromDir; checkpoint to rollback journal mode first");
            return -1;
        }
    }

    sqlite3* db = NULL;
    // Open strictly in-memory with NO SQLITE_OPEN_URI flag.
    int rc = sqlite3_open_v2(":memory:", &db,
        SQLITE_OPEN_READWRITE | SQLITE_OPEN_MEMORY | SQLITE_OPEN_FULLMUTEX, NULL);
    if (rc != SQLITE_OK || db == NULL) {
        aion_sqlite_set_tls_err(db ? sqlite3_errmsg(db) : "sqlite3_open_v2 failed");
        if (db) sqlite3_close_v2(db);
        return -1;
    }

    int cfg_actual = 0;
    rc = sqlite3_db_config(db, SQLITE_DBCONFIG_ENABLE_LOAD_EXTENSION, 0, &cfg_actual);
    if (rc == SQLITE_OK && cfg_actual != 0) {
        aion_sqlite_set_tls_err("failed to disable SQLite load_extension");
        sqlite3_close_v2(db);
        return -1;
    }
    cfg_actual = 0;
    rc = sqlite3_db_config(db, SQLITE_DBCONFIG_DEFENSIVE, 1, &cfg_actual);
    if (rc != SQLITE_OK || cfg_actual != 1) {
        aion_sqlite_set_tls_err("failed to enable SQLITE_DBCONFIG_DEFENSIVE");
        sqlite3_close_v2(db);
        return -1;
    }
#ifdef SQLITE_DBCONFIG_TRUSTED_SCHEMA
    cfg_actual = 1;
    rc = sqlite3_db_config(db, SQLITE_DBCONFIG_TRUSTED_SCHEMA, 0, &cfg_actual);
    if (rc != SQLITE_OK || cfg_actual != 0) {
        aion_sqlite_set_tls_err("failed to disable SQLITE_DBCONFIG_TRUSTED_SCHEMA");
        sqlite3_close_v2(db);
        return -1;
    }
#endif

    // Force in-memory temp store and foreign keys BEFORE installing the authorizer.
    char* errmsg = NULL;
    rc = sqlite3_exec(db, "PRAGMA temp_store = MEMORY; PRAGMA foreign_keys = ON;", NULL, NULL, &errmsg);
    if (rc != SQLITE_OK) {
        aion_sqlite_set_tls_err(errmsg ? errmsg : sqlite3_errmsg(db));
        if (errmsg) sqlite3_free(errmsg);
        sqlite3_close_v2(db);
        return -1;
    }

    if (has_snap) {
        unsigned char* buf = (unsigned char*)sqlite3_malloc64((sqlite3_uint64)snap_len);
        if (!buf) {
            aion_sqlite_set_tls_err("sqlite3_malloc64 out of memory");
            sqlite3_close_v2(db);
            return -1;
        }
        memcpy(buf, snap_ptr, (size_t)snap_len);
        // SQLITE_DESERIALIZE_FREEONCLOSE transfers ownership of buf to SQLite even on error.
        rc = sqlite3_deserialize(db, "main", buf, (sqlite3_int64)snap_len, (sqlite3_int64)snap_len,
            SQLITE_DESERIALIZE_FREEONCLOSE | SQLITE_DESERIALIZE_RESIZEABLE);
        if (rc != SQLITE_OK) {
            aion_sqlite_set_tls_err(sqlite3_errmsg(db));
            sqlite3_close_v2(db);
            return -1;
        }
    }

    rc = sqlite3_set_authorizer(db, aion_sqlite_authorizer, NULL);
    if (rc != SQLITE_OK) {
        aion_sqlite_set_tls_err(sqlite3_errmsg(db));
        sqlite3_close_v2(db);
        return -1;
    }

    if (has_snap) {
        char qerr[512] = "";
        if (!aion_sqlite_verify_quick_check(db, qerr, sizeof(qerr))) {
            aion_sqlite_set_tls_err(qerr);
            sqlite3_close_v2(db);
            return -1;
        }
    }

    AionSqliteDB* h = (AionSqliteDB*)calloc(1, sizeof(AionSqliteDB));
    if (!h) {
        aion_sqlite_set_tls_err("out of memory");
        sqlite3_close_v2(db);
        return -1;
    }
    pthread_mutex_init(&h->mu, NULL);
    h->db = db;
    h->refs = 1;
    h->closing = 0;

    int64_t handle = -1;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    for (int i = 0; i < AION_SQLITE_MAX_DBS; i++) {
        if (aion_sqlite_dbs[i] == NULL) {
            uint32_t gen = aion_sqlite_next_gen(aion_sqlite_db_gens[i]);
            aion_sqlite_db_gens[i] = gen;
            h->gen = gen;
            aion_sqlite_dbs[i] = h;
            handle = aion_sqlite_pack_handle(i, gen);
            break;
        }
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);

    if (handle < 0) {
        aion_sqlite_set_tls_err("too many open SQLite databases");
        sqlite3_close_v2(h->db);
        pthread_mutex_destroy(&h->mu);
        free(h);
        return -1;
    }

    aion_mem_track_add((int64_t)sizeof(AionSqliteDB));
    __atomic_add_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
    return handle;
}

static int64_t aion_sqlite_open_mem(void) {
    return aion_sqlite_open_common(NULL, 0, 0);
}

static int64_t aion_sqlite_open_bytes(AionSliceU8 data) {
    if (data == NULL) {
        aion_sqlite_set_tls_err("empty SQLite snapshot");
        return -1;
    }
    return aion_sqlite_open_common(data->data, data->len, 1);
}

static int64_t aion_sqlite_close(int64_t handle) {
    int slot = 0;
    uint32_t gen = 0;
    if (!aion_sqlite_unpack_handle(handle, AION_SQLITE_MAX_DBS, &slot, &gen)) return 0;
    AionSqliteDB* h = NULL;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    h = aion_sqlite_dbs[slot];
    if (h != NULL && !h->closing && h->gen == gen) {
        aion_sqlite_dbs[slot] = NULL;
        h->closing = 1;
    } else {
        h = NULL;
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);
    if (!h) return 0;
    aion_sqlite_db_release(h);
    return 0;
}

static AionStr aion_sqlite_last_err(int64_t handle) {
    AionSqliteDB* h = aion_sqlite_db_acquire(handle);
    if (h != NULL) {
        pthread_mutex_lock(&h->mu);
        size_t n = strlen(h->last_err);
        AionStr out = aion_str_alloc((int64_t)n);
        if (n > 0) memcpy((char*)out.data, h->last_err, n);
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return out;
    }
    size_t n = strlen(aion_sqlite_tls_err);
    AionStr out = aion_str_alloc((int64_t)n);
    if (n > 0) memcpy((char*)out.data, aion_sqlite_tls_err, n);
    return out;
}

static AionSliceU8 aion_sqlite_serialize(int64_t handle) {
    AionSqliteDB* h = aion_sqlite_db_acquire(handle);
    if (!h) {
        aion_sqlite_set_tls_err("database is closed");
        return AionSliceU8_new(0);
    }
    pthread_mutex_lock(&h->mu);
    if (sqlite3_get_autocommit(h->db) == 0) {
        aion_sqlite_set_db_err(h, "cannot serialize SQLite database while a transaction is active; commit or rollback first");
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return AionSliceU8_new(0);
    }
    // Temporarily lift authorizer strictly inside h->mu for SQLite's internal
    // sqlite3_serialize() metadata queries, then unconditionally restore it.
    sqlite3_set_authorizer(h->db, NULL, NULL);
    sqlite3_int64 sz = 0;
    unsigned char* raw = sqlite3_serialize(h->db, "main", &sz, 0);
    sqlite3_set_authorizer(h->db, aion_sqlite_authorizer, NULL);
    if (!raw || sz <= 0) {
        const char* em = sqlite3_errmsg(h->db);
        aion_sqlite_set_db_err(h, (em && em[0]) ? em : "sqlite3_serialize failed (database empty or uninitialized)");
        if (raw) sqlite3_free(raw);
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return AionSliceU8_new(0);
    }
    if ((int64_t)sz > AION_SQLITE_MAX_SNAPSHOT_BYTES) {
        sqlite3_free(raw);
        aion_sqlite_set_db_err(h, "SQLite snapshot exceeds 256 MiB limit");
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return AionSliceU8_new(0);
    }
    AionSliceU8 out = AionSliceU8_new((int64_t)sz);
    memcpy(out->data, raw, (size_t)sz);
    sqlite3_free(raw);
    pthread_mutex_unlock(&h->mu);
    aion_sqlite_db_release(h);
    return out;
}

static int64_t aion_sqlite_changes(int64_t handle) {
    AionSqliteDB* h = aion_sqlite_db_acquire(handle);
    if (!h) return 0;
    pthread_mutex_lock(&h->mu);
    int64_t ch = (int64_t)sqlite3_changes64(h->db);
    pthread_mutex_unlock(&h->mu);
    aion_sqlite_db_release(h);
    return ch;
}

static int aion_sqlite_tail_is_empty(const char* tail, const char* end) {
    const char* p = tail;
    while (p < end) {
        unsigned char c = (unsigned char)*p;
        if (c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == ';') {
            p++;
            continue;
        }
        if (c == '-' && p + 1 < end && p[1] == '-') {
            p += 2;
            while (p < end && *p != '\n') p++;
            continue;
        }
        if (c == '/' && p + 1 < end && p[1] == '*') {
            p += 2;
            while (p + 1 < end && !(p[0] == '*' && p[1] == '/')) p++;
            if (p + 1 >= end) return 0;
            p += 2;
            continue;
        }
        return 0;
    }
    return 1;
}

static int64_t aion_sqlite_prepare(int64_t handle, AionStr sql) {
    AionSqliteDB* h = aion_sqlite_db_acquire(handle);
    if (!h) {
        aion_sqlite_set_tls_err("database is closed");
        return -1;
    }
    if (sql.len <= 0 || sql.data == NULL || sql.len > 1024LL * 1024LL) {
        pthread_mutex_lock(&h->mu);
        aion_sqlite_set_db_err(h, "invalid SQL length");
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return -1;
    }
    if (memchr(sql.data, 0, (size_t)sql.len) != NULL) {
        pthread_mutex_lock(&h->mu);
        aion_sqlite_set_db_err(h, "SQL contains embedded NUL byte");
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return -1;
    }

    pthread_mutex_lock(&h->mu);
    sqlite3_stmt* stmt = NULL;
    const char* tail = NULL;
    int rc = sqlite3_prepare_v2(h->db, sql.data, (int)sql.len, &stmt, &tail);
    if (rc != SQLITE_OK) {
        aion_sqlite_set_db_err(h, sqlite3_errmsg(h->db));
        if (stmt) sqlite3_finalize(stmt);
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return -1;
    }
    if (stmt == NULL) {
        aion_sqlite_set_db_err(h, "empty SQL statement");
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return -1;
    }
    if (tail != NULL && !aion_sqlite_tail_is_empty(tail, sql.data + sql.len)) {
        sqlite3_finalize(stmt);
        aion_sqlite_set_db_err(h, "multiple SQL statements in a single call are not permitted");
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return -1;
    }
    pthread_mutex_unlock(&h->mu);

    AionSqliteStmt* s = (AionSqliteStmt*)calloc(1, sizeof(AionSqliteStmt));
    if (!s) {
        pthread_mutex_lock(&h->mu);
        sqlite3_finalize(stmt);
        aion_sqlite_set_db_err(h, "out of memory");
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return -1;
    }
    s->db_handle = handle;
    s->db_obj = h; // transfers acquired db ref to stmt
    s->stmt = stmt;
    s->refs = 1;
    s->closing = 0;

    int64_t sh = -1;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    for (int i = 0; i < AION_SQLITE_MAX_STMTS; i++) {
        if (aion_sqlite_stmts[i] == NULL) {
            uint32_t gen = aion_sqlite_next_gen(aion_sqlite_stmt_gens[i]);
            aion_sqlite_stmt_gens[i] = gen;
            s->gen = gen;
            aion_sqlite_stmts[i] = s;
            sh = aion_sqlite_pack_handle(i, gen);
            break;
        }
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);

    if (sh < 0) {
        pthread_mutex_lock(&h->mu);
        sqlite3_finalize(stmt);
        aion_sqlite_set_db_err(h, "too many open SQLite statements");
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        free(s);
        return -1;
    }

    aion_mem_track_add((int64_t)sizeof(AionSqliteStmt));
    __atomic_add_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
    return sh;
}

static int64_t aion_sqlite_param_count(int64_t sh) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) return -1;
    pthread_mutex_lock(&s->db_obj->mu);
    int64_t n = (int64_t)sqlite3_bind_parameter_count(s->stmt);
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return n;
}

static int64_t aion_sqlite_bind_null(int64_t sh, int64_t idx) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) { aion_sqlite_set_tls_err("statement is closed"); return -1; }
    pthread_mutex_lock(&s->db_obj->mu);
    if (idx < 1 || idx > INT32_MAX) {
        aion_sqlite_set_db_err(s->db_obj, "SQL parameter index out of range");
        pthread_mutex_unlock(&s->db_obj->mu);
        aion_sqlite_stmt_release(s);
        return -1;
    }
    int rc = sqlite3_bind_null(s->stmt, (int)idx);
    if (rc != SQLITE_OK) aion_sqlite_set_db_err(s->db_obj, sqlite3_errmsg(s->db_obj->db));
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return rc == SQLITE_OK ? 0 : -1;
}

static int64_t aion_sqlite_bind_i64(int64_t sh, int64_t idx, int64_t v) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) { aion_sqlite_set_tls_err("statement is closed"); return -1; }
    pthread_mutex_lock(&s->db_obj->mu);
    if (idx < 1 || idx > INT32_MAX) {
        aion_sqlite_set_db_err(s->db_obj, "SQL parameter index out of range");
        pthread_mutex_unlock(&s->db_obj->mu);
        aion_sqlite_stmt_release(s);
        return -1;
    }
    int rc = sqlite3_bind_int64(s->stmt, (int)idx, (sqlite3_int64)v);
    if (rc != SQLITE_OK) aion_sqlite_set_db_err(s->db_obj, sqlite3_errmsg(s->db_obj->db));
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return rc == SQLITE_OK ? 0 : -1;
}

static int64_t aion_sqlite_bind_f64(int64_t sh, int64_t idx, double v) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) { aion_sqlite_set_tls_err("statement is closed"); return -1; }
    pthread_mutex_lock(&s->db_obj->mu);
    if (idx < 1 || idx > INT32_MAX) {
        aion_sqlite_set_db_err(s->db_obj, "SQL parameter index out of range");
        pthread_mutex_unlock(&s->db_obj->mu);
        aion_sqlite_stmt_release(s);
        return -1;
    }
    int rc = sqlite3_bind_double(s->stmt, (int)idx, v);
    if (rc != SQLITE_OK) aion_sqlite_set_db_err(s->db_obj, sqlite3_errmsg(s->db_obj->db));
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return rc == SQLITE_OK ? 0 : -1;
}

static int64_t aion_sqlite_bind_text(int64_t sh, int64_t idx, AionStr v) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) { aion_sqlite_set_tls_err("statement is closed"); return -1; }
    pthread_mutex_lock(&s->db_obj->mu);
    if (idx < 1 || idx > INT32_MAX) {
        aion_sqlite_set_db_err(s->db_obj, "SQL parameter index out of range");
        pthread_mutex_unlock(&s->db_obj->mu);
        aion_sqlite_stmt_release(s);
        return -1;
    }
    const char* ptr = (v.data != NULL && v.len > 0) ? v.data : "";
    int rc = sqlite3_bind_text64(s->stmt, (int)idx, ptr, (sqlite3_uint64)(v.len > 0 ? v.len : 0), SQLITE_TRANSIENT, SQLITE_UTF8);
    if (rc != SQLITE_OK) aion_sqlite_set_db_err(s->db_obj, sqlite3_errmsg(s->db_obj->db));
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return rc == SQLITE_OK ? 0 : -1;
}

static int64_t aion_sqlite_bind_blob(int64_t sh, int64_t idx, AionSliceU8 v) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) { aion_sqlite_set_tls_err("statement is closed"); return -1; }
    pthread_mutex_lock(&s->db_obj->mu);
    if (idx < 1 || idx > INT32_MAX) {
        aion_sqlite_set_db_err(s->db_obj, "SQL parameter index out of range");
        pthread_mutex_unlock(&s->db_obj->mu);
        aion_sqlite_stmt_release(s);
        return -1;
    }
    const void* ptr = (v != NULL && v->len > 0) ? (const void*)v->data : (const void*)"";
    sqlite3_uint64 n = (v != NULL && v->len > 0) ? (sqlite3_uint64)v->len : 0;
    int rc = sqlite3_bind_blob64(s->stmt, (int)idx, ptr, n, SQLITE_TRANSIENT);
    if (rc != SQLITE_OK) aion_sqlite_set_db_err(s->db_obj, sqlite3_errmsg(s->db_obj->db));
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return rc == SQLITE_OK ? 0 : -1;
}

static int64_t aion_sqlite_step(int64_t sh) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) return -1;
    pthread_mutex_lock(&s->db_obj->mu);
    int rc = sqlite3_step(s->stmt);
    int64_t res = -1;
    if (rc == SQLITE_ROW) {
        res = 100;
    } else if (rc == SQLITE_DONE) {
        res = 101;
    } else {
        aion_sqlite_set_db_err(s->db_obj, sqlite3_errmsg(s->db_obj->db));
        res = -1;
    }
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return res;
}

static int64_t aion_sqlite_col_count(int64_t sh) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) return 0;
    pthread_mutex_lock(&s->db_obj->mu);
    int64_t n = (int64_t)sqlite3_column_count(s->stmt);
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return n;
}

static AionStr aion_sqlite_col_name(int64_t sh, int64_t col) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) return aion_str_lit("");
    pthread_mutex_lock(&s->db_obj->mu);
    const char* nm = sqlite3_column_name(s->stmt, (int)col);
    AionStr out = aion_str_lit("");
    if (nm) {
        size_t n = strlen(nm);
        out = aion_str_alloc((int64_t)n);
        if (n > 0) memcpy((char*)out.data, nm, n);
    }
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return out;
}

static int64_t aion_sqlite_col_type(int64_t sh, int64_t col) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) return 5;
    pthread_mutex_lock(&s->db_obj->mu);
    int t = sqlite3_column_type(s->stmt, (int)col);
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    switch (t) {
    case SQLITE_INTEGER: return 1;
    case SQLITE_FLOAT:   return 2;
    case SQLITE_TEXT:    return 3;
    case SQLITE_BLOB:    return 4;
    default:             return 5;
    }
}

static int64_t aion_sqlite_col_i64(int64_t sh, int64_t col) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) return 0;
    pthread_mutex_lock(&s->db_obj->mu);
    int64_t v = (int64_t)sqlite3_column_int64(s->stmt, (int)col);
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return v;
}

static double aion_sqlite_col_f64(int64_t sh, int64_t col) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) return 0.0;
    pthread_mutex_lock(&s->db_obj->mu);
    double v = sqlite3_column_double(s->stmt, (int)col);
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return v;
}

static AionStr aion_sqlite_col_text(int64_t sh, int64_t col) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) return aion_str_lit("");
    pthread_mutex_lock(&s->db_obj->mu);
    const unsigned char* p = sqlite3_column_text(s->stmt, (int)col);
    int n = sqlite3_column_bytes(s->stmt, (int)col);
    AionStr out = aion_str_lit("");
    if (p && n > 0) {
        out = aion_str_alloc((int64_t)n);
        memcpy((char*)out.data, p, (size_t)n);
    }
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return out;
}

static AionSliceU8 aion_sqlite_col_blob(int64_t sh, int64_t col) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) return AionSliceU8_new(0);
    pthread_mutex_lock(&s->db_obj->mu);
    const void* p = sqlite3_column_blob(s->stmt, (int)col);
    int n = sqlite3_column_bytes(s->stmt, (int)col);
    AionSliceU8 out = AionSliceU8_new(n > 0 ? (int64_t)n : 0);
    if (p && n > 0) {
        memcpy(out->data, p, (size_t)n);
    }
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return out;
}

static int64_t aion_sqlite_reset(int64_t sh) {
    AionSqliteStmt* s = aion_sqlite_stmt_acquire(sh);
    if (!s) return -1;
    pthread_mutex_lock(&s->db_obj->mu);
    // sqlite3_reset returns the prior sqlite3_step error code even though the
    // reset itself succeeded; check sqlite3_clear_bindings for actual reset errors.
    (void)sqlite3_reset(s->stmt);
    int rc = sqlite3_clear_bindings(s->stmt);
    if (rc != SQLITE_OK) {
        aion_sqlite_set_db_err(s->db_obj, sqlite3_errmsg(s->db_obj->db));
    }
    pthread_mutex_unlock(&s->db_obj->mu);
    aion_sqlite_stmt_release(s);
    return rc == SQLITE_OK ? 0 : -1;
}

static int64_t aion_sqlite_finalize(int64_t sh) {
    int slot = 0;
    uint32_t gen = 0;
    if (!aion_sqlite_unpack_handle(sh, AION_SQLITE_MAX_STMTS, &slot, &gen)) return 0;
    AionSqliteStmt* s = NULL;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    s = aion_sqlite_stmts[slot];
    if (s != NULL && !s->closing && s->gen == gen) {
        aion_sqlite_stmts[slot] = NULL;
        s->closing = 1;
    } else {
        s = NULL;
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);
    if (!s) return 0;
    aion_sqlite_stmt_release(s);
    return 0;
}
`
