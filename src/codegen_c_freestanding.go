package main

import (
	"bytes"
	"fmt"
	"strings"
)

// aionCFreestandingHeader is a self-contained, zero-POSIX, zero-libc ISO C11 runtime
// prelude for pure zero-capability Aion computation cores (e.g. WebAssembly wasm32
// targets such as wazero, or bare-metal/embedded C libraries).
//
// It depends ONLY on ISO C11 freestanding headers (<stdint.h>, <stddef.h>, <stdbool.h>,
// <limits.h>). Define AION_FS_USE_LIBC_ALLOC before including to delegate heap blocks
// to host malloc/realloc/free instead of the built-in static linear-memory allocator,
// or define AION_FS_HEAP_BYTES to resize the static heap (default: 4 MiB).
const aionCFreestandingHeader = `// Aion Freestanding Pure-Compute C11 Runtime (zero POSIX, zero libc, zero WASI)
#include <stdint.h>
#include <stddef.h>
#include <stdbool.h>
#include <limits.h>

#ifndef AION_SINGLE_THREADED
#define AION_SINGLE_THREADED 1
#endif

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

#ifndef AION_FS_TRAP
#define AION_FS_TRAP(msg) do { (void)(msg); __builtin_trap(); } while (0)
#endif

static AION_NORETURN_COLD void aion_fail(const char* msg) {
    AION_FS_TRAP(msg);
    for (;;) {}
}

static AION_NORETURN_COLD void aion_fail_oob(const char* kind, int64_t idx, int64_t len) {
    (void)kind; (void)idx; (void)len;
    aion_fail("index out of bounds");
}

// Freestanding byte helpers (no <string.h> dependency).
static inline void* aion_fs_memcpy(void* dst, const void* src, size_t n) {
    uint8_t* d = (uint8_t*)dst;
    const uint8_t* s = (const uint8_t*)src;
    for (size_t i = 0; i < n; i++) d[i] = s[i];
    return dst;
}

static inline void* aion_fs_memset(void* dst, int v, size_t n) {
    uint8_t* d = (uint8_t*)dst;
    uint8_t b = (uint8_t)v;
    for (size_t i = 0; i < n; i++) d[i] = b;
    return dst;
}

static inline int aion_fs_memcmp(const void* a, const void* b, size_t n) {
    const uint8_t* x = (const uint8_t*)a;
    const uint8_t* y = (const uint8_t*)b;
    for (size_t i = 0; i < n; i++) {
        if (x[i] != y[i]) return x[i] < y[i] ? -1 : 1;
    }
    return 0;
}

static inline void* aion_fs_memmove(void* dst, const void* src, size_t n) {
    uint8_t* d = (uint8_t*)dst;
    const uint8_t* s = (const uint8_t*)src;
    if (d < s) {
        for (size_t i = 0; i < n; i++) d[i] = s[i];
    } else if (d > s) {
        for (size_t i = n; i > 0; i--) d[i - 1] = s[i - 1];
    }
    return dst;
}

static inline size_t aion_fs_strlen(const char* s) {
    size_t n = 0;
    if (!s) return 0;
    while (s[n] != '\0') n++;
    return n;
}

// Under freestanding / wasm32 targets, compilers may synthesize calls to
// memcpy/memset/memmove/memcmp for aggregate copies (e.g. [N]T by value).
// Provide self-contained weak definitions unless AION_FS_NO_MEM_BUILTINS is set.
#if (defined(__wasm__) || (defined(__STDC_HOSTED__) && __STDC_HOSTED__ == 0)) && !defined(AION_FS_NO_MEM_BUILTINS)
#if defined(__clang__)
#define AION_FS_NO_BUILTIN __attribute__((no_builtin, weak))
#elif defined(__GNUC__)
#define AION_FS_NO_BUILTIN __attribute__((optimize("no-tree-loop-distribute-patterns"), weak))
#else
#define AION_FS_NO_BUILTIN
#endif
AION_FS_NO_BUILTIN void* memcpy(void* dst, const void* src, size_t n) {
    uint8_t* d = (uint8_t*)dst;
    const uint8_t* s = (const uint8_t*)src;
    for (size_t i = 0; i < n; i++) d[i] = s[i];
    return dst;
}
AION_FS_NO_BUILTIN void* memmove(void* dst, const void* src, size_t n) {
    uint8_t* d = (uint8_t*)dst;
    const uint8_t* s = (const uint8_t*)src;
    if (d < s) {
        for (size_t i = 0; i < n; i++) d[i] = s[i];
    } else if (d > s) {
        for (size_t i = n; i > 0; i--) d[i - 1] = s[i - 1];
    }
    return dst;
}
AION_FS_NO_BUILTIN void* memset(void* dst, int v, size_t n) {
    uint8_t* d = (uint8_t*)dst;
    uint8_t b = (uint8_t)v;
    for (size_t i = 0; i < n; i++) d[i] = b;
    return dst;
}
AION_FS_NO_BUILTIN int memcmp(const void* a, const void* b, size_t n) {
    const uint8_t* x = (const uint8_t*)a;
    const uint8_t* y = (const uint8_t*)b;
    for (size_t i = 0; i < n; i++) {
        if (x[i] != y[i]) return x[i] < y[i] ? -1 : 1;
    }
    return 0;
}
#endif

// Minimal coalescing free-list heap allocator over static 16-byte-aligned linear memory.
// Define AION_FS_CUSTOM_ALLOC (and provide aion_xmalloc/aion_xrealloc/aion_xfree) before
// including this file to delegate allocation to a host allocator.
#ifndef AION_FS_CUSTOM_ALLOC
typedef struct AionFsBlock {
    size_t size;
    int free;
    struct AionFsBlock* next;
} AionFsBlock;

static AionFsBlock* aion_fs_head = NULL;

#ifdef __wasm__
static int aion_fs_heap_grow(size_t min_bytes) {
    size_t need = min_bytes + sizeof(AionFsBlock);
    size_t pages = (need + 65535U) / 65536U;
    if (pages < 4U) pages = 4U;
    int32_t prev = __builtin_wasm_memory_grow(0, (int32_t)pages);
    if (prev < 0) return 0;
    AionFsBlock* blk = (AionFsBlock*)(uintptr_t)((size_t)prev * 65536U);
    blk->size = pages * 65536U - sizeof(AionFsBlock);
    blk->free = 1;
    blk->next = NULL;
    if (aion_fs_head == NULL) {
        aion_fs_head = blk;
    } else {
        AionFsBlock* tail = aion_fs_head;
        while (tail->next != NULL) tail = tail->next;
        tail->next = blk;
    }
    return 1;
}
static inline void aion_fs_heap_init(void) {
    if (aion_fs_head == NULL) {
        if (!aion_fs_heap_grow(256U * 1024U)) aion_fail("out of memory");
    }
}
#else
#ifndef AION_FS_HEAP_BYTES
#define AION_FS_HEAP_BYTES (4U * 1024U * 1024U)
#endif
static _Alignas(16) uint8_t aion_fs_heap_buf[AION_FS_HEAP_BYTES];

static int aion_fs_heap_grow(size_t min_bytes) {
    (void)min_bytes;
    return 0;
}
static inline void aion_fs_heap_init(void) {
    if (aion_fs_head == NULL) {
        aion_fs_head = (AionFsBlock*)aion_fs_heap_buf;
        aion_fs_head->size = AION_FS_HEAP_BYTES - sizeof(AionFsBlock);
        aion_fs_head->free = 1;
        aion_fs_head->next = NULL;
    }
}
#endif

static inline void aion_fs_heap_reset(void) {
    aion_fs_head = NULL;
    aion_fs_heap_init();
}

static void* aion_xmalloc(size_t n) {
    aion_fs_heap_init();
    size_t req = (n == 0 ? 16U : ((n + 15U) & ~(size_t)15U));
    for (int attempt = 0; attempt < 2; attempt++) {
        AionFsBlock* cur = aion_fs_head;
        while (cur != NULL) {
            if (cur->free && cur->size >= req) {
                if (cur->size >= req + sizeof(AionFsBlock) + 16U) {
                    AionFsBlock* split = (AionFsBlock*)((uint8_t*)(cur + 1) + req);
                    split->size = cur->size - req - sizeof(AionFsBlock);
                    split->free = 1;
                    split->next = cur->next;
                    cur->size = req;
                    cur->next = split;
                }
                cur->free = 0;
                return (void*)(cur + 1);
            }
            cur = cur->next;
        }
        if (!aion_fs_heap_grow(req)) break;
    }
    aion_fail("out of memory");
}

static void aion_xfree(void* p) {
    if (p == NULL) return;
    AionFsBlock* blk = ((AionFsBlock*)p) - 1;
    blk->free = 1;
    // Coalesce adjacent contiguous free blocks.
    AionFsBlock* cur = aion_fs_head;
    while (cur != NULL && cur->next != NULL) {
        if (cur->free && cur->next->free &&
            ((uint8_t*)(cur + 1) + cur->size == (uint8_t*)cur->next)) {
            cur->size += sizeof(AionFsBlock) + cur->next->size;
            cur->next = cur->next->next;
        } else {
            cur = cur->next;
        }
    }
}

static void* aion_xrealloc(void* p, size_t n) {
    if (p == NULL) return aion_xmalloc(n);
    AionFsBlock* blk = ((AionFsBlock*)p) - 1;
    if (blk->size >= n) return p;
    void* np = aion_xmalloc(n);
    aion_fs_memcpy(np, p, blk->size < n ? blk->size : n);
    aion_xfree(p);
    return np;
}
#endif

// Perceus single-threaded RC runtime (freestanding).
typedef struct {
    int64_t rc;
    int64_t size;
    int64_t borrow_state;
    void* arena;
} AionRcHeader;

static int64_t aion_live_allocs = 0;
static int64_t aion_live_bytes = 0;
static int64_t aion_call_depth = 0;

static inline void aion_mem_track_add(int64_t bytes) {
    if (AION_UNLIKELY(bytes < 0)) aion_fail("negative allocation size");
    aion_live_bytes += bytes;
}

static inline void aion_mem_track_sub(int64_t bytes) {
    if (bytes > 0) aion_live_bytes -= bytes;
}

static inline size_t aion_checked_mul_size(int64_t count, size_t elem, const char* msg) {
    if (count < 0 || (uint64_t)count > (uint64_t)SIZE_MAX / elem) aion_fail(msg);
    return (size_t)count * elem;
}

static inline void* aion_rc_alloc(int64_t bytes) {
    if (AION_UNLIKELY(bytes < 0 || (uint64_t)bytes > (uint64_t)INT64_MAX - (uint64_t)sizeof(AionRcHeader))) {
        aion_fail("allocation size overflow");
    }
    aion_mem_track_add(bytes + (int64_t)sizeof(AionRcHeader));
    AionRcHeader* h = (AionRcHeader*)aion_xmalloc(sizeof(AionRcHeader) + (size_t)bytes);
    h->rc = 1;
    h->size = bytes;
    h->borrow_state = 0;
    h->arena = NULL;
    aion_live_allocs++;
    return (void*)(h + 1);
}

static inline int aion_rc_is_unique(void* ptr) {
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
    return h->rc == 1;
}

static inline void aion_rc_inc(void* ptr) {
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
    h->rc++;
}

static inline int aion_rc_dec_check(void* ptr) {
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
    if (--h->rc == 0) {
        aion_live_allocs--;
        return 1;
    }
    return 0;
}

static inline void aion_rc_free_header(void* ptr) {
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
    aion_mem_track_sub(h->size + (int64_t)sizeof(AionRcHeader));
    aion_xfree(h);
}

static inline void aion_ref_free_header(void* ptr) {
    aion_rc_free_header(ptr);
}

static inline void aion_rc_dec(void* ptr) {
    if (aion_rc_dec_check(ptr)) aion_rc_free_header(ptr);
}

static inline void aion_ref_borrow_mut(void* ptr) {
    if (ptr == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
    if (h->borrow_state != 0) aion_fail(AION_MSG_BORROW_DOUBLE);
    h->borrow_state = -1;
}
static inline void aion_ref_release_mut(void* ptr) {
    if (ptr == NULL) return;
    (((AionRcHeader*)ptr) - 1)->borrow_state = 0;
}
static inline void aion_ref_borrow_read(void* ptr) {
    if (ptr == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
    if (h->borrow_state < 0) aion_fail(AION_MSG_BORROW_READ);
    h->borrow_state++;
}
static inline void aion_ref_release_read(void* ptr) {
    if (ptr == NULL) return;
    (((AionRcHeader*)ptr) - 1)->borrow_state--;
}
static inline void* aion_ref_rd(void* ptr) {
    if (ptr == NULL) aion_fail(AION_MSG_NIL_REF);
    if ((((AionRcHeader*)ptr) - 1)->borrow_state < 0) aion_fail(AION_MSG_BORROW_READ);
    return ptr;
}
static inline void* aion_ref_wr(void* ptr) {
    if (ptr == NULL) aion_fail(AION_MSG_NIL_REF);
    if ((((AionRcHeader*)ptr) - 1)->borrow_state != 0) aion_fail(AION_MSG_BORROW_MUTATE);
    return ptr;
}
static inline void* aion_ref_nonnull(void* ptr) {
    if (ptr == NULL) aion_fail(AION_MSG_NIL_REF);
    return ptr;
}

// Iterative drop worklist (zero stack overflow on deep recursive structures).
typedef struct { void* ptr; void (*fn)(void*); } AionDropItem;
static int aion_drop_active = 0;
static AionDropItem aion_drop_fast[256];
static AionDropItem* aion_drop_q = NULL;
static size_t aion_drop_len = 0;
static size_t aion_drop_cap = 0;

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
        aion_xfree(aion_drop_q);
        aion_drop_q = NULL;
        aion_drop_cap = 0;
    }
    aion_drop_active = 0;
}

#ifndef AION_MAX_CALL_DEPTH
#define AION_MAX_CALL_DEPTH 2048
#endif
static inline int aion_call_guard_enter(void) {
    if (++aion_call_depth > AION_MAX_CALL_DEPTH) aion_fail(AION_MSG_RECURSION_LIMIT);
    return 0;
}
static inline void aion_call_guard_exit(int* _unused) {
    (void)_unused;
    aion_call_depth--;
}

// No-op trace hooks in freestanding mode (keeps zero-cost call sites identical).
static inline void aion_trace_push(const char* fn, const char* file, int64_t line) { (void)fn; (void)file; (void)line; }
static inline void aion_trace_set_line(int64_t line) { (void)line; }
static inline void aion_trace_pop(void) {}

// Checked trapping integer arithmetic.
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
static inline int64_t aion_wrap_add_i64(int64_t a, int64_t b) { return (int64_t)((uint64_t)a + (uint64_t)b); }
static inline int64_t aion_wrap_sub_i64(int64_t a, int64_t b) { return (int64_t)((uint64_t)a - (uint64_t)b); }
static inline int64_t aion_wrap_mul_i64(int64_t a, int64_t b) { return (int64_t)((uint64_t)a * (uint64_t)b); }

// Freestanding AionStr.
typedef struct {
    const char* data;
    int64_t len;
    int32_t owned;
} AionStr;

static inline AionStr aion_str_lit(const char* s) { return (AionStr){ s, (int64_t)aion_fs_strlen(s), 0 }; }
static inline AionStr aion_str_litn(const char* s, int64_t n) { return (AionStr){ s, n, 0 }; }
static inline AionStr aion_str_alloc(int64_t n) {
    if (n < 0) n = 0;
    char* p = (char*)aion_rc_alloc(n + 1);
    p[n] = '\0';
    return (AionStr){ p, n, 1 };
}
static inline void aion_str_inc(AionStr s) { if (s.owned && s.data != NULL) aion_rc_inc((void*)s.data); }
static inline void aion_str_dec(AionStr s) { if (s.owned && s.data != NULL) aion_rc_dec((void*)s.data); }
static inline int64_t aion_str_eq_s(AionStr a, AionStr b) {
    if (a.len != b.len) return 0;
    if (a.len == 0 || a.data == b.data) return 1;
    return aion_fs_memcmp(a.data, b.data, (size_t)a.len) == 0 ? 1 : 0;
}
static inline int aion_str_cmp(AionStr a, AionStr b) {
    int64_t m = a.len < b.len ? a.len : b.len;
    if (m > 0) {
        int c = aion_fs_memcmp(a.data, b.data, (size_t)m);
        if (c != 0) return c;
    }
    return a.len < b.len ? -1 : (a.len > b.len ? 1 : 0);
}
static AionStr aion_str_concat(AionStr a, AionStr b) {
    if (a.len == 0) { aion_str_inc(b); return b; }
    if (b.len == 0) { aion_str_inc(a); return a; }
    AionStr r = aion_str_alloc(a.len + b.len);
    char* p = (char*)r.data;
    aion_fs_memcpy(p, a.data, (size_t)a.len);
    aion_fs_memcpy(p + a.len, b.data, (size_t)b.len);
    p[a.len + b.len] = '\0';
    return r;
}

// Freestanding Perceus RC dynamic slices (no munmap/POSIX).
#define AION_DROP_NOW(p, fn) fn((void*)(p))
#define AION_DROP_LATER(p, fn) aion_drop_run((void*)(p), fn)

#define AION_DEFINE_SLICE(NAME, T, ZERO_EXPR, INC_ELEM, DEC_ELEM) \
    AION_DEFINE_SLICE_X(NAME, T, ZERO_EXPR, INC_ELEM, DEC_ELEM, AION_DROP_NOW)
#define AION_DEFINE_SLICE_DEEP(NAME, T, ZERO_EXPR, INC_ELEM, DEC_ELEM) \
    AION_DEFINE_SLICE_X(NAME, T, ZERO_EXPR, INC_ELEM, DEC_ELEM, AION_DROP_LATER)

#define AION_DEFINE_SLICE_X(NAME, T, ZERO_EXPR, INC_ELEM, DEC_ELEM, DROP) \
typedef struct NAME##Body { int64_t len; int64_t cap; T* data; } NAME##Body; \
typedef struct NAME##Body* NAME; \
static NAME NAME##_new(int64_t n) { \
    if (n < 0) aion_fail(AION_MSG_MAKE_SLICE_LEN); \
    int64_t cap = n > 0 ? n : 4; \
    size_t bytes = aion_checked_mul_size(cap, sizeof(T), "slice allocation size overflow"); \
    aion_mem_track_add((int64_t)bytes); \
    T* data = (T*)aion_xmalloc(bytes); \
    NAME s = (NAME)aion_rc_alloc((int64_t)sizeof(NAME##Body)); \
    s->len = n; s->cap = cap; s->data = data; \
    for (int64_t i = 0; i < n; i++) s->data[i] = (ZERO_EXPR); \
    return s; \
} \
static inline void NAME##_inc(NAME s) { if (s != NULL) aion_rc_inc(s); } \
static inline void NAME##_destroy(void* _raw) { \
    NAME s = (NAME)_raw; \
    for (int64_t i = 0; i < s->len; i++) { T _e = s->data[i]; (void)_e; DEC_ELEM; } \
    aion_mem_track_sub((int64_t)((size_t)s->cap * sizeof(T))); \
    aion_xfree(s->data); \
    aion_rc_free_header(s); \
} \
static inline void NAME##_dec(NAME s) { \
    if (s != NULL && aion_rc_dec_check(s)) DROP(s, NAME##_destroy); \
} \
static AION_NOINLINE_COLD NAME NAME##_cow_slow(NAME s) { \
    NAME r = NAME##_new(s->len); \
    for (int64_t i = 0; i < s->len; i++) { \
        T _e = s->data[i]; (void)_e; INC_ELEM; \
        r->data[i] = _e; \
    } \
    NAME##_dec(s); \
    return r; \
} \
static inline NAME NAME##_cow(NAME* sp) { \
    NAME s = *sp; \
    if (AION_UNLIKELY(s == NULL)) { NAME r = NAME##_new(0); *sp = r; return r; } \
    if (AION_LIKELY(s->cap >= 0 && aion_rc_is_unique(s))) return s; \
    NAME r = NAME##_cow_slow(s); \
    *sp = r; \
    return r; \
} \
static AION_NOINLINE_COLD void NAME##_grow(NAME s) { \
    int64_t old_cap = s->cap; \
    if (old_cap > INT64_MAX / 2) aion_fail("slice growth overflow"); \
    int64_t new_cap = old_cap > 0 ? old_cap * 2 : 4; \
    size_t new_bytes = aion_checked_mul_size(new_cap, sizeof(T), "slice growth overflow"); \
    size_t old_bytes = (size_t)old_cap * sizeof(T); \
    aion_mem_track_add((int64_t)(new_bytes - old_bytes)); \
    s->data = (T*)aion_xrealloc(s->data, new_bytes); \
    s->cap = new_cap; \
} \
static inline int64_t NAME##_push(NAME s, T val) { \
    if (AION_UNLIKELY(s == NULL)) aion_fail(AION_MSG_PUSH_NIL_SLICE); \
    if (AION_UNLIKELY(s->len >= s->cap)) NAME##_grow(s); \
    { T _e = val; (void)_e; INC_ELEM; } \
    s->data[s->len++] = val; \
    return s->len; \
} \
static NAME NAME##_append(NAME s, T val) { \
    int64_t _len = s != NULL ? s->len : 0; \
    NAME r = NAME##_new(_len); \
    for (int64_t i = 0; i < _len; i++) { T _e = s->data[i]; (void)_e; INC_ELEM; r->data[i] = _e; } \
    NAME##_push(r, val); \
    return r; \
} \
static NAME NAME##_subslice(NAME s, int64_t lo, int64_t hi) { \
    int64_t _len = s != NULL ? s->len : 0; \
    if (lo < 0) lo = 0; \
    if (hi > _len) hi = _len; \
    if (lo > hi) lo = hi; \
    int64_t n = hi - lo; \
    NAME r = NAME##_new(n); \
    for (int64_t i = 0; i < n; i++) { T _e = s->data[lo + i]; (void)_e; INC_ELEM; r->data[i] = _e; } \
    return r; \
} \
static inline T NAME##_get(NAME s, int64_t i) { \
    int64_t _len = s != NULL ? s->len : 0; \
    if (AION_UNLIKELY(i < 0 || i >= _len)) aion_fail_oob("slice", i, _len); \
    return s->data[i]; \
} \
static inline T NAME##_get_unchecked(NAME s, int64_t i) { return s->data[i]; } \
static inline void NAME##_set(NAME s, int64_t i, T val) { \
    int64_t _len = s != NULL ? s->len : 0; \
    if (AION_UNLIKELY(i < 0 || i >= _len)) aion_fail_oob("slice", i, _len); \
    { T _e = val; (void)_e; INC_ELEM; } \
    { T _e = s->data[i]; (void)_e; DEC_ELEM; } \
    s->data[i] = val; \
} \
static inline void NAME##_set_unchecked(NAME s, int64_t i, T val) { \
    { T _e = val; (void)_e; INC_ELEM; } \
    { T _e = s->data[i]; (void)_e; DEC_ELEM; } \
    s->data[i] = val; \
}

AION_DEFINE_SLICE(AionSliceU8,  uint8_t, 0,                 (void)0,         (void)0)
AION_DEFINE_SLICE(AionSliceI64, int64_t, 0,                 (void)0,         (void)0)
AION_DEFINE_SLICE(AionSliceF32, float,   0.0f,              (void)0,         (void)0)
AION_DEFINE_SLICE(AionSliceStr, AionStr, aion_str_lit(""),  aion_str_inc(_e), aion_str_dec(_e))

static AionSliceU8 aion_str_to_bytes(AionStr s) {
    AionSliceU8 b = AionSliceU8_new(s.len);
    if (s.len > 0) aion_fs_memcpy(b->data, s.data, (size_t)s.len);
    return b;
}

static AionStr aion_bytes_to_str(AionSliceU8 b) {
    if (b == NULL || b->len <= 0) return aion_str_lit("");
    AionStr s = aion_str_alloc(b->len);
    if (b->len > 0) aion_fs_memcpy((char*)s.data, b->data, (size_t)b->len);
    ((char*)s.data)[b->len] = '\0';
    return s;
}

#define AION_INT_CMP(a, b) (((a) > (b)) - ((a) < (b)))
`

var freestandingForbiddenBodyTokens = []string{
	"aion_print_",
	"aion_file_",
	"aion_cap_",
	"aion_env_",
	"aion_thread_",
	"aion_chan_",
	"aion_mutex_",
	"aion_waitgroup_",
	"aion_net_",
	"aion_poller_",
	"aion_timer_",
	"aion_unix_",
	"aion_exec_",
	"aion_args_",
	"AION_DEFINE_MAP",
	"AionMap",
	"fprintf(",
	"printf(",
}

// stripCMain removes the generated `int main(int argc, char** argv) { ... }` entry wrapper
// so the emitted C file can be included cleanly inside a host C/Go/WASM FFI unit.
func stripCMain(body string) string {
	idx := strings.Index(body, "\nint main(int argc, char** argv)")
	if idx < 0 {
		idx = strings.Index(body, "int main(int argc, char** argv)")
	}
	if idx < 0 {
		return body
	}
	return strings.TrimRight(body[:idx], "\n") + "\n"
}

// genCFreestanding emits a zero-POSIX, zero-libc ISO C11 translation unit for a pure
// zero-capability Aion program (suitable for wasm32 / wazero or bare-metal embedding).
func genCFreestanding(f *File, noMain bool) (string, error) {
	if d := refuseNopanic(f); d != nil {
		return "", fmt.Errorf("freestanding emit refused: %s", d.Message)
	}
	// Fail-closed purity validation: refuse capabilities, ambient effects, and externs.
	caps := collectAuditCapabilities(f)
	if len(caps.Declared) > 0 || len(caps.Reachable) > 0 {
		return "", fmt.Errorf("freestanding emit requires zero capabilities (found declared=%v reachable=%v)", caps.Declared, caps.Reachable)
	}
	if len(caps.AmbientEffects) > 0 {
		return "", fmt.Errorf("freestanding emit forbids ambient impure builtins (%v)", caps.AmbientEffects)
	}
	for _, fn := range f.Funcs {
		if fn.ExternABI != "" {
			return "", fmt.Errorf("freestanding emit forbids extern %q declaration %q", fn.ExternABI, fn.Name)
		}
		if fn.ExportABI != "" && !fn.Imported {
			return "", fmt.Errorf("freestanding emit does not support export %q function %q (use `aionc build --buildmode=c-archive|c-shared`)", fn.ExportABI, fn.Name)
		}
	}

	_, body, err := genCSplit(f)
	if err != nil {
		return "", err
	}
	// Always strip the stdio-based `int main(...)` wrapper in freestanding mode (it calls fprintf).
	strippedBody := stripCMain(body)
	for _, tok := range freestandingForbiddenBodyTokens {
		if strings.Contains(strippedBody, tok) {
			return "", fmt.Errorf("freestanding emit: generated body uses non-freestanding runtime symbol %q", tok)
		}
	}

	hasStructInvs := false
	for _, sd := range f.Structs {
		if len(sd.Invariants) > 0 {
			hasStructInvs = true
			break
		}
	}

	var out bytes.Buffer
	emitCheckKindMacrosC(&out, hasStructInvs, false)
	out.WriteString(aionCFreestandingHeader)
	if hasStructInvs {
		out.WriteString(wideRuntimeC)
	}
	out.WriteString(strippedBody)
	if !noMain {
		if _, hasMain := funcMapHasMain(f); hasMain {
			out.WriteString("\nint aion_freestanding_main(void) {\n    return (int)aion_main();\n}\n")
		}
	}
	return out.String(), nil
}
