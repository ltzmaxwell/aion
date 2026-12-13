package main

// Zero-GC POSIX Threads, Mutexes, Thread-Safe RC String Channels & Monotonic Timers for Aion.
const aionCThreadsRuntime = `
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
    AionSelectWaiter* waiters;
} AionChanHeader;

static inline void aion_chan_hdr_init(AionChanHeader* h, int64_t cap) {
    pthread_mutex_init(&h->mu, NULL);
    pthread_cond_init(&h->not_empty, NULL);
    pthread_cond_init(&h->not_full, NULL);
    h->cap = cap > 0 ? cap : 1;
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

static int64_t aion_chan_select_hdrs(int64_t timeout_ms, int64_t n, AionChanHeader** chs) {
    if (n <= 0) return -1;
    static _Thread_local int64_t rr_cursor = 0;
    int64_t start = (rr_cursor++) % n;
    if (start < 0) start += n;

    // 1. Fast non-blocking fair round-robin probe.
    for (int64_t i = 0; i < n; i++) {
        int64_t idx = (start + i) % n;
        AionChanHeader* h = chs[idx];
        if (!h) continue;
        pthread_mutex_lock(&h->mu);
        int ready = (h->count > 0 || h->closed);
        pthread_mutex_unlock(&h->mu);
        if (ready) return idx;
    }
    if (timeout_ms == 0) return -1;

    struct timespec deadline;
    if (timeout_ms > 0) {
        deadline = aion_deadline_from_ms(timeout_ms);
    }

    AionSelectWaiter stack_nodes[64];
    AionSelectWaiter* nodes = (n <= 64) ? stack_nodes : (AionSelectWaiter*)malloc((size_t)n * sizeof(AionSelectWaiter));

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
            if (h->count > 0 || h->closed) {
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
                    pthread_cond_wait(&sel_cv, &sel_mu);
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
            if (nodes != stack_nodes) free(nodes);
            return ready_idx;
        }

        // Re-probe fairly after wakeup or timeout.
        for (int64_t i = 0; i < n; i++) {
            int64_t idx = (start + i) % n;
            AionChanHeader* h = chs[idx];
            if (!h) continue;
            pthread_mutex_lock(&h->mu);
            int ready = (h->count > 0 || h->closed);
            pthread_mutex_unlock(&h->mu);
            if (ready) {
                if (nodes != stack_nodes) free(nodes);
                return idx;
            }
        }
        if (timed_out) {
            if (nodes != stack_nodes) free(nodes);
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

static int64_t aion_sleep_ms(int64_t ms) {
    if (ms <= 0) return 0;
    struct timespec ts;
    ts.tv_sec = (time_t)(ms / 1000LL);
    ts.tv_nsec = (long)((ms % 1000LL) * 1000000LL);
    nanosleep(&ts, NULL);
    return 0;
}
#endif // !AION_SIM_MODE

static int64_t aion_mutex_new(void) {
    pthread_mutex_t* m = (pthread_mutex_t*)malloc(sizeof(pthread_mutex_t));
    pthread_mutex_init(m, NULL);
    return (int64_t)(intptr_t)m;
}

static int64_t aion_mutex_lock(int64_t id) {
    pthread_mutex_t* m = (pthread_mutex_t*)(intptr_t)id;
    if (m) pthread_mutex_lock(m);
    return 0;
}

static int64_t aion_mutex_unlock(int64_t id) {
    pthread_mutex_t* m = (pthread_mutex_t*)(intptr_t)id;
    if (m) pthread_mutex_unlock(m);
    return 0;
}

static int64_t aion_mutex_free(int64_t id) {
    pthread_mutex_t* m = (pthread_mutex_t*)(intptr_t)id;
    if (m) {
        pthread_mutex_destroy(m);
        free(m);
    }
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

static int64_t aion_chan_new(int64_t cap) {
    if (cap <= 0) cap = 1;
    AionChanStr* ch = (AionChanStr*)malloc(sizeof(AionChanStr));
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
    return (int64_t)(intptr_t)ch;
}

static int64_t aion_chan_send_str(int64_t id, AionStr msg) {
    AionChanStr* ch = (AionChanStr*)(intptr_t)id;
    if (!ch) return -1;
    pthread_mutex_lock(&ch->mu);
    while (ch->count == ch->cap && !ch->closed) {
        pthread_cond_wait(&ch->not_full, &ch->mu);
    }
    if (ch->closed) {
        pthread_mutex_unlock(&ch->mu);
        return -1;
    }
    aion_str_inc(msg);
    ch->buf[ch->tail] = msg;
    ch->tail = (ch->tail + 1) % ch->cap;
    ch->count++;
    pthread_cond_signal(&ch->not_empty);
    pthread_mutex_unlock(&ch->mu);
    return 0;
}

static AionStr aion_chan_recv_str(int64_t id) {
    AionChanStr* ch = (AionChanStr*)(intptr_t)id;
    if (!ch) return aion_str_lit("");
    pthread_mutex_lock(&ch->mu);
    while (ch->count == 0 && !ch->closed) {
        pthread_cond_wait(&ch->not_empty, &ch->mu);
    }
    if (ch->count == 0) {
        pthread_mutex_unlock(&ch->mu);
        return aion_str_lit("");
    }
    AionStr msg = ch->buf[ch->head];
    ch->head = (ch->head + 1) % ch->cap;
    ch->count--;
    pthread_cond_signal(&ch->not_full);
    pthread_mutex_unlock(&ch->mu);
    return msg;
}

static int64_t aion_chan_close(int64_t id) {
    AionChanStr* ch = (AionChanStr*)(intptr_t)id;
    if (!ch) return 0;
    pthread_mutex_lock(&ch->mu);
    ch->closed = 1;
    pthread_cond_broadcast(&ch->not_empty);
    pthread_cond_broadcast(&ch->not_full);
    pthread_mutex_unlock(&ch->mu);
    return 0;
}

static int64_t aion_chan_free(int64_t id) {
    AionChanStr* ch = (AionChanStr*)(intptr_t)id;
    if (!ch) return 0;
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
    return 0;
}

#ifndef AION_SIM_MODE
typedef struct {
    int64_t (*fn)(void*);
    void* env;
    void (*dec)(void*);
    int64_t result;
    pthread_t tid;
} AionThreadArg;

static void* aion_thread_trampoline(void* raw) {
    AionThreadArg* a = (AionThreadArg*)raw;
    a->result = a->fn(a->env);
    if (a->env != NULL && a->dec != NULL) {
        a->dec(a->env);
    }
    return NULL;
}

static int64_t aion_thread_spawn(int64_t (*fn)(void*), void* env, void (*inc)(void*), void (*dec)(void*)) {
    AionThreadArg* a = (AionThreadArg*)malloc(sizeof(AionThreadArg));
    a->fn = fn;
    a->env = env;
    a->dec = dec;
    a->result = 0;
    if (env != NULL && inc != NULL) {
        inc(env);
    }
    if (pthread_create(&a->tid, NULL, aion_thread_trampoline, a) != 0) {
        if (env != NULL && dec != NULL) dec(env);
        free(a);
        return 0;
    }
    return (int64_t)(intptr_t)a;
}

static int64_t aion_thread_join(int64_t handle) {
    AionThreadArg* a = (AionThreadArg*)(intptr_t)handle;
    if (!a) return -1;
    pthread_join(a->tid, NULL);
    int64_t r = a->result;
    free(a);
    return r;
}
#endif // !AION_SIM_MODE
`
