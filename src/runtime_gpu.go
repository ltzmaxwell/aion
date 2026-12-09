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
    if (count < 0 || raw == NULL || count * 2 > raw->len) aion_fail("gpu.bf16_to_f32: out of bounds");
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
    if (count < 0 || raw == NULL || count * 2 > raw->len) aion_fail("gpu.f16_to_f32: out of bounds");
    AionSliceF32 out = AionSliceF32_new(count);
    const uint8_t* p = raw->data;
    float* dst = out->data;
    for (int64_t i = 0; i < count; i++) {
        uint16_t h = (uint16_t)p[i * 2] | ((uint16_t)p[i * 2 + 1] << 8);
        dst[i] = aion_f16_bits_to_f32(h);
    }
    return out;
}

static AionSliceF32 aion_cap_gpu_sgemm_impl(AionCapGPU g, int64_t m, int64_t n, int64_t k, AionSliceF32 a, AionSliceF32 b, int mode) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    if (m <= 0 || n <= 0 || k <= 0) aion_fail("gpu.sgemm: dimensions must be > 0");
    if (a == NULL || b == NULL || a->len < m * k || b->len < n * k) aion_fail("gpu.sgemm: slice length too small");
    AionSliceF32 out = AionSliceF32_new(m * n);
#ifdef AION_USE_METAL
    if (aion_metal_is_available() && aion_metal_sgemm(m, n, k, a->data, b->data, out->data, mode) == 0) {
        return out;
    }
#endif
#ifdef AION_USE_ACCELERATE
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
#else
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
#endif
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
    if (a == NULL || w_bf16 == NULL || a->len < m * k || w_bf16->len < n * k * 2) {
        aion_fail("gpu.bf16_matmul_nt: slice length too small");
    }
    AionSliceF32 out = AionSliceF32_new(m * n);
#ifdef AION_USE_METAL
    if (m == 1 && aion_metal_is_available() && aion_metal_bf16_matvec(n, k, a->data, w_bf16->data, out->data) == 0) {
        return out;
    }
#endif
    const uint8_t* raw = w_bf16->data;
    // Tile rows of W into a small f32 tile buffer (64 rows at a time) so Accelerate cblas_sgemm
    // accelerates both prefill (m > 1) and decode (m == 1) with bounded scratch memory.
    const int64_t TILE_N = 64;
    float* tile = (float*)malloc((size_t)(TILE_N * k) * sizeof(float));
    if (!tile) aion_fail("gpu.bf16_matmul_nt: OOM");
    for (int64_t j0 = 0; j0 < n; j0 += TILE_N) {
        int64_t bn = (j0 + TILE_N <= n) ? TILE_N : (n - j0);
        const uint8_t* src = raw + j0 * k * 2;
        int64_t elems = bn * k;
        for (int64_t idx = 0; idx < elems; idx++) {
            uint16_t b = (uint16_t)src[idx * 2] | ((uint16_t)src[idx * 2 + 1] << 8);
            tile[idx] = aion_bf16_bits_to_f32(b);
        }
#ifdef AION_USE_ACCELERATE
        cblas_sgemm(
            CblasRowMajor, CblasNoTrans, CblasTrans,
            (int)m, (int)bn, (int)k,
            1.0f,
            a->data, (int)k,
            tile, (int)k,
            0.0f,
            out->data + j0, (int)n
        );
#else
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
#endif
    }
    free(tile);
    return out;
}

// GGUF Q8_0 matvec: block size 32, each block = 2-byte f16 scale + 32 int8 quants (34 bytes).
static AionSliceF32 aion_cap_gpu_matvec_q8_0(AionCapGPU g, int64_t rows, int64_t cols, AionSliceF32 x, AionSliceU8 qdata) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    if (rows <= 0 || cols <= 0 || (cols % 32) != 0) aion_fail("gpu.matvec_q8_0: cols must be positive multiple of 32");
    int64_t nblocks_row = cols / 32;
    int64_t row_bytes = nblocks_row * 34;
    if (x == NULL || qdata == NULL || x->len < cols || qdata->len < rows * row_bytes) {
        aion_fail("gpu.matvec_q8_0: slice length too small");
    }
    AionSliceF32 out = AionSliceF32_new(rows);
#ifdef AION_USE_METAL
    if (aion_metal_is_available() && aion_metal_q8_0_matvec(rows, cols, x->data, qdata->data, out->data) == 0) {
        return out;
    }
#endif
    const float* xd = x->data;
    const uint8_t* qd = qdata->data;
    for (int64_t r = 0; r < rows; r++) {
        const uint8_t* rp = qd + r * row_bytes;
        float acc = 0.0f;
        for (int64_t b = 0; b < nblocks_row; b++) {
            const uint8_t* bp = rp + b * 34;
            uint16_t d16 = (uint16_t)bp[0] | ((uint16_t)bp[1] << 8);
            float scale = aion_f16_bits_to_f32(d16);
            const int8_t* qs = (const int8_t*)(bp + 2);
            const float* xp = xd + b * 32;
            float bsum = 0.0f;
            for (int i = 0; i < 32; i++) bsum += (float)qs[i] * xp[i];
            acc += scale * bsum;
        }
        out->data[r] = acc;
    }
    return out;
}

// GGUF Q4_0 matvec: block size 32, each block = 2-byte f16 scale + 16 packed nibble bytes (18 bytes).
// GGUF Q4_0 layout: low nibbles are indices 0..15, high nibbles are indices 16..31 (centered by -8).
static AionSliceF32 aion_cap_gpu_matvec_q4_0(AionCapGPU g, int64_t rows, int64_t cols, AionSliceF32 x, AionSliceU8 qdata) {
    aion_cap_check_token(g._token, "capability violation: uninitialized GPU ticket");
    if (rows <= 0 || cols <= 0 || (cols % 32) != 0) aion_fail("gpu.matvec_q4_0: cols must be positive multiple of 32");
    int64_t nblocks_row = cols / 32;
    int64_t row_bytes = nblocks_row * 18;
    if (x == NULL || qdata == NULL || x->len < cols || qdata->len < rows * row_bytes) {
        aion_fail("gpu.matvec_q4_0: slice length too small");
    }
    AionSliceF32 out = AionSliceF32_new(rows);
    const float* xd = x->data;
    const uint8_t* qd = qdata->data;
    for (int64_t r = 0; r < rows; r++) {
        const uint8_t* rp = qd + r * row_bytes;
        float acc = 0.0f;
        for (int64_t b = 0; b < nblocks_row; b++) {
            const uint8_t* bp = rp + b * 18;
            uint16_t d16 = (uint16_t)bp[0] | ((uint16_t)bp[1] << 8);
            float scale = aion_f16_bits_to_f32(d16);
            const uint8_t* qs = bp + 2;
            const float* xp = xd + b * 32;
            float bsum = 0.0f;
            for (int i = 0; i < 16; i++) {
                int lo = (int)(qs[i] & 0x0Fu) - 8;
                int hi = (int)(qs[i] >> 4) - 8;
                bsum += (float)lo * xp[i] + (float)hi * xp[i + 16];
            }
            acc += scale * bsum;
        }
        out->data[r] = acc;
    }
    return out;
}
`
