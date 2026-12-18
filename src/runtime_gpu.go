package main

// C11 + Apple Accelerate / Metal-hookable runtime for the first-class `GPU` capability ticket.
// When compiled with `-DAION_USE_ACCELERATE=1 -framework Accelerate` on macOS, `sgemm` and
// `sgemm_nt` dispatch directly to Apple AMX/Accelerate `cblas_sgemm`.
// When compiled with `-DAION_USE_METAL=1` (M75 `--target=metal`), Metal GPU dispatch hooks
// (`aion_metal_is_available`, `aion_metal_sgemm_nt`, etc.) take precedence with clean fallback.
const aionCGPURuntime = `
#ifdef AION_USE_ACCELERATE
#define ACCELERATE_NEW_LAPACK 1
#include <Accelerate/Accelerate.h>
#ifdef I
#undef I
#endif
#endif
#ifdef __APPLE__
#include <dispatch/dispatch.h>
#endif

static inline void aion_gpu_par_for(size_t n, int parallel, void* ctx, void (*fn)(void*, size_t)) {
#ifdef __APPLE__
    if (parallel) {
        dispatch_apply_f(n, dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ctx, fn);
        return;
    }
#else
    (void)parallel;
#endif
    for (size_t i = 0; i < n; i++) fn(ctx, i);
}

typedef struct { int64_t _token; } AionCapGPU;

static inline AionCapGPU aion_cap_os_gpu(AionCapOS os) {
    aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket");
    return (AionCapGPU){1};
}

#ifdef AION_USE_METAL
extern int64_t aion_metal_is_available(void);
extern int64_t aion_metal_sgemm(int64_t m, int64_t n, int64_t k, const float* a, const float* b, float* c, int trans_b);
extern int64_t aion_metal_bf16_matvec(int64_t rows, int64_t cols, const float* x, const uint8_t* w_bf16, float* out);
extern int64_t aion_metal_q8_0_matvec(int64_t rows, int64_t cols, const float* x, const uint8_t* qdata, float* out);
extern int64_t aion_metal_q8_0_matmul(int64_t m, int64_t rows, int64_t cols, const float* x, const uint8_t* qdata, float* out);
extern int64_t aion_metal_q4_0_matvec(int64_t rows, int64_t cols, const float* x, const uint8_t* qdata, float* out);
extern int64_t aion_metal_adamw_step(int64_t n, float* w, float* m, float* v, const float* g, float lr, float wd, float b1, float b2, float eps, float bc1, float bc2, float clip_scale);
static inline int aion_metal_should_dispatch(int64_t flops) {
    const char* f = getenv("AION_METAL_FORCE");
    if (f != NULL && f[0] == '1') return 1;
    return flops >= 262144;
}
#endif

static inline int64_t aion_cap_gpu_is_available(AionCapGPU g) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
#ifdef AION_USE_METAL
    return aion_metal_is_available();
#else
    return 0;
#endif
}

static inline AionStr aion_cap_gpu_backend_name(AionCapGPU g) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
#ifdef AION_USE_METAL
    if (aion_metal_is_available()) return aion_str_lit("metal");
#endif
#ifdef AION_USE_ACCELERATE
    return aion_str_lit("accelerate");
#else
    return aion_str_lit("cpu");
#endif
}

static inline float aion_bf16_bits_to_f32(uint16_t b) {
    uint32_t u = ((uint32_t)b) << 16;
    float f;
    memcpy(&f, &u, sizeof(f));
    return f;
}

static inline float aion_f16_bits_to_f32(uint16_t h) {
    uint32_t sign = ((uint32_t)(h & 0x8000u)) << 16;
    uint32_t exp  = (h >> 10) & 0x1fu;
    uint32_t mant = h & 0x03ffu;
    uint32_t u;
    if (exp == 0) {
        if (mant == 0) {
            u = sign;
        } else {
            // Subnormal f16
            exp = 1;
            while ((mant & 0x0400u) == 0) { mant <<= 1; exp--; }
            mant &= 0x03ffu;
            u = sign | ((exp + (127 - 15)) << 23) | (mant << 13);
        }
    } else if (exp == 31) {
        u = sign | 0x7f800000u | (mant << 13);
    } else {
        u = sign | ((exp + (127 - 15)) << 23) | (mant << 13);
    }
    float f;
    memcpy(&f, &u, sizeof(f));
    return f;
}

static AionSliceF32 aion_cap_gpu_bf16_to_f32(AionCapGPU g, AionSliceU8 raw, int64_t count) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    if (count < 0 || raw == NULL || count > raw->len / 2) aion_fail("gpu.bf16_to_f32: out of bounds");
    AionSliceF32 out = AionSliceF32_new(count);
    const uint8_t* p = raw->data;
    float* dst = out->data;
    for (int64_t i = 0; i < count; i++) {
        uint16_t b = (uint16_t)p[i * 2] | ((uint16_t)p[i * 2 + 1] << 8);
        dst[i] = aion_bf16_bits_to_f32(b);
    }
    return out;
}

static AionSliceF32 aion_cap_gpu_f16_to_f32(AionCapGPU g, AionSliceU8 raw, int64_t count) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    if (count < 0 || raw == NULL || count > raw->len / 2) aion_fail("gpu.f16_to_f32: out of bounds");
    AionSliceF32 out = AionSliceF32_new(count);
    const uint8_t* p = raw->data;
    float* dst = out->data;
    for (int64_t i = 0; i < count; i++) {
        uint16_t h = (uint16_t)p[i * 2] | ((uint16_t)p[i * 2 + 1] << 8);
        dst[i] = aion_f16_bits_to_f32(h);
    }
    return out;
}

// Product of up to four sizes. Stops instead of overflowing, so a length test cannot be fooled;
// each size must also fit the int arguments of the BLAS calls.
static int64_t aion_gpu_size(const char* op, int64_t a, int64_t b, int64_t c, int64_t d) {
    int64_t dims[4] = { a, b, c, d };
    int64_t n = 1;
    for (int i = 0; i < 4; i++) {
        if (dims[i] < 0 || dims[i] > INT32_MAX || __builtin_mul_overflow(n, dims[i], &n)) {
            char buf[160];
            snprintf(buf, sizeof(buf), "%s: sizes too large: %lld * %lld * %lld * %lld", op, (long long)a, (long long)b, (long long)c, (long long)d);
            aion_fail(buf);
        }
    }
    return n;
}

static void aion_gpu_need(const char* op, const char* what, int64_t have, int64_t need) {
    if (have < need) {
        char buf[200];
        snprintf(buf, sizeof(buf), "%s: slice length too small: %s has %lld values, the given sizes need %lld", op, what, (long long)have, (long long)need);
        aion_fail(buf);
    }
}

static int aion_gpu_det_mode = 0;

static inline int aion_gpu_is_deterministic(void) {
    if (aion_gpu_det_mode) return 1;
    const char* ev = getenv("AION_DETERMINISTIC_GPU");
    return (ev != NULL && ev[0] == '1');
}

static inline int64_t aion_cap_gpu_set_deterministic(AionCapGPU g, int64_t on) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    int64_t prev = (int64_t)aion_gpu_det_mode;
    aion_gpu_det_mode = (on != 0) ? 1 : 0;
    return prev;
}

static AionSliceF32 aion_cap_gpu_sgemm_impl(AionCapGPU g, int64_t m, int64_t n, int64_t k, AionSliceF32 a, AionSliceF32 b, int mode) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    if (m <= 0 || n <= 0 || k <= 0) aion_fail("gpu.sgemm: dimensions must be > 0");
    if (a == NULL || b == NULL) aion_fail("gpu.sgemm: nil slice");
    aion_gpu_need("gpu.sgemm", "a", a->len, aion_gpu_size("gpu.sgemm", m, k, 1, 1));
    aion_gpu_need("gpu.sgemm", "b", b->len, aion_gpu_size("gpu.sgemm", n, k, 1, 1));
    (void)aion_gpu_size("gpu.sgemm", m, n, k, 1);
    AionSliceF32 out = AionSliceF32_new(m * n);
    int det = aion_gpu_is_deterministic();
#ifdef AION_USE_METAL
    if (!det && aion_metal_is_available() && aion_metal_should_dispatch(m * n * k) && aion_metal_sgemm(m, n, k, a->data, b->data, out->data, mode) == 0) {
        return out;
    }
#endif
#ifdef AION_USE_ACCELERATE
    if (!det) {
        cblas_sgemm(
            CblasRowMajor,
            (mode == 2) ? CblasTrans : CblasNoTrans,
            (mode == 1) ? CblasTrans : CblasNoTrans,
            (int)m, (int)n, (int)k,
            1.0f,
            a->data, (mode == 2) ? (int)m : (int)k,
            b->data, (mode == 1) ? (int)k : (int)n,
            0.0f,
            out->data, (int)n
        );
        return out;
    }
#endif
    // Portable IEEE-754 scalar path (-ffp-contract=off): bit-identical across macOS/Linux ARM64/x86_64.
    if (mode == 1) {
        for (int64_t i = 0; i < m; i++) {
            const float* ai = a->data + i * k;
            float* ci = out->data + i * n;
            for (int64_t j = 0; j < n; j++) {
                const float* bj = b->data + j * k;
                float acc = 0.0f;
                for (int64_t p = 0; p < k; p++) acc += ai[p] * bj[p];
                ci[j] = acc;
            }
        }
    } else if (mode == 2) {
        for (int64_t p = 0; p < k; p++) {
            const float* ap = a->data + p * m;
            const float* bp = b->data + p * n;
            for (int64_t i = 0; i < m; i++) {
                float api = ap[i];
                float* ci = out->data + i * n;
                for (int64_t j = 0; j < n; j++) ci[j] += api * bp[j];
            }
        }
    } else {
        for (int64_t i = 0; i < m; i++) {
            const float* ai = a->data + i * k;
            float* ci = out->data + i * n;
            for (int64_t p = 0; p < k; p++) {
                float aip = ai[p];
                const float* bp = b->data + p * n;
                for (int64_t j = 0; j < n; j++) ci[j] += aip * bp[j];
            }
        }
    }
    return out;
}

static AionSliceF32 aion_cap_gpu_sgemm(AionCapGPU g, int64_t m, int64_t n, int64_t k, AionSliceF32 a, AionSliceF32 b) {
    return aion_cap_gpu_sgemm_impl(g, m, n, k, a, b, 0);
}

static AionSliceF32 aion_cap_gpu_sgemm_nt(AionCapGPU g, int64_t m, int64_t n, int64_t k, AionSliceF32 a, AionSliceF32 b) {
    return aion_cap_gpu_sgemm_impl(g, m, n, k, a, b, 1);
}

static AionSliceF32 aion_cap_gpu_sgemm_tn(AionCapGPU g, int64_t m, int64_t n, int64_t k, AionSliceF32 a, AionSliceF32 b) {
    return aion_cap_gpu_sgemm_impl(g, m, n, k, a, b, 2);
}

// Direct bf16 linear projection: out[m, n] = a[m, k] @ w_bf16[n, k]^T without expanding full weight matrix.
static AionSliceF32 aion_cap_gpu_bf16_matmul_nt(AionCapGPU g, int64_t m, int64_t n, int64_t k, AionSliceF32 a, AionSliceU8 w_bf16) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    if (m <= 0 || n <= 0 || k <= 0) aion_fail("gpu.bf16_matmul_nt: dimensions must be > 0");
    if (a == NULL || w_bf16 == NULL) aion_fail("gpu.bf16_matmul_nt: nil slice");
    aion_gpu_need("gpu.bf16_matmul_nt", "a", a->len, aion_gpu_size("gpu.bf16_matmul_nt", m, k, 1, 1));
    aion_gpu_need("gpu.bf16_matmul_nt", "w", w_bf16->len, aion_gpu_size("gpu.bf16_matmul_nt", n, k, 2, 1));
    (void)aion_gpu_size("gpu.bf16_matmul_nt", m, n, 1, 1);
    AionSliceF32 out = AionSliceF32_new(m * n);
    int det = aion_gpu_is_deterministic();
#ifdef AION_USE_METAL
    if (!det && m == 1 && aion_metal_is_available() && aion_metal_bf16_matvec(n, k, a->data, w_bf16->data, out->data) == 0) {
        return out;
    }
#endif
    const uint8_t* raw = w_bf16->data;
    // Tile rows of W into a small f32 tile buffer (64 rows at a time) so Accelerate cblas_sgemm
    // accelerates both prefill (m > 1) and decode (m == 1) with bounded scratch memory.
    const int64_t TILE_N = 64;
    float* tile = (float*)aion_scratch_alloc(TILE_N * k, (int64_t)sizeof(float), 0);
    for (int64_t j0 = 0; j0 < n; j0 += TILE_N) {
        int64_t bn = (j0 + TILE_N <= n) ? TILE_N : (n - j0);
        const uint8_t* src = raw + j0 * k * 2;
        int64_t elems = bn * k;
        for (int64_t idx = 0; idx < elems; idx++) {
            uint16_t b = (uint16_t)src[idx * 2] | ((uint16_t)src[idx * 2 + 1] << 8);
            tile[idx] = aion_bf16_bits_to_f32(b);
        }
#ifdef AION_USE_ACCELERATE
        if (!det) {
            cblas_sgemm(
                CblasRowMajor, CblasNoTrans, CblasTrans,
                (int)m, (int)bn, (int)k,
                1.0f,
                a->data, (int)k,
                tile, (int)k,
                0.0f,
                out->data + j0, (int)n
            );
            continue;
        }
#endif
        for (int64_t i = 0; i < m; i++) {
            const float* ai = a->data + i * k;
            float* ci = out->data + i * n + j0;
            for (int64_t jj = 0; jj < bn; jj++) {
                const float* wj = tile + jj * k;
                float acc = 0.0f;
                for (int64_t p = 0; p < k; p++) acc += ai[p] * wj[p];
                ci[jj] = acc;
            }
        }
    }
    aion_scratch_free(tile, TILE_N * k, (int64_t)sizeof(float));
    return out;
}

// GGUF Q8_0 matvec: block size 32, each block = 2-byte f16 scale + 32 int8 quants (34 bytes).
typedef struct {
    int64_t rows;
    int64_t nblocks_row;
    int64_t row_bytes;
    const float* xd;
    const uint8_t* qd;
    float* od;
} AionQ8MatvecCtx;

static void aion_q8_matvec_chunk(void* raw, size_t cidx) {
    AionQ8MatvecCtx* ctx = (AionQ8MatvecCtx*)raw;
    int64_t r0 = (int64_t)cidx * 32;
    int64_t r1 = r0 + 32;
    if (r1 > ctx->rows) r1 = ctx->rows;
    for (int64_t r = r0; r < r1; r++) {
        const uint8_t* rp = ctx->qd + r * ctx->row_bytes;
        float acc = 0.0f;
        for (int64_t b = 0; b < ctx->nblocks_row; b++) {
            const uint8_t* bp = rp + b * 34;
            uint16_t d16 = (uint16_t)bp[0] | ((uint16_t)bp[1] << 8);
            float scale = aion_f16_bits_to_f32(d16);
            const int8_t* qs = (const int8_t*)(bp + 2);
            const float* xp = ctx->xd + b * 32;
            float bsum = 0.0f;
            for (int i = 0; i < 32; i++) bsum += (float)qs[i] * xp[i];
            acc += scale * bsum;
        }
        ctx->od[r] = acc;
    }
}

static AionSliceF32 aion_cap_gpu_matvec_q8_0(AionCapGPU g, int64_t rows, int64_t cols, AionSliceF32 x, AionSliceU8 qdata) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    if (rows <= 0 || cols <= 0 || (cols % 32) != 0) aion_fail("gpu.matvec_q8_0: cols must be positive multiple of 32");
    int64_t nblocks_row = cols / 32;
    int64_t row_bytes = aion_gpu_size("gpu.matvec_q8_0", nblocks_row, 34, 1, 1);
    if (x == NULL || qdata == NULL) aion_fail("gpu.matvec_q8_0: nil slice");
    aion_gpu_need("gpu.matvec_q8_0", "x", x->len, cols);
    aion_gpu_need("gpu.matvec_q8_0", "qdata", qdata->len, aion_gpu_size("gpu.matvec_q8_0", rows, row_bytes, 1, 1));
    AionSliceF32 out = AionSliceF32_new(rows);
#ifdef AION_USE_METAL
    if (!aion_gpu_is_deterministic() && aion_metal_is_available() && aion_metal_should_dispatch(rows * cols) && aion_metal_q8_0_matvec(rows, cols, x->data, qdata->data, out->data) == 0) {
        return out;
    }
#endif
    // Per-row fixed-order IEEE-754 summation: bit-exact identical across 1 thread vs N threads!
    AionQ8MatvecCtx ctx = { rows, nblocks_row, row_bytes, x->data, qdata->data, out->data };
    size_t nchunks = (size_t)((rows + 31) / 32);
    aion_gpu_par_for(nchunks, rows >= 256 && cols >= 256, &ctx, aion_q8_matvec_chunk);
    return out;
}

typedef struct {
    int64_t m;
    int64_t rows;
    int64_t cols;
    int64_t nblocks_row;
    int64_t row_bytes;
    const float* xd;
    const uint8_t* qd;
    float* od;
} AionQ8MatmulCtx;

static void aion_q8_matmul_chunk(void* raw, size_t cidx) {
    AionQ8MatmulCtx* ctx = (AionQ8MatmulCtx*)raw;
    int64_t r0 = (int64_t)cidx * 16;
    int64_t r1 = r0 + 16;
    if (r1 > ctx->rows) r1 = ctx->rows;
    float* accs = (float*)aion_scratch_alloc(ctx->m, (int64_t)sizeof(float), 0);
    for (int64_t r = r0; r < r1; r++) {
        const uint8_t* rp = ctx->qd + r * ctx->row_bytes;
        for (int64_t t = 0; t < ctx->m; t++) accs[t] = 0.0f;
        for (int64_t b = 0; b < ctx->nblocks_row; b++) {
            const uint8_t* bp = rp + b * 34;
            uint16_t d16 = (uint16_t)bp[0] | ((uint16_t)bp[1] << 8);
            float scale = aion_f16_bits_to_f32(d16);
            const int8_t* qs = (const int8_t*)(bp + 2);
            int64_t col_base = b * 32;
            for (int64_t t = 0; t < ctx->m; t++) {
                const float* xp = ctx->xd + t * ctx->cols + col_base;
                float bsum = 0.0f;
                for (int i = 0; i < 32; i++) bsum += (float)qs[i] * xp[i];
                accs[t] += scale * bsum;
            }
        }
        for (int64_t t = 0; t < ctx->m; t++) ctx->od[t * ctx->rows + r] = accs[t];
    }
    aion_scratch_free(accs, ctx->m, (int64_t)sizeof(float));
}

// Batched GGUF Q8_0 matrix-matrix multiply: out[m, rows] = x[m, cols] @ Q8_0[rows, cols]^T.
// Reads each quantized weight row ONCE for all m tokens in strict per-element IEEE-754 order:
// bit-exact identical to m calls to matvec_q8_0, while cutting RAM bandwidth by m x!
static AionSliceF32 aion_cap_gpu_matmul_q8_0(AionCapGPU g, int64_t m, int64_t rows, int64_t cols, AionSliceF32 x, AionSliceU8 qdata) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    if (m <= 0 || rows <= 0 || cols <= 0 || (cols % 32) != 0) aion_fail("gpu.matmul_q8_0: invalid dimensions");
    int64_t nblocks_row = cols / 32;
    int64_t row_bytes = aion_gpu_size("gpu.matmul_q8_0", nblocks_row, 34, 1, 1);
    if (x == NULL || qdata == NULL) aion_fail("gpu.matmul_q8_0: nil slice");
    aion_gpu_need("gpu.matmul_q8_0", "x", x->len, aion_gpu_size("gpu.matmul_q8_0", m, cols, 1, 1));
    aion_gpu_need("gpu.matmul_q8_0", "qdata", qdata->len, aion_gpu_size("gpu.matmul_q8_0", rows, row_bytes, 1, 1));
    (void)aion_gpu_size("gpu.matmul_q8_0", m, rows, cols, 1);
    if (m == 1) {
        return aion_cap_gpu_matvec_q8_0(g, rows, cols, x, qdata);
    }
    AionSliceF32 out = AionSliceF32_new(m * rows);
#ifdef AION_USE_METAL
    if (!aion_gpu_is_deterministic() && aion_metal_is_available() && aion_metal_should_dispatch(m * rows * cols) &&
        aion_metal_q8_0_matmul(m, rows, cols, x->data, qdata->data, out->data) == 0) {
        return out;
    }
#endif
    AionQ8MatmulCtx ctx = { m, rows, cols, nblocks_row, row_bytes, x->data, qdata->data, out->data };
    size_t nchunks = (size_t)((rows + 15) / 16);
    aion_gpu_par_for(nchunks, rows >= 64, &ctx, aion_q8_matmul_chunk);
    return out;
}

typedef struct {
    int64_t rows;
    int64_t nblocks_row;
    int64_t row_bytes;
    const float* xd;
    const uint8_t* qd;
    float* od;
} AionQ4MatvecCtx;

static void aion_q4_matvec_chunk(void* raw, size_t cidx) {
    AionQ4MatvecCtx* ctx = (AionQ4MatvecCtx*)raw;
    int64_t r0 = (int64_t)cidx * 32;
    int64_t r1 = r0 + 32;
    if (r1 > ctx->rows) r1 = ctx->rows;
    for (int64_t r = r0; r < r1; r++) {
        const uint8_t* rp = ctx->qd + r * ctx->row_bytes;
        float acc = 0.0f;
        for (int64_t b = 0; b < ctx->nblocks_row; b++) {
            const uint8_t* bp = rp + b * 18;
            uint16_t d16 = (uint16_t)bp[0] | ((uint16_t)bp[1] << 8);
            float scale = aion_f16_bits_to_f32(d16);
            const uint8_t* qs = bp + 2;
            const float* xp = ctx->xd + b * 32;
            float bsum = 0.0f;
            for (int i = 0; i < 16; i++) {
                int lo = (int)(qs[i] & 0x0Fu) - 8;
                int hi = (int)(qs[i] >> 4) - 8;
                bsum += (float)lo * xp[i] + (float)hi * xp[i + 16];
            }
            acc += scale * bsum;
        }
        ctx->od[r] = acc;
    }
}

// GGUF Q4_0 matvec: block size 32, each block = 2-byte f16 scale + 16 packed nibble bytes (18 bytes).
// GGUF Q4_0 layout: low nibbles are indices 0..15, high nibbles are indices 16..31 (centered by -8).
static AionSliceF32 aion_cap_gpu_matvec_q4_0(AionCapGPU g, int64_t rows, int64_t cols, AionSliceF32 x, AionSliceU8 qdata) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    if (rows <= 0 || cols <= 0 || (cols % 32) != 0) aion_fail("gpu.matvec_q4_0: cols must be positive multiple of 32");
    int64_t nblocks_row = cols / 32;
    int64_t row_bytes = aion_gpu_size("gpu.matvec_q4_0", nblocks_row, 18, 1, 1);
    if (x == NULL || qdata == NULL) aion_fail("gpu.matvec_q4_0: nil slice");
    aion_gpu_need("gpu.matvec_q4_0", "x", x->len, cols);
    aion_gpu_need("gpu.matvec_q4_0", "qdata", qdata->len, aion_gpu_size("gpu.matvec_q4_0", rows, row_bytes, 1, 1));
    AionSliceF32 out = AionSliceF32_new(rows);
#ifdef AION_USE_METAL
    if (!aion_gpu_is_deterministic() && aion_metal_is_available() && aion_metal_should_dispatch(rows * cols) && aion_metal_q4_0_matvec(rows, cols, x->data, qdata->data, out->data) == 0) {
        return out;
    }
#endif
    AionQ4MatvecCtx ctx = { rows, nblocks_row, row_bytes, x->data, qdata->data, out->data };
    size_t nchunks = (size_t)((rows + 31) / 32);
    aion_gpu_par_for(nchunks, rows >= 256 && cols >= 256, &ctx, aion_q4_matvec_chunk);
    return out;
}

static inline void aion_small_sgemm(int trans_a, int trans_b, int m, int n, int k, float alpha, const float* a, int lda, const float* b, int ldb, float beta, float* c, int ldc) {
#ifdef AION_USE_ACCELERATE
    cblas_sgemm(
        CblasRowMajor,
        trans_a ? CblasTrans : CblasNoTrans,
        trans_b ? CblasTrans : CblasNoTrans,
        m, n, k, alpha, a, lda, b, ldb, beta, c, ldc
    );
#else
    for (int i = 0; i < m; i++) {
        for (int j = 0; j < n; j++) {
            float acc = 0.0f;
            for (int p = 0; p < k; p++) {
                float av = trans_a ? a[p * lda + i] : a[i * lda + p];
                float bv = trans_b ? b[j * ldb + p] : b[p * ldb + j];
                acc += av * bv;
            }
            c[i * ldc + j] = (beta == 0.0f) ? (alpha * acc) : (beta * c[i * ldc + j] + alpha * acc);
        }
    }
#endif
}

typedef struct {
    const float* qd;
    const float* kd;
    const float* vd;
    float* pd;
    float* od;
    int64_t seq_len;
    int64_t n_heads;
    int64_t q_dim;
    int64_t kv_dim;
    int64_t head_dim;
    int64_t group_size;
    float scale;
    int T;
    int HD;
} AionAttnFwdCtx;

static void aion_attn_fwd_work(void* raw, size_t bh_idx) {
    AionAttnFwdCtx* ctx = (AionAttnFwdCtx*)raw;
    int64_t bh = (int64_t)bh_idx;
    int64_t b = bh / ctx->n_heads;
    int64_t h = bh % ctx->n_heads;
    int64_t kvh = h / ctx->group_size;
    int64_t seq_len = ctx->seq_len;
    int64_t head_dim = ctx->head_dim;

    const int64_t thd = seq_len * head_dim, fsz = (int64_t)sizeof(float);
    float* qh = (float*)aion_scratch_alloc(thd, fsz, 0);
    float* kh = (float*)aion_scratch_alloc(thd, fsz, 0);
    float* vh = (float*)aion_scratch_alloc(thd, fsz, 0);
    float* oh = (float*)aion_scratch_alloc(thd, fsz, 0);
    float* pb = ctx->pd + bh * seq_len * seq_len;

    for (int64_t t = 0; t < seq_len; t++) {
        int64_t row = b * seq_len + t;
        memcpy(qh + t * head_dim, ctx->qd + row * ctx->q_dim + h * head_dim, (size_t)head_dim * sizeof(float));
        memcpy(kh + t * head_dim, ctx->kd + row * ctx->kv_dim + kvh * head_dim, (size_t)head_dim * sizeof(float));
        memcpy(vh + t * head_dim, ctx->vd + row * ctx->kv_dim + kvh * head_dim, (size_t)head_dim * sizeof(float));
    }

    // S[T, T] = scale * qh @ kh^T
    aion_small_sgemm(0, 1, ctx->T, ctx->T, ctx->HD, ctx->scale, qh, ctx->HD, kh, ctx->HD, 0.0f, pb, ctx->T);

    // Causal mask + numerically-stable row-wise softmax
    for (int64_t tq = 0; tq < seq_len; tq++) {
        float* pr = pb + tq * seq_len;
        float mx = pr[0];
        for (int64_t tk = 1; tk <= tq; tk++) {
            if (pr[tk] > mx) mx = pr[tk];
        }
        float sum = 0.0f;
        for (int64_t tk = 0; tk <= tq; tk++) {
            float e = expf(pr[tk] - mx);
            pr[tk] = e;
            sum += e;
        }
        float inv = 1.0f / sum;
        for (int64_t tk = 0; tk <= tq; tk++) pr[tk] *= inv;
        for (int64_t tk = tq + 1; tk < seq_len; tk++) pr[tk] = 0.0f;
    }

    // oh[T, HD] = pb @ vh
    aion_small_sgemm(0, 0, ctx->T, ctx->HD, ctx->T, 1.0f, pb, ctx->T, vh, ctx->HD, 0.0f, oh, ctx->HD);

    for (int64_t t = 0; t < seq_len; t++) {
        int64_t row = b * seq_len + t;
        memcpy(ctx->od + row * ctx->q_dim + h * head_dim, oh + t * head_dim, (size_t)head_dim * sizeof(float));
    }

    aion_scratch_free(qh, thd, fsz); aion_scratch_free(kh, thd, fsz);
    aion_scratch_free(vh, thd, fsz); aion_scratch_free(oh, thd, fsz);
}

// Checks the attention sizes. Every key/value head serves n_heads / n_kv_heads query heads, so the
// division must be exact: otherwise the last query heads would read past the key/value data.
static void aion_gpu_attn_dims(const char* op, int64_t batch, int64_t seq_len, int64_t n_heads, int64_t n_kv_heads, int64_t head_dim) {
    if (batch <= 0 || seq_len <= 0 || n_heads <= 0 || n_kv_heads <= 0 || head_dim <= 0 || n_heads % n_kv_heads != 0) {
        char buf[240];
        snprintf(buf, sizeof(buf), "%s: invalid dimensions: all sizes must be > 0 and n_heads a multiple of n_kv_heads (batch %lld, seq_len %lld, n_heads %lld, n_kv_heads %lld, head_dim %lld)",
            op, (long long)batch, (long long)seq_len, (long long)n_heads, (long long)n_kv_heads, (long long)head_dim);
        aion_fail(buf);
    }
    (void)aion_gpu_size(op, batch, seq_len, n_heads, head_dim);
    (void)aion_gpu_size(op, batch, n_heads, seq_len, seq_len);
}

// Multi-core Apple Accelerate/AMX Causal Multi-Head / GQA Attention Forward.
static int64_t aion_cap_gpu_causal_attn_fwd(
    AionCapGPU g,
    AionSliceF32 q_rot, AionSliceF32 k_rot, AionSliceF32 v,
    AionSliceF32 attn_probs, AionSliceF32 attn_ctx,
    int64_t batch, int64_t seq_len, int64_t n_heads, int64_t n_kv_heads, int64_t head_dim
) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    aion_gpu_attn_dims("gpu.causal_attn_fwd", batch, seq_len, n_heads, n_kv_heads, head_dim);
    int64_t m = batch * seq_len;
    int64_t q_dim = n_heads * head_dim;
    int64_t kv_dim = n_kv_heads * head_dim;
    int64_t total_bh = batch * n_heads;
    if (!q_rot || !k_rot || !v || !attn_probs || !attn_ctx) aion_fail("gpu.causal_attn_fwd: nil slice");
    aion_gpu_need("gpu.causal_attn_fwd", "q", q_rot->len, m * q_dim);
    aion_gpu_need("gpu.causal_attn_fwd", "k", k_rot->len, m * kv_dim);
    aion_gpu_need("gpu.causal_attn_fwd", "v", v->len, m * kv_dim);
    aion_gpu_need("gpu.causal_attn_fwd", "attn_probs", attn_probs->len, total_bh * seq_len * seq_len);
    aion_gpu_need("gpu.causal_attn_fwd", "attn_ctx", attn_ctx->len, m * q_dim);
    AionAttnFwdCtx ctx = {
        q_rot->data, k_rot->data, v->data, attn_probs->data, attn_ctx->data,
        seq_len, n_heads, q_dim, kv_dim, head_dim, n_heads / n_kv_heads,
        1.0f / sqrtf((float)head_dim), (int)seq_len, (int)head_dim
    };
    aion_gpu_par_for((size_t)total_bh, total_bh >= 4 && seq_len >= 16, &ctx, aion_attn_fwd_work);
    return 0;
}

typedef struct {
    const float* dod;
    const float* qd;
    const float* kd;
    const float* vd;
    const float* pd;
    float* dqd;
    float* dkd;
    float* dvd;
    int64_t seq_len;
    int64_t n_heads;
    int64_t n_kv_heads;
    int64_t q_dim;
    int64_t kv_dim;
    int64_t head_dim;
    int64_t group_size;
    float scale;
    int T;
    int HD;
} AionAttnBwdCtx;

static void aion_attn_bwd_work(void* raw, size_t bk_idx) {
    AionAttnBwdCtx* ctx = (AionAttnBwdCtx*)raw;
    int64_t bk = (int64_t)bk_idx;
    int64_t b = bk / ctx->n_kv_heads;
    int64_t kvh = bk % ctx->n_kv_heads;
    int64_t seq_len = ctx->seq_len;
    int64_t head_dim = ctx->head_dim;

    const int64_t thd = seq_len * head_dim, tt = seq_len * seq_len, fsz = (int64_t)sizeof(float);
    float* kh  = (float*)aion_scratch_alloc(thd, fsz, 0);
    float* vh  = (float*)aion_scratch_alloc(thd, fsz, 0);
    float* dkh = (float*)aion_scratch_alloc(thd, fsz, 1);
    float* dvh = (float*)aion_scratch_alloc(thd, fsz, 1);
    float* qh  = (float*)aion_scratch_alloc(thd, fsz, 0);
    float* doh = (float*)aion_scratch_alloc(thd, fsz, 0);
    float* dqh = (float*)aion_scratch_alloc(thd, fsz, 0);
    float* dp  = (float*)aion_scratch_alloc(tt, fsz, 0);

    for (int64_t t = 0; t < seq_len; t++) {
        int64_t row = b * seq_len + t;
        memcpy(kh + t * head_dim, ctx->kd + row * ctx->kv_dim + kvh * head_dim, (size_t)head_dim * sizeof(float));
        memcpy(vh + t * head_dim, ctx->vd + row * ctx->kv_dim + kvh * head_dim, (size_t)head_dim * sizeof(float));
    }

    for (int64_t gi = 0; gi < ctx->group_size; gi++) {
        int64_t h = kvh * ctx->group_size + gi;
        int64_t bh = b * ctx->n_heads + h;
        const float* pb = ctx->pd + bh * seq_len * seq_len;

        for (int64_t t = 0; t < seq_len; t++) {
            int64_t row = b * seq_len + t;
            memcpy(qh + t * head_dim, ctx->qd + row * ctx->q_dim + h * head_dim, (size_t)head_dim * sizeof(float));
            memcpy(doh + t * head_dim, ctx->dod + row * ctx->q_dim + h * head_dim, (size_t)head_dim * sizeof(float));
        }

        // dvh += P^T @ doh
        aion_small_sgemm(1, 0, ctx->T, ctx->HD, ctx->T, 1.0f, pb, ctx->T, doh, ctx->HD, 1.0f, dvh, ctx->HD);
        // dp = doh @ vh^T
        aion_small_sgemm(0, 1, ctx->T, ctx->T, ctx->HD, 1.0f, doh, ctx->HD, vh, ctx->HD, 0.0f, dp, ctx->T);

        // Causal softmax backward in-place: dp becomes dS
        for (int64_t tq = 0; tq < seq_len; tq++) {
            const float* pr = pb + tq * seq_len;
            float* dpr = dp + tq * seq_len;
            float dot = 0.0f;
            for (int64_t tk = 0; tk <= tq; tk++) dot += pr[tk] * dpr[tk];
            for (int64_t tk = 0; tk <= tq; tk++) dpr[tk] = pr[tk] * (dpr[tk] - dot) * ctx->scale;
            for (int64_t tk = tq + 1; tk < seq_len; tk++) dpr[tk] = 0.0f;
        }

        // dqh = dS @ kh
        aion_small_sgemm(0, 0, ctx->T, ctx->HD, ctx->T, 1.0f, dp, ctx->T, kh, ctx->HD, 0.0f, dqh, ctx->HD);
        // dkh += dS^T @ qh
        aion_small_sgemm(1, 0, ctx->T, ctx->HD, ctx->T, 1.0f, dp, ctx->T, qh, ctx->HD, 1.0f, dkh, ctx->HD);

        for (int64_t t = 0; t < seq_len; t++) {
            int64_t row = b * seq_len + t;
            memcpy(ctx->dqd + row * ctx->q_dim + h * head_dim, dqh + t * head_dim, (size_t)head_dim * sizeof(float));
        }
    }

    for (int64_t t = 0; t < seq_len; t++) {
        int64_t row = b * seq_len + t;
        memcpy(ctx->dkd + row * ctx->kv_dim + kvh * head_dim, dkh + t * head_dim, (size_t)head_dim * sizeof(float));
        memcpy(ctx->dvd + row * ctx->kv_dim + kvh * head_dim, dvh + t * head_dim, (size_t)head_dim * sizeof(float));
    }

    aion_scratch_free(kh, thd, fsz); aion_scratch_free(vh, thd, fsz);
    aion_scratch_free(dkh, thd, fsz); aion_scratch_free(dvh, thd, fsz);
    aion_scratch_free(qh, thd, fsz); aion_scratch_free(doh, thd, fsz);
    aion_scratch_free(dqh, thd, fsz); aion_scratch_free(dp, tt, fsz);
}

// Multi-core race-free Apple Accelerate/AMX Causal Multi-Head / GQA Attention Backward.
// Parallelizes over (batch, kvh) so GQA head groups accumulate dK/dV locally with zero locks.
static int64_t aion_cap_gpu_causal_attn_bwd(
    AionCapGPU g,
    AionSliceF32 d_attn_ctx, AionSliceF32 q_rot, AionSliceF32 k_rot, AionSliceF32 v, AionSliceF32 attn_probs,
    AionSliceF32 d_q_rot, AionSliceF32 d_k_rot, AionSliceF32 d_v,
    int64_t batch, int64_t seq_len, int64_t n_heads, int64_t n_kv_heads, int64_t head_dim
) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    aion_gpu_attn_dims("gpu.causal_attn_bwd", batch, seq_len, n_heads, n_kv_heads, head_dim);
    int64_t m = batch * seq_len;
    int64_t q_dim = n_heads * head_dim;
    int64_t kv_dim = n_kv_heads * head_dim;
    int64_t total_bh = batch * n_heads;
    int64_t total_bkvh = batch * n_kv_heads;
    if (!d_attn_ctx || !q_rot || !k_rot || !v || !attn_probs || !d_q_rot || !d_k_rot || !d_v) aion_fail("gpu.causal_attn_bwd: nil slice");
    aion_gpu_need("gpu.causal_attn_bwd", "d_ctx", d_attn_ctx->len, m * q_dim);
    aion_gpu_need("gpu.causal_attn_bwd", "q", q_rot->len, m * q_dim);
    aion_gpu_need("gpu.causal_attn_bwd", "k", k_rot->len, m * kv_dim);
    aion_gpu_need("gpu.causal_attn_bwd", "v", v->len, m * kv_dim);
    aion_gpu_need("gpu.causal_attn_bwd", "attn_probs", attn_probs->len, total_bh * seq_len * seq_len);
    aion_gpu_need("gpu.causal_attn_bwd", "d_q", d_q_rot->len, m * q_dim);
    aion_gpu_need("gpu.causal_attn_bwd", "d_k", d_k_rot->len, m * kv_dim);
    aion_gpu_need("gpu.causal_attn_bwd", "d_v", d_v->len, m * kv_dim);
    AionAttnBwdCtx ctx = {
        d_attn_ctx->data, q_rot->data, k_rot->data, v->data, attn_probs->data,
        d_q_rot->data, d_k_rot->data, d_v->data,
        seq_len, n_heads, n_kv_heads, q_dim, kv_dim, head_dim, n_heads / n_kv_heads,
        1.0f / sqrtf((float)head_dim), (int)seq_len, (int)head_dim
    };
    aion_gpu_par_for((size_t)total_bkvh, total_bkvh >= 4 && seq_len >= 16, &ctx, aion_attn_bwd_work);
    return 0;
}

// Single-pass vectorized PyTorch-exact AdamW update on (w, m, v, grad).
static int64_t aion_cap_gpu_adamw_step(
    AionCapGPU g,
    AionSliceF32 w, AionSliceF32 m, AionSliceF32 v, AionSliceF32 grad,
    float lr, float wd, float beta1, float beta2, float eps, float bc1, float bc2, float clip_scale
) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    if (!w || !m || !v || !grad) aion_fail("gpu.adamw_step: nil slice");
    int64_t n = w->len;
    if (m->len < n || v->len < n || grad->len < n) aion_fail("gpu.adamw_step: slice length mismatch");
#ifdef AION_USE_METAL
    if (!aion_gpu_is_deterministic() && aion_metal_is_available() && aion_metal_should_dispatch(n * 8) &&
        aion_metal_adamw_step(n, w->data, m->data, v->data, grad->data, lr, wd, beta1, beta2, eps, bc1, bc2, clip_scale) == 0) {
        return n;
    }
#endif
    float* wd_p = w->data;
    float* md_p = m->data;
    float* vd_p = v->data;
    const float* gd_p = grad->data;
    float one_m_b1 = 1.0f - beta1;
    float one_m_b2 = 1.0f - beta2;
    float decay = 1.0f - lr * wd;
    float inv_bc1 = 1.0f / bc1;
    float inv_bc2 = 1.0f / bc2;
    for (int64_t i = 0; i < n; i++) {
        float gr = gd_p[i] * clip_scale;
        float m1 = beta1 * md_p[i] + one_m_b1 * gr;
        float v1 = beta2 * vd_p[i] + one_m_b2 * gr * gr;
        md_p[i] = m1;
        vd_p[i] = v1;
        float mhat = m1 * inv_bc1;
        float vhat = v1 * inv_bc2;
        wd_p[i] = wd_p[i] * decay - lr * mhat / (sqrtf(vhat) + eps);
    }
    return n;
}
`
