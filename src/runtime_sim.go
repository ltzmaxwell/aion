package main

// Deterministic Discrete-Event Simulation Runtime (Phase 3: aionc sim / SimOS).
// Activated via `#define AION_SIM_MODE 1`. Replaces live POSIX TCP, wall-clock,
// filesystem Dir, OS PRNG, and pthread scheduling with a 100% deterministic
// single-runner lockstep simulator + configurable fault injector + trace recorder.
const aionCSimRuntime = `
#ifdef AION_SIM_MODE

#define SIM_MAX_FIBERS   128
#define SIM_MAX_SOCKS    1024
#define SIM_MAX_PACKETS  4096
#define SIM_MAX_ACCEPTQ  64
#define SIM_MAX_RECVQ    128
#define SIM_MAX_VFS      512
#define SIM_MAX_MASK     4096

enum {
    SIM_FREE = 0,
    SIM_RUNNABLE = 1,
    SIM_SLEEPING = 2,
    SIM_WAIT_ACCEPT = 3,
    SIM_WAIT_READ = 4,
    SIM_WAIT_JOIN = 5,
    SIM_DONE = 6
};

typedef struct {
    int state;
    int started;
    int64_t wake_ms;
    int64_t wait_fd;
    int wait_fid;
    int64_t (*fn)(void*);
    void* env;
    void (*dec)(void*);
    int64_t result;
    pthread_t tid;
    pthread_cond_t cv;
} SimFiber;

typedef struct {
    uint8_t* data;
    int64_t len;
} SimChunk;

typedef struct {
    int in_use;
    int is_listener;
    int closed;
    int64_t port;
    int peer_idx;
    int64_t timeout_ms;
    int accept_q[SIM_MAX_ACCEPTQ];
    int accept_head, accept_tail, accept_cnt;
    SimChunk recv_q[SIM_MAX_RECVQ];
    int recv_head, recv_tail, recv_cnt;
} SimSock;

typedef struct {
    int in_use;
    int dst_idx;
    uint8_t* data;
    int64_t len;
    int64_t deliver_ms;
} SimPacket;

typedef struct {
    char* path;
    uint8_t* data;
    int64_t len;
} SimVfsFile;

static pthread_mutex_t sim_mu = PTHREAD_MUTEX_INITIALIZER;
static SimFiber sim_fibers[SIM_MAX_FIBERS];
static int sim_current_fid = 0;
static int sim_rr_cursor = 0;
static _Thread_local int sim_tls_fid = 0;

static uint64_t sim_rng_state = 1;
static int64_t sim_now_ms = 1000;
static int64_t sim_drop_bps = 0;
static int64_t sim_delay_min_ms = 1;
static int64_t sim_delay_max_ms = 5;
static int sim_partition_enabled = 0;
static int sim_crash_wal_enabled = 0;
static int64_t sim_fault_seq = 0;
static int64_t sim_next_port = 20000;
static FILE* sim_trace_fp = NULL;

static int sim_has_fault_mask = 0;
static int64_t sim_fault_mask[SIM_MAX_MASK];
static int sim_fault_mask_len = 0;

static SimSock sim_socks[SIM_MAX_SOCKS];
static SimPacket sim_packets[SIM_MAX_PACKETS];
static SimVfsFile sim_vfs[SIM_MAX_VFS];
static int sim_vfs_count = 0;

static uint64_t sim_rng_next_locked(void) {
    uint64_t z = (sim_rng_state += 0x9e3779b97f4a7c15ULL);
    z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9ULL;
    z = (z ^ (z >> 27)) * 0x94d049bb133111ebULL;
    return z ^ (z >> 31);
}

static int sim_fault_mask_allows_locked(int64_t seq) {
    if (!sim_has_fault_mask) return 1;
    for (int i = 0; i < sim_fault_mask_len; i++) {
        if (sim_fault_mask[i] == seq) return 1;
    }
    return 0;
}

static void sim_log_fault_locked(int64_t seq, const char* kind, const char* target) {
    if (!sim_trace_fp) return;
    fprintf(sim_trace_fp, "{\"seq\":%lld,\"tick\":%lld,\"kind\":\"%s\",\"target\":\"%s\"}\n",
        (long long)seq, (long long)sim_now_ms, kind ? kind : "", target ? target : "");
    fflush(sim_trace_fp);
}

static int sim_fault_roll_locked(const char* kind, const char* target, int64_t bps) {
    if (bps <= 0) return 0;
    int64_t r = (int64_t)(sim_rng_next_locked() % 10000ULL);
    int64_t seq = sim_fault_seq++;
    if (r < bps) {
        if (sim_fault_mask_allows_locked(seq)) {
            sim_log_fault_locked(seq, kind, target);
            return 1;
        }
    }
    return 0;
}

static void sim_load_fault_file(const char* path) {
    FILE* f = fopen(path, "rb");
    if (!f) return;
    sim_has_fault_mask = 1;
    sim_fault_mask_len = 0;
    int c;
    int in_num = 0;
    int64_t val = 0;
    while ((c = fgetc(f)) != EOF) {
        if (c >= '0' && c <= '9') {
            in_num = 1;
            val = val * 10 + (c - '0');
        } else if (in_num) {
            if (sim_fault_mask_len < SIM_MAX_MASK) {
                sim_fault_mask[sim_fault_mask_len++] = val;
            }
            in_num = 0;
            val = 0;
        }
    }
    if (in_num && sim_fault_mask_len < SIM_MAX_MASK) {
        sim_fault_mask[sim_fault_mask_len++] = val;
    }
    fclose(f);
}

static void sim_init(void) {
    memset(sim_fibers, 0, sizeof(sim_fibers));
    memset(sim_socks, 0, sizeof(sim_socks));
    memset(sim_packets, 0, sizeof(sim_packets));
    memset(sim_vfs, 0, sizeof(sim_vfs));
    sim_vfs_count = 0;
    sim_now_ms = 1000;
    sim_fault_seq = 0;
    sim_next_port = 20000;
    sim_current_fid = 0;
    sim_rr_cursor = 0;
    sim_tls_fid = 0;

    const char* s_seed = getenv("AION_SIM_SEED");
    uint64_t seed = (s_seed && *s_seed) ? (uint64_t)strtoull(s_seed, NULL, 10) : 1ULL;
    if (seed == 0) seed = 0x9e3779b97f4a7c15ULL;
    sim_rng_state = seed;

    const char* s_drop = getenv("AION_SIM_DROP_BPS");
    if (s_drop && *s_drop) sim_drop_bps = strtoll(s_drop, NULL, 10);
    const char* s_dmin = getenv("AION_SIM_DELAY_MIN_MS");
    if (s_dmin && *s_dmin) sim_delay_min_ms = strtoll(s_dmin, NULL, 10);
    const char* s_dmax = getenv("AION_SIM_DELAY_MAX_MS");
    if (s_dmax && *s_dmax) sim_delay_max_ms = strtoll(s_dmax, NULL, 10);
    if (sim_delay_max_ms < sim_delay_min_ms) sim_delay_max_ms = sim_delay_min_ms;
    const char* s_part = getenv("AION_SIM_PARTITION");
    if (s_part && *s_part) sim_partition_enabled = atoi(s_part);
    const char* s_wal = getenv("AION_SIM_CRASH_WAL");
    if (s_wal && *s_wal) sim_crash_wal_enabled = atoi(s_wal);
    const char* s_trace = getenv("AION_SIM_TRACE_OUT");
    if (s_trace && *s_trace) sim_trace_fp = fopen(s_trace, "wb");
    const char* s_ff = getenv("AION_SIM_FAULT_FILE");
    if (s_ff && *s_ff) sim_load_fault_file(s_ff);

    sim_fibers[0].state = SIM_RUNNABLE;
    sim_fibers[0].started = 1;
    pthread_cond_init(&sim_fibers[0].cv, NULL);
}

static void sim_shutdown(void) {
    pthread_mutex_lock(&sim_mu);
    for (int i = 0; i < SIM_MAX_PACKETS; i++) {
        if (sim_packets[i].in_use) {
            free(sim_packets[i].data);
            sim_packets[i].data = NULL;
            sim_packets[i].in_use = 0;
        }
    }
    for (int i = 0; i < SIM_MAX_SOCKS; i++) {
        if (sim_socks[i].in_use) {
            while (sim_socks[i].recv_cnt > 0) {
                free(sim_socks[i].recv_q[sim_socks[i].recv_head].data);
                sim_socks[i].recv_head = (sim_socks[i].recv_head + 1) % SIM_MAX_RECVQ;
                sim_socks[i].recv_cnt--;
            }
            sim_socks[i].in_use = 0;
        }
    }
    for (int i = 0; i < sim_vfs_count; i++) {
        free(sim_vfs[i].path);
        free(sim_vfs[i].data);
    }
    sim_vfs_count = 0;
    if (sim_trace_fp) {
        fclose(sim_trace_fp);
        sim_trace_fp = NULL;
    }
    pthread_mutex_unlock(&sim_mu);
}

static void sim_deliver_due_packets_locked(void) {
    for (int i = 0; i < SIM_MAX_PACKETS; i++) {
        if (!sim_packets[i].in_use || sim_packets[i].deliver_ms > sim_now_ms) continue;
        int dst = sim_packets[i].dst_idx;
        if (dst >= 0 && dst < SIM_MAX_SOCKS && sim_socks[dst].in_use && !sim_socks[dst].closed &&
            sim_socks[dst].recv_cnt < SIM_MAX_RECVQ) {
            sim_socks[dst].recv_q[sim_socks[dst].recv_tail] = (SimChunk){ sim_packets[i].data, sim_packets[i].len };
            sim_socks[dst].recv_tail = (sim_socks[dst].recv_tail + 1) % SIM_MAX_RECVQ;
            sim_socks[dst].recv_cnt++;
            sim_packets[i].data = NULL;
            for (int f = 0; f < SIM_MAX_FIBERS; f++) {
                if (sim_fibers[f].state == SIM_WAIT_READ && sim_fibers[f].wait_fd == (int64_t)(dst + 1000)) {
                    sim_fibers[f].state = SIM_RUNNABLE;
                }
            }
        } else {
            free(sim_packets[i].data);
            sim_packets[i].data = NULL;
        }
        sim_packets[i].in_use = 0;
    }
}

static void sim_wake_expired_locked(void) {
    for (int f = 0; f < SIM_MAX_FIBERS; f++) {
        int st = sim_fibers[f].state;
        if ((st == SIM_SLEEPING || st == SIM_WAIT_ACCEPT || st == SIM_WAIT_READ) &&
            sim_fibers[f].wake_ms <= sim_now_ms) {
            sim_fibers[f].state = SIM_RUNNABLE;
        }
    }
}

static int sim_pick_next_locked(void) {
    for (;;) {
        sim_deliver_due_packets_locked();
        sim_wake_expired_locked();

        // Fair deterministic round-robin scan across runnable fibers.
        for (int off = 1; off <= SIM_MAX_FIBERS; off++) {
            int f = (sim_rr_cursor + off) % SIM_MAX_FIBERS;
            if (sim_fibers[f].state == SIM_RUNNABLE) {
                sim_rr_cursor = f;
                return f;
            }
        }

        // No fiber currently runnable -> advance virtual clock to earliest pending event!
        int64_t next_t = -1;
        for (int i = 0; i < SIM_MAX_PACKETS; i++) {
            if (sim_packets[i].in_use) {
                if (next_t < 0 || sim_packets[i].deliver_ms < next_t) {
                    next_t = sim_packets[i].deliver_ms;
                }
            }
        }
        for (int f = 0; f < SIM_MAX_FIBERS; f++) {
            int st = sim_fibers[f].state;
            if (st == SIM_SLEEPING || st == SIM_WAIT_ACCEPT || st == SIM_WAIT_READ) {
                if (next_t < 0 || sim_fibers[f].wake_ms < next_t) {
                    next_t = sim_fibers[f].wake_ms;
                }
            }
        }
        if (next_t >= 0) {
            if (next_t > sim_now_ms) sim_now_ms = next_t;
            continue;
        }
        // Check if any non-done fibers remain (true deadlock).
        int alive = 0;
        for (int f = 0; f < SIM_MAX_FIBERS; f++) {
            if (sim_fibers[f].state != SIM_FREE && sim_fibers[f].state != SIM_DONE) alive++;
        }
        if (alive > 0) {
            fprintf(stderr, "aion sim: deadlock detected at tick %lld ms (%d blocked fibers)\n",
                (long long)sim_now_ms, alive);
            exit(97);
        }
        return -1;
    }
}

static void sim_yield_locked(void) {
    int self = sim_tls_fid;
    int next = sim_pick_next_locked();
    if (next < 0) return;
    sim_current_fid = next;
    if (next != self) {
        pthread_cond_signal(&sim_fibers[next].cv);
        while (sim_current_fid != self) {
            pthread_cond_wait(&sim_fibers[self].cv, &sim_mu);
        }
    }
}

static int64_t aion_time_ms(void) {
    pthread_mutex_lock(&sim_mu);
    int64_t t = sim_now_ms;
    pthread_mutex_unlock(&sim_mu);
    return t;
}

static int64_t aion_sleep_ms(int64_t ms) {
    if (ms < 0) ms = 0;
    pthread_mutex_lock(&sim_mu);
    int self = sim_tls_fid;
    sim_fibers[self].wake_ms = sim_now_ms + ms;
    sim_fibers[self].state = (ms == 0) ? SIM_RUNNABLE : SIM_SLEEPING;
    sim_yield_locked();
    pthread_mutex_unlock(&sim_mu);
    return 0;
}

static void* sim_fiber_trampoline(void* raw) {
    int fid = (int)(intptr_t)raw;
    sim_tls_fid = fid;
    pthread_mutex_lock(&sim_mu);
    sim_fibers[fid].started = 1;
    pthread_cond_signal(&sim_fibers[0].cv);
    while (sim_current_fid != fid) {
        pthread_cond_wait(&sim_fibers[fid].cv, &sim_mu);
    }
    int64_t (*fn)(void*) = sim_fibers[fid].fn;
    void* env = sim_fibers[fid].env;
    void (*dec)(void*) = sim_fibers[fid].dec;
    pthread_mutex_unlock(&sim_mu);

    int64_t res = fn(env);
    if (env != NULL && dec != NULL) {
        dec(env);
    }

    pthread_mutex_lock(&sim_mu);
    sim_fibers[fid].result = res;
    sim_fibers[fid].state = SIM_DONE;
    for (int f = 0; f < SIM_MAX_FIBERS; f++) {
        if (sim_fibers[f].state == SIM_WAIT_JOIN && sim_fibers[f].wait_fid == fid) {
            sim_fibers[f].state = SIM_RUNNABLE;
        }
    }
    int next = sim_pick_next_locked();
    if (next >= 0) {
        sim_current_fid = next;
        pthread_cond_signal(&sim_fibers[next].cv);
    }
    pthread_mutex_unlock(&sim_mu);
    return NULL;
}

static int64_t aion_thread_spawn(int64_t (*fn)(void*), void* env, void (*inc)(void*), void (*dec)(void*)) {
    pthread_mutex_lock(&sim_mu);
    int slot = -1;
    for (int f = 1; f < SIM_MAX_FIBERS; f++) {
        if (sim_fibers[f].state == SIM_FREE) {
            slot = f;
            break;
        }
    }
    if (slot < 0) {
        pthread_mutex_unlock(&sim_mu);
        aion_fail("aion sim: exceeded SIM_MAX_FIBERS");
    }
    if (env != NULL && inc != NULL) inc(env);
    memset(&sim_fibers[slot], 0, sizeof(SimFiber));
    sim_fibers[slot].state = SIM_RUNNABLE;
    sim_fibers[slot].fn = fn;
    sim_fibers[slot].env = env;
    sim_fibers[slot].dec = dec;
    pthread_cond_init(&sim_fibers[slot].cv, NULL);
    if (pthread_create(&sim_fibers[slot].tid, NULL, sim_fiber_trampoline, (void*)(intptr_t)slot) != 0) {
        sim_fibers[slot].state = SIM_FREE;
        pthread_mutex_unlock(&sim_mu);
        if (env != NULL && dec != NULL) dec(env);
        return 0;
    }
    while (!sim_fibers[slot].started) {
        pthread_cond_wait(&sim_fibers[0].cv, &sim_mu);
    }
    pthread_mutex_unlock(&sim_mu);
    return (int64_t)slot;
}

static int64_t aion_thread_join(int64_t handle) {
    int fid = (int)handle;
    if (fid <= 0 || fid >= SIM_MAX_FIBERS) return -1;
    pthread_mutex_lock(&sim_mu);
    int self = sim_tls_fid;
    while (sim_fibers[fid].state != SIM_DONE && sim_fibers[fid].state != SIM_FREE) {
        sim_fibers[self].state = SIM_WAIT_JOIN;
        sim_fibers[self].wait_fid = fid;
        sim_yield_locked();
    }
    pthread_t tid = sim_fibers[fid].tid;
    int64_t res = sim_fibers[fid].result;
    pthread_mutex_unlock(&sim_mu);

    pthread_join(tid, NULL);

    pthread_mutex_lock(&sim_mu);
    pthread_cond_destroy(&sim_fibers[fid].cv);
    sim_fibers[fid].state = SIM_FREE;
    pthread_mutex_unlock(&sim_mu);
    return res;
}

// Deterministic SimRand & SimCSPRNG
static inline AionCapRand aion_cap_os_rand(AionCapOS os) {
    pthread_mutex_lock(&sim_mu);
    int64_t s = (int64_t)sim_rng_next_locked();
    pthread_mutex_unlock(&sim_mu);
    return aion_cap_os_rand_seeded(os, s);
}

static AionSliceU8 aion_csprng_bytes(int64_t n) {
    if (n <= 0) return AionSliceU8_new(0);
    AionSliceU8 out = AionSliceU8_new(n);
    pthread_mutex_lock(&sim_mu);
    for (int64_t i = 0; i < n; i++) {
        out->data[i] = (uint8_t)(sim_rng_next_locked() & 0xffULL);
    }
    pthread_mutex_unlock(&sim_mu);
    return out;
}

// Deterministic SimNet
static int64_t aion_flush_stdout(void) {
    fflush(stdout);
    return 0;
}

static int sim_has_inflight_for_locked(int dst_idx);

static void sim_gc_closed_socks_locked(void) {
    for (int i = 0; i < SIM_MAX_SOCKS; i++) {
        if (!sim_socks[i].in_use || !sim_socks[i].closed) continue;
        if (sim_socks[i].is_listener) {
            if (sim_socks[i].accept_cnt == 0) {
                sim_socks[i].in_use = 0;
            }
            continue;
        }
        int peer = sim_socks[i].peer_idx;
        int peer_gone = (peer < 0 || peer >= SIM_MAX_SOCKS || !sim_socks[peer].in_use || sim_socks[peer].closed);
        if (peer_gone && !sim_has_inflight_for_locked(i)) {
            while (sim_socks[i].recv_cnt > 0) {
                free(sim_socks[i].recv_q[sim_socks[i].recv_head].data);
                sim_socks[i].recv_head = (sim_socks[i].recv_head + 1) % SIM_MAX_RECVQ;
                sim_socks[i].recv_cnt--;
            }
            sim_socks[i].in_use = 0;
        }
    }
}

static int sim_alloc_sock_locked(void) {
    for (int pass = 0; pass < 2; pass++) {
        for (int i = 0; i < SIM_MAX_SOCKS; i++) {
            if (!sim_socks[i].in_use) {
                memset(&sim_socks[i], 0, sizeof(SimSock));
                sim_socks[i].in_use = 1;
                sim_socks[i].peer_idx = -1;
                sim_socks[i].timeout_ms = 60000;
                return i;
            }
        }
        sim_gc_closed_socks_locked();
    }
    return -1;
}

static int sim_has_inflight_for_locked(int dst_idx) {
    for (int i = 0; i < SIM_MAX_PACKETS; i++) {
        if (sim_packets[i].in_use && sim_packets[i].dst_idx == dst_idx) {
            return 1;
        }
    }
    return 0;
}

static int64_t aion_tcp_listen(int64_t port) {
    pthread_mutex_lock(&sim_mu);
    if (port == 0) port = sim_next_port++;
    int idx = sim_alloc_sock_locked();
    if (idx < 0) {
        pthread_mutex_unlock(&sim_mu);
        return -1;
    }
    sim_socks[idx].is_listener = 1;
    sim_socks[idx].port = port;
    pthread_mutex_unlock(&sim_mu);
    return (int64_t)(idx + 1000);
}

static int64_t aion_tcp_port(int64_t fd) {
    int idx = (int)(fd - 1000);
    if (idx < 0 || idx >= SIM_MAX_SOCKS) return -1;
    pthread_mutex_lock(&sim_mu);
    int64_t p = sim_socks[idx].in_use ? sim_socks[idx].port : -1;
    pthread_mutex_unlock(&sim_mu);
    return p;
}

static int64_t aion_tcp_accept_timeout(int64_t fd, int64_t ms) {
    int idx = (int)(fd - 1000);
    if (idx < 0 || idx >= SIM_MAX_SOCKS) return -1;
    pthread_mutex_lock(&sim_mu);
    int self = sim_tls_fid;
    int64_t deadline = sim_now_ms + (ms > 0 ? ms : 1);
    while (sim_socks[idx].in_use && !sim_socks[idx].closed && sim_socks[idx].accept_cnt == 0) {
        if (sim_now_ms >= deadline) {
            pthread_mutex_unlock(&sim_mu);
            return -1;
        }
        sim_fibers[self].state = SIM_WAIT_ACCEPT;
        sim_fibers[self].wait_fd = fd;
        sim_fibers[self].wake_ms = deadline;
        sim_yield_locked();
    }
    int cfd = -1;
    if (sim_socks[idx].in_use && sim_socks[idx].accept_cnt > 0) {
        cfd = sim_socks[idx].accept_q[sim_socks[idx].accept_head];
        sim_socks[idx].accept_head = (sim_socks[idx].accept_head + 1) % SIM_MAX_ACCEPTQ;
        sim_socks[idx].accept_cnt--;
    }
    pthread_mutex_unlock(&sim_mu);
    return (int64_t)cfd;
}

static int64_t aion_tcp_accept(int64_t fd) {
    return aion_tcp_accept_timeout(fd, 60000);
}

static int64_t aion_tcp_connect(AionStr host, int64_t port) {
    (void)host;
    pthread_mutex_lock(&sim_mu);
    int lidx = -1;
    for (int i = 0; i < SIM_MAX_SOCKS; i++) {
        if (sim_socks[i].in_use && sim_socks[i].is_listener && !sim_socks[i].closed && sim_socks[i].port == port) {
            lidx = i;
            break;
        }
    }
    if (lidx < 0 || sim_socks[lidx].accept_cnt >= SIM_MAX_ACCEPTQ) {
        pthread_mutex_unlock(&sim_mu);
        return -1;
    }
    int cidx = sim_alloc_sock_locked();
    int sidx = sim_alloc_sock_locked();
    if (cidx < 0 || sidx < 0) {
        if (cidx >= 0) sim_socks[cidx].in_use = 0;
        if (sidx >= 0) sim_socks[sidx].in_use = 0;
        pthread_mutex_unlock(&sim_mu);
        return -1;
    }
    sim_socks[cidx].peer_idx = sidx;
    sim_socks[cidx].port = port;
    sim_socks[sidx].peer_idx = cidx;
    sim_socks[sidx].port = port;

    sim_socks[lidx].accept_q[sim_socks[lidx].accept_tail] = sidx + 1000;
    sim_socks[lidx].accept_tail = (sim_socks[lidx].accept_tail + 1) % SIM_MAX_ACCEPTQ;
    sim_socks[lidx].accept_cnt++;
    for (int f = 0; f < SIM_MAX_FIBERS; f++) {
        if (sim_fibers[f].state == SIM_WAIT_ACCEPT && sim_fibers[f].wait_fd == (int64_t)(lidx + 1000)) {
            sim_fibers[f].state = SIM_RUNNABLE;
        }
    }
    sim_fibers[sim_tls_fid].state = SIM_RUNNABLE;
    sim_yield_locked();
    pthread_mutex_unlock(&sim_mu);
    return (int64_t)(cidx + 1000);
}

static int64_t aion_tcp_set_timeout(int64_t fd, int64_t ms) {
    int idx = (int)(fd - 1000);
    if (idx < 0 || idx >= SIM_MAX_SOCKS) return -1;
    pthread_mutex_lock(&sim_mu);
    if (sim_socks[idx].in_use) sim_socks[idx].timeout_ms = ms > 0 ? ms : 1;
    pthread_mutex_unlock(&sim_mu);
    return 0;
}

static int64_t aion_tcp_write(int64_t fd, AionStr data) {
    int idx = (int)(fd - 1000);
    if (idx < 0 || idx >= SIM_MAX_SOCKS) return -1;
    pthread_mutex_lock(&sim_mu);
    if (!sim_socks[idx].in_use || sim_socks[idx].closed) {
        pthread_mutex_unlock(&sim_mu);
        return -1;
    }
    int peer = sim_socks[idx].peer_idx;
    if (peer < 0 || !sim_socks[peer].in_use || sim_socks[peer].closed) {
        pthread_mutex_unlock(&sim_mu);
        return -1;
    }

    char tgt[64];
    snprintf(tgt, sizeof(tgt), "port:%lld", (long long)sim_socks[idx].port);

    // Fault 1: deterministic partition window drop
    int dropped = 0;
    if (sim_partition_enabled) {
        // Partition window during ticks [1020..1180)
        if (sim_now_ms >= 1020 && sim_now_ms < 1180) {
            if (sim_fault_roll_locked("partition_drop", tgt, 5000)) {
                dropped = 1;
            }
        }
    }
    // Fault 2: random packet drop
    if (!dropped && sim_drop_bps > 0) {
        if (sim_fault_roll_locked("packet_drop", tgt, sim_drop_bps)) {
            dropped = 1;
        }
    }

    if (!dropped && data.len > 0) {
        int slot = -1;
        for (int i = 0; i < SIM_MAX_PACKETS; i++) {
            if (!sim_packets[i].in_use) { slot = i; break; }
        }
        if (slot >= 0) {
            uint8_t* copy = (uint8_t*)malloc((size_t)data.len);
            memcpy(copy, data.data, (size_t)data.len);
            int64_t span = sim_delay_max_ms - sim_delay_min_ms + 1;
            int64_t delay = sim_delay_min_ms + (span > 1 ? (int64_t)(sim_rng_next_locked() % (uint64_t)span) : 0);
            sim_packets[slot] = (SimPacket){ 1, peer, copy, data.len, sim_now_ms + delay };
        }
    }

    sim_fibers[sim_tls_fid].state = SIM_RUNNABLE;
    sim_yield_locked();
    pthread_mutex_unlock(&sim_mu);
    return data.len;
}

static AionStr aion_tcp_read(int64_t fd, int64_t max_bytes) {
    int idx = (int)(fd - 1000);
    if (idx < 0 || idx >= SIM_MAX_SOCKS) return aion_str_lit("");
    if (max_bytes <= 0) max_bytes = 65536;
    pthread_mutex_lock(&sim_mu);
    sim_deliver_due_packets_locked();
    int self = sim_tls_fid;
    int64_t deadline = sim_now_ms + sim_socks[idx].timeout_ms;
    while (sim_socks[idx].in_use && sim_socks[idx].recv_cnt == 0) {
        int peer = sim_socks[idx].peer_idx;
        if (sim_socks[idx].closed) break;
        if ((peer < 0 || !sim_socks[peer].in_use || sim_socks[peer].closed) && !sim_has_inflight_for_locked(idx)) {
            break;
        }
        if (sim_now_ms >= deadline) break;
        sim_fibers[self].state = SIM_WAIT_READ;
        sim_fibers[self].wait_fd = fd;
        sim_fibers[self].wake_ms = deadline;
        sim_yield_locked();
        sim_deliver_due_packets_locked();
    }
    if (!sim_socks[idx].in_use || sim_socks[idx].recv_cnt == 0) {
        pthread_mutex_unlock(&sim_mu);
        return aion_str_lit("");
    }
    SimChunk ch = sim_socks[idx].recv_q[sim_socks[idx].recv_head];
    sim_socks[idx].recv_head = (sim_socks[idx].recv_head + 1) % SIM_MAX_RECVQ;
    sim_socks[idx].recv_cnt--;
    pthread_mutex_unlock(&sim_mu);

    int64_t n = ch.len < max_bytes ? ch.len : max_bytes;
    AionStr out = aion_str_alloc(n);
    if (n > 0) memcpy((char*)out.data, ch.data, (size_t)n);
    free(ch.data);
    return out;
}

static int64_t aion_tcp_close(int64_t fd) {
    int idx = (int)(fd - 1000);
    if (idx < 0 || idx >= SIM_MAX_SOCKS) return 0;
    pthread_mutex_lock(&sim_mu);
    if (sim_socks[idx].in_use) {
        sim_socks[idx].closed = 1;
        int peer = sim_socks[idx].peer_idx;
        if (peer >= 0 && peer < SIM_MAX_SOCKS && sim_socks[peer].in_use) {
            for (int f = 0; f < SIM_MAX_FIBERS; f++) {
                if (sim_fibers[f].state == SIM_WAIT_READ && sim_fibers[f].wait_fd == (int64_t)(peer + 1000)) {
                    sim_fibers[f].state = SIM_RUNNABLE;
                }
            }
        }
    }
    pthread_mutex_unlock(&sim_mu);
    return 0;
}

// Deterministic In-Memory SimDir (VFS + Optional Torn-Tail WAL Crash Faults)
static int sim_vfs_find_locked(const char* path) {
    for (int i = 0; i < sim_vfs_count; i++) {
        if (strcmp(sim_vfs[i].path, path) == 0) return i;
    }
    return -1;
}

static AionStr aion_cap_dir_read_str(AionCapDir d, AionStr rel) {
    AionStr full = aion_cap_dir_join_safe(d, rel);
    pthread_mutex_lock(&sim_mu);
    int idx = sim_vfs_find_locked(full.data);
    AionStr out = aion_str_lit("");
    if (idx >= 0 && sim_vfs[idx].len > 0) {
        out = aion_str_alloc(sim_vfs[idx].len);
        memcpy((char*)out.data, sim_vfs[idx].data, (size_t)sim_vfs[idx].len);
    }
    pthread_mutex_unlock(&sim_mu);
    aion_str_dec(full);
    return out;
}

static int64_t aion_cap_dir_write_raw(AionCapDir d, AionStr rel, const uint8_t* ptr, int64_t len) {
    aion_cap_dir_check(d);
    if (d->readonly) aion_fail("sandbox violation: read-only Dir");
    AionStr full = aion_cap_dir_join_safe(d, rel);
    pthread_mutex_lock(&sim_mu);
    int64_t wlen = len;
    if (sim_crash_wal_enabled && wlen > 4 && strstr(full.data, "wal") != NULL) {
        if (sim_fault_roll_locked("wal_torn_write", full.data, 1500)) {
            int64_t cut = 1 + (int64_t)(sim_rng_next_locked() % (uint64_t)(wlen / 2));
            wlen -= cut;
        }
    }
    int idx = sim_vfs_find_locked(full.data);
    if (idx < 0) {
        if (sim_vfs_count >= SIM_MAX_VFS) {
            pthread_mutex_unlock(&sim_mu);
            aion_str_dec(full);
            return -1;
        }
        idx = sim_vfs_count++;
        sim_vfs[idx].path = strdup(full.data);
        sim_vfs[idx].data = NULL;
        sim_vfs[idx].len = 0;
    }
    free(sim_vfs[idx].data);
    sim_vfs[idx].data = wlen > 0 ? (uint8_t*)malloc((size_t)wlen) : NULL;
    if (wlen > 0) memcpy(sim_vfs[idx].data, ptr, (size_t)wlen);
    sim_vfs[idx].len = wlen;
    pthread_mutex_unlock(&sim_mu);
    aion_str_dec(full);
    return 0;
}

static int64_t aion_cap_dir_write_str(AionCapDir d, AionStr rel, AionStr data) {
    return aion_cap_dir_write_raw(d, rel, (const uint8_t*)data.data, data.len);
}

static int64_t aion_cap_dir_write_bytes(AionCapDir d, AionStr rel, AionSliceU8 data) {
    if (data == NULL) return -1;
    return aion_cap_dir_write_raw(d, rel, data->data, data->len);
}

static AionSliceU8 aion_cap_dir_read_bytes(AionCapDir d, AionStr rel) {
    AionStr full = aion_cap_dir_join_safe(d, rel);
    pthread_mutex_lock(&sim_mu);
    int idx = sim_vfs_find_locked(full.data);
    AionSliceU8 out = AionSliceU8_new(0);
    if (idx >= 0 && sim_vfs[idx].len > 0) {
        AionSliceU8_dec(out);
        out = AionSliceU8_new(sim_vfs[idx].len);
        memcpy(out->data, sim_vfs[idx].data, (size_t)sim_vfs[idx].len);
    }
    pthread_mutex_unlock(&sim_mu);
    aion_str_dec(full);
    return out;
}

static AionSliceU8 aion_cap_dir_read_range(AionCapDir d, AionStr rel, int64_t offset, int64_t count) {
    if (offset < 0 || count <= 0) return AionSliceU8_new(0);
    AionStr full = aion_cap_dir_join_safe(d, rel);
    pthread_mutex_lock(&sim_mu);
    int idx = sim_vfs_find_locked(full.data);
    AionSliceU8 out = AionSliceU8_new(0);
    if (idx >= 0 && offset < sim_vfs[idx].len) {
        int64_t avail = sim_vfs[idx].len - offset;
        int64_t n = count < avail ? count : avail;
        if (n > 0) {
            AionSliceU8_dec(out);
            out = AionSliceU8_new(n);
            memcpy(out->data, sim_vfs[idx].data + offset, (size_t)n);
        }
    }
    pthread_mutex_unlock(&sim_mu);
    aion_str_dec(full);
    return out;
}

static int64_t aion_cap_dir_file_size(AionCapDir d, AionStr rel) {
    AionStr full = aion_cap_dir_join_safe(d, rel);
    pthread_mutex_lock(&sim_mu);
    int idx = sim_vfs_find_locked(full.data);
    int64_t sz = (idx >= 0) ? sim_vfs[idx].len : -1;
    pthread_mutex_unlock(&sim_mu);
    aion_str_dec(full);
    return sz;
}

static int64_t aion_cap_dir_exists(AionCapDir d, AionStr rel) {
    return aion_cap_dir_file_size(d, rel) >= 0 ? 1 : 0;
}

static AionCapDir aion_cap_dir_sub(AionCapDir d, AionStr rel) {
    aion_cap_dir_check(d);
    AionStr full = aion_cap_dir_join_safe(d, rel);
    return aion_cap_dir_alloc(full, d->readonly, -1);
}

static AionSliceStr aion_cap_dir_list_prefix(const char* prefix) {
    AionSliceStr out = AionSliceStr_new(0);
    size_t plen = strlen(prefix);
    pthread_mutex_lock(&sim_mu);
    for (int i = 0; i < sim_vfs_count; i++) {
        if (strncmp(sim_vfs[i].path, prefix, plen) == 0 && sim_vfs[i].path[plen] == '/') {
            const char* rest = sim_vfs[i].path + plen + 1;
            const char* slash = strchr(rest, '/');
            int64_t n = slash ? (int64_t)(slash - rest) : (int64_t)strlen(rest);
            int dup = 0;
            for (int64_t j = 0; j < out->len; j++) {
                if (out->data[j].len == n && memcmp(out->data[j].data, rest, (size_t)n) == 0) {
                    dup = 1;
                    break;
                }
            }
            if (!dup && n > 0) {
                AionStr s = aion_str_alloc(n);
                memcpy((char*)s.data, rest, (size_t)n);
                AionSliceStr_push(out, s);
                aion_str_dec(s);
            }
        }
    }
    pthread_mutex_unlock(&sim_mu);
    for (int64_t i = 0; i < out->len; i++) {
        for (int64_t j = i + 1; j < out->len; j++) {
            if (aion_str_cmp(out->data[j], out->data[i]) < 0) {
                AionStr tmp = out->data[i];
                out->data[i] = out->data[j];
                out->data[j] = tmp;
            }
        }
    }
    return out;
}

static AionSliceStr aion_cap_dir_list(AionCapDir d) {
    aion_cap_dir_check(d);
    return aion_cap_dir_list_prefix(d->root.data);
}

static AionSliceStr aion_cap_dir_list_dir(AionCapDir d, AionStr rel) {
    AionStr full = aion_cap_dir_join_safe(d, rel);
    AionSliceStr out = aion_cap_dir_list_prefix(full.data);
    aion_str_dec(full);
    return out;
}

static int64_t aion_cap_dir_stat_is_dir(AionCapDir d, AionStr rel) {
    return aion_cap_dir_file_size(d, rel) >= 0 ? 0 : -1;
}
static int64_t aion_cap_dir_stat_mtime_ms(AionCapDir d, AionStr rel) {
    return aion_cap_dir_file_size(d, rel) >= 0 ? sim_now_ms : -1;
}
static int64_t aion_cap_dir_mkdir_all(AionCapDir d, AionStr rel) {
    aion_cap_dir_check(d);
    if (d->readonly) aion_fail("sandbox violation: read-only Dir");
    aion_cap_dir_validate_rel(rel);
    return 0;
}
static int64_t aion_cap_dir_remove(AionCapDir d, AionStr rel) {
    aion_cap_dir_check(d);
    if (d->readonly) aion_fail("sandbox violation: read-only Dir");
    AionStr full = aion_cap_dir_join_safe(d, rel);
    pthread_mutex_lock(&sim_mu);
    int idx = sim_vfs_find_locked(full.data);
    int64_t rc = -1;
    if (idx >= 0) {
        free(sim_vfs[idx].data);
        sim_vfs[idx] = sim_vfs[sim_vfs_count - 1];
        sim_vfs_count--;
        rc = 0;
    }
    pthread_mutex_unlock(&sim_mu);
    aion_str_dec(full);
    return rc;
}
static int64_t aion_cap_dir_rename(AionCapDir d, AionStr old_rel, AionStr new_rel) {
    aion_cap_dir_check(d);
    if (d->readonly) aion_fail("sandbox violation: read-only Dir");
    AionStr of = aion_cap_dir_join_safe(d, old_rel);
    AionStr nf = aion_cap_dir_join_safe(d, new_rel);
    pthread_mutex_lock(&sim_mu);
    int idx = sim_vfs_find_locked(of.data);
    int64_t rc = -1;
    if (idx >= 0) {
        int dst = sim_vfs_find_locked(nf.data);
        if (dst >= 0 && dst != idx) {
            free(sim_vfs[dst].data);
            sim_vfs[dst] = sim_vfs[sim_vfs_count - 1];
            sim_vfs_count--;
            idx = sim_vfs_find_locked(of.data);
        }
        snprintf(sim_vfs[idx].path, sizeof(sim_vfs[idx].path), "%.*s", (int)nf.len, nf.data);
        rc = 0;
    }
    pthread_mutex_unlock(&sim_mu);
    aion_str_dec(of);
    aion_str_dec(nf);
    return rc;
}
static int64_t aion_cap_dir_write_atomic(AionCapDir d, AionStr rel, AionSliceU8 data) {
    return aion_cap_dir_write_bytes(d, rel, data);
}
static int64_t aion_cap_dir_open(AionCapDir d, AionStr rel, int64_t mode) {
    (void)d; (void)rel; (void)mode;
    return -1;
}
static AionSliceU8 aion_cap_dir_fd_read(AionCapDir d, int64_t fd, int64_t max_bytes) {
    (void)d; (void)fd; (void)max_bytes;
    return AionSliceU8_new(0);
}
static int64_t aion_cap_dir_fd_write(AionCapDir d, int64_t fd, AionSliceU8 data) {
    (void)d; (void)fd; (void)data;
    return -1;
}
static int64_t aion_cap_dir_fd_seek(AionCapDir d, int64_t fd, int64_t off, int64_t whence) {
    (void)d; (void)fd; (void)off; (void)whence;
    return -1;
}
static int64_t aion_cap_dir_fd_fsync(AionCapDir d, int64_t fd) { (void)d; (void)fd; return -1; }
static int64_t aion_cap_dir_fd_close(AionCapDir d, int64_t fd) { (void)d; (void)fd; return -1; }
static AionSliceStr aion_cap_exec_run_capture(AionCapExec ex, AionStr prog, AionSliceStr args) {
    (void)ex; (void)prog; (void)args;
    AionSliceStr r = AionSliceStr_new(0);
    AionSliceStr_push(r, aion_str_lit("-1"));
    AionSliceStr_push(r, aion_str_lit(""));
    AionSliceStr_push(r, aion_str_lit("exec disabled in sim mode"));
    return r;
}
static AionSliceStr aion_cap_exec_run_capture_dir(AionCapExec ex, AionStr prog, AionSliceStr args, AionCapDir dir) {
    (void)dir;
    return aion_cap_exec_run_capture(ex, prog, args);
}
static AionSliceStr aion_cap_exec_run_capture_in(AionCapExec ex, AionStr prog, AionSliceStr args, AionStr in_data) {
    (void)in_data;
    return aion_cap_exec_run_capture(ex, prog, args);
}
static AionSliceU8 aion_tcp_read_bytes(int64_t fd, int64_t max_bytes) {
    AionStr s = aion_tcp_read(fd, max_bytes);
    AionSliceU8 out = aion_str_to_bytes(s);
    aion_str_dec(s);
    return out;
}
static int64_t aion_tcp_write_bytes(int64_t fd, AionSliceU8 data) {
    if (data == NULL) return -1;
    AionStr s = aion_bytes_to_str(data);
    int64_t n = aion_tcp_write(fd, s);
    aion_str_dec(s);
    return n;
}
static AionSliceStr aion_net_lookup_host(AionStr host) {
    AionSliceStr out = AionSliceStr_new(0);
    if (aion_str_eq_s(host, aion_str_lit("localhost")) || aion_str_eq_s(host, aion_str_lit("127.0.0.1"))) {
        AionSliceStr_push(out, aion_str_lit("127.0.0.1"));
    }
    return out;
}
static int64_t aion_udp_bind(int64_t port) { (void)port; return -1; }
static int64_t aion_udp_send_to(int64_t fd, AionStr host, int64_t port, AionSliceU8 data) { (void)fd; (void)host; (void)port; (void)data; return -1; }
static AionSliceStr aion_udp_recv_from(int64_t fd, int64_t max_bytes, int64_t timeout_ms) { (void)fd; (void)max_bytes; (void)timeout_ms; return AionSliceStr_new(0); }
static int64_t aion_unix_listen(AionStr path) { (void)path; return -1; }
static int64_t aion_unix_connect(AionStr path) { (void)path; return -1; }

#endif // AION_SIM_MODE
`
