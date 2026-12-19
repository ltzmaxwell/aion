#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#if defined(__aarch64__) || defined(_M_ARM64)
#include <arm_neon.h>
#define BENCH_NEON 1
static inline uint32_t neon_movemask_u8x16(uint8x16_t v) {
    static const uint8_t weights[16] = {1,2,4,8,16,32,64,128, 1,2,4,8,16,32,64,128};
    uint8x16_t bits = vmulq_u8(vshrq_n_u8(v, 7), vld1q_u8(weights));
    return (uint32_t)vaddv_u8(vget_low_u8(bits)) | ((uint32_t)vaddv_u8(vget_high_u8(bits)) << 8);
}
#elif defined(__SSE2__)
#include <emmintrin.h>
#define BENCH_SSE2 1
#endif

static int64_t find_json_special(const uint8_t* buf, int64_t n, int64_t start) {
    int64_t i = start;
#ifdef BENCH_NEON
    uint8x16_t vq = vdupq_n_u8(34);
    uint8x16_t vs = vdupq_n_u8(92);
    uint8x16_t vc = vdupq_n_u8(32);
    while (n - i >= 32) {
        uint8x16_t lo = vld1q_u8(buf + i);
        uint8x16_t hi = vld1q_u8(buf + i + 16);
        uint8x16_t hlo = vorrq_u8(vorrq_u8(vceqq_u8(lo, vq), vceqq_u8(lo, vs)), vcltq_u8(lo, vc));
        uint8x16_t hhi = vorrq_u8(vorrq_u8(vceqq_u8(hi, vq), vceqq_u8(hi, vs)), vcltq_u8(hi, vc));
        uint32_t m = neon_movemask_u8x16(hlo) | (neon_movemask_u8x16(hhi) << 16);
        if (m != 0) return i + (int64_t)__builtin_ctz(m);
        i += 32;
    }
#elif defined(BENCH_SSE2)
    __m128i vq = _mm_set1_epi8(34);
    __m128i vs = _mm_set1_epi8(92);
    __m128i vc = _mm_set1_epi8((char)(32 ^ 0x80));
    __m128i bias = _mm_set1_epi8((char)0x80);
    while (n - i >= 32) {
        __m128i lo = _mm_loadu_si128((const __m128i*)(buf + i));
        __m128i hi = _mm_loadu_si128((const __m128i*)(buf + i + 16));
        __m128i hlo = _mm_or_si128(_mm_or_si128(_mm_cmpeq_epi8(lo, vq), _mm_cmpeq_epi8(lo, vs)),
                                   _mm_cmplt_epi8(_mm_xor_si128(lo, bias), vc));
        __m128i hhi = _mm_or_si128(_mm_or_si128(_mm_cmpeq_epi8(hi, vq), _mm_cmpeq_epi8(hi, vs)),
                                   _mm_cmplt_epi8(_mm_xor_si128(hi, bias), vc));
        uint32_t m = (uint32_t)_mm_movemask_epi8(hlo) | ((uint32_t)_mm_movemask_epi8(hhi) << 16);
        if (m != 0) return i + (int64_t)__builtin_ctz(m);
        i += 32;
    }
#endif
    while (i < n) {
        uint8_t b = buf[i];
        if (b == 34 || b == 92 || b < 32) return i;
        i++;
    }
    return n;
}

static int64_t scan_all_json_specials(const uint8_t* buf, int64_t n) {
    int64_t pos = 0;
    uint64_t acc = 0;
    while (pos < n) {
        int64_t hit = find_json_special(buf, n, pos);
        if (hit < n) {
            acc += (uint64_t)(hit + 1);
            pos = hit + 1;
        } else {
            pos = n;
        }
    }
    return (int64_t)acc;
}

static int64_t count_byte(const uint8_t* buf, int64_t n, uint8_t target) {
    int64_t i = 0;
    int64_t total = 0;
#ifdef BENCH_NEON
    uint8x16_t vt = vdupq_n_u8(target);
    while (n - i >= 32) {
        uint8x16_t lo = vceqq_u8(vld1q_u8(buf + i), vt);
        uint8x16_t hi = vceqq_u8(vld1q_u8(buf + i + 16), vt);
        uint32_t m = neon_movemask_u8x16(lo) | (neon_movemask_u8x16(hi) << 16);
        total += (int64_t)__builtin_popcount(m);
        i += 32;
    }
#elif defined(BENCH_SSE2)
    __m128i vt = _mm_set1_epi8((char)target);
    while (n - i >= 32) {
        __m128i lo = _mm_cmpeq_epi8(_mm_loadu_si128((const __m128i*)(buf + i)), vt);
        __m128i hi = _mm_cmpeq_epi8(_mm_loadu_si128((const __m128i*)(buf + i + 16)), vt);
        uint32_t m = (uint32_t)_mm_movemask_epi8(lo) | ((uint32_t)_mm_movemask_epi8(hi) << 16);
        total += (int64_t)__builtin_popcount(m);
        i += 32;
    }
#endif
    while (i < n) {
        if (buf[i] == target) total++;
        i++;
    }
    return total;
}

static int64_t xor_and_sum(uint8_t* restrict dst, const uint8_t* a, const uint8_t* b, int64_t n) {
    int64_t i = 0;
    int64_t total = 0;
#ifdef BENCH_NEON
    while (n - i >= 32) {
        uint8x16_t lo = veorq_u8(vld1q_u8(a + i), vld1q_u8(b + i));
        uint8x16_t hi = veorq_u8(vld1q_u8(a + i + 16), vld1q_u8(b + i + 16));
        vst1q_u8(dst + i, lo);
        vst1q_u8(dst + i + 16, hi);
        total += (int64_t)vaddlvq_u8(lo) + (int64_t)vaddlvq_u8(hi);
        i += 32;
    }
#elif defined(BENCH_SSE2)
    while (n - i >= 32) {
        __m128i lo = _mm_xor_si128(_mm_loadu_si128((const __m128i*)(a + i)), _mm_loadu_si128((const __m128i*)(b + i)));
        __m128i hi = _mm_xor_si128(_mm_loadu_si128((const __m128i*)(a + i + 16)), _mm_loadu_si128((const __m128i*)(b + i + 16)));
        _mm_storeu_si128((__m128i*)(dst + i), lo);
        _mm_storeu_si128((__m128i*)(dst + i + 16), hi);
        __m128i z = _mm_setzero_si128();
        __m128i s0 = _mm_sad_epu8(lo, z);
        __m128i s1 = _mm_sad_epu8(hi, z);
        total += (int64_t)_mm_cvtsi128_si32(s0) + (int64_t)_mm_cvtsi128_si32(_mm_srli_si128(s0, 8));
        total += (int64_t)_mm_cvtsi128_si32(s1) + (int64_t)_mm_cvtsi128_si32(_mm_srli_si128(s1, 8));
        i += 32;
    }
#endif
    while (i < n) {
        uint8_t x = a[i] ^ b[i];
        dst[i] = x;
        total += (int64_t)x;
        i++;
    }
    return total;
}

int main(int argc, char** argv) {
    const int64_t n = 65536;
    int64_t rounds = 4000;
    if (argc >= 2 && strcmp(argv[1], "--smoke") == 0) rounds = 100;

    uint8_t* buf = (uint8_t*)malloc((size_t)n);
    uint8_t* mask = (uint8_t*)malloc((size_t)n);
    uint8_t* dst = (uint8_t*)malloc((size_t)n);
    for (int64_t i = 0; i < n; i++) {
        buf[i] = (uint8_t)(65 + (i % 26));
        mask[i] = (uint8_t)((i * 37 + 11) & 255);
    }
    for (int64_t j = 211; j < n; j += 251) buf[j] = 34;
    for (int64_t j = 509; j < n; j += 769) buf[j] = 92;
    for (int64_t j = 1021; j < n; j += 1543) buf[j] = 10;

    uint64_t checksum = 0;
    for (int64_t r = 0; r < rounds; r++) {
        int64_t idx = (r * 997) & 65535;
        uint8_t old = buf[idx];
        buf[idx] = 34;

        uint64_t acc = (uint64_t)scan_all_json_specials(buf, n);
        acc += (uint64_t)count_byte(buf, n, 34);
        acc += (uint64_t)xor_and_sum(dst, buf, mask, n);

        buf[idx] = old;
        checksum = checksum * 31ULL + acc;
    }
    printf("CHECKSUM=%lld\n", (long long)(int64_t)checksum);
    free(buf);
    free(mask);
    free(dst);
    return 0;
}
