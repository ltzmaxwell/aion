package cruntime

const Header = `#if defined(__linux__) && !defined(_GNU_SOURCE)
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

#if defined(__SANITIZE_ADDRESS__)
#define AION_HAS_ASAN 1
#elif defined(__has_feature)
#if __has_feature(address_sanitizer)
#define AION_HAS_ASAN 1
#endif
#endif
#ifdef AION_HAS_ASAN
#include <sanitizer/asan_interface.h>
#endif

// Multi-TU runtime global linkage (Track 4A-lite):
// - Default (single-file / release / 4B C-archive): AION_GLOBAL expands to static.
// - runtime_<profile>.o (-DAION_RUNTIME_IMPL): AION_GLOBAL expands to external definition.
// - Other .o TUs (-DAION_RUNTIME_DECL_ONLY): AION_GLOBAL expands to extern declaration.
#if defined(AION_RUNTIME_DECL_ONLY)
#define AION_GLOBAL extern
#define AION_INIT(...)
#elif defined(AION_RUNTIME_IMPL)
#define AION_GLOBAL
#define AION_INIT(...) = __VA_ARGS__
#else
#define AION_GLOBAL static
#define AION_INIT(...) = __VA_ARGS__
#endif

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

AION_GLOBAL _Thread_local AionArenaChunk* aion_cur_arena AION_INIT(NULL);

AION_GLOBAL int64_t aion_live_allocs AION_INIT(0);
AION_GLOBAL int64_t aion_live_bytes AION_INIT(0);
#ifdef AION_RC_STATS
AION_GLOBAL int64_t aion_stat_rc_allocs AION_INIT(0);
AION_GLOBAL int64_t aion_stat_rc_frees AION_INIT(0);
AION_GLOBAL int64_t aion_stat_rc_incs AION_INIT(0);
AION_GLOBAL int64_t aion_stat_rc_decs AION_INIT(0);
#ifdef AION_SINGLE_THREADED
#define AION_STAT_INC(v) ((v)++)
#else
#define AION_STAT_INC(v) __atomic_add_fetch(&(v), 1, __ATOMIC_RELAXED)
#endif
#else
#define AION_STAT_INC(v) ((void)0)
#endif
// Spawned threads that have not released everything they own yet.
AION_GLOBAL int64_t aion_threads_running AION_INIT(0);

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
#ifdef AION_HAS_ASAN
        ASAN_UNPOISON_MEMORY_REGION((void*)(c + 1), c->cap);
#endif
        aion_mem_track_sub((int64_t)(sizeof(AionArenaChunk) + c->cap));
        free(c);
    }
#else
    if (__atomic_sub_fetch(&c->live_refs, 1, __ATOMIC_ACQ_REL) == 0) {
#ifdef AION_HAS_ASAN
        ASAN_UNPOISON_MEMORY_REGION((void*)(c + 1), c->cap);
#endif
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
#ifdef AION_HAS_ASAN
        ASAN_UNPOISON_MEMORY_REGION((void*)h, need);
#endif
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
        if (h->arena != NULL) {
            AionArenaChunk* ac = h->arena;
#ifdef AION_HAS_ASAN
            size_t need = (sizeof(AionRcHeader) + (size_t)h->size + 15U) & ~(size_t)15U;
            size_t payload = need > sizeof(AionRcHeader) ? need - sizeof(AionRcHeader) : 0U;
            if (payload > 0U) ASAN_POISON_MEMORY_REGION((void*)(h + 1), payload);
#endif
            aion_arena_chunk_release(ac);
        } else free(h);
    }
#else
    if (__atomic_sub_fetch(&h->rc, 1, __ATOMIC_ACQ_REL) == 0) {
        __atomic_sub_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
        AION_STAT_INC(aion_stat_rc_frees);
        aion_mem_track_sub(h->size + (int64_t)sizeof(AionRcHeader));
        if (h->arena != NULL) {
            AionArenaChunk* ac = h->arena;
#ifdef AION_HAS_ASAN
            size_t need = (sizeof(AionRcHeader) + (size_t)h->size + 15U) & ~(size_t)15U;
            size_t payload = need > sizeof(AionRcHeader) ? need - sizeof(AionRcHeader) : 0U;
            if (payload > 0U) ASAN_POISON_MEMORY_REGION((void*)(h + 1), payload);
#endif
            aion_arena_chunk_release(ac);
        } else free(h);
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

AION_GLOBAL _Thread_local int aion_drop_active AION_INIT(0);
AION_GLOBAL _Thread_local AionDropItem aion_drop_fast[256];
AION_GLOBAL _Thread_local AionDropItem* aion_drop_q AION_INIT(NULL);
AION_GLOBAL _Thread_local size_t aion_drop_len AION_INIT(0);
AION_GLOBAL _Thread_local size_t aion_drop_cap AION_INIT(0);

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
AION_GLOBAL _Thread_local AionStackGuard aion_stack_guard AION_INIT({ 0, UINTPTR_MAX });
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

AION_GLOBAL _Thread_local AionTraceFrame aion_trace_stack[256];
AION_GLOBAL _Thread_local int64_t aion_trace_depth AION_INIT(0);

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

AION_GLOBAL void (*aion_cover_flush_hook)(void) AION_INIT(NULL);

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
    if (aion_cover_flush_hook) aion_cover_flush_hook();
    exit(1);
}

static AION_NORETURN_COLD void aion_fail_oob(const char* kind, int64_t idx, int64_t len) {
    char buf[128];
    snprintf(buf, sizeof(buf), "%s index out of bounds: index %lld, len %lld", kind, (long long)idx, (long long)len);
    aion_fail(buf);
}

static inline int64_t aion_arr_chk(int64_t idx, int64_t n) {
    if (AION_UNLIKELY(idx < 0 || idx >= n)) aion_fail_oob("array", idx, n);
    return idx;
}

// CLI args, string compare, byte file IO, and clean stdout printing.
AION_GLOBAL int aion_argc AION_INIT(0);
AION_GLOBAL char** aion_argv AION_INIT(NULL);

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
