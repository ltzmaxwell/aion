package cruntime

const Threads = `
#include <pthread.h>
#include <time.h>
#include <errno.h>

typedef struct AionSelectWaiter {
    pthread_mutex_t* sel_mu;
    pthread_cond_t* sel_cv;
    int* signaled;
    struct AionSelectWaiter* next;
} AionSelectWaiter;

typedef struct {
    pthread_mutex_t mu;
    pthread_cond_t not_empty;
    pthread_cond_t not_full;
    int64_t cap;
    int64_t head;
    int64_t tail;
    int64_t count;
    int closed;
    int sync;        // made without room: a send waits until its value is taken
    int promised;    // the value there was sent to a receiver that waits, so closing does not drop it
    int64_t sent;    // values put in and taken out, counted only when sync
    int64_t taken;
    int64_t receivers; // how many wait for a value
    AionSelectWaiter* waiters;
} AionChanHeader;

static inline void aion_chan_hdr_init(AionChanHeader* h, int64_t cap) {
    pthread_mutex_init(&h->mu, NULL);
    pthread_cond_init(&h->not_empty, NULL);
    pthread_cond_init(&h->not_full, NULL);
    h->cap = cap > 0 ? cap : 1;
    h->sync = cap == 0;
    h->promised = 0;
    h->sent = 0;
    h->taken = 0;
    h->receivers = 0;
    h->head = 0;
    h->tail = 0;
    h->count = 0;
    h->closed = 0;
    h->waiters = NULL;
}

static inline void aion_chan_hdr_destroy(AionChanHeader* h) {
    pthread_cond_destroy(&h->not_empty);
    pthread_cond_destroy(&h->not_full);
    pthread_mutex_destroy(&h->mu);
}

static inline void aion_chan_notify_waiters_locked(AionChanHeader* h) {
    for (AionSelectWaiter* w = h->waiters; w != NULL; w = w->next) {
        pthread_mutex_lock(w->sel_mu);
        *(w->signaled) = 1;
        pthread_cond_signal(w->sel_cv);
        pthread_mutex_unlock(w->sel_mu);
    }
}

static inline struct timespec aion_deadline_from_ms(int64_t timeout_ms) {
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    ts.tv_sec += (time_t)(timeout_ms / 1000LL);
    long nsec = ts.tv_nsec + (long)((timeout_ms % 1000LL) * 1000000LL);
    if (nsec >= 1000000000L) {
        ts.tv_sec += 1;
        nsec -= 1000000000L;
    }
    ts.tv_nsec = nsec;
    return ts;
}

// aion_wait_wake waits for another thread to signal cv. When every other thread has ended nobody can,
// so it looks again every 200 ms. The caller holds mu and tests its condition after each return.
static inline void aion_wait_wake(pthread_cond_t* cv, pthread_mutex_t* mu) {
#ifdef AION_SIM_MODE
    pthread_cond_wait(cv, mu);
#else
    if (__atomic_load_n(&aion_threads_running, __ATOMIC_ACQUIRE) == 0) aion_fail(AION_MSG_DEADLOCK);
    struct timespec again = aion_deadline_from_ms(200);
    pthread_cond_timedwait(cv, mu, &again);
#endif
}

static void aion_chan_misuse(pthread_mutex_t* mu, const char* msg) {
    pthread_mutex_unlock(mu);
    aion_fail(msg);
}

static inline void aion_chan_wait(AionChanHeader* h, pthread_cond_t* cv) { aion_wait_wake(cv, &h->mu); }

static inline int aion_chan_has_value(AionChanHeader* h) {
    return h->count > 0 && !(h->sync && h->closed && !h->promised);
}

static inline void aion_chan_took_locked(AionChanHeader* h) {
    h->head = (h->head + 1) % h->cap;
    h->count--;
    if (h->sync) {
        h->taken++;
        h->promised = 0;
        pthread_cond_broadcast(&h->not_full);
    } else {
        pthread_cond_signal(&h->not_full);
    }
}

// aion_chan_handover waits until the value just put in is taken; 0 when the channel closed first.
static inline int aion_chan_handover(AionChanHeader* h) {
    if (!h->sync) return 1;
    int64_t mine = ++h->sent;
    while (h->taken < mine) {
        if (h->closed && !h->promised) {
            h->sent--;
            h->count = 0;
            h->tail = h->head;
            return 0;
        }
        aion_chan_wait(h, &h->not_full);
    }
    return 1;
}

AION_GLOBAL _Thread_local int64_t aion_chan_rr_cursor AION_INIT(0);

static int64_t aion_chan_select_hdrs(int64_t timeout_ms, int64_t n, AionChanHeader** chs) {
    if (n <= 0) return -1;
    int64_t start = (aion_chan_rr_cursor++) % n;
    if (start < 0) start += n;

    // 1. Fast non-blocking fair round-robin probe.
    for (int64_t i = 0; i < n; i++) {
        int64_t idx = (start + i) % n;
        AionChanHeader* h = chs[idx];
        if (!h) continue;
        pthread_mutex_lock(&h->mu);
        int ready = (aion_chan_has_value(h) || h->closed);
        pthread_mutex_unlock(&h->mu);
        if (ready) return idx;
    }
    if (timeout_ms == 0) return -1;

    struct timespec deadline;
    if (timeout_ms > 0) {
        deadline = aion_deadline_from_ms(timeout_ms);
    }

    AionSelectWaiter stack_nodes[64];
    AionSelectWaiter* nodes = (n <= 64) ? stack_nodes : (AionSelectWaiter*)aion_scratch_alloc(n, (int64_t)sizeof(AionSelectWaiter), 0);

    for (;;) {
        pthread_mutex_t sel_mu;
        pthread_cond_t sel_cv;
        int signaled = 0;
        pthread_mutex_init(&sel_mu, NULL);
        pthread_cond_init(&sel_cv, NULL);

        int64_t ready_idx = -1;
        int64_t registered = 0;
        for (int64_t i = 0; i < n; i++) {
            int64_t idx = (start + i) % n;
            AionChanHeader* h = chs[idx];
            if (!h) continue;
            pthread_mutex_lock(&h->mu);
            if (aion_chan_has_value(h) || h->closed) {
                ready_idx = idx;
                pthread_mutex_unlock(&h->mu);
                break;
            }
            nodes[registered].sel_mu = &sel_mu;
            nodes[registered].sel_cv = &sel_cv;
            nodes[registered].signaled = &signaled;
            nodes[registered].next = h->waiters;
            h->waiters = &nodes[registered];
            registered++;
            pthread_mutex_unlock(&h->mu);
        }

        int timed_out = 0;
        if (ready_idx < 0) {
            pthread_mutex_lock(&sel_mu);
            while (!signaled) {
                if (timeout_ms > 0) {
                    int rc = pthread_cond_timedwait(&sel_cv, &sel_mu, &deadline);
                    if (rc == ETIMEDOUT) {
                        timed_out = 1;
                        break;
                    }
                } else {
                    aion_wait_wake(&sel_cv, &sel_mu);
                }
            }
            pthread_mutex_unlock(&sel_mu);
        }

        // Unregister all waiters cleanly (strict lock order: ch->mu only).
        int64_t reg_pos = 0;
        for (int64_t i = 0; i < n && reg_pos < registered; i++) {
            int64_t idx = (start + i) % n;
            AionChanHeader* h = chs[idx];
            if (!h) continue;
            AionSelectWaiter* target = &nodes[reg_pos++];
            pthread_mutex_lock(&h->mu);
            AionSelectWaiter** pp = &h->waiters;
            while (*pp != NULL) {
                if (*pp == target) {
                    *pp = target->next;
                    break;
                }
                pp = &((*pp)->next);
            }
            pthread_mutex_unlock(&h->mu);
        }

        pthread_cond_destroy(&sel_cv);
        pthread_mutex_destroy(&sel_mu);

        if (ready_idx >= 0) {
            if (nodes != stack_nodes) aion_scratch_free(nodes, n, (int64_t)sizeof(AionSelectWaiter));
            return ready_idx;
        }

        // Re-probe fairly after wakeup or timeout.
        for (int64_t i = 0; i < n; i++) {
            int64_t idx = (start + i) % n;
            AionChanHeader* h = chs[idx];
            if (!h) continue;
            pthread_mutex_lock(&h->mu);
            int ready = (aion_chan_has_value(h) || h->closed);
            pthread_mutex_unlock(&h->mu);
            if (ready) {
                if (nodes != stack_nodes) aion_scratch_free(nodes, n, (int64_t)sizeof(AionSelectWaiter));
                return idx;
            }
        }
        if (timed_out) {
            if (nodes != stack_nodes) aion_scratch_free(nodes, n, (int64_t)sizeof(AionSelectWaiter));
            return -1;
        }
    }
}

#ifndef AION_SIM_MODE
static int64_t aion_time_ms(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (int64_t)ts.tv_sec * 1000LL + (int64_t)(ts.tv_nsec / 1000000LL);
}

// Unix time in ms (CLOCK_REALTIME): for calendar dates such as certificate validity.
static int64_t aion_wall_ms(void) {
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    return (int64_t)ts.tv_sec * 1000LL + (int64_t)(ts.tv_nsec / 1000000LL);
}

static int64_t aion_sleep_ms(int64_t ms) {
    if (ms <= 0) return 0;
    struct timespec ts;
    ts.tv_sec = (time_t)(ms / 1000LL);
    ts.tv_nsec = (long)((ms % 1000LL) * 1000000LL);
    nanosleep(&ts, NULL);
    return 0;
}
#endif // !AION_SIM_MODE

#define AION_HTAG_MUTEX  0x21ULL
#define AION_HTAG_CHAN   0x31ULL
#define AION_HTAG_THREAD 0x41ULL

typedef struct {
    void* ptr;
    uint32_t gen;
    uint32_t refcnt;
    int closing;
} AionHandleSlot;

typedef struct {
    pthread_mutex_t mu;
    AionHandleSlot* slots;
    size_t len;
    size_t cap;
} AionHandleTable;

AION_GLOBAL AionHandleTable aion_ht_mutex  AION_INIT({ PTHREAD_MUTEX_INITIALIZER, NULL, 0, 0 });
AION_GLOBAL AionHandleTable aion_ht_chan   AION_INIT({ PTHREAD_MUTEX_INITIALIZER, NULL, 0, 0 });
AION_GLOBAL AionHandleTable aion_ht_thread AION_INIT({ PTHREAD_MUTEX_INITIALIZER, NULL, 0, 0 });

static inline int64_t aion_ht_pack(uint64_t tag, uint32_t gen, size_t idx) {
    return (int64_t)((tag << 56) | (((uint64_t)(gen & 0xFFFFFFU)) << 32) | ((uint64_t)(idx + 1) & 0xFFFFFFFFULL));
}

static inline int aion_ht_unpack(int64_t handle, uint64_t want_tag, uint32_t* out_gen, size_t* out_idx) {
    uint64_t u = (uint64_t)handle;
    uint64_t tag = u >> 56;
    uint32_t gen = (uint32_t)((u >> 32) & 0xFFFFFFU);
    uint64_t idx1 = u & 0xFFFFFFFFULL;
    if (tag != want_tag || gen == 0 || idx1 == 0) return 0;
    *out_gen = gen;
    *out_idx = (size_t)(idx1 - 1);
    return 1;
}

static inline uint32_t aion_ht_next_gen(uint32_t g) {
    g = (g + 1U) & 0xFFFFFFU;
    return g == 0 ? 1U : g;
}

static int64_t aion_ht_insert(AionHandleTable* t, uint64_t tag, void* ptr) {
    pthread_mutex_lock(&t->mu);
    size_t idx = t->len;
    for (size_t i = 0; i < t->len; i++) {
        if (t->slots[i].ptr == NULL && t->slots[i].refcnt == 0) {
            idx = i;
            break;
        }
    }
    if (idx == t->len) {
        if (t->len >= t->cap) {
            size_t new_cap = t->cap ? t->cap * 2 : 16;
            t->slots = (AionHandleSlot*)aion_xrealloc(t->slots, new_cap * sizeof(AionHandleSlot));
            t->cap = new_cap;
        }
        t->slots[idx].gen = 1U;
        t->len++;
    }
    t->slots[idx].ptr = ptr;
    t->slots[idx].refcnt = 0;
    t->slots[idx].closing = 0;
    uint32_t gen = t->slots[idx].gen;
    pthread_mutex_unlock(&t->mu);
    return aion_ht_pack(tag, gen, idx);
}

static void* aion_ht_acquire(AionHandleTable* t, uint64_t tag, int64_t handle, const char* kind) {
    uint32_t gen = 0;
    size_t idx = 0;
    if (!aion_ht_unpack(handle, tag, &gen, &idx)) {
        aion_fail(kind);
    }
    pthread_mutex_lock(&t->mu);
    if (idx >= t->len || t->slots[idx].gen != gen || t->slots[idx].ptr == NULL || t->slots[idx].closing) {
        pthread_mutex_unlock(&t->mu);
        aion_fail(kind);
    }
    t->slots[idx].refcnt++;
    void* p = t->slots[idx].ptr;
    pthread_mutex_unlock(&t->mu);
    return p;
}

static void aion_ht_release(AionHandleTable* t, int64_t handle, void (*destroy_fn)(void*)) {
    size_t idx = (size_t)(((uint64_t)handle & 0xFFFFFFFFULL) - 1);
    void* to_destroy = NULL;
    pthread_mutex_lock(&t->mu);
    if (idx < t->len && t->slots[idx].refcnt > 0) {
        t->slots[idx].refcnt--;
        if (t->slots[idx].closing && t->slots[idx].refcnt == 0 && t->slots[idx].ptr != NULL) {
            to_destroy = t->slots[idx].ptr;
            t->slots[idx].ptr = NULL;
        }
    }
    pthread_mutex_unlock(&t->mu);
    if (to_destroy && destroy_fn) destroy_fn(to_destroy);
}

static void* aion_ht_remove(AionHandleTable* t, uint64_t tag, int64_t handle, const char* kind, int* deferred) {
    uint32_t gen = 0;
    size_t idx = 0;
    if (!aion_ht_unpack(handle, tag, &gen, &idx)) {
        aion_fail(kind);
    }
    pthread_mutex_lock(&t->mu);
    if (idx >= t->len || t->slots[idx].gen != gen || t->slots[idx].ptr == NULL || t->slots[idx].closing) {
        pthread_mutex_unlock(&t->mu);
        aion_fail(kind);
    }
    t->slots[idx].closing = 1;
    t->slots[idx].gen = aion_ht_next_gen(t->slots[idx].gen);
    void* p = NULL;
    if (t->slots[idx].refcnt == 0) {
        p = t->slots[idx].ptr;
        t->slots[idx].ptr = NULL;
        if (deferred) *deferred = 0;
    } else {
        if (deferred) *deferred = 1;
    }
    pthread_mutex_unlock(&t->mu);
    return p;
}

static void aion_mutex_destroy_ptr(void* raw) {
    pthread_mutex_t* m = (pthread_mutex_t*)raw;
    pthread_mutex_destroy(m);
    free(m);
}

static int64_t aion_mutex_new(void) {
    pthread_mutex_t* m = (pthread_mutex_t*)aion_xmalloc(sizeof(pthread_mutex_t));
    pthread_mutex_init(m, NULL);
    return aion_ht_insert(&aion_ht_mutex, AION_HTAG_MUTEX, m);
}

static int64_t aion_mutex_lock(int64_t id) {
    pthread_mutex_t* m = (pthread_mutex_t*)aion_ht_acquire(&aion_ht_mutex, AION_HTAG_MUTEX, id, "invalid or freed mutex handle");
    pthread_mutex_lock(m);
    aion_ht_release(&aion_ht_mutex, id, aion_mutex_destroy_ptr);
    return 0;
}

static int64_t aion_mutex_unlock(int64_t id) {
    pthread_mutex_t* m = (pthread_mutex_t*)aion_ht_acquire(&aion_ht_mutex, AION_HTAG_MUTEX, id, "invalid or freed mutex handle");
    pthread_mutex_unlock(m);
    aion_ht_release(&aion_ht_mutex, id, aion_mutex_destroy_ptr);
    return 0;
}

static int64_t aion_mutex_free(int64_t id) {
    int deferred = 0;
    void* raw = aion_ht_remove(&aion_ht_mutex, AION_HTAG_MUTEX, id, "invalid or already-freed mutex handle", &deferred);
    if (!deferred && raw) aion_mutex_destroy_ptr(raw);
    return 0;
}

typedef struct {
    pthread_mutex_t mu;
    pthread_cond_t not_empty;
    pthread_cond_t not_full;
    AionStr* buf;
    int64_t cap;
    int64_t head;
    int64_t tail;
    int64_t count;
    int closed;
} AionChanStr;

static void aion_chan_destroy_ptr(void* raw) {
    AionChanStr* ch = (AionChanStr*)raw;
    pthread_mutex_lock(&ch->mu);
    while (ch->count > 0) {
        aion_str_dec(ch->buf[ch->head]);
        ch->head = (ch->head + 1) % ch->cap;
        ch->count--;
    }
    pthread_mutex_unlock(&ch->mu);
    free(ch->buf);
    pthread_cond_destroy(&ch->not_empty);
    pthread_cond_destroy(&ch->not_full);
    pthread_mutex_destroy(&ch->mu);
    free(ch);
}

static int64_t aion_chan_new(int64_t cap) {
    if (cap <= 0) cap = 1;
    AionChanStr* ch = (AionChanStr*)aion_xmalloc(sizeof(AionChanStr));
    pthread_mutex_init(&ch->mu, NULL);
    pthread_cond_init(&ch->not_empty, NULL);
    pthread_cond_init(&ch->not_full, NULL);
    size_t buf_bytes = aion_checked_mul_size(cap, sizeof(AionStr), "channel allocation size overflow");
    ch->buf = (AionStr*)aion_xmalloc(buf_bytes);
    ch->cap = cap;
    ch->head = 0;
    ch->tail = 0;
    ch->count = 0;
    ch->closed = 0;
    return aion_ht_insert(&aion_ht_chan, AION_HTAG_CHAN, ch);
}

static int64_t aion_chan_send_str(int64_t id, AionStr msg) {
    AionChanStr* ch = (AionChanStr*)aion_ht_acquire(&aion_ht_chan, AION_HTAG_CHAN, id, "invalid or freed channel handle");
    pthread_mutex_lock(&ch->mu);
    while (ch->count == ch->cap && !ch->closed) {
        aion_wait_wake(&ch->not_full, &ch->mu);
    }
    if (ch->closed) aion_chan_misuse(&ch->mu, AION_MSG_SEND_CLOSED);
    aion_str_inc(msg);
    ch->buf[ch->tail] = msg;
    ch->tail = (ch->tail + 1) % ch->cap;
    ch->count++;
    pthread_cond_signal(&ch->not_empty);
    pthread_mutex_unlock(&ch->mu);
    aion_ht_release(&aion_ht_chan, id, aion_chan_destroy_ptr);
    return 0;
}

static AionStr aion_chan_recv_str(int64_t id) {
    AionChanStr* ch = (AionChanStr*)aion_ht_acquire(&aion_ht_chan, AION_HTAG_CHAN, id, "invalid or freed channel handle");
    pthread_mutex_lock(&ch->mu);
    while (ch->count == 0 && !ch->closed) {
        aion_wait_wake(&ch->not_empty, &ch->mu);
    }
    if (ch->count == 0) {
        pthread_mutex_unlock(&ch->mu);
        aion_ht_release(&aion_ht_chan, id, aion_chan_destroy_ptr);
        return aion_str_lit("");
    }
    AionStr msg = ch->buf[ch->head];
    ch->head = (ch->head + 1) % ch->cap;
    ch->count--;
    pthread_cond_signal(&ch->not_full);
    pthread_mutex_unlock(&ch->mu);
    aion_ht_release(&aion_ht_chan, id, aion_chan_destroy_ptr);
    return msg;
}

static int64_t aion_chan_close(int64_t id) {
    AionChanStr* ch = (AionChanStr*)aion_ht_acquire(&aion_ht_chan, AION_HTAG_CHAN, id, "invalid or freed channel handle");
    pthread_mutex_lock(&ch->mu);
    if (ch->closed) aion_chan_misuse(&ch->mu, AION_MSG_CLOSE_CLOSED);
    ch->closed = 1;
    pthread_cond_broadcast(&ch->not_empty);
    pthread_cond_broadcast(&ch->not_full);
    pthread_mutex_unlock(&ch->mu);
    aion_ht_release(&aion_ht_chan, id, aion_chan_destroy_ptr);
    return 0;
}

static int64_t aion_chan_free(int64_t id) {
    int deferred = 0;
    void* raw = aion_ht_remove(&aion_ht_chan, AION_HTAG_CHAN, id, "invalid or already-freed channel handle", &deferred);
    if (!deferred && raw) aion_chan_destroy_ptr(raw);
    return 0;
}

#ifndef AION_SIM_MODE
#ifdef AION_TEST_HOOKS
extern void aion_test_thread_enter(void);
extern void aion_test_thread_exit(void);
#endif
typedef struct {
    int64_t (*fn)(void*);
    void* env;
    void (*dec)(void*);
    int64_t result;
    pthread_t tid;
} AionThreadArg;

// The recursion limit times a 32 KB frame. The default is 512 KB on macOS, far too little.
// A sandboxed program gets smaller stacks, counted against its memory limit, and few threads.
#ifdef AION_SANDBOX_MODE
#define AION_THREAD_STACK ((size_t)4 * 1024 * 1024)
#define AION_SANDBOX_MAX_THREADS 64
AION_GLOBAL int64_t aion_threads_unjoined AION_INIT(0);
#else
#define AION_THREAD_STACK ((size_t)64 * 1024 * 1024)
#endif

static void* aion_thread_trampoline(void* raw) {
    AionThreadArg* a = (AionThreadArg*)raw;
    a->result = a->fn(a->env);
    if (a->env != NULL && a->dec != NULL) {
        a->dec(a->env);
    }
    __atomic_fetch_sub(&aion_threads_running, 1, __ATOMIC_RELEASE);
#ifdef AION_TEST_HOOKS
    aion_test_thread_exit();
#endif
    return NULL;
}


static int aion_thread_create(pthread_t* tid, void* (*fn)(void*), void* arg) {
    pthread_attr_t attr;
    int rc = pthread_attr_init(&attr);
    if (rc != 0) return rc;
    // Fall back to smaller stacks when address space is short; the guard knows the real size.
    for (size_t size = AION_THREAD_STACK; size >= 4194304U; size /= 4) {
        rc = pthread_attr_setstacksize(&attr, size);
        if (rc == 0) rc = pthread_create(tid, &attr, fn, arg);
        if (rc == 0) break;
    }
    pthread_attr_destroy(&attr);
    return rc;
}

static int64_t aion_thread_spawn(int64_t (*fn)(void*), void* env, void (*inc)(void*), void (*dec)(void*)) {
#ifdef AION_SANDBOX_MODE
    if (__atomic_add_fetch(&aion_threads_unjoined, 1, __ATOMIC_RELAXED) > AION_SANDBOX_MAX_THREADS) {
        __atomic_fetch_sub(&aion_threads_unjoined, 1, __ATOMIC_RELAXED);
        fprintf(stderr, "sandbox violation: more than %d threads at once\n", AION_SANDBOX_MAX_THREADS);
        exit(98);
    }
    aion_mem_track_add((int64_t)AION_THREAD_STACK + (int64_t)sizeof(AionThreadArg));
#endif
    __atomic_fetch_add(&aion_threads_running, 1, __ATOMIC_RELAXED);
#ifdef AION_TEST_HOOKS
    aion_test_thread_enter();
#endif
    AionThreadArg* a = (AionThreadArg*)aion_xmalloc(sizeof(AionThreadArg));
    a->fn = fn;
    a->env = env;
    a->dec = dec;
    a->result = 0;
    if (env != NULL && inc != NULL) {
        inc(env);
    }
    if (aion_thread_create(&a->tid, aion_thread_trampoline, a) != 0) {
        if (env != NULL && dec != NULL) dec(env);
        free(a);
#ifdef AION_SANDBOX_MODE
        aion_mem_track_sub((int64_t)AION_THREAD_STACK + (int64_t)sizeof(AionThreadArg));
        __atomic_fetch_sub(&aion_threads_unjoined, 1, __ATOMIC_RELEASE);
#endif
        __atomic_fetch_sub(&aion_threads_running, 1, __ATOMIC_RELEASE);
#ifdef AION_TEST_HOOKS
        aion_test_thread_exit();
#endif
        aion_fail("thread_spawn failed");
    }
    return aion_ht_insert(&aion_ht_thread, AION_HTAG_THREAD, a);
}

static int64_t aion_thread_join(int64_t handle) {
    int deferred = 0;
    AionThreadArg* a = (AionThreadArg*)aion_ht_remove(&aion_ht_thread, AION_HTAG_THREAD, handle, "invalid or already-joined thread handle", &deferred);
    if (!a) aion_fail("invalid or already-joined thread handle");
    pthread_join(a->tid, NULL);
    int64_t r = a->result;
    free(a);
#ifdef AION_SANDBOX_MODE
    aion_mem_track_sub((int64_t)AION_THREAD_STACK + (int64_t)sizeof(AionThreadArg));
    __atomic_fetch_sub(&aion_threads_unjoined, 1, __ATOMIC_RELEASE);
#endif
    return r;
}

// --- Shared Monotonic Timer Scheduler (Track 3C) ---
// Single lazily-started monotonic timer thread backed by a binary min-heap.
// Avoids spawning 1 OS pthread per WithScopeTimeout; timer_cancel synchronizes with
// any in-flight callback execution so cancel-vs-fire is TSan-race-free.

typedef struct {
    int64_t due_ns;
    int64_t id;
    int64_t (*fn)(void*);
    void* env;
    void (*dec)(void*);
} AionTimerEntry;

AION_GLOBAL pthread_mutex_t aion_timer_mu AION_INIT(PTHREAD_MUTEX_INITIALIZER);
AION_GLOBAL pthread_cond_t aion_timer_cv;
AION_GLOBAL pthread_cond_t aion_timer_done_cv AION_INIT(PTHREAD_COND_INITIALIZER);
AION_GLOBAL int aion_timer_cv_inited AION_INIT(0);
AION_GLOBAL int aion_timer_started AION_INIT(0);
AION_GLOBAL int aion_timer_stop AION_INIT(0);
AION_GLOBAL int64_t aion_timer_thread_starts_count AION_INIT(0);
AION_GLOBAL int64_t aion_timer_next_id AION_INIT(1);
AION_GLOBAL int64_t aion_timer_in_flight_id AION_INIT(0);
AION_GLOBAL pthread_t aion_timer_tid;
AION_GLOBAL AionTimerEntry* aion_timer_heap AION_INIT(NULL);
AION_GLOBAL int64_t aion_timer_len AION_INIT(0);
AION_GLOBAL int64_t aion_timer_cap AION_INIT(0);

static inline int64_t aion_mono_now_ns(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (int64_t)ts.tv_sec * 1000000000LL + (int64_t)ts.tv_nsec;
}

static inline int aion_timer_less(AionTimerEntry a, AionTimerEntry b) {
    if (a.due_ns != b.due_ns) return a.due_ns < b.due_ns;
    return a.id < b.id;
}

static void aion_timer_sift_up_locked(int64_t idx) {
    while (idx > 0) {
        int64_t parent = (idx - 1) / 2;
        if (!aion_timer_less(aion_timer_heap[idx], aion_timer_heap[parent])) break;
        AionTimerEntry tmp = aion_timer_heap[parent];
        aion_timer_heap[parent] = aion_timer_heap[idx];
        aion_timer_heap[idx] = tmp;
        idx = parent;
    }
}

static void aion_timer_sift_down_locked(int64_t idx) {
    for (;;) {
        int64_t left = idx * 2 + 1;
        int64_t right = left + 1;
        int64_t best = idx;
        if (left < aion_timer_len && aion_timer_less(aion_timer_heap[left], aion_timer_heap[best])) best = left;
        if (right < aion_timer_len && aion_timer_less(aion_timer_heap[right], aion_timer_heap[best])) best = right;
        if (best == idx) break;
        AionTimerEntry tmp = aion_timer_heap[idx];
        aion_timer_heap[idx] = aion_timer_heap[best];
        aion_timer_heap[best] = tmp;
        idx = best;
    }
}

static int64_t aion_timer_push_locked(AionTimerEntry e) {
    if (aion_timer_len >= aion_timer_cap) {
        int64_t old_cap = aion_timer_cap;
        int64_t new_cap = old_cap > 0 ? old_cap * 2 : 16;
        size_t old_bytes = (size_t)old_cap * sizeof(AionTimerEntry);
        size_t new_bytes = aion_checked_mul_size(new_cap, sizeof(AionTimerEntry), "timer heap overflow");
        aion_mem_track_add((int64_t)(new_bytes - old_bytes));
        aion_timer_heap = (AionTimerEntry*)aion_xrealloc(aion_timer_heap, new_bytes);
        aion_timer_cap = new_cap;
    }
    int64_t idx = aion_timer_len++;
    aion_timer_heap[idx] = e;
    aion_timer_sift_up_locked(idx);
    return idx;
}

static AionTimerEntry aion_timer_remove_at_locked(int64_t idx) {
    AionTimerEntry removed = aion_timer_heap[idx];
    aion_timer_len--;
    if (idx < aion_timer_len) {
        aion_timer_heap[idx] = aion_timer_heap[aion_timer_len];
        aion_timer_sift_up_locked(idx);
        aion_timer_sift_down_locked(idx);
    }
    return removed;
}

static void* aion_timer_loop(void* unused) {
    (void)unused;
    pthread_mutex_lock(&aion_timer_mu);
    for (;;) {
        while (!aion_timer_stop && aion_timer_len == 0) {
            pthread_cond_wait(&aion_timer_cv, &aion_timer_mu);
        }
        if (aion_timer_stop) break;
        int64_t now_ns = aion_mono_now_ns();
        int64_t due_ns = aion_timer_heap[0].due_ns;
        if (due_ns > now_ns) {
#ifdef __APPLE__
            // macOS lacks pthread_condattr_setclock(CLOCK_MONOTONIC); use relative monotonic timedwait.
            int64_t delta_ns = due_ns - now_ns;
            if (delta_ns > 3600LL * 1000000000LL) delta_ns = 3600LL * 1000000000LL;
            struct timespec rel;
            rel.tv_sec = (time_t)(delta_ns / 1000000000LL);
            rel.tv_nsec = (long)(delta_ns % 1000000000LL);
            pthread_cond_timedwait_relative_np(&aion_timer_cv, &aion_timer_mu, &rel);
#else
            struct timespec abs_ts;
            abs_ts.tv_sec = (time_t)(due_ns / 1000000000LL);
            abs_ts.tv_nsec = (long)(due_ns % 1000000000LL);
            pthread_cond_timedwait(&aion_timer_cv, &aion_timer_mu, &abs_ts);
#endif
            continue;
        }
        AionTimerEntry e = aion_timer_remove_at_locked(0);
        aion_timer_in_flight_id = e.id;
        pthread_mutex_unlock(&aion_timer_mu);

        (void)e.fn(e.env);
        if (e.env != NULL && e.dec != NULL) {
            e.dec(e.env);
        }

        pthread_mutex_lock(&aion_timer_mu);
        aion_timer_in_flight_id = 0;
        __atomic_fetch_sub(&aion_threads_running, 1, __ATOMIC_RELEASE);
        pthread_cond_broadcast(&aion_timer_done_cv);
    }
    pthread_mutex_unlock(&aion_timer_mu);
#ifdef AION_SANDBOX_MODE
    aion_mem_track_sub((int64_t)AION_THREAD_STACK);
#endif
    return NULL;
}

static void aion_timer_ensure_started_locked(void) {
    if (__atomic_load_n(&aion_timer_started, __ATOMIC_ACQUIRE)) return;
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_ALLOW_SPAWN) && !defined(AION_SANDBOX_ALLOW_EXEC)
    pthread_mutex_unlock(&aion_timer_mu);
    aion_fail("sandbox violation: timer scheduler requires spawn capability");
#endif
    if (!aion_timer_cv_inited) {
        pthread_condattr_t cattr;
        pthread_condattr_init(&cattr);
#if !defined(__APPLE__) && defined(CLOCK_MONOTONIC)
        pthread_condattr_setclock(&cattr, CLOCK_MONOTONIC);
#endif
        pthread_cond_init(&aion_timer_cv, &cattr);
        pthread_condattr_destroy(&cattr);
        aion_timer_cv_inited = 1;
    }
#ifdef AION_SANDBOX_MODE
    aion_mem_track_add((int64_t)AION_THREAD_STACK);
#endif
    if (aion_thread_create(&aion_timer_tid, aion_timer_loop, NULL) != 0) {
#ifdef AION_SANDBOX_MODE
        aion_mem_track_sub((int64_t)AION_THREAD_STACK);
#endif
        pthread_mutex_unlock(&aion_timer_mu);
        aion_fail("timer thread creation failed");
    }
    aion_timer_thread_starts_count++;
    __atomic_store_n(&aion_timer_started, 1, __ATOMIC_RELEASE);
}

static int64_t aion_timer_schedule(int64_t delay_ms, int64_t (*fn)(void*), void* env, void (*inc)(void*), void (*dec)(void*)) {
    if (delay_ms < 0) delay_ms = 0;
    const int64_t max_delay_ms = INT64_MAX / 2000000LL;
    if (delay_ms > max_delay_ms) delay_ms = max_delay_ms;
    if (env != NULL && inc != NULL) inc(env);
    int64_t now_ns = aion_mono_now_ns();
    int64_t due_ns = now_ns + delay_ms * 1000000LL;

    pthread_mutex_lock(&aion_timer_mu);
    if (aion_timer_stop) {
        pthread_mutex_unlock(&aion_timer_mu);
        if (env != NULL && dec != NULL) dec(env);
        return 0;
    }
    aion_timer_ensure_started_locked();
    int64_t id = aion_timer_next_id++;
    AionTimerEntry e;
    e.due_ns = due_ns;
    e.id = id;
    e.fn = fn;
    e.env = env;
    e.dec = dec;
    __atomic_fetch_add(&aion_threads_running, 1, __ATOMIC_RELAXED);
    int64_t prev_due = aion_timer_len > 0 ? aion_timer_heap[0].due_ns : INT64_MAX;
    int was_empty = (aion_timer_len == 0);
    aion_timer_push_locked(e);
    if (was_empty || due_ns < prev_due) {
        pthread_cond_signal(&aion_timer_cv);
    }
    pthread_mutex_unlock(&aion_timer_mu);
    return id;
}

static int64_t aion_timer_cancel(int64_t id) {
    if (id <= 0 || !__atomic_load_n(&aion_timer_started, __ATOMIC_ACQUIRE)) return 0;
    pthread_mutex_lock(&aion_timer_mu);
    for (int64_t i = 0; i < aion_timer_len; i++) {
        if (aion_timer_heap[i].id == id) {
            AionTimerEntry e = aion_timer_remove_at_locked(i);
            __atomic_fetch_sub(&aion_threads_running, 1, __ATOMIC_RELEASE);
            pthread_mutex_unlock(&aion_timer_mu);
            if (e.env != NULL && e.dec != NULL) e.dec(e.env);
            return 1;
        }
    }
    // Synchronize with an in-flight callback for id (skipping self-cancel to avoid self-deadlock).
    if (aion_timer_in_flight_id == id && !pthread_equal(pthread_self(), aion_timer_tid)) {
        while (aion_timer_in_flight_id == id) {
            pthread_cond_wait(&aion_timer_done_cv, &aion_timer_mu);
        }
    }
    pthread_mutex_unlock(&aion_timer_mu);
    return 0;
}

static int64_t aion_timer_thread_starts(void) {
    pthread_mutex_lock(&aion_timer_mu);
    int64_t n = aion_timer_thread_starts_count;
    pthread_mutex_unlock(&aion_timer_mu);
    return n;
}

static void aion_timer_shutdown(void) {
    if (!__atomic_load_n(&aion_timer_started, __ATOMIC_ACQUIRE)) return;
    pthread_mutex_lock(&aion_timer_mu);
    aion_timer_stop = 1;
    pthread_cond_broadcast(&aion_timer_cv);
    pthread_mutex_unlock(&aion_timer_mu);
    pthread_join(aion_timer_tid, NULL);

    pthread_mutex_lock(&aion_timer_mu);
    AionTimerEntry* leftover = aion_timer_heap;
    int64_t n = aion_timer_len;
    int64_t cap = aion_timer_cap;
    aion_timer_heap = NULL;
    aion_timer_len = 0;
    aion_timer_cap = 0;
    __atomic_store_n(&aion_timer_started, 0, __ATOMIC_RELEASE);
    pthread_mutex_unlock(&aion_timer_mu);

    for (int64_t i = 0; i < n; i++) {
        __atomic_fetch_sub(&aion_threads_running, 1, __ATOMIC_RELEASE);
        if (leftover[i].env != NULL && leftover[i].dec != NULL) {
            leftover[i].dec(leftover[i].env);
        }
    }
    if (leftover != NULL) {
        free(leftover);
        aion_mem_track_sub((int64_t)((size_t)cap * sizeof(AionTimerEntry)));
    }
    if (aion_timer_cv_inited) {
        pthread_cond_destroy(&aion_timer_cv);
        aion_timer_cv_inited = 0;
    }
}
#endif // !AION_SIM_MODE
`
