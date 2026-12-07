package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const aionCRuntimeHeader = `#include <stdint.h>
#include <stdlib.h>
#include <stdio.h>
#include <string.h>
#include <math.h>

// Zero-GC Perceus-style static RC + lexical Arena runtime
typedef struct {
    int64_t rc;
    int64_t size;
    int64_t borrow_state; // 0 = unlocked, -1 = mut exclusive, >0 = active read borrows
} AionRcHeader;

static int64_t aion_live_allocs = 0;

static void aion_fail(const char* msg);

static inline void* aion_rc_alloc(int64_t bytes) {
    AionRcHeader* h = (AionRcHeader*)malloc(sizeof(AionRcHeader) + (size_t)bytes);
    h->rc = 1;
    h->size = bytes;
    h->borrow_state = 0;
#ifdef AION_SINGLE_THREADED
    aion_live_allocs++;
#else
    __atomic_add_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
#endif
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
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    h->rc++;
#else
    __atomic_add_fetch(&h->rc, 1, __ATOMIC_RELAXED);
#endif
}

static inline void aion_rc_dec(void* ptr) {
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (--h->rc == 0) {
        aion_live_allocs--;
        free(h);
    }
#else
    if (__atomic_sub_fetch(&h->rc, 1, __ATOMIC_ACQ_REL) == 0) {
        __atomic_sub_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
        free(h);
    }
#endif
}

// Runtime Law of Exclusivity for heap-shared Ref[T] objects:
// prevents simultaneous mutable+mutable or mutable+read aliasing across variables and closures.
static inline void aion_ref_borrow_mut(void* ptr) {
    if (ptr == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (h->borrow_state != 0) aion_fail("exclusivity violation: Ref[T] is already borrowed");
    h->borrow_state = -1;
#else
    int64_t expected = 0;
    if (!__atomic_compare_exchange_n(&h->borrow_state, &expected, -1, 0, __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE)) {
        aion_fail("exclusivity violation: Ref[T] is already borrowed");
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
    if (h->borrow_state < 0) aion_fail("exclusivity violation: cannot read Ref[T] while mutably borrowed");
    h->borrow_state++;
#else
    int64_t cur = __atomic_load_n(&h->borrow_state, __ATOMIC_ACQUIRE);
    for (;;) {
        if (cur < 0) aion_fail("exclusivity violation: cannot read Ref[T] while mutably borrowed");
        if (__atomic_compare_exchange_n(&h->borrow_state, &cur, cur + 1, 1, __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE)) break;
    }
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
    if (ptr == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (h->borrow_state != 0) aion_fail("exclusivity violation: cannot mutate borrowed Ref[T]");
#else
    if (__atomic_load_n(&h->borrow_state, __ATOMIC_ACQUIRE) != 0) aion_fail("exclusivity violation: cannot mutate borrowed Ref[T]");
#endif
}

static inline void* aion_ref_rd(void* ptr) {
    if (ptr != NULL) {
        AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
        if (h->borrow_state < 0) aion_fail("exclusivity violation: cannot read Ref[T] while mutably borrowed");
#else
        if (__atomic_load_n(&h->borrow_state, __ATOMIC_ACQUIRE) < 0) aion_fail("exclusivity violation: cannot read Ref[T] while mutably borrowed");
#endif
    }
    return ptr;
}

// Checked trapping integer arithmetic (prevents C signed overflow UB, silent wraparound
// violating Z-integer proofs, and silent ARM64 hardware sdiv-by-zero == 0).
#define AION_DEFINE_CHECKED_SINT(SUF, CT, MINV) \
static inline CT aion_add_##SUF(CT a, CT b) { CT r; if (__builtin_add_overflow(a, b, &r)) aion_fail("integer overflow"); return r; } \
static inline CT aion_sub_##SUF(CT a, CT b) { CT r; if (__builtin_sub_overflow(a, b, &r)) aion_fail("integer overflow"); return r; } \
static inline CT aion_mul_##SUF(CT a, CT b) { CT r; if (__builtin_mul_overflow(a, b, &r)) aion_fail("integer overflow"); return r; } \
static inline CT aion_neg_##SUF(CT a) { if (a == (MINV)) aion_fail("integer overflow"); return (CT)(-a); } \
static inline CT aion_div_##SUF(CT a, CT b) { if (b == 0) aion_fail("division by zero"); if (a == (MINV) && b == -1) aion_fail("integer overflow"); return (CT)(a / b); } \
static inline CT aion_mod_##SUF(CT a, CT b) { if (b == 0) aion_fail("division by zero"); if (a == (MINV) && b == -1) return 0; return (CT)(a % b); }

#define AION_DEFINE_CHECKED_UINT(SUF, CT) \
static inline CT aion_add_##SUF(CT a, CT b) { CT r; if (__builtin_add_overflow(a, b, &r)) aion_fail("integer overflow"); return r; } \
static inline CT aion_sub_##SUF(CT a, CT b) { CT r; if (__builtin_sub_overflow(a, b, &r)) aion_fail("integer overflow"); return r; } \
static inline CT aion_mul_##SUF(CT a, CT b) { CT r; if (__builtin_mul_overflow(a, b, &r)) aion_fail("integer overflow"); return r; } \
static inline CT aion_div_##SUF(CT a, CT b) { if (b == 0) aion_fail("division by zero"); return (CT)(a / b); } \
static inline CT aion_mod_##SUF(CT a, CT b) { if (b == 0) aion_fail("division by zero"); return (CT)(a % b); }

AION_DEFINE_CHECKED_SINT(i8,  int8_t,  INT8_MIN)
AION_DEFINE_CHECKED_SINT(i16, int16_t, INT16_MIN)
AION_DEFINE_CHECKED_SINT(i32, int32_t, INT32_MIN)
AION_DEFINE_CHECKED_SINT(i64, int64_t, INT64_MIN)
AION_DEFINE_CHECKED_UINT(u8,  uint8_t)
AION_DEFINE_CHECKED_UINT(u16, uint16_t)
AION_DEFINE_CHECKED_UINT(u32, uint32_t)
AION_DEFINE_CHECKED_UINT(u64, uint64_t)

static inline int64_t aion_wrap_add_i64(int64_t a, int64_t b) { return (int64_t)((uint64_t)a + (uint64_t)b); }
static inline int64_t aion_wrap_sub_i64(int64_t a, int64_t b) { return (int64_t)((uint64_t)a - (uint64_t)b); }
static inline int64_t aion_wrap_mul_i64(int64_t a, int64_t b) { return (int64_t)((uint64_t)a * (uint64_t)b); }

typedef struct {
    void* buf;
} AionArena;

static inline AionArena aion_arena_enter(void) {
    AionArena a;
    a.buf = aion_rc_alloc(4096);
    return a;
}

static inline void aion_arena_exit(AionArena* a) {
    if (a->buf != NULL) {
        aion_rc_dec(a->buf);
        a->buf = NULL;
    }
}

static void aion_fail(const char* msg) {
    fprintf(stderr, "%s\n", msg);
    exit(1);
}

// Rank-N tensor: RC-owned buffer, flat length, row-major shape (rank <= 4).
#define AION_TENSOR(NAME, T) typedef struct { T* data; int64_t len; int64_t rank; int64_t shape[4]; } NAME;
AION_TENSOR(AionTensorF32, float)
AION_TENSOR(AionTensorBF16, uint16_t)

static int64_t aion_shape_init(int64_t* len, int64_t* rank, int64_t* shape, int64_t r, const int64_t* dims) {
    if (r < 1 || r > 4) aion_fail("tensor rank must be 1..4");
    *rank = r;
    *len = 1;
    for (int64_t i = 0; i < r; i++) { shape[i] = dims[i]; *len *= dims[i]; }
    return *len;
}

static AionTensorF32 aion_tensor_zeros_f32_s(int64_t r, const int64_t* dims) {
    AionTensorF32 t = {0};
    int64_t n = aion_shape_init(&t.len, &t.rank, t.shape, r, dims);
    t.data = (float*)aion_rc_alloc(n * (int64_t)sizeof(float));
    memset(t.data, 0, (size_t)n * sizeof(float));
    return t;
}

static AionTensorF32 aion_tensor_zeros_f32(int64_t n) { return aion_tensor_zeros_f32_s(1, &n); }

// bf16 = top 16 bits of f32, rounded to nearest even; reads widen back exactly.
static inline uint16_t aion_f32_to_bf16(float f) {
    uint32_t u;
    memcpy(&u, &f, 4);
    return (uint16_t)((u + 0x7FFFu + ((u >> 16) & 1u)) >> 16);
}

static inline float aion_bf16_to_f32(uint16_t b) {
    uint32_t u = (uint32_t)b << 16;
    float f;
    memcpy(&f, &u, 4);
    return f;
}

static AionTensorBF16 aion_tensor_to_bf16(AionTensorF32 t) {
    AionTensorBF16 r = {0};
    int64_t n = aion_shape_init(&r.len, &r.rank, r.shape, t.rank, t.shape);
    r.data = (uint16_t*)aion_rc_alloc(n * 2);
    for (int64_t i = 0; i < n; i++) r.data[i] = aion_f32_to_bf16(t.data[i]);
    return r;
}

static AionTensorF32 aion_tensor_to_f32(AionTensorBF16 t) {
    AionTensorF32 r = aion_tensor_zeros_f32_s(t.rank, t.shape);
    for (int64_t i = 0; i < r.len; i++) r.data[i] = aion_bf16_to_f32(t.data[i]);
    return r;
}

// Integer token tensor: element reads widen to i64 (usable as indices).
AION_TENSOR(AionTensorI32, int32_t)

static AionTensorI32 aion_tensor_zeros_i32_s(int64_t r, const int64_t* dims) {
    AionTensorI32 t = {0};
    int64_t n = aion_shape_init(&t.len, &t.rank, t.shape, r, dims);
    t.data = (int32_t*)aion_rc_alloc(n * 4);
    memset(t.data, 0, (size_t)n * 4);
    return t;
}

static int64_t aion_print_tensor_i32(AionTensorI32 t) {
    for (int64_t i = 0; i < t.len; i++) printf(i ? " %d" : "%d", (int)t.data[i]);
    printf("\n");
    return 0;
}

// Token shards: raw little-endian u16 ids; load reads only [off, off+count).
static int64_t aion_shard_len_u16(const char* path) {
    FILE* f = fopen(path, "rb");
    if (!f || fseek(f, 0, SEEK_END) != 0) aion_fail("shard_len_u16: open failed");
    int64_t n = (int64_t)ftell(f);
    fclose(f);
    return n / 2;
}

static AionTensorI32 aion_shard_load_u16(const char* path, int64_t off, int64_t count) {
    FILE* f = fopen(path, "rb");
    if (!f || fseek(f, (long)(off * 2), SEEK_SET) != 0) aion_fail("shard_load_u16: open/seek failed");
    AionTensorI32 t = aion_tensor_zeros_i32_s(1, &count);
    uint8_t* raw = (uint8_t*)malloc((size_t)count * 2 + 1);
    if (fread(raw, 2, (size_t)count, f) != (size_t)count) aion_fail("shard_load_u16: short read");
    for (int64_t i = 0; i < count; i++) t.data[i] = (int32_t)(raw[2 * i] | (raw[2 * i + 1] << 8));
    free(raw);
    fclose(f);
    return t;
}

// safetensors: u64 LE header length, JSON header, raw LE data located by data_offsets.
static const char* aion_json_key(const char* s, const char* end, const char* key) {
    size_t kl = strlen(key);
    for (const char* p = s; p + kl + 2 <= end; p++) {
        if (*p != '"' || memcmp(p + 1, key, kl) != 0 || p[kl + 1] != '"') continue;
        const char* q = p + kl + 2;
        while (q < end && (*q == ' ' || *q == '\n' || *q == '\t' || *q == '\r')) q++;
        if (q < end && *q == ':') return q + 1;
    }
    return NULL;
}

static int64_t aion_json_ints(const char* p, const char* end, int64_t* out, int64_t max) {
    if (!p) aion_fail("safetensors: missing field");
    while (p < end && *p != '[') p++;
    int64_t n = 0;
    for (p++; p < end && *p != ']'; ) {
        char* q;
        long long v = strtoll(p, &q, 10);
        if (q == p) { p++; continue; }
        if (n == max) aion_fail("safetensors: too many dims");
        out[n++] = (int64_t)v;
        p = q;
    }
    return n;
}

static AionTensorF32 aion_safetensors_load_f32(const char* path, const char* name) {
    FILE* f = fopen(path, "rb");
    uint8_t lb[8];
    if (!f || fread(lb, 1, 8, f) != 8) aion_fail("safetensors_load_f32: open failed");
    uint64_t hn = 0;
    for (int i = 0; i < 8; i++) hn |= (uint64_t)lb[i] << (8 * i);
    char* h = (char*)malloc((size_t)hn + 1);
    if (fread(h, 1, (size_t)hn, f) != (size_t)hn) aion_fail("safetensors_load_f32: short header");
    h[hn] = 0;
    const char* e = aion_json_key(h, h + hn, name);
    if (!e) aion_fail("safetensors_load_f32: tensor not found");
    const char* oe = strchr(e, '}');
    if (!oe) aion_fail("safetensors_load_f32: bad header");
    const char* dt = aion_json_key(e, oe, "dtype");
    if (!dt) aion_fail("safetensors_load_f32: missing dtype");
    while (*dt != '"') dt++;
    int bf16 = strncmp(dt, "\"BF16\"", 6) == 0;
    if (!bf16 && strncmp(dt, "\"F32\"", 5) != 0) aion_fail("safetensors_load_f32: dtype must be F32 or BF16");
    int64_t shape[4], offs[2];
    int64_t rank = aion_json_ints(aion_json_key(e, oe, "shape"), oe, shape, 4);
    if (aion_json_ints(aion_json_key(e, oe, "data_offsets"), oe, offs, 2) != 2) aion_fail("safetensors_load_f32: bad data_offsets");
    AionTensorF32 t = aion_tensor_zeros_f32_s(rank, shape);
    int64_t esz = bf16 ? 2 : 4;
    if (offs[1] - offs[0] != t.len * esz) aion_fail("safetensors_load_f32: offsets do not match shape");
    uint8_t* raw = (uint8_t*)malloc((size_t)(t.len * esz) + 1);
    if (fseek(f, (long)(8 + hn + (uint64_t)offs[0]), SEEK_SET) != 0 || fread(raw, 1, (size_t)(t.len * esz), f) != (size_t)(t.len * esz))
        aion_fail("safetensors_load_f32: short data");
    for (int64_t i = 0; i < t.len; i++) {
        if (bf16) {
            t.data[i] = aion_bf16_to_f32((uint16_t)(raw[2 * i] | (raw[2 * i + 1] << 8)));
        } else {
            uint32_t u = (uint32_t)raw[4 * i] | (uint32_t)raw[4 * i + 1] << 8 | (uint32_t)raw[4 * i + 2] << 16 | (uint32_t)raw[4 * i + 3] << 24;
            memcpy(&t.data[i], &u, 4);
        }
    }
    free(raw);
    free(h);
    fclose(f);
    return t;
}

typedef struct { const char* name; int bf16; const void* data; int64_t len, rank; const int64_t* shape; } AionStEntry;

// Writes entries in argument order; header padded with spaces to a multiple of 8 (host is little-endian).
static int64_t aion_safetensors_save(const char* path, int64_t n, const AionStEntry* e) {
    size_t cap = 64;
    for (int64_t i = 0; i < n; i++) cap += strlen(e[i].name) + 160;
    char* h = (char*)malloc(cap);
    int hl = sprintf(h, "{");
    int64_t off = 0;
    for (int64_t i = 0; i < n; i++) {
        int64_t nb = e[i].len * (e[i].bf16 ? 2 : 4);
        hl += sprintf(h + hl, "%s\"%s\":{\"dtype\":\"%s\",\"shape\":[", i ? "," : "", e[i].name, e[i].bf16 ? "BF16" : "F32");
        for (int64_t k = 0; k < e[i].rank; k++) hl += sprintf(h + hl, k ? ",%lld" : "%lld", (long long)e[i].shape[k]);
        hl += sprintf(h + hl, "],\"data_offsets\":[%lld,%lld]}", (long long)off, (long long)(off + nb));
        off += nb;
    }
    hl += sprintf(h + hl, "}");
    while (hl % 8) h[hl++] = ' ';
    uint8_t lb[8];
    for (int i = 0; i < 8; i++) lb[i] = (uint8_t)((uint64_t)hl >> (8 * i));
    FILE* f = fopen(path, "wb");
    if (!f || fwrite(lb, 1, 8, f) != 8 || fwrite(h, 1, (size_t)hl, f) != (size_t)hl) aion_fail("safetensors_save: write failed");
    for (int64_t i = 0; i < n; i++) {
        size_t esz = e[i].bf16 ? 2 : 4;
        if (fwrite(e[i].data, esz, (size_t)e[i].len, f) != (size_t)e[i].len) aion_fail("safetensors_save: write failed");
    }
    fclose(f);
    free(h);
    return 0;
}

// Raw bf16 bits, 2 bytes/elem in host (little-endian) order, no header.
static int64_t aion_tensor_save_bf16(const char* path, AionTensorBF16 t) {
    FILE* f = fopen(path, "wb");
    if (!f || fwrite(t.data, 2, (size_t)t.len, f) != (size_t)t.len) aion_fail("tensor_save_bf16: write failed");
    fclose(f);
    return 0;
}

static AionTensorF32 aion_tensor_from_f32(int64_t n, const float* src) {
    AionTensorF32 t = aion_tensor_zeros_f32(n);
    memcpy(t.data, src, (size_t)n * sizeof(float));
    return t;
}

// Row-major C[m,n] = op(A)[m,k] * op(B)[k,n] (ta/tb transpose); Metal GPU / Accelerate BLAS / scalar fallback.
static void aion_sgemm(int ta, int tb, int64_t m, int64_t n, int64_t k, const float* a, const float* b, float* c) {
#ifdef AION_METAL
    if (aion_metal_sgemm(ta, tb, m, n, k, a, b, c)) return;
#endif
#ifdef AION_BLAS
    cblas_sgemm(CblasRowMajor, ta ? CblasTrans : CblasNoTrans, tb ? CblasTrans : CblasNoTrans, (int)m, (int)n, (int)k,
                1.0f, a, (int)(ta ? m : k), b, (int)(tb ? k : n), 0.0f, c, (int)n);
#else
    memset(c, 0, (size_t)(m * n) * sizeof(float));
    for (int64_t i = 0; i < m; i++)
        for (int64_t p = 0; p < k; p++) {
            float aip = ta ? a[p * m + i] : a[i * k + p];
            for (int64_t j = 0; j < n; j++) c[i * n + j] += aip * (tb ? b[j * k + p] : b[p * n + j]);
        }
#endif
}

static AionTensorF32 aion_matmul_f32(AionTensorF32 a, AionTensorF32 b, int64_t m, int64_t k, int64_t n) {
    if (a.len != m * k || b.len != k * n) aion_fail("matmul_f32: shape mismatch");
    AionTensorF32 c = aion_tensor_zeros_f32(m * n);
    aion_sgemm(0, 0, m, n, k, a.data, b.data, c.data);
    return c;
}

// Checkpoint: raw little-endian f32 bytes, no header; load demands exactly n floats.
static int64_t aion_tensor_save_f32(const char* path, AionTensorF32 t) {
    FILE* f = fopen(path, "wb");
    if (!f || fwrite(t.data, sizeof(float), (size_t)t.len, f) != (size_t)t.len) aion_fail("tensor_save_f32: write failed");
    fclose(f);
    return 0;
}

static AionTensorF32 aion_tensor_load_f32(const char* path, int64_t n) {
    FILE* f = fopen(path, "rb");
    if (!f) aion_fail("tensor_load_f32: open failed");
    AionTensorF32 t = aion_tensor_zeros_f32(n);
    if (fread(t.data, sizeof(float), (size_t)n, f) != (size_t)n) aion_fail("tensor_load_f32: short read");
    fclose(f);
    return t;
}

static int64_t aion_print_tensor_f32(AionTensorF32 t) {
    for (int64_t i = 0; i < t.len; i++) {
        printf(i ? " %.17g" : "%.17g", (double)t.data[i]);  // exact for every f32
    }
    printf("\n");
    return 0;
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

static AionTensorI32 aion_file_read_bytes(const char* path, int64_t off, int64_t count) {
    FILE* f = fopen(path, "rb");
    if (!f || fseek(f, (long)off, SEEK_SET) != 0) aion_fail("file_read_bytes: open/seek failed");
    AionTensorI32 t = aion_tensor_zeros_i32_s(1, &count);
    uint8_t* raw = (uint8_t*)malloc((size_t)count + 1);
    if (fread(raw, 1, (size_t)count, f) != (size_t)count) aion_fail("file_read_bytes: short read");
    for (int64_t i = 0; i < count; i++) t.data[i] = (int32_t)raw[i];
    free(raw);
    fclose(f);
    return t;
}

// Reverse-mode AD tape (Wengert list): each f32 value of a @pure fn is a node.
enum { AION_T_CONST, AION_T_ADD, AION_T_SUB, AION_T_MUL, AION_T_DIV, AION_T_NEG, AION_T_SQRT, AION_T_RSQRT, AION_T_EXP, AION_T_LOG, AION_T_COS, AION_T_SIN, AION_T_POW, AION_T_MM };

typedef struct {
    int32_t op;
    int64_t a, b;
    float val, adj;
} AionNode;

// One matmul on the tape: operand node ids and values; outputs are nodes [base, base+m*n).
typedef struct {
    int64_t *a, *b;
    float *av, *bv;
    int64_t m, k, n, base;
} AionMM;

typedef struct {
    AionNode* n;
    int64_t len, cap;
    AionMM* mm;
    int64_t mm_len, mm_cap;
} AionTape;

static void aion_tape_init(AionTape* t) {
    t->cap = 256;
    t->len = 0;
    t->n = (AionNode*)malloc((size_t)t->cap * sizeof(AionNode));
    t->mm = NULL;
    t->mm_len = t->mm_cap = 0;
}

static void aion_tape_free(AionTape* t) {
    for (int64_t i = 0; i < t->mm_len; i++) { free(t->mm[i].a); free(t->mm[i].b); free(t->mm[i].av); free(t->mm[i].bv); }
    free(t->mm);
    free(t->n);
    t->n = NULL;
}

static int64_t aion_t_push(AionTape* t, int32_t op, int64_t a, int64_t b, float val) {
    if (t->len == t->cap) {
        t->cap *= 2;
        t->n = (AionNode*)realloc(t->n, (size_t)t->cap * sizeof(AionNode));
    }
    AionNode* nd = &t->n[t->len];
    nd->op = op; nd->a = a; nd->b = b; nd->val = val; nd->adj = 0.0f;
    return t->len++;
}

static inline float aion_t_val(AionTape* t, int64_t i) { return t->n[i].val; }
static inline int64_t aion_t_const(AionTape* t, float v) { return aion_t_push(t, AION_T_CONST, -1, -1, v); }
static inline int64_t aion_t_add(AionTape* t, int64_t a, int64_t b) { return aion_t_push(t, AION_T_ADD, a, b, t->n[a].val + t->n[b].val); }
static inline int64_t aion_t_sub(AionTape* t, int64_t a, int64_t b) { return aion_t_push(t, AION_T_SUB, a, b, t->n[a].val - t->n[b].val); }
static inline int64_t aion_t_mul(AionTape* t, int64_t a, int64_t b) { return aion_t_push(t, AION_T_MUL, a, b, t->n[a].val * t->n[b].val); }
static inline int64_t aion_t_div(AionTape* t, int64_t a, int64_t b) { return aion_t_push(t, AION_T_DIV, a, b, t->n[a].val / t->n[b].val); }
static inline int64_t aion_t_neg(AionTape* t, int64_t a) { return aion_t_push(t, AION_T_NEG, a, -1, -t->n[a].val); }
static inline int64_t aion_t_sqrt(AionTape* t, int64_t a) { return aion_t_push(t, AION_T_SQRT, a, -1, sqrtf(t->n[a].val)); }
static inline int64_t aion_t_rsqrt(AionTape* t, int64_t a) { return aion_t_push(t, AION_T_RSQRT, a, -1, 1.0f / sqrtf(t->n[a].val)); }

static inline int64_t aion_t_exp(AionTape* t, int64_t a) { return aion_t_push(t, AION_T_EXP, a, -1, expf(t->n[a].val)); }
static inline int64_t aion_t_log(AionTape* t, int64_t a) { return aion_t_push(t, AION_T_LOG, a, -1, logf(t->n[a].val)); }
static inline int64_t aion_t_cos(AionTape* t, int64_t a) { return aion_t_push(t, AION_T_COS, a, -1, cosf(t->n[a].val)); }
static inline int64_t aion_t_sin(AionTape* t, int64_t a) { return aion_t_push(t, AION_T_SIN, a, -1, sinf(t->n[a].val)); }
static inline int64_t aion_t_pow(AionTape* t, int64_t a, int64_t b) { return aion_t_push(t, AION_T_POW, a, b, powf(t->n[a].val, t->n[b].val)); }

// f32 tensor of a @pure fn replayed on the tape: one node index per element.
AION_TENSOR(AionTensorN, int64_t)

static AionTensorN aion_tensor_zeros_node_s(AionTape* t, int64_t r, const int64_t* dims) {
    AionTensorN x = {0};
    int64_t n = aion_shape_init(&x.len, &x.rank, x.shape, r, dims);
    x.data = (int64_t*)aion_rc_alloc(n * (int64_t)sizeof(int64_t));
    int64_t z = aion_t_const(t, 0.0f);
    for (int64_t i = 0; i < n; i++) x.data[i] = z;
    return x;
}

// Lift a plain tensor onto the tape: each element becomes a fresh leaf node.
static AionTensorN aion_tensor_node_of(AionTape* t, AionTensorF32 src) {
    AionTensorN x = {0};
    int64_t n = aion_shape_init(&x.len, &x.rank, x.shape, src.rank, src.shape);
    x.data = (int64_t*)aion_rc_alloc(n * (int64_t)sizeof(int64_t));
    for (int64_t i = 0; i < n; i++) x.data[i] = aion_t_const(t, src.data[i]);
    return x;
}

// Tape matmul: values via one GEMM, one AION_T_MM node per output element.
static AionTensorN aion_t_matmul(AionTape* t, AionTensorN a, AionTensorN b, int64_t m, int64_t k, int64_t n) {
    if (a.len != m * k || b.len != k * n) aion_fail("matmul_f32: shape mismatch");
    if (t->mm_len == t->mm_cap) {
        t->mm_cap = t->mm_cap ? 2 * t->mm_cap : 16;
        t->mm = (AionMM*)realloc(t->mm, (size_t)t->mm_cap * sizeof(AionMM));
    }
    AionMM* r = &t->mm[t->mm_len];
    r->m = m; r->k = k; r->n = n;
    r->a = (int64_t*)malloc((size_t)a.len * 8); r->b = (int64_t*)malloc((size_t)b.len * 8);
    r->av = (float*)malloc((size_t)a.len * 4); r->bv = (float*)malloc((size_t)b.len * 4);
    memcpy(r->a, a.data, (size_t)a.len * 8); memcpy(r->b, b.data, (size_t)b.len * 8);
    for (int64_t i = 0; i < a.len; i++) r->av[i] = t->n[a.data[i]].val;
    for (int64_t i = 0; i < b.len; i++) r->bv[i] = t->n[b.data[i]].val;
    float* c = (float*)malloc((size_t)(m * n) * 4);
    aion_sgemm(0, 0, m, n, k, r->av, r->bv, c);
    while (t->len + m * n > t->cap) t->cap *= 2;
    t->n = (AionNode*)realloc(t->n, (size_t)t->cap * sizeof(AionNode));
    r->base = t->len;
    int64_t mn = m * n;
    AionTensorN out = {0};
    aion_shape_init(&out.len, &out.rank, out.shape, 1, &mn);
    out.data = (int64_t*)aion_rc_alloc(m * n * 8);
    for (int64_t i = 0; i < m * n; i++) {
        AionNode* nd = &t->n[t->len];
        nd->op = AION_T_MM; nd->a = t->mm_len; nd->b = -1; nd->val = c[i]; nd->adj = 0.0f;
        out.data[i] = t->len++;
    }
    t->mm_len++;
    free(c);
    return out;
}

// dA = dC @ B^T, dB = A^T @ dC, scattered into the operand nodes.
static void aion_t_matmul_back(AionTape* t, AionMM* r) {
    int64_t m = r->m, k = r->k, n = r->n;
    float* dc = (float*)malloc((size_t)(m * n) * 4);
    float* da = (float*)malloc((size_t)(m * k) * 4);
    float* db = (float*)malloc((size_t)(k * n) * 4);
    for (int64_t i = 0; i < m * n; i++) dc[i] = t->n[r->base + i].adj;
    aion_sgemm(0, 1, m, k, n, dc, r->bv, da);
    aion_sgemm(1, 0, k, n, m, r->av, dc, db);
    for (int64_t i = 0; i < m * k; i++) t->n[r->a[i]].adj += da[i];
    for (int64_t i = 0; i < k * n; i++) t->n[r->b[i]].adj += db[i];
    free(dc); free(da); free(db);
}

// Seed d(out)=1 and sweep the tape backwards.
static void aion_tape_backward(AionTape* t, int64_t out) {
    t->n[out].adj = 1.0f;
    for (int64_t i = out; i >= 0; i--) {
        AionNode* nd = &t->n[i];
        if (nd->op == AION_T_MM) {  // all outputs' adjoints are final once the sweep reaches the first one
            if (i == t->mm[nd->a].base) aion_t_matmul_back(t, &t->mm[nd->a]);
            continue;
        }
        float g = nd->adj;
        if (g == 0.0f) continue;
        switch (nd->op) {
        case AION_T_ADD: t->n[nd->a].adj += g; t->n[nd->b].adj += g; break;
        case AION_T_SUB: t->n[nd->a].adj += g; t->n[nd->b].adj -= g; break;
        case AION_T_MUL: t->n[nd->a].adj += g * t->n[nd->b].val; t->n[nd->b].adj += g * t->n[nd->a].val; break;
        case AION_T_DIV: t->n[nd->a].adj += g / t->n[nd->b].val; t->n[nd->b].adj -= g * nd->val / t->n[nd->b].val; break;
        case AION_T_NEG: t->n[nd->a].adj -= g; break;
        case AION_T_SQRT: t->n[nd->a].adj += g * 0.5f / nd->val; break;
        case AION_T_RSQRT: t->n[nd->a].adj += g * -0.5f * nd->val * nd->val * nd->val; break;
        case AION_T_EXP: t->n[nd->a].adj += g * nd->val; break;
        case AION_T_LOG: t->n[nd->a].adj += g / t->n[nd->a].val; break;
        case AION_T_COS: t->n[nd->a].adj += g * (-sinf(t->n[nd->a].val)); break;
        case AION_T_SIN: t->n[nd->a].adj += g * cosf(t->n[nd->a].val); break;
        case AION_T_POW: {
            float av = t->n[nd->a].val, bv = t->n[nd->b].val;
            t->n[nd->a].adj += g * bv * powf(av, bv - 1.0f);
            if (av > 0.0f) t->n[nd->b].adj += g * nd->val * logf(av);
            break;
        }
        default: break;
        }
    }
}

static AionTensorF32 aion_tape_grad(AionTape* t, int64_t out, AionTensorN wrt) {
    aion_tape_backward(t, out);
    AionTensorF32 out_t = aion_tensor_zeros_f32_s(wrt.rank, wrt.shape);
    for (int64_t i = 0; i < out_t.len; i++) out_t.data[i] = t->n[wrt.data[i]].adj;
    return out_t;
}

static void aion_tape_copy_grad(AionTape* t, AionTensorN wrt, AionTensorF32 dst) {
    if (dst.len != wrt.len) aion_fail("value_and_grads: gradient output shape mismatch");
    for (int64_t i = 0; i < wrt.len; i++) dst.data[i] = t->n[wrt.data[i]].adj;
}

`

type vjpKey struct {
	fn   string
	nWrt int
}

func mangleIdent(name string) string { return strings.ReplaceAll(name, ".", "__") }

func vjpFuncName(k vjpKey) string { return fmt.Sprintf("aion_vjp_%s_%d", mangleIdent(k.fn), k.nWrt) }

type rcTemp struct {
	name string
	ty   string
}

type cscope struct {
	vars    map[string]string // name -> Aion value type ("i64", "f32", "tensor:f32", ...)
	owned   []string          // tensors this scope must release at exit
	ownedRC []rcTemp          // managed RC locals (str, slice:*, enum:*) released at exit
}

// cgen lowers checked Aion to C11. In tape mode (grad_x bodies) every f32
// value is an int64 node index on the AD tape instead of a float.
type cgen struct {
	structs    map[string]*StructDecl
	enums      map[string]*EnumDecl
	ifaces     map[string]*InterfaceDecl
	funcs      map[string]*FnDecl
	buf       *bytes.Buffer
	fn        *FnDecl
	scopes    []*cscope
	tape      bool // emitting an aion_tp_ (tape) variant: f32 values are node ids
	tapeFn    map[string]bool
	usePre    bool
	err       error
	kernels   map[string]int // --target=metal: @kernel fn -> pipeline slot
	stmtPre    bytes.Buffer
	stmtTemps  []rcTemp
	tempSeq    int
	loopScopes []int
	defers     []Stmt
	deferSeq   int
	inDefer    bool
	closID          map[*FnLitExpr]int
	byRefVars       map[string]bool
	curMutRefParams map[string]bool
	mutHandleParams map[string]bool
	projPtrVars     map[string]bool
}

func buildNative(f *File, outBin string, cSources []string, blas bool, target string) error {
	metal := target == "metal"
	src, err := genC(f, metal)
	if err == nil && metal {
		var msl string
		if msl, err = emitMetal(f); err == nil {
			msl += aionMetalGemmMSL
			src = aionMetalDecls + src + "const char* aion_msl_src = " + strconv.Quote(msl) + ";\n"
		}
	}
	if blas {
		src = "#define AION_BLAS 1\n#include <Accelerate/Accelerate.h>\n" + src
	}
	if err != nil {
		return err
	}
	tmpC := filepath.Join(os.TempDir(), fmt.Sprintf("aion_%d.c", os.Getpid()))
	if err := os.WriteFile(tmpC, []byte(src), 0644); err != nil {
		return err
	}
	defer os.Remove(tmpC)

	args := []string{"-O2", "-std=c11", tmpC}
	if metal {
		tmpM := filepath.Join(os.TempDir(), fmt.Sprintf("aion_%d_metal.m", os.Getpid()))
		if err := os.WriteFile(tmpM, []byte(aionMetalRuntime), 0644); err != nil {
			return err
		}
		defer os.Remove(tmpM)
		args = append(args, "-fobjc-arc", tmpM, "-framework", "Metal", "-framework", "Foundation")
	}
	args = append(args, cSources...)
	if blas {
		args = append(args, "-framework", "Accelerate")
	}
	args = append(args, "-o", outBin)

	out, err := exec.Command("/usr/bin/clang", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("clang failed: %v\n%s", err, string(out))
	}
	return nil
}

var forceAtomicRC bool

func usesConcurrency(f *File, reach map[string]bool) bool {
	found := false
	for _, fn := range f.Funcs {
		if !reach[fn.Name] {
			continue
		}
		for _, p := range fn.Params {
			if p.Type.Name == "Spawn" {
				return true
			}
		}
		walkCalls(fn.Body, func(c *CallExpr) {
			switch c.Callee {
			case "thread_spawn", "chan_new", "mutex_new", "waitgroup_new":
				found = true
			}
			if strings.HasSuffix(c.Callee, ".spawn") {
				found = true
			}
		})
		if found {
			return true
		}
	}
	return false
}

func genC(f *File, metal bool) (string, error) {
	g := &cgen{
		structs: make(map[string]*StructDecl),
		enums:   make(map[string]*EnumDecl),
		ifaces:  make(map[string]*InterfaceDecl),
		funcs:   make(map[string]*FnDecl),
	}
	for _, sd := range f.Structs {
		g.structs[sd.Name] = sd
	}
	for _, ed := range f.Enums {
		g.enums[ed.Name] = ed
	}
	for _, id := range f.Interfaces {
		g.ifaces[id.Name] = id
	}
	for _, fn := range f.Funcs {
		g.funcs[fn.Name] = fn
		if metal && fn.Attr == "kernel" {
			if g.kernels == nil {
				g.kernels = map[string]int{}
			}
			g.kernels[fn.Name] = len(g.kernels)
		}
	}
	reach, grads, vjps := g.reachable()
	customMaps, fnSigs, closures, fnWraps := g.collectMapsAndClosures(f, reach)
	var tapeNames []string
	for n := range g.tapeFn {
		tapeNames = append(tapeNames, n)
	}
	sort.Strings(tapeNames)

	var out bytes.Buffer
	if !forceAtomicRC && !usesConcurrency(f, reach) {
		out.WriteString("#define AION_SINGLE_THREADED 1\n")
	}
	out.WriteString(aionCRuntimeHeader)
	out.WriteString(aionCSysRuntime)
	out.WriteString(aionCNetRuntime)
	out.WriteString(aionCCryptoRuntime)
	out.WriteString(aionCThreadsRuntime)
	out.WriteString(aionCCapsRuntime)
	for _, mt := range customMaps {
		cname := mapCType(mt)
		fmt.Fprintf(&out, "typedef struct %sBody* %s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_inc(%s m);\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_dec(%s m);\n", cname, cname)
	}
	// Emit interface fat-pointer typedefs early (with forward-declared vtables) so structs/slices can hold interfaces,
	// while full vtable definitions come after structs/enums so interface methods can take/return structs by value.
	for _, id := range f.Interfaces {
		g.emitIfaceFwd(&out, id)
	}
	// Forward declare all structs, Ref[S] RC helpers, and []Ref[S] slices first so
	// recursive structs (Ref[Node], []Ref[Node]) compile cleanly in C11.
	for _, sd := range f.Structs {
		fmt.Fprintf(&out, "typedef struct AionStruct_%s AionStruct_%s;\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "typedef struct AionSlice_%sBody* AionSlice_%s;\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_inc(AionSlice_%s s);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_dec(AionSlice_%s s);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void aion_ref_%s_inc(AionStruct_%s* p);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static void aion_ref_%s_dec(AionStruct_%s* p);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "AION_DEFINE_SLICE(AionSlice_Ref_%s, AionStruct_%s*, NULL, aion_ref_%s_inc(_e), aion_ref_%s_dec(_e))\n", sd.Name, sd.Name, sd.Name, sd.Name)
	}
	for _, sd := range f.Structs {
		fmt.Fprintf(&out, "struct AionStruct_%s {\n", sd.Name)
		for _, fld := range sd.Fields {
			fmt.Fprintf(&out, "    %s %s;\n", cType(g.valTy(fld.Type)), fld.Name)
		}
		fmt.Fprintf(&out, "};\n\n")
	}
	for _, sd := range f.Structs {
		g.emitStructHelpers(&out, sd)
	}
	for _, ed := range f.Enums {
		g.emitEnumType(&out, ed)
	}
	for _, id := range f.Interfaces {
		g.emitIfaceVTable(&out, id)
	}
	for _, mt := range customMaps {
		g.emitCustomMap(&out, mt)
	}
	for _, st := range fnSigs {
		g.emitFnSigType(&out, st)
	}
	for _, fn := range f.Funcs {
		if reach[fn.Name] && len(fn.RetTypes) > 1 {
			fmt.Fprintf(&out, "typedef struct {\n")
			for i, rt := range fn.RetTypes {
				fmt.Fprintf(&out, "    %s r%d;\n", cType(g.valTy(rt)), i)
			}
			fmt.Fprintf(&out, "} AionRet_%s;\n", mangleIdent(fn.Name))
		}
	}
	for _, fn := range f.Funcs {
		if fn.ExternABI == "C" {
			fmt.Fprintf(&out, "extern %s;\n", g.sig(fn, fn.Name, ""))
		} else if reach[fn.Name] {
			fmt.Fprintf(&out, "static %s;\n", g.sig(fn, cFuncName(fn.Name), ""))
		}
	}
	for _, name := range tapeNames {
		fmt.Fprintf(&out, "static %s;\n", g.tapeSig(g.funcs[name]))
	}
	for _, name := range grads {
		fmt.Fprintf(&out, "static %s;\n", g.sig(g.funcs[name], "aion_grad_x_"+mangleIdent(name), "_p_"))
	}
	for _, k := range vjps {
		fmt.Fprintf(&out, "static %s;\n", g.vjpSig(g.funcs[k.fn], k.nWrt))
	}
	out.WriteString("\n")
	// Emit concrete-type vtable trampolines & boxing helpers for every (interface, struct) pair.
	for _, id := range f.Interfaces {
		for _, sd := range f.Structs {
			g.emitIfaceImpl(&out, id, sd, reach)
		}
	}
	for _, wn := range fnWraps {
		g.emitFnWrap(&out, wn)
	}
	for cid, fl := range closures {
		g.emitClosure(&out, fl, cid)
	}

	for _, fn := range f.Funcs {
		if fn.ExternABI == "" && reach[fn.Name] {
			g.emitFn(&out, fn, false)
		}
	}
	for _, name := range tapeNames {
		g.emitFn(&out, g.funcs[name], true)
	}
	for _, name := range grads {
		g.emitGradFn(&out, g.funcs[name])
	}
	for _, k := range vjps {
		g.emitVjpFn(&out, g.funcs[k.fn], k.nWrt)
	}
	if g.err != nil {
		return "", g.err
	}

	mainCall := "aion_main()"
	if mainFn := g.funcs["main"]; mainFn != nil && len(mainFn.Params) == 1 && mainFn.Params[0].Type.Name == "OS" {
		mainCall = "aion_main((AionCapOS){1})"
	}
	fmt.Fprintf(&out, `int main(int argc, char** argv) {
    aion_argc = argc;
    aion_argv = argv;
    int64_t code = %s;
    if (aion_live_allocs != 0) {
        fprintf(stderr, "aion leak detected: %%lld live allocs\n", (long long)aion_live_allocs);
        return 99;
    }
    return (int)code;
}
`, mainCall)
	return out.String(), nil
}

// reachable returns the functions called transitively from main and the
// sorted grad_x targets, and fills g.tapeFn with every fn a grad_x target
// (transitively) calls; unreachable fns (e.g. shape-only proofs) are not emitted.
func (g *cgen) reachable() (map[string]bool, []string, []vjpKey) {
	reach := map[string]bool{}
	gradSet := map[string]bool{}
	vjpSet := map[vjpKey]bool{}
	g.tapeFn = map[string]bool{}
	var visitTape func(name string)
	visitTape = func(name string) {
		fn, ok := g.funcs[name]
		if !ok || g.tapeFn[name] || fn.ExternABI != "" {
			return
		}
		g.tapeFn[name] = true
		walkCalls(fn.Body, func(c *CallExpr) { visitTape(c.Callee) })
	}
	var visit func(name string)
	visit = func(name string) {
		fn, ok := g.funcs[name]
		if !ok || reach[name] || fn.ExternABI != "" {
			return
		}
		reach[name] = true
		walkCalls(fn.Body, func(c *CallExpr) {
			if c.Callee == "grad_x" && len(c.Args) > 0 {
				if id, ok := c.Args[0].Expr.(*IdentExpr); ok {
					gradSet[id.Name] = true
					visitTape(id.Name)
				}
				return
			}
			if c.Callee == "value_and_grads" && len(c.Args) >= 2 {
				if id, ok := c.Args[0].Expr.(*IdentExpr); ok {
					if lit, ok2 := c.Args[1].Expr.(*IntLitExpr); ok2 {
						vjpSet[vjpKey{fn: id.Name, nWrt: int(lit.Val)}] = true
						visitTape(id.Name)
					}
				}
				return
			}
			visit(c.Callee)
			// Also mark any top-level function passed as a first-class value argument reachable!
			for _, a := range c.Args {
				if id, ok := a.Expr.(*IdentExpr); ok {
					if _, isFn := g.funcs[id.Name]; isFn {
						visit(id.Name)
					}
				}
			}
		})
	}
	visit("main")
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
	var grads []string
	for n := range gradSet {
		grads = append(grads, n)
	}
	sort.Strings(grads)
	var vjps []vjpKey
	for k := range vjpSet {
		vjps = append(vjps, k)
	}
	sort.Slice(vjps, func(i, j int) bool {
		if vjps[i].fn != vjps[j].fn {
			return vjps[i].fn < vjps[j].fn
		}
		return vjps[i].nWrt < vjps[j].nWrt
	})
	return reach, grads, vjps
}

func walkCalls(stmts []Stmt, f func(*CallExpr)) {
	var expr func(e Expr)
	expr = func(e Expr) {
		switch ex := e.(type) {
		case *CallExpr:
			f(ex)
			for _, a := range ex.Args {
				expr(a.Expr)
			}
		case *BinaryExpr:
			expr(ex.Left)
			expr(ex.Right)
		case *UnaryExpr:
			expr(ex.X)
		case *IndexExpr:
			if ex.BaseExpr != nil {
				expr(ex.BaseExpr)
			}
			expr(ex.Index)
			for _, r := range ex.Rest {
				expr(r)
			}
		case *FieldExpr:
			expr(ex.X)
		case *SliceExpr:
			if ex.Lo != nil {
				expr(ex.Lo)
			}
			if ex.Hi != nil {
				expr(ex.Hi)
			}
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				expr(fld.Value)
			}
		case *FnLitExpr:
			walkCalls(ex.Body, f)
		}
	}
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
			walkCalls(s.Body, f)
		case *RegionStmt:
			walkCalls(s.Body, f)
		case *DeferStmt:
			walkCalls([]Stmt{s.Stmt}, f)
		case *WithStmt:
			expr(s.Target)
			walkCalls(s.Body, f)
		}
	}
}

func cFuncName(name string) string {
	if name == "main" {
		return "aion_main"
	}
	return "aion_fn_" + strings.ReplaceAll(name, ".", "__")
}

func valTy(t TypeRef) string {
	switch t.Name {
	case "":
		return "i64"
	case "Tensor":
		return "tensor:" + t.DType
	}
	return t.Name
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
		if strings.HasPrefix(t.DType, "Ref:") {
			return "slice:ref:" + strings.TrimPrefix(t.DType, "Ref:")
		}
		return "slice:" + t.DType
	}
	if t.Name == "Map" {
		return "map:" + t.DType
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
		if ft == "str" || isCapManagedRC(ft) || strings.HasPrefix(ft, "slice:") || strings.HasPrefix(ft, "map:") || strings.HasPrefix(ft, "enum:") || strings.HasPrefix(ft, "ref:") || strings.HasPrefix(ft, "iface:") || strings.HasPrefix(ft, "fn:") {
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
	if ty == "str" || isCapManagedRC(ty) || strings.HasPrefix(ty, "slice:") || strings.HasPrefix(ty, "map:") || strings.HasPrefix(ty, "enum:") || strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "iface:") || strings.HasPrefix(ty, "fn:") {
		return true
	}
	if strings.HasPrefix(ty, "struct:") {
		return g.structHasRC(strings.TrimPrefix(ty, "struct:"))
	}
	return false
}

func (g *cgen) sliceElemValTy(sliceTy string) string {
	dt := strings.TrimPrefix(sliceTy, "slice:")
	if strings.HasPrefix(dt, "ref:") {
		return dt
	}
	switch dt {
	case "u8", "i64":
		return "i64"
	case "f32":
		return "f32"
	case "str":
		return "str"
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
	case ty == "cap:Dir":
		return fmt.Sprintf("aion_cap_dir_inc(%s)", expr)
	case ty == "cap:Rand":
		return fmt.Sprintf("aion_cap_rand_inc(%s)", expr)
	case strings.HasPrefix(ty, "slice:"), strings.HasPrefix(ty, "map:"):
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
	case ty == "cap:Dir":
		return fmt.Sprintf("aion_cap_dir_dec(%s)", expr)
	case ty == "cap:Rand":
		return fmt.Sprintf("aion_cap_rand_dec(%s)", expr)
	case strings.HasPrefix(ty, "slice:"), strings.HasPrefix(ty, "map:"):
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
		if mfn == nil || len(mfn.Params)-1 != len(m.Params) {
			return false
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

func (g *cgen) emitIfaceVTable(out *bytes.Buffer, id *InterfaceDecl) {
	fmt.Fprintf(out, "struct AionVTable_%s {\n    void (*inc)(void*);\n    void (*dec)(void*);\n", id.Name)
	for _, m := range id.Methods {
		ps := []string{"void*"}
		for _, p := range m.Params {
			ps = append(ps, cType(g.valTy(p.Type)))
		}
		fmt.Fprintf(out, "    %s (*m_%s)(%s);\n", cType(g.valTy(m.RetType)), m.Name, strings.Join(ps, ", "))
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
			ps = append(ps, cType(g.valTy(p.Type))+" "+pn)
			callArgs = append(callArgs, pn)
		}
		tname := fmt.Sprintf("aion_tramp_%s_%s_%s", id.Name, sd.Name, m.Name)
		fmt.Fprintf(out, "static %s %s(%s) { return %s(%s); }\n", cType(g.valTy(m.RetType)), tname, strings.Join(ps, ", "), cFuncName(mfn.Name), strings.Join(callArgs, ", "))
		entries = append(entries, tname)
	}
	fmt.Fprintf(out, "static const AionVTable_%s aion_vt_%s_%s = { %s };\n", id.Name, id.Name, sd.Name, strings.Join(entries, ", "))
	fmt.Fprintf(out, "static inline AionIface_%s aion_iface_%s_from_%s(AionStruct_%s v) { return (AionIface_%s){ (void*)aion_ref_%s_new(v), &aion_vt_%s_%s }; }\n", id.Name, id.Name, sd.Name, sd.Name, id.Name, sd.Name, id.Name, sd.Name)
	fmt.Fprintf(out, "static inline AionIface_%s aion_iface_%s_from_Ref_%s(AionStruct_%s* p) { aion_ref_%s_inc(p); return (AionIface_%s){ (void*)p, &aion_vt_%s_%s }; }\n\n", id.Name, id.Name, sd.Name, sd.Name, sd.Name, id.Name, id.Name, sd.Name)
}

func (g *cgen) emitStructHelpers(out *bytes.Buffer, sd *StructDecl) {
	fmt.Fprintf(out, "static inline void aion_struct_%s_inc(AionStruct_%s x) {\n    (void)x;\n", sd.Name, sd.Name)
	for _, fld := range sd.Fields {
		ft := g.valTy(fld.Type)
		if g.isManagedRC(ft) {
			fmt.Fprintf(out, "    %s;\n", g.rcInc("x."+fld.Name, ft))
		}
	}
	fmt.Fprintf(out, "}\n")
	fmt.Fprintf(out, "static inline void aion_struct_%s_dec(AionStruct_%s x) {\n    (void)x;\n", sd.Name, sd.Name)
	for _, fld := range sd.Fields {
		ft := g.valTy(fld.Type)
		if g.isManagedRC(ft) {
			fmt.Fprintf(out, "    %s;\n", g.rcDec("x."+fld.Name, ft))
		}
	}
	fmt.Fprintf(out, "}\n")
	fmt.Fprintf(out, "static inline AionStruct_%s* aion_ref_%s_new(AionStruct_%s init) {\n", sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "    AionStruct_%s* p = (AionStruct_%s*)aion_rc_alloc((int64_t)sizeof(AionStruct_%s));\n", sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "    aion_struct_%s_inc(init);\n    *p = init;\n    return p;\n}\n", sd.Name)
	fmt.Fprintf(out, "static inline void aion_ref_%s_inc(AionStruct_%s* p) {\n    if (p != NULL) aion_rc_inc(p);\n}\n", sd.Name, sd.Name)
	fmt.Fprintf(out, "static void aion_ref_%s_dec(AionStruct_%s* p) {\n", sd.Name, sd.Name)
	fmt.Fprintf(out, "    if (p != NULL && aion_rc_dec_check(p)) {\n        aion_struct_%s_dec(*p);\n        aion_rc_free_header(p);\n    }\n}\n", sd.Name)
	fmt.Fprintf(out, "AION_DEFINE_SLICE(AionSlice_%s, AionStruct_%s, ((AionStruct_%s){0}), aion_struct_%s_inc(_e), aion_struct_%s_dec(_e))\n\n", sd.Name, sd.Name, sd.Name, sd.Name, sd.Name)
}

func (g *cgen) emitEnumType(out *bytes.Buffer, ed *EnumDecl) {
	fmt.Fprintf(out, "typedef struct {\n    int32_t tag;\n    union {\n        int64_t _dummy;\n")
	for _, v := range ed.Variants {
		if v.HasType {
			fmt.Fprintf(out, "        %s v_%s;\n", cType(g.valTy(v.Type)), v.Name)
		}
	}
	fmt.Fprintf(out, "    } u;\n} AionEnum_%s;\n", ed.Name)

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
		}
	}
	fmt.Fprintf(out, "AION_DEFINE_SLICE(AionSlice_%s, AionEnum_%s, ((AionEnum_%s){0}), aion_enum_%s_inc(_e), aion_enum_%s_dec(_e))\n\n", ed.Name, ed.Name, ed.Name, ed.Name, ed.Name)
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
	if strings.HasPrefix(ty, "slice:ref:") {
		return "AionSlice_Ref_" + strings.TrimPrefix(ty, "slice:ref:")
	}
	switch ty {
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
	case "bool":
		return "int"
	case "str":
		return "AionStr"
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
	case "tensor:f32":
		return "AionTensorF32"
	case "tensor:bf16":
		return "AionTensorBF16"
	case "tensor:i32":
		return "AionTensorI32"
	case "tensor:node":
		return "AionTensorN"
	}
	if strings.HasPrefix(ty, "slice:") {
		return "AionSlice_" + strings.TrimPrefix(ty, "slice:")
	}
	return "int64_t"
}

func (g *cgen) fail(sp Span, format string, a ...any) {
	if g.err == nil {
		g.err = fmt.Errorf("%d:%d: codegen: %s", sp.Line, sp.Col, fmt.Sprintf(format, a...))
	}
}

// sig renders a C signature; grad_x variants prefix params and return the gradient tensor.
func isMutHandleParam(p Param, ty string) bool {
	return p.Mode == ModeMut && (strings.HasPrefix(ty, "slice:") || strings.HasPrefix(ty, "map:"))
}

func (g *cgen) sig(fn *FnDecl, cname, prefix string) string {
	var params []string
	for _, p := range fn.Params {
		pt := g.paramValTy(p)
		ct := cType(pt)
		if isMutHandleParam(p, pt) {
			ct += "*"
		}
		params = append(params, ct+" "+prefix+p.Name)
	}
	if len(params) == 0 {
		params = append(params, "void")
	}
	ret := cType(g.valTy(fn.RetType))
	if len(fn.RetTypes) > 1 {
		ret = "AionRet_" + mangleIdent(fn.Name)
	}
	if prefix != "" {
		ret = cType(g.valTy(fn.Params[0].Type))
	}
	return fmt.Sprintf("%s %s(%s)", ret, cname, strings.Join(params, ", "))
}

// tapeTy maps a value type to its tape-mode type: f32 tensors hold node ids.
func tapeTy(ty string) string {
	if ty == "tensor:f32" {
		return "tensor:node"
	}
	return ty
}

// tapeSig renders aion_tp_<fn>: fn replayed on the AD tape _T (f32 -> node id).
func (g *cgen) tapeSig(fn *FnDecl) string {
	params := []string{"AionTape* _T"}
	for _, p := range fn.Params {
		params = append(params, cType(tapeTy(valTy(p.Type)))+" "+p.Name)
	}
	ret := tapeTy(valTy(fn.RetType))
	if ret == "f32" {
		ret = "i64"
	}
	return fmt.Sprintf("%s aion_tp_%s(%s)", cType(ret), strings.ReplaceAll(fn.Name, ".", "__"), strings.Join(params, ", "))
}

func (g *cgen) push() { g.scopes = append(g.scopes, &cscope{vars: map[string]string{}}) }

func (g *cgen) declare(name, ty string) { g.scopes[len(g.scopes)-1].vars[name] = ty }

func (g *cgen) lookup(name string, sp Span) string {
	for i := len(g.scopes) - 1; i >= 0; i-- {
		if ty, ok := g.scopes[i].vars[name]; ok {
			return ty
		}
	}
	g.fail(sp, "unknown variable %q", name)
	return "i64"
}

// prologue binds dim params to tensor lengths, checks shapes and requires.
func (g *cgen) prologue(buf *bytes.Buffer, fn *FnDecl) {
	g.push()
	g.curMutRefParams = map[string]bool{}
	g.mutHandleParams = map[string]bool{}
	g.projPtrVars = map[string]bool{}
	for _, p := range fn.Params {
		ty := g.paramValTy(p)
		if g.tape {
			ty = tapeTy(ty)
		}
		g.declare(p.Name, ty)
		if p.Mode == ModeMut && strings.HasPrefix(ty, "ref:") {
			g.curMutRefParams[p.Name] = true
		}
		if isMutHandleParam(p, ty) {
			g.mutHandleParams[p.Name] = true
		}
		if p.Type.Name == "Tensor" && p.Type.DType != "f32" && p.Type.DType != "bf16" && p.Type.DType != "i32" {
			g.fail(p.Span, "native backend supports Tensor[f32|bf16|i32, ...] only, got %s", p.Type.DType)
		}
	}
	bound := map[string]string{}
	for _, p := range fn.Params {
		if p.Type.Name != "Tensor" {
			continue
		}
		r := len(p.Type.Dims)
		fmt.Fprintf(buf, "    if (%s.rank != %d) aion_fail(\"rank mismatch: %s expects rank %d\");\n", p.Name, r, p.Name, r)
		for k, d := range p.Type.Dims {
			if src, ok := bound[d]; ok {
				fmt.Fprintf(buf, "    if (%s.shape[%d] != %s) aion_fail(\"shape mismatch: %s dim %d != %s (%s)\");\n", p.Name, k, d, p.Name, k, d, src)
			} else {
				bound[d] = p.Name
				fmt.Fprintf(buf, "    const int64_t %s = %s.shape[%d];\n", d, p.Name, k)
			}
		}
	}
	for _, d := range fn.DimParams {
		if _, ok := bound[d]; !ok {
			g.fail(fn.Span, "dim %q of %s is not bound by any tensor parameter", d, fn.Name)
		}
		g.declare(d, "i64")
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "requires" {
			c, t := g.expr(ct.Expr)
			fmt.Fprintf(buf, "    if (!(%s)) aion_fail(\"precondition failed in %s (line %d)\");\n", g.val(c, t, t), fn.Name, ct.Span.Line)
		}
	}
}

func collectDefers(stmts []Stmt, out *[]Stmt) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *DeferStmt:
			*out = append(*out, s.Stmt)
		case *IfStmt:
			collectDefers(s.Then, out)
			collectDefers(s.Else, out)
		case *WhileStmt:
			collectDefers(s.Body, out)
		case *RegionStmt:
			collectDefers(s.Body, out)
		case *MatchStmt:
			for _, arm := range s.Arms {
				collectDefers(arm.Body, out)
			}
		}
	}
}

func (g *cgen) emitDefers(indent string) {
	if g.inDefer || len(g.defers) == 0 {
		return
	}
	g.inDefer = true
	for i := len(g.defers) - 1; i >= 0; i-- {
		fmt.Fprintf(g.buf, "%sif (_def_%d) {\n", indent, i)
		g.block([]Stmt{g.defers[i]}, indent+"    ", "", true)
		fmt.Fprintf(g.buf, "%s}\n", indent)
	}
	g.inDefer = false
}

// emitFn emits fn as plain C, or (tape) as aion_tp_<fn> replayed on the AD tape.
func (g *cgen) emitFn(out *bytes.Buffer, fn *FnDecl, tape bool) {
	g.fn, g.tape, g.scopes, g.loopScopes, g.defers, g.deferSeq, g.inDefer = fn, tape, nil, nil, nil, 0, false
	collectDefers(fn.Body, &g.defers)
	var buf bytes.Buffer
	g.buf = &buf
	if tape {
		fmt.Fprintf(&buf, "static %s {\n", g.tapeSig(fn))
	} else {
		fmt.Fprintf(&buf, "static %s {\n", g.sig(fn, cFuncName(fn.Name), ""))
	}
	g.prologue(&buf, fn)
	for i := range g.defers {
		fmt.Fprintf(&buf, "    int _def_%d = 0;\n", i)
	}
	if k, ok := g.kernels[fn.Name]; ok && !tape {
		buf.WriteString(g.metalDispatch(fn, k))
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "ensures" && !tape {
			for _, p := range fn.Params {
				pt := g.paramValTy(p)
				if strings.HasPrefix(pt, "structptr:") {
					baseTy := "struct:" + strings.TrimPrefix(pt, "structptr:")
					fmt.Fprintf(&buf, "    %s _pre_%s_val = *%s;\n", cType(baseTy), p.Name, p.Name)
					fmt.Fprintf(&buf, "    %s _pre_%s = &_pre_%s_val;\n", cType(pt), p.Name, p.Name)
				} else if isMutHandleParam(p, pt) {
					fmt.Fprintf(&buf, "    %s _pre_%s = *%s;\n", cType(pt), p.Name, p.Name)
				} else {
					fmt.Fprintf(&buf, "    %s _pre_%s = %s;\n", cType(pt), p.Name, p.Name)
				}
			}
			break
		}
	}
	g.block(fn.Body, "    ", "", false)
	g.emitDefers("    ")
	for _, t := range g.scopes[0].owned {
		fmt.Fprintf(&buf, "    aion_rc_dec(%s.data);\n", t)
	}
	for i := len(g.scopes[0].ownedRC) - 1; i >= 0; i-- {
		rc := g.scopes[0].ownedRC[i]
		fmt.Fprintf(&buf, "    %s;\n", g.rcDec(rc.name, rc.ty))
	}
	if len(fn.RetTypes) > 1 {
		fmt.Fprintf(&buf, "    return (AionRet_%s){0};\n", mangleIdent(fn.Name))
	} else if rt := g.valTy(fn.RetType); strings.HasPrefix(rt, "slice:") || strings.HasPrefix(rt, "map:") || strings.HasPrefix(rt, "ref:") || rt == "cap:Rand" {
		buf.WriteString("    return NULL;\n")
	} else if strings.HasPrefix(rt, "tensor:") || strings.HasPrefix(rt, "struct:") || strings.HasPrefix(rt, "enum:") || strings.HasPrefix(rt, "iface:") || strings.HasPrefix(rt, "fn:") || strings.HasPrefix(rt, "cap:") || rt == "str" {
		if tape {
			rt = tapeTy(rt)
		}
		fmt.Fprintf(&buf, "    return (%s){0};\n", cType(rt))
	} else {
		buf.WriteString("    return 0;\n")
	}
	buf.WriteString("}\n\n")
	out.Write(buf.Bytes())
}

// emitGradFn emits aion_grad_x_<fn>: lift the args onto a fresh tape, run
// aion_tp_<fn>, then sweep backwards to return d(result)/d(param0).
func (g *cgen) emitGradFn(out *bytes.Buffer, fn *FnDecl) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "static %s {\n", g.sig(fn, "aion_grad_x_"+mangleIdent(fn.Name), "_p_"))
	buf.WriteString("    AionTape _tape;\n    AionTape* _T = &_tape;\n    aion_tape_init(_T);\n")
	var args, lifted []string
	for _, p := range fn.Params {
		switch valTy(p.Type) {
		case "f32":
			fmt.Fprintf(&buf, "    int64_t %s = aion_t_const(_T, _p_%s);\n", p.Name, p.Name)
		case "tensor:f32":
			fmt.Fprintf(&buf, "    AionTensorN %s = aion_tensor_node_of(_T, _p_%s);\n", p.Name, p.Name)
			lifted = append(lifted, p.Name)
		default:
			fmt.Fprintf(&buf, "    %s %s = _p_%s;\n", cType(valTy(p.Type)), p.Name, p.Name)
		}
		args = append(args, p.Name)
	}
	fmt.Fprintf(&buf, "    int64_t _out = aion_tp_%s(_T, %s);\n", mangleIdent(fn.Name), strings.Join(args, ", "))
	fmt.Fprintf(&buf, "    AionTensorF32 _g = aion_tape_grad(_T, _out, %s);\n", fn.Params[0].Name)
	for _, n := range lifted {
		fmt.Fprintf(&buf, "    aion_rc_dec(%s.data);\n", n)
	}
	buf.WriteString("    aion_tape_free(_T);\n    return _g;\n}\n\n")
	out.Write(buf.Bytes())
}

func (g *cgen) vjpSig(fn *FnDecl, nWrt int) string {
	var params []string
	for _, p := range fn.Params {
		params = append(params, cType(valTy(p.Type))+" _p_"+p.Name)
	}
	for i := 0; i < nWrt; i++ {
		params = append(params, fmt.Sprintf("AionTensorF32 _g_%d", i))
	}
	return fmt.Sprintf("float %s(%s)", vjpFuncName(vjpKey{fn: fn.Name, nWrt: nWrt}), strings.Join(params, ", "))
}

// emitVjpFn emits aion_vjp_<fn>_<nWrt>: one forward+backward pass returning f32 loss
// and writing gradients for params[0..nWrt-1] into _g_0.._g_{nWrt-1}.
func (g *cgen) emitVjpFn(out *bytes.Buffer, fn *FnDecl, nWrt int) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "static %s {\n", g.vjpSig(fn, nWrt))
	buf.WriteString("    AionTape _tape;\n    AionTape* _T = &_tape;\n    aion_tape_init(_T);\n")
	var args, lifted []string
	for _, p := range fn.Params {
		switch valTy(p.Type) {
		case "f32":
			fmt.Fprintf(&buf, "    int64_t %s = aion_t_const(_T, _p_%s);\n", p.Name, p.Name)
		case "tensor:f32":
			fmt.Fprintf(&buf, "    AionTensorN %s = aion_tensor_node_of(_T, _p_%s);\n", p.Name, p.Name)
			lifted = append(lifted, p.Name)
		default:
			fmt.Fprintf(&buf, "    %s %s = _p_%s;\n", cType(valTy(p.Type)), p.Name, p.Name)
		}
		args = append(args, p.Name)
	}
	fmt.Fprintf(&buf, "    int64_t _out = aion_tp_%s(_T, %s);\n", mangleIdent(fn.Name), strings.Join(args, ", "))
	buf.WriteString("    float _loss = _T->n[_out].val;\n")
	buf.WriteString("    aion_tape_backward(_T, _out);\n")
	for i := 0; i < nWrt; i++ {
		fmt.Fprintf(&buf, "    aion_tape_copy_grad(_T, %s, _g_%d);\n", fn.Params[i].Name, i)
	}
	for _, n := range lifted {
		fmt.Fprintf(&buf, "    aion_rc_dec(%s.data);\n", n)
	}
	buf.WriteString("    aion_tape_free(_T);\n    return _loss;\n}\n\n")
	out.Write(buf.Bytes())
}

func (g *cgen) block(stmts []Stmt, indent, arena string, scoped bool) {
	if scoped {
		g.push()
	}
	buf := g.buf
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			c, t := g.expr(s.Init)
			if s.Name == "_" {
				g.flushPre(indent)
				fmt.Fprintf(buf, "%s(void)(%s);\n", indent, c)
				g.flushTemps(indent)
				break
			}
			ty := t
			if s.Type != nil {
				ty = g.valTy(*s.Type)
			} else if ty == "flit" {
				ty = "f32"
			}
			cv := g.coerce(c, t, ty)
			g.flushPre(indent)
			if strings.HasPrefix(ty, "tensor:") {
				fmt.Fprintf(buf, "%s%s %s = %s;\n", indent, cType(ty), s.Name, c)
				if _, fresh := s.Init.(*CallExpr); fresh {
					sc := g.scopes[len(g.scopes)-1]
					sc.owned = append(sc.owned, s.Name)
				}
			} else if g.isManagedRC(ty) {
				fmt.Fprintf(buf, "%s%s %s = %s;\n", indent, cType(ty), s.Name, cv)
				fmt.Fprintf(buf, "%s%s;\n", indent, g.rcInc(s.Name, ty))
				sc := g.scopes[len(g.scopes)-1]
				sc.ownedRC = append(sc.ownedRC, rcTemp{name: s.Name, ty: ty})
			} else if g.tape && ty == "f32" {
				fmt.Fprintf(buf, "%sint64_t %s = %s;\n", indent, s.Name, g.node(c, t))
			} else {
				fmt.Fprintf(buf, "%s%s %s = %s;\n", indent, cType(ty), s.Name, cv)
			}
			g.flushTemps(indent)
			g.declare(s.Name, ty)
		case *MultiVarDeclStmt:
			ce, ok := s.Init.(*CallExpr)
			if !ok {
				g.fail(s.Span, "multi-value declaration requires a function call")
				break
			}
			fn, ok := g.funcs[ce.Callee]
			if !ok || len(fn.RetTypes) != len(s.Names) {
				g.fail(s.Span, "multi-value declaration callee mismatch: %q", ce.Callee)
				break
			}
			argStr := g.args(fn, ce.Args)
			g.flushPre(indent)
			g.tempSeq++
			mr := fmt.Sprintf("_mr_%d", g.tempSeq)
			fmt.Fprintf(buf, "%sAionRet_%s %s = %s(%s);\n", indent, mangleIdent(fn.Name), mr, cFuncName(fn.Name), argStr)
			sc := g.scopes[len(g.scopes)-1]
			for i, nm := range s.Names {
				ti := g.valTy(fn.RetTypes[i])
				fld := fmt.Sprintf("%s.r%d", mr, i)
				if nm == "_" {
					if g.isManagedRC(ti) {
						fmt.Fprintf(buf, "%s%s;\n", indent, g.rcDec(fld, ti))
					} else if strings.HasPrefix(ti, "tensor:") {
						fmt.Fprintf(buf, "%saion_rc_dec(%s.data);\n", indent, fld)
					}
					continue
				}
				fmt.Fprintf(buf, "%s%s %s = %s;\n", indent, cType(ti), nm, fld)
				if g.isManagedRC(ti) {
					sc.ownedRC = append(sc.ownedRC, rcTemp{name: nm, ty: ti})
				} else if strings.HasPrefix(ti, "tensor:") {
					sc.owned = append(sc.owned, nm)
				}
				g.declare(nm, ti)
			}
			g.flushTemps(indent)
		case *MultiAssignStmt:
			ce, ok := s.Init.(*CallExpr)
			if !ok {
				g.fail(s.Span, "multi-value assignment requires a function call")
				break
			}
			fn, ok := g.funcs[ce.Callee]
			if !ok || len(fn.RetTypes) != len(s.Names) {
				g.fail(s.Span, "multi-value assignment callee mismatch: %q", ce.Callee)
				break
			}
			argStr := g.args(fn, ce.Args)
			g.flushPre(indent)
			g.tempSeq++
			mr := fmt.Sprintf("_mr_%d", g.tempSeq)
			fmt.Fprintf(buf, "%sAionRet_%s %s = %s(%s);\n", indent, mangleIdent(fn.Name), mr, cFuncName(fn.Name), argStr)
			for i, nm := range s.Names {
				ti := g.valTy(fn.RetTypes[i])
				fld := fmt.Sprintf("%s.r%d", mr, i)
				if nm == "_" {
					if g.isManagedRC(ti) {
						fmt.Fprintf(buf, "%s%s;\n", indent, g.rcDec(fld, ti))
					} else if strings.HasPrefix(ti, "tensor:") {
						fmt.Fprintf(buf, "%saion_rc_dec(%s.data);\n", indent, fld)
					}
					continue
				}
				if g.isManagedRC(ti) {
					fmt.Fprintf(buf, "%s{ %s _new = %s; %s; %s = _new; }\n", indent, cType(ti), fld, g.rcDec(nm, ti), nm)
				} else if strings.HasPrefix(ti, "tensor:") && g.isOwned(nm) {
					fmt.Fprintf(buf, "%s{ %s _tmp = %s; aion_rc_dec(%s.data); %s = _tmp; }\n", indent, cType(ti), fld, nm, nm)
				} else {
					fmt.Fprintf(buf, "%s%s = %s;\n", indent, nm, fld)
				}
			}
			g.flushTemps(indent)
		case *AssignStmt:
			if s.Name == "_" {
				c, _ := g.expr(s.Value)
				g.flushPre(indent)
				if c != "" {
					fmt.Fprintf(buf, "%s(void)(%s);\n", indent, c)
				}
				g.flushTemps(indent)
				continue
			}
			ty := g.lookup(s.Name, s.Span)
			c, t := g.expr(s.Value)
			cv := g.coerce(c, t, ty)
			g.flushPre(indent)
			lhs := s.Name
			if g.byRefVars[s.Name] {
				lhs = fmt.Sprintf("(*_e->%s)", s.Name)
			} else if g.mutHandleParams[s.Name] || g.projPtrVars[s.Name] {
				lhs = fmt.Sprintf("(*%s)", s.Name)
			}
			switch {
			case strings.HasPrefix(ty, "tensor:"):
				if g.isOwned(s.Name) {
					fmt.Fprintf(buf, "%s{ %s _tmp = %s; aion_rc_dec(%s.data); %s = _tmp; }\n", indent, cType(ty), c, lhs, lhs)
				} else {
					fmt.Fprintf(buf, "%s%s = %s;\n", indent, lhs, c)
				}
			case g.isManagedRC(ty):
				fmt.Fprintf(buf, "%s{ %s _new = %s; %s; %s; %s = _new; }\n", indent, cType(ty), cv, g.rcInc("_new", ty), g.rcDec(lhs, ty), lhs)
			case g.tape && ty == "f32":
				fmt.Fprintf(buf, "%s%s = %s;\n", indent, lhs, g.node(c, t))
			default:
				fmt.Fprintf(buf, "%s%s = %s;\n", indent, lhs, cv)
			}
			g.flushTemps(indent)
		case *FieldAssignStmt:
			bt := g.lookup(s.Base, s.Span)
			bref := g.varRef(s.Base)
			vc, vt := g.expr(s.Value)
			var sn, target string
			if strings.HasPrefix(bt, "structptr:") {
				sn = strings.TrimPrefix(bt, "structptr:")
				target = fmt.Sprintf("(%s)->%s", bref, s.Field)
			} else if strings.HasPrefix(bt, "ref:") {
				sn = strings.TrimPrefix(bt, "ref:")
				target = fmt.Sprintf("(%s)->%s", bref, s.Field)
			} else if strings.HasPrefix(bt, "struct:") {
				sn = strings.TrimPrefix(bt, "struct:")
				if g.projPtrVars[s.Base] {
					target = fmt.Sprintf("%s->%s", s.Base, s.Field)
				} else {
					target = fmt.Sprintf("(%s).%s", bref, s.Field)
				}
			} else {
				g.flushPre(indent)
				g.fail(s.Span, "field assignment on non-struct %q (%s)", s.Base, bt)
				g.flushTemps(indent)
				break
			}
			ft := g.fieldValTy(sn, s.Field)
			vcv := g.coerce(vc, vt, ft)
			g.flushPre(indent)
			if strings.HasPrefix(bt, "ref:") && !g.curMutRefParams[s.Base] {
				fmt.Fprintf(buf, "%saion_ref_check_writable(%s);\n", indent, bref)
			}
			if g.isManagedRC(ft) {
				fmt.Fprintf(buf, "%s{ %s _new = %s; %s; %s; %s = _new; }\n", indent, cType(ft), vcv, g.rcInc("_new", ft), g.rcDec(target, ft), target)
			} else {
				fmt.Fprintf(buf, "%s%s = %s;\n", indent, target, vcv)
			}
			g.flushTemps(indent)
		case *IndexAssignStmt:
			bt := g.lookup(s.Base, s.Span)
			if strings.HasPrefix(bt, "slice:") {
				ic, it := g.expr(s.Index)
				vc, vt := g.expr(s.Value)
				idx := g.val(ic, it, "i64")
				addr := "&" + s.Base
				if g.mutHandleParams[s.Base] || g.projPtrVars[s.Base] {
					addr = s.Base
				} else if g.byRefVars[s.Base] {
					addr = "_e->" + s.Base
				}
				if bt == "slice:u8" {
					g.flushPre(indent)
					fmt.Fprintf(buf, "%sAionSliceU8_set(AionSliceU8_cow(%s), %s, (uint8_t)%s);\n", indent, addr, idx, g.val(vc, vt, "i64"))
				} else {
					et := g.sliceElemValTy(bt)
					vcv := g.coerce(vc, vt, et)
					g.flushPre(indent)
					fmt.Fprintf(buf, "%s%s_set(%s_cow(%s), %s, %s);\n", indent, cType(bt), cType(bt), addr, idx, vcv)
				}
				g.flushTemps(indent)
				break
			}
			idx := g.flatIndex(s.Base, s.Index, s.Rest)
			vc, vt := g.expr(s.Value)
			g.flushPre(indent)
			switch {
			case g.tape && bt != "tensor:node":
				g.fail(s.Span, "grad_x supports element stores only into f32 tensor locals")
			case g.tape:
				fmt.Fprintf(buf, "%s%s.data[%s] = %s;\n", indent, s.Base, idx, g.node(vc, vt))
			case bt == "tensor:i32":
				fmt.Fprintf(buf, "%s%s.data[%s] = (int32_t)%s;\n", indent, s.Base, idx, g.val(vc, vt, "i64"))
			case bt == "tensor:bf16":
				fmt.Fprintf(buf, "%s%s.data[%s] = aion_f32_to_bf16(%s);\n", indent, s.Base, idx, g.val(vc, vt, "f32"))
			default:
				fmt.Fprintf(buf, "%s%s.data[%s] = %s;\n", indent, s.Base, idx, g.val(vc, vt, "f32"))
			}
			g.flushTemps(indent)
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
			if !g.tape {
				for _, inv := range s.Invariants {
					ic, it := g.expr(inv.Expr)
					g.flushPre(indent)
					fmt.Fprintf(buf, "%sif (!(%s)) aion_fail(\"loop invariant failed at entry (line %d)\");\n", indent, g.val(ic, it, it), inv.Span.Line)
					g.flushTemps(indent)
				}
			}
			c, t := g.expr(s.Cond)
			if len(g.stmtTemps) > 0 || g.stmtPre.Len() > 0 {
				fmt.Fprintf(buf, "%swhile (1) {\n", indent)
				g.flushPre(indent + "    ")
				g.tempSeq++
				cv := fmt.Sprintf("_wcond_%d", g.tempSeq)
				fmt.Fprintf(buf, "%s    int %s = (%s) ? 1 : 0;\n", indent, cv, g.val(c, t, t))
				g.flushTemps(indent + "    ")
				fmt.Fprintf(buf, "%s    if (!%s) break;\n", indent, cv)
			} else {
				fmt.Fprintf(buf, "%swhile (%s) {\n", indent, g.val(c, t, t))
			}
			g.loopScopes = append(g.loopScopes, len(g.scopes))
			g.block(s.Body, indent+"    ", arena, true)
			g.loopScopes = g.loopScopes[:len(g.loopScopes)-1]
			if !g.tape {
				for _, inv := range s.Invariants {
					ic, it := g.expr(inv.Expr)
					g.flushPre(indent + "    ")
					fmt.Fprintf(buf, "%s    if (!(%s)) aion_fail(\"loop invariant failed in body (line %d)\");\n", indent, g.val(ic, it, it), inv.Span.Line)
					g.flushTemps(indent + "    ")
				}
			}
			fmt.Fprintf(buf, "%s}\n", indent)
		case *BreakStmt:
			if len(g.loopScopes) > 0 {
				baseIdx := g.loopScopes[len(g.loopScopes)-1]
				for i := len(g.scopes) - 1; i >= baseIdx; i-- {
					for _, t := range g.scopes[i].owned {
						fmt.Fprintf(buf, "%saion_rc_dec(%s.data);\n", indent, t)
					}
					for j := len(g.scopes[i].ownedRC) - 1; j >= 0; j-- {
						rc := g.scopes[i].ownedRC[j]
						fmt.Fprintf(buf, "%s%s;\n", indent, g.rcDec(rc.name, rc.ty))
					}
				}
			}
			fmt.Fprintf(buf, "%sbreak;\n", indent)
		case *ContinueStmt:
			if len(g.loopScopes) > 0 {
				baseIdx := g.loopScopes[len(g.loopScopes)-1]
				for i := len(g.scopes) - 1; i >= baseIdx; i-- {
					for _, t := range g.scopes[i].owned {
						fmt.Fprintf(buf, "%saion_rc_dec(%s.data);\n", indent, t)
					}
					for j := len(g.scopes[i].ownedRC) - 1; j >= 0; j-- {
						rc := g.scopes[i].ownedRC[j]
						fmt.Fprintf(buf, "%s%s;\n", indent, g.rcDec(rc.name, rc.ty))
					}
				}
			}
			fmt.Fprintf(buf, "%scontinue;\n", indent)
		case *DeferStmt:
			idx := g.deferSeq
			g.deferSeq++
			fmt.Fprintf(buf, "%s_def_%d = 1;\n", indent, idx)
		case *RegionStmt:
			arenaVar := "_arena_" + s.Name
			fmt.Fprintf(buf, "%s{\n", indent)
			fmt.Fprintf(buf, "%s    AionArena %s = aion_arena_enter();\n", indent, arenaVar)
			g.block(s.Body, indent+"    ", arenaVar, true)
			fmt.Fprintf(buf, "%s    aion_arena_exit(&%s);\n", indent, arenaVar)
			fmt.Fprintf(buf, "%s}\n", indent)
		case *WithStmt:
			fmt.Fprintf(buf, "%s{\n", indent)
			g.push()
			inner := indent + "    "
			prevProj := g.projPtrVars[s.Name]
			isPtr := false
			var elemTy string
			if ie, ok := s.Target.(*IndexExpr); ok && ie.BaseExpr == nil {
				bt := g.lookup(ie.Base, ie.Span)
				if strings.HasPrefix(bt, "slice:") {
					ic, it := g.expr(ie.Index)
					idx := g.val(ic, it, "i64")
					addr := "&" + ie.Base
					if g.mutHandleParams[ie.Base] || g.projPtrVars[ie.Base] {
						addr = ie.Base
					} else if g.byRefVars[ie.Base] {
						addr = "_e->" + ie.Base
					}
					g.flushPre(inner)
					ws := fmt.Sprintf("_ws_%d", g.tempSeq)
					wi := fmt.Sprintf("_wi_%d", g.tempSeq)
					g.tempSeq++
					if s.IsMut {
						fmt.Fprintf(buf, "%s%s %s = %s_cow(%s);\n", inner, cType(bt), ws, cType(bt), addr)
					} else {
						fmt.Fprintf(buf, "%s%s %s = *(%s);\n", inner, cType(bt), ws, addr)
					}
					fmt.Fprintf(buf, "%sint64_t %s = %s;\n", inner, wi, idx)
					fmt.Fprintf(buf, "%sif (%s < 0 || %s >= %s->len) aion_fail(\"slice index out of bounds\");\n", inner, wi, wi, ws)
					elemTy = g.sliceElemValTy(bt)
					fmt.Fprintf(buf, "%s%s* %s = &%s->data[%s];\n", inner, cType(elemTy), s.Name, ws, wi)
					g.flushTemps(inner)
					g.declare(s.Name, elemTy)
					g.projPtrVars[s.Name] = true
					isPtr = true
				}
			}
			if !isPtr {
				if addr, ty, ok := g.lvalueAddr(s.Target); ok {
					g.flushPre(inner)
					fmt.Fprintf(buf, "%s%s* %s = %s;\n", inner, cType(ty), s.Name, addr)
					g.flushTemps(inner)
					g.declare(s.Name, ty)
					g.projPtrVars[s.Name] = true
					isPtr = true
				}
			}
			if !isPtr {
				tc, ty := g.expr(s.Target)
				g.flushPre(inner)
				fmt.Fprintf(buf, "%s%s %s = %s;\n", inner, cType(ty), s.Name, tc)
				if g.isManagedRC(ty) {
					fmt.Fprintf(buf, "%s%s;\n", inner, g.rcInc(s.Name, ty))
					sc := g.scopes[len(g.scopes)-1]
					sc.ownedRC = append(sc.ownedRC, rcTemp{name: s.Name, ty: ty})
				}
				g.flushTemps(inner)
				g.declare(s.Name, ty)
				g.projPtrVars[s.Name] = false
			}
			g.block(s.Body, inner, arena, false)
			sc := g.scopes[len(g.scopes)-1]
			for _, t := range sc.owned {
				fmt.Fprintf(buf, "%saion_rc_dec(%s.data);\n", inner, t)
			}
			for i := len(sc.ownedRC) - 1; i >= 0; i-- {
				rc := sc.ownedRC[i]
				fmt.Fprintf(buf, "%s%s;\n", inner, g.rcDec(rc.name, rc.ty))
			}
			g.scopes = g.scopes[:len(g.scopes)-1]
			if prevProj {
				g.projPtrVars[s.Name] = true
			} else {
				delete(g.projPtrVars, s.Name)
			}
			fmt.Fprintf(buf, "%s}\n", indent)
		case *ExprStmt:
			c, _ := g.expr(s.Expr)
			g.flushPre(indent)
			fmt.Fprintf(buf, "%s(void)(%s);\n", indent, c)
			g.flushTemps(indent)
		}
	}
	if scoped {
		sc := g.scopes[len(g.scopes)-1]
		for _, t := range sc.owned {
			fmt.Fprintf(buf, "%saion_rc_dec(%s.data);\n", indent, t)
		}
		for i := len(sc.ownedRC) - 1; i >= 0; i-- {
			rc := sc.ownedRC[i]
			fmt.Fprintf(buf, "%s%s;\n", indent, g.rcDec(rc.name, rc.ty))
		}
		g.scopes = g.scopes[:len(g.scopes)-1]
	}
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
	fmt.Fprintf(buf, "%s{\n", indent)
	g.push()
	g.flushPre(indent + "    ")
	fmt.Fprintf(buf, "%s    %s %s = %s;\n", indent, cType(st), mv, sc)
	fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcInc(mv, st))
	g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: mv, ty: st})
	g.flushTemps(indent + "    ")

	fmt.Fprintf(buf, "%s    switch (%s.tag) {\n", indent, mv)
	for _, arm := range s.Arms {
		if arm.Wildcard {
			fmt.Fprintf(buf, "%s    default: {\n", indent)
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
			fmt.Fprintf(buf, "%s        %s %s = %s.u.v_%s;\n", indent, cType(bt), arm.Binding, mv, vDecl.Name)
			g.declare(arm.Binding, bt)
			if g.isManagedRC(bt) {
				fmt.Fprintf(buf, "%s        %s;\n", indent, g.rcInc(arm.Binding, bt))
				g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: arm.Binding, ty: bt})
			}
		}
		g.block(arm.Body, indent+"        ", arena, false)
		armScope := g.scopes[len(g.scopes)-1]
		for _, t := range armScope.owned {
			fmt.Fprintf(buf, "%s        aion_rc_dec(%s.data);\n", indent, t)
		}
		for i := len(armScope.ownedRC) - 1; i >= 0; i-- {
			rc := armScope.ownedRC[i]
			fmt.Fprintf(buf, "%s        %s;\n", indent, g.rcDec(rc.name, rc.ty))
		}
		g.scopes = g.scopes[:len(g.scopes)-1]
		fmt.Fprintf(buf, "%s        break;\n%s    }\n", indent, indent)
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

func (g *cgen) isOwned(name string) bool {
	for i := len(g.scopes) - 1; i >= 0; i-- {
		if _, ok := g.scopes[i].vars[name]; ok {
			for _, o := range g.scopes[i].owned {
				if o == name {
					return true
				}
			}
			return false
		}
	}
	return false
}

// ret releases every owned tensor in open scopes (except a returned one),
// exits the active arena, and checks ensures against pre-state snapshots.
func (g *cgen) ret(s *ReturnStmt, indent, arena string) {
	buf := g.buf
	if len(g.fn.RetTypes) > 1 {
		if len(s.Values) == 0 && s.Value != nil {
			ce, ok := s.Value.(*CallExpr)
			if !ok {
				g.fail(s.Span, "multi-return forwarding requires a function call")
				return
			}
			callee, ok := g.funcs[ce.Callee]
			if !ok || len(callee.RetTypes) != len(g.fn.RetTypes) {
				g.fail(s.Span, "multi-return forwarding callee mismatch: %q", ce.Callee)
				return
			}
			argStr := g.args(callee, ce.Args)
			fmt.Fprintf(buf, "%s{\n", indent)
			g.flushPre(indent + "    ")
			fmt.Fprintf(buf, "%s    AionRet_%s _fwd = %s(%s);\n", indent, mangleIdent(callee.Name), cFuncName(callee.Name), argStr)
			fmt.Fprintf(buf, "%s    AionRet_%s _ret;\n", indent, mangleIdent(g.fn.Name))
			for i := range g.fn.RetTypes {
				fmt.Fprintf(buf, "%s    _ret.r%d = _fwd.r%d;\n", indent, i, i)
			}
			g.flushTemps(indent + "    ")
			g.emitDefers(indent + "    ")
			for i := len(g.scopes) - 1; i >= 0; i-- {
				for _, o := range g.scopes[i].owned {
					fmt.Fprintf(buf, "%s    aion_rc_dec(%s.data);\n", indent, o)
				}
				for j := len(g.scopes[i].ownedRC) - 1; j >= 0; j-- {
					rc := g.scopes[i].ownedRC[j]
					fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcDec(rc.name, rc.ty))
				}
			}
			if arena != "" {
				fmt.Fprintf(buf, "%s    aion_arena_exit(&%s);\n", indent, arena)
			}
			fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
			return
		}
		vcs := make([]string, len(s.Values))
		for i, v := range s.Values {
			c, t := g.expr(v)
			vcs[i] = g.coerce(c, t, g.valTy(g.fn.RetTypes[i]))
		}
		fmt.Fprintf(buf, "%s{\n", indent)
		g.flushPre(indent + "    ")
		fmt.Fprintf(buf, "%s    AionRet_%s _ret;\n", indent, mangleIdent(g.fn.Name))
		keep := map[string]bool{}
		for i, rt := range g.fn.RetTypes {
			ti := g.valTy(rt)
			if id, ok := s.Values[i].(*IdentExpr); ok {
				keep[id.Name] = true
			}
			fmt.Fprintf(buf, "%s    _ret.r%d = %s;\n", indent, i, vcs[i])
			if g.isManagedRC(ti) {
				fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcInc(fmt.Sprintf("_ret.r%d", i), ti))
			}
		}
		g.flushTemps(indent + "    ")
		g.emitDefers(indent + "    ")
		for i := len(g.scopes) - 1; i >= 0; i-- {
			for _, o := range g.scopes[i].owned {
				if !keep[o] {
					fmt.Fprintf(buf, "%s    aion_rc_dec(%s.data);\n", indent, o)
				}
			}
			for j := len(g.scopes[i].ownedRC) - 1; j >= 0; j-- {
				rc := g.scopes[i].ownedRC[j]
				fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcDec(rc.name, rc.ty))
			}
		}
		if arena != "" {
			fmt.Fprintf(buf, "%s    aion_arena_exit(&%s);\n", indent, arena)
		}
		fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
		return
	}
	c, t := g.expr(s.Value)
	retTy := g.valTy(g.fn.RetType)
	if g.tape {
		retTy = tapeTy(retTy)
	}
	cv := g.coerce(c, t, retTy)
	fmt.Fprintf(buf, "%s{\n", indent)
	g.flushPre(indent + "    ")
	if g.tape && retTy == "f32" {
		fmt.Fprintf(buf, "%s    int64_t _ret = %s;\n", indent, g.node(c, t))
	} else if strings.HasPrefix(retTy, "tensor:") {
		if t != retTy {
			g.fail(s.Span, "returning %s from a fn declared %s", t, retTy)
		}
		fmt.Fprintf(buf, "%s    %s _ret = %s;\n", indent, cType(retTy), c)
	} else if g.isManagedRC(retTy) {
		fmt.Fprintf(buf, "%s    %s _ret = %s;\n", indent, cType(retTy), cv)
		fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcInc("_ret", retTy))
	} else {
		fmt.Fprintf(buf, "%s    %s _ret = %s;\n", indent, cType(retTy), cv)
	}
	g.flushTemps(indent + "    ")
	g.emitDefers(indent + "    ")
	keep := ""
	if id, ok := s.Value.(*IdentExpr); ok {
		keep = id.Name
	}
	for i := len(g.scopes) - 1; i >= 0; i-- {
		for _, o := range g.scopes[i].owned {
			if o != keep {
				fmt.Fprintf(buf, "%s    aion_rc_dec(%s.data);\n", indent, o)
			}
		}
		for j := len(g.scopes[i].ownedRC) - 1; j >= 0; j-- {
			rc := g.scopes[i].ownedRC[j]
			fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcDec(rc.name, rc.ty))
		}
	}
	if arena != "" {
		fmt.Fprintf(buf, "%s    aion_arena_exit(&%s);\n", indent, arena)
	}
	if g.tape {
		fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
		return
	}
	g.usePre = true
	g.push()
	g.declare("result", retTy)
	for _, ct := range g.fn.Contracts {
		if ct.Kind == "ensures" {
			ec, et := g.expr(ct.Expr)
			fmt.Fprintf(buf, "%s    if (!(%s)) aion_fail(\"postcondition failed in %s (line %d)\");\n", indent, g.val(ec, et, et), g.fn.Name, ct.Span.Line)
		}
	}
	g.scopes = g.scopes[:len(g.scopes)-1]
	g.usePre = false
	fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
}

// coerce converts an expression of type t to want, hoisting an RC fat pointer when boxing to an interface.
func (g *cgen) coerce(c, t, want string) string {
	if strings.HasPrefix(want, "iface:") && t != want {
		iname := strings.TrimPrefix(want, "iface:")
		switch {
		case t == "nil":
			return fmt.Sprintf("((AionIface_%s){0})", iname)
		case strings.HasPrefix(t, "struct:"):
			sn := strings.TrimPrefix(t, "struct:")
			return g.hoistTemp(fmt.Sprintf("aion_iface_%s_from_%s(%s)", iname, sn, c), want)
		case strings.HasPrefix(t, "structptr:"):
			sn := strings.TrimPrefix(t, "structptr:")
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
	if g.tape && t == "f32" {
		c = fmt.Sprintf("aion_t_val(_T, %s)", c)
	}
	if t == "nil" {
		return "NULL"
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
	return fmt.Sprintf("((%s)%s)", cType(want), c)
}

// node converts a value of type t to an AD tape node index (tape mode only).
func (g *cgen) node(c, t string) string {
	if t == "f32" {
		return c
	}
	return fmt.Sprintf("aion_t_const(_T, %s)", g.val(c, t, "f32"))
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

var tapeOps = map[string]string{"+": "add", "-": "sub", "*": "mul", "/": "div"}

func (g *cgen) expr(e Expr) (string, string) {
	switch ex := e.(type) {
	case *IntLitExpr:
		return fmt.Sprintf("%dLL", ex.Val), "i64"
	case *FloatLitExpr:
		return ex.Text, "flit"
	case *BoolLitExpr:
		if ex.Val {
			return "1", "bool"
		}
		return "0", "bool"
	case *NilLitExpr:
		return "NULL", "nil"
	case *StrLitExpr:
		return fmt.Sprintf("aion_str_lit(%s)", strconv.Quote(ex.Val)), "str"
	case *IdentExpr:
		for i := len(g.scopes) - 1; i >= 0; i-- {
			if ty, ok := g.scopes[i].vars[ex.Name]; ok {
				if g.usePre {
					if ex.Name == "result" {
						return "_ret", ty
					}
					return "_pre_" + ex.Name, ty
				}
				if g.byRefVars[ex.Name] {
					return fmt.Sprintf("(*_e->%s)", ex.Name), ty
				}
				if g.mutHandleParams[ex.Name] || g.projPtrVars[ex.Name] {
					return fmt.Sprintf("(*%s)", ex.Name), ty
				}
				return ex.Name, ty
			}
		}
		if fn, ok := g.funcs[ex.Name]; ok {
			fnTy := g.fnValTyOfDecl(fn)
			return fmt.Sprintf("((%s){ aion_fnwrap_%s, NULL, NULL, NULL })", fnCType(fnTy), mangleIdent(fn.Name)), fnTy
		}
		g.fail(ex.Span, "unknown variable %q", ex.Name)
		return "0", "i64"
	case *FnLitExpr:
		cid := g.closID[ex]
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
			for _, capInfo := range ex.Captures {
				src := capInfo.Name
				if g.byRefVars[capInfo.Name] {
					if capInfo.ByRef {
						inits = append(inits, fmt.Sprintf(".%s = _e->%s", capInfo.Name, capInfo.Name))
					} else {
						inits = append(inits, fmt.Sprintf(".%s = (*_e->%s)", capInfo.Name, capInfo.Name))
					}
				} else if capInfo.ByRef {
					inits = append(inits, fmt.Sprintf(".%s = &%s", capInfo.Name, src))
				} else {
					inits = append(inits, fmt.Sprintf(".%s = %s", capInfo.Name, src))
				}
			}
			fmt.Fprintf(&g.stmtPre, "AionClosEnv_%d %s = { %s };\n", cid, envVar, strings.Join(inits, ", "))
			return fmt.Sprintf("((%s){ aion_clos_fn_%d, (void*)&%s, NULL, NULL })", cname, cid, envVar), fnTy
		}
		var cargs []string
		for _, capInfo := range ex.Captures {
			if g.byRefVars[capInfo.Name] {
				cargs = append(cargs, fmt.Sprintf("(*_e->%s)", capInfo.Name))
			} else {
				cargs = append(cargs, capInfo.Name)
			}
		}
		return g.hoistTemp(fmt.Sprintf("aion_clos_new_%d(%s)", cid, strings.Join(cargs, ", ")), fnTy), fnTy
	case *UnaryExpr:
		c, t := g.expr(ex.X)
		if ex.Op == "!" {
			return fmt.Sprintf("(!(%s))", g.val(c, t, t)), "bool"
		}
		if g.tape && t == "f32" {
			return fmt.Sprintf("aion_t_neg(_T, %s)", c), "f32"
		}
		switch t {
		case "i8", "i16", "i32", "i64":
			return fmt.Sprintf("aion_neg_%s(%s)", t, g.val(c, t, t)), t
		}
		return fmt.Sprintf("(-%s)", c), t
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
		xc, xt := g.expr(ex.X)
		if strings.HasPrefix(xt, "structptr:") {
			sn := strings.TrimPrefix(xt, "structptr:")
			return fmt.Sprintf("(%s->%s)", xc, ex.Field), g.fieldValTy(sn, ex.Field)
		}
		if strings.HasPrefix(xt, "ref:") {
			sn := strings.TrimPrefix(xt, "ref:")
			if id, ok := ex.X.(*IdentExpr); ok && g.curMutRefParams[id.Name] {
				return fmt.Sprintf("(%s->%s)", xc, ex.Field), g.fieldValTy(sn, ex.Field)
			}
			return fmt.Sprintf("(((AionStruct_%s*)aion_ref_rd(%s))->%s)", sn, xc, ex.Field), g.fieldValTy(sn, ex.Field)
		}
		if strings.HasPrefix(xt, "struct:") {
			sn := strings.TrimPrefix(xt, "struct:")
			return fmt.Sprintf("(%s.%s)", xc, ex.Field), g.fieldValTy(sn, ex.Field)
		}
		g.fail(ex.Span, "field access %q on non-struct type %q", ex.Field, xt)
		return "0", "i64"
	case *SliceExpr:
		bt := g.lookup(ex.Base, ex.Span)
		bref := g.varRef(ex.Base)
		lo := "0LL"
		if ex.Lo != nil {
			lc, lt := g.expr(ex.Lo)
			lo = g.val(lc, lt, "i64")
		}
		hi := ""
		if ex.Hi != nil {
			hc, ht := g.expr(ex.Hi)
			hi = g.val(hc, ht, "i64")
		} else if bt == "str" {
			hi = fmt.Sprintf("((%s).len)", bref)
		} else {
			hi = fmt.Sprintf("((%s)->len)", bref)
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
			inits = append(inits, fmt.Sprintf(".%s = %s", fname, g.coerce(vc, vt, ft)))
		}
		for _, fld := range sd.Fields {
			if !provided[fld.Name] && g.valTy(fld.Type) == "str" {
				inits = append(inits, fmt.Sprintf(".%s = aion_str_lit(\"\")", fld.Name))
			}
		}
		if len(inits) == 0 {
			return fmt.Sprintf("(AionStruct_%s){0}", ex.TypeName), "struct:" + ex.TypeName
		}
		return fmt.Sprintf("(AionStruct_%s){%s}", ex.TypeName, strings.Join(inits, ", ")), "struct:" + ex.TypeName
	case *IndexExpr:
		var bc, bt string
		if ex.BaseExpr != nil {
			bc, bt = g.expr(ex.BaseExpr)
		} else {
			bc = g.varRef(ex.Base)
			bt = g.lookup(ex.Base, ex.Span)
		}
		if bt == "str" {
			ic, it := g.expr(ex.Index)
			return fmt.Sprintf("aion_str_byte(%s, %s)", bc, g.val(ic, it, "i64")), "i64"
		}
		if strings.HasPrefix(bt, "slice:") {
			ic, it := g.expr(ex.Index)
			idx := g.val(ic, it, "i64")
			if bt == "slice:u8" {
				return fmt.Sprintf("((int64_t)AionSliceU8_get(%s, %s))", bc, idx), "i64"
			}
			return fmt.Sprintf("%s_get(%s, %s)", cType(bt), bc, idx), g.sliceElemValTy(bt)
		}
		v := fmt.Sprintf("%s.data[%s]", ex.Base, g.flatIndex(ex.Base, ex.Index, ex.Rest))
		if bt == "tensor:i32" {
			return fmt.Sprintf("((int64_t)%s)", v), "i64"
		}
		if bt == "tensor:bf16" {
			v = fmt.Sprintf("aion_bf16_to_f32(%s)", v)
		}
		if g.tape && bt != "tensor:node" {
			return fmt.Sprintf("aion_t_const(_T, %s)", v), "f32"
		}
		return v, "f32"
	case *BinaryExpr:
		if ex.Op == "&&" || ex.Op == "||" {
			lc, _ := g.expr(ex.Left)
			savedPre := g.stmtPre.String()
			g.stmtPre.Reset()
			savedTemps := g.stmtTemps
			g.stmtTemps = nil
			rc, _ := g.expr(ex.Right)
			rhsPre := g.stmtPre.String()
			rhsTemps := g.stmtTemps
			g.stmtPre.Reset()
			g.stmtPre.WriteString(savedPre)
			g.stmtTemps = savedTemps
			if rhsPre != "" || len(rhsTemps) > 0 {
				var sb strings.Builder
				sb.WriteString("({ ")
				sb.WriteString(rhsPre)
				g.tempSeq++
				rv := fmt.Sprintf("_sc_%d", g.tempSeq)
				fmt.Fprintf(&sb, "int %s = ((%s) != 0); ", rv, rc)
				for i := len(rhsTemps) - 1; i >= 0; i-- {
					fmt.Fprintf(&sb, "%s; ", g.rcDec(rhsTemps[i].name, rhsTemps[i].ty))
				}
				fmt.Fprintf(&sb, "%s; })", rv)
				rc = sb.String()
			}
			return fmt.Sprintf("((%s) %s (%s))", lc, ex.Op, rc), "bool"
		}
		lc, lt := g.expr(ex.Left)
		rc, rt := g.expr(ex.Right)
		if (lt == "nil" || rt == "nil") && (ex.Op == "==" || ex.Op == "!=") {
			return fmt.Sprintf("((%s) %s (%s))", lc, ex.Op, rc), "bool"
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
		ty := unify(lt, rt)
		switch ex.Op {
		case "+", "-", "*", "/", "%":
			if g.tape && ty == "f32" {
				op, ok := tapeOps[ex.Op]
				if !ok {
					g.fail(ex.Span, "operator %s is not differentiable", ex.Op)
				}
				return fmt.Sprintf("aion_t_%s(_T, %s, %s)", op, g.node(lc, lt), g.node(rc, rt)), "f32"
			}
			if ty == "flit" {
				return fmt.Sprintf("(%s %s %s)", lc, ex.Op, rc), "flit"
			}
			switch ty {
			case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
				opName := map[string]string{"+": "add", "-": "sub", "*": "mul", "/": "div", "%": "mod"}[ex.Op]
				return fmt.Sprintf("aion_%s_%s(%s, %s)", opName, ty, g.val(lc, lt, ty), g.val(rc, rt, ty)), ty
			}
			return fmt.Sprintf("(%s %s %s)", g.val(lc, lt, ty), ex.Op, g.val(rc, rt, ty)), ty
		case "&", "|", "^", "<<", ">>":
			return fmt.Sprintf("(%s %s %s)", g.val(lc, lt, "i64"), ex.Op, g.val(rc, rt, "i64")), "i64"
		case "&&", "||":
			return fmt.Sprintf("(%s %s %s)", g.val(lc, lt, lt), ex.Op, g.val(rc, rt, rt)), "bool"
		default:
			if ty == "flit" {
				ty = "f64"
			}
			return fmt.Sprintf("(%s %s %s)", g.val(lc, lt, ty), ex.Op, g.val(rc, rt, ty)), "bool"
		}
	case *CallExpr:
		return g.call(ex)
	}
	return "0", "i64"
}

func (g *cgen) call(ex *CallExpr) (string, string) {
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
		st := "slice:" + dt
		if strings.HasPrefix(dt, "Ref:") {
			st = "slice:ref:" + strings.TrimPrefix(dt, "Ref:")
		}
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("%s_new(%s)", cType(st), g.val(c, t, "i64")), st), st
	}
	if strings.HasPrefix(ex.Callee, "make_map:") {
		mt := "map:" + strings.TrimPrefix(ex.Callee, "make_map:")
		return g.hoistTemp(fmt.Sprintf("%s_new()", cType(mt)), mt), mt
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
		if g.tape {
			return fmt.Sprintf("aion_t_%s(_T, %s)", ex.Callee, g.node(c, t)), "f32"
		}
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
		if g.tape {
			return fmt.Sprintf("aion_t_%s(_T, %s)", ex.Callee, g.node(c, t)), "f32"
		}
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
		if g.tape {
			return fmt.Sprintf("aion_t_pow(_T, %s, %s)", g.node(ac, at), g.node(bc, bt)), "f32"
		}
		if at == "f64" || bt == "f64" {
			return fmt.Sprintf("pow(%s, %s)", g.val(ac, at, "f64"), g.val(bc, bt, "f64")), "f64"
		}
		return fmt.Sprintf("powf(%s, %s)", g.val(ac, at, "f32"), g.val(bc, bt, "f32")), "f32"
	case "f32":
		c, t := unary()
		if g.tape {
			return g.node(c, t), "f32"
		}
		return g.val(c, t, "f32"), "f32"
	case "f64", "i64", "i8", "i16", "i32", "u8", "u16", "u32", "u64":
		c, t := unary()
		return g.val(c, t, ex.Callee), ex.Callee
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
	case "tensor_f32":
		var vals []string
		for i := range ex.Args {
			c, t := argv(i)
			vals = append(vals, g.val(c, t, "f32"))
		}
		return fmt.Sprintf("aion_tensor_from_f32(%d, (const float[]){%s})", len(vals), strings.Join(vals, ", ")), "tensor:f32"
	case "tensor_zeros_f32":
		var dims []string
		for i := range ex.Args {
			c, t := argv(i)
			dims = append(dims, g.val(c, t, "i64"))
		}
		shape := fmt.Sprintf("%d, (const int64_t[]){%s}", len(dims), strings.Join(dims, ", "))
		if g.tape {
			return fmt.Sprintf("aion_tensor_zeros_node_s(_T, %s)", shape), "tensor:node"
		}
		return fmt.Sprintf("aion_tensor_zeros_f32_s(%s)", shape), "tensor:f32"
	case "matmul_f32":
		if len(ex.Args) != 5 {
			g.fail(ex.Span, "matmul_f32 expects 5 arguments")
			return "0", "tensor:f32"
		}
		var av []string
		for i := range ex.Args {
			c, t := argv(i)
			if i >= 2 {
				c = g.val(c, t, "i64")
			}
			if g.tape && i < 2 && t != "tensor:node" {
				g.fail(ex.Span, "grad_x: matmul_f32 operands must be f32 tensors")
			}
			av = append(av, c)
		}
		if g.tape {
			return fmt.Sprintf("aion_t_matmul(_T, %s)", strings.Join(av, ", ")), "tensor:node"
		}
		return fmt.Sprintf("aion_matmul_f32(%s)", strings.Join(av, ", ")), "tensor:f32"
	case "tensor_save_f32", "tensor_load_f32":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "%s expects (path, tensor|len)", ex.Callee)
			return "0", "i64"
		}
		p, _ := argv(0)
		c, t := argv(1)
		if ex.Callee == "tensor_save_f32" {
			return fmt.Sprintf("aion_tensor_save_f32((%s).data, %s)", p, c), "i64"
		}
		return fmt.Sprintf("aion_tensor_load_f32((%s).data, %s)", p, g.val(c, t, "i64")), "tensor:f32"
	case "tensor_to_bf16", "tensor_to_f32":
		c, _ := unary()
		return fmt.Sprintf("aion_%s(%s)", ex.Callee, c), "tensor:" + strings.TrimPrefix(ex.Callee, "tensor_to_")
	case "tensor_save_bf16":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "tensor_save_bf16 expects (path, tensor)")
			return "0", "i64"
		}
		p, _ := argv(0)
		c, _ := argv(1)
		return fmt.Sprintf("aion_tensor_save_bf16((%s).data, %s)", p, c), "i64"
	case "print_tensor":
		c, t := unary()
		if t == "tensor:i32" {
			return fmt.Sprintf("aion_print_tensor_i32(%s)", c), "i64"
		}
		return fmt.Sprintf("aion_print_tensor_f32(%s)", c), "i64"
	case "args_len":
		return "aion_args_len()", "i64"
	case "args_get":
		c, t := unary()
		return fmt.Sprintf("aion_str_lit(aion_args_get(%s))", g.val(c, t, "i64")), "str"
	case "str_eq":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "str_eq expects 2 arguments")
			return "0", "i64"
		}
		ac, _ := argv(0)
		bc, _ := argv(1)
		return fmt.Sprintf("aion_str_eq_s(%s, %s)", ac, bc), "i64"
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
			return fmt.Sprintf("(%s)->len", c), "i64"
		case strings.HasPrefix(t, "tensor:"):
			return fmt.Sprintf("(%s).len", c), "i64"
		default:
			g.fail(ex.Span, "len() unsupported on type %q", t)
			return "0LL", "i64"
		}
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
			return "0LL", "i64"
		}
		pc, _ := argv(0)
		mc, _ := argv(1)
		sigc, _ := argv(2)
		return fmt.Sprintf("aion_ed25519_verify(%s, %s, %s)", pc, mc, sigc), "i64"
	case "make_map_str_i64":
		return g.hoistTemp("AionMapStrI64_new()", "map:str:i64"), "map:str:i64"
	case "make_map_str_str":
		return g.hoistTemp("AionMapStrStr_new()", "map:str:str"), "map:str:str"
	case "map_set":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "map_set expects (mut map, key, val)")
			return "0LL", "i64"
		}
		var mc, mt string
		if addr, ty, ok := g.lvalueAddr(ex.Args[0].Expr); ok && strings.HasPrefix(ty, "map:") {
			mt = ty
			mc = fmt.Sprintf("%s_cow(%s)", cType(mt), addr)
		} else {
			mc, mt = argv(0)
		}
		kc, kct := argv(1)
		vc, vct := argv(2)
		if !strings.HasPrefix(mt, "map:") {
			g.fail(ex.Span, "map_set unsupported on %q", mt)
			return "0LL", "i64"
		}
		kt, vt := g.mapKeyValTy(mt)
		return fmt.Sprintf("%s_set(%s, %s, %s)", cType(mt), mc, g.val(kc, kct, kt), g.coerce(vc, vct, vt)), "i64"
	case "map_get":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "map_get expects (map, key)")
			return "0LL", "i64"
		}
		mc, mt := argv(0)
		kc, kct := argv(1)
		if !strings.HasPrefix(mt, "map:") {
			g.fail(ex.Span, "map_get unsupported on %q", mt)
			return "0LL", "i64"
		}
		kt, vt := g.mapKeyValTy(mt)
		return fmt.Sprintf("%s_get(%s, %s)", cType(mt), mc, g.val(kc, kct, kt)), vt
	case "map_has":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "map_has expects (map, key)")
			return "0LL", "i64"
		}
		mc, mt := argv(0)
		kc, kct := argv(1)
		kt, _ := g.mapKeyValTy(mt)
		return fmt.Sprintf("%s_has(%s, %s)", cType(mt), mc, g.val(kc, kct, kt)), "i64"
	case "map_del":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "map_del expects (mut map, key)")
			return "0LL", "i64"
		}
		var mc, mt string
		if addr, ty, ok := g.lvalueAddr(ex.Args[0].Expr); ok && strings.HasPrefix(ty, "map:") {
			mt = ty
			mc = fmt.Sprintf("%s_cow(%s)", cType(mt), addr)
		} else {
			mc, mt = argv(0)
		}
		kc, kct := argv(1)
		kt, _ := g.mapKeyValTy(mt)
		return fmt.Sprintf("%s_del(%s, %s)", cType(mt), mc, g.val(kc, kct, kt)), "i64"
	case "map_keys":
		mc, mt := unary()
		kt, _ := g.mapKeyValTy(mt)
		kslice := "slice:str"
		if kt == "i64" {
			kslice = "slice:i64"
		}
		return g.hoistTemp(fmt.Sprintf("%s_keys(%s)", cType(mt), mc), kslice), kslice
	case "flush_stdout":
		return "aion_flush_stdout()", "i64"
	case "tcp_listen":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_listen(%s)", g.val(c, t, "i64")), "i64"
	case "tcp_port":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_port(%s)", g.val(c, t, "i64")), "i64"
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
	case "tcp_connect":
		hc, _ := argv(0)
		pc, pt := argv(1)
		return fmt.Sprintf("aion_tcp_connect(%s, %s)", hc, g.val(pc, pt, "i64")), "i64"
	case "tcp_set_timeout":
		fc, ft := argv(0)
		mc, mt := argv(1)
		return fmt.Sprintf("aion_tcp_set_timeout(%s, %s)", g.val(fc, ft, "i64"), g.val(mc, mt, "i64")), "i64"
	case "tcp_accept_timeout":
		fc, ft := argv(0)
		mc, mt := argv(1)
		return fmt.Sprintf("aion_tcp_accept_timeout(%s, %s)", g.val(fc, ft, "i64"), g.val(mc, mt, "i64")), "i64"
	case "proof_assert":
		return "0LL", "i64"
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
	case "chan_close":
		c, t := unary()
		return fmt.Sprintf("aion_chan_close(%s)", g.val(c, t, "i64")), "i64"
	case "chan_free":
		c, t := unary()
		return fmt.Sprintf("aion_chan_free(%s)", g.val(c, t, "i64")), "i64"
	case "thread_spawn":
		fc, ft := argv(0)
		g.tempSeq++
		tmp := fmt.Sprintf("_thr_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(ft), tmp, fc)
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
		return fmt.Sprintf("aion_file_exists(%s)", c), "i64"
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
		var sc, st string
		if addr, ty, ok := g.lvalueAddr(ex.Args[0].Expr); ok && strings.HasPrefix(ty, "slice:") {
			st = ty
			sc = fmt.Sprintf("%s_cow(%s)", cType(st), addr)
		} else {
			sc, st = argv(0)
		}
		vc, vt := argv(1)
		if !strings.HasPrefix(st, "slice:") {
			g.fail(ex.Span, "push expects a slice, got %q", st)
			return "0LL", "i64"
		}
		if st == "slice:u8" {
			return fmt.Sprintf("AionSliceU8_push(%s, (uint8_t)%s)", sc, g.val(vc, vt, "i64")), "i64"
		}
		et := g.sliceElemValTy(st)
		return fmt.Sprintf("%s_push(%s, %s)", cType(st), sc, g.coerce(vc, vt, et)), "i64"
	case "append":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "append expects (slice, val)")
			return "NULL", "slice:i64"
		}
		sc, st := argv(0)
		vc, vt := argv(1)
		if !strings.HasPrefix(st, "slice:") {
			g.fail(ex.Span, "append expects a slice, got %q", st)
			return "NULL", "slice:i64"
		}
		if st == "slice:u8" {
			return g.hoistTemp(fmt.Sprintf("AionSliceU8_append(%s, (uint8_t)%s)", sc, g.val(vc, vt, "i64")), st), st
		}
		et := g.sliceElemValTy(st)
		return g.hoistTemp(fmt.Sprintf("%s_append(%s, %s)", cType(st), sc, g.coerce(vc, vt, et)), st), st
	case "wrap_add", "wrap_sub", "wrap_mul":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "%s expects 2 arguments", ex.Callee)
			return "0LL", "i64"
		}
		ac, at := argv(0)
		bc, bt := argv(1)
		return fmt.Sprintf("aion_%s_i64(%s, %s)", ex.Callee, g.val(ac, at, "i64"), g.val(bc, bt, "i64")), "i64"
	case "assert":
		if len(ex.Args) == 1 {
			cc, _ := g.expr(ex.Args[0].Expr)
			return fmt.Sprintf("((%s) ? 0LL : (aion_fail(\"assertion failed at line %d\"), 0LL))", cc, ex.Span.Line), "i64"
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
		return fmt.Sprintf("aion_print_str((%s).data)", c), "i64"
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
			return "0", "tensor:i32"
		}
		p, _ := argv(0)
		oc, ot := argv(1)
		nc, nt := argv(2)
		return fmt.Sprintf("aion_file_read_bytes((%s).data, %s, %s)", p, g.val(oc, ot, "i64"), g.val(nc, nt, "i64")), "tensor:i32"
	case "tensor_zeros_i32":
		var dims []string
		for i := range ex.Args {
			c, t := argv(i)
			dims = append(dims, g.val(c, t, "i64"))
		}
		return fmt.Sprintf("aion_tensor_zeros_i32_s(%d, (const int64_t[]){%s})", len(dims), strings.Join(dims, ", ")), "tensor:i32"
	case "shard_len_u16":
		c, _ := unary()
		return fmt.Sprintf("aion_shard_len_u16((%s).data)", c), "i64"
	case "shard_load_u16":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "shard_load_u16 expects (path, offset, count)")
			return "0", "tensor:i32"
		}
		p, _ := argv(0)
		oc, ot := argv(1)
		nc, nt := argv(2)
		return fmt.Sprintf("aion_shard_load_u16((%s).data, %s, %s)", p, g.val(oc, ot, "i64"), g.val(nc, nt, "i64")), "tensor:i32"
	case "safetensors_load_f32":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "safetensors_load_f32 expects (path, name)")
			return "0", "tensor:f32"
		}
		p, _ := argv(0)
		n, _ := argv(1)
		return fmt.Sprintf("aion_safetensors_load_f32((%s).data, (%s).data)", p, n), "tensor:f32"
	case "safetensors_save":
		if len(ex.Args) < 3 || len(ex.Args)%2 == 0 {
			g.fail(ex.Span, "safetensors_save expects (path, name0, t0, name1, t1, ...)")
			return "0", "i64"
		}
		p, _ := argv(0)
		var ents []string
		for i := 1; i < len(ex.Args); i += 2 {
			n, _ := argv(i)
			c, t := argv(i + 1)
			if t != "tensor:f32" && t != "tensor:bf16" {
				g.fail(ex.Args[i+1].Span, "safetensors_save: %s is not an f32/bf16 tensor", t)
			}
			bf := 0
			if t == "tensor:bf16" {
				bf = 1
			}
			ents = append(ents, fmt.Sprintf("{(%s).data, %d, %s.data, %s.len, %s.rank, %s.shape}", n, bf, c, c, c, c))
		}
		return fmt.Sprintf("aion_safetensors_save((%s).data, %d, (const AionStEntry[]){%s})", p, len(ents), strings.Join(ents, ", ")), "i64"
	case "grad_x":
		target := g.funcs[ex.Args[0].Expr.(*IdentExpr).Name]
		return fmt.Sprintf("aion_grad_x_%s(%s)", mangleIdent(target.Name), g.args(target, ex.Args[1:])), valTy(target.Params[0].Type)
	case "value_and_grads":
		target := g.funcs[ex.Args[0].Expr.(*IdentExpr).Name]
		nWrt := int(ex.Args[1].Expr.(*IntLitExpr).Val)
		nP := len(target.Params)
		inArgs := g.args(target, ex.Args[2:2+nP])
		var gArgs []string
		for i := 0; i < nWrt; i++ {
			gc, _ := g.expr(ex.Args[2+nP+i].Expr)
			gArgs = append(gArgs, gc)
		}
		all := inArgs
		if all != "" && len(gArgs) > 0 {
			all += ", " + strings.Join(gArgs, ", ")
		} else if len(gArgs) > 0 {
			all = strings.Join(gArgs, ", ")
		}
		return fmt.Sprintf("%s(%s)", vjpFuncName(vjpKey{fn: target.Name, nWrt: nWrt}), all), "f32"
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
					callExpr := fmt.Sprintf("aion_enum_%s_make_%s(%s)", ed.Name, v.Name, g.coerce(vc, vt, pt))
					return g.hoistTemp(callExpr, et), et
				}
			}
		}
		// Dynamic dispatch on structural interface variable `s.method(args...)`
		if _, isFn := g.funcs[ex.Callee]; !isFn {
			for si := len(g.scopes) - 1; si >= 0; si-- {
				if ty, ok := g.scopes[si].vars[recvName]; ok {
					if strings.HasPrefix(ty, "cap:") {
						return g.emitCapCall(recvName, ty, methName, ex.Args, ex.Span)
					}
					if strings.HasPrefix(ty, "iface:") {
						iname := strings.TrimPrefix(ty, "iface:")
						if iface, ok2 := g.ifaces[iname]; ok2 {
							for _, im := range iface.Methods {
								if im.Name == methName {
									margs := []string{recvName + ".self"}
									for ai, a := range ex.Args {
										ac, at := g.expr(a.Expr)
										margs = append(margs, g.coerce(ac, at, g.valTy(im.Params[ai].Type)))
									}
									retTy := g.valTy(im.RetType)
									callStr := fmt.Sprintf("%s.vt->m_%s(%s)", recvName, methName, strings.Join(margs, ", "))
									if g.isManagedRC(retTy) {
										return g.hoistTemp(callStr, retTy), retTy
									}
									return callStr, retTy
								}
							}
						}
					}
					break
				}
			}
		}
	}
	fn, ok := g.funcs[ex.Callee]
	if !ok {
		// Check if calling a first-class function value variable `f(args...)`
		for si := len(g.scopes) - 1; si >= 0; si-- {
			if fty, exists := g.scopes[si].vars[ex.Callee]; exists && strings.HasPrefix(fty, "fn:") {
				ptys, rty := parseFnSig(fty)
				fvar := ex.Callee
				if g.byRefVars[ex.Callee] {
					fvar = fmt.Sprintf("(*_e->%s)", ex.Callee)
				}
				cargs := []string{fvar + ".env"}
				for ai, a := range ex.Args {
					ac, at := g.expr(a.Expr)
					want := at
					if ai < len(ptys) {
						want = ptys[ai]
					}
					cargs = append(cargs, g.coerce(ac, at, want))
				}
				callStr := fmt.Sprintf("%s.fn(%s)", fvar, strings.Join(cargs, ", "))
				if g.isManagedRC(rty) {
					return g.hoistTemp(callStr, rty), rty
				}
				return callStr, rty
			}
		}
		g.fail(ex.Span, "unknown function %q", ex.Callee)
		return "0", "i64"
	}
	if g.tape {
		if fn.ExternABI != "" {
			g.fail(ex.Span, "grad_x cannot differentiate through extern fn %q", ex.Callee)
		}
		var av []string
		for i, a := range ex.Args {
			c, t := g.expr(a.Expr)
			switch pt := tapeTy(valTy(fn.Params[i].Type)); {
			case pt == "f32":
				av = append(av, g.node(c, t))
			case strings.HasPrefix(pt, "tensor:"):
				if t != pt {
					g.fail(a.Span, "grad_x: %s argument to %s must be a %s", t, fn.Name, pt)
				}
				av = append(av, c)
			default:
				av = append(av, g.val(c, t, pt))
			}
		}
		rt := tapeTy(valTy(fn.RetType))
		return fmt.Sprintf("aion_tp_%s(_T, %s)", strings.ReplaceAll(fn.Name, ".", "__"), strings.Join(av, ", ")), rt
	}
	name := cFuncName(fn.Name)
	if fn.ExternABI == "C" {
		name = fn.Name
	}
	retTy := g.valTy(fn.RetType)
	if fn.ExternABI == "" && len(ex.Args) == len(fn.Params) {
		hasRef := false
		for _, p := range fn.Params {
			if strings.HasPrefix(g.paramValTy(p), "ref:") {
				hasRef = true
				break
			}
		}
		if hasRef {
			return g.callWithRefExclusivity(fn, name, ex.Args, retTy)
		}
	}
	callStr := fmt.Sprintf("%s(%s)", name, g.args(fn, ex.Args))
	if g.isManagedRC(retTy) {
		return g.hoistTemp(callStr, retTy), retTy
	}
	return callStr, retTy
}

// callWithRefExclusivity enforces runtime exclusivity on Ref[T] arguments
// using a self-contained statement expression so short-circuit `&&`/`||` and loop conditions are preserved.
func (g *cgen) callWithRefExclusivity(fn *FnDecl, name string, args []CallArg, retTy string) (string, string) {
	type refArgInfo struct {
		tmpVar     string
		isMut      bool
		isReborrow bool
		downgraded string
	}
	var body bytes.Buffer
	body.WriteString("({ ")
	var cargs []string
	var refs []refArgInfo
	for i, a := range args {
		pt := g.paramValTy(fn.Params[i])
		if isMutHandleParam(fn.Params[i], pt) {
			if addr, _, ok := g.lvalueAddr(a.Expr); ok {
				cargs = append(cargs, addr)
				continue
			}
		}
		c, t := g.expr(a.Expr)
		if strings.HasPrefix(pt, "ref:") {
			tv := fmt.Sprintf("_rb%d", g.tempSeq)
			g.tempSeq++
			val := g.coerce(c, t, pt)
			fmt.Fprintf(&body, "%s %s = %s; ", cType(pt), tv, val)
			isMut := fn.Params[i].Mode == ModeMut
			isReb := false
			if id, ok := a.Expr.(*IdentExpr); ok && g.curMutRefParams[id.Name] {
				isReb = true
			}
			refs = append(refs, refArgInfo{tmpVar: tv, isMut: isMut, isReborrow: isReb})
			cargs = append(cargs, tv)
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
			if i == j {
				continue
			}
			fmt.Fprintf(&body, "if (%s != NULL && (void*)%s == (void*)%s) aion_fail(\"exclusivity violation: aliased Ref[T] in call to %s\"); ",
				refs[i].tmpVar, refs[i].tmpVar, refs[j].tmpVar, fn.Name)
		}
	}
	// 2. Acquire borrow_state locks before call (supports reborrow & downgrade reborrow).
	for i := range refs {
		r := &refs[i]
		if r.isMut {
			if !r.isReborrow {
				fmt.Fprintf(&body, "aion_ref_borrow_mut(%s); ", r.tmpVar)
			}
		} else if r.isReborrow {
			dw := fmt.Sprintf("_rdw%d", g.tempSeq)
			g.tempSeq++
			r.downgraded = dw
			fmt.Fprintf(&body, "int %s = aion_ref_downgrade_or_read(%s); ", dw, r.tmpVar)
		} else {
			fmt.Fprintf(&body, "(void)aion_ref_rd(%s); ", r.tmpVar)
		}
	}
	// 3. Invoke callee and capture result before releasing locks immediately on return.
	callExpr := fmt.Sprintf("%s(%s)", name, strings.Join(cargs, ", "))
	resVar := ""
	if retTy != "void" && retTy != "" {
		resVar = fmt.Sprintf("_rr%d", g.tempSeq)
		g.tempSeq++
		fmt.Fprintf(&body, "%s %s = %s; ", cType(retTy), resVar, callExpr)
	} else {
		fmt.Fprintf(&body, "%s; ", callExpr)
	}
	// 4. Release borrow_state locks in reverse order immediately after the call returns.
	for i := len(refs) - 1; i >= 0; i-- {
		r := refs[i]
		if r.isMut {
			if !r.isReborrow {
				fmt.Fprintf(&body, "aion_ref_release_mut(%s); ", r.tmpVar)
			}
		} else if r.isReborrow {
			fmt.Fprintf(&body, "aion_ref_undowngrade_or_release(%s, %s); ", r.tmpVar, r.downgraded)
		}
	}
	if resVar == "" {
		body.WriteString("0LL; })")
		return body.String(), "i64"
	}
	fmt.Fprintf(&body, "%s; })", resVar)
	exprStr := body.String()
	if g.isManagedRC(retTy) {
		return g.hoistTemp(exprStr, retTy), retTy
	}
	return exprStr, retTy
}

// flatIndex renders the row-major flat offset of base[first, rest...].
func (g *cgen) flatIndex(base string, first Expr, rest []Expr) string {
	c, t := g.expr(first)
	idx := g.val(c, t, "i64")
	for k, e := range rest {
		c, t := g.expr(e)
		idx = fmt.Sprintf("(%s * %s.shape[%d] + %s)", idx, base, k+1, g.val(c, t, "i64"))
	}
	return idx
}

func (g *cgen) varRef(name string) string {
	if g.byRefVars[name] {
		return fmt.Sprintf("(*_e->%s)", name)
	}
	if g.mutHandleParams[name] || g.projPtrVars[name] {
		return fmt.Sprintf("(*%s)", name)
	}
	return name
}

// lvalueAddr returns the C pointer address (`T*`) of an addressable variable or field
// for CoW slice/map mutation or `mut` parameter forwarding.
func (g *cgen) lvalueAddr(e Expr) (string, string, bool) {
	switch ex := e.(type) {
	case *IdentExpr:
		for i := len(g.scopes) - 1; i >= 0; i-- {
			if ty, ok := g.scopes[i].vars[ex.Name]; ok {
				if g.mutHandleParams[ex.Name] || g.projPtrVars[ex.Name] {
					return ex.Name, ty, true
				}
				if g.byRefVars[ex.Name] {
					return "_e->" + ex.Name, ty, true
				}
				return "&" + ex.Name, ty, true
			}
		}
	case *FieldExpr:
		xc, xt := g.expr(ex.X)
		switch {
		case strings.HasPrefix(xt, "structptr:"):
			sn := strings.TrimPrefix(xt, "structptr:")
			return fmt.Sprintf("&(%s->%s)", xc, ex.Field), g.fieldValTy(sn, ex.Field), true
		case strings.HasPrefix(xt, "ref:"):
			sn := strings.TrimPrefix(xt, "ref:")
			if id, ok := ex.X.(*IdentExpr); ok && g.curMutRefParams[id.Name] {
				return fmt.Sprintf("&(%s->%s)", xc, ex.Field), g.fieldValTy(sn, ex.Field), true
			}
			return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_rd(%s))->%s)", sn, xc, ex.Field), g.fieldValTy(sn, ex.Field), true
		case strings.HasPrefix(xt, "struct:"):
			sn := strings.TrimPrefix(xt, "struct:")
			return fmt.Sprintf("&(%s.%s)", xc, ex.Field), g.fieldValTy(sn, ex.Field), true
		}
	}
	return "", "", false
}

func (g *cgen) argOne(p Param, c, t, pt string) string {
	switch {
	case strings.HasPrefix(pt, "tensor:"):
		return c
	case strings.HasPrefix(pt, "structptr:"):
		if strings.HasPrefix(t, "structptr:") || strings.HasPrefix(t, "ref:") {
			return c
		}
		return "&" + c
	case strings.HasPrefix(pt, "struct:"):
		if strings.HasPrefix(t, "structptr:") || strings.HasPrefix(t, "ref:") {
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
		pt := g.paramValTy(fn.Params[i])
		if isMutHandleParam(fn.Params[i], pt) {
			if addr, _, ok := g.lvalueAddr(a.Expr); ok {
				out = append(out, addr)
				continue
			}
		}
		c, t := g.expr(a.Expr)
		out = append(out, g.argOne(fn.Params[i], c, t, pt))
	}
	return strings.Join(out, ", ")
}
