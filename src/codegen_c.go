package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const aionCRuntimeHeader = `#if defined(__linux__) && !defined(_GNU_SOURCE)
#define _GNU_SOURCE 1
#endif
#include <stdint.h>
#include <pthread.h>
#include <stdlib.h>
#include <stdio.h>
#include <string.h>
#include <math.h>
#include <sys/mman.h>
#include <sys/wait.h>
#include <poll.h>

// Zero-GC Perceus-style static RC + escape-safe thread-local bump Arena runtime
typedef struct AionArenaChunk {
    int64_t live_refs; // 1 for the owning region scope + 1 per live RC object in this slab
    size_t used;
    size_t cap;
    struct AionArenaChunk* prev;
} AionArenaChunk;

typedef struct {
    int64_t rc;
    int64_t size;
    int64_t borrow_state; // 0 = unlocked, -1 = mut exclusive, >0 = active read borrows
    AionArenaChunk* arena; // NULL for malloc'd objects; non-NULL for bump-arena slab objects
} AionRcHeader;

static _Thread_local AionArenaChunk* aion_cur_arena = NULL;

static int64_t aion_live_allocs = 0;
static int64_t aion_live_bytes = 0;
#ifdef AION_RC_STATS
static int64_t aion_stat_rc_allocs = 0;
static int64_t aion_stat_rc_frees = 0;
static int64_t aion_stat_rc_incs = 0;
static int64_t aion_stat_rc_decs = 0;
#ifdef AION_SINGLE_THREADED
#define AION_STAT_INC(v) ((v)++)
#else
#define AION_STAT_INC(v) __atomic_add_fetch(&(v), 1, __ATOMIC_RELAXED)
#endif
#else
#define AION_STAT_INC(v) ((void)0)
#endif
// Spawned threads that have not released everything they own yet.
static int64_t aion_threads_running = 0;

#if defined(__GNUC__) || defined(__clang__)
#define AION_NORETURN_COLD __attribute__((noreturn, cold, noinline))
#define AION_NOINLINE_COLD __attribute__((noinline, cold))
#define AION_LIKELY(x) __builtin_expect(!!(x), 1)
#define AION_UNLIKELY(x) __builtin_expect(!!(x), 0)
#else
#define AION_NORETURN_COLD
#define AION_NOINLINE_COLD
#define AION_LIKELY(x) (x)
#define AION_UNLIKELY(x) (x)
#endif

static AION_NORETURN_COLD void aion_fail(const char* msg);

#ifdef AION_MAX_MEM_BYTES
static _Noreturn void aion_mem_over(int64_t cur) {
    fprintf(stderr, "sandbox violation: memory limit exceeded (%lld > %lld bytes)\n", (long long)cur, (long long)AION_MAX_MEM_BYTES);
    exit(98);
}
#endif
static inline void aion_mem_track_add(int64_t bytes) {
    if (AION_UNLIKELY(bytes < 0)) aion_fail("negative allocation size");
    if (bytes == 0) return;
#ifdef AION_MAX_MEM_BYTES
    if (AION_UNLIKELY(bytes > AION_MAX_MEM_BYTES)) {
        fprintf(stderr, "sandbox violation: memory limit exceeded (%lld > %lld bytes)\n", (long long)bytes, (long long)AION_MAX_MEM_BYTES);
        exit(98);
    }
#endif
#ifdef AION_SINGLE_THREADED
    if (AION_UNLIKELY(aion_live_bytes < 0 || bytes > INT64_MAX - aion_live_bytes)) aion_fail("allocation size overflow");
    int64_t cur = (aion_live_bytes += bytes);
#else
    int64_t prev = __atomic_load_n(&aion_live_bytes, __ATOMIC_RELAXED);
    if (AION_UNLIKELY(prev < 0 || bytes > INT64_MAX - prev)) aion_fail("allocation size overflow");
    int64_t cur = __atomic_add_fetch(&aion_live_bytes, bytes, __ATOMIC_RELAXED);
    if (AION_UNLIKELY(cur < 0)) {
        fprintf(stderr, "sandbox violation: memory limit exceeded (overflow)\n");
        exit(98);
    }
#endif
#ifdef AION_MAX_MEM_BYTES
    if (cur > AION_MAX_MEM_BYTES) {
        aion_mem_over(cur);
    }
#else
    (void)cur;
#endif
}

static inline void aion_mem_track_sub(int64_t bytes) {
    if (bytes <= 0) return;
#ifdef AION_SINGLE_THREADED
    aion_live_bytes -= bytes;
#else
    __atomic_sub_fetch(&aion_live_bytes, bytes, __ATOMIC_RELAXED);
#endif
}

// Scratch buffers outside the RC heap, counted against AION_MAX_MEM_BYTES. Always atomic:
// GPU kernels call these from worker threads even in single-threaded programs.
static inline void* aion_scratch_alloc(int64_t count, int64_t elem, int zero) {
    if (count < 0 || elem <= 0 || count > INT64_MAX / elem) aion_fail("allocation size overflow");
    int64_t bytes = count * elem;
#ifdef AION_MAX_MEM_BYTES
    if (AION_UNLIKELY(bytes > AION_MAX_MEM_BYTES)) {
        fprintf(stderr, "sandbox violation: memory limit exceeded (%lld > %lld bytes)\n", (long long)bytes, (long long)AION_MAX_MEM_BYTES);
        exit(98);
    }
#endif
    int64_t prev = __atomic_load_n(&aion_live_bytes, __ATOMIC_RELAXED);
    if (AION_UNLIKELY(prev < 0 || bytes > INT64_MAX - prev)) aion_fail("allocation size overflow");
    int64_t cur = __atomic_add_fetch(&aion_live_bytes, bytes, __ATOMIC_RELAXED);
    if (AION_UNLIKELY(cur < 0)) {
        fprintf(stderr, "sandbox violation: memory limit exceeded (overflow)\n");
        exit(98);
    }
#ifdef AION_MAX_MEM_BYTES
    if (cur > AION_MAX_MEM_BYTES) {
        aion_mem_over(cur);
    }
#else
    (void)cur;
#endif
    void* p = zero ? calloc(count ? (size_t)count : 1U, (size_t)elem) : malloc(bytes ? (size_t)bytes : 1U);
    if (!p) aion_fail("out of memory");
    return p;
}

static inline void aion_scratch_free(void* p, int64_t count, int64_t elem) {
    if (!p) return;
    free(p);
    __atomic_sub_fetch(&aion_live_bytes, count * elem, __ATOMIC_RELAXED);
}

static inline void aion_arena_chunk_release(AionArenaChunk* c) {
    if (!c) return;
#ifdef AION_SINGLE_THREADED
    if (--c->live_refs == 0) {
        aion_mem_track_sub((int64_t)(sizeof(AionArenaChunk) + c->cap));
        free(c);
    }
#else
    if (__atomic_sub_fetch(&c->live_refs, 1, __ATOMIC_ACQ_REL) == 0) {
        aion_mem_track_sub((int64_t)(sizeof(AionArenaChunk) + c->cap));
        free(c);
    }
#endif
}

static inline size_t aion_checked_mul_size(int64_t count, size_t elem_size, const char* what) {
    if (count < 0) aion_fail(what);
    size_t out = 0;
    if (__builtin_mul_overflow((size_t)count, elem_size, &out) || out > (size_t)INT64_MAX) {
        aion_fail(what);
    }
    return out;
}

static inline void* aion_xmalloc(size_t bytes) {
    void* p = malloc(bytes ? bytes : 1);
    if (!p) aion_fail("out of memory");
    return p;
}

static inline void* aion_xrealloc(void* ptr, size_t bytes) {
    void* p = realloc(ptr, bytes ? bytes : 1);
    if (!p) aion_fail("out of memory");
    return p;
}

// Defers registered by a function that has a defer inside a loop, one entry per pass.
typedef struct { int64_t n, cap; int32_t* ids; } AionDefers;

static inline void aion_defers_push(AionDefers* d, int32_t id) {
    if (d->n == d->cap) {
        int64_t nc = d->cap ? d->cap * 2 : 16;
        aion_mem_track_add((nc - d->cap) * (int64_t)sizeof(int32_t));
        d->ids = (int32_t*)aion_xrealloc(d->ids, aion_checked_mul_size(nc, sizeof(int32_t), "defer list size overflow"));
        d->cap = nc;
    }
    d->ids[d->n++] = id;
}

static inline void aion_defers_free(AionDefers* d) {
    aion_mem_track_sub(d->cap * (int64_t)sizeof(int32_t));
    free(d->ids);
    *d = (AionDefers){0};
}

static AION_NOINLINE_COLD AionArenaChunk* aion_arena_grow(AionArenaChunk* cur, size_t need) {
    size_t cap = cur->cap < 262144U ? cur->cap * 2U : 262144U;
    if (cap < need) cap = need;
    aion_mem_track_add((int64_t)(sizeof(AionArenaChunk) + cap));
    AionArenaChunk* nc = (AionArenaChunk*)aion_xmalloc(sizeof(AionArenaChunk) + cap);
    nc->live_refs = 1;
    nc->used = 0;
    nc->cap = cap;
    nc->prev = cur;
    aion_cur_arena = nc;
    return nc;
}

static inline void* aion_rc_alloc(int64_t bytes) {
    if (AION_UNLIKELY(bytes < 0 || (uint64_t)bytes > (uint64_t)INT64_MAX - (uint64_t)sizeof(AionRcHeader))) {
        aion_fail("allocation size overflow");
    }
    aion_mem_track_add(bytes + (int64_t)sizeof(AionRcHeader));
    AionRcHeader* h = NULL;
    AionArenaChunk* ac = aion_cur_arena;
    size_t need = (sizeof(AionRcHeader) + (size_t)bytes + 15U) & ~(size_t)15U;
    if (ac != NULL && need <= 4096U) {
        if (AION_UNLIKELY(ac->used + need > ac->cap)) {
            ac = aion_arena_grow(ac, need);
        }
        h = (AionRcHeader*)((uint8_t*)(ac + 1) + ac->used);
        ac->used += need;
        h->arena = ac;
#ifdef AION_SINGLE_THREADED
        ac->live_refs++;
#else
        __atomic_add_fetch(&ac->live_refs, 1, __ATOMIC_RELAXED);
#endif
    } else {
        h = (AionRcHeader*)malloc(sizeof(AionRcHeader) + (size_t)bytes);
        if (!h) aion_fail("out of memory");
        h->arena = NULL;
    }
    h->rc = 1;
    h->size = bytes;
    h->borrow_state = 0;
#ifdef AION_SINGLE_THREADED
    aion_live_allocs++;
#else
    __atomic_add_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
#endif
    AION_STAT_INC(aion_stat_rc_allocs);
    return (void*)(h + 1);
}

static inline int aion_rc_is_unique(void* ptr) {
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    return h->rc == 1;
#else
    return __atomic_load_n(&h->rc, __ATOMIC_ACQUIRE) == 1;
#endif
}

static inline void aion_rc_inc(void* ptr) {
    AION_STAT_INC(aion_stat_rc_incs);
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    h->rc++;
#else
    __atomic_add_fetch(&h->rc, 1, __ATOMIC_RELAXED);
#endif
}

static inline void aion_rc_dec(void* ptr) {
    AION_STAT_INC(aion_stat_rc_decs);
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (--h->rc == 0) {
        aion_live_allocs--;
        AION_STAT_INC(aion_stat_rc_frees);
        aion_mem_track_sub(h->size + (int64_t)sizeof(AionRcHeader));
        if (h->arena != NULL) aion_arena_chunk_release(h->arena);
        else free(h);
    }
#else
    if (__atomic_sub_fetch(&h->rc, 1, __ATOMIC_ACQ_REL) == 0) {
        __atomic_sub_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
        AION_STAT_INC(aion_stat_rc_frees);
        aion_mem_track_sub(h->size + (int64_t)sizeof(AionRcHeader));
        if (h->arena != NULL) aion_arena_chunk_release(h->arena);
        else free(h);
    }
#endif
}

// Runtime Law of Exclusivity for heap-shared Ref[T] objects:
// prevents simultaneous mutable+mutable or mutable+read aliasing across variables and closures.
static inline void aion_ref_borrow_mut(void* ptr) {
    if (ptr == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (h->borrow_state != 0) aion_fail(AION_MSG_BORROW_DOUBLE);
    h->borrow_state = -1;
#else
    int64_t expected = 0;
    if (!__atomic_compare_exchange_n(&h->borrow_state, &expected, -1, 0, __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE)) {
        aion_fail(AION_MSG_BORROW_DOUBLE);
    }
#endif
}

static inline void aion_ref_release_mut(void* ptr) {
    if (ptr == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    h->borrow_state = 0;
#else
    __atomic_store_n(&h->borrow_state, 0, __ATOMIC_RELEASE);
#endif
}

static inline void aion_ref_borrow_read(void* ptr) {
    if (ptr == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (h->borrow_state < 0) aion_fail(AION_MSG_BORROW_READ);
    h->borrow_state++;
#else
    int64_t cur = __atomic_load_n(&h->borrow_state, __ATOMIC_ACQUIRE);
    for (;;) {
        if (cur < 0) aion_fail(AION_MSG_BORROW_READ);
        if (__atomic_compare_exchange_n(&h->borrow_state, &cur, cur + 1, 1, __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE)) break;
    }
#endif
}

static inline void aion_ref_check_readable(void* ptr) {
    if (ptr == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (h->borrow_state < 0) aion_fail(AION_MSG_BORROW_READ);
#else
    if (__atomic_load_n(&h->borrow_state, __ATOMIC_ACQUIRE) < 0) aion_fail(AION_MSG_BORROW_READ);
#endif
}

static inline void aion_ref_release_read(void* ptr) {
    if (ptr == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    h->borrow_state--;
#else
    __atomic_sub_fetch(&h->borrow_state, 1, __ATOMIC_RELEASE);
#endif
}

static inline int aion_ref_downgrade_or_read(void* ptr) {
    if (ptr == NULL) return 0;
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (h->borrow_state == -1) { h->borrow_state = 1; return 1; }
    h->borrow_state++;
    return 0;
#else
    int64_t cur = __atomic_load_n(&h->borrow_state, __ATOMIC_ACQUIRE);
    if (cur == -1) {
        if (__atomic_compare_exchange_n(&h->borrow_state, &cur, 1, 0, __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE)) return 1;
    }
    aion_ref_borrow_read(ptr);
    return 0;
#endif
}

static inline void aion_ref_undowngrade_or_release(void* ptr, int was_mut) {
    if (ptr == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (was_mut) h->borrow_state = -1;
    else h->borrow_state--;
#else
    if (was_mut) __atomic_store_n(&h->borrow_state, -1, __ATOMIC_RELEASE);
    else __atomic_sub_fetch(&h->borrow_state, 1, __ATOMIC_RELEASE);
#endif
}

static inline void aion_ref_check_writable(void* ptr) {
    if (ptr == NULL) aion_fail(AION_MSG_NIL_REF);
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (h->borrow_state != 0) aion_fail(AION_MSG_BORROW_MUTATE);
#else
    if (__atomic_load_n(&h->borrow_state, __ATOMIC_ACQUIRE) != 0) aion_fail(AION_MSG_BORROW_MUTATE);
#endif
}

static inline void* aion_ref_rd(void* ptr) {
    if (ptr == NULL) aion_fail(AION_MSG_NIL_REF);
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (h->borrow_state < 0) aion_fail(AION_MSG_BORROW_READ);
#else
    if (__atomic_load_n(&h->borrow_state, __ATOMIC_ACQUIRE) < 0) aion_fail(AION_MSG_BORROW_READ);
#endif
    return ptr;
}

static inline void* aion_ref_wr(void* ptr) {
    aion_ref_check_writable(ptr);
    return ptr;
}

static inline void* aion_ref_nonnull(void* ptr) {
    if (ptr == NULL) aion_fail(AION_MSG_NIL_REF);
    return ptr;
}

static inline void aion_ref_check_reborrow_mut(void* ptr) {
    if (ptr == NULL) aion_fail(AION_MSG_NIL_REF);
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (h->borrow_state != -1) aion_fail(AION_MSG_BORROW_DOUBLE);
#else
    if (__atomic_load_n(&h->borrow_state, __ATOMIC_ACQUIRE) != -1) aion_fail(AION_MSG_BORROW_DOUBLE);
#endif
}

// Iterative thread-local drop worklist: prevents C stack overflow when freeing
// arbitrarily deep recursive Ref[T] graphs (e.g. 2M-node linked lists).
typedef struct {
    void* ptr;
    void (*fn)(void*);
} AionDropItem;

static _Thread_local int aion_drop_active = 0;
static _Thread_local AionDropItem aion_drop_fast[256];
static _Thread_local AionDropItem* aion_drop_q = NULL;
static _Thread_local size_t aion_drop_len = 0;
static _Thread_local size_t aion_drop_cap = 0;

static void aion_drop_run(void* ptr, void (*fn)(void*)) {
    if (aion_drop_active) {
        if (AION_LIKELY(aion_drop_len < 256U)) {
            aion_drop_fast[aion_drop_len].ptr = ptr;
            aion_drop_fast[aion_drop_len].fn = fn;
            aion_drop_len++;
            return;
        }
        size_t spill_idx = aion_drop_len - 256U;
        if (spill_idx >= aion_drop_cap) {
            size_t nc = aion_drop_cap ? aion_drop_cap * 2U : 256U;
            aion_mem_track_add((int64_t)((nc - aion_drop_cap) * sizeof(AionDropItem)));
            aion_drop_q = (AionDropItem*)aion_xrealloc(aion_drop_q, nc * sizeof(AionDropItem));
            aion_drop_cap = nc;
        }
        aion_drop_q[spill_idx].ptr = ptr;
        aion_drop_q[spill_idx].fn = fn;
        aion_drop_len++;
        return;
    }
    aion_drop_active = 1;
    fn(ptr);
    while (aion_drop_len > 0) {
        aion_drop_len--;
        AionDropItem it = AION_LIKELY(aion_drop_len < 256U)
            ? aion_drop_fast[aion_drop_len]
            : aion_drop_q[aion_drop_len - 256U];
        it.fn(it.ptr);
    }
    if (AION_UNLIKELY(aion_drop_q != NULL)) {
        aion_mem_track_sub((int64_t)(aion_drop_cap * sizeof(AionDropItem)));
        free(aion_drop_q);
        aion_drop_q = NULL;
        aion_drop_cap = 0;
    }
    aion_drop_active = 0;
}

// Thread-local recursion depth guard: traps cleanly before OS stack overflow.
#ifndef AION_MAX_CALL_DEPTH
#define AION_MAX_CALL_DEPTH 2048
#endif
// One thread-local object, so the two reads below share a single address lookup.
typedef struct { int64_t depth; uintptr_t low; } AionStackGuard;
static _Thread_local AionStackGuard aion_stack_guard = { 0, UINTPTR_MAX };
#define aion_call_depth aion_stack_guard.depth

// Lowest address this thread's frames may reach, leaving room for one large frame and the
// runtime's own calls. 0 means the limit is unknown and only the depth is checked.
static AION_NOINLINE_COLD void aion_stack_check_slow(uintptr_t at) {
    if (aion_stack_guard.low == UINTPTR_MAX) {
        uintptr_t low = 0;
        size_t size = 0;
#if defined(__APPLE__)
        size = pthread_get_stacksize_np(pthread_self());
        low = (uintptr_t)pthread_get_stackaddr_np(pthread_self()) - size;
#elif defined(__linux__)
        pthread_attr_t attr;
        void* base = NULL;
        if (pthread_getattr_np(pthread_self(), &attr) == 0) {
            if (pthread_attr_getstack(&attr, &base, &size) == 0) low = (uintptr_t)base;
            pthread_attr_destroy(&attr);
        }
#endif
        size_t margin = size / 8 < 262144 ? size / 8 : 262144;
        aion_stack_guard.low = low == 0 ? 0 : low + margin;
    }
    if (at < aion_stack_guard.low) aion_fail(AION_MSG_THREAD_STACK);
}

static inline int aion_call_guard_enter(void) {
    if (++aion_stack_guard.depth > AION_MAX_CALL_DEPTH) {
        aion_fail(AION_MSG_RECURSION_LIMIT);
    }
    uintptr_t at = (uintptr_t)__builtin_frame_address(0);
    if (AION_UNLIKELY(at < aion_stack_guard.low)) aion_stack_check_slow(at);
    return 0;
}
static inline void aion_call_guard_exit(int* _unused) {
    (void)_unused;
    aion_call_depth--;
}

// Checked trapping integer arithmetic (prevents C signed overflow UB, silent wraparound
// violating Z-integer proofs, and silent ARM64 hardware sdiv-by-zero == 0).
#define AION_DEFINE_CHECKED_SINT(SUF, CT, MINV) \
static inline CT aion_add_##SUF(CT a, CT b) { CT r; if (__builtin_add_overflow(a, b, &r)) aion_fail(AION_MSG_INT_OVERFLOW); return r; } \
static inline CT aion_sub_##SUF(CT a, CT b) { CT r; if (__builtin_sub_overflow(a, b, &r)) aion_fail(AION_MSG_INT_OVERFLOW); return r; } \
static inline CT aion_mul_##SUF(CT a, CT b) { CT r; if (__builtin_mul_overflow(a, b, &r)) aion_fail(AION_MSG_INT_OVERFLOW); return r; } \
static inline CT aion_neg_##SUF(CT a) { if (a == (MINV)) aion_fail(AION_MSG_INT_OVERFLOW); return (CT)(-a); } \
static inline CT aion_div_##SUF(CT a, CT b) { if (b == 0) aion_fail(AION_MSG_DIV_ZERO); if (a == (MINV) && b == -1) aion_fail(AION_MSG_INT_OVERFLOW); return (CT)(a / b); } \
static inline CT aion_mod_##SUF(CT a, CT b) { if (b == 0) aion_fail(AION_MSG_DIV_ZERO); if (a == (MINV) && b == -1) return 0; return (CT)(a % b); }

#define AION_DEFINE_CHECKED_UINT(SUF, CT) \
static inline CT aion_add_##SUF(CT a, CT b) { CT r; if (__builtin_add_overflow(a, b, &r)) aion_fail(AION_MSG_INT_OVERFLOW); return r; } \
static inline CT aion_sub_##SUF(CT a, CT b) { CT r; if (__builtin_sub_overflow(a, b, &r)) aion_fail(AION_MSG_INT_OVERFLOW); return r; } \
static inline CT aion_mul_##SUF(CT a, CT b) { CT r; if (__builtin_mul_overflow(a, b, &r)) aion_fail(AION_MSG_INT_OVERFLOW); return r; } \
static inline CT aion_neg_##SUF(CT a) { if (a != 0) aion_fail(AION_MSG_INT_OVERFLOW); return 0; } \
static inline CT aion_div_##SUF(CT a, CT b) { if (b == 0) aion_fail(AION_MSG_DIV_ZERO); return (CT)(a / b); } \
static inline CT aion_mod_##SUF(CT a, CT b) { if (b == 0) aion_fail(AION_MSG_DIV_ZERO); return (CT)(a % b); }

AION_DEFINE_CHECKED_SINT(i8,  int8_t,  INT8_MIN)
AION_DEFINE_CHECKED_SINT(i16, int16_t, INT16_MIN)
AION_DEFINE_CHECKED_SINT(i32, int32_t, INT32_MIN)
AION_DEFINE_CHECKED_SINT(i64, int64_t, INT64_MIN)
AION_DEFINE_CHECKED_UINT(u8,  uint8_t)
AION_DEFINE_CHECKED_UINT(u16, uint16_t)
AION_DEFINE_CHECKED_UINT(u32, uint32_t)
AION_DEFINE_CHECKED_UINT(u64, uint64_t)

// Checked, UB-free bit shifts: shift count must be in [0, width).
static inline int64_t aion_shl_i64(int64_t a, int64_t b) {
    if (b < 0 || b >= 64) aion_fail(AION_MSG_SHIFT_RANGE);
    return (int64_t)((uint64_t)a << (unsigned)b);
}
static inline int64_t aion_shr_i64(int64_t a, int64_t b) {
    if (b < 0 || b >= 64) aion_fail(AION_MSG_SHIFT_RANGE);
    if (a >= 0) return (int64_t)((uint64_t)a >> (unsigned)b);
    return ~(int64_t)((~(uint64_t)a) >> (unsigned)b);
}
static inline uint64_t aion_shl_u64(uint64_t a, uint64_t b) {
    if (b >= 64) aion_fail(AION_MSG_SHIFT_RANGE);
    return a << (unsigned)b;
}
static inline uint64_t aion_shr_u64(uint64_t a, uint64_t b) {
    if (b >= 64) aion_fail(AION_MSG_SHIFT_RANGE);
    return a >> (unsigned)b;
}
static inline uint64_t aion_shl_u64_s(uint64_t a, int64_t b) {
    if (b < 0 || b >= 64) aion_fail(AION_MSG_SHIFT_RANGE);
    return a << (unsigned)b;
}
static inline uint64_t aion_shr_u64_s(uint64_t a, int64_t b) {
    if (b < 0 || b >= 64) aion_fail(AION_MSG_SHIFT_RANGE);
    return a >> (unsigned)b;
}

static inline int64_t aion_wrap_add_i64(int64_t a, int64_t b) { return (int64_t)((uint64_t)a + (uint64_t)b); }
static inline int64_t aion_wrap_sub_i64(int64_t a, int64_t b) { return (int64_t)((uint64_t)a - (uint64_t)b); }
static inline int64_t aion_wrap_mul_i64(int64_t a, int64_t b) { return (int64_t)((uint64_t)a * (uint64_t)b); }

// Deterministic, UB-free IEEE 754 float-to-integer conversions matching SPEC §3.4
// (bit-identical across ARM64, x86_64, RISC-V; zero C11 float-cast-overflow UB;
// NaN, +/-Inf, and out-of-range values deterministically yield 0).
static inline int64_t aion_f64_to_i64(double x) {
    uint64_t f = 0;
    memcpy(&f, &x, sizeof(f));
    uint64_t fs = f >> 63;
    uint64_t fm = f & ((1ULL << 52) - 1ULL);
    int fe = (int)((f >> 52) & 0x7ffULL);
    if (fe == 0x7ff) return 0;
    if (fe == 0) return 0;
    fm |= (1ULL << 52);
    fe -= 1023;
    if (fe < 0 || fe > 63) return 0;
    if (fe == 63) {
        // Only -2^63 (fs==1, fm==(1ULL<<52)) fits in int64_t; +2^63 and beyond yield 0.
        if (fs == 1 && fm == (1ULL << 52)) {
            uint64_t umin = (1ULL << 63);
            int64_t vmin = 0;
            memcpy(&vmin, &umin, sizeof(vmin));
            return vmin;
        }
        return 0;
    }
    if (fe > 52) {
        fm <<= (fe - 52);
    } else {
        fm >>= (52 - fe);
    }
    uint64_t uval = fs ? (0ULL - fm) : fm;
    int64_t val = 0;
    memcpy(&val, &uval, sizeof(val));
    return val;
}
static inline uint64_t aion_f64_to_u64(double x) {
    uint64_t f = 0;
    memcpy(&f, &x, sizeof(f));
    uint64_t fs = f >> 63;
    uint64_t fm = f & ((1ULL << 52) - 1ULL);
    int fe = (int)((f >> 52) & 0x7ffULL);
    if (fe == 0x7ff || fe == 0) return 0;
    fm |= (1ULL << 52);
    fe -= 1023;
    if (fe < 0 || fe > 63) return 0;
    if (fs != 0) return 0;
    if (fe > 52) {
        fm <<= (fe - 52);
    } else {
        fm >>= (52 - fe);
    }
    return fm;
}
static inline int8_t aion_f64_to_i8(double x) {
    int64_t v = aion_f64_to_i64(x);
    if (v < -128 || v > 127) return 0;
    return (int8_t)v;
}
static inline int16_t aion_f64_to_i16(double x) {
    int64_t v = aion_f64_to_i64(x);
    if (v < -32768 || v > 32767) return 0;
    return (int16_t)v;
}
static inline int32_t aion_f64_to_i32(double x) {
    int64_t v = aion_f64_to_i64(x);
    if (v < -2147483648LL || v > 2147483647LL) return 0;
    return (int32_t)v;
}
static inline uint8_t aion_f64_to_u8(double x) {
    uint64_t v = aion_f64_to_u64(x);
    if (v > 255ULL) return 0;
    return (uint8_t)v;
}
static inline uint16_t aion_f64_to_u16(double x) {
    uint64_t v = aion_f64_to_u64(x);
    if (v > 65535ULL) return 0;
    return (uint16_t)v;
}
static inline uint32_t aion_f64_to_u32(double x) {
    uint64_t v = aion_f64_to_u64(x);
    if (v > 4294967295ULL) return 0;
    return (uint32_t)v;
}
// The sign of a - b without rounding; NaN when b is NaN, so every comparison but != is false.
static inline __attribute__((unused)) double aion_cmp_i64_f64(int64_t a, double b) {
    if (b != b) return b;
    if (b >= 9223372036854775808.0) return -1;
    if (b < -9223372036854775808.0) return 1;
    int64_t t = (int64_t)b;
    if (a != t) return a < t ? -1 : 1;
    return (double)t - b;
}
static inline __attribute__((unused)) double aion_cmp_u64_f64(uint64_t a, double b) {
    if (b != b) return b;
    if (b >= 18446744073709551616.0) return -1;
    if (b < 0) return 1;
    uint64_t t = (uint64_t)b;
    if (a != t) return a < t ? -1 : 1;
    return (double)t - b;
}
static inline int64_t aion_f32_to_i64(float x) { return aion_f64_to_i64((double)x); }
static inline uint64_t aion_f32_to_u64(float x) { return aion_f64_to_u64((double)x); }
static inline int8_t aion_f32_to_i8(float x) { return aion_f64_to_i8((double)x); }
static inline int16_t aion_f32_to_i16(float x) { return aion_f64_to_i16((double)x); }
static inline int32_t aion_f32_to_i32(float x) { return aion_f64_to_i32((double)x); }
static inline uint8_t aion_f32_to_u8(float x) { return aion_f64_to_u8((double)x); }
static inline uint16_t aion_f32_to_u16(float x) { return aion_f64_to_u16((double)x); }
static inline uint32_t aion_f32_to_u32(float x) { return aion_f64_to_u32((double)x); }

typedef struct {
    AionArenaChunk* saved_prev;
    int active;
} AionArena;

static inline AionArena aion_arena_enter(void) {
    const size_t cap = 4096U;
    AionArenaChunk* prev = aion_cur_arena;
    aion_mem_track_add((int64_t)(sizeof(AionArenaChunk) + cap));
    AionArenaChunk* c = (AionArenaChunk*)aion_xmalloc(sizeof(AionArenaChunk) + cap);
    c->live_refs = 1;
    c->used = 0;
    c->cap = cap;
    c->prev = prev;
    aion_cur_arena = c;
    AionArena a;
    a.saved_prev = prev;
    a.active = 1;
    return a;
}

static inline void aion_arena_exit(AionArena* a) {
    if (a->active) {
        a->active = 0;
        AionArenaChunk* stop = a->saved_prev;
        while (aion_cur_arena != stop && aion_cur_arena != NULL) {
            AionArenaChunk* c = aion_cur_arena;
            aion_cur_arena = c->prev;
            aion_arena_chunk_release(c);
        }
    }
}

typedef struct {
    const char* fn;
    const char* file;
    int64_t line;
} AionTraceFrame;

static _Thread_local AionTraceFrame aion_trace_stack[256];
static _Thread_local int64_t aion_trace_depth = 0;

static inline void aion_trace_push(const char* fn, const char* file, int64_t line) {
    if (aion_trace_depth < 256) {
        aion_trace_stack[aion_trace_depth].fn = fn;
        aion_trace_stack[aion_trace_depth].file = file;
        aion_trace_stack[aion_trace_depth].line = line;
    }
    aion_trace_depth++;
}

static inline void aion_trace_set_line(int64_t line) {
    if (aion_trace_depth > 0 && aion_trace_depth <= 256) {
        aion_trace_stack[aion_trace_depth - 1].line = line;
    }
}

static inline void aion_trace_pop(void) {
    if (aion_trace_depth > 0) aion_trace_depth--;
}

static void aion_fail(const char* msg) {
    fprintf(stderr, "%s\n", msg);
    if (aion_trace_depth > 0) {
        int64_t top = aion_trace_depth < 256 ? aion_trace_depth : 256;
        for (int64_t i = top - 1; i >= 0; i--) {
            fprintf(stderr, "  at %s:%lld (%s)\n",
                aion_trace_stack[i].file ? aion_trace_stack[i].file : "<unknown>",
                (long long)aion_trace_stack[i].line,
                aion_trace_stack[i].fn ? aion_trace_stack[i].fn : "<fn>");
        }
        if (aion_trace_depth > 256) {
            fprintf(stderr, "  ... (%lld more frames)\n", (long long)(aion_trace_depth - 256));
        }
    }
    exit(1);
}

static AION_NORETURN_COLD void aion_fail_oob(const char* kind, int64_t idx, int64_t len) {
    char buf[128];
    snprintf(buf, sizeof(buf), "%s index out of bounds: index %lld, len %lld", kind, (long long)idx, (long long)len);
    aion_fail(buf);
}

// CLI args, string compare, byte file IO, and clean stdout printing.
static int aion_argc = 0;
static char** aion_argv = NULL;

static int64_t aion_args_len(void) { return (int64_t)aion_argc; }
static const char* aion_args_get(int64_t i) {
    if (i < 0 || i >= (int64_t)aion_argc) aion_fail("args_get: index out of bounds");
    return aion_argv[i];
}
static int64_t aion_str_eq(const char* a, const char* b) { return strcmp(a, b) == 0 ? 1 : 0; }
static int64_t aion_print_str(const char* s) { fputs(s, stdout); return 0; }
static int64_t aion_print_i64(int64_t x) { printf("%lld", (long long)x); return 0; }
static int64_t aion_print_f32(float x) { printf("%.6f", (double)x); return 0; }
static int64_t aion_print_byte(int64_t b) { putchar((int)(b & 0xFF)); return 0; }

static int64_t aion_file_len(const char* path) {
    FILE* f = fopen(path, "rb");
    if (!f || fseek(f, 0, SEEK_END) != 0) aion_fail("file_len: open failed");
    int64_t n = (int64_t)ftell(f);
    fclose(f);
    return n;
}

`

// mangleIdent writes a dotted name as one C identifier. A name that already holds "__" is
// escaped, so a function `A__m` and a method `A.m` stay apart.
func mangleIdent(name string) string {
	if strings.Contains(name, "__") {
		return "u_" + strings.NewReplacer("_", "_1", ".", "_2").Replace(name)
	}
	return strings.ReplaceAll(name, ".", "__")
}

type rcTemp struct {
	name string
	ty   string
}

type cscope struct {
	vars         map[string]*cvar
	ownedRC      []rcTemp // managed RC locals (str, slice:*, map:*, enum:*, ref:*, iface:*, fn:*, chan:*, mutex:*) released at exit
	cleanupLines []string // LIFO cleanup statements (e.g. mutex unlocks) run on scope exit, break, continue, return
}

type ctrlTarget struct {
	scopeIdx int
	label    string
	used     bool
}

// cgen lowers checked Aion to C11.
type cgen struct {
	mainPath, root string            // main source file; folder its traces are relative to
	traceFiles     map[string]string // absolute source path -> name in traces
	sandbox        *SandboxPolicy    // the unit's sandbox policy, nil outside sandbox mode
	structs        map[string]*StructDecl
	keyCmps        map[string]bool // structs with a written key order, see keyCmp
	eqs            map[string]bool // structs with a written `==`, see structEq
	eqFns          bytes.Buffer    // the C functions for it
	enums          map[string]*EnumDecl
	ifaces         map[string]*InterfaceDecl
	funcs          map[string]*FnDecl
	buf            *bytes.Buffer
	fn             *FnDecl
	scopes         []*cscope
	usePre         bool
	inEnsures      bool
	traceActive    bool
	curStmtSpan    Span
	err            error
	stmtPre        bytes.Buffer
	stmtTemps      []rcTemp
	tempSeq        int
	breakTargets   []*ctrlTarget
	contTargets    []*ctrlTarget
	defers         []deferSite
	deferList      bool // some defer is in a loop: registrations go on a run-time list
	deferOpen      int  // defers before this index may be registered at the current point
	inDefer        bool
	closID         map[*FnLitExpr]int
	cnames         map[string]int   // times each name was declared in the C function being emitted
	paramVars      map[string]*cvar // parameters of the function being emitted
	alwaysGhost    map[string]bool
	refCaptured     map[string]bool // variables a closure of this function holds by reference
	localNames      map[string]bool // every parameter and local of the function
	pins            map[Expr]cval   // operands already evaluated in source order
	usesConcurrency bool            // true if unit uses Spawn/Chan/Mutex/threads
	cowKnownUnique  map[string]bool // slice vars provably unique (rc==1, non-null, non-mmap) at current point
	pureRefReaders  map[string]bool // free functions provably read-only over Ref[T] (Phase 4b)
	fxMemo         map[Expr]cfx    // per function
	ioFns          map[string]bool // functions that do I/O, locking or an unknown call
	wrFns          map[string]bool // functions that may change memory reached through a Ref
	preSnapshotRCs []rcTemp
	elisions       *ProofElisions
	meaning        *Meaning
	rules          *rulePlan
	fnRules        *fnRules        // plan of the function being emitted; nil where no rule is checked
	deepRule       map[string]bool // memo of holdsRule
	lent           []string        // checks to run after the C call being emitted
	arounds        *[]around       // when set, collects the structs a `mut` place goes through
	inRequires     bool
}

func (g *cgen) exprUsesGhost(e Expr) bool {
	return exprHasGhostRef(e, g.funcs, g.ghostNames())
}

func isProofStmtCall(callee string) bool {
	return callee == "proof_assert" || callee == "unfold" || callee == "fold"
}

func (g *cgen) isErasedGhostStmt(st Stmt) bool {
	switch s := st.(type) {
	case *GhostBlockStmt:
		return true
	case *VarDeclStmt:
		return s.Ghost
	case *AssignStmt:
		return g.isGhostVar(s.Name)
	case *FieldAssignStmt:
		return g.isGhostVar(s.Base)
	case *IndexAssignStmt:
		return g.isGhostVar(s.Base)
	case *ExprStmt:
		if ce, ok := s.Expr.(*CallExpr); ok {
			if fn := g.funcs[ce.Callee]; fn != nil {
				return fn.Ghost
			}
			return isProofStmtCall(ce.Callee)
		}
	}
	return false
}

func buildNative(f *File, outBin string, cSources []string) error {
	return buildNativeCtx(context.Background(), f, outBin, cSources)
}

func findCCompiler() (string, error) {
	if envCC := strings.TrimSpace(os.Getenv("CC")); envCC != "" {
		if p, err := exec.LookPath(envCC); err == nil {
			return p, nil
		}
		return envCC, nil
	}
	for _, cand := range []string{"clang", "/usr/bin/clang", "cc", "gcc"} {
		if p, err := exec.LookPath(cand); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no C compiler found (tried $CC, clang, cc, gcc)")
}

func buildNativeCtx(ctx context.Context, f *File, outBin string, cSources []string) error {
	// The commands refuse this with a better message; no other route may build it either.
	if d := refuseNopanic(f); d != nil {
		return *d
	}
	if name := unjudgedNopanic(f); name != "" {
		return fmt.Errorf("%q is `nopanic`, but the prover has not looked at it", name)
	}
	prelude, body, err := genCSplit(f)
	if err != nil {
		return err
	}
	src := prelude + body
	cc, err := findCCompiler()
	if err != nil {
		return err
	}
	flags := []string{"-O2", "-std=c11", "-ffp-contract=off"}
	if debugInfoFlag {
		flags = []string{"-g", "-O0", "-std=c11", "-ffp-contract=off"}
	} else if devBuildFor(f) {
		flags = []string{"-O0", "-std=c11", "-ffp-contract=off"}
	}
	if strings.Contains(filepath.Base(cc), "clang") {
		flags = append(flags, "-Wno-parentheses-equality")
	}
	var linkFlags []string
	if runtime.GOOS != "darwin" {
		linkFlags = append(linkFlags, "-lm", "-lpthread")
	}
	useMetal := runtime.GOOS == "darwin" && targetMetalFlag
	if runtime.GOOS == "darwin" && (strings.Contains(body, "aion_cap_gpu_") || useMetal) {
		flags = append(flags, "-DAION_USE_ACCELERATE=1")
		linkFlags = append(linkFlags, "-framework", "Accelerate")
	}
	if useMetal {
		flags = append(flags, "-DAION_USE_METAL=1")
		linkFlags = append(linkFlags, "-framework", "Metal", "-framework", "Foundation")
	}

	// Resolve persistent cache root (used for both build cache and runtime PCH).
	hintPath := ""
	if f != nil {
		hintPath = f.Path
	}
	storeRoot := ""
	if !noCacheFlag && !debugInfoFlag && !rcStatsFlag && (f == nil || f.Sandbox == nil) {
		storeRoot = resolveCacheRoot(hintPath)
	}

	// Content-addressed native build cache under `AION_CACHE_DIR` or `<UserCacheDir>/aion/build`,
	// never in the project (resolveCacheRoot). Always bypassed in sandbox mode or debug (-g) builds,
	// and for --c-src.
	cachePath := ""
	if storeRoot != "" && len(cSources) == 0 {
		cacheRoot := strings.TrimSpace(os.Getenv("AION_CACHE_DIR"))
		if cacheRoot == "" {
			cacheRoot = filepath.Join(storeRoot, "build")
		}
		h := sha256.New()
		h.Write([]byte("aion-build-v2\x00"))
		ccResolved, _ := exec.LookPath(cc)
		if ccResolved == "" {
			ccResolved = cc
		}
		h.Write([]byte(ccResolved + "\x00"))
		if st, serr := os.Stat(ccResolved); serr == nil {
			fmt.Fprintf(h, "%d:%d\x00", st.Size(), st.ModTime().UnixNano())
			// Hash small CC wrapper scripts (e.g. scripts/cc_san.sh) so sanitizer wrappers never collide.
			if st.Size() > 0 && st.Size() < 65536 {
				if scriptBytes, rerr := os.ReadFile(ccResolved); rerr == nil {
					h.Write(scriptBytes)
					h.Write([]byte{0})
				}
			}
		}
		h.Write([]byte(strings.Join(flags, " ") + "\x00"))
		h.Write([]byte(strings.Join(linkFlags, " ") + "\x00"))
		h.Write([]byte(src))
		key := hex.EncodeToString(h.Sum(nil))[:24]
		cachePath = filepath.Join(cacheRoot, key+".bin")
		if raw, rerr := os.ReadFile(cachePath); rerr == nil && len(raw) > 0 {
			if werr := writeFileAtomic(outBin, raw, 0o755); werr == nil {
				return nil
			}
		}
	}

	// Content-addressed Clang Precompiled Header (PCH) for the C11 runtime prelude so
	// clang parses only the small generated user body instead of ~160 KB of runtime headers.
	pchPath := ""
	cInput := src
	if storeRoot != "" {
		if p, perr := ensureRuntimePCH(ctx, cc, flags, prelude, storeRoot); perr == nil && p != "" {
			pchPath = p
			cInput = body
		}
	}

	ccTmpDir, err := os.MkdirTemp("", "aion_cc_*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(ccTmpDir)

	tmpC := filepath.Join(ccTmpDir, "prog.c")
	if err := os.WriteFile(tmpC, []byte(cInput), 0o600); err != nil {
		return err
	}

	var extraObjs []string
	if useMetal {
		tmpM := filepath.Join(ccTmpDir, "metal.m")
		tmpO := filepath.Join(ccTmpDir, "metal.o")
		if err := os.WriteFile(tmpM, []byte(aionMetalObjCRuntime), 0o600); err != nil {
			return err
		}
		mout, merr := exec.CommandContext(ctx, cc, "-O2", "-fobjc-arc", "-c", tmpM, "-o", tmpO).CombinedOutput()
		if merr != nil {
			return fmt.Errorf("metal runtime compile failed: %v\n%s", merr, string(mout))
		}
		extraObjs = append(extraObjs, tmpO)
	}

	if debugInfoFlag && runtime.GOOS == "darwin" {
		// On macOS, DWARF lives in .o files until dsymutil collects them into <outBin>.dSYM.
		// Compile to an explicit .o inside ccTmpDir, link, and run dsymutil before cleanup.
		tmpO := filepath.Join(ccTmpDir, "prog.o")
		cArgs := append(append([]string{}, flags...), "-c", tmpC, "-o", tmpO)
		if cout, cerr := exec.CommandContext(ctx, cc, cArgs...).CombinedOutput(); cerr != nil {
			return fmt.Errorf("%s failed: %v\n%s", filepath.Base(cc), cerr, string(cout))
		}
		lArgs := append([]string{}, flags...)
		lArgs = append(lArgs, tmpO)
		lArgs = append(lArgs, cSources...)
		lArgs = append(lArgs, extraObjs...)
		lArgs = append(lArgs, linkFlags...)
		lArgs = append(lArgs, "-o", outBin)
		if lout, lerr := exec.CommandContext(ctx, cc, lArgs...).CombinedOutput(); lerr != nil {
			return fmt.Errorf("%s link failed: %v\n%s", filepath.Base(cc), lerr, string(lout))
		}
		if dsym, derr := exec.LookPath("dsymutil"); derr == nil {
			_ = exec.CommandContext(ctx, dsym, outBin).Run()
		}
	} else {
		args := append([]string{}, flags...)
		if pchPath != "" {
			args = append(args, "-include-pch", pchPath)
		}
		args = append(args, tmpC)
		args = append(args, cSources...)
		args = append(args, extraObjs...)
		args = append(args, linkFlags...)
		args = append(args, "-o", outBin)

		out, err := exec.CommandContext(ctx, cc, args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s failed: %v\n%s", filepath.Base(cc), err, string(out))
		}
	}
	if cachePath != "" {
		if raw, rerr := os.ReadFile(outBin); rerr == nil && len(raw) > 0 {
			_ = writeFileAtomic(cachePath, raw, 0o755)
		}
	}
	return nil
}

var forceAtomicRC bool
var debugInfoFlag bool
var rcStatsFlag bool
var devBuildFlag bool
var noCacheFlag bool
var targetMetalFlag bool

// devBuildFor says whether f is built with -O0: its sandbox policy decides, else --dev.
func devBuildFor(f *File) bool {
	if f != nil && f.Sandbox != nil {
		return f.Sandbox.DevBuild
	}
	return devBuildFlag
}

func usesConcurrency(f *File, reach map[string]bool) bool {
	found := false
	for _, fn := range f.Funcs {
		if !reach[fn.Name] {
			continue
		}
		for _, p := range fn.Params {
			if p.Type.Name == "Spawn" || p.Type.Name == "Chan" || p.Type.Name == "Mutex" {
				return true
			}
		}
		walkCalls(fn.Body, func(c *CallExpr) {
			switch c.Callee {
			case "thread_spawn", "chan_new", "mutex_new", "waitgroup_new",
				"chan_send", "chan_try_send", "chan_recv", "chan_try_recv", "chan_recv_timeout",
				"chan_select", "chan_len", "mutex_get", "mutex_set":
				found = true
			}
			if strings.HasPrefix(c.Callee, "make_chan:") || strings.HasPrefix(c.Callee, "make_mutex:") || strings.HasSuffix(c.Callee, ".spawn") {
				found = true
			}
		})
		if found {
			return true
		}
	}
	return false
}

func genC(f *File) (string, error) {
	prelude, body, err := genCSplit(f)
	if err != nil {
		return "", err
	}
	return prelude + body, nil
}

func genCSplit(f *File) (string, string, error) {
	m, err := requireMeaning(f, "genC")
	if err != nil {
		return "", "", err
	}
	if f.Elisions != nil {
		f.Elisions.Stats = ProofElisionStats{NotConfirmed: m.notConfirmed()}
	}
	g := &cgen{
		structs:  make(map[string]*StructDecl),
		enums:    make(map[string]*EnumDecl),
		ifaces:   make(map[string]*InterfaceDecl),
		funcs:    make(map[string]*FnDecl),
		elisions: f.Elisions,
		meaning:  m,
		mainPath:        f.Path,
		rules:           rulesOf(f),
		sandbox:         f.Sandbox,
		usesConcurrency: unitUsesConcurrency(f),
		pureRefReaders:  computePureRefReaders(f),
	}
	var concreteStructs []*StructDecl
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		concreteStructs = append(concreteStructs, sd)
		g.structs[sd.Name] = sd
	}
	var concreteEnums []*EnumDecl
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		concreteEnums = append(concreteEnums, ed)
		g.enums[ed.Name] = ed
	}
	for _, id := range f.Interfaces {
		g.ifaces[id.Name] = id
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		g.funcs[fn.Name] = fn
	}
	reach := g.reachable()
	customMaps, customChans, customMutexes, customSlices, fnSigs, closures, fnWraps := g.collectMapsAndClosures(f, reach)

	var head bytes.Buffer
	if simModeFlag {
		head.WriteString("#define AION_SIM_MODE 1\n")
	} else if !forceAtomicRC && !usesConcurrency(f, reach) && len(customChans) == 0 && len(customMutexes) == 0 {
		head.WriteString("#define AION_SINGLE_THREADED 1\n")
	}
	if rcStatsFlag {
		head.WriteString("#define AION_RC_STATS 1\n")
	}
	if g.sandbox != nil {
		head.WriteString(g.sandbox.cDefines())
	}
	hasStructInvs := false
	for _, sd := range f.Structs {
		if len(sd.Invariants) > 0 {
			hasStructInvs = true
			break
		}
	}
	emitCheckKindMacrosC(&head, hasStructInvs, false)
	head.WriteString(aionCRuntimeHeader)
	head.WriteString(aionCSysRuntime)
	head.WriteString(aionCNetRuntime)
	head.WriteString(aionCThreadsRuntime)
	head.WriteString(aionCCapsRuntime)
	head.WriteString(aionCNetUnixRuntime)
	if hasStructInvs {
		head.WriteString(wideRuntimeC)
	}
	if g.sandbox != nil {
		head.WriteString(aionCSandboxOSRuntime)
	}
	if simModeFlag {
		head.WriteString(aionCSimRuntime)
	}

	var out bytes.Buffer
	for _, mt := range customMaps {
		cname := mapCType(mt)
		fmt.Fprintf(&out, "typedef struct %sBody* %s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_inc(%s m);\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_dec(%s m);\n", cname, cname)
	}
	for _, st := range customSlices {
		cname := cType(st)
		fmt.Fprintf(&out, "typedef struct %sBody* %s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_inc(%s s);\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_dec(%s s);\n", cname, cname)
	}
	for _, cht := range customChans {
		cname := chanCType(cht)
		fmt.Fprintf(&out, "typedef struct %sBody* %s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_inc(%s c);\n", cname, cname)
		fmt.Fprintf(&out, "static void %s_dec(%s c);\n", cname, cname)
		fmt.Fprintf(&out, "typedef struct AionSlice_%sBody* AionSlice_%s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_inc(AionSlice_%s s);\n", cname, cname)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_dec(AionSlice_%s s);\n", cname, cname)
	}
	for _, mut := range customMutexes {
		cname := mutexCType(mut)
		fmt.Fprintf(&out, "typedef struct %sBody* %s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_inc(%s m);\n", cname, cname)
		fmt.Fprintf(&out, "static void %s_dec(%s m);\n", cname, cname)
		fmt.Fprintf(&out, "typedef struct AionSlice_%sBody* AionSlice_%s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_inc(AionSlice_%s s);\n", cname, cname)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_dec(AionSlice_%s s);\n", cname, cname)
	}
	// Emit interface fat-pointer typedefs early (with forward-declared vtables) so structs/slices can hold interfaces,
	// while full vtable definitions come after structs/enums so interface methods can take/return structs by value.
	for _, id := range f.Interfaces {
		g.emitIfaceFwd(&out, id)
	}
	// Forward declare all structs, enums, slices, Ref[S] RC helpers, and _inc/_dec prototypes first
	// so mutually referencing structs/enums and recursive Ref[Node] compile cleanly in C11.
	for _, sd := range concreteStructs {
		fmt.Fprintf(&out, "typedef struct AionStruct_%s AionStruct_%s;\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "typedef struct AionSlice_%sBody* AionSlice_%s;\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void aion_struct_%s_inc(AionStruct_%s x);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void aion_struct_%s_dec(AionStruct_%s x);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_inc(AionSlice_%s s);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_dec(AionSlice_%s s);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void aion_ref_%s_inc(AionStruct_%s* p);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void aion_ref_%s_dec(AionStruct_%s* p);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "AION_DEFINE_SLICE(AionSlice_Ref_%s, AionStruct_%s*, NULL, aion_ref_%s_inc(_e), aion_ref_%s_dec(_e))\n", sd.Name, sd.Name, sd.Name, sd.Name)
	}
	for _, ed := range concreteEnums {
		fmt.Fprintf(&out, "typedef struct AionEnum_%s AionEnum_%s;\n", ed.Name, ed.Name)
		fmt.Fprintf(&out, "typedef struct AionSlice_%sBody* AionSlice_%s;\n", ed.Name, ed.Name)
		fmt.Fprintf(&out, "static inline void aion_enum_%s_inc(AionEnum_%s x);\n", ed.Name, ed.Name)
		fmt.Fprintf(&out, "static inline void aion_enum_%s_dec(AionEnum_%s x);\n", ed.Name, ed.Name)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_inc(AionSlice_%s s);\n", ed.Name, ed.Name)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_dec(AionSlice_%s s);\n", ed.Name, ed.Name)
	}
	for _, st := range fnSigs {
		g.emitFnSigType(&out, st)
	}
	// Emit struct and enum value-type definitions in combined topological dependency order so
	// structs embedding enums, enums carrying structs, and enums carrying enums all compile in C11.
	orderedStructs, orderedEnums, orderedDecls := topoSortValueTypes(concreteStructs, concreteEnums)
	for _, item := range orderedDecls {
		if item.sd != nil {
			sd := item.sd
			fmt.Fprintf(&out, "struct AionStruct_%s {\n", sd.Name)
			if len(sd.Fields) == 0 {
				fmt.Fprintf(&out, "    uint8_t _empty;\n")
			}
			for _, fld := range sd.Fields {
				fmt.Fprintf(&out, "    %s %s;\n", cType(g.valTy(fld.Type)), cIdent(fld.Name))
			}
			fmt.Fprintf(&out, "};\n\n")
		} else if item.ed != nil {
			g.emitEnumStructDef(&out, item.ed)
		}
	}
	for _, sd := range orderedStructs {
		g.emitStructHelpers(&out, sd)
	}
	for _, ed := range orderedEnums {
		g.emitEnumHelpers(&out, ed)
	}
	eqAt := out.Len()
	for _, id := range f.Interfaces {
		g.emitIfaceVTable(&out, id)
	}
	for _, st := range customSlices {
		g.emitCustomSliceDef(&out, st)
	}
	for _, mt := range customMaps {
		g.emitCustomMap(&out, mt)
	}
	for _, cht := range customChans {
		g.emitChanDef(&out, cht)
	}
	for _, mut := range customMutexes {
		g.emitMutexDef(&out, mut)
	}
	for _, id := range f.Interfaces {
		for _, m := range id.Methods {
			if len(m.RetTypes) > 1 {
				fmt.Fprintf(&out, "struct %s {\n", g.ifaceRetC(id.Name, m))
				g.emitRetFields(&out, m.RetTypes)
				fmt.Fprintf(&out, "};\n")
			}
		}
	}
	for _, fn := range f.Funcs {
		if (reach[fn.Name] || fn.ExternABI == "C") && len(fn.RetTypes) > 1 {
			fmt.Fprintf(&out, "typedef struct {\n")
			g.emitRetFields(&out, fn.RetTypes)
			fmt.Fprintf(&out, "} AionRet_%s;\n", mangleIdent(fn.Name))
		}
	}
	if slices.ContainsFunc(f.Funcs, func(fn *FnDecl) bool { return fn.ExternABI == "C" }) {
		out.WriteString("#define AION_STR_(x) #x\n#define AION_STR(x) AION_STR_(x)\n")
	}
	for _, fn := range f.Funcs {
		if fn.Ghost {
			continue
		}
		if fn.ExternABI == "C" {
			// A name of its own in C, so that it cannot clash with a header or another package.
			cn := fn.Name[strings.LastIndexByte(fn.Name, '.')+1:]
			fmt.Fprintf(&out, "extern %s __asm__(AION_STR(__USER_LABEL_PREFIX__) %q);\n", g.sig(fn, cFuncName(fn.Name)), cn)
		} else if reach[fn.Name] {
			fmt.Fprintf(&out, "static %s;\n", g.sig(fn, cFuncName(fn.Name)))
		}
	}
	out.WriteString("\n")
	g.emitRuleFns(&out, orderedStructs, orderedEnums, true)
	g.emitEnumValidFns(&out, orderedStructs, orderedEnums, true)
	// Emit concrete-type vtable trampolines & boxing helpers for every (interface, struct) pair.
	for _, id := range f.Interfaces {
		for _, sd := range concreteStructs {
			g.emitIfaceImpl(&out, id, sd, reach)
		}
	}
	for _, wn := range fnWraps {
		g.emitFnWrap(&out, wn)
	}
	for cid := len(closures) - 1; cid >= 0; cid-- {
		g.emitClosure(&out, closures[cid], cid)
	}

	g.emitRuleFns(&out, orderedStructs, orderedEnums, false)
	g.emitEnumValidFns(&out, orderedStructs, orderedEnums, false)
	for _, fn := range f.Funcs {
		if fn.Ghost {
			continue
		}
		if fn.ExternABI == "" && reach[fn.Name] {
			g.emitFn(&out, fn)
		}
	}
	if g.err != nil {
		return "", "", g.err
	}
	if g.funcs["main"] == nil {
		return "", "", fmt.Errorf("missing entry point: func main is not defined")
	}

	mainCall := "aion_main()"
	if mainFn := g.funcs["main"]; mainFn != nil && len(mainFn.Params) == 1 && mainFn.Params[0].Type.Name == "OS" {
		mainCall = "aion_main((AionCapOS){1})"
	}
	simInitCall := ""
	simShutdownCall := ""
	if simModeFlag {
		simInitCall = "    sim_init();\n"
		simShutdownCall = "    sim_shutdown();\n"
	} else if g.sandbox != nil {
		simInitCall = "    aion_sandbox_os_init();\n"
	}
	fmt.Fprintf(&out, `int main(int argc, char** argv) {
    aion_argc = argc;
    aion_argv = argv;
%s    int64_t code = %s;
%s    // A thread that still runs owns memory legitimately, so there is no leak verdict then.
    if (__atomic_load_n(&aion_threads_running, __ATOMIC_ACQUIRE) == 0 && aion_live_allocs != 0) {
        fprintf(stderr, "aion leak detected: %%lld live allocs\n", (long long)aion_live_allocs);
        return 99;
    }
#ifdef AION_RC_STATS
    fprintf(stderr, "[aion rc-stats] allocs=%%lld frees=%%lld incs=%%lld decs=%%lld live=%%lld\n",
        (long long)aion_stat_rc_allocs, (long long)aion_stat_rc_frees,
        (long long)aion_stat_rc_incs, (long long)aion_stat_rc_decs,
        (long long)aion_live_allocs);
#endif
    return (int)code;
}
`, simInitCall, mainCall, simShutdownCall)
	tailBytes := slices.Insert(out.Bytes(), eqAt, g.eqFns.Bytes()...)
	needCrypto := bytes.Contains(tailBytes, []byte("aion_ed25519_")) || bytes.Contains(tailBytes, []byte("aion_csprng_bytes"))
	needGPU := targetMetalFlag || bytes.Contains(tailBytes, []byte("aion_cap_gpu_")) || bytes.Contains(tailBytes, []byte("aion_cap_os_gpu("))
	needSimd := bytes.Contains(tailBytes, []byte("aion_simd_")) || bytes.Contains(tailBytes, []byte("AionU8x")) || bytes.Contains(tailBytes, []byte("AionF32x4")) || bytes.Contains(tailBytes, []byte("AionI32x4"))
	if needCrypto {
		head.WriteString(aionCCryptoRuntime)
	}
	if needGPU {
		head.WriteString(aionCGPURuntime)
	}
	if needSimd {
		for _, info := range checkKindTable {
			if strings.HasPrefix(info.CMacro, "AION_MSG_SIMD_") {
				fmt.Fprintf(&head, "#define %s %s\n", info.CMacro, cStrLit(info.Message))
			}
		}
		head.WriteString(aionCSimdRuntime)
	}
	return head.String(), string(tailBytes), nil
}

// reachable returns the functions called transitively from main; unreachable fns are not emitted.
func (g *cgen) reachable() map[string]bool {
	reach := map[string]bool{}
	var visit func(name string)
	visit = func(name string) {
		fn, ok := g.funcs[name]
		if !ok || reach[name] || fn.ExternABI != "" || fn.Ghost {
			return
		}
		reach[name] = true
		onCall := func(c *CallExpr) {
			if callee, ok := g.funcs[c.Callee]; ok {
				if !callee.Ghost {
					visit(c.Callee)
				}
			} else if dot := strings.IndexByte(c.Callee, '.'); dot > 0 {
				// Imported functions skip checker desugaring, so `recv.meth(...)`
				// may still appear un-rewritten; mark matching methods reachable.
				suffix := c.Callee[dot:]
				for fname, cand := range g.funcs {
					if cand.Recv != nil && strings.HasSuffix(fname, suffix) {
						visit(fname)
					}
				}
			}
		}
		walkRuntimeCalls(fn.Body, g.funcs, onCall)
		for _, ct := range fn.Contracts { // checked at run time when not proven
			walkExprCalls(ct.Expr, onCall)
		}
		// Mark any top-level function referenced as a first-class value anywhere
		// (variable init, assignment, struct/enum literal, call arg, return, closure).
		walkIdentRefs(fn.Body, func(idName string) {
			if _, isFn := g.funcs[idName]; isFn {
				visit(idName)
			}
		})
	}
	visit("main")
	for _, sd := range g.structs {
		for _, pt := range g.rules.partsOf(sd).run {
			visitExpr(pt.expr, func(e Expr) {
				if ce, ok := e.(*CallExpr); ok {
					visit(ce.Callee)
				} else {
					visit(exprBaseName(e))
				}
			}, nil)
		}
	}
	// Mark all methods of concrete structs that structurally implement any interface as reachable.
	for _, id := range g.ifaces {
		for _, sd := range g.structs {
			if g.implementsIface(sd.Name, id) {
				for _, m := range id.Methods {
					if mfn := g.findIfaceMethod(sd.Name, m.Name); mfn != nil {
						visit(mfn.Name)
					}
				}
			}
		}
	}
	return reach
}

func walkExprCalls(e Expr, f func(*CallExpr)) {
	if e == nil {
		return
	}
	switch ex := e.(type) {
	case *CallExpr:
		f(ex)
		for _, a := range ex.Args {
			walkExprCalls(a.Expr, f)
		}
	case *BinaryExpr:
		walkExprCalls(ex.Left, f)
		walkExprCalls(ex.Right, f)
	case *UnaryExpr:
		walkExprCalls(ex.X, f)
	case *IndexExpr:
		if ex.BaseExpr != nil {
			walkExprCalls(ex.BaseExpr, f)
		}
		walkExprCalls(ex.Index, f)
		for _, r := range ex.Rest {
			walkExprCalls(r, f)
		}
	case *FieldExpr:
		walkExprCalls(ex.X, f)
	case *SliceExpr:
		if ex.Lo != nil {
			walkExprCalls(ex.Lo, f)
		}
		if ex.Hi != nil {
			walkExprCalls(ex.Hi, f)
		}
	case *StructLitExpr:
		for _, fld := range ex.Fields {
			walkExprCalls(fld.Value, f)
		}
	case *FnLitExpr:
		walkCalls(ex.Body, f)
	case *QuantExpr:
		walkExprCalls(ex.Collection, f)
		walkExprCalls(ex.Where, f)
		walkExprCalls(ex.Body, f)
	}
}

func walkCalls(stmts []Stmt, f func(*CallExpr)) {
	expr := func(e Expr) { walkExprCalls(e, f) }
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			expr(s.Init)
		case *MultiVarDeclStmt:
			expr(s.Init)
		case *MultiAssignStmt:
			expr(s.Init)
		case *AssignStmt:
			expr(s.Value)
		case *FieldAssignStmt:
			expr(s.Value)
		case *IndexAssignStmt:
			expr(s.Index)
			for _, r := range s.Rest {
				expr(r)
			}
			expr(s.Value)
		case *ReturnStmt:
			if len(s.Values) > 0 {
				for _, v := range s.Values {
					expr(v)
				}
			} else if s.Value != nil {
				expr(s.Value)
			}
		case *ExprStmt:
			expr(s.Expr)
		case *IfStmt:
			expr(s.Cond)
			walkCalls(s.Then, f)
			walkCalls(s.Else, f)
		case *MatchStmt:
			expr(s.Expr)
			for _, arm := range s.Arms {
				walkCalls(arm.Body, f)
			}
		case *SwitchStmt:
			if s.Expr != nil {
				expr(s.Expr)
			}
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					expr(v)
				}
				walkCalls(sc.Body, f)
			}
		case *WhileStmt:
			expr(s.Cond)
			for _, inv := range s.Invariants {
				expr(inv.Expr)
			}
			walkCalls(s.Body, f)
		case *RegionStmt:
			walkCalls(s.Body, f)
		case *GhostBlockStmt:
			walkCalls(s.Body, f)
		case *DeferStmt:
			walkCalls([]Stmt{s.Stmt}, f)
		case *WithStmt:
			expr(s.Target)
			walkCalls(s.Body, f)
		}
	}
}

func walkIdentRefs(stmts []Stmt, f func(string)) {
	var expr func(e Expr)
	expr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			f(ex.Name)
		case *CallExpr:
			for _, a := range ex.Args {
				expr(a.Expr)
			}
		case *BinaryExpr:
			expr(ex.Left)
			expr(ex.Right)
		case *UnaryExpr:
			expr(ex.X)
		case *IndexExpr:
			expr(ex.BaseExpr)
			expr(ex.Index)
			for _, r := range ex.Rest {
				expr(r)
			}
		case *FieldExpr:
			expr(ex.X)
		case *SliceExpr:
			expr(ex.Lo)
			expr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				expr(fld.Value)
			}
		case *FnLitExpr:
			walkIdentRefs(ex.Body, f)
		}
	}
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			expr(s.Init)
		case *MultiVarDeclStmt:
			expr(s.Init)
		case *AssignStmt:
			expr(s.Value)
		case *MultiAssignStmt:
			expr(s.Init)
		case *FieldAssignStmt:
			expr(s.Value)
		case *IndexAssignStmt:
			expr(s.Index)
			for _, r := range s.Rest {
				expr(r)
			}
			expr(s.Value)
		case *ReturnStmt:
			expr(s.Value)
			for _, v := range s.Values {
				expr(v)
			}
		case *ExprStmt:
			expr(s.Expr)
		case *IfStmt:
			expr(s.Cond)
			walkIdentRefs(s.Then, f)
			walkIdentRefs(s.Else, f)
		case *WhileStmt:
			expr(s.Cond)
			walkIdentRefs(s.Body, f)
		case *SwitchStmt:
			expr(s.Expr)
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					expr(v)
				}
				walkIdentRefs(sc.Body, f)
			}
		case *MatchStmt:
			expr(s.Expr)
			for _, arm := range s.Arms {
				walkIdentRefs(arm.Body, f)
			}
		case *RegionStmt:
			walkIdentRefs(s.Body, f)
		case *DeferStmt:
			walkIdentRefs([]Stmt{s.Stmt}, f)
		case *WithStmt:
			expr(s.Target)
			walkIdentRefs(s.Body, f)
		}
	}
}

func cFuncName(name string) string {
	if name == "main" {
		return "aion_main"
	}
	return "aion_fn_" + mangleIdent(name)
}

func valTy(t TypeRef) string {
	if t.Name == "" {
		return "i64"
	}
	return t.Name
}

func (g *cgen) sliceValTyFromDType(dt string) string {
	switch {
	case strings.HasPrefix(dt, "Slice:"):
		return "slice:" + g.sliceValTyFromDType(strings.TrimPrefix(dt, "Slice:"))
	case strings.HasPrefix(dt, "Ref:"):
		return "slice:ref:" + strings.TrimPrefix(dt, "Ref:")
	case strings.HasPrefix(dt, "Chan:"):
		return "slice:chan:" + strings.TrimPrefix(dt, "Chan:")
	case strings.HasPrefix(dt, "Mutex:"):
		return "slice:mutex:" + strings.TrimPrefix(dt, "Mutex:")
	case strings.HasPrefix(dt, "Map:"):
		return "slice:map:" + strings.TrimPrefix(dt, "Map:")
	default:
		return "slice:" + dt
	}
}

func (g *cgen) valTy(t TypeRef) string {
	if isCapType(t.Name) {
		return "cap:" + t.Name
	}
	if t.Name == "Func" {
		return g.fnValTyOf(t)
	}
	if t.Name == "Ref" {
		return "ref:" + t.DType
	}
	if t.Name == "Slice" {
		if len(t.Inner) == 1 && t.Inner[0] != nil {
			in := *t.Inner[0]
			if in.Name == "Func" {
				return "slice:" + g.fnValTyOf(in)
			}
			if in.Name == "Slice" {
				return "slice:" + g.valTy(in)
			}
		}
		return g.sliceValTyFromDType(g.containerKey(t))
	}
	if t.Name == "Map" {
		return "map:" + g.containerKey(t)
	}
	if t.Name == "IdMap" {
		return "idmap"
	}
	if t.Name == weakCell {
		return "weak"
	}
	if t.Name == "Chan" {
		return "chan:" + g.containerKey(t)
	}
	if t.Name == "Mutex" {
		return "mutex:" + g.containerKey(t)
	}
	if t.Name != "" {
		if _, ok := g.structs[t.Name]; ok {
			return "struct:" + t.Name
		}
		if _, ok := g.enums[t.Name]; ok {
			return "enum:" + t.Name
		}
		if _, ok := g.ifaces[t.Name]; ok {
			return "iface:" + t.Name
		}
	}
	return valTy(t)
}

func (g *cgen) structHasRCSeen(name string, seen map[string]bool) bool {
	if seen[name] {
		return false
	}
	seen[name] = true
	sd, ok := g.structs[name]
	if !ok {
		return false
	}
	for _, fld := range sd.Fields {
		ft := g.valTy(fld.Type)
		if ft == "str" || ft == "idmap" || ft == "weak" || isCapManagedRC(ft) || strings.HasPrefix(ft, "slice:") || strings.HasPrefix(ft, "map:") || strings.HasPrefix(ft, "chan:") || strings.HasPrefix(ft, "mutex:") || strings.HasPrefix(ft, "enum:") || strings.HasPrefix(ft, "ref:") || strings.HasPrefix(ft, "iface:") || strings.HasPrefix(ft, "fn:") {
			return true
		}
		if strings.HasPrefix(ft, "struct:") {
			if g.structHasRCSeen(strings.TrimPrefix(ft, "struct:"), seen) {
				return true
			}
		}
	}
	return false
}

func (g *cgen) structHasRC(name string) bool {
	return g.structHasRCSeen(name, map[string]bool{})
}

func (g *cgen) isManagedRC(ty string) bool {
	if ty == "str" || ty == "idmap" || ty == "weak" || isCapManagedRC(ty) || strings.HasPrefix(ty, "slice:") || strings.HasPrefix(ty, "map:") || strings.HasPrefix(ty, "chan:") || strings.HasPrefix(ty, "mutex:") || strings.HasPrefix(ty, "enum:") || strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "iface:") || strings.HasPrefix(ty, "fn:") {
		return true
	}
	if strings.HasPrefix(ty, "struct:") {
		return g.structHasRC(strings.TrimPrefix(ty, "struct:"))
	}
	return false
}

func (g *cgen) sliceElemValTy(sliceTy string) string {
	dt := strings.TrimPrefix(sliceTy, "slice:")
	if strings.HasPrefix(dt, "slice:") || strings.HasPrefix(dt, "map:") || strings.HasPrefix(dt, "fn:") || strings.HasPrefix(dt, "ref:") || strings.HasPrefix(dt, "chan:") || strings.HasPrefix(dt, "mutex:") {
		return dt
	}
	switch dt {
	case "u8", "i8", "i16", "i32", "i64", "u16", "u32", "u64", "f32", "f64", "bool", "str", "u8x16", "u8x32", "f32x4", "i32x4":
		return dt
	}
	if _, ok := g.structs[dt]; ok {
		return "struct:" + dt
	}
	if _, ok := g.enums[dt]; ok {
		return "enum:" + dt
	}
	if _, ok := g.ifaces[dt]; ok {
		return "iface:" + dt
	}
	return dt
}

func (g *cgen) rcInc(expr, ty string) string {
	switch {
	case ty == "str":
		return fmt.Sprintf("aion_str_inc(%s)", expr)
	case ty == "idmap":
		return fmt.Sprintf("AionIdMap_inc(%s)", expr)
	case ty == "weak":
		return fmt.Sprintf("aion_weak_inc(%s)", expr)
	case ty == "cap:Dir":
		return fmt.Sprintf("aion_cap_dir_inc(%s)", expr)
	case ty == "cap:Rand":
		return fmt.Sprintf("aion_cap_rand_inc(%s)", expr)
	case strings.HasPrefix(ty, "slice:"), strings.HasPrefix(ty, "map:"), strings.HasPrefix(ty, "chan:"), strings.HasPrefix(ty, "mutex:"):
		return fmt.Sprintf("%s_inc(%s)", cType(ty), expr)
	case strings.HasPrefix(ty, "enum:"):
		return fmt.Sprintf("aion_enum_%s_inc(%s)", strings.TrimPrefix(ty, "enum:"), expr)
	case strings.HasPrefix(ty, "ref:"):
		return fmt.Sprintf("aion_ref_%s_inc(%s)", strings.TrimPrefix(ty, "ref:"), expr)
	case strings.HasPrefix(ty, "iface:"):
		return fmt.Sprintf("aion_iface_%s_inc(%s)", strings.TrimPrefix(ty, "iface:"), expr)
	case strings.HasPrefix(ty, "fn:"):
		return fmt.Sprintf("%s_inc(%s)", fnCType(ty), expr)
	case strings.HasPrefix(ty, "struct:"):
		return fmt.Sprintf("aion_struct_%s_inc(%s)", strings.TrimPrefix(ty, "struct:"), expr)
	}
	return "(void)0"
}

func (g *cgen) rcDec(expr, ty string) string {
	switch {
	case ty == "str":
		return fmt.Sprintf("aion_str_dec(%s)", expr)
	case ty == "idmap":
		return fmt.Sprintf("AionIdMap_dec(%s)", expr)
	case ty == "weak":
		return fmt.Sprintf("aion_weak_dec(%s)", expr)
	case ty == "cap:Dir":
		return fmt.Sprintf("aion_cap_dir_dec(%s)", expr)
	case ty == "cap:Rand":
		return fmt.Sprintf("aion_cap_rand_dec(%s)", expr)
	case strings.HasPrefix(ty, "slice:"), strings.HasPrefix(ty, "map:"), strings.HasPrefix(ty, "chan:"), strings.HasPrefix(ty, "mutex:"):
		return fmt.Sprintf("%s_dec(%s)", cType(ty), expr)
	case strings.HasPrefix(ty, "enum:"):
		return fmt.Sprintf("aion_enum_%s_dec(%s)", strings.TrimPrefix(ty, "enum:"), expr)
	case strings.HasPrefix(ty, "ref:"):
		return fmt.Sprintf("aion_ref_%s_dec(%s)", strings.TrimPrefix(ty, "ref:"), expr)
	case strings.HasPrefix(ty, "iface:"):
		return fmt.Sprintf("aion_iface_%s_dec(%s)", strings.TrimPrefix(ty, "iface:"), expr)
	case strings.HasPrefix(ty, "fn:"):
		return fmt.Sprintf("%s_dec(%s)", fnCType(ty), expr)
	case strings.HasPrefix(ty, "struct:"):
		return fmt.Sprintf("aion_struct_%s_dec(%s)", strings.TrimPrefix(ty, "struct:"), expr)
	}
	return "(void)0"
}

func (g *cgen) hoistTemp(expr, ty string) string {
	g.tempSeq++
	name := fmt.Sprintf("_t_%d", g.tempSeq)
	fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(ty), name, expr)
	g.stmtTemps = append(g.stmtTemps, rcTemp{name: name, ty: ty})
	return name
}

func (g *cgen) zeroInitFieldExpr(ft string) string {
	return g.zeroInitFieldExprSeen(ft, nil)
}

func (g *cgen) zeroInitFieldExprSeen(ft string, seen map[string]bool) string {
	switch {
	case ft == "str":
		return `aion_str_lit("")`
	case strings.HasPrefix(ft, "slice:"):
		return g.hoistTemp(fmt.Sprintf("%s_new(0)", cType(ft)), ft)
	case strings.HasPrefix(ft, "map:"):
		return g.hoistTemp(fmt.Sprintf("%s_new()", cType(ft)), ft)
	case ft == "idmap":
		return g.hoistTemp("AionIdMap_new()", ft)
	case strings.HasPrefix(ft, "struct:"):
		sn := strings.TrimPrefix(ft, "struct:")
		sd, ok := g.structs[sn]
		if !ok {
			return ""
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen[sn] {
			return ""
		}
		seen[sn] = true
		defer delete(seen, sn)
		var subInits []string
		for _, sf := range sd.Fields {
			if z := g.zeroInitFieldExprSeen(g.valTy(sf.Type), seen); z != "" {
				subInits = append(subInits, fmt.Sprintf(".%s = %s", cIdent(sf.Name), z))
			}
		}
		if len(subInits) == 0 {
			return ""
		}
		return fmt.Sprintf("(AionStruct_%s){%s}", sn, strings.Join(subInits, ", "))
	}
	return ""
}

func (g *cgen) flushPre(indent string) {
	if g.stmtPre.Len() == 0 {
		return
	}
	for _, ln := range strings.Split(strings.TrimSuffix(g.stmtPre.String(), "\n"), "\n") {
		fmt.Fprintf(g.buf, "%s%s\n", indent, ln)
	}
	g.stmtPre.Reset()
}

func (g *cgen) flushTemps(indent string) {
	for i := len(g.stmtTemps) - 1; i >= 0; i-- {
		t := g.stmtTemps[i]
		fmt.Fprintf(g.buf, "%s%s;\n", indent, g.rcDec(t.name, t.ty))
	}
	g.stmtTemps = nil
}

func (g *cgen) resolveCall(ce *CallExpr) (*FnDecl, []CallArg, bool) {
	if g.localFn(ce.Callee) != nil {
		return nil, nil, false
	}
	if fn, ok := g.funcs[ce.Callee]; ok {
		return fn, ce.Args, true
	}
	if idx := strings.IndexByte(ce.Callee, '.'); idx > 0 {
		recvName := ce.Callee[:idx]
		methName := ce.Callee[idx+1:]
		if ty, ok := g.lookupOpt(recvName); ok && (strings.HasPrefix(ty, "struct:") || isStructPtr(ty) || strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "enum:")) {
			sn := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(ty, "structptr:"), "struct:"), "ref:"), "enum:")
			if mfn := g.findIfaceMethod(sn, methName); mfn != nil {
				recvExpr := &IdentExpr{Name: recvName, Span: ce.Span}
				if cm := g.meaning.Calls[ce]; cm != nil && cm.MethodRecv != nil {
					recvExpr = cm.MethodRecv
				}
				args := append([]CallArg{{
					Mode: mfn.Params[0].Mode,
					Expr: recvExpr,
					Span: ce.Span,
				}}, ce.Args...)
				return mfn, args, true
			}
		}
	}
	return nil, nil, false
}

func (g *cgen) findIfaceMethod(structName, methName string) *FnDecl {
	if fn, ok := g.funcs[structName+"."+methName]; ok {
		return fn
	}
	if fn, ok := g.funcs["Ref_"+structName+"."+methName]; ok {
		return fn
	}
	return nil
}

func (g *cgen) implementsIface(structName string, id *InterfaceDecl) bool {
	for _, m := range id.Methods {
		mfn := g.findIfaceMethod(structName, m.Name)
		if mfn == nil || len(mfn.Params)-1 != len(m.Params) || ghostParam(mfn) != nil {
			return false
		}
		if len(mfn.RetTypes) != len(m.RetTypes) || cType(g.valTy(mfn.RetType)) != cType(g.valTy(m.RetType)) {
			return false
		}
		for i := range m.RetTypes {
			if cType(g.valTy(mfn.RetTypes[i])) != cType(g.valTy(m.RetTypes[i])) {
				return false
			}
		}
		for i, p := range m.Params {
			mp := mfn.Params[i+1]
			if g.cParamType(mp) != g.cParamType(p) || (mp.Mode == ModeMut) != (p.Mode == ModeMut) {
				return false
			}
		}
	}
	return true
}

func (g *cgen) emitIfaceFwd(out *bytes.Buffer, id *InterfaceDecl) {
	fmt.Fprintf(out, "typedef struct AionVTable_%s AionVTable_%s;\n", id.Name, id.Name)
	fmt.Fprintf(out, "typedef struct {\n    void* self;\n    const AionVTable_%s* vt;\n} AionIface_%s;\n", id.Name, id.Name)
	fmt.Fprintf(out, "static inline void aion_iface_%s_inc(AionIface_%s x);\n", id.Name, id.Name)
	fmt.Fprintf(out, "static inline void aion_iface_%s_dec(AionIface_%s x);\n", id.Name, id.Name)
	fmt.Fprintf(out, "AION_DEFINE_SLICE(AionSlice_%s, AionIface_%s, ((AionIface_%s){0}), aion_iface_%s_inc(_e), aion_iface_%s_dec(_e))\n\n", id.Name, id.Name, id.Name, id.Name, id.Name)
}

// ifaceRetC is the C type an interface method returns; several results share a struct r0, r1, ...
func (g *cgen) ifaceRetC(iface string, m IfaceMethod) string {
	if len(m.RetTypes) > 1 {
		return "AionIfaceRet_" + iface + "_" + m.Name
	}
	return cType(g.valTy(m.RetType))
}

func (g *cgen) emitRetFields(out *bytes.Buffer, rets []TypeRef) {
	for i, rt := range rets {
		fmt.Fprintf(out, "    %s r%d;\n", cType(g.valTy(rt)), i)
	}
}

func (g *cgen) emitIfaceVTable(out *bytes.Buffer, id *InterfaceDecl) {
	for _, m := range id.Methods {
		if len(m.RetTypes) > 1 {
			rc := g.ifaceRetC(id.Name, m)
			fmt.Fprintf(out, "typedef struct %s %s;\n", rc, rc) // its fields come once every type is defined
		}
	}
	fmt.Fprintf(out, "struct AionVTable_%s {\n    void (*inc)(void*);\n    void (*dec)(void*);\n", id.Name)
	for _, m := range id.Methods {
		ps := []string{"void*"}
		for _, p := range m.Params {
			ps = append(ps, g.cParamType(p))
		}
		fmt.Fprintf(out, "    %s (*m_%s)(%s);\n", g.ifaceRetC(id.Name, m), m.Name, strings.Join(ps, ", "))
	}
	fmt.Fprintf(out, "};\n")
	fmt.Fprintf(out, "static inline void aion_iface_%s_inc(AionIface_%s x) {\n    if (x.self != NULL && x.vt != NULL) x.vt->inc(x.self);\n}\n", id.Name, id.Name)
	fmt.Fprintf(out, "static inline void aion_iface_%s_dec(AionIface_%s x) {\n    if (x.self != NULL && x.vt != NULL) x.vt->dec(x.self);\n}\n\n", id.Name, id.Name)
}

func (g *cgen) emitIfaceImpl(out *bytes.Buffer, id *InterfaceDecl, sd *StructDecl, reach map[string]bool) {
	if !g.implementsIface(sd.Name, id) {
		return
	}
	for _, m := range id.Methods {
		mfn := g.findIfaceMethod(sd.Name, m.Name)
		if mfn == nil || !reach[mfn.Name] {
			return
		}
	}
	fmt.Fprintf(out, "static void aion_tramp_%s_%s_inc(void* _p) { aion_ref_%s_inc((AionStruct_%s*)_p); }\n", id.Name, sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "static void aion_tramp_%s_%s_dec(void* _p) { aion_ref_%s_dec((AionStruct_%s*)_p); }\n", id.Name, sd.Name, sd.Name, sd.Name)
	var entries []string
	entries = append(entries, fmt.Sprintf("aion_tramp_%s_%s_inc", id.Name, sd.Name), fmt.Sprintf("aion_tramp_%s_%s_dec", id.Name, sd.Name))
	for _, m := range id.Methods {
		mfn := g.findIfaceMethod(sd.Name, m.Name)
		ps := []string{"void* _p"}
		var callArgs []string
		recvTy := g.paramValTy(mfn.Params[0])
		if strings.HasPrefix(recvTy, "structptr:") || strings.HasPrefix(recvTy, "ref:") {
			callArgs = append(callArgs, fmt.Sprintf("(AionStruct_%s*)_p", sd.Name))
		} else {
			callArgs = append(callArgs, fmt.Sprintf("(*(AionStruct_%s*)_p)", sd.Name))
		}
		for i, p := range m.Params {
			pn := fmt.Sprintf("_a%d", i)
			ps = append(ps, g.cParamType(p)+" "+pn)
			callArgs = append(callArgs, pn)
		}
		tname := fmt.Sprintf("aion_trampm_%s_%s_%s", id.Name, sd.Name, m.Name)
		retCT, gotCT, result := g.ifaceRetC(id.Name, m), "", "_r"
		if gotCT = retCT; len(m.RetTypes) > 1 {
			gotCT = "AionRet_" + mangleIdent(mfn.Name)
			var parts []string
			for i := range m.RetTypes {
				parts = append(parts, fmt.Sprintf("_r.r%d", i))
			}
			result = fmt.Sprintf("(%s){ %s }", retCT, strings.Join(parts, ", "))
		}
		// The lock covers the whole call: the body may read the receiver after running the caller's code.
		lock := "read"
		if mfn.Params[0].Mode == ModeMut {
			lock = "mut"
		}
		nilStop := "if (_p == NULL) aion_fail(AION_MSG_NIL_REF); "
		if strings.HasPrefix(recvTy, "ref:") { // the method takes the Ref itself, which may be nil
			nilStop = ""
		}
		fmt.Fprintf(out, "static %s %s(%s) { %saion_ref_borrow_%s(_p); %s _r = %s(%s); aion_ref_release_%s(_p); return %s; }\n",
			retCT, tname, strings.Join(ps, ", "), nilStop, lock, gotCT, cFuncName(mfn.Name), strings.Join(callArgs, ", "), lock, result)
		entries = append(entries, tname)
	}
	fmt.Fprintf(out, "static const AionVTable_%s aion_vt_%s_%s = { %s };\n", id.Name, id.Name, sd.Name, strings.Join(entries, ", "))
	if mfn, _ := ifaceNeedsRef(g.funcs, sd.Name, id); mfn == nil {
		fmt.Fprintf(out, "static inline AionIface_%s aion_iface_%s_from_%s(AionStruct_%s v) { return (AionIface_%s){ (void*)aion_ref_%s_new(v), &aion_vt_%s_%s }; }\n", id.Name, id.Name, sd.Name, sd.Name, id.Name, sd.Name, id.Name, sd.Name)
	}
	fmt.Fprintf(out, "static inline AionIface_%s aion_iface_%s_from_Ref_%s(AionStruct_%s* p) { aion_ref_%s_inc(p); return (AionIface_%s){ (void*)p, &aion_vt_%s_%s }; }\n\n", id.Name, id.Name, sd.Name, sd.Name, sd.Name, id.Name, id.Name, sd.Name)
}

func topoSortStructs(structs []*StructDecl) []*StructDecl {
	byName := make(map[string]*StructDecl, len(structs))
	for _, sd := range structs {
		byName[sd.Name] = sd
	}
	visited := make(map[string]int, len(structs))
	out := make([]*StructDecl, 0, len(structs))
	var visit func(sd *StructDecl)
	visit = func(sd *StructDecl) {
		if visited[sd.Name] != 0 {
			return
		}
		visited[sd.Name] = 1
		for _, fld := range sd.Fields {
			if dep, ok := byName[fld.Type.Name]; ok {
				visit(dep)
			}
		}
		visited[sd.Name] = 2
		out = append(out, sd)
	}
	for _, sd := range structs {
		visit(sd)
	}
	return out
}

func (g *cgen) emitStructHelpers(out *bytes.Buffer, sd *StructDecl) {
	fmt.Fprintf(out, "static inline void aion_struct_%s_inc(AionStruct_%s x) {\n    (void)x;\n", sd.Name, sd.Name)
	for _, fld := range sd.Fields {
		ft := g.valTy(fld.Type)
		if g.isManagedRC(ft) {
			fmt.Fprintf(out, "    %s;\n", g.rcInc("x."+cIdent(fld.Name), ft))
		}
	}
	fmt.Fprintf(out, "}\n")
	fmt.Fprintf(out, "static inline void aion_struct_%s_dec(AionStruct_%s x) {\n    (void)x;\n", sd.Name, sd.Name)
	for _, fld := range sd.Fields {
		ft := g.valTy(fld.Type)
		if g.isManagedRC(ft) {
			fmt.Fprintf(out, "    %s;\n", g.rcDec("x."+cIdent(fld.Name), ft))
		}
	}
	fmt.Fprintf(out, "}\n")
	fmt.Fprintf(out, "static inline AionStruct_%s* aion_ref_%s_new(AionStruct_%s init) {\n", sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "    AionStruct_%s* p = (AionStruct_%s*)aion_rc_alloc((int64_t)sizeof(AionStruct_%s));\n", sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "    aion_struct_%s_inc(init);\n    *p = init;\n    return p;\n}\n", sd.Name)
	fmt.Fprintf(out, "static inline void aion_ref_%s_inc(AionStruct_%s* p) {\n    if (p != NULL) aion_rc_inc(p);\n}\n", sd.Name, sd.Name)
	fmt.Fprintf(out, "static void aion_ref_%s_destroy(void* _raw) {\n    AionStruct_%s* p = (AionStruct_%s*)_raw;\n    aion_struct_%s_dec(*p);\n    aion_ref_free_header(p);\n}\n", sd.Name, sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "static inline void aion_ref_%s_dec(AionStruct_%s* p) {\n", sd.Name, sd.Name)
	fmt.Fprintf(out, "    if (p != NULL && aion_rc_dec_check(p)) {\n        aion_drop_run((void*)p, aion_ref_%s_destroy);\n    }\n}\n", sd.Name)
	fmt.Fprintf(out, "static inline void aion_ref_%s_dec_void(void* p) { aion_ref_%s_dec((AionStruct_%s*)p); }\n", sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "%s(AionSlice_%s, AionStruct_%s, ((AionStruct_%s){0}), aion_struct_%s_inc(_e), aion_struct_%s_dec(_e))\n\n", g.sliceMacro("slice:"+sd.Name), sd.Name, sd.Name, sd.Name, sd.Name, sd.Name)
}

type valueTypeDecl struct {
	sd *StructDecl
	ed *EnumDecl
}

func topoSortValueTypes(structs []*StructDecl, enums []*EnumDecl) ([]*StructDecl, []*EnumDecl, []valueTypeDecl) {
	sByName := make(map[string]*StructDecl, len(structs))
	for _, sd := range structs {
		sByName[sd.Name] = sd
	}
	eByName := make(map[string]*EnumDecl, len(enums))
	for _, ed := range enums {
		eByName[ed.Name] = ed
	}
	visited := make(map[string]int, len(structs)+len(enums))
	outS := make([]*StructDecl, 0, len(structs))
	outE := make([]*EnumDecl, 0, len(enums))
	outAll := make([]valueTypeDecl, 0, len(structs)+len(enums))
	var visitS func(sd *StructDecl)
	var visitE func(ed *EnumDecl)
	visitTypeName := func(nm string) {
		if depS, ok := sByName[nm]; ok {
			visitS(depS)
		} else if depE, ok := eByName[nm]; ok {
			visitE(depE)
		}
	}
	visitS = func(sd *StructDecl) {
		k := "S:" + sd.Name
		if visited[k] != 0 {
			return
		}
		visited[k] = 1
		for _, fld := range sd.Fields {
			visitTypeName(fld.Type.Name)
		}
		visited[k] = 2
		outS = append(outS, sd)
		outAll = append(outAll, valueTypeDecl{sd: sd})
	}
	visitE = func(ed *EnumDecl) {
		k := "E:" + ed.Name
		if visited[k] != 0 {
			return
		}
		visited[k] = 1
		for _, v := range ed.Variants {
			if v.HasType {
				visitTypeName(v.Type.Name)
			}
		}
		visited[k] = 2
		outE = append(outE, ed)
		outAll = append(outAll, valueTypeDecl{ed: ed})
	}
	for _, sd := range structs {
		visitS(sd)
	}
	for _, ed := range enums {
		visitE(ed)
	}
	return outS, outE, outAll
}

func (g *cgen) emitEnumStructDef(out *bytes.Buffer, ed *EnumDecl) {
	fmt.Fprintf(out, "struct AionEnum_%s {\n    int32_t tag;\n    union {\n        int64_t _dummy;\n", ed.Name)
	for _, v := range ed.Variants {
		if v.HasType {
			fmt.Fprintf(out, "        %s v_%s;\n", cType(g.valTy(v.Type)), v.Name)
		}
	}
	fmt.Fprintf(out, "    } u;\n};\n\n")
}

func (g *cgen) emitEnumHelpers(out *bytes.Buffer, ed *EnumDecl) {
	fmt.Fprintf(out, "static inline void aion_enum_%s_inc(AionEnum_%s x) {\n    switch (x.tag) {\n", ed.Name, ed.Name)
	for i, v := range ed.Variants {
		if v.HasType {
			vt := g.valTy(v.Type)
			if g.isManagedRC(vt) {
				fmt.Fprintf(out, "    case %d: %s; break;\n", i, g.rcInc("x.u.v_"+v.Name, vt))
			}
		}
	}
	fmt.Fprintf(out, "    default: break;\n    }\n}\n")

	fmt.Fprintf(out, "static inline void aion_enum_%s_dec(AionEnum_%s x) {\n    switch (x.tag) {\n", ed.Name, ed.Name)
	for i, v := range ed.Variants {
		if v.HasType {
			vt := g.valTy(v.Type)
			if g.isManagedRC(vt) {
				fmt.Fprintf(out, "    case %d: %s; break;\n", i, g.rcDec("x.u.v_"+v.Name, vt))
			}
		}
	}
	fmt.Fprintf(out, "    default: break;\n    }\n}\n")

	for i, v := range ed.Variants {
		if v.HasType {
			vt := g.valTy(v.Type)
			fmt.Fprintf(out, "static inline AionEnum_%s aion_enum_%s_make_%s(%s val) {\n", ed.Name, ed.Name, v.Name, cType(vt))
			if g.isManagedRC(vt) {
				fmt.Fprintf(out, "    %s;\n", g.rcInc("val", vt))
			}
			fmt.Fprintf(out, "    AionEnum_%s r = {0}; r.tag = %d; r.u.v_%s = val; return r;\n}\n", ed.Name, i, v.Name)
			if g.isManagedRC(vt) {
				fmt.Fprintf(out, "static inline AionEnum_%s aion_enum_%s_make_move_%s(%s val) {\n", ed.Name, ed.Name, v.Name, cType(vt))
				fmt.Fprintf(out, "    AionEnum_%s r = {0}; r.tag = %d; r.u.v_%s = val; return r;\n}\n", ed.Name, i, v.Name)
			}
		}
	}
	fmt.Fprintf(out, "%s(AionSlice_%s, AionEnum_%s, ((AionEnum_%s){0}), aion_enum_%s_inc(_e), aion_enum_%s_dec(_e))\n\n", g.sliceMacro("slice:"+ed.Name), ed.Name, ed.Name, ed.Name, ed.Name, ed.Name)
}

func (g *cgen) paramValTy(p Param) string {
	ty := g.valTy(p.Type)
	if p.Mode == ModeMut && strings.HasPrefix(ty, "struct:") {
		return "structptr:" + strings.TrimPrefix(ty, "struct:")
	}
	return ty
}

func (g *cgen) fieldValTy(structName, field string) string {
	if sd, ok := g.structs[structName]; ok {
		for _, fld := range sd.Fields {
			if fld.Name == field {
				return g.valTy(fld.Type)
			}
		}
	}
	return "i64"
}

func cType(ty string) string {
	if strings.HasPrefix(ty, "cap:") {
		return capCType(ty)
	}
	if strings.HasPrefix(ty, "structptr:") {
		return "AionStruct_" + strings.TrimPrefix(ty, "structptr:") + "*"
	}
	if strings.HasPrefix(ty, "ref:") {
		return "AionStruct_" + strings.TrimPrefix(ty, "ref:") + "*"
	}
	if strings.HasPrefix(ty, "struct:") {
		return "AionStruct_" + strings.TrimPrefix(ty, "struct:")
	}
	if strings.HasPrefix(ty, "enum:") {
		return "AionEnum_" + strings.TrimPrefix(ty, "enum:")
	}
	if strings.HasPrefix(ty, "iface:") {
		return "AionIface_" + strings.TrimPrefix(ty, "iface:")
	}
	if strings.HasPrefix(ty, "fn:") {
		return fnCType(ty)
	}
	if strings.HasPrefix(ty, "map:") {
		return mapCType(ty)
	}
	if strings.HasPrefix(ty, "chan:") {
		return chanCType(ty)
	}
	if strings.HasPrefix(ty, "mutex:") {
		return mutexCType(ty)
	}
	if strings.HasPrefix(ty, "slice:ref:") {
		return "AionSlice_Ref_" + strings.TrimPrefix(ty, "slice:ref:")
	}
	if strings.HasPrefix(ty, "slice:chan:") {
		return "AionSlice_" + chanCType(strings.TrimPrefix(ty, "slice:"))
	}
	if strings.HasPrefix(ty, "slice:mutex:") {
		return "AionSlice_" + mutexCType(strings.TrimPrefix(ty, "slice:"))
	}
	switch ty {
	case "wide":
		return "__int128"
	case "i8":
		return "int8_t"
	case "i16":
		return "int16_t"
	case "i32":
		return "int32_t"
	case "i64":
		return "int64_t"
	case "u8":
		return "uint8_t"
	case "u16":
		return "uint16_t"
	case "u32":
		return "uint32_t"
	case "u64":
		return "uint64_t"
	case "f32":
		return "float"
	case "f64":
		return "double"
	case "u8x16":
		return "AionU8x16"
	case "u8x32":
		return "AionU8x32"
	case "f32x4":
		return "AionF32x4"
	case "i32x4":
		return "AionI32x4"
	case "bool":
		return "int"
	case "str":
		return "AionStr"
	case "idmap":
		return "AionIdMap"
	case "weak":
		return "AionWeak"
	case "slice:u8":
		return "AionSliceU8"
	case "slice:i64":
		return "AionSliceI64"
	case "slice:f32":
		return "AionSliceF32"
	case "slice:str":
		return "AionSliceStr"
	case "map:str:i64":
		return "AionMapStrI64"
	case "map:str:str":
		return "AionMapStrStr"
	}
	if strings.HasPrefix(ty, "slice:") {
		return "AionSlice_" + sanitizeCIdent(strings.TrimPrefix(ty, "slice:"))
	}
	return "int64_t"
}

func (g *cgen) fail(sp Span, format string, a ...any) {
	if g.err == nil {
		if sp.Line == 0 && g.curStmtSpan.Line > 0 {
			sp = g.curStmtSpan
		}
		msg := fmt.Sprintf(format, a...)
		if g.fn != nil && g.fn.File != "" && g.fn.File != g.mainPath {
			msg = fmt.Sprintf("%s: %s", g.fn.File, msg)
		}
		g.err = fmt.Errorf("%d:%d: codegen: %s", sp.Line, sp.Col, msg)
	}
}

func isMutHandleParam(p Param, ty string) bool {
	if p.Mode != ModeMut {
		return false
	}
	if strings.HasPrefix(ty, "structptr:") || strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "cap:") {
		return false
	}
	return true
}

func (g *cgen) cParamType(p Param) string {
	pt := g.paramValTy(p)
	if isMutHandleParam(p, pt) {
		return cType(pt) + "*"
	}
	return cType(pt)
}

func (g *cgen) sig(fn *FnDecl, cname string) string {
	var params []string
	for _, p := range fn.Params {
		if p.Ghost {
			continue
		}
		pt := g.cParamType(p)
		if fn.ExternABI == "" && p.Mode == ModeMut && !strings.HasPrefix(g.paramValTy(p), "ref:") && strings.HasSuffix(pt, "*") {
			pt += " restrict"
		}
		params = append(params, pt+" "+cIdent(p.Name))
	}
	if len(params) == 0 {
		params = append(params, "void")
	}
	ret := cType(g.valTy(fn.RetType))
	if len(fn.RetTypes) > 1 {
		ret = "AionRet_" + mangleIdent(fn.Name)
	}
	return fmt.Sprintf("%s %s(%s)", ret, cname, strings.Join(params, ", "))
}

func isStructPtr(ty string) bool { return strings.HasPrefix(ty, "structptr:") }

// prologue binds parameters and emits runtime precondition checks.
func (g *cgen) prologue(buf *bytes.Buffer, fn *FnDecl, needsCallGuard bool) {
	if needsCallGuard {
		buf.WriteString("    int _aion_cg __attribute__((cleanup(aion_call_guard_exit))) = aion_call_guard_enter(); (void)_aion_cg;\n")
	}
	g.push()
	for _, p := range fn.Params {
		ty := g.paramValTy(p)
		v := g.declare(p.Name, ty)
		v.ghost = p.Ghost
		v.mutRef = p.Mode == ModeMut && strings.HasPrefix(ty, "ref:")
		v.ptr = isMutHandleParam(p, ty)
	}
	g.paramVars = map[string]*cvar{}
	for n, v := range g.scopes[0].vars {
		g.paramVars[n] = v
	}
	fm := g.meaning.Fns[fn]
	if fm == nil {
		g.fail(fn.Span, "internal: missing lowered FnMeaning for %q", fn.Name)
		return
	}
	for _, chk := range fm.Requires {
		g.inRequires = true
		c, t := g.expr(chk.CondExpr)
		g.inRequires = false
		g.flushPre("    ")
		fmt.Fprintf(buf, "    if (AION_UNLIKELY(!(%s))) %s;\n", g.val(c, t, t), formatCheckFailC(chk.Kind, fn.Name, chk.Span.Line))
		g.flushTemps("    ")
	}
}

func (g *cgen) emitScopeCleanup(buf *bytes.Buffer, indent string, sc *cscope) {
	g.emitScopeCleanupSkip(buf, indent, sc, "")
}

func (g *cgen) emitScopeCleanupSkip(buf *bytes.Buffer, indent string, sc *cscope, skipName string) {
	for j := len(sc.cleanupLines) - 1; j >= 0; j-- {
		fmt.Fprintf(buf, "%s%s\n", indent, sc.cleanupLines[j])
	}
	for j := len(sc.ownedRC) - 1; j >= 0; j-- {
		rc := sc.ownedRC[j]
		if skipName != "" && rc.name == skipName {
			continue
		}
		fmt.Fprintf(buf, "%s%s;\n", indent, g.rcDec(rc.name, rc.ty))
	}
}

// cStrLit writes s as a C string literal with exactly its bytes. Octal escapes stop after
// three digits, so a following character never joins them; "?" is escaped against trigraphs.
func cStrLit(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '"' || c == '\\' || c == '?' && i > 0 && s[i-1] == '?':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x20 || c >= 0x7f:
			fmt.Fprintf(&b, `\%03o`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// traceFile is the name of a source file in run-time traces. An absolute path depends on
// where the project lives, so it is cut to the part below its module or the main file's folder.
func (g *cgen) traceFile(file string) string {
	if !filepath.IsAbs(file) {
		return filepath.ToSlash(file)
	}
	if n, ok := g.traceFiles[file]; ok {
		return n
	}
	name := filepath.Base(file)
	if mod, ok := findAionMod(file); ok {
		if rel, err := filepath.Rel(mod.Root, file); err == nil {
			name = filepath.ToSlash(rel)
			if mod.Module != "" && mod.Root != g.mainRoot() {
				name = mod.Module + "/" + name
			}
		}
	} else if rel, err := filepath.Rel(g.mainRoot(), file); err == nil && !strings.HasPrefix(rel, "..") {
		name = filepath.ToSlash(rel)
	} else {
		name = filepath.Base(filepath.Dir(file)) + "/" + name
	}
	if g.traceFiles == nil {
		g.traceFiles = map[string]string{}
	}
	g.traceFiles[file] = name
	return name
}

// mainRoot is the module folder of the main file, or the main file's own folder.
func (g *cgen) mainRoot() string {
	if g.root == "" {
		if mod, ok := findAionMod(g.mainPath); ok {
			g.root = mod.Root
		} else if abs, err := filepath.Abs(g.mainPath); err == nil {
			g.root = filepath.Dir(abs)
		}
	}
	return g.root
}

func (g *cgen) emitLineDirective(buf *bytes.Buffer, file string, line int) {
	if debugInfoFlag && file != "" && line > 0 {
		fmt.Fprintf(buf, "#line %d %s\n", line, cStrLit(file))
	}
}

// collectFnGhostVars records all ghost parameter and `ghost var` names in fn.
func collectFnGhostVars(fn *FnDecl) map[string]bool {
	out := map[string]bool{}
	if fn == nil {
		return out
	}
	for _, p := range fn.Params {
		if p.Ghost || fn.Ghost {
			out[p.Name] = true
		}
	}
	var walk func([]Stmt)
	walk = func(ss []Stmt) {
		for _, st := range ss {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Ghost {
					out[s.Name] = true
				}
			case *IfStmt:
				walk(s.Then)
				walk(s.Else)
			case *WhileStmt:
				walk(s.Body)
			case *RegionStmt:
				walk(s.Body)
			case *WithStmt:
				walk(s.Body)
			case *MatchStmt:
				for _, arm := range s.Arms {
					walk(arm.Body)
				}
			case *SwitchStmt:
				for _, sc := range s.Cases {
					walk(sc.Body)
				}
			}
		}
	}
	walk(fn.Body)
	return out
}

// walkRuntimeCalls walks only non-erased runtime statements (skipping GhostBlockStmt, ghost vars, and ghost/lemma calls).
func walkRuntimeCalls(stmts []Stmt, funcs map[string]*FnDecl, f func(*CallExpr)) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *GhostBlockStmt:
			continue
		case *VarDeclStmt:
			if s.Ghost {
				continue
			}
			walkCalls([]Stmt{s}, f)
		case *ExprStmt:
			if ce, ok := s.Expr.(*CallExpr); ok {
				if fn := funcs[ce.Callee]; (fn != nil && fn.Ghost) || (fn == nil && isProofStmtCall(ce.Callee)) {
					continue
				}
			}
			walkCalls([]Stmt{s}, f)
		case *IfStmt:
			walkCalls([]Stmt{&ExprStmt{Expr: s.Cond}}, f)
			walkRuntimeCalls(s.Then, funcs, f)
			walkRuntimeCalls(s.Else, funcs, f)
		case *WhileStmt:
			walkCalls([]Stmt{&ExprStmt{Expr: s.Cond}}, f)
			walkRuntimeCalls(s.Body, funcs, f)
		case *RegionStmt:
			walkRuntimeCalls(s.Body, funcs, f)
		case *WithStmt:
			walkCalls([]Stmt{&ExprStmt{Expr: s.Target}}, f)
			walkRuntimeCalls(s.Body, funcs, f)
		case *MatchStmt:
			walkCalls([]Stmt{&ExprStmt{Expr: s.Expr}}, f)
			for _, arm := range s.Arms {
				walkRuntimeCalls(arm.Body, funcs, f)
			}
		case *SwitchStmt:
			if s.Expr != nil {
				walkCalls([]Stmt{&ExprStmt{Expr: s.Expr}}, f)
			}
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					walkCalls([]Stmt{&ExprStmt{Expr: v}}, f)
				}
				walkRuntimeCalls(sc.Body, funcs, f)
			}
		case *DeferStmt:
			walkRuntimeCalls([]Stmt{s.Stmt}, funcs, f)
		default:
			walkCalls([]Stmt{st}, f)
		}
	}
}

// stopAtEnd ends a body that promises a result but can run past its last statement.
// The checker refuses such bodies; this keeps a miss from returning an invented zero.
func (g *cgen) stopAtEnd(buf *bytes.Buffer, body []Stmt, name string) {
	if n := len(body); n > 0 {
		if _, ok := body[n-1].(*ReturnStmt); ok {
			return
		}
	}
	fmt.Fprintf(buf, "    %s;\n", formatCheckFailC(CheckFallthroughReturn, name))
}

func (g *cgen) allEnsuresProven(fn *FnDecl) bool {
	fm := g.meaning.Fns[fn]
	if fm == nil || len(fm.Ensures) == 0 {
		return false
	}
	for _, chk := range fm.Ensures {
		if !chk.IsProven() {
			return false
		}
	}
	return true
}

// emitFn emits fn as C11.
func (g *cgen) emitFn(out *bytes.Buffer, fn *FnDecl) {
	g.fn, g.scopes, g.breakTargets, g.contTargets, g.inDefer = fn, nil, nil, nil, false
	g.preSnapshotRCs = nil
	g.cnames, g.paramVars, g.alwaysGhost = nil, nil, alwaysGhostVars(fn)
	g.resetOrder(fn.Params, fn.Body)
	if !noProofOptFlag {
		g.cowKnownUnique = computeUniqueLocalSlices(fn)
	}
	g.fnRules = g.rules.of(fn)
	g.scanDefers(fn.Body)
	fm := g.meaning.Fns[fn]
	if fm == nil {
		g.fail(fn.Span, "internal: missing lowered FnMeaning for %q", fn.Name)
		return
	}
	needsCallGuard := fm.CallDepthCheck != nil
	g.traceActive = g.fnNeedsTrace(fn)
	var buf bytes.Buffer
	g.buf = &buf
	fnFile := fn.File
	if fnFile == "" {
		fnFile = "<aion>"
	}
	g.emitLineDirective(&buf, fnFile, fn.Span.Line)
	fmt.Fprintf(&buf, "static %s {\n", g.sig(fn, cFuncName(fn.Name)))
	if g.traceActive {
		fmt.Fprintf(&buf, "    aion_trace_push(%s, %s, %dLL);\n", cStrLit(messageText(fn.Name)), cStrLit(g.traceFile(fnFile)), fn.Span.Line)
	}
	g.prologue(&buf, fn, needsCallGuard)
	g.declareDefers(&buf)
	needOldCopy := false
	if fm != nil && !g.allEnsuresProven(fn) {
		for _, chk := range fm.Ensures {
			if exprHasOld(chk.CondExpr) {
				needOldCopy = true
				break
			}
		}
	}
	if needOldCopy {
		for _, p := range fn.Params {
			if p.Ghost {
				continue
			}
			pt := g.paramValTy(p)
			cn := cIdent(p.Name)
			if strings.HasPrefix(pt, "structptr:") {
				baseTy := "struct:" + strings.TrimPrefix(pt, "structptr:")
				fmt.Fprintf(&buf, "    %s _preval_%s = *%s;\n", cType(baseTy), p.Name, cn)
				if g.isManagedRC(baseTy) {
					fmt.Fprintf(&buf, "    %s;\n", g.rcInc("_preval_"+p.Name, baseTy))
					g.preSnapshotRCs = append(g.preSnapshotRCs, rcTemp{name: "_preval_" + p.Name, ty: baseTy})
				}
				fmt.Fprintf(&buf, "    %s _pre_%s = &_preval_%s;\n", cType(pt), p.Name, p.Name)
			} else if strings.HasPrefix(pt, "ref:") {
				srcExpr := cn
				if isMutHandleParam(p, pt) {
					srcExpr = "(*" + cn + ")"
				}
				baseTy := "struct:" + strings.TrimPrefix(pt, "ref:")
				baseC := strings.TrimSuffix(cType(pt), "*")
				fmt.Fprintf(&buf, "    %s _preval_%s = (%s != NULL) ? *(%s) : (%s){0};\n", baseC, p.Name, srcExpr, srcExpr, baseC)
				if g.isManagedRC(baseTy) {
					fmt.Fprintf(&buf, "    if (%s != NULL) { %s; }\n", srcExpr, g.rcInc("_preval_"+p.Name, baseTy))
					g.preSnapshotRCs = append(g.preSnapshotRCs, rcTemp{name: "_preval_" + p.Name, ty: baseTy})
				}
				fmt.Fprintf(&buf, "    %s _pre_%s = (%s != NULL) ? &_preval_%s : NULL;\n", cType(pt), p.Name, srcExpr, p.Name)
			} else if isMutHandleParam(p, pt) {
				fmt.Fprintf(&buf, "    %s _pre_%s = *%s;\n", cType(pt), p.Name, cn)
				if g.isManagedRC(pt) {
					// Retain the pre-state handle so CoW forks on mutation and `old(s)` stays intact until ensures completes!
					fmt.Fprintf(&buf, "    %s;\n", g.rcInc("_pre_"+p.Name, pt))
					g.preSnapshotRCs = append(g.preSnapshotRCs, rcTemp{name: "_pre_" + p.Name, ty: pt})
				}
			} else {
				fmt.Fprintf(&buf, "    %s _pre_%s = %s;\n", cType(pt), p.Name, cn)
				if g.isManagedRC(pt) {
					fmt.Fprintf(&buf, "    %s;\n", g.rcInc("_pre_"+p.Name, pt))
					g.preSnapshotRCs = append(g.preSnapshotRCs, rcTemp{name: "_pre_" + p.Name, ty: pt})
				}
			}
		}
	}
	g.block(fn.Body, "    ", "", false)
	if !isVoidFn(fn) {
		g.stopAtEnd(&buf, fn.Body, fn.Name)
	}
	g.emitDefers("    ")
	g.emitScopeCleanup(&buf, "    ", g.scopes[0])
	if isVoidFn(fn) {
		g.exitRules(&buf, "    ")
	}
	if (fn.RetType.Name == "" || fn.RetType.Name == "void") && len(fn.RetTypes) == 0 && fm != nil {
		g.inEnsures = true
		g.usePre = false
		g.withParamScope(func() {
			for _, chk := range fm.Ensures {
				if chk.IsProven() && len(g.defers) == 0 {
					if g.elisions != nil {
						g.elisions.Stats.PostcondElided++
					}
					continue
				}
				if g.elisions != nil {
					g.elisions.Stats.PostcondKept++
				}
				ec, et := g.expr(chk.CondExpr)
				g.flushPre("    ")
				fmt.Fprintf(&buf, "    if (!(%s)) %s;\n", g.val(ec, et, et), formatCheckFailC(chk.Kind, fn.Name, chk.Span.Line))
				g.flushTemps("    ")
			}
		})
		g.inEnsures = false
		g.usePre = false
	}
	for _, snap := range g.preSnapshotRCs {
		fmt.Fprintf(&buf, "    %s;\n", g.rcDec(snap.name, snap.ty))
	}
	if g.traceActive {
		buf.WriteString("    aion_trace_pop();\n")
	}
	if len(fn.RetTypes) > 1 {
		fmt.Fprintf(&buf, "    return (AionRet_%s){0};\n", mangleIdent(fn.Name))
	} else if rt := g.valTy(fn.RetType); strings.HasPrefix(rt, "slice:") || strings.HasPrefix(rt, "map:") || strings.HasPrefix(rt, "chan:") || strings.HasPrefix(rt, "mutex:") || strings.HasPrefix(rt, "ref:") || rt == "cap:Rand" || rt == "idmap" || rt == "weak" {
		buf.WriteString("    return NULL;\n")
	} else if strings.HasPrefix(rt, "struct:") || strings.HasPrefix(rt, "enum:") || strings.HasPrefix(rt, "iface:") || strings.HasPrefix(rt, "fn:") || strings.HasPrefix(rt, "cap:") || rt == "str" {
		fmt.Fprintf(&buf, "    return (%s){0};\n", cType(rt))
	} else if rt == "u8x16" || rt == "u8x32" || rt == "f32x4" || rt == "i32x4" {
		fmt.Fprintf(&buf, "    return %s;\n", g.zeroExprFor(rt))
	} else {
		buf.WriteString("    return 0;\n")
	}
	buf.WriteString("}\n\n")
	out.Write(buf.Bytes())
}

func (g *cgen) block(stmts []Stmt, indent, arena string, scoped bool) {
	prevSpan := g.curStmtSpan
	defer func() { g.curStmtSpan = prevSpan }()
	if scoped {
		g.push()
	}
	buf := g.buf
	for _, st := range stmts {
		if vd, ok := st.(*VarDeclStmt); ok && vd.Ghost {
			g.declare(vd.Name, "i64").ghost = true
			continue
		}
		if g.isErasedGhostStmt(st) {
			continue
		}
		if sp := st.stmtSpan(); sp.Line > 0 {
			g.curStmtSpan = sp
			if g.fn != nil {
				g.emitLineDirective(buf, g.fn.File, sp.Line)
			}
			if g.traceActive && g.stmtNeedsTraceLine(st) {
				fmt.Fprintf(buf, "%saion_trace_set_line(%dLL);\n", indent, sp.Line)
			}
		}
		switch s := st.(type) {
		case *VarDeclStmt:
			if s.Name == "_" {
				g.discard(s.Init, indent)
				break
			}
			c, t := g.expr(s.Init)
			ty := t
			if s.Type != nil {
				ty = g.valTy(*s.Type)
			} else if ty == "flit" {
				ty = "f32"
			}
			cv := g.coerce(c, t, ty)
			g.flushPre(indent)
			v := g.declare(s.Name, ty)
			v.oneUse = s.OneUse
			if s.OrderTemp && strings.HasPrefix(ty, "ref:") && g.isMutRef(s.Init) {
				v.mutRef = true
			}
			fmt.Fprintf(buf, "%s%s %s = %s;\n", indent, cType(ty), v.c, cv)
			if g.isManagedRC(ty) {
				moved := g.takeOwnedTemp(cv, ty) || (s.MoveTemp && ty == t && g.stealInnerOwnedLocal(cv, ty))
				if !moved {
					fmt.Fprintf(buf, "%s%s;\n", indent, g.rcInc(v.c, ty))
				}
				sc := g.scopes[len(g.scopes)-1]
				sc.ownedRC = append(sc.ownedRC, rcTemp{name: v.c, ty: ty})
			}
			g.dropOneUse(s.Init, indent)
			g.flushTemps(indent)
		case *MultiVarDeclStmt:
			ce, ok := s.Init.(*CallExpr)
			if !ok {
				g.fail(s.Span, "multi-value declaration requires a function call")
				break
			}
			mr, tys, ok := g.multiCall(ce, len(s.Names), indent)
			if !ok {
				g.fail(s.Span, "multi-value declaration callee mismatch: %q", ce.Callee)
				break
			}
			sc := g.scopes[len(g.scopes)-1]
			okVar := ""
			if (ce.Callee == "chan_recv" || ce.Callee == "chan_try_recv" || ce.Callee == "chan_recv_timeout") &&
				len(s.Names) == 2 && s.Names[0] != "_" && len(tys) >= 1 && !g.valTyHasZero(tys[0]) {
				g.tempSeq++
				okVar = fmt.Sprintf("_vok_%d", g.tempSeq)
				fmt.Fprintf(buf, "%sint %s = %s.r1;\n", indent, okVar, mr)
			}
			for i, nm := range s.Names {
				fld := fmt.Sprintf("%s.r%d", mr, i)
				if nm == "_" {
					g.dropResult(fld, tys[i], indent)
					continue
				}
				v := g.declare(nm, tys[i])
				v.oneUse = s.OneUse
				if i == 0 && okVar != "" {
					v.okVar = okVar
				}
				fmt.Fprintf(buf, "%s%s %s = %s;\n", indent, cType(tys[i]), v.c, fld)
				if g.isManagedRC(tys[i]) {
					sc.ownedRC = append(sc.ownedRC, rcTemp{name: v.c, ty: tys[i]})
				}
			}
			g.flushTemps(indent)
		case *MultiAssignStmt:
			ce, ok := s.Init.(*CallExpr)
			if !ok {
				g.fail(s.Span, "multi-value assignment requires a function call")
				break
			}
			mr, tys, ok := g.multiCall(ce, len(s.Names), indent)
			if !ok {
				g.fail(s.Span, "multi-value assignment callee mismatch: %q", ce.Callee)
				break
			}
			for i, nm := range s.Names {
				fld := fmt.Sprintf("%s.r%d", mr, i)
				if nm == "_" || g.isGhostVar(nm) {
					g.dropResult(fld, tys[i], indent)
					continue
				}
				dst := g.find(nm)
				if dst == nil {
					g.fail(s.Span, "unknown variable %q", nm)
					continue
				}
				lhs := dst.value()
				if g.isManagedRC(tys[i]) {
					fmt.Fprintf(buf, "%s{ %s _new = %s; %s; %s = _new; }\n", indent, cType(tys[i]), fld, g.rcDec(lhs, tys[i]), lhs)
				} else {
					fmt.Fprintf(buf, "%s%s = %s;\n", indent, lhs, fld)
				}
			}
			g.flushTemps(indent)
		case *AssignStmt:
			if s.Name == "_" {
				g.discard(s.Value, indent)
				continue
			}
			dst := g.find(s.Name)
			if dst == nil {
				g.fail(s.Span, "unknown variable %q", s.Name)
				continue
			}
			ty := dst.ty
			if strings.HasPrefix(ty, "slice:") {
				if ce, ok := s.Value.(*CallExpr); ok && ce.Callee == "append" && g.isBuiltinCall(ce.Callee) && len(ce.Args) == 2 {
					if id, ok2 := ce.Args[0].Expr.(*IdentExpr); ok2 && id.Name == s.Name && !g.exprEffects(id).conflicts(g.exprEffects(ce.Args[1].Expr)) {
						vc, vt := g.expr(ce.Args[1].Expr)
						var elemC, vcv string
						if ty == "slice:u8" {
							elemC = "uint8_t"
							vcv = fmt.Sprintf("(uint8_t)%s", g.val(vc, vt, "i64"))
						} else {
							et := g.sliceElemValTy(ty)
							elemC = cType(et)
							vcv = g.coerce(vc, vt, et)
						}
						g.flushPre(indent)
						fmt.Fprintf(buf, "%s{ %s _av = %s; (void)%s_push(%s_cow(%s), _av); }\n", indent, elemC, vcv, cType(ty), cType(ty), dst.addr())
						g.flushTemps(indent)
						continue
					}
				}
			}
			c, t := g.expr(s.Value)
			assignTy := ty
			if isStructPtr(ty) {
				assignTy = "struct:" + strings.TrimPrefix(ty, "structptr:")
			}
			lhs := dst.value()
			cv := g.coerce(c, t, assignTy)
			g.flushPre(indent)
			if g.isManagedRC(assignTy) {
				moved := g.takeOwnedTemp(cv, assignTy) || (s.MoveTemp && assignTy == t && cv != lhs && g.stealInnerOwnedLocal(cv, assignTy))
				if moved {
					fmt.Fprintf(buf, "%s{ %s _new = %s; %s; %s = _new; }\n", indent, cType(assignTy), cv, g.rcDec(lhs, assignTy), lhs)
				} else {
					fmt.Fprintf(buf, "%s{ %s _new = %s; %s; %s; %s = _new; }\n", indent, cType(assignTy), cv, g.rcInc("_new", assignTy), g.rcDec(lhs, assignTy), lhs)
				}
			} else {
				fmt.Fprintf(buf, "%s%s = %s;\n", indent, lhs, cv)
			}
			g.dropOneUse(s.Value, indent)
			g.flushTemps(indent)
		case *FieldAssignStmt:
			bt := g.lookup(s.Base, s.Span)
			bref := g.varRef(s.Base)
			vc, vt := g.expr(s.Value)
			var sn, target string
			if strings.HasPrefix(bt, "structptr:") {
				sn = strings.TrimPrefix(bt, "structptr:")
				target = fmt.Sprintf("(%s)->%s", bref, cIdent(s.Field))
			} else if strings.HasPrefix(bt, "ref:") {
				sn = strings.TrimPrefix(bt, "ref:")
				target = fmt.Sprintf("(%s)->%s", bref, cIdent(s.Field))
			} else if strings.HasPrefix(bt, "struct:") {
				sn = strings.TrimPrefix(bt, "struct:")
				target = fmt.Sprintf("(%s).%s", bref, cIdent(s.Field))
			} else {
				g.flushPre(indent)
				g.fail(s.Span, "field assignment on non-struct %q (%s)", s.Base, bt)
				g.flushTemps(indent)
				break
			}
			ft := g.fieldValTy(sn, s.Field)
			vcv := g.coerce(vc, vt, ft)
			g.flushPre(indent)
			// Evaluate RHS into a local temporary BEFORE loading/checking the target Ref[T]
			// so side effects in s.Value (e.g. a closure reassigning `r = new(...)`) cannot UAF `r`.
			fmt.Fprintf(buf, "%s{\n%s    %s _fval = %s;\n", indent, indent, cType(ft), vcv)
			if g.isManagedRC(ft) {
				fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcInc("_fval", ft))
			}
			if strings.HasPrefix(bt, "ref:") {
				rm := g.meaning.Refs[s]
				if rm == nil || rm.NilCheck == nil {
					g.fail(s.Span, "internal: missing lowered Ref check for field write %s.%s", s.Base, s.Field)
				} else if rm.IsMutRef {
					if rm.NilCheck.IsProven() {
						if g.elisions != nil {
							g.elisions.Stats.NonNullElided++
						}
					} else {
						if g.elisions != nil {
							g.elisions.Stats.NonNullKept++
						}
						fmt.Fprintf(buf, "%s    if (%s == NULL) %s;\n", indent, bref, formatCheckFailC(rm.NilCheck.Kind))
					}
				} else {
					fmt.Fprintf(buf, "%s    aion_ref_check_writable(%s);\n", indent, bref)
				}
			}
			if g.isManagedRC(ft) {
				fmt.Fprintf(buf, "%s    %s;\n%s    %s = _fval;\n%s}\n", indent, g.rcDec(target, ft), indent, target, indent)
			} else {
				fmt.Fprintf(buf, "%s    %s = _fval;\n%s}\n", indent, target, indent)
			}
			g.refRules(s, indent)
			g.dropOneUse(s.Value, indent)
			g.flushTemps(indent)
		case *IndexAssignStmt:
			bt := g.lookup(s.Base, s.Span)
			if strings.HasPrefix(bt, "slice:") {
				unpin := g.pinExprs(s.Index, s.Value)
				ic, it := g.expr(s.Index)
				vc, vt := g.expr(s.Value)
				unpin()
				idx := g.val(ic, it, "i64")
				addr := g.find(s.Base).addr()
				im := g.meaning.Indexes[s]
				if im == nil || im.Check == nil {
					g.fail(s.Span, "internal: missing lowered bounds check for index assignment")
				}
				elided := im != nil && im.Check.IsProven()
				if g.elisions != nil {
					if elided {
						g.elisions.Stats.BoundsElided++
					} else {
						g.elisions.Stats.BoundsKept++
					}
				}
				setFn := "_set"
				if elided {
					setFn = "_set_unchecked"
				}
				// Sequence index and value evaluation strictly BEFORE CoW on the target slice
				// so mutating `s.Base` inside `s.Index` or `s.Value` cannot UAF the CoW handle.
				cowExpr := fmt.Sprintf("%s_cow(%s)", cType(bt), addr)
				if !noProofOptFlag && g.cowKnownUnique[s.Base] {
					cowExpr = g.find(s.Base).ref()
					if g.elisions != nil {
						g.elisions.Stats.CowElided++
					}
				} else if g.elisions != nil {
					g.elisions.Stats.CowKept++
				}
				if bt == "slice:u8" {
					g.flushPre(indent)
					fmt.Fprintf(buf, "%s{ int64_t _ix = %s; uint8_t _iv = (uint8_t)%s; AionSliceU8%s(%s, _ix, _iv); }\n", indent, idx, g.val(vc, vt, "i64"), setFn, cowExpr)
				} else {
					et := g.sliceElemValTy(bt)
					vcv := g.coerce(vc, vt, et)
					g.flushPre(indent)
					fmt.Fprintf(buf, "%s{ int64_t _ix = %s; %s _iv = %s; %s%s(%s, _ix, _iv); }\n", indent, idx, cType(et), vcv, cType(bt), setFn, cowExpr)
				}
				g.dropOneUse(s.Value, indent)
				g.flushTemps(indent)
				break
			}
			g.fail(s.Span, "index assignment on non-slice %q (%s)", s.Base, bt)
		case *ReturnStmt:
			g.ret(s, indent, arena)
		case *IfStmt:
			c, t := g.expr(s.Cond)
			if len(g.stmtTemps) > 0 || g.stmtPre.Len() > 0 {
				g.flushPre(indent)
				g.tempSeq++
				cv := fmt.Sprintf("_cond_%d", g.tempSeq)
				fmt.Fprintf(buf, "%sint %s = (%s) ? 1 : 0;\n", indent, cv, g.val(c, t, t))
				g.flushTemps(indent)
				fmt.Fprintf(buf, "%sif (%s) {\n", indent, cv)
			} else {
				fmt.Fprintf(buf, "%sif (%s) {\n", indent, g.val(c, t, t))
			}
			g.block(s.Then, indent+"    ", arena, true)
			if len(s.Else) > 0 {
				fmt.Fprintf(buf, "%s} else {\n", indent)
				g.block(s.Else, indent+"    ", arena, true)
			}
			fmt.Fprintf(buf, "%s}\n", indent)
		case *MatchStmt:
			g.emitMatch(s, indent, arena)
		case *SwitchStmt:
			g.emitSwitch(s, indent, arena)
		case *WhileStmt:
			for invIdx, inv := range s.Invariants {
				k := invKey{stmt: s, idx: invIdx}
				if g.meaning.InvSpecOnly[k] {
					continue
				}
				pair, ok := g.meaning.InvLink[k]
				if !ok || pair[0] == nil {
					g.fail(inv.Span, "internal: missing lowered loop invariant entry check")
					continue
				}
				if pair[0].IsProven() {
					if g.elisions != nil {
						g.elisions.Stats.InvariantsElided++
					}
					continue
				}
				if g.elisions != nil {
					g.elisions.Stats.InvariantsKept++
				}
				ic, it := g.expr(inv.Expr)
				g.flushPre(indent)
				fmt.Fprintf(buf, "%sif (!(%s)) %s;\n", indent, g.val(ic, it, it), formatCheckFailC(pair[0].Kind, pair[0].Span.Line))
				g.flushTemps(indent)
			}
			hoistedCows := g.loopCowHoistTargets(s)
			c, t := g.expr(s.Cond)
			condC := g.val(c, t, t)
			doWhileHoist := len(hoistedCows) > 0 && len(g.stmtTemps) == 0 && g.stmtPre.Len() == 0 && g.exprIsNonTrappingForLICM(s.Cond)
			loopIndent := indent
			if doWhileHoist {
				fmt.Fprintf(buf, "%sif (%s) {\n", indent, condC)
				for _, nm := range hoistedCows {
					v := g.find(nm)
					fmt.Fprintf(buf, "%s    (void)%s_cow(%s);\n", indent, cType(v.ty), v.addr())
					if g.cowKnownUnique == nil {
						g.cowKnownUnique = map[string]bool{}
					}
					g.cowKnownUnique[nm] = true
				}
				fmt.Fprintf(buf, "%s    do {\n", indent)
				loopIndent = indent + "    "
			} else if len(g.stmtTemps) > 0 || g.stmtPre.Len() > 0 {
				fmt.Fprintf(buf, "%swhile (1) {\n", indent)
				g.flushPre(indent + "    ")
				g.tempSeq++
				cv := fmt.Sprintf("_wcond_%d", g.tempSeq)
				fmt.Fprintf(buf, "%s    int %s = (%s) ? 1 : 0;\n", indent, cv, condC)
				g.flushTemps(indent + "    ")
				fmt.Fprintf(buf, "%s    if (!%s) break;\n", indent, cv)
			} else {
				fmt.Fprintf(buf, "%swhile (%s) {\n", indent, condC)
			}
			g.openLoopDefers(s)
			g.tempSeq++
			loopID := g.tempSeq
			breakTarget := &ctrlTarget{scopeIdx: len(g.scopes), label: fmt.Sprintf("__aion_break_%d", loopID)}
			contTarget := &ctrlTarget{scopeIdx: len(g.scopes), label: fmt.Sprintf("__aion_cont_%d", loopID)}
			g.breakTargets = append(g.breakTargets, breakTarget)
			g.contTargets = append(g.contTargets, contTarget)
			g.block(s.Body, loopIndent+"    ", arena, true)
			g.breakTargets = g.breakTargets[:len(g.breakTargets)-1]
			g.contTargets = g.contTargets[:len(g.contTargets)-1]
			if contTarget.used {
				fmt.Fprintf(buf, "%s    %s: ;\n", loopIndent, contTarget.label)
			}
			for invIdx, inv := range s.Invariants {
				k := invKey{stmt: s, idx: invIdx}
				if g.meaning.InvSpecOnly[k] {
					continue
				}
				pair, ok := g.meaning.InvLink[k]
				if !ok || pair[1] == nil {
					g.fail(inv.Span, "internal: missing lowered loop invariant body check")
					continue
				}
				if pair[1].IsProven() {
					if g.elisions != nil {
						g.elisions.Stats.InvariantsElided++
					}
					continue
				}
				if g.elisions != nil {
					g.elisions.Stats.InvariantsKept++
				}
				ic, it := g.expr(inv.Expr)
				g.flushPre(loopIndent + "    ")
				fmt.Fprintf(buf, "%s    if (!(%s)) %s;\n", loopIndent, g.val(ic, it, it), formatCheckFailC(pair[1].Kind, pair[1].Span.Line))
				g.flushTemps(loopIndent + "    ")
			}
			if bl, ok := s.Cond.(*BoolLitExpr); ok && bl.Val && !g.stmtsNeedTrace(s.Body) {
				fmt.Fprintf(buf, "#if defined(__GNUC__) || defined(__clang__)\n%s    __asm__ volatile(\"\");\n#endif\n", loopIndent)
			}
			if doWhileHoist {
				fmt.Fprintf(buf, "%s} while (%s);\n", loopIndent, condC)
				fmt.Fprintf(buf, "%s}\n", indent)
				for _, nm := range hoistedCows {
					delete(g.cowKnownUnique, nm)
				}
			} else {
				fmt.Fprintf(buf, "%s}\n", indent)
			}
			if breakTarget.used {
				fmt.Fprintf(buf, "%s%s: ;\n", indent, breakTarget.label)
			}
		case *BreakStmt:
			if len(g.breakTargets) > 0 {
				target := g.breakTargets[len(g.breakTargets)-1]
				for i := len(g.scopes) - 1; i >= target.scopeIdx; i-- {
					g.emitScopeCleanup(buf, indent, g.scopes[i])
				}
				target.used = true
				fmt.Fprintf(buf, "%sgoto %s;\n", indent, target.label)
			} else {
				fmt.Fprintf(buf, "%sbreak;\n", indent)
			}
		case *ContinueStmt:
			if len(g.contTargets) > 0 {
				target := g.contTargets[len(g.contTargets)-1]
				for i := len(g.scopes) - 1; i >= target.scopeIdx; i-- {
					g.emitScopeCleanup(buf, indent, g.scopes[i])
				}
				target.used = true
				fmt.Fprintf(buf, "%sgoto %s;\n", indent, target.label)
			} else {
				fmt.Fprintf(buf, "%scontinue;\n", indent)
			}
		case *DeferStmt:
			g.registerDefer(s, indent)
		case *RegionStmt:
			g.tempSeq++
			arenaVar := fmt.Sprintf("_arena_%d_%s", g.tempSeq, s.Name)
			fmt.Fprintf(buf, "%s{\n", indent)
			fmt.Fprintf(buf, "%s    AionArena %s = aion_arena_enter();\n", indent, arenaVar)
			g.push()
			arenaScope := g.scopes[len(g.scopes)-1]
			arenaScope.cleanupLines = append(arenaScope.cleanupLines, fmt.Sprintf("aion_arena_exit(&%s);", arenaVar))
			g.block(s.Body, indent+"    ", "", true)
			g.emitScopeCleanup(buf, indent+"    ", arenaScope)
			g.scopes = g.scopes[:len(g.scopes)-1]
			fmt.Fprintf(buf, "%s}\n", indent)
		case *WithStmt:
			fmt.Fprintf(buf, "%s{\n", indent)
			g.push()
			withScope := g.scopes[len(g.scopes)-1]
			inner := indent + "    "
			isPtr := false
			var elemTy string
			preLen := g.stmtPre.Len()
			tempsLen := len(g.stmtTemps)
			cleanupLen := len(withScope.cleanupLines)
			rcLen := len(withScope.ownedRC)
			var addr, ty string
			var ok bool
			near := g.collectAround(func() { addr, ty, ok = g.lvalueAddrEx(s.Target, s.IsMut, withScope) })
			if ok {
				g.preCheck(g.mutUse(s.Target, addr, ty))
				if strings.HasPrefix(ty, "mutex:") {
					g.flushPre(inner)
					g.tempSeq++
					wm := fmt.Sprintf("_wm_%d", g.tempSeq)
					elemTy = g.elemValTyFromKey(strings.TrimPrefix(ty, "mutex:"))
					fmt.Fprintf(buf, "%s%s %s = *(%s);\n", inner, cType(ty), wm, addr)
					fmt.Fprintf(buf, "%sif (%s == NULL) %s;\n", inner, wm, formatCheckFailC(CheckNilMutex))
					fmt.Fprintf(buf, "%s%s;\n", inner, g.rcInc(wm, ty))
					fmt.Fprintf(buf, "%spthread_mutex_lock(&%s->mu);\n", inner, wm)
					v := g.declare(s.Name, elemTy)
					v.ptr = true
					fmt.Fprintf(buf, "%s%s* %s = &%s->val;\n", inner, cType(elemTy), v.c, wm)
					g.flushTemps(inner)
					withScope.cleanupLines = append(withScope.cleanupLines, fmt.Sprintf("pthread_mutex_unlock(&%s->mu);", wm))
					withScope.ownedRC = append(withScope.ownedRC, rcTemp{name: wm, ty: ty})
					isPtr = true
				} else if strings.HasPrefix(ty, "ref:") {
					wr := g.lockWithRef(fmt.Sprintf("*(%s)", addr), ty, s.Target, s.IsMut, withScope)
					g.flushPre(inner)
					v := g.declare(s.Name, ty)
					v.ptr, v.mutRef = s.IsMut, s.IsMut
					if s.IsMut {
						fmt.Fprintf(buf, "%s%s* %s = %s;\n", inner, cType(ty), v.c, addr)
					} else {
						fmt.Fprintf(buf, "%s%s %s = %s;\n", inner, cType(ty), v.c, wr)
					}
					g.flushTemps(inner)
					isPtr = true
				} else {
					g.flushPre(inner)
					v := g.declare(s.Name, ty)
					v.ptr = true
					fmt.Fprintf(buf, "%s%s* %s = %s;\n", inner, cType(ty), v.c, addr)
					g.flushTemps(inner)
					isPtr = true
				}
			} else {
				g.stmtPre.Truncate(preLen)
				g.stmtTemps = g.stmtTemps[:tempsLen]
				withScope.cleanupLines = withScope.cleanupLines[:cleanupLen]
				withScope.ownedRC = withScope.ownedRC[:rcLen]
			}
			if !isPtr {
				tc, ty := g.expr(s.Target)
				if strings.HasPrefix(ty, "mutex:") {
					g.flushPre(inner)
					g.tempSeq++
					wm := fmt.Sprintf("_wm_%d", g.tempSeq)
					elemTy = g.elemValTyFromKey(strings.TrimPrefix(ty, "mutex:"))
					fmt.Fprintf(buf, "%s%s %s = %s;\n", inner, cType(ty), wm, tc)
					fmt.Fprintf(buf, "%sif (%s == NULL) %s;\n", inner, wm, formatCheckFailC(CheckNilMutex))
					fmt.Fprintf(buf, "%s%s;\n", inner, g.rcInc(wm, ty))
					fmt.Fprintf(buf, "%spthread_mutex_lock(&%s->mu);\n", inner, wm)
					v := g.declare(s.Name, elemTy)
					v.ptr = true
					fmt.Fprintf(buf, "%s%s* %s = &%s->val;\n", inner, cType(elemTy), v.c, wm)
					g.flushTemps(inner)
					withScope.cleanupLines = append(withScope.cleanupLines, fmt.Sprintf("pthread_mutex_unlock(&%s->mu);", wm))
					withScope.ownedRC = append(withScope.ownedRC, rcTemp{name: wm, ty: ty})
					isPtr = true
				} else if strings.HasPrefix(ty, "ref:") {
					wr := g.lockWithRef(tc, ty, s.Target, s.IsMut, withScope)
					g.flushPre(inner)
					v := g.declare(s.Name, ty)
					v.mutRef = s.IsMut
					fmt.Fprintf(buf, "%s%s %s = %s;\n", inner, cType(ty), v.c, wr)
					g.flushTemps(inner)
				} else {
					g.flushPre(inner)
					v := g.declare(s.Name, ty)
					fmt.Fprintf(buf, "%s%s %s = %s;\n", inner, cType(ty), v.c, tc)
					if g.isManagedRC(ty) {
						fmt.Fprintf(buf, "%s%s;\n", inner, g.rcInc(v.c, ty))
						withScope.ownedRC = append(withScope.ownedRC, rcTemp{name: v.c, ty: ty})
					}
					g.flushTemps(inner)
				}
			}
			if !ok {
				near = nil
			}
			g.withRules(s, withScope, near)
			g.block(s.Body, inner, arena, true)
			g.emitScopeCleanup(buf, inner, withScope)
			g.scopes = g.scopes[:len(g.scopes)-1]
			fmt.Fprintf(buf, "%s}\n", indent)
			if s.Assign {
				g.dropOneUse(storedValue(s.Body[len(s.Body)-1]), indent)
			}
		case *ExprStmt:
			g.discard(s.Expr, indent)
		}
	}
	if scoped {
		sc := g.scopes[len(g.scopes)-1]
		g.emitScopeCleanup(buf, indent, sc)
		g.scopes = g.scopes[:len(g.scopes)-1]
	}
}

// multiCall evaluates ce, a call with n results, into a new C struct variable with fields r0..rn-1.
// The caller owns every result and flushes the statement temporaries.
func (g *cgen) multiCall(ce *CallExpr, n int, indent string) (string, []string, bool) {
	var retC, callC string
	var tys []string
	var externFn *FnDecl
	var externNear []around
	if fn, args, ok := g.resolveCall(ce); ok {
		if len(fn.RetTypes) != n || n < 2 {
			return "", nil, false
		}
		retC = "AionRet_" + mangleIdent(fn.Name)
		defer g.pinCallArgs(nil, fn, args)()
		if g.needsProtectedCall(fn, args) {
			callC = g.emitProtectedCallExpr(fn, cFuncName(fn.Name), "", args, retC, false)
		} else if fn.ExternABI != "" {
			externFn = fn
			var argStr string
			externNear = g.collectAround(func() { argStr = g.args(fn, args) })
			callC = fmt.Sprintf("%s(%s)", cFuncName(fn.Name), argStr)
		} else {
			callC = fmt.Sprintf("%s(%s)", cFuncName(fn.Name), g.args(fn, args))
		}
		for _, rt := range fn.RetTypes {
			tys = append(tys, g.valTy(rt))
		}
	} else if ty, im := g.ifaceMethodOf(ce); im != nil {
		if len(im.RetTypes) != n || n < 2 {
			return "", nil, false
		}
		recv, _, _ := strings.Cut(ce.Callee, ".")
		retC = g.ifaceRetC(strings.TrimPrefix(ty, "iface:"), *im)
		if callC, ok = g.ifaceCallC(recv, ty, *im, ce); !ok {
			return "", nil, false
		}
		for _, rt := range im.RetTypes {
			tys = append(tys, g.valTy(rt))
		}
	} else if g.isBuiltinCall(ce.Callee) && ce.Callee == "idmap_get" && len(ce.Args) == 2 && n == 2 {
		if unpin := g.pinBuiltinArgs(ce); unpin != nil {
			defer unpin()
		}
		mc, _ := g.expr(ce.Args[0].Expr)
		kc, _ := g.expr(ce.Args[1].Expr)
		retC = "AionIdMap_GetRes"
		callC = fmt.Sprintf("AionIdMap_get(%s, (void*)(%s))", mc, kc)
		tys = []string{"i64", "bool"}
	} else if g.isBuiltinCall(ce.Callee) && strings.HasPrefix(ce.Callee, "chan_") && strings.Contains(ce.Callee, "recv") && len(ce.Args) > 0 && n == 2 {
		if unpin := g.pinBuiltinArgs(ce); unpin != nil {
			defer unpin()
		}
		chC, chT := g.expr(ce.Args[0].Expr)
		if !strings.HasPrefix(chT, "chan:") {
			return "", nil, false
		}
		retC = chanCType(chT) + "_RecvRes"
		callC = fmt.Sprintf("%s_%s(%s)", chanCType(chT), strings.TrimPrefix(ce.Callee, "chan_"), chC)
		if ce.Callee == "chan_recv_timeout" {
			tc, tt := g.expr(ce.Args[1].Expr)
			callC = fmt.Sprintf("%s_recv_timeout(%s, %s)", chanCType(chT), chC, g.val(tc, tt, "i64"))
		}
		tys = []string{g.elemValTyFromKey(strings.TrimPrefix(chT, "chan:")), "bool"}
	} else {
		return "", nil, false
	}
	g.flushPre(indent)
	g.tempSeq++
	mr := fmt.Sprintf("_mr_%d", g.tempSeq)
	fmt.Fprintf(g.buf, "%s%s %s = %s;\n", indent, retC, mr, callC)
	if externFn != nil {
		lines := append(g.lent, g.aroundChecks(ruleKey{node: ce}, ce.Span, externNear)...)
		g.lent = nil
		for _, l := range lines {
			fmt.Fprintf(g.buf, "%s%s\n", indent, l)
		}
		for i, ty := range tys {
			if g.valTyHasEnum(ty) {
				fmt.Fprintf(g.buf, "%sif (AION_UNLIKELY(!%s(&%s.r%d))) aion_fail(AION_MSG_INVALID_ENUM_TAG);\n", indent, enumValidFn(ty), mr, i)
			}
			if g.fnRules != nil && g.holdsRule(ty) {
				if line := g.deepRuleCheck(fmt.Sprintf("&%s.r%d", mr, i), ty, ruleKey{node: ce, name: fmt.Sprintf("r%d", i)}, ce.Span); line != "" {
					fmt.Fprintf(g.buf, "%s%s\n", indent, line)
				}
			}
		}
	}
	return mr, tys, true
}

func (g *cgen) dropResult(c, ty, indent string) {
	if g.isManagedRC(ty) {
		fmt.Fprintf(g.buf, "%s%s;\n", indent, g.rcDec(c, ty))
	}
}

// discard evaluates e for its effects and releases every result.
func (g *cgen) discard(e Expr, indent string) {
	if ce, ok := e.(*CallExpr); ok {
		n := 0
		if fn, _, ok := g.resolveCall(ce); ok {
			n = len(fn.RetTypes)
		} else if _, im := g.ifaceMethodOf(ce); im != nil {
			n = len(im.RetTypes)
		}
		if n > 1 {
			if mr, tys, ok := g.multiCall(ce, n, indent); ok {
				for i, ty := range tys {
					g.dropResult(fmt.Sprintf("%s.r%d", mr, i), ty, indent)
				}
				fmt.Fprintf(g.buf, "%s(void)%s;\n", indent, mr)
				g.flushTemps(indent)
				return
			}
		}
	}
	c, _ := g.expr(e)
	g.flushPre(indent)
	fmt.Fprintf(g.buf, "%s(void)(%s);\n", indent, c)
	g.flushTemps(indent)
}

func (g *cgen) emitMatch(s *MatchStmt, indent, arena string) {
	buf := g.buf
	sc, st := g.expr(s.Expr)
	if !strings.HasPrefix(st, "enum:") {
		g.fail(s.Span, "match on non-enum type %q", st)
		return
	}
	en := strings.TrimPrefix(st, "enum:")
	ed := g.enums[en]
	g.tempSeq++
	mv := fmt.Sprintf("_m_%d", g.tempSeq)
	if s.TryContinuation && len(s.Arms) == 2 && !s.Arms[0].Wildcard && !s.Arms[1].Wildcard {
		okArm, errArm := s.Arms[0], s.Arms[1]
		okTag, errTag := -1, -1
		var okDecl, errDecl EnumVariant
		for i, v := range ed.Variants {
			if v.Name == okArm.Variant {
				okTag, okDecl = i, v
			}
			if v.Name == errArm.Variant {
				errTag, errDecl = i, v
			}
		}
		if okTag >= 0 && errTag >= 0 {
			g.flushPre(indent)
			mvOwned := g.takeOwnedTemp(sc, st)
			fmt.Fprintf(buf, "%s%s %s = %s;\n", indent, cType(st), mv, sc)
			if !mvOwned {
				fmt.Fprintf(buf, "%s%s;\n", indent, g.rcInc(mv, st))
			}
			g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: mv, ty: st})
			g.flushTemps(indent)
			fmt.Fprintf(buf, "%sif (AION_UNLIKELY(%s.tag != %d)) {\n", indent, mv, okTag)
			fmt.Fprintf(buf, "%s    if (AION_UNLIKELY(%s.tag != %d)) aion_fail(AION_MSG_INVALID_ENUM_TAG);\n", indent, mv, errTag)
			g.push()
			if errArm.Binding != "" && errDecl.HasType {
				bt := g.valTy(errDecl.Type)
				v := g.declare(errArm.Binding, bt)
				fmt.Fprintf(buf, "%s    %s %s = %s.u.v_%s;\n", indent, cType(bt), v.c, mv, errDecl.Name)
				if g.isManagedRC(bt) {
					fmt.Fprintf(buf, "%s    %s.tag = -1;\n", indent, mv)
					g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: v.c, ty: bt})
				}
			}
			g.block(errArm.Body, indent+"    ", arena, false)
			errScope := g.scopes[len(g.scopes)-1]
			for i := len(errScope.ownedRC) - 1; i >= 0; i-- {
				rc := errScope.ownedRC[i]
				fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcDec(rc.name, rc.ty))
			}
			g.scopes = g.scopes[:len(g.scopes)-1]
			fmt.Fprintf(buf, "%s}\n", indent)
			if okArm.Binding != "" && okDecl.HasType {
				bt := g.valTy(okDecl.Type)
				v := g.declare(okArm.Binding, bt)
				fmt.Fprintf(buf, "%s%s %s = %s.u.v_%s;\n", indent, cType(bt), v.c, mv, okDecl.Name)
				if g.isManagedRC(bt) {
					fmt.Fprintf(buf, "%s%s.tag = -1;\n", indent, mv)
					g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: v.c, ty: bt})
				}
			}
			g.block(okArm.Body, indent, arena, false)
			return
		}
	}
	fmt.Fprintf(buf, "%s{\n", indent)
	g.push()
	g.flushPre(indent + "    ")
	mvOwned := g.takeOwnedTemp(sc, st)
	fmt.Fprintf(buf, "%s    %s %s = %s;\n", indent, cType(st), mv, sc)
	if !mvOwned {
		fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcInc(mv, st))
	}
	g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: mv, ty: st})
	g.flushTemps(indent + "    ")

	fmt.Fprintf(buf, "%s    switch (%s.tag) {\n", indent, mv)
	hasWildcard := false
	for _, arm := range s.Arms {
		if arm.Wildcard {
			hasWildcard = true
			fmt.Fprintf(buf, "%s    default: {\n", indent)
			fmt.Fprintf(buf, "%s        if (AION_UNLIKELY((uint32_t)%s.tag >= %dU)) aion_fail(AION_MSG_INVALID_ENUM_TAG);\n", indent, mv, len(ed.Variants))
			g.block(arm.Body, indent+"        ", arena, true)
			fmt.Fprintf(buf, "%s        break;\n%s    }\n", indent, indent)
			continue
		}
		tagIdx := -1
		var vDecl EnumVariant
		for i, v := range ed.Variants {
			if v.Name == arm.Variant {
				tagIdx = i
				vDecl = v
				break
			}
		}
		if tagIdx < 0 {
			g.fail(arm.Span, "unknown variant %q of enum %q", arm.Variant, en)
			continue
		}
		fmt.Fprintf(buf, "%s    case %d: {\n", indent, tagIdx)
		g.push()
		if arm.Binding != "" && vDecl.HasType {
			bt := g.valTy(vDecl.Type)
			v := g.declare(arm.Binding, bt)
			fmt.Fprintf(buf, "%s        %s %s = %s.u.v_%s;\n", indent, cType(bt), v.c, mv, vDecl.Name)
			if g.isManagedRC(bt) {
				// Transfer ownership of the payload directly from compiler temp `mv` into `arm.Binding`;
				// invalidating `mv.tag = -1` makes the outer `aion_enum_*_dec(mv)` a no-op.
				fmt.Fprintf(buf, "%s        %s.tag = -1;\n", indent, mv)
				g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: v.c, ty: bt})
			}
		}
		g.block(arm.Body, indent+"        ", arena, false)
		armScope := g.scopes[len(g.scopes)-1]
		for i := len(armScope.ownedRC) - 1; i >= 0; i-- {
			rc := armScope.ownedRC[i]
			fmt.Fprintf(buf, "%s        %s;\n", indent, g.rcDec(rc.name, rc.ty))
		}
		g.scopes = g.scopes[:len(g.scopes)-1]
		fmt.Fprintf(buf, "%s        break;\n%s    }\n", indent, indent)
	}
	if !hasWildcard {
		fmt.Fprintf(buf, "%s    default: aion_fail(AION_MSG_INVALID_ENUM_TAG);\n", indent)
	}
	fmt.Fprintf(buf, "%s    }\n", indent)
	mScope := g.scopes[len(g.scopes)-1]
	for i := len(mScope.ownedRC) - 1; i >= 0; i-- {
		rc := mScope.ownedRC[i]
		fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcDec(rc.name, rc.ty))
	}
	g.scopes = g.scopes[:len(g.scopes)-1]
	fmt.Fprintf(buf, "%s}\n", indent)
}

func (g *cgen) emitReturnUnwindAndEnsures(indent string, isMulti bool, skipRCName string) {
	buf := g.buf
	// Unwind nested scopes (releasing inner `with mut` Mutex/Ref locks and `region` arenas)
	// BEFORE running function-exit defers, then unwind top-level function locals (scope 0) AFTER defers.
	for i := len(g.scopes) - 1; i >= 1; i-- {
		g.emitScopeCleanupSkip(buf, indent, g.scopes[i], skipRCName)
	}
	g.emitDefers(indent)
	if len(g.scopes) > 0 {
		g.emitScopeCleanupSkip(buf, indent, g.scopes[0], skipRCName)
	}
	g.exitRules(buf, indent)
	savedScopes := g.scopes
	g.scopes = []*cscope{{vars: g.paramVars}}
	g.push()
	results := g.scopes[1].vars
	if isMulti {
		for i, rt := range g.fn.RetTypes {
			results[fmt.Sprintf("r%d", i)] = &cvar{ty: g.valTy(rt), c: fmt.Sprintf("_ret.r%d", i)}
		}
	} else {
		results["result"] = &cvar{ty: g.valTy(g.fn.RetType), c: "_ret"}
	}
	g.inEnsures = true
	g.usePre = false
	fm := g.meaning.Fns[g.fn]
	if fm == nil {
		g.fail(g.fn.Span, "internal: missing lowered FnMeaning for %q", g.fn.Name)
	} else {
		for _, chk := range fm.Ensures {
			if chk.IsProven() && len(g.defers) == 0 {
				if g.elisions != nil {
					g.elisions.Stats.PostcondElided++
				}
				continue
			}
			if g.elisions != nil {
				g.elisions.Stats.PostcondKept++
			}
			ec, et := g.expr(chk.CondExpr)
			g.flushPre(indent)
			fmt.Fprintf(buf, "%sif (!(%s)) %s;\n", indent, g.val(ec, et, et), formatCheckFailC(chk.Kind, g.fn.Name, chk.Span.Line))
			g.flushTemps(indent)
		}
	}
	for _, snap := range g.preSnapshotRCs {
		fmt.Fprintf(buf, "%s%s;\n", indent, g.rcDec(snap.name, snap.ty))
	}
	g.scopes = savedScopes
	g.inEnsures = false
	g.usePre = false
}

// ret releases managed RC locals in open scopes, exits the active arena,
// and checks ensures against pre-state snapshots.
func (g *cgen) ret(s *ReturnStmt, indent, arena string) {
	buf := g.buf
	if len(g.fn.RetTypes) > 1 {
		if len(s.Values) == 0 && s.Value != nil {
			ce, ok := s.Value.(*CallExpr)
			if !ok {
				g.fail(s.Span, "multi-return forwarding requires a function call")
				return
			}
			fmt.Fprintf(buf, "%s{\n", indent)
			mr, _, ok := g.multiCall(ce, len(g.fn.RetTypes), indent+"    ")
			if !ok {
				g.fail(s.Span, "multi-return forwarding callee mismatch: %q", ce.Callee)
				return
			}
			fmt.Fprintf(buf, "%s    AionRet_%s _ret;\n", indent, mangleIdent(g.fn.Name))
			for i := range g.fn.RetTypes {
				fmt.Fprintf(buf, "%s    _ret.r%d = %s.r%d;\n", indent, i, mr, i)
			}
			g.flushTemps(indent + "    ")
			g.emitReturnUnwindAndEnsures(indent+"    ", true, "")
			if g.traceActive {
				fmt.Fprintf(buf, "%s    aion_trace_pop();\n", indent)
			}
			fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
			return
		}
		defer g.pinExprs(s.Values...)()
		vcs := make([]string, len(s.Values))
		for i, v := range s.Values {
			c, t := g.expr(v)
			vcs[i] = g.coerce(c, t, g.valTy(g.fn.RetTypes[i]))
		}
		fmt.Fprintf(buf, "%s{\n", indent)
		g.flushPre(indent + "    ")
		fmt.Fprintf(buf, "%s    AionRet_%s _ret;\n", indent, mangleIdent(g.fn.Name))
		for i, rt := range g.fn.RetTypes {
			ti := g.valTy(rt)
			fmt.Fprintf(buf, "%s    _ret.r%d = %s;\n", indent, i, vcs[i])
			if g.isManagedRC(ti) {
				fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcInc(fmt.Sprintf("_ret.r%d", i), ti))
			}
		}
		g.flushTemps(indent + "    ")
		g.emitReturnUnwindAndEnsures(indent+"    ", true, "")
		if g.traceActive {
			fmt.Fprintf(buf, "%s    aion_trace_pop();\n", indent)
		}
		fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
		return
	}
	retTy := g.valTy(g.fn.RetType)
	// Fast path 1: `return x` moving an owned local variable directly into `_ret` (0 inc, 0 dec on this path).
	if movedC, ok := g.canMoveReturnLocal(s.Value, retTy); ok {
		fmt.Fprintf(buf, "%s{\n", indent)
		fmt.Fprintf(buf, "%s    %s _ret = %s;\n", indent, cType(retTy), movedC)
		g.emitReturnUnwindAndEnsures(indent+"    ", false, movedC)
		if g.traceActive {
			fmt.Fprintf(buf, "%s    aion_trace_pop();\n", indent)
		}
		fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
		return
	}
	// Fast path 2: `return Enum.Variant(x)` moving an owned local `x` straight into the returned enum.
	if ce, ok := s.Value.(*CallExpr); ok && len(ce.Args) == 1 && strings.HasPrefix(retTy, "enum:") {
		if idx := strings.LastIndexByte(ce.Callee, '.'); idx > 0 {
			en := strings.TrimPrefix(retTy, "enum:")
			if ce.Callee[:idx] == en {
				if ed := g.enums[en]; ed != nil {
					methName := ce.Callee[idx+1:]
					for _, v := range ed.Variants {
						if v.Name == methName && v.HasType {
							pt := g.valTy(v.Type)
							if movedC, ok2 := g.canMoveReturnLocal(ce.Args[0].Expr, pt); ok2 {
								fmt.Fprintf(buf, "%s{\n", indent)
								fmt.Fprintf(buf, "%s    %s _ret = aion_enum_%s_make_move_%s(%s);\n", indent, cType(retTy), ed.Name, v.Name, movedC)
								g.emitReturnUnwindAndEnsures(indent+"    ", false, movedC)
								if g.traceActive {
									fmt.Fprintf(buf, "%s    aion_trace_pop();\n", indent)
								}
								fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
								return
							}
							break
						}
					}
				}
			}
		}
	}
	c, t := g.expr(s.Value)
	cv := g.coerce(c, t, retTy)
	fmt.Fprintf(buf, "%s{\n", indent)
	g.flushPre(indent + "    ")
	if g.isManagedRC(retTy) {
		fmt.Fprintf(buf, "%s    %s _ret = %s;\n", indent, cType(retTy), cv)
		if !g.takeOwnedTemp(cv, retTy) {
			fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcInc("_ret", retTy))
		}
	} else {
		fmt.Fprintf(buf, "%s    %s _ret = %s;\n", indent, cType(retTy), cv)
	}
	g.flushTemps(indent + "    ")
	g.emitReturnUnwindAndEnsures(indent+"    ", false, "")
	if g.traceActive {
		fmt.Fprintf(buf, "%s    aion_trace_pop();\n", indent)
	}
	fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
}

// coerce converts an expression of type t to want, hoisting an RC fat pointer when boxing to an interface.
func (g *cgen) coerce(c, t, want string) string {
	if strings.HasPrefix(want, "iface:") && t != want {
		iname := strings.TrimPrefix(want, "iface:")
		base, sn, _ := strings.Cut(t, ":")
		if id := g.ifaces[iname]; id != nil && (base == "struct" || base == "structptr" || base == "ref") && !g.implementsIface(sn, id) {
			g.fail(Span{}, "type %s does not implement %s: a method is missing or its signature differs", sn, iname)
			return "0"
		}
		switch {
		case t == "nil":
			return fmt.Sprintf("((AionIface_%s){0})", iname)
		case strings.HasPrefix(t, "struct:"):
			sn := strings.TrimPrefix(t, "struct:")
			if mfn, mname := ifaceNeedsRef(g.funcs, sn, g.ifaces[iname]); mfn != nil {
				g.fail(Span{}, "type %q does not implement interface %q: method %q requires Ref[%s]", sn, iname, mname, sn)
				return "0"
			}
			return g.hoistTemp(fmt.Sprintf("aion_iface_%s_from_%s(%s)", iname, sn, c), want)
		case strings.HasPrefix(t, "structptr:"):
			sn := strings.TrimPrefix(t, "structptr:")
			if mfn, mname := ifaceNeedsRef(g.funcs, sn, g.ifaces[iname]); mfn != nil {
				g.fail(Span{}, "type %q does not implement interface %q: method %q requires Ref[%s]", sn, iname, mname, sn)
				return "0"
			}
			return g.hoistTemp(fmt.Sprintf("aion_iface_%s_from_%s(*%s)", iname, sn, c), want)
		case strings.HasPrefix(t, "ref:"):
			sn := strings.TrimPrefix(t, "ref:")
			return g.hoistTemp(fmt.Sprintf("aion_iface_%s_from_Ref_%s(%s)", iname, sn, c), want)
		}
	}
	return g.val(c, t, want)
}

// val converts an expression of type t to a plain C value of type want.
func (g *cgen) val(c, t, want string) string {
	if t == "nil" {
		if strings.HasPrefix(want, "fn:") {
			return fmt.Sprintf("((%s){0})", cType(want))
		}
		return "NULL"
	}
	if strings.HasPrefix(t, "structptr:") && want == "struct:"+strings.TrimPrefix(t, "structptr:") {
		return "(*" + c + ")"
	}
	if t == "wide" && isIntType(want) {
		return fmt.Sprintf("((%s)%s)", cType(want), g.fromWide(c, want))
	}
	if t == want || want == "bool" || (t == "bool" && want == "i64") {
		return c
	}
	if t == "flit" {
		if want == "f32" && !strings.ContainsAny(c, "() ") {
			return c + "f"
		}
		if want == "f64" {
			return c
		}
	}
	if t == "f32" || t == "f64" || t == "flit" {
		switch want {
		case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
			if t == "f32" {
				return fmt.Sprintf("aion_f32_to_%s(%s)", want, c)
			}
			return fmt.Sprintf("aion_f64_to_%s((double)(%s))", want, c)
		}
	}
	if strings.HasPrefix(want, "map:") || strings.HasPrefix(want, "slice:") || strings.HasPrefix(want, "ref:") ||
		strings.HasPrefix(want, "chan:") || strings.HasPrefix(want, "mutex:") || strings.HasPrefix(want, "struct:") ||
		strings.HasPrefix(want, "enum:") || strings.HasPrefix(want, "iface:") || strings.HasPrefix(want, "fn:") ||
		strings.HasPrefix(want, "cap:") || want == "str" || want == "idmap" || t == "idmap" || want == "weak" || t == "weak" || isSimdType(want) {
		g.fail(Span{}, "type mismatch: cannot cast %q to %q", t, want)
		return c
	}
	return fmt.Sprintf("((%s)%s)", cType(want), c)
}

func unify(a, b string) string {
	switch {
	case a == "f64" || b == "f64":
		return "f64"
	case a == "f32" || b == "f32":
		return "f32"
	case a == "flit" && b == "flit":
		return "flit"
	case a == "flit" || b == "flit":
		return "f32"
	case a == b && (a == "i8" || a == "i16" || a == "i32" || a == "u8" || a == "u16" || a == "u32" || a == "u64"):
		return a
	}
	return "i64"
}

func (g *cgen) unknownVar(sp Span, what, name string) {
	if g.inDefer {
		g.fail(sp, "a deferred statement runs when the function returns, where %q no longer exists: declare it outside the inner block", name)
		return
	}
	g.fail(sp, "unknown %s %q", what, name)
}

func (g *cgen) expr(e Expr) (string, string) {
	if v, ok := g.pins[e]; ok {
		return v.c, v.ty
	}
	c, t := g.exprText(e)
	c = g.checkedValue(e, c, t)
	if len(c) > 2*maxCNesting && isScalarTy(t) && cNesting(c) > maxCNesting {
		v := g.stable(c, t)
		return v.c, v.ty
	}
	return c, t
}

// pathBase evaluates the base of a field access; the rule of a variable read in part is not checked.
func (g *cgen) pathBase(e Expr) (string, string) {
	switch e.(type) {
	case *IdentExpr, *FieldExpr:
		if _, pinned := g.pins[e]; !pinned {
			return g.exprText(e)
		}
	}
	return g.expr(e)
}

// maxCNesting is the bracket depth at which a number moves into a temporary; clang rejects
// more than 256 levels, and the surrounding statement adds some of its own.
const maxCNesting = 64

func cNesting(c string) int {
	depth, most := 0, 0
	for i := 0; i < len(c); i++ {
		switch c[i] {
		case '(', '{', '[':
			depth++
			most = max(most, depth)
		case ')', '}', ']':
			depth--
		}
	}
	return most
}

func isScalarTy(t string) bool {
	switch t {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool":
		return true
	}
	return false
}

func (g *cgen) exprText(e Expr) (string, string) {
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return fmt.Sprintf("%dULL", ex.UVal), "u64"
		}
		if ex.Val == -1<<63 {
			return "INT64_MIN", "i64"
		}
		return fmt.Sprintf("%dLL", ex.Val), "i64"
	case *FloatLitExpr:
		// The parser folds each minus into Text; C would read "--" as a decrement.
		return strings.ReplaceAll(ex.Text, "--", ""), "flit"
	case *BoolLitExpr:
		if ex.Val {
			return "1", "bool"
		}
		return "0", "bool"
	case *NilLitExpr:
		return "NULL", "nil"
	case *StrLitExpr:
		if strings.IndexByte(ex.Val, 0) >= 0 {
			return fmt.Sprintf("aion_str_litn(%s, %dLL)", cStrLit(ex.Val), len(ex.Val)), "str"
		}
		return fmt.Sprintf("aion_str_lit(%s)", cStrLit(ex.Val)), "str"
	case *IdentExpr:
		if v := g.find(ex.Name); v != nil {
			if g.usePre && g.paramVars[ex.Name] == v {
				return "_pre_" + ex.Name, v.ty
			}
			if v.okVar != "" {
				g.preCheck(fmt.Sprintf("if (AION_UNLIKELY(!%s)) aion_fail(AION_MSG_UNINIT_ENUM);", v.okVar))
			}
			if isStructPtr(v.ty) {
				return v.value(), "struct:" + strings.TrimPrefix(v.ty, "structptr:")
			}
			return v.ref(), v.ty
		}
		if fn, ok := g.funcs[ex.Name]; ok {
			fnTy := g.fnValTyOfDecl(fn)
			return fmt.Sprintf("((%s){ aion_fnwrap_%s, NULL, NULL, NULL })", fnCType(fnTy), mangleIdent(fn.Name)), fnTy
		}
		g.unknownVar(ex.Span, "variable", ex.Name)
		return "0", "i64"
	case *FnLitExpr:
		cid, ok := g.closID[ex]
		if !ok {
			g.fail(ex.Span, "internal: missing lowered FnMeaning for a closure")
		}
		fnTy := g.fnValTyOfLit(ex)
		cname := fnCType(fnTy)
		if len(ex.Captures) == 0 {
			return fmt.Sprintf("((%s){ aion_clos_fn_%d, NULL, NULL, NULL })", cname, cid), fnTy
		}
		hasByRef := false
		for _, capInfo := range ex.Captures {
			if capInfo.ByRef {
				hasByRef = true
			}
		}
		if hasByRef {
			g.tempSeq++
			envVar := fmt.Sprintf("_senv_%d", g.tempSeq)
			var inits []string
			var rcFields []rcTemp
			for _, capInfo := range ex.Captures {
				v := g.find(capInfo.Name)
				if v == nil {
					g.unknownVar(ex.Span, "captured variable", capInfo.Name)
					return "0", "i64"
				}
				src := v.value()
				if capInfo.ByRef {
					src = v.addr()
				} else {
					g.captureRule(ex, v)
					cty := g.valTy(capInfo.Ty)
					if g.isManagedRC(cty) {
						rcFields = append(rcFields, rcTemp{name: envVar + "." + cIdent(capInfo.Name), ty: cty})
					}
				}
				inits = append(inits, fmt.Sprintf(".%s = %s", cIdent(capInfo.Name), src))
			}
			fmt.Fprintf(&g.stmtPre, "AionClosEnv_%d %s = { %s };\n", cid, envVar, strings.Join(inits, ", "))
			for _, rf := range rcFields {
				fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(rf.name, rf.ty))
				if len(g.scopes) > 0 {
					sc := g.scopes[len(g.scopes)-1]
					sc.ownedRC = append(sc.ownedRC, rf)
				}
			}
			return fmt.Sprintf("((%s){ aion_clos_fn_%d, (void*)&%s, NULL, NULL })", cname, cid, envVar), fnTy
		}
		var cargs []string
		for _, capInfo := range ex.Captures {
			v := g.find(capInfo.Name)
			if v == nil {
				g.unknownVar(ex.Span, "captured variable", capInfo.Name)
				return "0", "i64"
			}
			g.captureRule(ex, v)
			cargs = append(cargs, v.value())
		}
		return g.hoistTemp(fmt.Sprintf("aion_clos_new_%d(%s)", cid, strings.Join(cargs, ", ")), fnTy), fnTy
	case *UnaryExpr:
		c, t := g.expr(ex.X)
		if ex.Op == "!" {
			return fmt.Sprintf("(!(%s))", g.val(c, t, t)), "bool"
		}
		am := g.meaning.Arith[ex]
		if am == nil {
			g.fail(ex.Span, "internal: missing lowered meaning for unary %q", ex.Op)
			return fmt.Sprintf("(-(%s))", c), t
		}
		switch am.Mode {
		case ArithExact:
			c, t, _ = g.wideBinary("-", "0", "i64", c, t)
			return c, t
		case ArithChecked:
			ty := am.IntType
			if isIntType(t) && ty != t {
				g.fail(ex.Span, "internal: lowered unary %q type %q disagrees with %q", ex.Op, ty, t)
			}
			if isSignedIntType(ty) {
				if am.AllChecksProven() {
					if g.elisions != nil {
						g.elisions.Stats.OverflowElided++
					}
					return fmt.Sprintf("((%s)(-(%s)))", cType(ty), g.val(c, t, ty)), ty
				}
				if g.elisions != nil {
					g.elisions.Stats.OverflowKept++
				}
			}
			return fmt.Sprintf("aion_neg_%s(%s)", ty, g.val(c, t, ty)), ty
		default:
			return fmt.Sprintf("(-(%s))", c), t
		}
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, ok2 := g.enums[id.Name]; ok2 {
				for i, v := range ed.Variants {
					if v.Name == ex.Field {
						return fmt.Sprintf("((AionEnum_%s){.tag = %d})", ed.Name, i), "enum:" + ed.Name
					}
				}
			}
		}
		xc, xt := g.pathBase(ex.X)
		if id, ok := ex.X.(*IdentExpr); ok {
			if v := g.find(id.Name); v != nil && isStructPtr(v.ty) && xc == v.value() {
				xc, xt = v.ref(), v.ty
			}
		}
		if strings.HasPrefix(xt, "structptr:") {
			sn := strings.TrimPrefix(xt, "structptr:")
			return fmt.Sprintf("(%s->%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field)
		}
		if strings.HasPrefix(xt, "ref:") {
			sn := strings.TrimPrefix(xt, "ref:")
			rm := g.meaning.Refs[ex]
			if (rm != nil && rm.IsMutRef) || g.canElideBorrowCheckOnRefParam(ex) {
				if rm != nil && rm.NilCheck != nil && rm.NilCheck.IsProven() {
					if g.elisions != nil {
						g.elisions.Stats.NonNullElided++
					}
					return fmt.Sprintf("(%s->%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field)
				}
				if g.elisions != nil {
					g.elisions.Stats.NonNullKept++
				}
				return fmt.Sprintf("(((AionStruct_%s*)aion_ref_nonnull(%s))->%s)", sn, xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field)
			}
			return fmt.Sprintf("(((AionStruct_%s*)aion_ref_rd(%s))->%s)", sn, xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field)
		}
		if strings.HasPrefix(xt, "struct:") {
			sn := strings.TrimPrefix(xt, "struct:")
			return fmt.Sprintf("(%s.%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field)
		}
		g.fail(ex.Span, "field access %q on non-struct type %q", ex.Field, xt)
		return "0", "i64"
	case *SliceExpr:
		base := &IdentExpr{Name: ex.Base, Span: ex.Span}
		defer g.pinPlaceRead(base, ex.Lo, ex.Hi)()
		bref, bt := g.expr(base)
		lo := "0LL"
		if ex.Lo != nil {
			lc, lt := g.expr(ex.Lo)
			g.tempSeq++
			loTmp := fmt.Sprintf("_slo_%d", g.tempSeq)
			fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", loTmp, g.val(lc, lt, "i64"))
			lo = loTmp
		}
		hi := ""
		if ex.Hi != nil {
			hc, ht := g.expr(ex.Hi)
			g.tempSeq++
			hiTmp := fmt.Sprintf("_shi_%d", g.tempSeq)
			fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", hiTmp, g.val(hc, ht, "i64"))
			hi = hiTmp
		} else if bt == "str" {
			hi = fmt.Sprintf("((%s).len)", bref)
		} else {
			hi = fmt.Sprintf("((%s) != NULL ? (%s)->len : 0LL)", bref, bref)
		}
		if bt == "str" {
			return g.hoistTemp(fmt.Sprintf("aion_str_slice(%s, %s, %s)", bref, lo, hi), "str"), "str"
		}
		if strings.HasPrefix(bt, "slice:") {
			return g.hoistTemp(fmt.Sprintf("%s_subslice(%s, %s, %s)", cType(bt), bref, lo, hi), bt), bt
		}
		g.fail(ex.Span, "cannot slice %q of type %q", ex.Base, bt)
		return "0", "i64"
	case *StructLitExpr:
		sd, ok := g.structs[ex.TypeName]
		if !ok {
			g.fail(ex.Span, "unknown struct type %q", ex.TypeName)
			return "0", "i64"
		}
		var vals []Expr
		for _, fld := range ex.Fields {
			vals = append(vals, fld.Value)
		}
		defer g.pinExprs(vals...)()
		var inits []string
		provided := map[string]bool{}
		for i, fld := range ex.Fields {
			fname := fld.Name
			if fname == "" && i < len(sd.Fields) {
				fname = sd.Fields[i].Name
			}
			provided[fname] = true
			vc, vt := g.expr(fld.Value)
			ft := g.fieldValTy(ex.TypeName, fname)
			inits = append(inits, fmt.Sprintf(".%s = %s", cIdent(fname), g.coerce(vc, vt, ft)))
		}
		for _, fld := range sd.Fields {
			if !provided[fld.Name] {
				ft := g.valTy(fld.Type)
				if z := g.zeroInitFieldExpr(ft); z != "" {
					inits = append(inits, fmt.Sprintf(".%s = %s", cIdent(fld.Name), z))
				}
			}
		}
		lit := fmt.Sprintf("(AionStruct_%s){%s}", ex.TypeName, strings.Join(inits, ", "))
		if len(inits) == 0 {
			lit = fmt.Sprintf("(AionStruct_%s){0}", ex.TypeName)
		}
		return g.checkedLit(ex, sd, provided, lit), "struct:" + ex.TypeName
	case *IndexExpr:
		var bc, bt string
		base := ex.BaseExpr
		if base == nil {
			base = &IdentExpr{Name: ex.Base, Span: ex.Span}
		}
		defer g.pinPlaceRead(base, ex.Index)()
		if ex.BaseExpr != nil {
			bc, bt = g.expr(base)
			if g.isManagedRC(bt) {
				g.tempSeq++
				btmp := fmt.Sprintf("_ib_%d", g.tempSeq)
				fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n%s;\n", cType(bt), btmp, bc, g.rcInc(btmp, bt))
				g.stmtTemps = append(g.stmtTemps, rcTemp{name: btmp, ty: bt})
				bc = btmp
			}
		} else {
			bc, bt = g.expr(base)
		}
		if bt == "str" {
			ic, it := g.expr(ex.Index)
			idxExpr := g.val(ic, it, "i64")
			if _, isId := ex.Index.(*IdentExpr); !isId {
				if _, isLit := ex.Index.(*IntLitExpr); !isLit {
					g.tempSeq++
					ixTmp := fmt.Sprintf("_ix_%d", g.tempSeq)
					fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", ixTmp, idxExpr)
					idxExpr = ixTmp
				}
			}
			im := g.meaning.Indexes[ex]
			if im == nil || im.Check == nil {
				g.fail(ex.Span, "internal: missing lowered str bounds check")
				return "0", "i64"
			}
			if im.Check.IsProven() {
				if g.elisions != nil {
					g.elisions.Stats.BoundsElided++
				}
				return fmt.Sprintf("aion_str_byte_unchecked(%s, %s)", bc, idxExpr), "i64"
			}
			if g.elisions != nil {
				g.elisions.Stats.BoundsKept++
			}
			return fmt.Sprintf("aion_str_byte(%s, %s)", bc, idxExpr), "i64"
		}
		if strings.HasPrefix(bt, "slice:") {
			ic, it := g.expr(ex.Index)
			idxExpr := g.val(ic, it, "i64")
			if _, isId := ex.Index.(*IdentExpr); !isId {
				if _, isLit := ex.Index.(*IntLitExpr); !isLit {
					g.tempSeq++
					ixTmp := fmt.Sprintf("_ix_%d", g.tempSeq)
					fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", ixTmp, idxExpr)
					idxExpr = ixTmp
				}
			}
			im := g.meaning.Indexes[ex]
			if im == nil || im.Check == nil {
				g.fail(ex.Span, "internal: missing lowered slice bounds check")
				return "0", "i64"
			}
			elided := im.Check.IsProven()
			if g.elisions != nil {
				if elided {
					g.elisions.Stats.BoundsElided++
				} else {
					g.elisions.Stats.BoundsKept++
				}
			}
			getFn := "_get"
			if elided {
				getFn = "_get_unchecked"
			}
			return fmt.Sprintf("%s%s(%s, %s)", cType(bt), getFn, bc, idxExpr), g.sliceElemValTy(bt)
		}
		g.fail(ex.Span, "cannot index expression of type %q", bt)
		return "0", "i64"
	case *BinaryExpr:
		if ex.Op == "&&" || ex.Op == "||" || ex.Op == "==>" {
			lc, _ := g.expr(ex.Left)
			rc := g.lazyBool(func() string { c, _ := g.expr(ex.Right); return c })
			if ex.Op == "==>" {
				return fmt.Sprintf("(!(%s) || (%s))", lc, rc), "bool"
			}
			return fmt.Sprintf("((%s) %s (%s))", lc, ex.Op, rc), "bool"
		}
		first, second := ex.inOrder()
		defer g.pinExprs(*first, *second)()
		lc, lt := g.expr(ex.Left)
		rc, rt := g.expr(ex.Right)
		if am := g.meaning.Arith[ex]; am != nil && am.Mode == ArithExact {
			if c, t, ok := g.wideBinary(ex.Op, lc, lt, rc, rt); ok {
				return c, t
			}
		}
		if (lt == "nil" || rt == "nil") && (ex.Op == "==" || ex.Op == "!=") {
			part := func(c, t string) string {
				switch {
				case strings.HasPrefix(t, "fn:"):
					return "(" + c + ").fn"
				case strings.HasPrefix(t, "iface:"):
					return "(" + c + ").vt"
				}
				return c
			}
			lc, rc = part(lc, lt), part(rc, rt)
			return fmt.Sprintf("((%s) %s (%s))", lc, ex.Op, rc), "bool"
		}
		if strings.HasPrefix(lt, "struct:") && lt == rt && (ex.Op == "==" || ex.Op == "!=") {
			return fmt.Sprintf("(%s(%s, %s) %s 1)", g.structEq(lt), lc, rc, ex.Op), "bool"
		}
		if lt == "str" && rt == "str" {
			switch ex.Op {
			case "+":
				return g.hoistTemp(fmt.Sprintf("aion_str_concat(%s, %s)", lc, rc), "str"), "str"
			case "==":
				return fmt.Sprintf("(aion_str_eq_s(%s, %s) != 0)", lc, rc), "bool"
			case "!=":
				return fmt.Sprintf("(aion_str_eq_s(%s, %s) == 0)", lc, rc), "bool"
			}
		}
		switch ex.Op {
		case "+", "-", "*", "/", "%":
			am := g.meaning.Arith[ex]
			if am == nil {
				g.fail(ex.Span, "internal: missing lowered meaning for binary %q", ex.Op)
				return "0", "i64"
			}
			ty := am.IntType
			if expected := resolveBinArithType(ex.Op, ex.Left, ex.Right, lt, rt); expected != ty {
				g.fail(ex.Span, "internal: lowered binary %q type %q disagrees with %q", ex.Op, ty, expected)
			}
			if ty == "flit" {
				return fmt.Sprintf("(%s %s %s)", lc, ex.Op, rc), "flit"
			}
			if am.Mode == ArithChecked {
				lv, rv := g.val(lc, lt, ty), g.val(rc, rt, ty)
				if ex.Op == "/" || ex.Op == "%" {
					if am.AllChecksProven() {
						if g.elisions != nil {
							g.elisions.Stats.DivModElided++
						}
						return fmt.Sprintf("((%s)((%s) %s (%s)))", cType(ty), lv, ex.Op, rv), ty
					}
					if g.elisions != nil {
						g.elisions.Stats.DivModKept++
					}
				} else {
					if am.AllChecksProven() {
						if g.elisions != nil {
							g.elisions.Stats.OverflowElided++
						}
						return fmt.Sprintf("((%s)((%s) %s (%s)))", cType(ty), lv, ex.Op, rv), ty
					}
					if g.elisions != nil {
						g.elisions.Stats.OverflowKept++
					}
				}
				opName := map[string]string{"+": "add", "-": "sub", "*": "mul", "/": "div", "%": "mod"}[ex.Op]
				return fmt.Sprintf("aion_%s_%s(%s, %s)", opName, ty, lv, rv), ty
			}
			return fmt.Sprintf("(%s %s %s)", g.val(lc, lt, ty), ex.Op, g.val(rc, rt, ty)), ty
		case "&", "|", "^":
			ty := bitType(ex.Op, ex.Left, ex.Right, lt, rt)
			return fmt.Sprintf("((%s)(%s %s %s))", cType(ty), g.val(lc, lt, ty), ex.Op, g.val(rc, rt, ty)), ty
		case "<<", ">>":
			am := g.meaning.Arith[ex]
			if am == nil {
				g.fail(ex.Span, "internal: missing lowered meaning for shift %q", ex.Op)
				return "0", "i64"
			}
			if (lt == "u64") != (am.LeftType == "u64") {
				g.fail(ex.Span, "internal: lowered shift %q left type %q disagrees with %q", ex.Op, am.LeftType, lt)
			}
			fnOp := "shl"
			if ex.Op == ">>" {
				fnOp = "shr"
			}
			if am.LeftType == "u64" {
				if am.RightType == "u64" {
					return fmt.Sprintf("aion_%s_u64(%s, %s)", fnOp, g.val(lc, lt, "u64"), g.val(rc, rt, "u64")), "u64"
				}
				return fmt.Sprintf("aion_%s_u64_s(%s, %s)", fnOp, g.val(lc, lt, "u64"), g.val(rc, rt, "i64")), "u64"
			}
			ty := bitType(ex.Op, ex.Left, ex.Right, lt, rt)
			return fmt.Sprintf("((%s)aion_%s_i64(%s, %s))", cType(ty), fnOp, g.val(lc, lt, "i64"), g.val(rc, rt, "i64")), ty
		case "&&", "||":
			return fmt.Sprintf("(%s %s %s)", g.val(lc, lt, lt), ex.Op, g.val(rc, rt, rt)), "bool"
		default:
			return g.compare(ex.Op, ex.Left, lc, lt, ex.Right, rc, rt), "bool"
		}
	case *CallExpr:
		return g.call(ex)
	}
	return "0", "i64"
}

// compare is `left op right` for two values that are not text; lc and rc are their C text.
func (g *cgen) compare(op string, left Expr, lc, lt string, right Expr, rc, rt string) string {
	ty := unify(lt, rt)
	if ty == "flit" {
		ty = "f64"
	}
	if isIntType(lt) && isFloatTy(rt) {
		return g.cmpIntFloat(left, lc, lt, op, rc)
	}
	if isFloatTy(lt) && isIntType(rt) {
		return g.cmpIntFloat(right, rc, rt, flipCmp(op), lc)
	}
	// Exact mathematical comparison when mixing u64 with any signed/narrow int or literal:
	// never cast uint64_t down to signed int64_t (which wraps u64 >= 2^63 negative!).
	if lt == "u64" || rt == "u64" {
		if lt == "u64" && rt == "u64" {
			return fmt.Sprintf("((uint64_t)(%s) %s (uint64_t)(%s))", lc, op, rc)
		}
		if lt == "u64" && isIntType(rt) {
			if lit, ok := right.(*IntLitExpr); ok && !lit.Unsigned && lit.Val >= 0 {
				return fmt.Sprintf("((uint64_t)(%s) %s (uint64_t)(%dULL))", lc, op, lit.Val)
			}
			if rt == "u8" || rt == "u16" || rt == "u32" {
				return fmt.Sprintf("((uint64_t)(%s) %s (uint64_t)(%s))", lc, op, rc)
			}
			uTmp := g.hoistTemp(g.val(lc, lt, "u64"), "u64")
			sTmp := g.hoistTemp(g.val(rc, rt, "i64"), "i64")
			switch op {
			case "==":
				return fmt.Sprintf("((%s) >= 0 && (%s) == (uint64_t)(%s))", sTmp, uTmp, sTmp)
			case "!=":
				return fmt.Sprintf("((%s) < 0 || (%s) != (uint64_t)(%s))", sTmp, uTmp, sTmp)
			case "<":
				return fmt.Sprintf("((%s) > 0 && (%s) < (uint64_t)(%s))", sTmp, uTmp, sTmp)
			case "<=":
				return fmt.Sprintf("((%s) >= 0 && (%s) <= (uint64_t)(%s))", sTmp, uTmp, sTmp)
			case ">":
				return fmt.Sprintf("((%s) < 0 || (%s) > (uint64_t)(%s))", sTmp, uTmp, sTmp)
			case ">=":
				return fmt.Sprintf("((%s) <= 0 || (%s) >= (uint64_t)(%s))", sTmp, uTmp, sTmp)
			}
		}
		if rt == "u64" && isIntType(lt) {
			if lit, ok := left.(*IntLitExpr); ok && !lit.Unsigned && lit.Val >= 0 {
				return fmt.Sprintf("((uint64_t)(%dULL) %s (uint64_t)(%s))", lit.Val, op, rc)
			}
			if lt == "u8" || lt == "u16" || lt == "u32" {
				return fmt.Sprintf("((uint64_t)(%s) %s (uint64_t)(%s))", lc, op, rc)
			}
			sTmp := g.hoistTemp(g.val(lc, lt, "i64"), "i64")
			uTmp := g.hoistTemp(g.val(rc, rt, "u64"), "u64")
			switch op {
			case "==":
				return fmt.Sprintf("((%s) >= 0 && (uint64_t)(%s) == (%s))", sTmp, sTmp, uTmp)
			case "!=":
				return fmt.Sprintf("((%s) < 0 || (uint64_t)(%s) != (%s))", sTmp, sTmp, uTmp)
			case "<":
				return fmt.Sprintf("((%s) < 0 || (uint64_t)(%s) < (%s))", sTmp, sTmp, uTmp)
			case "<=":
				return fmt.Sprintf("((%s) <= 0 || (uint64_t)(%s) <= (%s))", sTmp, sTmp, uTmp)
			case ">":
				return fmt.Sprintf("((%s) > 0 && (uint64_t)(%s) > (%s))", sTmp, sTmp, uTmp)
			case ">=":
				return fmt.Sprintf("((%s) >= 0 && (uint64_t)(%s) >= (%s))", sTmp, sTmp, uTmp)
			}
		}
	}
	return fmt.Sprintf("(%s %s %s)", g.val(lc, lt, ty), op, g.val(rc, rt, ty))
}

// cmpIntFloat compares an integer with a float by their exact values.
func (g *cgen) cmpIntFloat(e Expr, n, ty, op, f string) string {
	if f64Holds(e, ty) {
		return fmt.Sprintf("((double)(%s) %s (double)(%s))", n, op, f)
	}
	if ty != "u64" {
		ty = "i64"
	}
	return fmt.Sprintf("(aion_cmp_%s_f64(%s, (double)(%s)) %s 0)", ty, n, f, op)
}

// f64Holds reports whether every value of the integer e of type ty is exact as an f64.
func f64Holds(e Expr, ty string) bool {
	if lit, ok := e.(*IntLitExpr); ok {
		n := big.NewInt(lit.Val)
		if lit.Unsigned {
			n.SetUint64(lit.UVal)
		}
		return floatHolds(n, "f64")
	}
	return intBits(ty) <= 32
}

// flipCmp is the comparison that holds for (b, a) when op holds for (a, b).
func flipCmp(op string) string {
	switch op {
	case "<":
		return ">"
	case "<=":
		return ">="
	case ">":
		return "<"
	case ">=":
		return "<="
	}
	return op
}

// lazyBool emits a condition whose own temporaries are created and released only when C reaches it.
func (g *cgen) lazyBool(emit func() string) string {
	savedPre, savedTemps := g.stmtPre.String(), g.stmtTemps
	g.stmtPre.Reset()
	g.stmtTemps = nil
	c := emit()
	pre, temps := g.stmtPre.String(), g.stmtTemps
	g.stmtPre.Reset()
	g.stmtPre.WriteString(savedPre)
	g.stmtTemps = savedTemps
	if pre == "" && len(temps) == 0 {
		return c
	}
	var sb strings.Builder
	sb.WriteString("({ ")
	sb.WriteString(pre)
	g.tempSeq++
	rv := fmt.Sprintf("_sc_%d", g.tempSeq)
	fmt.Fprintf(&sb, "int %s = ((%s) != 0); ", rv, c)
	for i := len(temps) - 1; i >= 0; i-- {
		fmt.Fprintf(&sb, "%s; ", g.rcDec(temps[i].name, temps[i].ty))
	}
	fmt.Fprintf(&sb, "%s; })", rv)
	return sb.String()
}

// sliceLiteral builds `[]T{a, b}`, element by element, from left to right.
func (g *cgen) sliceLiteral(ex *CallExpr) (string, string) {
	st := g.valTy(*ex.MakeType)
	et := g.sliceElemValTy(st)
	plain := scalarType(et) || isFloatType(et)
	n := 0
	if plain {
		n = len(ex.Args)
	}
	s := g.hoistTemp(fmt.Sprintf("%s_new(%d)", cType(st), n), st)
	if plain && n > 8 && !slices.ContainsFunc(ex.Args, func(a CallArg) bool { return !numberLit(a.Expr) }) {
		vals := make([]string, n) // one copy: a statement for each is slow to compile
		for i, a := range ex.Args {
			vc, vt := g.expr(a.Expr)
			vals[i] = g.coerce(vc, vt, et)
		}
		fmt.Fprintf(&g.stmtPre, "{ static const %s all[] = {%s}; memcpy(%s->data, all, sizeof all); }\n", cType(et), strings.Join(vals, ", "), s)
		return s, st
	}
	for i, a := range ex.Args {
		vc, vt := g.expr(a.Expr)
		v := g.coerce(vc, vt, et)
		if plain {
			fmt.Fprintf(&g.stmtPre, "%s->data[%d] = %s;\n", s, i, v)
		} else {
			fmt.Fprintf(&g.stmtPre, "%s_push(%s, %s);\n", cType(st), s, v)
		}
	}
	return s, st
}

// numberLit reports whether e is a written number or bool, perhaps with a minus.
func numberLit(e Expr) bool {
	if u, ok := e.(*UnaryExpr); ok && u.Op == "-" {
		e = u.X
	}
	switch e.(type) {
	case *IntLitExpr, *FloatLitExpr, *BoolLitExpr:
		return true
	}
	return false
}

// isBuiltinCall reports whether callee reaches the language's own function: a local
// function value or a user function of the same name wins over it.
func (g *cgen) isBuiltinCall(callee string) bool {
	return g.localFn(callee) == nil && g.funcs[callee] == nil
}

func (g *cgen) call(ex *CallExpr) (string, string) {
	if v := g.localFn(ex.Callee); v != nil {
		return g.callFnValue(ex, v.ty)
	}
	if fn := g.funcs[ex.Callee]; fn != nil {
		return g.callUser(fn, ex)
	}
	if unpin := g.pinBuiltinArgs(ex); unpin != nil {
		defer unpin()
	}
	argv := func(i int) (string, string) { return g.expr(ex.Args[i].Expr) }
	unary := func() (string, string) {
		if len(ex.Args) != 1 {
			g.fail(ex.Span, "%s expects 1 argument", ex.Callee)
			return "0", "i64"
		}
		return argv(0)
	}
	if strings.HasPrefix(ex.Callee, "make_slice_") {
		dt := strings.TrimPrefix(ex.Callee, "make_slice_")
		st := g.sliceValTyFromDType(dt)
		if ex.MakeType != nil && ex.MakeType.Name == "Slice" {
			st = g.valTy(*ex.MakeType)
		}
		c, t := unary()
		n := g.val(c, t, "i64")
		if et := g.sliceElemValTy(st); g.valTyHasZero(et) && g.holdsRule(et) {
			n = g.plainTemp(n, "i64")
			g.checkedZero(ex, et, n+" > 0")
		}
		return g.hoistTemp(fmt.Sprintf("%s_new(%s)", cType(st), n), st), st
	}
	madeTy := func(kind, callee string) string {
		if ex.MakeType != nil {
			return g.valTy(*ex.MakeType)
		}
		return kind + strings.TrimPrefix(ex.Callee, callee)
	}
	if strings.HasPrefix(ex.Callee, "make_map:") {
		mt := madeTy("map:", "make_map:")
		return g.hoistTemp(fmt.Sprintf("%s_new()", cType(mt)), mt), mt
	}
	if strings.HasPrefix(ex.Callee, "make_chan:") {
		cht := madeTy("chan:", "make_chan:")
		capExpr := "0LL"
		if len(ex.Args) >= 1 {
			cc, ct := argv(0)
			capExpr = g.val(cc, ct, "i64")
		}
		return g.hoistTemp(fmt.Sprintf("%s_new(%s)", chanCType(cht), capExpr), cht), cht
	}
	if strings.HasPrefix(ex.Callee, "make_mutex:") {
		mut := madeTy("mutex:", "make_mutex:")
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(mut, "mutex:"))
		initExpr := g.zeroExprFor(elemTy)
		if len(ex.Args) >= 1 {
			vc, vt := argv(0)
			initExpr = g.coerce(vc, vt, elemTy)
		} else {
			g.checkedZero(ex, elemTy, "")
		}
		return g.hoistTemp(fmt.Sprintf("%s_new(%s)", mutexCType(mut), initExpr), mut), mut
	}
	switch ex.Callee {
	case "new":
		vc, vt := unary()
		if !strings.HasPrefix(vt, "struct:") {
			g.fail(ex.Span, "new(...) expects a struct literal, got %q", vt)
			return "NULL", "nil"
		}
		sn := strings.TrimPrefix(vt, "struct:")
		return g.hoistTemp(fmt.Sprintf("aion_ref_%s_new(%s)", sn, vc), "ref:"+sn), "ref:" + sn
	case sliceLit:
		return g.sliceLiteral(ex)
	case weakNew:
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_weak_new((void*)(%s))", c), "weak"), "weak"
	case weakGet:
		c, _ := argv(0)
		_, rt := argv(1)
		return g.hoistTemp(fmt.Sprintf("(%s)aion_weak_get(%s)", cType(rt), c), rt), rt
	case "is_nil":
		c, _ := unary()
		return fmt.Sprintf("((%s) == NULL)", c), "bool"
	case "str_cmp":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "str_cmp expects 2 arguments")
			return "0LL", "i64"
		}
		ac, _ := argv(0)
		bc, _ := argv(1)
		return fmt.Sprintf("((int64_t)aion_str_cmp(%s, %s))", ac, bc), "i64"
	case "rsqrt", "sqrt":
		c, t := unary()
		if t == "f64" {
			if ex.Callee == "rsqrt" {
				return fmt.Sprintf("(1.0 / sqrt(%s))", c), "f64"
			}
			return fmt.Sprintf("sqrt(%s)", c), "f64"
		}
		if ex.Callee == "rsqrt" {
			return fmt.Sprintf("(1.0f / sqrtf(%s))", g.val(c, t, "f32")), "f32"
		}
		return fmt.Sprintf("sqrtf(%s)", g.val(c, t, "f32")), "f32"
	case "exp", "log", "cos", "sin":
		c, t := unary()
		if t == "f64" {
			return fmt.Sprintf("%s(%s)", ex.Callee, c), "f64"
		}
		return fmt.Sprintf("%sf(%s)", ex.Callee, g.val(c, t, "f32")), "f32"
	case "pow":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "pow expects 2 arguments")
			return "0", "f32"
		}
		ac, at := argv(0)
		bc, bt := argv(1)
		if at == "f64" || bt == "f64" {
			return fmt.Sprintf("pow(%s, %s)", g.val(ac, at, "f64"), g.val(bc, bt, "f64")), "f64"
		}
		return fmt.Sprintf("powf(%s, %s)", g.val(ac, at, "f32"), g.val(bc, bt, "f32")), "f32"
	case "f32", "f64", "i64", "i8", "i16", "i32", "u8", "u16", "u32", "u64":
		c, t := unary()
		cm := g.meaning.Casts[ex]
		if cm == nil {
			g.fail(ex.Span, "internal: missing lowered cast meaning for %s", ex.Callee)
			return g.val(c, t, ex.Callee), ex.Callee
		}
		switch cm.Mode {
		case CastExactFit:
			return fmt.Sprintf("((%s)%s)", cType(cm.DstType), g.fromWide(c, cm.DstType)), cm.DstType
		case CastFloatToIntZero:
			if t == "f32" {
				return fmt.Sprintf("aion_f32_to_%s(%s)", cm.DstType, c), cm.DstType
			}
			return fmt.Sprintf("aion_f64_to_%s((double)(%s))", cm.DstType, c), cm.DstType
		default:
			return g.val(c, t, cm.DstType), cm.DstType
		}
	case "f32_to_bits":
		c, t := unary()
		return fmt.Sprintf("aion_f32_to_bits(%s)", g.val(c, t, "f32")), "i64"
	case "f32_from_bits":
		c, t := unary()
		return fmt.Sprintf("aion_f32_from_bits(%s)", g.val(c, t, "i64")), "f32"
	case "f64_to_bits":
		c, t := unary()
		return fmt.Sprintf("aion_f64_to_bits(%s)", g.val(c, t, "f64")), "i64"
	case "f64_from_bits":
		c, t := unary()
		return fmt.Sprintf("aion_f64_from_bits(%s)", g.val(c, t, "i64")), "f64"
	case "f64_to_str":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("aion_f64_to_str(%s)", g.val(c, t, "f64")), "str"), "str"
	case "str_to_f64":
		c, t := unary()
		return fmt.Sprintf("aion_str_to_f64(%s)", g.val(c, t, "str")), "f64"
	case "f64_is_nan":
		c, t := unary()
		return fmt.Sprintf("aion_f64_is_nan(%s)", g.val(c, t, "f64")), "bool"
	case "f64_is_inf":
		c, t := unary()
		return fmt.Sprintf("aion_f64_is_inf(%s)", g.val(c, t, "f64")), "bool"
	case "f64_nan":
		return "aion_f64_nan()", "f64"
	case "f64_inf":
		c, t := unary()
		return fmt.Sprintf("aion_f64_inf(%s)", g.val(c, t, "i64")), "f64"
	case "print_f64":
		c, t := unary()
		return fmt.Sprintf("(printf(\"%%.17g\", %s), 0LL)", g.val(c, t, "f64")), "i64"
	case "args_len":
		return "aion_args_len()", "i64"
	case "args_get":
		c, t := unary()
		return fmt.Sprintf("aion_str_lit(aion_args_get(%s))", g.val(c, t, "i64")), "str"
	case "str_eq":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "str_eq expects 2 arguments")
			return "0", "bool"
		}
		ac, _ := argv(0)
		bc, _ := argv(1)
		return fmt.Sprintf("aion_str_eq_s(%s, %s)", ac, bc), "bool"
	case "str_concat":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "str_concat expects 2 arguments")
			return "aion_str_lit(\"\")", "str"
		}
		ac, _ := argv(0)
		bc, _ := argv(1)
		return g.hoistTemp(fmt.Sprintf("aion_str_concat(%s, %s)", ac, bc), "str"), "str"
	case "str_slice":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "str_slice expects (s, lo, hi)")
			return "aion_str_lit(\"\")", "str"
		}
		sc, _ := argv(0)
		lc, lt := argv(1)
		hc, ht := argv(2)
		return g.hoistTemp(fmt.Sprintf("aion_str_slice(%s, %s, %s)", sc, g.val(lc, lt, "i64"), g.val(hc, ht, "i64")), "str"), "str"
	case "str_find":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "str_find expects (s, sub)")
			return "-1LL", "i64"
		}
		sc, _ := argv(0)
		subc, _ := argv(1)
		return fmt.Sprintf("aion_str_find(%s, %s)", sc, subc), "i64"
	case "str_byte":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "str_byte expects (s, i)")
			return "0LL", "i64"
		}
		sc, _ := argv(0)
		ic, it := argv(1)
		return fmt.Sprintf("aion_str_byte(%s, %s)", sc, g.val(ic, it, "i64")), "i64"
	case "i64_to_str":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("aion_i64_to_str(%s)", g.val(c, t, "i64")), "str"), "str"
	case "str_to_i64":
		c, _ := unary()
		return fmt.Sprintf("aion_str_to_i64(%s)", c), "i64"
	case "str_to_bytes":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_str_to_bytes(%s)", c), "slice:u8"), "slice:u8"
	case "bytes_to_str":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_bytes_to_str(%s)", c), "str"), "str"
	case "len":
		c, t := unary()
		switch {
		case t == "str":
			return fmt.Sprintf("(%s).len", c), "i64"
		case strings.HasPrefix(t, "slice:"), strings.HasPrefix(t, "map:"):
			return fmt.Sprintf("({ %s _lv = (%s); _lv != NULL ? _lv->len : 0LL; })", cType(t), c), "i64"
		default:
			g.fail(ex.Span, "len() unsupported on type %q", t)
			return "0LL", "i64"
		}
	case "cap":
		c, t := unary()
		return fmt.Sprintf("({ %s _cv = (%s); _cv == NULL ? 0LL : _cv->cap < 0 ? _cv->len : _cv->cap; })", cType(t), c), "i64"
	case "sha256_hex":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_sha256_hex(%s)", c), "str"), "str"
	case "ed25519_pubkey":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_ed25519_pubkey(%s)", c), "str"), "str"
	case "ed25519_sign":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "ed25519_sign expects (seed_hex, msg)")
			return "aion_str_lit(\"\")", "str"
		}
		sc, _ := argv(0)
		mc, _ := argv(1)
		return g.hoistTemp(fmt.Sprintf("aion_ed25519_sign(%s, %s)", sc, mc), "str"), "str"
	case "ed25519_verify":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "ed25519_verify expects (pub_hex, msg, sig_hex)")
			return "0", "bool"
		}
		pc, _ := argv(0)
		mc, _ := argv(1)
		sigc, _ := argv(2)
		return fmt.Sprintf("aion_ed25519_verify(%s, %s, %s)", pc, mc, sigc), "bool"
	case "idmap_new":
		return g.hoistTemp("AionIdMap_new()", "idmap"), "idmap"
	case "idmap_len":
		mc, _ := unary()
		return fmt.Sprintf("AionIdMap_len(%s)", mc), "i64"
	case "idmap_put":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "idmap_put expects (mut IdMap, Ref[T], i64)")
			return "0LL", "i64"
		}
		// Key and value are evaluated before CoW, as in map_set.
		kc, kct := argv(1)
		if !strings.HasPrefix(kct, "ref:") {
			g.fail(ex.Span, "idmap_put key must be Ref[T], got %q", kct)
			return "0LL", "i64"
		}
		g.tempSeq++
		ktmp := fmt.Sprintf("_mk_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "void* %s = (void*)(%s);\n", ktmp, kc)
		vc, vct := argv(2)
		g.tempSeq++
		vtmp := fmt.Sprintf("_mv_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", vtmp, g.val(vc, vct, "i64"))
		var mc, addr, ty string
		var ok bool
		near := g.collectAround(func() { addr, ty, ok = g.lvalueAddr(ex.Args[0].Expr) })
		if ok && ty == "idmap" {
			mc = fmt.Sprintf("AionIdMap_cow(%s)", addr)
		} else {
			mc, _ = argv(0)
		}
		return g.afterBuiltin(ex, fmt.Sprintf("AionIdMap_put(%s, %s, aion_ref_%s_dec_void, %s)", mc, ktmp, strings.TrimPrefix(kct, "ref:"), vtmp), near), "i64"
	case "make_map_str_i64":
		return g.hoistTemp("AionMapStrI64_new()", "map:str:i64"), "map:str:i64"
	case "make_map_str_str":
		return g.hoistTemp("AionMapStrStr_new()", "map:str:str"), "map:str:str"
	case "map_set":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "map_set expects (mut map, key, val)")
			return "0LL", "i64"
		}
		// Evaluate key and value strictly BEFORE CoW on the map so mutating the map inside
		// key/value subexpressions cannot UAF the CoW handle.
		kc, kct := argv(1)
		g.tempSeq++
		ktmp := fmt.Sprintf("_mk_%d", g.tempSeq)
		keep := kct == "str" || strings.HasPrefix(kct, "struct:")
		if keep {
			fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(kct), ktmp, kc)
			if g.isManagedRC(kct) {
				fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ktmp, kct))
				g.stmtTemps = append(g.stmtTemps, rcTemp{name: ktmp, ty: kct})
			}
			kc = ktmp
		}
		vc, vct := argv(2)
		var mc, mt, addr, ty string
		var ok bool
		near := g.collectAround(func() { addr, ty, ok = g.lvalueAddr(ex.Args[0].Expr) })
		if ok && strings.HasPrefix(ty, "map:") {
			mt = ty
			mc = fmt.Sprintf("%s_cow(%s)", cType(mt), addr)
		} else {
			mc, mt = argv(0)
		}
		if !strings.HasPrefix(mt, "map:") {
			g.fail(ex.Span, "map_set unsupported on %q", mt)
			return "0LL", "i64"
		}
		kt, vt := g.mapKeyValTy(mt)
		kval := g.val(kc, kct, kt)
		if !keep {
			fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(kt), ktmp, kval)
			kval = ktmp
		}
		g.tempSeq++
		vtmp := fmt.Sprintf("_mv_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(vt), vtmp, g.coerce(vc, vct, vt))
		if g.isManagedRC(vt) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(vtmp, vt))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: vtmp, ty: vt})
		}
		return g.afterBuiltin(ex, fmt.Sprintf("%s_set(%s, %s, %s)", cType(mt), mc, kval, vtmp), near), "i64"
	case "map_get":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "map_get expects (map, key)")
			return "0LL", "i64"
		}
		kc, kct := argv(1)
		mc, mt := argv(0)
		if !strings.HasPrefix(mt, "map:") {
			g.fail(ex.Span, "map_get unsupported on %q", mt)
			return "0LL", "i64"
		}
		kt, vt := g.mapKeyValTy(mt)
		g.tempSeq++
		ktmp := fmt.Sprintf("_mk_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(kt), ktmp, g.val(kc, kct, kt))
		if g.isManagedRC(kt) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ktmp, kt))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: ktmp, ty: kt})
		}
		res := fmt.Sprintf("%s_get(%s, %s)", cType(mt), mc, ktmp)
		if g.valTyHasZero(vt) {
			return g.checkedResult(ex, res, vt), vt
		}
		return res, vt
	case "map_has":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "map_has expects (map, key)")
			return "0", "bool"
		}
		kc, kct := argv(1)
		mc, mt := argv(0)
		kt, _ := g.mapKeyValTy(mt)
		g.tempSeq++
		ktmp := fmt.Sprintf("_mk_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(kt), ktmp, g.val(kc, kct, kt))
		if g.isManagedRC(kt) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ktmp, kt))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: ktmp, ty: kt})
		}
		return fmt.Sprintf("%s_has(%s, %s)", cType(mt), mc, ktmp), "bool"
	case "map_del":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "map_del expects (mut map, key)")
			return "0LL", "i64"
		}
		kc, kct := argv(1)
		var mc, mt, addr, ty string
		var ok bool
		near := g.collectAround(func() { addr, ty, ok = g.lvalueAddr(ex.Args[0].Expr) })
		if ok && strings.HasPrefix(ty, "map:") {
			mt = ty
			mc = fmt.Sprintf("%s_cow(%s)", cType(mt), addr)
		} else {
			mc, mt = argv(0)
		}
		kt, _ := g.mapKeyValTy(mt)
		g.tempSeq++
		ktmp := fmt.Sprintf("_mk_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(kt), ktmp, g.val(kc, kct, kt))
		if g.isManagedRC(kt) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ktmp, kt))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: ktmp, ty: kt})
		}
		return g.afterBuiltin(ex, fmt.Sprintf("%s_del(%s, %s)", cType(mt), mc, ktmp), near), "i64"
	case "map_keys":
		mc, mt := unary()
		kt, _ := g.mapKeyValTy(mt)
		kslice := keySliceTy(kt)
		return g.hoistTemp(fmt.Sprintf("%s_keys(%s)", cType(mt), mc), kslice), kslice
	case "flush_stdout":
		return "aion_flush_stdout()", "i64"
	case "tcp_listen":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_listen(%s)", g.val(c, t, "i64")), "i64"
	case "tcp_listen_addr":
		hc, _ := argv(0)
		pc, pt := argv(1)
		return fmt.Sprintf("aion_tcp_listen_addr(%s, %s)", hc, g.val(pc, pt, "i64")), "i64"
	case "tcp_port":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_port(%s)", g.val(c, t, "i64")), "i64"
	case "tcp_peer_addr":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("aion_tcp_peer_addr(%s)", g.val(c, t, "i64")), "str"), "str"
	case "tcp_accept":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_accept(%s)", g.val(c, t, "i64")), "i64"
	case "tcp_read":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "tcp_read expects (fd, max_bytes)")
			return "aion_str_lit(\"\")", "str"
		}
		fc, ft := argv(0)
		mc, mt := argv(1)
		return g.hoistTemp(fmt.Sprintf("aion_tcp_read(%s, %s)", g.val(fc, ft, "i64"), g.val(mc, mt, "i64")), "str"), "str"
	case "tcp_write":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "tcp_write expects (fd, data)")
			return "0LL", "i64"
		}
		fc, ft := argv(0)
		dc, _ := argv(1)
		return fmt.Sprintf("aion_tcp_write(%s, %s)", g.val(fc, ft, "i64"), dc), "i64"
	case "tcp_close":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_close(%s)", g.val(c, t, "i64")), "i64"
	case "tcp_shutdown":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_shutdown(%s)", g.val(c, t, "i64")), "i64"
	case "tcp_connect":
		hc, _ := argv(0)
		pc, pt := argv(1)
		return fmt.Sprintf("aion_tcp_connect(%s, %s)", hc, g.val(pc, pt, "i64")), "i64"
	case "tcp_connect_timeout":
		hc, _ := argv(0)
		pc, pt := argv(1)
		mc, mt := argv(2)
		return fmt.Sprintf("aion_tcp_connect_timeout(%s, %s, %s)", hc, g.val(pc, pt, "i64"), g.val(mc, mt, "i64")), "i64"
	case "tcp_set_timeout":
		fc, ft := argv(0)
		mc, mt := argv(1)
		return fmt.Sprintf("aion_tcp_set_timeout(%s, %s)", g.val(fc, ft, "i64"), g.val(mc, mt, "i64")), "i64"
	case "tcp_accept_timeout":
		fc, ft := argv(0)
		mc, mt := argv(1)
		return fmt.Sprintf("aion_tcp_accept_timeout(%s, %s)", g.val(fc, ft, "i64"), g.val(mc, mt, "i64")), "i64"
	case "proof_assert", "unfold", "fold":
		return "0LL", "i64"
	case "declassify":
		if len(ex.Args) == 1 {
			return g.expr(ex.Args[0].Expr)
		}
		return "0LL", "i64"
	case "old":
		savedPre := g.usePre
		g.usePre = true
		c, t := g.expr(ex.Args[0].Expr)
		g.usePre = savedPre
		return c, t
	case "time_ms":
		return "aion_time_ms()", "i64"
	case "sleep_ms":
		c, t := unary()
		return fmt.Sprintf("aion_sleep_ms(%s)", g.val(c, t, "i64")), "i64"
	case "mutex_new":
		return "aion_mutex_new()", "i64"
	case "mutex_lock":
		c, t := unary()
		return fmt.Sprintf("aion_mutex_lock(%s)", g.val(c, t, "i64")), "i64"
	case "mutex_unlock":
		c, t := unary()
		return fmt.Sprintf("aion_mutex_unlock(%s)", g.val(c, t, "i64")), "i64"
	case "mutex_free":
		c, t := unary()
		return fmt.Sprintf("aion_mutex_free(%s)", g.val(c, t, "i64")), "i64"
	case "chan_new":
		c, t := unary()
		return fmt.Sprintf("aion_chan_new(%s)", g.val(c, t, "i64")), "i64"
	case "chan_send_str":
		cc, ct := argv(0)
		mc, _ := argv(1)
		return fmt.Sprintf("aion_chan_send_str(%s, %s)", g.val(cc, ct, "i64"), mc), "i64"
	case "chan_recv_str":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("aion_chan_recv_str(%s)", g.val(c, t, "i64")), "str"), "str"
	case "chan_send", "chan_try_send":
		cc, ct := argv(0)
		if !strings.HasPrefix(ct, "chan:") {
			g.fail(ex.Span, "%s requires Chan[T], got %q", ex.Callee, ct)
			return "-1LL", "i64"
		}
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(ct, "chan:"))
		vc, vt := argv(1)
		return fmt.Sprintf("%s_%s(%s, %s)", chanCType(ct), strings.TrimPrefix(ex.Callee, "chan_"), cc, g.coerce(vc, vt, elemTy)), "i64"
	case "chan_recv", "chan_try_recv":
		cc, ct := argv(0)
		if !strings.HasPrefix(ct, "chan:") {
			g.fail(ex.Span, "%s requires Chan[T], got %q", ex.Callee, ct)
			return "0LL", "i64"
		}
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(ct, "chan:"))
		resExpr := fmt.Sprintf("%s_%s(%s).r0", chanCType(ct), strings.TrimPrefix(ex.Callee, "chan_"), cc)
		if g.isManagedRC(elemTy) {
			resExpr = g.hoistTemp(resExpr, elemTy)
		}
		return g.checkedResult(ex, resExpr, elemTy), elemTy
	case "chan_recv_timeout":
		cc, ct := argv(0)
		if !strings.HasPrefix(ct, "chan:") {
			g.fail(ex.Span, "chan_recv_timeout requires Chan[T], got %q", ct)
			return "0LL", "i64"
		}
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(ct, "chan:"))
		tc, tt := argv(1)
		resExpr := fmt.Sprintf("%s_recv_timeout(%s, %s).r0", chanCType(ct), cc, g.val(tc, tt, "i64"))
		if g.isManagedRC(elemTy) {
			resExpr = g.hoistTemp(resExpr, elemTy)
		}
		return g.checkedResult(ex, resExpr, elemTy), elemTy
	case "chan_len":
		cc, ct := argv(0)
		if !strings.HasPrefix(ct, "chan:") {
			g.fail(ex.Span, "chan_len requires Chan[T], got %q", ct)
			return "0LL", "i64"
		}
		return fmt.Sprintf("%s_len(%s)", chanCType(ct), cc), "i64"
	case "chan_select":
		tc, tt := argv(0)
		var hdrs []string
		for i := 1; i < len(ex.Args); i++ {
			cc, ct := argv(i)
			if !strings.HasPrefix(ct, "chan:") {
				g.fail(ex.Args[i].Span, "chan_select arg %d requires Chan[T], got %q", i, ct)
				return "-1LL", "i64"
			}
			hdrs = append(hdrs, fmt.Sprintf("&(%s)->hdr", cc))
		}
		g.tempSeq++
		arrName := fmt.Sprintf("_sel_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "AionChanHeader* %s[] = { %s };\n", arrName, strings.Join(hdrs, ", "))
		return fmt.Sprintf("aion_chan_select_hdrs(%s, %dLL, %s)", g.val(tc, tt, "i64"), len(hdrs), arrName), "i64"
	case "mutex_get":
		mc, mt := argv(0)
		if !strings.HasPrefix(mt, "mutex:") {
			g.fail(ex.Span, "mutex_get requires Mutex[T], got %q", mt)
			return "0LL", "i64"
		}
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(mt, "mutex:"))
		resExpr := fmt.Sprintf("%s_get(%s)", mutexCType(mt), mc)
		if g.isManagedRC(elemTy) {
			resExpr = g.hoistTemp(resExpr, elemTy)
		}
		return g.checkedResult(ex, resExpr, elemTy), elemTy
	case "mutex_set":
		mc, mt := argv(0)
		if !strings.HasPrefix(mt, "mutex:") {
			g.fail(ex.Span, "mutex_set requires Mutex[T], got %q", mt)
			return "-1LL", "i64"
		}
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(mt, "mutex:"))
		vc, vt := argv(1)
		return fmt.Sprintf("%s_set(%s, %s)", mutexCType(mt), mc, g.coerce(vc, vt, elemTy)), "i64"
	case "chan_close":
		c, t := unary()
		if strings.HasPrefix(t, "chan:") {
			return fmt.Sprintf("%s_close(%s)", chanCType(t), c), "i64"
		}
		return fmt.Sprintf("aion_chan_close(%s)", g.val(c, t, "i64")), "i64"
	case "chan_free":
		c, t := unary()
		return fmt.Sprintf("aion_chan_free(%s)", g.val(c, t, "i64")), "i64"
	case "thread_spawn":
		fc, ft := argv(0)
		g.tempSeq++
		tmp := fmt.Sprintf("_thr_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\nif (%s.fn == NULL) %s;\n", cType(ft), tmp, fc, tmp, formatCheckFailC(CheckNilFunc))
		return fmt.Sprintf("aion_thread_spawn(%s.fn, %s.env, %s.inc, %s.dec)", tmp, tmp, tmp, tmp), "i64"
	case "thread_join":
		c, t := unary()
		return fmt.Sprintf("aion_thread_join(%s)", g.val(c, t, "i64")), "i64"
	case "file_open":
		pc, _ := argv(0)
		mc, mt := argv(1)
		return fmt.Sprintf("aion_file_open(%s, %s)", pc, g.val(mc, mt, "i64")), "i64"
	case "file_pread":
		fc, ft := argv(0)
		oc, ot := argv(1)
		nc, nt := argv(2)
		return g.hoistTemp(fmt.Sprintf("aion_file_pread(%s, %s, %s)", g.val(fc, ft, "i64"), g.val(oc, ot, "i64"), g.val(nc, nt, "i64")), "slice:u8"), "slice:u8"
	case "file_pwrite":
		fc, ft := argv(0)
		oc, ot := argv(1)
		dc, _ := argv(2)
		return fmt.Sprintf("aion_file_pwrite(%s, %s, %s)", g.val(fc, ft, "i64"), g.val(oc, ot, "i64"), dc), "i64"
	case "file_fsync":
		c, t := unary()
		return fmt.Sprintf("aion_file_fsync(%s)", g.val(c, t, "i64")), "i64"
	case "file_size":
		c, t := unary()
		return fmt.Sprintf("aion_file_size(%s)", g.val(c, t, "i64")), "i64"
	case "file_close":
		c, t := unary()
		return fmt.Sprintf("aion_file_close(%s)", g.val(c, t, "i64")), "i64"
	case "file_exists":
		c, _ := unary()
		return fmt.Sprintf("aion_file_exists(%s)", c), "bool"
	case "file_rename":
		a, _ := argv(0)
		b, _ := argv(1)
		return fmt.Sprintf("aion_file_rename(%s, %s)", a, b), "i64"
	case "file_remove":
		c, _ := unary()
		return fmt.Sprintf("aion_file_remove(%s)", c), "i64"
	case "dir_mkdir_all":
		c, _ := unary()
		return fmt.Sprintf("aion_dir_mkdir_all(%s)", c), "i64"
	case "env_get":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_env_get(%s)", c), "str"), "str"
	case "env_has":
		c, _ := unary()
		return fmt.Sprintf("aion_env_has(%s)", c), "bool"
	case "sig_trap_shutdown":
		return "aion_sig_trap_shutdown()", "i64"
	case "sig_shutdown_requested":
		return "aion_sig_shutdown_requested()", "bool"
	case "csprng_bytes":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("aion_csprng_bytes(%s)", g.val(c, t, "i64")), "slice:u8"), "slice:u8"
	case "dir_list":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_dir_list(%s)", c), "slice:str"), "slice:str"
	case "file_read_text":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_file_read_text(%s)", c), "str"), "str"
	case "file_append_line":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "file_append_line expects (path, line)")
			return "0LL", "i64"
		}
		pc, _ := argv(0)
		lc, _ := argv(1)
		return fmt.Sprintf("aion_file_append_line(%s, %s)", pc, lc), "i64"
	case "make_slice_u8":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("AionSliceU8_new(%s)", g.val(c, t, "i64")), "slice:u8"), "slice:u8"
	case "make_slice_i64":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("AionSliceI64_new(%s)", g.val(c, t, "i64")), "slice:i64"), "slice:i64"
	case "make_slice_f32":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("AionSliceF32_new(%s)", g.val(c, t, "i64")), "slice:f32"), "slice:f32"
	case "make_slice_str":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("AionSliceStr_new(%s)", g.val(c, t, "i64")), "slice:str"), "slice:str"
	case "push":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "push expects (mut slice, val)")
			return "0LL", "i64"
		}
		// Sequence value evaluation strictly BEFORE CoW on the slice so mutating the slice inside
		// the pushed expression cannot UAF the CoW handle.
		vc, vt := argv(1)
		var sc, st, addr, ty string
		var ok bool
		near := g.collectAround(func() { addr, ty, ok = g.lvalueAddr(ex.Args[0].Expr) })
		if ok && strings.HasPrefix(ty, "slice:") {
			st = ty
			sc = fmt.Sprintf("%s_cow(%s)", cType(st), addr)
		} else {
			sc, st = argv(0)
		}
		if !strings.HasPrefix(st, "slice:") {
			g.fail(ex.Span, "push expects a slice, got %q", st)
			return "0LL", "i64"
		}
		g.tempSeq++
		ptmp := fmt.Sprintf("_pv_%d", g.tempSeq)
		if st == "slice:u8" {
			fmt.Fprintf(&g.stmtPre, "uint8_t %s = (uint8_t)%s;\n", ptmp, g.val(vc, vt, "i64"))
			return g.afterBuiltin(ex, fmt.Sprintf("AionSliceU8_push(%s, %s)", sc, ptmp), near), "i64"
		}
		et := g.sliceElemValTy(st)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(et), ptmp, g.coerce(vc, vt, et))
		if g.isManagedRC(et) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ptmp, et))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: ptmp, ty: et})
		}
		return g.afterBuiltin(ex, fmt.Sprintf("%s_push(%s, %s)", cType(st), sc, ptmp), near), "i64"
	case "append":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "append expects (slice, val)")
			return "NULL", "slice:i64"
		}
		// Evaluate appended element strictly BEFORE loading the slice handle so
		// `ys := append(xs, replace(mut xs))` cannot read a freed handle.
		vc, vt := argv(1)
		sc, st := argv(0)
		if !strings.HasPrefix(st, "slice:") {
			g.fail(ex.Span, "append expects a slice, got %q", st)
			return "NULL", "slice:i64"
		}
		g.tempSeq++
		atmp := fmt.Sprintf("_av_%d", g.tempSeq)
		if st == "slice:u8" {
			fmt.Fprintf(&g.stmtPre, "uint8_t %s = (uint8_t)%s;\n", atmp, g.val(vc, vt, "i64"))
			return g.hoistTemp(fmt.Sprintf("AionSliceU8_append(%s, %s)", sc, atmp), st), st
		}
		et := g.sliceElemValTy(st)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(et), atmp, g.coerce(vc, vt, et))
		if g.isManagedRC(et) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(atmp, et))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: atmp, ty: et})
		}
		return g.hoistTemp(fmt.Sprintf("%s_append(%s, %s)", cType(st), sc, atmp), st), st
	case "wrap_add", "wrap_sub", "wrap_mul":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "%s expects 2 arguments", ex.Callee)
			return "0LL", "i64"
		}
		if am := g.meaning.Arith[ex]; am == nil || am.Mode != ArithWrapping {
			g.fail(ex.Span, "internal: missing lowered wrapping meaning for %s", ex.Callee)
		}
		ac, at := argv(0)
		bc, bt := argv(1)
		return fmt.Sprintf("aion_%s_i64(%s, %s)", ex.Callee, g.val(ac, at, "i64"), g.val(bc, bt, "i64")), "i64"
	case "assert":
		cm := g.meaning.Calls[ex]
		if cm == nil || cm.AssertCheck == nil {
			g.fail(ex.Span, "internal: missing lowered assert check")
			return "0", "i64"
		}
		if len(ex.Args) == 1 {
			cc, _ := g.expr(ex.Args[0].Expr)
			return fmt.Sprintf("((%s) ? 0LL : (%s, 0LL))", cc, formatCheckFailC(cm.AssertCheck.Kind, ex.Span.Line)), "i64"
		}
		if len(ex.Args) == 2 {
			cc, _ := g.expr(ex.Args[0].Expr)
			mc, _ := g.expr(ex.Args[1].Expr)
			return fmt.Sprintf("((%s) ? 0LL : (aion_fail((%s).data), 0LL))", cc, mc), "i64"
		}
		g.fail(ex.Span, "assert expects 1 or 2 arguments")
		return "0", "i64"
	case "print_str":
		c, _ := unary()
		return fmt.Sprintf("aion_print_s(%s)", c), "i64"
	case "print_i64":
		c, t := unary()
		return fmt.Sprintf("aion_print_i64(%s)", g.val(c, t, "i64")), "i64"
	case "print_f32":
		c, t := unary()
		return fmt.Sprintf("aion_print_f32(%s)", g.val(c, t, "f32")), "i64"
	case "print_byte":
		c, t := unary()
		return fmt.Sprintf("aion_print_byte(%s)", g.val(c, t, "i64")), "i64"
	case "file_len":
		c, _ := unary()
		return fmt.Sprintf("aion_file_len((%s).data)", c), "i64"
	case "file_read_bytes":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "file_read_bytes expects (path, offset, count)")
			return "NULL", "slice:i64"
		}
		p, _ := argv(0)
		oc, ot := argv(1)
		nc, nt := argv(2)
		return g.hoistTemp(fmt.Sprintf("aion_file_read_bytes((%s).data, %s, %s)", p, g.val(oc, ot, "i64"), g.val(nc, nt, "i64")), "slice:i64"), "slice:i64"
	}
	if isSimdBuiltin(ex.Callee) {
		return g.emitSimdCall(ex, argv)
	}
	if idx := strings.IndexByte(ex.Callee, '.'); idx > 0 {
		recvName := ex.Callee[:idx]
		methName := ex.Callee[idx+1:]
		if ed, ok := g.enums[recvName]; ok {
			for _, v := range ed.Variants {
				if v.Name == methName && v.HasType {
					vc, vt := argv(0)
					pt := g.valTy(v.Type)
					et := "enum:" + ed.Name
					ac := g.coerce(vc, vt, pt)
					makeFn := "make"
					if g.isManagedRC(pt) && g.takeOwnedTemp(ac, pt) {
						makeFn = "make_move"
					}
					callExpr := fmt.Sprintf("aion_enum_%s_%s_%s(%s)", ed.Name, makeFn, v.Name, ac)
					return g.hoistTemp(callExpr, et), et
				}
			}
		}
		// Dynamic dispatch on structural interface variable `s.method(args...)`
		if _, isFn := g.funcs[ex.Callee]; !isFn {
			if recv := g.find(recvName); recv != nil {
				ty := recv.ty
				{
					if strings.HasPrefix(ty, "cap:") {
						defer g.pinArgs(nil, ex.Args)()
						return g.emitCapCall(recvName, ty, methName, ex.Args, ex.Span)
					}
					if strings.HasPrefix(ty, "iface:") {
						iname := strings.TrimPrefix(ty, "iface:")
						if iface, ok2 := g.ifaces[iname]; ok2 {
							for _, im := range iface.Methods {
								if im.Name == methName {
									return g.callIface(recvName, ty, im, ex)
								}
							}
						}
					}
					if strings.HasPrefix(ty, "struct:") || strings.HasPrefix(ty, "structptr:") || strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "enum:") {
						sn := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(ty, "structptr:"), "struct:"), "ref:"), "enum:")
						if mfn := g.findIfaceMethod(sn, methName); mfn != nil {
							cm := g.meaning.Calls[ex]
							if cm == nil || cm.MethodRecv == nil {
								g.fail(ex.Span, "internal: missing lowered method receiver")
								return "0", "i64"
							}
							desugared := *ex
							desugared.Callee = mfn.Name
							// The checks were lowered for this receiver node and this call.
							desugared.Args = append([]CallArg{{Mode: mfn.Params[0].Mode, Expr: cm.MethodRecv, Span: ex.Span}}, ex.Args...)
							g.meaning.Calls[&desugared] = cm
							return g.call(&desugared)
						}
					}
				}
			}
		}
	}
	g.fail(ex.Span, "unknown function %q", ex.Callee)
	return "0", "i64"
}

// callIface calls im on the interface variable recvName. The receiver is kept alive for the
// whole call; arguments follow the same rules as for a direct call.
func (g *cgen) callIface(recvName, ty string, im IfaceMethod, ex *CallExpr) (string, string) {
	retTy := g.valTy(im.RetType)
	c, ok := g.ifaceCallC(recvName, ty, im, ex)
	if retTy == "void" || retTy == "" || !ok {
		retTy = "i64"
	}
	if ok && g.isManagedRC(retTy) {
		return g.hoistTemp(c, retTy), retTy
	}
	return c, retTy
}

func (g *cgen) ifaceCallC(recvName, ty string, im IfaceMethod, ex *CallExpr) (string, bool) {
	fn := &FnDecl{Name: strings.TrimPrefix(ty, "iface:") + "." + im.Name, Params: im.Params, RetType: im.RetType}
	if len(ex.Args) != len(im.Params) {
		g.fail(ex.Span, "%s expects %d arguments, got %d", fn.Name, len(im.Params), len(ex.Args))
		return "0", false
	}
	recv := &IdentExpr{Name: recvName, Span: ex.Span}
	defer g.pinCallArgs(recv, fn, ex.Args)()
	rc, _ := g.expr(recv)
	g.tempSeq++
	ki := fmt.Sprintf("_ki_%d", g.tempSeq)
	retC, void := g.ifaceRetC(strings.TrimPrefix(ty, "iface:"), im), false
	if retTy := g.valTy(im.RetType); len(im.RetTypes) < 2 && (retTy == "void" || retTy == "") {
		void = true
	}
	call := g.emitProtectedCallExpr(fn, fmt.Sprintf("%s.vt->m_%s", ki, im.Name), ki+".self", ex.Args, retC, void)
	g.tempSeq++
	rv := fmt.Sprintf("_rr_%d", g.tempSeq)
	if void {
		retC = cType("i64")
	}
	cm := g.meaning.Calls[ex]
	if cm == nil || cm.NilIfaceCheck == nil {
		g.fail(ex.Span, "internal: missing lowered nil interface check")
		return "0", false
	}
	c := fmt.Sprintf("({ %s %s = %s; if (%s.vt == NULL) %s; %s; %s %s = %s; %s; %s; })",
		cType(ty), ki, rc, ki, formatCheckFailC(cm.NilIfaceCheck.Kind), g.rcInc(ki, ty), retC, rv, call, g.rcDec(ki, ty), rv)
	return c, true
}

// ifaceMethodOf is the interface method that ce calls, and the C-level type of its receiver.
func (g *cgen) ifaceMethodOf(ce *CallExpr) (string, *IfaceMethod) {
	recv, meth, dotted := strings.Cut(ce.Callee, ".")
	if ty, ok := g.lookupOpt(recv); dotted && ok && strings.HasPrefix(ty, "iface:") {
		return ty, g.ifaces[strings.TrimPrefix(ty, "iface:")].method(meth)
	}
	return "", nil
}

// callFnValue calls the local function value ex.Callee, holding a reference to it for the whole call.
func (g *cgen) callFnValue(ex *CallExpr, fty string) (string, string) {
	cm := g.meaning.Calls[ex]
	if cm == nil || cm.NilFuncCheck == nil {
		g.fail(ex.Span, "internal: missing lowered nil func check")
		return "0", "i64"
	}
	ptys, rty := parseFnSig(fty)
	callee := &IdentExpr{Name: ex.Callee, Span: ex.Span}
	defer g.pinArgs(callee, ex.Args)()
	fvar, _ := g.expr(callee)
	var body bytes.Buffer
	body.WriteString("({ ")
	kf := fmt.Sprintf("_kf_%d", g.tempSeq)
	g.tempSeq++
	fmt.Fprintf(&body, "%s %s = %s; if (%s.fn == NULL) %s; %s; ", cType(fty), kf, fvar, kf, formatCheckFailC(cm.NilFuncCheck.Kind), g.rcInc(kf, fty))
	cargs := []string{kf + ".env"}
	var kept []rcTemp
	for ai, a := range ex.Args {
		ac, at := g.expr(a.Expr)
		want := at
		if ai < len(ptys) {
			want = ptys[ai]
		}
		coerced := g.coerce(ac, at, want)
		if g.isManagedRC(want) {
			ka := fmt.Sprintf("_ka_%d", g.tempSeq)
			g.tempSeq++
			fmt.Fprintf(&body, "%s %s = %s; %s; ", cType(want), ka, coerced, g.rcInc(ka, want))
			kept = append(kept, rcTemp{name: ka, ty: want})
			cargs = append(cargs, ka)
		} else {
			cargs = append(cargs, coerced)
		}
	}
	callStr := fmt.Sprintf("%s.fn(%s)", kf, strings.Join(cargs, ", "))
	resVar := ""
	if rty != "void" && rty != "" {
		resVar = fmt.Sprintf("_rr_%d", g.tempSeq)
		g.tempSeq++
		fmt.Fprintf(&body, "%s %s = %s; ", cType(rty), resVar, callStr)
	} else {
		fmt.Fprintf(&body, "%s; ", callStr)
	}
	for i := len(kept) - 1; i >= 0; i-- {
		fmt.Fprintf(&body, "%s; ", g.rcDec(kept[i].name, kept[i].ty))
	}
	fmt.Fprintf(&body, "%s; ", g.rcDec(kf, fty))
	if resVar == "" {
		body.WriteString("0LL; })")
		return body.String(), "i64"
	}
	fmt.Fprintf(&body, "%s; })", resVar)
	exprStr := body.String()
	if g.isManagedRC(rty) {
		return g.hoistTemp(exprStr, rty), rty
	}
	return exprStr, rty
}

func (g *cgen) callUser(fn *FnDecl, ex *CallExpr) (string, string) {
	name := cFuncName(fn.Name)
	retTy := g.valTy(fn.RetType)
	defer g.pinCallArgs(nil, fn, ex.Args)()
	if fn.ExternABI == "" && len(ex.Args) == len(fn.Params) && g.needsProtectedCall(fn, ex.Args) {
		exprStr := g.emitProtectedCallExpr(fn, name, "", ex.Args, cType(retTy), retTy == "void" || retTy == "")
		if retTy == "void" || retTy == "" {
			return exprStr, "i64"
		}
		if g.isManagedRC(retTy) {
			return g.hoistTemp(exprStr, retTy), retTy
		}
		return exprStr, retTy
	}
	var callArgs string
	near := g.collectAround(func() { callArgs = g.args(fn, ex.Args) })
	callStr := fmt.Sprintf("%s(%s)", name, callArgs)
	if fn.ExternABI != "" {
		return g.externCall(fn, ex, callStr, retTy, near)
	}
	if g.isManagedRC(retTy) {
		return g.hoistTemp(callStr, retTy), retTy
	}
	return callStr, retTy
}

func (g *cgen) needsProtectedCall(fn *FnDecl, args []CallArg) bool {
	if fn.ExternABI != "" || len(args) != len(fn.Params) {
		return false
	}
	hasMutOrIndirect := false
	for _, p := range fn.Params {
		pt := g.paramValTy(p)
		if strings.HasPrefix(pt, "ref:") || strings.HasPrefix(pt, "structptr:") ||
			strings.HasPrefix(pt, "fn:") || strings.HasPrefix(pt, "iface:") ||
			strings.HasPrefix(pt, "chan:") || strings.HasPrefix(pt, "mutex:") ||
			isMutHandleParam(p, pt) || p.Mode == ModeMut {
			hasMutOrIndirect = true
			break
		}
	}
	if hasMutOrIndirect {
		return true
	}
	// Read-only callee with no mut/ref/closure/iface parameters: a plain owned local
	// slice/str/map variable in the caller frame cannot be overwritten during the call.
	for i, p := range fn.Params {
		pt := g.paramValTy(p)
		if g.isManagedRC(pt) {
			if !g.isStableLocalRCArg(args[i].Expr, pt) {
				return true
			}
		}
	}
	return false
}

// emitProtectedCallExpr keeps all managed-RC arguments (and Ref[T] bases) alive across
// the call, enforces runtime Ref[T] exclusivity and pairwise mut-pointer non-aliasing,
// and releases retained arguments immediately on return. Uses a self-contained statement
// expression so short-circuit `&&`/`||` and loop conditions are preserved.
// self, when set, is an extra leading C argument (the receiver of an interface method).
func (g *cgen) emitProtectedCallExpr(fn *FnDecl, name, self string, args []CallArg, retCType string, isVoid bool) string {
	type refArgInfo struct {
		tmpVar        string
		isMut         bool
		isReborrow    bool
		downgraded    string
		argIdx        int
		lockGuard     string
		readCheckOnly bool
	}
	isPureReader := !noProofOptFlag && !g.usesConcurrency && self == "" && fn != nil && g.pureRefReaders[fn.Name]
	allArgsPure := isPureReader
	if allArgsPure {
		for _, a := range args {
			if a.Mode == ModeMut || !g.exprHasNoRefMutation(a.Expr) {
				allArgsPure = false
				break
			}
		}
	}
	var body bytes.Buffer
	body.WriteString("({ ")
	var cargs []string
	if self != "" {
		cargs = append(cargs, self)
	}
	var refs []refArgInfo
	var mutPtrs []string
	var kept []rcTemp
	var checks []string // rules of the structs around `mut` places, tested once the call returns
	onRefForArg := func(argIdx int) func(string, string, Expr) string {
		return func(refExpr, refTy string, baseExpr Expr) string {
			kr := fmt.Sprintf("_kr_%d", g.tempSeq)
			g.tempSeq++
			fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(refTy), kr, refExpr)
			fmt.Fprintf(&g.stmtPre, "if (%s == NULL) %s;\n", kr, formatCheckFailC(CheckNilRef))
			isReb := false
			if g.isMutRef(baseExpr) {
				isReb = true
			}
			if isReb {
				fmt.Fprintf(&g.stmtPre, "aion_ref_check_reborrow_mut(%s);\n", kr)
			} else {
				fmt.Fprintf(&g.stmtPre, "aion_ref_check_writable(%s);\n", kr)
			}
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(kr, refTy))
			kept = append(kept, rcTemp{name: kr, ty: refTy})
			refs = append(refs, refArgInfo{tmpVar: kr, isMut: true, isReborrow: isReb, argIdx: argIdx})
			return kr
		}
	}
	for i, a := range args {
		if i < len(fn.Params) && fn.Params[i].Ghost {
			continue
		}
		pt := g.paramValTy(fn.Params[i])
		if isMutHandleParam(fn.Params[i], pt) {
			savedPre := g.stmtPre
			g.stmtPre = bytes.Buffer{}
			tempsLen := len(g.stmtTemps)
			keptLen := len(kept)
			refsLen := len(refs)
			if addr, lt, near, ok := g.mutPlace(a.Expr, onRefForArg(i)); ok && lt == pt {
				if g.stmtPre.Len() > 0 {
					body.WriteString(strings.ReplaceAll(g.stmtPre.String(), "\n", " "))
				}
				g.stmtPre = savedPre
				mp := fmt.Sprintf("_mp_%d", g.tempSeq)
				g.tempSeq++
				fmt.Fprintf(&body, "%s* %s = %s; ", cType(pt), mp, addr)
				checks = append(checks, g.aroundChecks(ruleKey{node: a.Expr}, a.Expr.exprSpan(), near)...)
				mutPtrs = append(mutPtrs, mp)
				cargs = append(cargs, mp)
				continue
			}
			g.stmtPre = savedPre
			g.stmtTemps = g.stmtTemps[:tempsLen]
			kept = kept[:keptLen]
			refs = refs[:refsLen]
			c, t := g.expr(a.Expr)
			val := g.coerce(c, t, pt)
			mt := fmt.Sprintf("_mt_%d", g.tempSeq)
			mp := fmt.Sprintf("_mp_%d", g.tempSeq)
			g.tempSeq++
			fmt.Fprintf(&body, "%s %s = %s; ", cType(pt), mt, val)
			if g.isManagedRC(pt) {
				fmt.Fprintf(&body, "%s; ", g.rcInc(mt, pt))
				kept = append(kept, rcTemp{name: mt, ty: pt})
			}
			fmt.Fprintf(&body, "%s* %s = &%s; ", cType(pt), mp, mt)
			mutPtrs = append(mutPtrs, mp)
			cargs = append(cargs, mp)
			continue
		}
		if strings.HasPrefix(pt, "structptr:") {
			wantStruct := "struct:" + strings.TrimPrefix(pt, "structptr:")
			savedPre := g.stmtPre
			g.stmtPre = bytes.Buffer{}
			tempsLen := len(g.stmtTemps)
			keptLen := len(kept)
			refsLen := len(refs)
			if addr, lt, near, ok := g.mutPlace(a.Expr, onRefForArg(i)); ok && lt == wantStruct {
				if g.stmtPre.Len() > 0 {
					body.WriteString(strings.ReplaceAll(g.stmtPre.String(), "\n", " "))
				}
				g.stmtPre = savedPre
				mp := fmt.Sprintf("_mp_%d", g.tempSeq)
				g.tempSeq++
				fmt.Fprintf(&body, "%s %s = %s; %s ", cType(pt), mp, addr, g.mutUse(a.Expr, mp, wantStruct))
				checks = append(checks, g.aroundChecks(ruleKey{node: a.Expr}, a.Expr.exprSpan(), near)...)
				mutPtrs = append(mutPtrs, mp)
				cargs = append(cargs, mp)
				continue
			}
			g.stmtPre = savedPre
			g.stmtTemps = g.stmtTemps[:tempsLen]
			kept = kept[:keptLen]
			refs = refs[:refsLen]
		}
		c, t := g.expr(a.Expr)
		if strings.HasPrefix(pt, "structptr:") {
			mp := fmt.Sprintf("_mp_%d", g.tempSeq)
			g.tempSeq++
			val := g.argOne(fn.Params[i], c, t, pt)
			fmt.Fprintf(&body, "%s %s = %s; ", cType(pt), mp, val)
			if strings.HasPrefix(t, "ref:") {
				fmt.Fprintf(&body, "if (%s == NULL) %s; %s; ", mp, formatCheckFailC(CheckNilRef), g.rcInc(mp, t))
				kept = append(kept, rcTemp{name: mp, ty: t})
				isReb := false
				if g.isMutRef(a.Expr) {
					isReb = true
				}
				refs = append(refs, refArgInfo{tmpVar: mp, isMut: true, isReborrow: isReb, argIdx: i})
			}
			mutPtrs = append(mutPtrs, mp)
			cargs = append(cargs, mp)
		} else if strings.HasPrefix(pt, "ref:") {
			tv := fmt.Sprintf("_rb%d", g.tempSeq)
			g.tempSeq++
			val := g.coerce(c, t, pt)
			isMut := fn.Params[i].Mode == ModeMut
			isReb := g.isMutRef(a.Expr)
			skipRC := allArgsPure && !isMut && !isReb && g.isStableBorrowedRefExpr(a.Expr)
			if skipRC {
				fmt.Fprintf(&body, "%s %s = %s; ", cType(pt), tv, val)
			} else {
				fmt.Fprintf(&body, "%s %s = %s; %s; ", cType(pt), tv, val, g.rcInc(tv, pt))
				kept = append(kept, rcTemp{name: tv, ty: pt})
			}
			refs = append(refs, refArgInfo{tmpVar: tv, isMut: isMut, isReborrow: isReb, argIdx: i, readCheckOnly: isPureReader && !isMut && !isReb})
			cargs = append(cargs, tv)
		} else if g.isManagedRC(pt) {
			ka := fmt.Sprintf("_ka_%d", g.tempSeq)
			g.tempSeq++
			val := g.argOne(fn.Params[i], c, t, pt)
			fmt.Fprintf(&body, "%s %s = %s; %s; ", cType(pt), ka, val, g.rcInc(ka, pt))
			kept = append(kept, rcTemp{name: ka, ty: pt})
			cargs = append(cargs, ka)
		} else {
			cargs = append(cargs, g.argOne(fn.Params[i], c, t, pt))
		}
	}
	// 1. Pairwise check: any mut Ref[T] arg must not alias any other Ref[T] arg in the same call.
	for i := 0; i < len(refs); i++ {
		if !refs[i].isMut {
			continue
		}
		for j := 0; j < len(refs); j++ {
			if i == j || refs[i].argIdx == refs[j].argIdx {
				continue
			}
			fmt.Fprintf(&body, "if (%s != NULL && (void*)%s == (void*)%s) %s; ",
				refs[i].tmpVar, refs[i].tmpVar, refs[j].tmpVar, formatCheckFailC(CheckAliasedRef, fn.Name))
		}
	}
	// 1b. Pairwise check: distinct mut handle/struct pointers must not alias.
	for i := 0; i < len(mutPtrs); i++ {
		for j := i + 1; j < len(mutPtrs); j++ {
			fmt.Fprintf(&body, "if (%s != NULL && (void*)%s == (void*)%s) %s; ",
				mutPtrs[i], mutPtrs[i], mutPtrs[j], formatCheckFailC(CheckAliasedMut, fn.Name))
		}
	}
	// 2. Acquire borrow_state locks before call (supports reborrow, downgrade reborrow, and multi-hop Ref chains).
	for i := range refs {
		r := &refs[i]
		if r.isMut {
			if !r.isReborrow {
				var prevSameArg []string
				for j := 0; j < i; j++ {
					if refs[j].argIdx == r.argIdx {
						prevSameArg = append(prevSameArg, fmt.Sprintf("((void*)%s != (void*)%s)", r.tmpVar, refs[j].tmpVar))
					}
				}
				if len(prevSameArg) > 0 {
					lg := fmt.Sprintf("_rlg%d", g.tempSeq)
					g.tempSeq++
					r.lockGuard = lg
					fmt.Fprintf(&body, "int %s = (%s); if (%s) aion_ref_borrow_mut(%s); ", lg, strings.Join(prevSameArg, " && "), lg, r.tmpVar)
				} else {
					fmt.Fprintf(&body, "aion_ref_borrow_mut(%s); ", r.tmpVar)
				}
			}
		} else if r.isReborrow {
			dw := fmt.Sprintf("_rdw%d", g.tempSeq)
			g.tempSeq++
			r.downgraded = dw
			fmt.Fprintf(&body, "int %s = aion_ref_downgrade_or_read(%s); ", dw, r.tmpVar)
		} else if r.readCheckOnly {
			fmt.Fprintf(&body, "aion_ref_check_readable(%s); ", r.tmpVar)
		} else {
			fmt.Fprintf(&body, "aion_ref_borrow_read(%s); ", r.tmpVar)
		}
	}
	// 3. Invoke callee and capture result before releasing locks & retained args on return.
	callExpr := fmt.Sprintf("%s(%s)", name, strings.Join(cargs, ", "))
	resVar := ""
	if !isVoid && retCType != "void" && retCType != "" {
		resVar = fmt.Sprintf("_rr%d", g.tempSeq)
		g.tempSeq++
		fmt.Fprintf(&body, "%s %s = %s; ", retCType, resVar, callExpr)
	} else {
		fmt.Fprintf(&body, "%s; ", callExpr)
	}
	for _, line := range checks {
		body.WriteString(line + " ")
	}
	// 4. Release borrow_state locks in reverse order immediately after the call returns.
	for i := len(refs) - 1; i >= 0; i-- {
		r := refs[i]
		if r.isMut {
			if !r.isReborrow {
				if r.lockGuard != "" {
					fmt.Fprintf(&body, "if (%s) aion_ref_release_mut(%s); ", r.lockGuard, r.tmpVar)
				} else {
					fmt.Fprintf(&body, "aion_ref_release_mut(%s); ", r.tmpVar)
				}
			}
		} else if r.isReborrow {
			fmt.Fprintf(&body, "aion_ref_undowngrade_or_release(%s, %s); ", r.tmpVar, r.downgraded)
		} else if !r.readCheckOnly {
			fmt.Fprintf(&body, "aion_ref_release_read(%s); ", r.tmpVar)
		}
	}
	// 5. Release all retained argument keep-alives in reverse order.
	for i := len(kept) - 1; i >= 0; i-- {
		fmt.Fprintf(&body, "%s; ", g.rcDec(kept[i].name, kept[i].ty))
	}
	if resVar == "" {
		body.WriteString("0LL; })")
		return body.String()
	}
	fmt.Fprintf(&body, "%s; })", resVar)
	return body.String()
}

// lvalueAddr returns the C pointer address (`T*`) of an addressable variable,
// field, or slice element for CoW mutation or `mut` parameter forwarding.
func (g *cgen) lvalueAddr(e Expr) (string, string, bool) {
	return g.lvalueAddrMode(e, true)
}

func (g *cgen) sliceElemStorageTy(bt string) string {
	dt := strings.TrimPrefix(bt, "slice:")
	switch dt {
	case "u8", "i8", "i16", "i32", "i64", "u16", "u32", "u64", "f32", "f64", "bool", "str", "u8x16", "u8x32", "f32x4", "i32x4":
		return dt
	}
	return g.sliceElemValTy(bt)
}

func (g *cgen) lvalueAddrMode(e Expr, isMut bool) (string, string, bool) {
	return g.lvalueAddrEx(e, isMut, nil)
}

func (g *cgen) lockWithRef(refExpr, refTy string, baseExpr Expr, isMut bool, lockScope *cscope) string {
	g.tempSeq++
	wr := fmt.Sprintf("_wr_%d", g.tempSeq)
	fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(refTy), wr, refExpr)
	fmt.Fprintf(&g.stmtPre, "if (%s == NULL) %s;\n", wr, formatCheckFailC(CheckNilRef))
	fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(wr, refTy))
	lockScope.ownedRC = append(lockScope.ownedRC, rcTemp{name: wr, ty: refTy})
	isReb := false
	if g.isMutRef(baseExpr) {
		isReb = true
	}
	if isMut {
		if isReb {
			fmt.Fprintf(&g.stmtPre, "aion_ref_check_reborrow_mut(%s);\n", wr)
		} else {
			fmt.Fprintf(&g.stmtPre, "aion_ref_borrow_mut(%s);\n", wr)
			lockScope.cleanupLines = append(lockScope.cleanupLines, fmt.Sprintf("aion_ref_release_mut(%s);", wr))
		}
	} else {
		if isReb {
			g.tempSeq++
			wdw := fmt.Sprintf("_wdw_%d", g.tempSeq)
			fmt.Fprintf(&g.stmtPre, "int %s = aion_ref_downgrade_or_read(%s);\n", wdw, wr)
			lockScope.cleanupLines = append(lockScope.cleanupLines, fmt.Sprintf("aion_ref_undowngrade_or_release(%s, %s);", wr, wdw))
		} else {
			fmt.Fprintf(&g.stmtPre, "aion_ref_borrow_read(%s);\n", wr)
			lockScope.cleanupLines = append(lockScope.cleanupLines, fmt.Sprintf("aion_ref_release_read(%s);", wr))
		}
	}
	return wr
}

func (g *cgen) lvalueAddrEx(e Expr, isMut bool, lockScope *cscope) (string, string, bool) {
	return g.lvalueAddrWithRefHook(e, isMut, lockScope, nil)
}

func (g *cgen) lvalueAddrWithRefHook(e Expr, isMut bool, lockScope *cscope, onRef func(refExpr, refTy string, baseExpr Expr) string) (string, string, bool) {
	switch ex := e.(type) {
	case *IdentExpr:
		if v := g.find(ex.Name); v != nil {
			if v.okVar != "" {
				g.preCheck(fmt.Sprintf("if (AION_UNLIKELY(!%s)) aion_fail(AION_MSG_UNINIT_ENUM);", v.okVar))
			}
			if isStructPtr(v.ty) {
				return v.addr(), "struct:" + strings.TrimPrefix(v.ty, "structptr:"), true
			}
			return v.addr(), v.ty, true
		}
	case *FieldExpr:
		if baseAddr, baseTy, ok := g.lvalueAddrWithRefHook(ex.X, isMut, lockScope, onRef); ok {
			switch {
			case strings.HasPrefix(baseTy, "struct:"):
				sn := strings.TrimPrefix(baseTy, "struct:")
				g.noteAround(ex.X, baseAddr, baseTy)
				return fmt.Sprintf("&((%s)->%s)", baseAddr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			case strings.HasPrefix(baseTy, "ref:"):
				sn := strings.TrimPrefix(baseTy, "ref:")
				if onRef != nil {
					kr := onRef(fmt.Sprintf("*(%s)", baseAddr), baseTy, ex.X)
					g.noteAround(ex.X, kr, "struct:"+sn)
					return fmt.Sprintf("&(%s->%s)", kr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				if lockScope != nil {
					wr := g.lockWithRef(fmt.Sprintf("*(%s)", baseAddr), baseTy, ex.X, isMut, lockScope)
					g.noteAround(ex.X, wr, "struct:"+sn)
					return fmt.Sprintf("&(%s->%s)", wr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				if g.isMutRef(ex.X) {
					g.noteAround(ex.X, fmt.Sprintf("(*(%s))", baseAddr), "struct:"+sn)
					if rm := g.meaning.Refs[ex]; rm != nil && rm.NilCheck.IsProven() {
						if g.elisions != nil {
							g.elisions.Stats.NonNullElided++
						}
						return fmt.Sprintf("&((*(%s))->%s)", baseAddr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
					}
					return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_nonnull(*(%s)))->%s)", sn, baseAddr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				if isMut {
					if g.arounds != nil && g.ruledStruct("struct:"+sn) != nil {
						ptr := g.plainTemp(fmt.Sprintf("(AionStruct_%s*)aion_ref_wr(*(%s))", sn, baseAddr), "structptr:"+sn)
						g.noteAround(ex.X, ptr, "struct:"+sn)
						return fmt.Sprintf("&(%s->%s)", ptr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
					}
					return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_wr(*(%s)))->%s)", sn, baseAddr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_rd(*(%s)))->%s)", sn, baseAddr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			}
		}
		xc, xt := g.expr(ex.X)
		switch {
		case strings.HasPrefix(xt, "structptr:"):
			sn := strings.TrimPrefix(xt, "structptr:")
			return fmt.Sprintf("&(%s->%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
		case strings.HasPrefix(xt, "ref:"):
			sn := strings.TrimPrefix(xt, "ref:")
			if onRef != nil {
				kr := onRef(xc, xt, ex.X)
				g.noteAround(ex.X, kr, "struct:"+sn)
				return fmt.Sprintf("&(%s->%s)", kr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			}
			if lockScope != nil {
				wr := g.lockWithRef(xc, xt, ex.X, isMut, lockScope)
				g.noteAround(ex.X, wr, "struct:"+sn)
				return fmt.Sprintf("&(%s->%s)", wr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			}
			if g.isMutRef(ex.X) {
				if rm := g.meaning.Refs[ex]; rm != nil && rm.NilCheck.IsProven() {
					if g.elisions != nil {
						g.elisions.Stats.NonNullElided++
					}
					return fmt.Sprintf("&((%s)->%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_nonnull(%s))->%s)", sn, xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			}
			if isMut {
				if g.arounds != nil && g.ruledStruct("struct:"+sn) != nil {
					ptr := g.plainTemp(fmt.Sprintf("(AionStruct_%s*)aion_ref_wr(%s)", sn, xc), "structptr:"+sn)
					g.noteAround(ex.X, ptr, "struct:"+sn)
					return fmt.Sprintf("&(%s->%s)", ptr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_wr(%s))->%s)", sn, xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			}
			return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_rd(%s))->%s)", sn, xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
		case strings.HasPrefix(xt, "struct:"):
			sn := strings.TrimPrefix(xt, "struct:")
			return fmt.Sprintf("&(%s.%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
		}
	case *IndexExpr:
		var baseAddr, bt string
		var ok bool
		if ex.BaseExpr != nil {
			baseAddr, bt, ok = g.lvalueAddrWithRefHook(ex.BaseExpr, isMut, lockScope, onRef)
		} else if ex.Base != "" {
			baseAddr, bt, ok = g.lvalueAddrWithRefHook(&IdentExpr{Name: ex.Base, Span: ex.Span}, isMut, lockScope, onRef)
		}
		if ok && strings.HasPrefix(bt, "slice:") {
			ic, it := g.expr(ex.Index)
			idx := g.val(ic, it, "i64")
			g.tempSeq++
			ws := fmt.Sprintf("_ws_%d", g.tempSeq)
			wi := fmt.Sprintf("_wi_%d", g.tempSeq)
			wp := fmt.Sprintf("_wp_%d", g.tempSeq)
			// Evaluate index strictly BEFORE CoW/load on baseAddr so index mutations cannot UAF.
			fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", wi, idx)
			if isMut {
				fmt.Fprintf(&g.stmtPre, "%s %s = %s_cow(%s);\n", cType(bt), ws, cType(bt), baseAddr)
			} else {
				fmt.Fprintf(&g.stmtPre, "%s %s = *(%s);\n", cType(bt), ws, baseAddr)
				if lockScope != nil {
					fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ws, bt))
					lockScope.ownedRC = append(lockScope.ownedRC, rcTemp{name: ws, ty: bt})
				}
			}
			fmt.Fprintf(&g.stmtPre, "if (%s == NULL || %s < 0 || %s >= %s->len) aion_fail_oob(\"slice\", %s, (%s != NULL ? %s->len : 0LL));\n", ws, wi, wi, ws, wi, ws, ws)
			elemTy := g.sliceElemStorageTy(bt)
			fmt.Fprintf(&g.stmtPre, "%s* %s = &%s->data[%s];\n", cType(elemTy), wp, ws, wi)
			return wp, elemTy, true
		}
	}
	return "", "", false
}

func (g *cgen) argOne(p Param, c, t, pt string) string {
	switch {
	case strings.HasPrefix(pt, "structptr:"):
		if strings.HasPrefix(t, "structptr:") || strings.HasPrefix(t, "ref:") {
			return c
		}
		return "&" + c
	case strings.HasPrefix(pt, "struct:"):
		if strings.HasPrefix(t, "ref:") {
			return fmt.Sprintf("(*(%s*)aion_ref_rd(%s))", cType(pt), c)
		}
		if strings.HasPrefix(t, "structptr:") {
			return "(*" + c + ")"
		}
		return c
	default:
		return g.coerce(c, t, pt)
	}
}

func (g *cgen) args(fn *FnDecl, args []CallArg) string {
	if len(args) != len(fn.Params) {
		g.fail(fn.Span, "%s expects %d arguments, got %d", fn.Name, len(fn.Params), len(args))
		return ""
	}
	var out []string
	for i, a := range args {
		if i < len(fn.Params) && fn.Params[i].Ghost {
			continue
		}
		pt := g.paramValTy(fn.Params[i])
		if isMutHandleParam(fn.Params[i], pt) {
			if addr, _, ok := g.lvalueAddr(a.Expr); ok {
				if fn.ExternABI != "" && g.valTyHasEnum(pt) {
					g.tempSeq++
					p := fmt.Sprintf("_ce_%d", g.tempSeq)
					fmt.Fprintf(&g.stmtPre, "%s* %s = %s;\n", cType(pt), p, addr)
					g.lent = append(g.lent, fmt.Sprintf("if (AION_UNLIKELY(!%s(%s))) aion_fail(AION_MSG_INVALID_ENUM_TAG);", enumValidFn(pt), p))
					out = append(out, p)
					continue
				}
				out = append(out, addr)
				continue
			}
		}
		if fn.Params[i].Mode == ModeMut && fn.ExternABI != "" && strings.HasPrefix(pt, "structptr:") && (g.holdsRule("struct:"+pt[len("structptr:"):]) || g.valTyHasEnum("struct:"+pt[len("structptr:"):])) {
			if addr, ty, ok := g.lvalueAddr(a.Expr); ok {
				g.preCheck(g.mutUse(a.Expr, addr, ty))
				out = append(out, g.lentToC(a.Expr, g.plainTemp(addr, pt), ty))
				continue
			}
		}
		c, t := g.expr(a.Expr)
		arg := g.argOne(fn.Params[i], c, t, pt)
		if fn.ExternABI != "" && strings.HasPrefix(pt, "ref:") {
			arg = g.lentToC(a.Expr, arg, "struct:"+pt[len("ref:"):])
		}
		out = append(out, arg)
	}
	return strings.Join(out, ", ")
}
