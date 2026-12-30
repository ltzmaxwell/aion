package cruntime

// Sqlite provides the capability-isolated in-memory, snapshot, and Dir-confined
// on-disk VFS SQLite3 C runtime for `std/sqlite`. It is emitted and linked
// (`-lsqlite3`) ONLY when a program references `aion_sqlite_*` symbols, and is
// explicitly rejected in `--sim` mode.
const Sqlite = `
#include <sqlite3.h>
#include <ctype.h>
#include <fcntl.h>
#include <sys/stat.h>
#include <sys/time.h>
#include <unistd.h>
#include <errno.h>

#ifndef AION_SQLITE_MAX_DBS
#define AION_SQLITE_MAX_DBS 256
#endif
#ifndef AION_SQLITE_MAX_STMTS
#define AION_SQLITE_MAX_STMTS 1024
#endif
#ifndef AION_SQLITE_MAX_SNAPSHOT_BYTES
#define AION_SQLITE_MAX_SNAPSHOT_BYTES (256LL * 1024LL * 1024LL)
#endif
#ifndef AION_SQLITE_VFS_NAME
#define AION_SQLITE_VFS_NAME "aion_dir"
#endif

// Standard SQLite POSIX byte-range lock offsets (matches upstream os_unix.c for
// interoperability with stock sqlite3 and multi-process contention).
#define AION_SQLITE_PENDING_BYTE  0x40000000LL
#define AION_SQLITE_RESERVED_BYTE (AION_SQLITE_PENDING_BYTE + 1LL)
#define AION_SQLITE_SHARED_FIRST  (AION_SQLITE_PENDING_BYTE + 2LL)
#define AION_SQLITE_SHARED_SIZE   510LL

typedef struct AionSqliteMount {
    uint64_t mount_id;
    int parent_fd;
    char leaf[256];
    char journal[272];
    char wal[272];
    int32_t readonly;
    int32_t allow_wal;
    mode_t db_mode;
    int32_t refs;
    int32_t closing;
    dev_t db_dev;
    ino_t db_ino;
    int32_t has_dev_ino;
} AionSqliteMount;

typedef struct AionSqliteDB {
    pthread_mutex_t mu;
    sqlite3* db;
    AionSqliteMount* mount; // NULL for :memory: / OpenBytes; non-NULL for OpenInDir
    uint32_t gen;
    int32_t refs;
    int32_t closing;
    int32_t last_busy;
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

typedef struct AionSqliteVfsFile {
    sqlite3_file base;
    AionSqliteMount* mount;
    int fd;
    int is_main;
    int readonly;
    int dir_needs_sync;
    int lock_level;
    char leaf[272];
} AionSqliteVfsFile;

AION_GLOBAL pthread_mutex_t aion_sqlite_tbl_mu AION_INIT(PTHREAD_MUTEX_INITIALIZER);
AION_GLOBAL pthread_mutex_t aion_sqlite_vfs_mu AION_INIT(PTHREAD_MUTEX_INITIALIZER);
AION_GLOBAL AionSqliteDB* aion_sqlite_dbs[AION_SQLITE_MAX_DBS] AION_INIT({0});
AION_GLOBAL uint32_t aion_sqlite_db_gens[AION_SQLITE_MAX_DBS] AION_INIT({0});
AION_GLOBAL AionSqliteStmt* aion_sqlite_stmts[AION_SQLITE_MAX_STMTS] AION_INIT({0});
AION_GLOBAL uint32_t aion_sqlite_stmt_gens[AION_SQLITE_MAX_STMTS] AION_INIT({0});
AION_GLOBAL AionSqliteMount* aion_sqlite_mounts[AION_SQLITE_MAX_DBS] AION_INIT({0});
AION_GLOBAL uint64_t aion_sqlite_mount_seq AION_INIT(0);
AION_GLOBAL int aion_sqlite_vfs_registered AION_INIT(0);
AION_GLOBAL sqlite3_vfs aion_sqlite_dir_vfs AION_INIT({0});
AION_GLOBAL uint64_t aion_sqlite_rng_state AION_INIT(0x9e3779b97f4a7c15ULL);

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
AION_GLOBAL _Thread_local int64_t aion_sqlite_tls_ckpt_log AION_INIT(0);
AION_GLOBAL _Thread_local int64_t aion_sqlite_tls_ckpt_done AION_INIT(0);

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

static int aion_sqlite_fsync_fd(int fd) {
    if (fd < 0) return -1;
#if defined(__APPLE__) && defined(F_FULLFSYNC)
    for (;;) {
        if (fcntl(fd, F_FULLFSYNC) == 0) return 0;
        if (errno == EINTR) continue;
        if (errno == ENOTSUP || errno == EINVAL || errno == ENOTTY) break;
        return -1;
    }
#endif
    for (;;) {
        if (fsync(fd) == 0) return 0;
        if (errno == EINTR) continue;
        return -1;
    }
}

static void aion_sqlite_mount_release(AionSqliteMount* m) {
    if (!m) return;
    int should_free = 0;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    m->refs--;
    if (m->refs == 0 && m->closing) {
        should_free = 1;
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);
    if (should_free) {
        if (m->parent_fd >= 0) {
            close(m->parent_fd);
            m->parent_fd = -1;
        }
        aion_mem_track_sub((int64_t)sizeof(AionSqliteMount));
        __atomic_sub_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
        free(m);
    }
}

static void aion_sqlite_mount_unpublish(AionSqliteMount* m) {
    if (!m) return;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    for (int i = 0; i < AION_SQLITE_MAX_DBS; i++) {
        if (aion_sqlite_mounts[i] == m) {
            aion_sqlite_mounts[i] = NULL;
            break;
        }
    }
    m->closing = 1;
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);
    aion_sqlite_mount_release(m);
}

static AionSqliteMount* aion_sqlite_mount_acquire_by_id(uint64_t mid) {
    if (mid == 0) return NULL;
    AionSqliteMount* found = NULL;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    for (int i = 0; i < AION_SQLITE_MAX_DBS; i++) {
        AionSqliteMount* m = aion_sqlite_mounts[i];
        if (m != NULL && !m->closing && m->mount_id == mid) {
            m->refs++;
            found = m;
            break;
        }
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);
    return found;
}

// Parse strictly formatted VFS path "/<mount_id>/<name>" and validate that <name>
// matches the mount's exact leaf, "<leaf>-journal", or (when allow_wal) "<leaf>-wal".
// Returns 1 on match with retained mount in *out_mount and target kind:
//   1 = main db, 2 = journal, 3 = wal.
static int aion_sqlite_vfs_parse_path(
    const char* zName,
    int allow_wal,
    AionSqliteMount** out_mount,
    const char** out_leaf,
    int* out_kind
) {
    *out_mount = NULL;
    *out_leaf = NULL;
    *out_kind = 0;
    if (!zName || zName[0] != '/') return 0;
    const char* p = zName + 1;
    if (*p < '0' || *p > '9') return 0;
    uint64_t mid = 0;
    while (*p >= '0' && *p <= '9') {
        if (mid > (UINT64_MAX - 9ULL) / 10ULL) return 0;
        mid = mid * 10ULL + (uint64_t)(*p - '0');
        p++;
    }
    if (*p != '/' || mid == 0) return 0;
    const char* name = p + 1;
    if (*name == '\0' || strchr(name, '/') != NULL || strchr(name, '\\') != NULL) return 0;

    AionSqliteMount* m = aion_sqlite_mount_acquire_by_id(mid);
    if (!m) return 0;

    if (strcmp(name, m->leaf) == 0) {
        *out_mount = m;
        *out_leaf = m->leaf;
        *out_kind = 1;
        return 1;
    }
    if (strcmp(name, m->journal) == 0) {
        *out_mount = m;
        *out_leaf = m->journal;
        *out_kind = 2;
        return 1;
    }
    if (allow_wal && strcmp(name, m->wal) == 0) {
        *out_mount = m;
        *out_leaf = m->wal;
        *out_kind = 3;
        return 1;
    }
    aion_sqlite_mount_release(m);
    return 0;
}

static int aion_sqlite_ofd_lock_range(int fd, short ltype, off_t start, off_t len) {
    struct flock fl;
    memset(&fl, 0, sizeof(fl));
    fl.l_type = ltype;
    fl.l_whence = SEEK_SET;
    fl.l_start = start;
    fl.l_len = len;
    fl.l_pid = 0;
#ifdef F_OFD_SETLK
    int cmd = F_OFD_SETLK;
#else
#error "aion_dir SQLite VFS requires F_OFD_SETLK (POSIX OFD locks)"
#endif
    for (;;) {
        if (fcntl(fd, cmd, &fl) == 0) return SQLITE_OK;
        if (errno == EINTR) continue;
        if (errno == EACCES || errno == EAGAIN) return SQLITE_BUSY;
        return SQLITE_IOERR_LOCK;
    }
}

static int aion_sqlite_vfs_unlock(sqlite3_file* pFile, int eFileLock) {
    AionSqliteVfsFile* f = (AionSqliteVfsFile*)pFile;
    if (f->lock_level <= eFileLock) return SQLITE_OK;
    if (eFileLock == SQLITE_LOCK_SHARED) {
        if (f->lock_level == SQLITE_LOCK_EXCLUSIVE) {
            int rc = aion_sqlite_ofd_lock_range(f->fd, F_RDLCK,
                (off_t)AION_SQLITE_SHARED_FIRST, (off_t)AION_SQLITE_SHARED_SIZE);
            if (rc != SQLITE_OK) return SQLITE_IOERR_UNLOCK;
        }
        int rc = aion_sqlite_ofd_lock_range(f->fd, F_UNLCK,
            (off_t)AION_SQLITE_PENDING_BYTE, 2);
        if (rc != SQLITE_OK) return SQLITE_IOERR_UNLOCK;
        f->lock_level = SQLITE_LOCK_SHARED;
        return SQLITE_OK;
    }
    int rc = aion_sqlite_ofd_lock_range(f->fd, F_UNLCK,
        (off_t)AION_SQLITE_PENDING_BYTE, (off_t)(2 + AION_SQLITE_SHARED_SIZE));
    if (rc != SQLITE_OK) return SQLITE_IOERR_UNLOCK;
    f->lock_level = SQLITE_LOCK_NONE;
    return SQLITE_OK;
}

static int aion_sqlite_vfs_lock(sqlite3_file* pFile, int eFileLock) {
    AionSqliteVfsFile* f = (AionSqliteVfsFile*)pFile;
    if (f->lock_level >= eFileLock) return SQLITE_OK;

    if (eFileLock == SQLITE_LOCK_SHARED) {
        // Acquire PENDING read lock, then SHARED read lock, then drop PENDING.
        int rc = aion_sqlite_ofd_lock_range(f->fd, F_RDLCK, (off_t)AION_SQLITE_PENDING_BYTE, 1);
        if (rc != SQLITE_OK) return rc;
        rc = aion_sqlite_ofd_lock_range(f->fd, F_RDLCK,
            (off_t)AION_SQLITE_SHARED_FIRST, (off_t)AION_SQLITE_SHARED_SIZE);
        (void)aion_sqlite_ofd_lock_range(f->fd, F_UNLCK, (off_t)AION_SQLITE_PENDING_BYTE, 1);
        if (rc != SQLITE_OK) return rc;
        f->lock_level = SQLITE_LOCK_SHARED;
        return SQLITE_OK;
    }

    if (f->readonly) return SQLITE_READONLY;
    if (f->lock_level == SQLITE_LOCK_NONE) return SQLITE_IOERR_LOCK;

    if (eFileLock == SQLITE_LOCK_RESERVED) {
        int rc = aion_sqlite_ofd_lock_range(f->fd, F_WRLCK, (off_t)AION_SQLITE_RESERVED_BYTE, 1);
        if (rc != SQLITE_OK) return rc;
        f->lock_level = SQLITE_LOCK_RESERVED;
        return SQLITE_OK;
    }

    if (f->lock_level < SQLITE_LOCK_PENDING) {
        int rc = aion_sqlite_ofd_lock_range(f->fd, F_WRLCK, (off_t)AION_SQLITE_PENDING_BYTE, 1);
        if (rc != SQLITE_OK) return rc;
        f->lock_level = SQLITE_LOCK_PENDING;
    }
    if (eFileLock == SQLITE_LOCK_EXCLUSIVE) {
        int rc = aion_sqlite_ofd_lock_range(f->fd, F_WRLCK,
            (off_t)AION_SQLITE_SHARED_FIRST, (off_t)AION_SQLITE_SHARED_SIZE);
        if (rc != SQLITE_OK) return rc;
        f->lock_level = SQLITE_LOCK_EXCLUSIVE;
    }
    return SQLITE_OK;
}

static int aion_sqlite_vfs_check_reserved(sqlite3_file* pFile, int* pResOut) {
    AionSqliteVfsFile* f = (AionSqliteVfsFile*)pFile;
    if (f->lock_level >= SQLITE_LOCK_RESERVED) {
        *pResOut = 1;
        return SQLITE_OK;
    }
    struct flock fl;
    memset(&fl, 0, sizeof(fl));
    fl.l_type = F_WRLCK;
    fl.l_whence = SEEK_SET;
    fl.l_start = (off_t)AION_SQLITE_RESERVED_BYTE;
    fl.l_len = 1;
    fl.l_pid = 0;
#ifdef F_OFD_GETLK
    int cmd = F_OFD_GETLK;
#else
#error "aion_dir SQLite VFS requires F_OFD_GETLK (POSIX OFD locks)"
#endif
    for (;;) {
        if (fcntl(f->fd, cmd, &fl) == 0) {
            *pResOut = (fl.l_type != F_UNLCK) ? 1 : 0;
            return SQLITE_OK;
        }
        if (errno == EINTR) continue;
        return SQLITE_IOERR_CHECKRESERVEDLOCK;
    }
}

static int aion_sqlite_vfs_close(sqlite3_file* pFile) {
    AionSqliteVfsFile* f = (AionSqliteVfsFile*)pFile;
    if (f->fd >= 0) {
        (void)aion_sqlite_vfs_unlock(pFile, SQLITE_LOCK_NONE);
        close(f->fd);
        f->fd = -1;
    }
    if (f->mount) {
        aion_sqlite_mount_release(f->mount);
        f->mount = NULL;
    }
    return SQLITE_OK;
}

static int aion_sqlite_vfs_read(sqlite3_file* pFile, void* zBuf, int iAmt, sqlite3_int64 iOfst) {
    AionSqliteVfsFile* f = (AionSqliteVfsFile*)pFile;
    if (iAmt < 0 || iOfst < 0) return SQLITE_IOERR_READ;
    uint8_t* dst = (uint8_t*)zBuf;
    int got = 0;
    while (got < iAmt) {
        ssize_t n = pread(f->fd, dst + got, (size_t)(iAmt - got), (off_t)(iOfst + got));
        if (n > 0) {
            got += (int)n;
        } else if (n == 0) {
            memset(dst + got, 0, (size_t)(iAmt - got));
            return SQLITE_IOERR_SHORT_READ;
        } else {
            if (errno == EINTR) continue;
            return SQLITE_IOERR_READ;
        }
    }
    return SQLITE_OK;
}

static int aion_sqlite_vfs_write(sqlite3_file* pFile, const void* zBuf, int iAmt, sqlite3_int64 iOfst) {
    AionSqliteVfsFile* f = (AionSqliteVfsFile*)pFile;
    if (f->readonly) return SQLITE_READONLY;
    if (iAmt < 0 || iOfst < 0) return SQLITE_IOERR_WRITE;
    const uint8_t* src = (const uint8_t*)zBuf;
    int wrote = 0;
    while (wrote < iAmt) {
        ssize_t n = pwrite(f->fd, src + wrote, (size_t)(iAmt - wrote), (off_t)(iOfst + wrote));
        if (n > 0) {
            wrote += (int)n;
        } else {
            if (n < 0 && errno == EINTR) continue;
            if (errno == ENOSPC) return SQLITE_FULL;
            return SQLITE_IOERR_WRITE;
        }
    }
    return SQLITE_OK;
}

static int aion_sqlite_vfs_truncate(sqlite3_file* pFile, sqlite3_int64 size) {
    AionSqliteVfsFile* f = (AionSqliteVfsFile*)pFile;
    if (f->readonly) return SQLITE_READONLY;
    if (size < 0) return SQLITE_IOERR_TRUNCATE;
    for (;;) {
        if (ftruncate(f->fd, (off_t)size) == 0) return SQLITE_OK;
        if (errno == EINTR) continue;
        return SQLITE_IOERR_TRUNCATE;
    }
}

static int aion_sqlite_vfs_sync(sqlite3_file* pFile, int flags) {
    (void)flags;
    AionSqliteVfsFile* f = (AionSqliteVfsFile*)pFile;
    if (aion_sqlite_fsync_fd(f->fd) != 0) {
        return SQLITE_IOERR_FSYNC;
    }
    if (f->dir_needs_sync && f->mount != NULL && f->mount->parent_fd >= 0) {
        if (aion_sqlite_fsync_fd(f->mount->parent_fd) != 0) {
            return SQLITE_IOERR_DIR_FSYNC;
        }
        f->dir_needs_sync = 0;
    }
    return SQLITE_OK;
}

static int aion_sqlite_vfs_filesize(sqlite3_file* pFile, sqlite3_int64* pSize) {
    AionSqliteVfsFile* f = (AionSqliteVfsFile*)pFile;
    struct stat st;
    if (fstat(f->fd, &st) != 0) return SQLITE_IOERR_FSTAT;
    *pSize = (sqlite3_int64)st.st_size;
    return SQLITE_OK;
}

static int aion_sqlite_vfs_filecontrol(sqlite3_file* pFile, int op, void* pArg) {
    AionSqliteVfsFile* f = (AionSqliteVfsFile*)pFile;
    switch (op) {
    case SQLITE_FCNTL_LOCKSTATE:
        *(int*)pArg = f->lock_level;
        return SQLITE_OK;
    case SQLITE_FCNTL_SIZE_HINT:
    case SQLITE_FCNTL_CHUNK_SIZE:
        return SQLITE_OK;
#ifdef SQLITE_FCNTL_HAS_MOVED
    case SQLITE_FCNTL_HAS_MOVED: {
        struct stat fd_st, dir_st;
        if (fstat(f->fd, &fd_st) != 0) {
            *(int*)pArg = 1;
            return SQLITE_OK;
        }
        if (f->mount == NULL || f->mount->parent_fd < 0 ||
            fstatat(f->mount->parent_fd, f->leaf, &dir_st, AT_SYMLINK_NOFOLLOW) != 0) {
            *(int*)pArg = 1;
            return SQLITE_OK;
        }
        *(int*)pArg = (fd_st.st_dev != dir_st.st_dev || fd_st.st_ino != dir_st.st_ino) ? 1 : 0;
        return SQLITE_OK;
    }
#endif
    default:
        return SQLITE_NOTFOUND;
    }
}

static int aion_sqlite_vfs_sector_size(sqlite3_file* pFile) {
    (void)pFile;
    return 4096;
}

static int aion_sqlite_vfs_device_chars(sqlite3_file* pFile) {
    (void)pFile;
    return 0;
}

static const sqlite3_io_methods aion_sqlite_vfs_io_methods = {
    1,
    aion_sqlite_vfs_close,
    aion_sqlite_vfs_read,
    aion_sqlite_vfs_write,
    aion_sqlite_vfs_truncate,
    aion_sqlite_vfs_sync,
    aion_sqlite_vfs_filesize,
    aion_sqlite_vfs_lock,
    aion_sqlite_vfs_unlock,
    aion_sqlite_vfs_check_reserved,
    aion_sqlite_vfs_filecontrol,
    aion_sqlite_vfs_sector_size,
    aion_sqlite_vfs_device_chars
};

static int aion_sqlite_vfs_open(sqlite3_vfs* pVfs, const char* zName, sqlite3_file* pFile, int flags, int* pOutFlags) {
    (void)pVfs;
    AionSqliteVfsFile* f = (AionSqliteVfsFile*)pFile;
    memset(f, 0, sizeof(*f));
    f->base.pMethods = NULL;
    f->fd = -1;

    // Strictly reject anonymous temp files, super-journals, sub-journals, and temp DBs.
    if (zName == NULL || (flags & (SQLITE_OPEN_SUPER_JOURNAL | SQLITE_OPEN_TEMP_DB | SQLITE_OPEN_TRANSIENT_DB | SQLITE_OPEN_SUBJOURNAL | SQLITE_OPEN_TEMP_JOURNAL))) {
        return SQLITE_CANTOPEN;
    }
    AionSqliteMount* m = NULL;
    const char* target = NULL;
    int kind = 0;
    if (!aion_sqlite_vfs_parse_path(zName, 1, &m, &target, &kind)) {
        return SQLITE_CANTOPEN;
    }
    if (kind == 3 && !__atomic_load_n(&m->allow_wal, __ATOMIC_ACQUIRE)) {
        aion_sqlite_mount_release(m);
        return SQLITE_CANTOPEN;
    }
    if (kind != 1 && kind != 2 && kind != 3) {
        aion_sqlite_mount_release(m);
        return SQLITE_CANTOPEN;
    }

    int want_rw = (flags & SQLITE_OPEN_READWRITE) != 0;
    int want_create = (flags & SQLITE_OPEN_CREATE) != 0;
    int want_excl = (flags & SQLITE_OPEN_EXCLUSIVE) != 0;
    if (m->readonly && (want_rw || want_create)) {
        aion_sqlite_mount_release(m);
        return SQLITE_READONLY;
    }

    int base_flags = (want_rw ? O_RDWR : O_RDONLY) | O_NOFOLLOW | O_CLOEXEC | O_NONBLOCK;
    mode_t create_mode = (kind == 2 || kind == 3) ? (m->db_mode & 0600) : 0600;
    if (create_mode == 0) create_mode = 0600;

    int fd = -1;
    int created = 0;
    if (want_create) {
        fd = openat(m->parent_fd, target, base_flags | O_CREAT | O_EXCL, create_mode);
        if (fd >= 0) {
            created = 1;
        } else if (errno == EEXIST && !want_excl) {
            fd = openat(m->parent_fd, target, base_flags, 0);
        }
    } else {
        fd = openat(m->parent_fd, target, base_flags, 0);
    }
    if (fd < 0) {
        int saved = errno;
        aion_sqlite_mount_release(m);
        if (saved == EACCES || saved == EROFS) return SQLITE_READONLY;
        return SQLITE_CANTOPEN;
    }

    struct stat st;
    if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_nlink != 1) {
        close(fd);
        if (created) {
            (void)unlinkat(m->parent_fd, target, 0);
        }
        aion_sqlite_mount_release(m);
        return SQLITE_CANTOPEN;
    }

    // Clear O_NONBLOCK after verifying regular file.
    int fl = fcntl(fd, F_GETFL, 0);
    if (fl >= 0) {
        (void)fcntl(fd, F_SETFL, fl & ~O_NONBLOCK);
    }

    if (kind == 1) {
        pthread_mutex_lock(&aion_sqlite_tbl_mu);
        m->db_mode = (st.st_mode & 0600) ? (st.st_mode & 0600) : 0600;
        m->db_dev = st.st_dev;
        m->db_ino = st.st_ino;
        m->has_dev_ino = 1;
        pthread_mutex_unlock(&aion_sqlite_tbl_mu);
    }

    f->mount = m; // transfers mount ref to VFS file
    f->fd = fd;
    f->is_main = (kind == 1) ? 1 : 0;
    f->readonly = want_rw ? 0 : 1;
    f->dir_needs_sync = (created || ((kind == 2 || kind == 3) && want_create)) ? 1 : 0;
    f->lock_level = SQLITE_LOCK_NONE;
    snprintf(f->leaf, sizeof(f->leaf), "%s", target);
    f->base.pMethods = &aion_sqlite_vfs_io_methods;

    if (pOutFlags) {
        *pOutFlags = want_rw ? SQLITE_OPEN_READWRITE : SQLITE_OPEN_READONLY;
    }
    return SQLITE_OK;
}

static int aion_sqlite_vfs_delete(sqlite3_vfs* pVfs, const char* zName, int syncDir) {
    (void)pVfs;
    AionSqliteMount* m = NULL;
    const char* target = NULL;
    int kind = 0;
    if (!aion_sqlite_vfs_parse_path(zName, 1, &m, &target, &kind)) {
        return SQLITE_IOERR_DELETE;
    }
    if (kind == 3 && !__atomic_load_n(&m->allow_wal, __ATOMIC_ACQUIRE)) {
        aion_sqlite_mount_release(m);
        return SQLITE_IOERR_DELETE;
    }
    if (m->readonly) {
        aion_sqlite_mount_release(m);
        return SQLITE_READONLY;
    }
    struct stat st;
    if (fstatat(m->parent_fd, target, &st, AT_SYMLINK_NOFOLLOW) != 0) {
        int saved = errno;
        aion_sqlite_mount_release(m);
        if (saved == ENOENT) return SQLITE_IOERR_DELETE_NOENT;
        return SQLITE_IOERR_DELETE;
    }
    if (!S_ISREG(st.st_mode)) {
        aion_sqlite_mount_release(m);
        return SQLITE_IOERR_DELETE;
    }
    if (unlinkat(m->parent_fd, target, 0) != 0) {
        int saved = errno;
        aion_sqlite_mount_release(m);
        if (saved == ENOENT) return SQLITE_IOERR_DELETE_NOENT;
        return SQLITE_IOERR_DELETE;
    }
    int rc = SQLITE_OK;
    if (syncDir || kind == 2 || kind == 3) {
        if (aion_sqlite_fsync_fd(m->parent_fd) != 0) {
            rc = SQLITE_IOERR_DIR_FSYNC;
        }
    }
    aion_sqlite_mount_release(m);
    return rc;
}

static int aion_sqlite_vfs_access(sqlite3_vfs* pVfs, const char* zName, int flags, int* pResOut) {
    (void)pVfs;
    *pResOut = 0;
    AionSqliteMount* m = NULL;
    const char* target = NULL;
    int kind = 0;
    if (!aion_sqlite_vfs_parse_path(zName, 1, &m, &target, &kind)) {
        return SQLITE_OK;
    }
    // Only advertise WAL companion file when this mount explicitly opted into WAL.
    if (kind == 3 && !__atomic_load_n(&m->allow_wal, __ATOMIC_ACQUIRE)) {
        aion_sqlite_mount_release(m);
        *pResOut = 0;
        return SQLITE_OK;
    }
    struct stat st;
    if (fstatat(m->parent_fd, target, &st, AT_SYMLINK_NOFOLLOW) != 0) {
        int saved = errno;
        aion_sqlite_mount_release(m);
        *pResOut = 0;
        return (saved == ENOENT) ? SQLITE_OK : SQLITE_IOERR_ACCESS;
    }
    if (!S_ISREG(st.st_mode) || st.st_nlink != 1) {
        aion_sqlite_mount_release(m);
        *pResOut = 0;
        return SQLITE_IOERR_ACCESS;
    }
    int res = 0;
    if (flags == SQLITE_ACCESS_EXISTS || flags == SQLITE_ACCESS_READ) {
        res = 1;
    } else if (flags == SQLITE_ACCESS_READWRITE) {
        res = m->readonly ? 0 : 1;
    }
    aion_sqlite_mount_release(m);
    *pResOut = res;
    return SQLITE_OK;
}

static int aion_sqlite_vfs_fullpathname(sqlite3_vfs* pVfs, const char* zName, int nOut, char* zOut) {
    (void)pVfs;
    if (!zName || zName[0] != '/' || nOut <= 1) return SQLITE_CANTOPEN;
    size_t len = strlen(zName);
    if ((int)(len + 1) > nOut) return SQLITE_CANTOPEN;
    memcpy(zOut, zName, len + 1);
    return SQLITE_OK;
}

static int aion_sqlite_vfs_randomness(sqlite3_vfs* pVfs, int nByte, char* zOut) {
    (void)pVfs;
    struct timeval tv;
    gettimeofday(&tv, NULL);
    uint64_t mix = ((uint64_t)tv.tv_sec << 20) ^ (uint64_t)tv.tv_usec ^ ((uint64_t)getpid() << 32);
    uint64_t s = __atomic_add_fetch(&aion_sqlite_rng_state, 0x9e3779b97f4a7c15ULL ^ mix, __ATOMIC_RELAXED);
    for (int i = 0; i < nByte; i++) {
        s ^= s >> 12;
        s ^= s << 25;
        s ^= s >> 27;
        zOut[i] = (char)((s * 0x2545F4914F6CDD1DULL) >> 56);
    }
    return nByte;
}

static int aion_sqlite_vfs_sleep(sqlite3_vfs* pVfs, int microseconds) {
    (void)pVfs;
    if (microseconds > 0) {
        struct timespec ts;
        ts.tv_sec = microseconds / 1000000;
        ts.tv_nsec = (microseconds % 1000000) * 1000L;
        nanosleep(&ts, NULL);
    }
    return microseconds;
}

static int aion_sqlite_vfs_current_time_i64(sqlite3_vfs* pVfs, sqlite3_int64* piNow) {
    (void)pVfs;
    struct timeval tv;
    gettimeofday(&tv, NULL);
    static const sqlite3_int64 unixEpoch = 24405875LL * 8640000LL;
    *piNow = unixEpoch + (sqlite3_int64)tv.tv_sec * 1000LL + (sqlite3_int64)(tv.tv_usec / 1000);
    return SQLITE_OK;
}

static int aion_sqlite_vfs_current_time(sqlite3_vfs* pVfs, double* prNow) {
    sqlite3_int64 ms = 0;
    (void)aion_sqlite_vfs_current_time_i64(pVfs, &ms);
    *prNow = (double)ms / 86400000.0;
    return SQLITE_OK;
}

static int aion_sqlite_ensure_vfs_registered(void) {
    pthread_mutex_lock(&aion_sqlite_vfs_mu);
    if (!aion_sqlite_vfs_registered) {
        memset(&aion_sqlite_dir_vfs, 0, sizeof(aion_sqlite_dir_vfs));
        aion_sqlite_dir_vfs.iVersion = 1;
        aion_sqlite_dir_vfs.szOsFile = (int)sizeof(AionSqliteVfsFile);
        aion_sqlite_dir_vfs.mxPathname = 512;
        aion_sqlite_dir_vfs.zName = AION_SQLITE_VFS_NAME;
        aion_sqlite_dir_vfs.xOpen = aion_sqlite_vfs_open;
        aion_sqlite_dir_vfs.xDelete = aion_sqlite_vfs_delete;
        aion_sqlite_dir_vfs.xAccess = aion_sqlite_vfs_access;
        aion_sqlite_dir_vfs.xFullPathname = aion_sqlite_vfs_fullpathname;
        aion_sqlite_dir_vfs.xRandomness = aion_sqlite_vfs_randomness;
        aion_sqlite_dir_vfs.xSleep = aion_sqlite_vfs_sleep;
        aion_sqlite_dir_vfs.xCurrentTime = aion_sqlite_vfs_current_time;
        int rc = sqlite3_vfs_register(&aion_sqlite_dir_vfs, 0);
        if (rc == SQLITE_OK) {
            aion_sqlite_vfs_registered = 1;
        } else {
            pthread_mutex_unlock(&aion_sqlite_vfs_mu);
            return 0;
        }
    }
    pthread_mutex_unlock(&aion_sqlite_vfs_mu);
    return 1;
}

static int aion_sqlite_ascii_ieq_n(const char* a, const char* b, size_t n) {
    for (size_t i = 0; i < n; i++) {
        unsigned char ca = (unsigned char)a[i];
        unsigned char cb = (unsigned char)b[i];
        if (ca >= 'A' && ca <= 'Z') ca = (unsigned char)(ca + ('a' - 'A'));
        if (cb >= 'A' && cb <= 'Z') cb = (unsigned char)(cb + ('a' - 'A'));
        if (ca != cb) return 0;
    }
    return 1;
}

static int aion_sqlite_has_companion_suffix_len(const char* s, size_t len) {
    if (s == NULL) return 0;
    while (len > 0 && s[len - 1] == '/') len--;
    static const char* const suffixes[3] = { "-journal", "-wal", "-shm" };
    for (int i = 0; i < 3; i++) {
        size_t sufl = strlen(suffixes[i]);
        if (len >= sufl && aion_sqlite_ascii_ieq_n(s + len - sufl, suffixes[i], sufl)) {
            return 1;
        }
    }
    return 0;
}

// Non-trapping relative path resolver rooted in AionCapDir.
// Never calls aion_fail on invalid paths or symlinked directories; returns -1 with errbuf filled.
static int aion_sqlite_dir_resolve_parent(
    AionCapDir d,
    AionStr rel,
    char* leaf_out,
    size_t leaf_cap,
    char* errbuf,
    size_t errcap
) {
    if (d == NULL || d->dir_id == 0) {
        snprintf(errbuf, errcap, "uninitialized Dir capability");
        return -1;
    }
    if (rel.len <= 0 || rel.data == NULL) {
        snprintf(errbuf, errcap, "empty SQLite database path");
        return -1;
    }
    if (rel.data[0] == '/' || rel.data[0] == '\\') {
        snprintf(errbuf, errcap, "absolute path is forbidden in Dir-confined SQLite");
        return -1;
    }
    for (int64_t i = 0; i < rel.len; i++) {
        char ch = rel.data[i];
        if (ch == '\0' || ch == '\\') {
            snprintf(errbuf, errcap, "invalid character in SQLite database path");
            return -1;
        }
        if (ch == '.' && i + 1 < rel.len && rel.data[i + 1] == '.') {
            int left_ok = (i == 0 || rel.data[i - 1] == '/');
            int right_ok = (i + 2 == rel.len || rel.data[i + 2] == '/');
            if (left_ok && right_ok) {
                snprintf(errbuf, errcap, "parent traversal '..' is forbidden in Dir-confined SQLite");
                return -1;
            }
        }
    }

    int cur = -1;
    if (d->root_fd >= 0) {
        cur = fcntl(d->root_fd, F_DUPFD_CLOEXEC, 0);
    } else if (d->anchor != NULL) {
        // Walk deferred sub-dir non-trappingly from anchor.
        AionCapDir anc = d->anchor;
        while (anc != NULL && anc->root_fd < 0 && anc->anchor != NULL) anc = anc->anchor;
        if (anc != NULL && anc->root_fd >= 0) {
            cur = fcntl(anc->root_fd, F_DUPFD_CLOEXEC, 0);
        }
#ifndef AION_SANDBOX_MODE
        else if (anc != NULL && anc->root.data != NULL) {
            cur = open(anc->root.data, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
        }
#endif
        if (cur >= 0 && d->sub_rel.len > 0) {
            int64_t spos = 0;
            while (spos < d->sub_rel.len) {
                while (spos < d->sub_rel.len && d->sub_rel.data[spos] == '/') spos++;
                if (spos >= d->sub_rel.len) break;
                int64_t sstart = spos;
                while (spos < d->sub_rel.len && d->sub_rel.data[spos] != '/') spos++;
                int64_t slen = spos - sstart;
                if (slen == 1 && d->sub_rel.data[sstart] == '.') continue;
                char comp[256];
                if ((size_t)slen + 1 > sizeof(comp)) {
                    close(cur);
                    snprintf(errbuf, errcap, "sub-dir component too long");
                    return -1;
                }
                memcpy(comp, d->sub_rel.data + sstart, (size_t)slen);
                comp[slen] = '\0';
                int nxt = openat(cur, comp, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
                close(cur);
                if (nxt < 0) {
                    snprintf(errbuf, errcap, "cannot open Dir sub-directory: %s", strerror(errno));
                    return -1;
                }
                cur = nxt;
            }
        }
    }
#ifndef AION_SANDBOX_MODE
    else if (d->root.data != NULL) {
        cur = open(d->root.data, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    }
#endif
    if (cur < 0) {
        snprintf(errbuf, errcap, "cannot open Dir root: %s", strerror(errno));
        return -1;
    }

    int64_t pos = 0;
    while (pos < rel.len && rel.data[pos] == '/') pos++;
    while (pos < rel.len) {
        int64_t start = pos;
        while (pos < rel.len && rel.data[pos] != '/') pos++;
        int64_t clen = pos - start;
        int64_t next_pos = pos;
        while (next_pos < rel.len && rel.data[next_pos] == '/') next_pos++;
        int is_last = (next_pos >= rel.len);
        if (clen == 1 && rel.data[start] == '.') {
            if (is_last) {
                close(cur);
                snprintf(errbuf, errcap, "database filename cannot be '.'");
                return -1;
            }
            pos = next_pos;
            continue;
        }
        if ((size_t)clen + 1 > leaf_cap || clen > 235) {
            close(cur);
            snprintf(errbuf, errcap, "SQLite path component too long");
            return -1;
        }
        char comp[256];
        memcpy(comp, rel.data + start, (size_t)clen);
        comp[clen] = '\0';
        if (is_last) {
            size_t ln = (size_t)clen;
            if (aion_sqlite_has_companion_suffix_len(comp, ln)) {
                close(cur);
                snprintf(errbuf, errcap, "cannot open auxiliary SQLite journal/WAL file directly");
                return -1;
            }
            memcpy(leaf_out, comp, ln + 1);
            return cur;
        }
        int next_fd = openat(cur, comp, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
        int saved = errno;
        close(cur);
        if (next_fd < 0) {
            if (saved == ELOOP || saved == ENOTDIR) {
                snprintf(errbuf, errcap, "symlink or non-directory component rejected in Dir path");
            } else {
                snprintf(errbuf, errcap, "parent directory error: %s", strerror(saved));
            }
            return -1;
        }
        cur = next_fd;
        pos = next_pos;
    }
    close(cur);
    snprintf(errbuf, errcap, "empty SQLite database filename");
    return -1;
}

static int aion_sqlite_pragma_allowed(const char* name, const char* arg) {
    if (!name) return 0;
    // Safe read-only metadata / integrity pragmas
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
    // Safe behavioral pragmas (read or set)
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
    // Strictly confine all schema access to "main" or "temp" databases.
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
        if (h->mount) {
            aion_sqlite_mount_unpublish(h->mount);
            h->mount = NULL;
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

static int aion_sqlite_configure_hardening(sqlite3* db, char* errbuf, size_t errcap) {
    int cfg_actual = 0;
    int rc = sqlite3_db_config(db, SQLITE_DBCONFIG_ENABLE_LOAD_EXTENSION, 0, &cfg_actual);
    if (rc == SQLITE_OK && cfg_actual != 0) {
        snprintf(errbuf, errcap, "failed to disable SQLite load_extension");
        return 0;
    }
    cfg_actual = 0;
    rc = sqlite3_db_config(db, SQLITE_DBCONFIG_DEFENSIVE, 1, &cfg_actual);
    if (rc != SQLITE_OK || cfg_actual != 1) {
        snprintf(errbuf, errcap, "failed to enable SQLITE_DBCONFIG_DEFENSIVE");
        return 0;
    }
#ifdef SQLITE_DBCONFIG_TRUSTED_SCHEMA
    cfg_actual = 1;
    rc = sqlite3_db_config(db, SQLITE_DBCONFIG_TRUSTED_SCHEMA, 0, &cfg_actual);
    if (rc != SQLITE_OK || cfg_actual != 0) {
        snprintf(errbuf, errcap, "failed to disable SQLITE_DBCONFIG_TRUSTED_SCHEMA");
        return 0;
    }
#endif
    sqlite3_busy_timeout(db, 5000);
    return 1;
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

static int aion_sqlite_query_single_text_pragma(sqlite3* db, const char* sql, char* out, size_t out_cap) {
    out[0] = '\0';
    sqlite3_stmt* st = NULL;
    int rc = sqlite3_prepare_v2(db, sql, -1, &st, NULL);
    if (rc != SQLITE_OK || !st) {
        if (st) sqlite3_finalize(st);
        return 0;
    }
    rc = sqlite3_step(st);
    int ok = 0;
    if (rc == SQLITE_ROW) {
        const unsigned char* txt = sqlite3_column_text(st, 0);
        if (txt) {
            snprintf(out, out_cap, "%s", (const char*)txt);
            ok = 1;
        }
    }
    sqlite3_finalize(st);
    return ok;
}

static int aion_sqlite_query_single_i64_pragma(sqlite3* db, const char* sql, int64_t* out) {
    *out = 0;
    sqlite3_stmt* st = NULL;
    int rc = sqlite3_prepare_v2(db, sql, -1, &st, NULL);
    if (rc != SQLITE_OK || !st) {
        if (st) sqlite3_finalize(st);
        return 0;
    }
    rc = sqlite3_step(st);
    int ok = 0;
    if (rc == SQLITE_ROW) {
        *out = (int64_t)sqlite3_column_int64(st, 0);
        ok = 1;
    }
    sqlite3_finalize(st);
    return ok;
}

static int64_t aion_sqlite_publish_db(sqlite3* db, AionSqliteMount* mount) {
    AionSqliteDB* h = (AionSqliteDB*)calloc(1, sizeof(AionSqliteDB));
    if (!h) {
        aion_sqlite_set_tls_err("out of memory");
        sqlite3_close_v2(db);
        if (mount) aion_sqlite_mount_unpublish(mount);
        return -1;
    }
    pthread_mutex_init(&h->mu, NULL);
    h->db = db;
    h->mount = mount;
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
        if (h->mount) aion_sqlite_mount_unpublish(h->mount);
        pthread_mutex_destroy(&h->mu);
        free(h);
        return -1;
    }

    aion_mem_track_add((int64_t)sizeof(AionSqliteDB));
    __atomic_add_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
    return handle;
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

    char herr[512] = "";
    if (!aion_sqlite_configure_hardening(db, herr, sizeof(herr))) {
        aion_sqlite_set_tls_err(herr);
        sqlite3_close_v2(db);
        return -1;
    }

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

    return aion_sqlite_publish_db(db, NULL);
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

static int64_t aion_sqlite_open_dir_common(
    AionCapDir d,
    AionStr rel,
    int readonly,
    int64_t journal_mode,
    int64_t sync_mode,
    int from_opts
) {
    if (d == NULL || d->dir_id == 0) {
        aion_sqlite_set_tls_err("uninitialized Dir capability");
        return -1;
    }
    if (!readonly && d->readonly) {
        aion_sqlite_set_tls_err("permission denied: cannot open writable SQLite database on read-only Dir");
        return -2;
    }
    if (journal_mode != 0 && journal_mode != 1) {
        aion_sqlite_set_tls_err("invalid SQLite journal mode (expected JOURNAL_DELETE=0 or JOURNAL_WAL=1)");
        return -1;
    }
    if (sync_mode != 0 && sync_mode != 1) {
        aion_sqlite_set_tls_err("invalid SQLite sync mode (expected SYNC_FULL=0 or SYNC_NORMAL=1)");
        return -1;
    }
    if (!aion_sqlite_ensure_vfs_registered()) {
        aion_sqlite_set_tls_err("failed to register Dir-confined SQLite VFS");
        return -1;
    }

    char leaf[256] = "";
    char perr[512] = "";
    int pfd = aion_sqlite_dir_resolve_parent(d, rel, leaf, sizeof(leaf), perr, sizeof(perr));
    if (pfd < 0) {
        aion_sqlite_set_tls_err(perr);
        return -1;
    }

    char journal_name[272];
    snprintf(journal_name, sizeof(journal_name), "%s-journal", leaf);
    char wal_name[272];
    snprintf(wal_name, sizeof(wal_name), "%s-wal", leaf);

    // Pre-open header & hot-journal checks on existing file without following symlinks.
    int existing_is_wal = 0;
    int probe_fd = openat(pfd, leaf, O_RDONLY | O_NOFOLLOW | O_CLOEXEC | O_NONBLOCK);
    if (probe_fd >= 0) {
        struct stat st;
        if (fstat(probe_fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_nlink != 1) {
            close(probe_fd);
            close(pfd);
            aion_sqlite_set_tls_err("SQLite database path must be a regular single-link file");
            return -1;
        }
        if (st.st_size >= 100) {
            uint8_t hdr[100];
            ssize_t n = pread(probe_fd, hdr, sizeof(hdr), 0);
            if (n >= 20 && memcmp(hdr, "SQLite format 3\0", 16) == 0 && (hdr[18] == 2 || hdr[19] == 2)) {
                existing_is_wal = 1;
                if (readonly || !from_opts) {
                    close(probe_fd);
                    close(pfd);
                    aion_sqlite_set_tls_err("WAL-mode SQLite file is not supported by OpenInDir; checkpoint to rollback journal mode first");
                    return -1;
                }
            }
        }
        close(probe_fd);
    } else if (errno == ELOOP) {
        close(pfd);
        aion_sqlite_set_tls_err("symlink database path rejected by Dir-confined SQLite");
        return -1;
    } else if (errno == EACCES || errno == EPERM) {
        close(pfd);
        aion_sqlite_set_tls_err("permission denied opening SQLite database file");
        return -2;
    } else if (readonly && errno == ENOENT) {
        close(pfd);
        aion_sqlite_set_tls_err("SQLite database file not found");
        return -3;
    }

    // Reject pre-planted symlink, hard link, or non-regular file at <leaf>-journal or <leaf>-wal.
    struct stat jst;
    int has_journal = 0;
    if (fstatat(pfd, journal_name, &jst, AT_SYMLINK_NOFOLLOW) == 0) {
        if (!S_ISREG(jst.st_mode) || jst.st_nlink != 1) {
            close(pfd);
            aion_sqlite_set_tls_err("non-regular or symlink SQLite journal rejected");
            return -1;
        }
        if (jst.st_size > 0) {
            has_journal = 1;
        }
    }
    struct stat wst;
    if (fstatat(pfd, wal_name, &wst, AT_SYMLINK_NOFOLLOW) == 0) {
        if (!S_ISREG(wst.st_mode) || wst.st_nlink != 1) {
            close(pfd);
            aion_sqlite_set_tls_err("non-regular or symlink SQLite WAL file rejected");
            return -1;
        }
        if (!existing_is_wal && wst.st_size > 0) {
            close(pfd);
            aion_sqlite_set_tls_err("refusing to open non-WAL SQLite database beside non-empty -wal file");
            return -1;
        }
    }

    AionSqliteMount* m = (AionSqliteMount*)calloc(1, sizeof(AionSqliteMount));
    if (!m) {
        close(pfd);
        aion_sqlite_set_tls_err("out of memory");
        return -1;
    }
    m->parent_fd = pfd;
    snprintf(m->leaf, sizeof(m->leaf), "%s", leaf);
    snprintf(m->journal, sizeof(m->journal), "%s-journal", leaf);
    snprintf(m->wal, sizeof(m->wal), "%s-wal", leaf);
    m->readonly = (readonly || d->readonly) ? 1 : 0;
    __atomic_store_n(&m->allow_wal, (journal_mode == 1 || (from_opts && existing_is_wal)) ? 1 : 0, __ATOMIC_RELEASE);
    m->db_mode = 0600;
    m->refs = 1;
    m->closing = 0;

    int mount_slot = -1;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    for (int i = 0; i < AION_SQLITE_MAX_DBS; i++) {
        if (aion_sqlite_mounts[i] == NULL) {
            m->mount_id = ++aion_sqlite_mount_seq;
            aion_sqlite_mounts[i] = m;
            mount_slot = i;
            break;
        }
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);

    if (mount_slot < 0) {
        close(m->parent_fd);
        free(m);
        aion_sqlite_set_tls_err("too many mounted SQLite databases");
        return -1;
    }
    aion_mem_track_add((int64_t)sizeof(AionSqliteMount));
    __atomic_add_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);

    char vfs_path[320];
    snprintf(vfs_path, sizeof(vfs_path), "/%llu/%s", (unsigned long long)m->mount_id, m->leaf);

    int open_flags = (readonly ? SQLITE_OPEN_READONLY : (SQLITE_OPEN_READWRITE | SQLITE_OPEN_CREATE)) | SQLITE_OPEN_FULLMUTEX;
    sqlite3* db = NULL;
    int rc = sqlite3_open_v2(vfs_path, &db, open_flags, AION_SQLITE_VFS_NAME);
    if (rc != SQLITE_OK || db == NULL) {
        aion_sqlite_set_tls_err(db ? sqlite3_errmsg(db) : "sqlite3_open_v2 failed");
        if (db) sqlite3_close_v2(db);
        aion_sqlite_mount_unpublish(m);
        return -1;
    }

    char herr[512] = "";
    if (!aion_sqlite_configure_hardening(db, herr, sizeof(herr))) {
        aion_sqlite_set_tls_err(herr);
        sqlite3_close_v2(db);
        aion_sqlite_mount_unpublish(m);
        return -1;
    }

    const char* sync_sql = (sync_mode == 1) ? "NORMAL" : "FULL";
    int64_t want_sync_num = (sync_mode == 1) ? 1 : 2;
    char* errmsg = NULL;
    if (readonly) {
        rc = sqlite3_exec(db, "PRAGMA temp_store = MEMORY; PRAGMA foreign_keys = ON; PRAGMA query_only = ON;", NULL, NULL, &errmsg);
        if (rc != SQLITE_OK) {
            int base_rc = rc & 0xFF;
            aion_sqlite_set_tls_err(errmsg ? errmsg : sqlite3_errmsg(db));
            if (errmsg) sqlite3_free(errmsg);
            sqlite3_close_v2(db);
            aion_sqlite_mount_unpublish(m);
            return (base_rc == SQLITE_BUSY || base_rc == SQLITE_LOCKED) ? -4 : -1;
        }
        // Probe schema_version so SQLite itself distinguishes live writer lock
        // contention (SQLITE_BUSY -> -4) from an unrecovered hot journal (SQLITE_READONLY).
        sqlite3_stmt* sv_st = NULL;
        int sv_rc = sqlite3_prepare_v2(db, "PRAGMA schema_version;", -1, &sv_st, NULL);
        if (sv_rc == SQLITE_OK && sv_st != NULL) {
            sv_rc = sqlite3_step(sv_st);
            sqlite3_finalize(sv_st);
        } else if (sv_st != NULL) {
            sqlite3_finalize(sv_st);
        }
        if (sv_rc != SQLITE_ROW && sv_rc != SQLITE_DONE) {
            int base_rc = sv_rc & 0xFF;
            if (base_rc == SQLITE_BUSY || base_rc == SQLITE_LOCKED) {
                aion_sqlite_set_tls_err(sqlite3_errmsg(db));
                sqlite3_close_v2(db);
                aion_sqlite_mount_unpublish(m);
                return -4;
            }
            if (has_journal && (base_rc == SQLITE_READONLY || base_rc == SQLITE_CANTOPEN)) {
                aion_sqlite_set_tls_err("cannot open read-only SQLite database with unrecovered hot journal; open read-write first to recover");
            } else {
                aion_sqlite_set_tls_err(sqlite3_errmsg(db));
            }
            sqlite3_close_v2(db);
            aion_sqlite_mount_unpublish(m);
            return -1;
        }
    } else if (journal_mode == 1) {
        // Exclusive WAL mode (iVersion=1 VFS, zero -shm, zero mmap/SIGBUS):
        // Set PRAGMA locking_mode = EXCLUSIVE *before* synchronous or any schema read.
        char pragmas[320];
        snprintf(
            pragmas, sizeof(pragmas),
            "PRAGMA locking_mode = EXCLUSIVE; PRAGMA temp_store = MEMORY; PRAGMA foreign_keys = ON; PRAGMA synchronous = %s; PRAGMA wal_autocheckpoint = 1000; PRAGMA journal_mode = WAL;",
            sync_sql
        );
        rc = sqlite3_exec(db, pragmas, NULL, NULL, &errmsg);
        if (rc != SQLITE_OK) {
            int base_rc = rc & 0xFF;
            aion_sqlite_set_tls_err(errmsg ? errmsg : sqlite3_errmsg(db));
            if (errmsg) sqlite3_free(errmsg);
            sqlite3_close_v2(db);
            aion_sqlite_mount_unpublish(m);
            return (base_rc == SQLITE_BUSY || base_rc == SQLITE_LOCKED) ? -4 : -1;
        }
        char jmode[64] = "";
        char lmode[64] = "";
        int64_t got_sync = -1;
        if (!aion_sqlite_query_single_text_pragma(db, "PRAGMA journal_mode;", jmode, sizeof(jmode)) ||
            aion_sqlite_strcasecmp(jmode, "wal") != 0) {
            char msg[192];
            snprintf(msg, sizeof(msg), "SQLite failed to enforce journal_mode=wal (got '%s')", jmode);
            aion_sqlite_set_tls_err(msg);
            sqlite3_close_v2(db);
            aion_sqlite_mount_unpublish(m);
            return -1;
        }
        if (!aion_sqlite_query_single_text_pragma(db, "PRAGMA locking_mode;", lmode, sizeof(lmode)) ||
            aion_sqlite_strcasecmp(lmode, "exclusive") != 0) {
            char msg[192];
            snprintf(msg, sizeof(msg), "SQLite failed to enforce locking_mode=exclusive (got '%s')", lmode);
            aion_sqlite_set_tls_err(msg);
            sqlite3_close_v2(db);
            aion_sqlite_mount_unpublish(m);
            return -1;
        }
        if (!aion_sqlite_query_single_i64_pragma(db, "PRAGMA synchronous;", &got_sync) || got_sync != want_sync_num) {
            char msg[192];
            snprintf(msg, sizeof(msg), "SQLite failed to enforce synchronous=%s (got %lld)", sync_sql, (long long)got_sync);
            aion_sqlite_set_tls_err(msg);
            sqlite3_close_v2(db);
            aion_sqlite_mount_unpublish(m);
            return -1;
        }
        // Probe schema_version and acquire the whole-file EXCLUSIVE lock immediately
        // so concurrent openers (same-process, cross-process, or stock sqlite3 CLI)
        // fail cleanly with ERR_BUSY and no -shm file is ever needed.
        int64_t sv = 0;
        if (!aion_sqlite_query_single_i64_pragma(db, "PRAGMA schema_version;", &sv)) {
            int base_rc = sqlite3_errcode(db) & 0xFF;
            aion_sqlite_set_tls_err(sqlite3_errmsg(db));
            sqlite3_close_v2(db);
            aion_sqlite_mount_unpublish(m);
            return (base_rc == SQLITE_BUSY || base_rc == SQLITE_LOCKED) ? -4 : -1;
        }
        rc = sqlite3_exec(db, "BEGIN EXCLUSIVE; COMMIT;", NULL, NULL, &errmsg);
        if (rc != SQLITE_OK) {
            int base_rc = rc & 0xFF;
            aion_sqlite_set_tls_err(errmsg ? errmsg : sqlite3_errmsg(db));
            if (errmsg) sqlite3_free(errmsg);
            sqlite3_close_v2(db);
            aion_sqlite_mount_unpublish(m);
            return (base_rc == SQLITE_BUSY || base_rc == SQLITE_LOCKED) ? -4 : -1;
        }
    } else {
        // Rollback-journal DELETE mode. If OpenInDirWithOptions(JOURNAL_DELETE) is opening
        // an existing WAL database, temporarily enter EXCLUSIVE locking_mode so SQLite
        // can open/checkpoint the WAL without -shm, switch back to DELETE, then release
        // EXCLUSIVE locking_mode back to NORMAL.
        char pragmas[320];
        if (from_opts && existing_is_wal) {
            snprintf(
                pragmas, sizeof(pragmas),
                "PRAGMA locking_mode = EXCLUSIVE; PRAGMA temp_store = MEMORY; PRAGMA foreign_keys = ON; PRAGMA synchronous = %s; PRAGMA journal_mode = DELETE;",
                sync_sql
            );
        } else {
            snprintf(
                pragmas, sizeof(pragmas),
                "PRAGMA temp_store = MEMORY; PRAGMA foreign_keys = ON; PRAGMA synchronous = %s; PRAGMA journal_mode = DELETE;",
                sync_sql
            );
        }
        rc = sqlite3_exec(db, pragmas, NULL, NULL, &errmsg);
        if (rc != SQLITE_OK) {
            int base_rc = rc & 0xFF;
            aion_sqlite_set_tls_err(errmsg ? errmsg : sqlite3_errmsg(db));
            if (errmsg) sqlite3_free(errmsg);
            sqlite3_close_v2(db);
            aion_sqlite_mount_unpublish(m);
            return (base_rc == SQLITE_BUSY || base_rc == SQLITE_LOCKED) ? -4 : -1;
        }
        char jmode[64] = "";
        if (!aion_sqlite_query_single_text_pragma(db, "PRAGMA journal_mode;", jmode, sizeof(jmode)) ||
            aion_sqlite_strcasecmp(jmode, "delete") != 0) {
            char msg[192];
            snprintf(msg, sizeof(msg), "SQLite failed to enforce rollback journal_mode=delete (got '%s')", jmode);
            aion_sqlite_set_tls_err(msg);
            sqlite3_close_v2(db);
            aion_sqlite_mount_unpublish(m);
            return -1;
        }
        if (from_opts && existing_is_wal) {
            rc = sqlite3_exec(db, "PRAGMA locking_mode = NORMAL; BEGIN IMMEDIATE; COMMIT;", NULL, NULL, &errmsg);
            if (rc != SQLITE_OK) {
                int base_rc = rc & 0xFF;
                aion_sqlite_set_tls_err(errmsg ? errmsg : sqlite3_errmsg(db));
                if (errmsg) sqlite3_free(errmsg);
                sqlite3_close_v2(db);
                aion_sqlite_mount_unpublish(m);
                return (base_rc == SQLITE_BUSY || base_rc == SQLITE_LOCKED) ? -4 : -1;
            }
            char lmode[64] = "";
            if (!aion_sqlite_query_single_text_pragma(db, "PRAGMA locking_mode;", lmode, sizeof(lmode)) ||
                aion_sqlite_strcasecmp(lmode, "normal") != 0) {
                char msg[192];
                snprintf(msg, sizeof(msg), "SQLite failed to restore locking_mode=normal after WAL conversion (got '%s')", lmode);
                aion_sqlite_set_tls_err(msg);
                sqlite3_close_v2(db);
                aion_sqlite_mount_unpublish(m);
                return -1;
            }
            __atomic_store_n(&m->allow_wal, 0, __ATOMIC_RELEASE);
        }
    }

    rc = sqlite3_set_authorizer(db, aion_sqlite_authorizer, NULL);
    if (rc != SQLITE_OK) {
        aion_sqlite_set_tls_err(sqlite3_errmsg(db));
        sqlite3_close_v2(db);
        aion_sqlite_mount_unpublish(m);
        return -1;
    }

    return aion_sqlite_publish_db(db, m);
}

static int64_t aion_sqlite_open_dir(AionCapDir d, AionStr rel) {
    return aion_sqlite_open_dir_common(d, rel, 0, 0, 0, 0);
}

static int64_t aion_sqlite_open_dir_ro(AionCapDir d, AionStr rel) {
    return aion_sqlite_open_dir_common(d, rel, 1, 0, 0, 0);
}

static int64_t aion_sqlite_open_dir_opts(AionCapDir d, AionStr rel, int64_t journal_mode, int64_t sync_mode) {
    return aion_sqlite_open_dir_common(d, rel, 0, journal_mode, sync_mode, 1);
}

// Returns 1 if (d, rel) is itself a SQLite companion path (*-journal, *-wal, *-shm,
// case-insensitive and ignoring trailing slashes), cannot be safely resolved inside d,
// has an accompanying rollback journal (<leaf>-journal), WAL (<leaf>-wal), or
// SHM (<leaf>-shm) file, or resolves to the same device+inode as any currently
// open on-disk SQLite database in this process, preventing SaveToDir from
// corrupting or clobbering it.
static int64_t aion_sqlite_is_open_target(AionCapDir d, AionStr rel) {
    // Reject SQLite companion filenames BEFORE dir_resolve_parent, which intentionally
    // rejects -journal/-wal/-shm leaves and would otherwise return pfd < 0.
    if (rel.data == NULL || rel.len <= 0 ||
        aion_sqlite_has_companion_suffix_len(rel.data, (size_t)rel.len)) {
        return 1;
    }

    char leaf[256] = "";
    char perr[128] = "";
    int pfd = aion_sqlite_dir_resolve_parent(d, rel, leaf, sizeof(leaf), perr, sizeof(perr));
    if (pfd < 0) return 1;

    if (aion_sqlite_has_companion_suffix_len(leaf, strlen(leaf))) {
        close(pfd);
        return 1;
    }

    static const char* const suffixes[3] = { "-journal", "-wal", "-shm" };
    for (int i = 0; i < 3; i++) {
        char comp_name[272];
        snprintf(comp_name, sizeof(comp_name), "%s%s", leaf, suffixes[i]);
        struct stat cst;
        if (fstatat(pfd, comp_name, &cst, AT_SYMLINK_NOFOLLOW) == 0) {
            close(pfd);
            return 1;
        }
    }

    struct stat st;
    int exists = (fstatat(pfd, leaf, &st, AT_SYMLINK_NOFOLLOW) == 0);
    close(pfd);
    if (!exists) return 0;
    int64_t match = 0;
    pthread_mutex_lock(&aion_sqlite_tbl_mu);
    for (int i = 0; i < AION_SQLITE_MAX_DBS; i++) {
        AionSqliteMount* m = aion_sqlite_mounts[i];
        if (m != NULL && !m->closing && m->has_dev_ino &&
            m->db_dev == st.st_dev && m->db_ino == st.st_ino) {
            match = 1;
            break;
        }
    }
    pthread_mutex_unlock(&aion_sqlite_tbl_mu);
    return match;
}

static int64_t aion_sqlite_set_busy_timeout(int64_t handle, int64_t ms) {
    if (ms < 0 || ms > INT32_MAX) {
        aion_sqlite_set_tls_err("busy timeout out of range");
        return -1;
    }
    AionSqliteDB* h = aion_sqlite_db_acquire(handle);
    if (!h) {
        aion_sqlite_set_tls_err("database is closed");
        return -1;
    }
    pthread_mutex_lock(&h->mu);
    int rc = sqlite3_busy_timeout(h->db, (int)ms);
    if (rc != SQLITE_OK) aion_sqlite_set_db_err(h, sqlite3_errmsg(h->db));
    pthread_mutex_unlock(&h->mu);
    aion_sqlite_db_release(h);
    return rc == SQLITE_OK ? 0 : -1;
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

static int64_t aion_sqlite_last_busy(int64_t handle) {
    AionSqliteDB* h = aion_sqlite_db_acquire(handle);
    if (!h) return 0;
    pthread_mutex_lock(&h->mu);
    int64_t b = h->last_busy ? 1 : 0;
    pthread_mutex_unlock(&h->mu);
    aion_sqlite_db_release(h);
    return b;
}

static AionSliceU8 aion_sqlite_serialize(int64_t handle) {
    AionSqliteDB* h = aion_sqlite_db_acquire(handle);
    if (!h) {
        aion_sqlite_set_tls_err("database is closed");
        return AionSliceU8_new(0);
    }
    pthread_mutex_lock(&h->mu);
    h->last_busy = 0;
    if (sqlite3_get_autocommit(h->db) == 0) {
        aion_sqlite_set_db_err(h, "cannot serialize SQLite database while a transaction is active; commit or rollback first");
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return AionSliceU8_new(0);
    }
    // Temporarily lift authorizer strictly inside h->mu for internal size check & backup/serialize.
    sqlite3_set_authorizer(h->db, NULL, NULL);

    // Check database size BEFORE allocating memory for the serialized copy.
    int64_t pcount = 0, psize = 0;
    int got_pcount = aion_sqlite_query_single_i64_pragma(h->db, "PRAGMA page_count;", &pcount);
    if (!got_pcount) {
        int ec = sqlite3_errcode(h->db) & 0xFF;
        if (ec == SQLITE_BUSY || ec == SQLITE_LOCKED) {
            h->last_busy = 1;
            aion_sqlite_set_db_err(h, sqlite3_errmsg(h->db));
            sqlite3_set_authorizer(h->db, aion_sqlite_authorizer, NULL);
            pthread_mutex_unlock(&h->mu);
            aion_sqlite_db_release(h);
            return AionSliceU8_new(0);
        }
    } else if (aion_sqlite_query_single_i64_pragma(h->db, "PRAGMA page_size;", &psize)) {
        if (pcount > 0 && psize > 0 && pcount > AION_SQLITE_MAX_SNAPSHOT_BYTES / psize) {
            sqlite3_set_authorizer(h->db, aion_sqlite_authorizer, NULL);
            aion_sqlite_set_db_err(h, "SQLite snapshot exceeds 256 MiB limit");
            pthread_mutex_unlock(&h->mu);
            aion_sqlite_db_release(h);
            return AionSliceU8_new(0);
        }
    }

    sqlite3_int64 sz = 0;
    unsigned char* raw = NULL;
    if (h->mount != NULL) {
        // For on-disk DBs, copy via sqlite3_backup into a temporary :memory: DB so any
        // disk read error fails loudly rather than silently producing zeroed pages.
        sqlite3* mem_db = NULL;
        int rc = sqlite3_open_v2(":memory:", &mem_db, SQLITE_OPEN_READWRITE | SQLITE_OPEN_MEMORY, NULL);
        if (rc != SQLITE_OK || mem_db == NULL) {
            aion_sqlite_set_db_err(h, mem_db ? sqlite3_errmsg(mem_db) : "failed to open temp memory db for serialize");
            if (mem_db) sqlite3_close_v2(mem_db);
            sqlite3_set_authorizer(h->db, aion_sqlite_authorizer, NULL);
            pthread_mutex_unlock(&h->mu);
            aion_sqlite_db_release(h);
            return AionSliceU8_new(0);
        }
        sqlite3_backup* bk = sqlite3_backup_init(mem_db, "main", h->db, "main");
        if (!bk) {
            int ec = sqlite3_errcode(mem_db) & 0xFF;
            if (ec == SQLITE_BUSY || ec == SQLITE_LOCKED) h->last_busy = 1;
            aion_sqlite_set_db_err(h, sqlite3_errmsg(mem_db));
            sqlite3_close_v2(mem_db);
            sqlite3_set_authorizer(h->db, aion_sqlite_authorizer, NULL);
            pthread_mutex_unlock(&h->mu);
            aion_sqlite_db_release(h);
            return AionSliceU8_new(0);
        }
        int step_rc = sqlite3_backup_step(bk, -1);
        int fin_rc = sqlite3_backup_finish(bk);
        if (step_rc != SQLITE_DONE || fin_rc != SQLITE_OK) {
            int sbase = step_rc & 0xFF;
            int fbase = fin_rc & 0xFF;
            if (sbase == SQLITE_BUSY || sbase == SQLITE_LOCKED || fbase == SQLITE_BUSY || fbase == SQLITE_LOCKED) {
                h->last_busy = 1;
            }
            aion_sqlite_set_db_err(h, sqlite3_errmsg(mem_db));
            sqlite3_close_v2(mem_db);
            sqlite3_set_authorizer(h->db, aion_sqlite_authorizer, NULL);
            pthread_mutex_unlock(&h->mu);
            aion_sqlite_db_release(h);
            return AionSliceU8_new(0);
        }
        raw = sqlite3_serialize(mem_db, "main", &sz, 0);
        if (!raw || sz <= 0) {
            const char* em = sqlite3_errmsg(mem_db);
            aion_sqlite_set_db_err(h, (em && em[0]) ? em : "sqlite3_serialize failed (database empty or uninitialized)");
        }
        sqlite3_close_v2(mem_db);
    } else {
        raw = sqlite3_serialize(h->db, "main", &sz, 0);
        if (!raw || sz <= 0) {
            const char* em = sqlite3_errmsg(h->db);
            aion_sqlite_set_db_err(h, (em && em[0]) ? em : "sqlite3_serialize failed (database empty or uninitialized)");
        }
    }
    sqlite3_set_authorizer(h->db, aion_sqlite_authorizer, NULL);

    if (!raw || sz <= 0) {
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
    // Normalize WAL format header bytes (18 & 19 == 2) to rollback-journal format (1)
    // on serialized snapshots so OpenBytes(db.Serialize()) round-trips cleanly.
    if (sz >= 100 && memcmp(raw, "SQLite format 3\0", 16) == 0 && (raw[18] == 2 || raw[19] == 2)) {
        raw[18] = 1;
        raw[19] = 1;
    }
    AionSliceU8 out = AionSliceU8_new((int64_t)sz);
    memcpy(out->data, raw, (size_t)sz);
    sqlite3_free(raw);
    pthread_mutex_unlock(&h->mu);
    aion_sqlite_db_release(h);
    return out;
}

static int64_t aion_sqlite_checkpoint(int64_t handle, int64_t mode) {
    aion_sqlite_tls_ckpt_log = 0;
    aion_sqlite_tls_ckpt_done = 0;
    AionSqliteDB* h = aion_sqlite_db_acquire(handle);
    if (!h) {
        aion_sqlite_set_tls_err("database is closed");
        return -1;
    }
    int ckpt_mode = SQLITE_CHECKPOINT_PASSIVE;
    switch (mode) {
    case 0: ckpt_mode = SQLITE_CHECKPOINT_PASSIVE; break;
    case 1: ckpt_mode = SQLITE_CHECKPOINT_FULL; break;
    case 2: ckpt_mode = SQLITE_CHECKPOINT_RESTART; break;
    case 3: ckpt_mode = SQLITE_CHECKPOINT_TRUNCATE; break;
    default:
        pthread_mutex_lock(&h->mu);
        aion_sqlite_set_db_err(h, "invalid SQLite checkpoint mode (expected 0=PASSIVE, 1=FULL, 2=RESTART, 3=TRUNCATE)");
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return -1;
    }
    pthread_mutex_lock(&h->mu);
    h->last_busy = 0;
    int n_log = 0;
    int n_ckpt = 0;
    int rc = sqlite3_wal_checkpoint_v2(h->db, "main", ckpt_mode, &n_log, &n_ckpt);
    aion_sqlite_tls_ckpt_log = (int64_t)n_log;
    aion_sqlite_tls_ckpt_done = (int64_t)n_ckpt;
    if (rc != SQLITE_OK) {
        int base_rc = rc & 0xFF;
        aion_sqlite_set_db_err(h, sqlite3_errmsg(h->db));
        if (base_rc == SQLITE_BUSY || base_rc == SQLITE_LOCKED) {
            h->last_busy = 1;
            pthread_mutex_unlock(&h->mu);
            aion_sqlite_db_release(h);
            return -2;
        }
        pthread_mutex_unlock(&h->mu);
        aion_sqlite_db_release(h);
        return -1;
    }
    pthread_mutex_unlock(&h->mu);
    aion_sqlite_db_release(h);
    return 0;
}

static int64_t aion_sqlite_checkpoint_log(void) {
    return aion_sqlite_tls_ckpt_log;
}

static int64_t aion_sqlite_checkpoint_done(void) {
    return aion_sqlite_tls_ckpt_done;
}

static AionStr aion_sqlite_pragma_summary(int64_t handle) {
    AionSqliteDB* h = aion_sqlite_db_acquire(handle);
    if (!h) return aion_str_lit("");
    pthread_mutex_lock(&h->mu);
    sqlite3_set_authorizer(h->db, NULL, NULL);
    char jmode[32] = "unknown";
    char lmode[32] = "unknown";
    int64_t sync_val = -1;
    int64_t autockpt = -1;
    (void)aion_sqlite_query_single_text_pragma(h->db, "PRAGMA journal_mode;", jmode, sizeof(jmode));
    (void)aion_sqlite_query_single_text_pragma(h->db, "PRAGMA locking_mode;", lmode, sizeof(lmode));
    (void)aion_sqlite_query_single_i64_pragma(h->db, "PRAGMA synchronous;", &sync_val);
    (void)aion_sqlite_query_single_i64_pragma(h->db, "PRAGMA wal_autocheckpoint;", &autockpt);
    sqlite3_set_authorizer(h->db, aion_sqlite_authorizer, NULL);
    pthread_mutex_unlock(&h->mu);
    aion_sqlite_db_release(h);
    char buf[256];
    int n = snprintf(
        buf, sizeof(buf),
        "journal_mode=%s locking_mode=%s synchronous=%lld wal_autocheckpoint=%lld",
        jmode, lmode, (long long)sync_val, (long long)autockpt
    );
    if (n <= 0) return aion_str_lit("");
    if (n >= (int)sizeof(buf)) n = (int)sizeof(buf) - 1;
    AionStr out = aion_str_alloc((int64_t)n);
    memcpy((char*)out.data, buf, (size_t)n);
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
        return (rc == SQLITE_BUSY || rc == SQLITE_LOCKED) ? -2 : -1;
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
        res = (rc == SQLITE_BUSY || rc == SQLITE_LOCKED) ? -2 : -1;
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
