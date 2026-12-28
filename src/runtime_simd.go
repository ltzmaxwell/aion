package main

import (
	"fmt"
	"strings"
)

// M82: Proof-Verified Safe SIMD Runtime & Builtin Metadata.
// Exposes zero-RC value types (u8x16, u8x32, f32x4, i32x4) lowered to ARM64 NEON,
// x86_64 SSE2, or portable C11 fallback. Every load/store has both an overflow-safe
// bounds-checked entry point (default) and an `_unchecked` entry point emitted ONLY
// when Aion's prover (`proof_opt` / `--viper-opt`) proves `0 <= pos && pos + W <= len(buf)`.

func isSimdType(name string) bool {
	switch name {
	case "u8x16", "u8x32", "f32x4", "i32x4":
		return true
	}
	return false
}

// simdLoadStoreWidth returns the element width W accessed at [pos .. pos+W-1]
// for any SIMD memory load/store builtin.
func simdLoadStoreWidth(callee string) (int64, bool) {
	switch callee {
	case "simd_load_u8x16", "simd_load_str_u8x16", "simd_store_u8x16":
		return 16, true
	case "simd_load_u8x32", "simd_load_str_u8x32", "simd_store_u8x32":
		return 32, true
	case "simd_load_f32x4", "simd_store_f32x4", "simd_load_i32x4", "simd_store_i32x4":
		return 4, true
	}
	return 0, false
}

func isSimdStoreBuiltin(callee string) bool {
	switch callee {
	case "simd_store_u8x16", "simd_store_u8x32", "simd_store_f32x4", "simd_store_i32x4":
		return true
	}
	return false
}

// simdBuiltinSigs is the single authoritative signature table for all M82 SIMD builtins.
var simdBuiltinSigs = map[string]builtinSig{
	// Bounds-checked (and proof-elidable) slice/string loads & stores
	"simd_load_u8x16":     {"bytes i64", "u8x16"},
	"simd_load_str_u8x16": {"str i64", "u8x16"},
	"simd_store_u8x16":    {"bytes i64 u8x16", "i64"},
	"simd_load_u8x32":     {"bytes i64", "u8x32"},
	"simd_load_str_u8x32": {"str i64", "u8x32"},
	"simd_store_u8x32":    {"bytes i64 u8x32", "i64"},
	"simd_load_f32x4":     {"Slice:f32 i64", "f32x4"},
	"simd_store_f32x4":    {"Slice:f32 i64 f32x4", "i64"},
	"simd_load_i32x4":     {"Slice:i32 i64", "i32x4"},
	"simd_store_i32x4":    {"Slice:i32 i64 i32x4", "i64"},

	// Pure register ops: u8x16
	"simd_splat_u8x16":    {"u8", "u8x16"},
	"simd_eq_u8x16":       {"u8x16 u8x16", "u8x16"},
	"simd_lt_u8x16":       {"u8x16 u8x16", "u8x16"},
	"simd_gt_u8x16":       {"u8x16 u8x16", "u8x16"},
	"simd_and_u8x16":      {"u8x16 u8x16", "u8x16"},
	"simd_or_u8x16":       {"u8x16 u8x16", "u8x16"},
	"simd_xor_u8x16":      {"u8x16 u8x16", "u8x16"},
	"simd_add_u8x16":      {"u8x16 u8x16", "u8x16"},
	"simd_sub_u8x16":      {"u8x16 u8x16", "u8x16"},
	"simd_movemask_u8x16": {"u8x16", "u32"},
	"simd_any_u8x16":      {"u8x16", "bool"},
	"simd_sum_u8x16":      {"u8x16", "i64"},
	"simd_dot_i8x16":      {"u8x16 u8x16", "i32"},

	// Pure register ops: u8x32
	"simd_splat_u8x32":    {"u8", "u8x32"},
	"simd_eq_u8x32":       {"u8x32 u8x32", "u8x32"},
	"simd_lt_u8x32":       {"u8x32 u8x32", "u8x32"},
	"simd_gt_u8x32":       {"u8x32 u8x32", "u8x32"},
	"simd_and_u8x32":      {"u8x32 u8x32", "u8x32"},
	"simd_or_u8x32":       {"u8x32 u8x32", "u8x32"},
	"simd_xor_u8x32":      {"u8x32 u8x32", "u8x32"},
	"simd_movemask_u8x32": {"u8x32", "u32"},
	"simd_any_u8x32":      {"u8x32", "bool"},
	"simd_sum_u8x32":      {"u8x32", "i64"},

	// Pure register ops: f32x4
	"simd_splat_f32x4": {"f32", "f32x4"},
	"simd_add_f32x4":   {"f32x4 f32x4", "f32x4"},
	"simd_sub_f32x4":   {"f32x4 f32x4", "f32x4"},
	"simd_mul_f32x4":   {"f32x4 f32x4", "f32x4"},
	"simd_fma_f32x4":   {"f32x4 f32x4 f32x4", "f32x4"},
	"simd_min_f32x4":   {"f32x4 f32x4", "f32x4"},
	"simd_max_f32x4":   {"f32x4 f32x4", "f32x4"},
	"simd_hsum_f32x4":  {"f32x4", "f32"},

	// Pure register ops: i32x4
	"simd_splat_i32x4": {"i32", "i32x4"},
	"simd_add_i32x4":   {"i32x4 i32x4", "i32x4"},
	"simd_sub_i32x4":   {"i32x4 i32x4", "i32x4"},
	"simd_mul_i32x4":   {"i32x4 i32x4", "i32x4"},
	"simd_hsum_i32x4":  {"i32x4", "i64"},

	// Bitmask helpers
	"simd_ctz_u32":      {"u32", "i64"},
	"simd_popcount_u32": {"u32", "i64"},
}

func isSimdBuiltin(name string) bool {
	_, ok := simdBuiltinSigs[name]
	return ok
}

const aionCSimdRuntime = `
#define AION_SIMD_RUNTIME_INCLUDED 1
#if defined(__aarch64__) || defined(_M_ARM64)
#include <arm_neon.h>
#define AION_SIMD_NEON 1
typedef uint8x16_t AionU8x16;
typedef struct { uint8x16_t lo; uint8x16_t hi; } AionU8x32;
typedef float32x4_t AionF32x4;
typedef int32x4_t AionI32x4;
#elif defined(__SSE2__)
#include <emmintrin.h>
#define AION_SIMD_SSE2 1
typedef __m128i AionU8x16;
typedef struct { __m128i lo; __m128i hi; } AionU8x32;
typedef __m128 AionF32x4;
typedef __m128i AionI32x4;
#else
#define AION_SIMD_SCALAR 1
typedef struct { uint8_t v[16]; } AionU8x16;
typedef struct { uint8_t v[32]; } AionU8x32;
typedef struct { float v[4]; } AionF32x4;
typedef struct { int32_t v[4]; } AionI32x4;
#endif

// --- Internal low-level vector loads/stores ---

static inline AionU8x16 aion_simd_raw_load_u8x16(const uint8_t* p) {
#ifdef AION_SIMD_NEON
    return vld1q_u8(p);
#elif defined(AION_SIMD_SSE2)
    return _mm_loadu_si128((const __m128i*)p);
#else
    AionU8x16 r; memcpy(r.v, p, 16); return r;
#endif
}

static inline void aion_simd_raw_store_u8x16(uint8_t* p, AionU8x16 v) {
#ifdef AION_SIMD_NEON
    vst1q_u8(p, v);
#elif defined(AION_SIMD_SSE2)
    _mm_storeu_si128((__m128i*)p, v);
#else
    memcpy(p, v.v, 16);
#endif
}

static inline AionU8x32 aion_simd_raw_load_u8x32(const uint8_t* p) {
    AionU8x32 r;
#ifdef AION_SIMD_NEON
    r.lo = vld1q_u8(p);
    r.hi = vld1q_u8(p + 16);
#elif defined(AION_SIMD_SSE2)
    r.lo = _mm_loadu_si128((const __m128i*)p);
    r.hi = _mm_loadu_si128((const __m128i*)(p + 16));
#else
    memcpy(r.v, p, 32);
#endif
    return r;
}

static inline void aion_simd_raw_store_u8x32(uint8_t* p, AionU8x32 v) {
#ifdef AION_SIMD_NEON
    vst1q_u8(p, v.lo);
    vst1q_u8(p + 16, v.hi);
#elif defined(AION_SIMD_SSE2)
    _mm_storeu_si128((__m128i*)p, v.lo);
    _mm_storeu_si128((__m128i*)(p + 16), v.hi);
#else
    memcpy(p, v.v, 32);
#endif
}

static inline AionF32x4 aion_simd_raw_load_f32x4(const float* p) {
#ifdef AION_SIMD_NEON
    return vld1q_f32(p);
#elif defined(AION_SIMD_SSE2)
    return _mm_loadu_ps(p);
#else
    AionF32x4 r; memcpy(r.v, p, 16); return r;
#endif
}

static inline void aion_simd_raw_store_f32x4(float* p, AionF32x4 v) {
#ifdef AION_SIMD_NEON
    vst1q_f32(p, v);
#elif defined(AION_SIMD_SSE2)
    _mm_storeu_ps(p, v);
#else
    memcpy(p, v.v, 16);
#endif
}

static inline AionI32x4 aion_simd_raw_load_i32x4(const int32_t* p) {
#ifdef AION_SIMD_NEON
    return vld1q_s32(p);
#elif defined(AION_SIMD_SSE2)
    return _mm_loadu_si128((const __m128i*)p);
#else
    AionI32x4 r; memcpy(r.v, p, 16); return r;
#endif
}

static inline void aion_simd_raw_store_i32x4(int32_t* p, AionI32x4 v) {
#ifdef AION_SIMD_NEON
    vst1q_s32(p, v);
#elif defined(AION_SIMD_SSE2)
    _mm_storeu_si128((__m128i*)p, v);
#else
    memcpy(p, v.v, 16);
#endif
}

// --- Checked & Proof-Elided Slice/String Loads & Stores ---

static inline AionU8x16 aion_simd_load_u8x16(AionSliceU8 s, int64_t pos) {
    if (s == NULL || s->len < 16 || pos < 0 || pos > s->len - 16) aion_fail(AION_MSG_SIMD_LOAD_U8X16);
    return aion_simd_raw_load_u8x16(s->data + pos);
}
static inline AionU8x16 aion_simd_load_u8x16_unchecked(AionSliceU8 s, int64_t pos) {
    return aion_simd_raw_load_u8x16(s->data + pos);
}
static inline AionU8x16 aion_simd_load_str_u8x16(AionStr s, int64_t pos) {
    if (s.len < 16 || pos < 0 || pos > s.len - 16) aion_fail(AION_MSG_SIMD_LOAD_STR_U8X16);
    return aion_simd_raw_load_u8x16((const uint8_t*)s.data + pos);
}
static inline AionU8x16 aion_simd_load_str_u8x16_unchecked(AionStr s, int64_t pos) {
    return aion_simd_raw_load_u8x16((const uint8_t*)s.data + pos);
}
static inline int64_t aion_simd_store_u8x16(AionSliceU8* sp, int64_t pos, AionU8x16 v) {
    AionSliceU8 s = AionSliceU8_cow(sp);
    if (s == NULL || s->len < 16 || pos < 0 || pos > s->len - 16) aion_fail(AION_MSG_SIMD_STORE_U8X16);
    aion_simd_raw_store_u8x16(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_u8x16_unchecked(AionSliceU8* sp, int64_t pos, AionU8x16 v) {
    AionSliceU8 s = AionSliceU8_cow(sp);
    aion_simd_raw_store_u8x16(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_u8x16_nocow(AionSliceU8 s, int64_t pos, AionU8x16 v) {
    if (s == NULL || s->len < 16 || pos < 0 || pos > s->len - 16) aion_fail(AION_MSG_SIMD_STORE_U8X16);
    aion_simd_raw_store_u8x16(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_u8x16_nocow_unchecked(AionSliceU8 s, int64_t pos, AionU8x16 v) {
    aion_simd_raw_store_u8x16(s->data + pos, v);
    return 0;
}

static inline AionU8x32 aion_simd_load_u8x32(AionSliceU8 s, int64_t pos) {
    if (s == NULL || s->len < 32 || pos < 0 || pos > s->len - 32) aion_fail(AION_MSG_SIMD_LOAD_U8X32);
    return aion_simd_raw_load_u8x32(s->data + pos);
}
static inline AionU8x32 aion_simd_load_u8x32_unchecked(AionSliceU8 s, int64_t pos) {
    return aion_simd_raw_load_u8x32(s->data + pos);
}
static inline AionU8x32 aion_simd_load_str_u8x32(AionStr s, int64_t pos) {
    if (s.len < 32 || pos < 0 || pos > s.len - 32) aion_fail(AION_MSG_SIMD_LOAD_STR_U8X32);
    return aion_simd_raw_load_u8x32((const uint8_t*)s.data + pos);
}
static inline AionU8x32 aion_simd_load_str_u8x32_unchecked(AionStr s, int64_t pos) {
    return aion_simd_raw_load_u8x32((const uint8_t*)s.data + pos);
}
static inline int64_t aion_simd_store_u8x32(AionSliceU8* sp, int64_t pos, AionU8x32 v) {
    AionSliceU8 s = AionSliceU8_cow(sp);
    if (s == NULL || s->len < 32 || pos < 0 || pos > s->len - 32) aion_fail(AION_MSG_SIMD_STORE_U8X32);
    aion_simd_raw_store_u8x32(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_u8x32_unchecked(AionSliceU8* sp, int64_t pos, AionU8x32 v) {
    AionSliceU8 s = AionSliceU8_cow(sp);
    aion_simd_raw_store_u8x32(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_u8x32_nocow(AionSliceU8 s, int64_t pos, AionU8x32 v) {
    if (s == NULL || s->len < 32 || pos < 0 || pos > s->len - 32) aion_fail(AION_MSG_SIMD_STORE_U8X32);
    aion_simd_raw_store_u8x32(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_u8x32_nocow_unchecked(AionSliceU8 s, int64_t pos, AionU8x32 v) {
    aion_simd_raw_store_u8x32(s->data + pos, v);
    return 0;
}

static inline AionF32x4 aion_simd_load_f32x4(AionSliceF32 s, int64_t pos) {
    if (s == NULL || s->len < 4 || pos < 0 || pos > s->len - 4) aion_fail(AION_MSG_SIMD_LOAD_F32X4);
    return aion_simd_raw_load_f32x4(s->data + pos);
}
static inline AionF32x4 aion_simd_load_f32x4_unchecked(AionSliceF32 s, int64_t pos) {
    return aion_simd_raw_load_f32x4(s->data + pos);
}
static inline int64_t aion_simd_store_f32x4(AionSliceF32* sp, int64_t pos, AionF32x4 v) {
    AionSliceF32 s = AionSliceF32_cow(sp);
    if (s == NULL || s->len < 4 || pos < 0 || pos > s->len - 4) aion_fail(AION_MSG_SIMD_STORE_F32X4);
    aion_simd_raw_store_f32x4(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_f32x4_unchecked(AionSliceF32* sp, int64_t pos, AionF32x4 v) {
    AionSliceF32 s = AionSliceF32_cow(sp);
    aion_simd_raw_store_f32x4(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_f32x4_nocow(AionSliceF32 s, int64_t pos, AionF32x4 v) {
    if (s == NULL || s->len < 4 || pos < 0 || pos > s->len - 4) aion_fail(AION_MSG_SIMD_STORE_F32X4);
    aion_simd_raw_store_f32x4(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_f32x4_nocow_unchecked(AionSliceF32 s, int64_t pos, AionF32x4 v) {
    aion_simd_raw_store_f32x4(s->data + pos, v);
    return 0;
}

// Note: aion_simd_load_i32x4[_unchecked] and aion_simd_store_i32x4[_unchecked]
// are emitted right after AionSlice_i32 by emitCustomSliceDef so AionSlice_i32
// never collides with programs that define []i32.

// --- Pure Register SIMD Ops: u8x16 ---

static inline AionU8x16 aion_simd_splat_u8x16(uint8_t x) {
#ifdef AION_SIMD_NEON
    return vdupq_n_u8(x);
#elif defined(AION_SIMD_SSE2)
    return _mm_set1_epi8((char)x);
#else
    AionU8x16 r; for (int i = 0; i < 16; i++) r.v[i] = x; return r;
#endif
}

static inline AionU8x16 aion_simd_eq_u8x16(AionU8x16 a, AionU8x16 b) {
#ifdef AION_SIMD_NEON
    return vceqq_u8(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_cmpeq_epi8(a, b);
#else
    AionU8x16 r; for (int i = 0; i < 16; i++) r.v[i] = (a.v[i] == b.v[i]) ? 0xFF : 0; return r;
#endif
}

static inline AionU8x16 aion_simd_lt_u8x16(AionU8x16 a, AionU8x16 b) {
#ifdef AION_SIMD_NEON
    return vcltq_u8(a, b);
#elif defined(AION_SIMD_SSE2)
    __m128i bias = _mm_set1_epi8((char)0x80);
    return _mm_cmplt_epi8(_mm_xor_si128(a, bias), _mm_xor_si128(b, bias));
#else
    AionU8x16 r; for (int i = 0; i < 16; i++) r.v[i] = (a.v[i] < b.v[i]) ? 0xFF : 0; return r;
#endif
}

static inline AionU8x16 aion_simd_gt_u8x16(AionU8x16 a, AionU8x16 b) {
#ifdef AION_SIMD_NEON
    return vcgtq_u8(a, b);
#elif defined(AION_SIMD_SSE2)
    __m128i bias = _mm_set1_epi8((char)0x80);
    return _mm_cmpgt_epi8(_mm_xor_si128(a, bias), _mm_xor_si128(b, bias));
#else
    AionU8x16 r; for (int i = 0; i < 16; i++) r.v[i] = (a.v[i] > b.v[i]) ? 0xFF : 0; return r;
#endif
}

static inline AionU8x16 aion_simd_and_u8x16(AionU8x16 a, AionU8x16 b) {
#ifdef AION_SIMD_NEON
    return vandq_u8(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_and_si128(a, b);
#else
    AionU8x16 r; for (int i = 0; i < 16; i++) r.v[i] = a.v[i] & b.v[i]; return r;
#endif
}

static inline AionU8x16 aion_simd_or_u8x16(AionU8x16 a, AionU8x16 b) {
#ifdef AION_SIMD_NEON
    return vorrq_u8(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_or_si128(a, b);
#else
    AionU8x16 r; for (int i = 0; i < 16; i++) r.v[i] = a.v[i] | b.v[i]; return r;
#endif
}

static inline AionU8x16 aion_simd_xor_u8x16(AionU8x16 a, AionU8x16 b) {
#ifdef AION_SIMD_NEON
    return veorq_u8(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_xor_si128(a, b);
#else
    AionU8x16 r; for (int i = 0; i < 16; i++) r.v[i] = a.v[i] ^ b.v[i]; return r;
#endif
}

static inline AionU8x16 aion_simd_add_u8x16(AionU8x16 a, AionU8x16 b) {
#ifdef AION_SIMD_NEON
    return vaddq_u8(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_add_epi8(a, b);
#else
    AionU8x16 r; for (int i = 0; i < 16; i++) r.v[i] = (uint8_t)(a.v[i] + b.v[i]); return r;
#endif
}

static inline AionU8x16 aion_simd_sub_u8x16(AionU8x16 a, AionU8x16 b) {
#ifdef AION_SIMD_NEON
    return vsubq_u8(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_sub_epi8(a, b);
#else
    AionU8x16 r; for (int i = 0; i < 16; i++) r.v[i] = (uint8_t)(a.v[i] - b.v[i]); return r;
#endif
}

static inline uint32_t aion_simd_movemask_u8x16(AionU8x16 v) {
#ifdef AION_SIMD_NEON
    static const uint8_t weights[16] = {1,2,4,8,16,32,64,128, 1,2,4,8,16,32,64,128};
    uint8x16_t msb = vshrq_n_u8(v, 7);
    uint8x16_t bits = vmulq_u8(msb, vld1q_u8(weights));
    uint32_t lo = (uint32_t)vaddv_u8(vget_low_u8(bits));
    uint32_t hi = (uint32_t)vaddv_u8(vget_high_u8(bits));
    return lo | (hi << 8);
#elif defined(AION_SIMD_SSE2)
    return (uint32_t)_mm_movemask_epi8(v);
#else
    uint32_t m = 0;
    for (int i = 0; i < 16; i++) if (v.v[i] & 0x80) m |= (1u << i);
    return m;
#endif
}

static inline int aion_simd_any_u8x16(AionU8x16 v) {
#ifdef AION_SIMD_NEON
    return vmaxvq_u8(v) != 0;
#elif defined(AION_SIMD_SSE2)
    return _mm_movemask_epi8(_mm_cmpeq_epi8(v, _mm_setzero_si128())) != 0xFFFF;
#else
    uint8_t acc = 0; for (int i = 0; i < 16; i++) acc |= v.v[i]; return acc != 0;
#endif
}

static inline int64_t aion_simd_sum_u8x16(AionU8x16 v) {
#ifdef AION_SIMD_NEON
    return (int64_t)vaddlvq_u8(v);
#elif defined(AION_SIMD_SSE2)
    __m128i sad = _mm_sad_epu8(v, _mm_setzero_si128());
    return (int64_t)_mm_cvtsi128_si32(sad) + (int64_t)_mm_cvtsi128_si32(_mm_srli_si128(sad, 8));
#else
    int64_t s = 0; for (int i = 0; i < 16; i++) s += (int64_t)v.v[i]; return s;
#endif
}

static inline int32_t aion_simd_dot_i8x16(AionU8x16 a, AionU8x16 b) {
#ifdef AION_SIMD_NEON
    int8x16_t sa = vreinterpretq_s8_u8(a);
    int8x16_t sb = vreinterpretq_s8_u8(b);
    int16x8_t p_lo = vmull_s8(vget_low_s8(sa), vget_low_s8(sb));
    int16x8_t p_hi = vmull_s8(vget_high_s8(sa), vget_high_s8(sb));
    int32x4_t sum = vaddq_s32(vpaddlq_s16(p_lo), vpaddlq_s16(p_hi));
    return vaddvq_s32(sum);
#else
    uint8_t ba[16], bb[16];
    aion_simd_raw_store_u8x16(ba, a);
    aion_simd_raw_store_u8x16(bb, b);
    int32_t s = 0;
    for (int i = 0; i < 16; i++) s += (int32_t)(int8_t)ba[i] * (int32_t)(int8_t)bb[i];
    return s;
#endif
}

// --- Pure Register SIMD Ops: u8x32 ---

static inline AionU8x32 aion_simd_splat_u8x32(uint8_t x) {
    AionU8x32 r;
#if defined(AION_SIMD_NEON) || defined(AION_SIMD_SSE2)
    r.lo = aion_simd_splat_u8x16(x);
    r.hi = r.lo;
#else
    for (int i = 0; i < 32; i++) r.v[i] = x;
#endif
    return r;
}

static inline AionU8x32 aion_simd_eq_u8x32(AionU8x32 a, AionU8x32 b) {
    AionU8x32 r;
#if defined(AION_SIMD_NEON) || defined(AION_SIMD_SSE2)
    r.lo = aion_simd_eq_u8x16(a.lo, b.lo);
    r.hi = aion_simd_eq_u8x16(a.hi, b.hi);
#else
    for (int i = 0; i < 32; i++) r.v[i] = (a.v[i] == b.v[i]) ? 0xFF : 0;
#endif
    return r;
}

static inline AionU8x32 aion_simd_lt_u8x32(AionU8x32 a, AionU8x32 b) {
    AionU8x32 r;
#if defined(AION_SIMD_NEON) || defined(AION_SIMD_SSE2)
    r.lo = aion_simd_lt_u8x16(a.lo, b.lo);
    r.hi = aion_simd_lt_u8x16(a.hi, b.hi);
#else
    for (int i = 0; i < 32; i++) r.v[i] = (a.v[i] < b.v[i]) ? 0xFF : 0;
#endif
    return r;
}

static inline AionU8x32 aion_simd_gt_u8x32(AionU8x32 a, AionU8x32 b) {
    AionU8x32 r;
#if defined(AION_SIMD_NEON) || defined(AION_SIMD_SSE2)
    r.lo = aion_simd_gt_u8x16(a.lo, b.lo);
    r.hi = aion_simd_gt_u8x16(a.hi, b.hi);
#else
    for (int i = 0; i < 32; i++) r.v[i] = (a.v[i] > b.v[i]) ? 0xFF : 0;
#endif
    return r;
}

static inline AionU8x32 aion_simd_and_u8x32(AionU8x32 a, AionU8x32 b) {
    AionU8x32 r;
#if defined(AION_SIMD_NEON) || defined(AION_SIMD_SSE2)
    r.lo = aion_simd_and_u8x16(a.lo, b.lo);
    r.hi = aion_simd_and_u8x16(a.hi, b.hi);
#else
    for (int i = 0; i < 32; i++) r.v[i] = a.v[i] & b.v[i];
#endif
    return r;
}

static inline AionU8x32 aion_simd_or_u8x32(AionU8x32 a, AionU8x32 b) {
    AionU8x32 r;
#if defined(AION_SIMD_NEON) || defined(AION_SIMD_SSE2)
    r.lo = aion_simd_or_u8x16(a.lo, b.lo);
    r.hi = aion_simd_or_u8x16(a.hi, b.hi);
#else
    for (int i = 0; i < 32; i++) r.v[i] = a.v[i] | b.v[i];
#endif
    return r;
}

static inline AionU8x32 aion_simd_xor_u8x32(AionU8x32 a, AionU8x32 b) {
    AionU8x32 r;
#if defined(AION_SIMD_NEON) || defined(AION_SIMD_SSE2)
    r.lo = aion_simd_xor_u8x16(a.lo, b.lo);
    r.hi = aion_simd_xor_u8x16(a.hi, b.hi);
#else
    for (int i = 0; i < 32; i++) r.v[i] = a.v[i] ^ b.v[i];
#endif
    return r;
}

static inline uint32_t aion_simd_movemask_u8x32(AionU8x32 v) {
#if defined(AION_SIMD_NEON) || defined(AION_SIMD_SSE2)
    return aion_simd_movemask_u8x16(v.lo) | (aion_simd_movemask_u8x16(v.hi) << 16);
#else
    uint32_t m = 0;
    for (int i = 0; i < 32; i++) if (v.v[i] & 0x80) m |= (1u << i);
    return m;
#endif
}

static inline int aion_simd_any_u8x32(AionU8x32 v) {
#if defined(AION_SIMD_NEON) || defined(AION_SIMD_SSE2)
    return aion_simd_any_u8x16(aion_simd_or_u8x16(v.lo, v.hi));
#else
    uint8_t acc = 0; for (int i = 0; i < 32; i++) acc |= v.v[i]; return acc != 0;
#endif
}

static inline int64_t aion_simd_sum_u8x32(AionU8x32 v) {
#if defined(AION_SIMD_NEON) || defined(AION_SIMD_SSE2)
    return aion_simd_sum_u8x16(v.lo) + aion_simd_sum_u8x16(v.hi);
#else
    int64_t s = 0; for (int i = 0; i < 32; i++) s += (int64_t)v.v[i]; return s;
#endif
}

// --- Pure Register SIMD Ops: f32x4 ---

static inline AionF32x4 aion_simd_splat_f32x4(float x) {
#ifdef AION_SIMD_NEON
    return vdupq_n_f32(x);
#elif defined(AION_SIMD_SSE2)
    return _mm_set1_ps(x);
#else
    AionF32x4 r; r.v[0]=x; r.v[1]=x; r.v[2]=x; r.v[3]=x; return r;
#endif
}

static inline AionF32x4 aion_simd_add_f32x4(AionF32x4 a, AionF32x4 b) {
#ifdef AION_SIMD_NEON
    return vaddq_f32(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_add_ps(a, b);
#else
    AionF32x4 r; for (int i = 0; i < 4; i++) r.v[i] = a.v[i] + b.v[i]; return r;
#endif
}

static inline AionF32x4 aion_simd_sub_f32x4(AionF32x4 a, AionF32x4 b) {
#ifdef AION_SIMD_NEON
    return vsubq_f32(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_sub_ps(a, b);
#else
    AionF32x4 r; for (int i = 0; i < 4; i++) r.v[i] = a.v[i] - b.v[i]; return r;
#endif
}

static inline AionF32x4 aion_simd_mul_f32x4(AionF32x4 a, AionF32x4 b) {
#ifdef AION_SIMD_NEON
    return vmulq_f32(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_mul_ps(a, b);
#else
    AionF32x4 r; for (int i = 0; i < 4; i++) r.v[i] = a.v[i] * b.v[i]; return r;
#endif
}

static inline AionF32x4 aion_simd_fma_f32x4(AionF32x4 a, AionF32x4 b, AionF32x4 acc) {
#ifdef AION_SIMD_NEON
    return vfmaq_f32(acc, a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_add_ps(_mm_mul_ps(a, b), acc);
#else
    AionF32x4 r; for (int i = 0; i < 4; i++) r.v[i] = a.v[i] * b.v[i] + acc.v[i]; return r;
#endif
}

static inline AionF32x4 aion_simd_min_f32x4(AionF32x4 a, AionF32x4 b) {
#ifdef AION_SIMD_NEON
    return vminq_f32(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_min_ps(a, b);
#else
    AionF32x4 r; for (int i = 0; i < 4; i++) r.v[i] = a.v[i] < b.v[i] ? a.v[i] : b.v[i]; return r;
#endif
}

static inline AionF32x4 aion_simd_max_f32x4(AionF32x4 a, AionF32x4 b) {
#ifdef AION_SIMD_NEON
    return vmaxq_f32(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_max_ps(a, b);
#else
    AionF32x4 r; for (int i = 0; i < 4; i++) r.v[i] = a.v[i] > b.v[i] ? a.v[i] : b.v[i]; return r;
#endif
}

static inline float aion_simd_hsum_f32x4(AionF32x4 v) {
#ifdef AION_SIMD_NEON
    return vaddvq_f32(v);
#elif defined(AION_SIMD_SSE2)
    float tmp[4]; _mm_storeu_ps(tmp, v); return (tmp[0] + tmp[1]) + (tmp[2] + tmp[3]);
#else
    return (v.v[0] + v.v[1]) + (v.v[2] + v.v[3]);
#endif
}

// --- Pure Register SIMD Ops: i32x4 ---

static inline AionI32x4 aion_simd_splat_i32x4(int32_t x) {
#ifdef AION_SIMD_NEON
    return vdupq_n_s32(x);
#elif defined(AION_SIMD_SSE2)
    return _mm_set1_epi32(x);
#else
    AionI32x4 r; r.v[0]=x; r.v[1]=x; r.v[2]=x; r.v[3]=x; return r;
#endif
}

static inline AionI32x4 aion_simd_add_i32x4(AionI32x4 a, AionI32x4 b) {
#ifdef AION_SIMD_NEON
    return vaddq_s32(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_add_epi32(a, b);
#else
    AionI32x4 r; for (int i = 0; i < 4; i++) r.v[i] = (int32_t)((uint32_t)a.v[i] + (uint32_t)b.v[i]); return r;
#endif
}

static inline AionI32x4 aion_simd_sub_i32x4(AionI32x4 a, AionI32x4 b) {
#ifdef AION_SIMD_NEON
    return vsubq_s32(a, b);
#elif defined(AION_SIMD_SSE2)
    return _mm_sub_epi32(a, b);
#else
    AionI32x4 r; for (int i = 0; i < 4; i++) r.v[i] = (int32_t)((uint32_t)a.v[i] - (uint32_t)b.v[i]); return r;
#endif
}

static inline AionI32x4 aion_simd_mul_i32x4(AionI32x4 a, AionI32x4 b) {
#ifdef AION_SIMD_NEON
    return vmulq_s32(a, b);
#else
    int32_t ta[4], tb[4], tr[4];
    aion_simd_raw_store_i32x4(ta, a);
    aion_simd_raw_store_i32x4(tb, b);
    for (int i = 0; i < 4; i++) tr[i] = (int32_t)((uint32_t)ta[i] * (uint32_t)tb[i]);
    return aion_simd_raw_load_i32x4(tr);
#endif
}

static inline int64_t aion_simd_hsum_i32x4(AionI32x4 v) {
#ifdef AION_SIMD_NEON
    return (int64_t)vaddlvq_s32(v);
#else
    int32_t tmp[4];
    aion_simd_raw_store_i32x4(tmp, v);
    return (int64_t)tmp[0] + (int64_t)tmp[1] + (int64_t)tmp[2] + (int64_t)tmp[3];
#endif
}

// --- Bitmask Helpers ---

static inline int64_t aion_simd_ctz_u32(uint32_t m) {
    if (m == 0) return 32;
#if defined(__GNUC__) || defined(__clang__)
    return (int64_t)__builtin_ctz(m);
#else
    int64_t n = 0; while ((m & 1u) == 0) { m >>= 1; n++; } return n;
#endif
}

static inline int64_t aion_simd_popcount_u32(uint32_t m) {
#if defined(__GNUC__) || defined(__clang__)
    return (int64_t)__builtin_popcount(m);
#else
    int64_t c = 0; while (m) { m &= m - 1; c++; } return c;
#endif
}
`

const aionCSimdI32SliceHelpers = `
#ifdef AION_SIMD_RUNTIME_INCLUDED
static inline AionI32x4 aion_simd_load_i32x4(AionSlice_i32 s, int64_t pos) {
    if (s == NULL || s->len < 4 || pos < 0 || pos > s->len - 4) aion_fail(AION_MSG_SIMD_LOAD_I32X4);
    return aion_simd_raw_load_i32x4(s->data + pos);
}
static inline AionI32x4 aion_simd_load_i32x4_unchecked(AionSlice_i32 s, int64_t pos) {
    return aion_simd_raw_load_i32x4(s->data + pos);
}
static inline int64_t aion_simd_store_i32x4(AionSlice_i32* sp, int64_t pos, AionI32x4 v) {
    AionSlice_i32 s = AionSlice_i32_cow(sp);
    if (s == NULL || s->len < 4 || pos < 0 || pos > s->len - 4) aion_fail(AION_MSG_SIMD_STORE_I32X4);
    aion_simd_raw_store_i32x4(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_i32x4_unchecked(AionSlice_i32* sp, int64_t pos, AionI32x4 v) {
    AionSlice_i32 s = AionSlice_i32_cow(sp);
    aion_simd_raw_store_i32x4(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_i32x4_nocow(AionSlice_i32 s, int64_t pos, AionI32x4 v) {
    if (s == NULL || s->len < 4 || pos < 0 || pos > s->len - 4) aion_fail(AION_MSG_SIMD_STORE_I32X4);
    aion_simd_raw_store_i32x4(s->data + pos, v);
    return 0;
}
static inline int64_t aion_simd_store_i32x4_nocow_unchecked(AionSlice_i32 s, int64_t pos, AionI32x4 v) {
    aion_simd_raw_store_i32x4(s->data + pos, v);
    return 0;
}
#endif
`

func init() {
	for k, v := range simdBuiltinSigs {
		builtinSigs[k] = v
	}
}

func (g *cgen) emitSimdCall(ex *CallExpr, argv func(int) (string, string)) (string, string) {
	sig := simdBuiltinSigs[ex.Callee]
	wantArgs := strings.Fields(sig.args)
	if len(ex.Args) != len(wantArgs) {
		g.fail(ex.Span, "%s expects %d arguments, got %d", ex.Callee, len(wantArgs), len(ex.Args))
		return "0LL", "i64"
	}
	if _, isMem := simdLoadStoreWidth(ex.Callee); isMem {
		im := g.meaning.Indexes[ex]
		if im == nil || im.Check == nil {
			g.fail(ex.Span, "internal: missing lowered SIMD check for %s", ex.Callee)
			return "0LL", "i64"
		}
		proven := im.Check.IsProven()
		if g.elisions != nil {
			if proven {
				g.elisions.Stats.SimdElided++
			} else {
				g.elisions.Stats.SimdKept++
			}
		}
		sfx := ""
		if proven {
			sfx = "_unchecked"
		}
		if isSimdStoreBuiltin(ex.Callee) {
			pc, pt := argv(1)
			vc, _ := argv(2)
			if !noProofOptFlag {
				if id, isID := ex.Args[0].Expr.(*IdentExpr); isID && g.cowKnownUnique[id.Name] {
					if sv := g.find(id.Name); sv != nil {
						if g.elisions != nil {
							g.elisions.Stats.CowElided++
						}
						return g.afterBuiltin(ex, fmt.Sprintf("aion_%s_nocow%s(%s, %s, %s)", ex.Callee, sfx, sv.ref(), g.val(pc, pt, "i64"), vc), nil), "i64"
					}
				}
			}
			if g.elisions != nil {
				g.elisions.Stats.CowKept++
			}
			var addr string
			var ok bool
			near := g.collectAround(func() { addr, _, ok = g.lvalueAddr(ex.Args[0].Expr) })
			if !ok {
				g.fail(ex.Span, "%s requires an addressable destination slice", ex.Callee)
				return "0LL", "i64"
			}
			return g.afterBuiltin(ex, fmt.Sprintf("aion_%s%s(%s, %s, %s)", ex.Callee, sfx, addr, g.val(pc, pt, "i64"), vc), near), "i64"
		}
		bc, _ := argv(0)
		pc, pt := argv(1)
		return fmt.Sprintf("aion_%s%s(%s, %s)", ex.Callee, sfx, bc, g.val(pc, pt, "i64")), sig.ret
	}
	cargs := make([]string, len(wantArgs))
	for i, w := range wantArgs {
		ac, at := argv(i)
		switch w {
		case "u8", "u32", "i32", "i64", "f32":
			cargs[i] = g.val(ac, at, w)
		default:
			cargs[i] = ac
		}
	}
	return fmt.Sprintf("aion_%s(%s)", ex.Callee, strings.Join(cargs, ", ")), sig.ret
}
