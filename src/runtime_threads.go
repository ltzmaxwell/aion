package main

// Zero-GC POSIX Threads, Mutexes, Thread-Safe RC String Channels & Monotonic Timers for Aion.
const aionCThreadsRuntime = `
#include <pthread.h>
#include <time.h>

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
    ch->buf = (AionStr*)malloc((size_t)cap * sizeof(AionStr));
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
`
