package main

// Zero-dependency RFC 8032 Ed25519 runtime (SHA-512 + TweetNaCl Curve25519 Edwards arithmetic).
const aionCCryptoRuntime = `
static const uint64_t aion_sha512_k[80] = {
    0x428a2f98d728ae22ULL, 0x7137449123ef65cdULL, 0xb5c0fbcfec4d3b2fULL, 0xe9b5dba58189dbbcULL,
    0x3956c25bf348b538ULL, 0x59f111f1b605d019ULL, 0x923f82a4af194f9bULL, 0xab1c5ed5da6d8118ULL,
    0xd807aa98a3030242ULL, 0x12835b0145706fbeULL, 0x243185be4ee4b28cULL, 0x550c7dc3d5ffb4e2ULL,
    0x72be5d74f27b896fULL, 0x80deb1fe3b1696b1ULL, 0x9bdc06a725c71235ULL, 0xc19bf174cf692694ULL,
    0xe49b69c19ef14ad2ULL, 0xefbe4786384f25e3ULL, 0x0fc19dc68b8cd5b5ULL, 0x240ca1cc77ac9c65ULL,
    0x2de92c6f592b0275ULL, 0x4a7484aa6ea6e483ULL, 0x5cb0a9dcbd41fbd4ULL, 0x76f988da831153b5ULL,
    0x983e5152ee66dfabULL, 0xa831c66d2db43210ULL, 0xb00327c898fb213fULL, 0xbf597fc7beef0ee4ULL,
    0xc6e00bf33da88fc2ULL, 0xd5a79147930aa725ULL, 0x06ca6351e003826fULL, 0x142929670a0e6e70ULL,
    0x27b70a8546d22ffcULL, 0x2e1b21385c26c926ULL, 0x4d2c6dfc5ac42aedULL, 0x53380d139d95b3dfULL,
    0x650a73548baf63deULL, 0x766a0abb3c77b2a8ULL, 0x81c2c92e47edaee6ULL, 0x92722c851482353bULL,
    0xa2bfe8a14cf10364ULL, 0xa81a664bbc423001ULL, 0xc24b8b70d0f89791ULL, 0xc76c51a30654be30ULL,
    0xd192e819d6ef5218ULL, 0xd69906245565a910ULL, 0xf40e35855771202aULL, 0x106aa07032bbd1b8ULL,
    0x19a4c116b8d2d0c8ULL, 0x1e376c085141ab53ULL, 0x2748774cdf8eeb99ULL, 0x34b0bcb5e19b48a8ULL,
    0x391c0cb3c5c95a63ULL, 0x4ed8aa4ae3418acbULL, 0x5b9cca4f7763e373ULL, 0x682e6ff3d6b2b8a3ULL,
    0x748f82ee5defb2fcULL, 0x78a5636f43172f60ULL, 0x84c87814a1f0ab72ULL, 0x8cc702081a6439ecULL,
    0x90befffa23631e28ULL, 0xa4506cebde82bde9ULL, 0xbef9a3f7b2c67915ULL, 0xc67178f2e372532bULL,
    0xca273eceea26619cULL, 0xd186b8c721c0c207ULL, 0xeada7dd6cde0eb1eULL, 0xf57d4f7fee6ed178ULL,
    0x06f067aa72176fbaULL, 0x0a637dc5a2c898a6ULL, 0x113f9804bef90daeULL, 0x1b710b35131c471bULL,
    0x28db77f523047d84ULL, 0x32caab7b40c72493ULL, 0x3c9ebe0a15c9bebcULL, 0x431d67c49c100d4cULL,
    0x4cc5d4becb3e42b6ULL, 0x597f299cfc657e2aULL, 0x5fcb6fab3ad6faecULL, 0x6c44198c4a475817ULL
};

static inline uint64_t aion_rotr64(uint64_t x, int c) { return (x >> c) | (x << (64 - c)); }

static void aion_sha512_compress(uint64_t s[8], const uint8_t b[128]) {
    uint64_t w[80];
    for (int i = 0; i < 16; i++) {
        w[i] = ((uint64_t)b[8*i] << 56) | ((uint64_t)b[8*i+1] << 48) | ((uint64_t)b[8*i+2] << 40) | ((uint64_t)b[8*i+3] << 32) |
               ((uint64_t)b[8*i+4] << 24) | ((uint64_t)b[8*i+5] << 16) | ((uint64_t)b[8*i+6] << 8) | (uint64_t)b[8*i+7];
    }
    for (int i = 16; i < 80; i++) {
        uint64_t s0 = aion_rotr64(w[i-15], 1) ^ aion_rotr64(w[i-15], 8) ^ (w[i-15] >> 7);
        uint64_t s1 = aion_rotr64(w[i-2], 19) ^ aion_rotr64(w[i-2], 61) ^ (w[i-2] >> 6);
        w[i] = w[i-16] + s0 + w[i-7] + s1;
    }
    uint64_t a=s[0], b0=s[1], c=s[2], d=s[3], e=s[4], f=s[5], g=s[6], h=s[7];
    for (int i = 0; i < 80; i++) {
        uint64_t S1 = aion_rotr64(e, 14) ^ aion_rotr64(e, 18) ^ aion_rotr64(e, 41);
        uint64_t ch = (e & f) ^ ((~e) & g);
        uint64_t t1 = h + S1 + ch + aion_sha512_k[i] + w[i];
        uint64_t S0 = aion_rotr64(a, 28) ^ aion_rotr64(a, 34) ^ aion_rotr64(a, 39);
        uint64_t maj = (a & b0) ^ (a & c) ^ (b0 & c);
        uint64_t t2 = S0 + maj;
        h = g; g = f; f = e; e = d + t1;
        d = c; c = b0; b0 = a; a = t1 + t2;
    }
    s[0]+=a; s[1]+=b0; s[2]+=c; s[3]+=d; s[4]+=e; s[5]+=f; s[6]+=g; s[7]+=h;
}

static void aion_sha512(uint8_t out[64], const uint8_t* m, size_t n) {
    uint64_t s[8] = {
        0x6a09e667f3bcc908ULL, 0xbb67ae8584caa73bULL, 0x3c6ef372fe94f82bULL, 0xa54ff53a5f1d36f1ULL,
        0x510e527fade682d1ULL, 0x9b05688c2b3e6c1fULL, 0x1f83d9abfb41bd6bULL, 0x5be0cd19137e2179ULL
    };
    size_t pos = 0;
    while (pos + 128 <= n) { aion_sha512_compress(s, m + pos); pos += 128; }
    uint8_t blk[128];
    size_t rem = n - pos;
    memset(blk, 0, sizeof(blk));
    if (rem > 0) memcpy(blk, m + pos, rem);
    blk[rem] = 0x80;
    if (rem >= 112) { aion_sha512_compress(s, blk); memset(blk, 0, sizeof(blk)); }
    uint64_t bitlen = (uint64_t)n * 8ULL;
    for (int i = 0; i < 8; i++) blk[120 + i] = (uint8_t)(bitlen >> (56 - 8*i));
    aion_sha512_compress(s, blk);
    for (int i = 0; i < 8; i++)
        for (int j = 0; j < 8; j++)
            out[8*i + j] = (uint8_t)(s[i] >> (56 - 8*j));
}

// TweetNaCl-style Ed25519 field arithmetic GF(2^255 - 19) in 16x16-bit limbs
typedef int64_t aion_gf[16];
static const aion_gf aion_gf0 = {0};
static const aion_gf aion_gf1 = {1};
static const aion_gf aion_D  = {0x78a3, 0x1359, 0x4dca, 0x75eb, 0xd8ab, 0x4141, 0x0a4d, 0x0070, 0xe898, 0x7779, 0x4079, 0x8cc7, 0xfe73, 0x2b6f, 0x6cee, 0x5203};
static const aion_gf aion_D2 = {0xf159, 0x26b2, 0x9b94, 0xebd6, 0xb156, 0x8283, 0x149a, 0x00e0, 0xd130, 0xeef3, 0x80f2, 0x198e, 0xfce7, 0x56df, 0xd9dc, 0x2406};
static const aion_gf aion_X  = {0xd51a, 0x8f25, 0x2d60, 0xc956, 0xa7b2, 0x9525, 0xc760, 0x692c, 0xdc5c, 0xfdd6, 0xe231, 0xc0a4, 0x53fe, 0xcd6e, 0x36d3, 0x2169};
static const aion_gf aion_Y  = {0x6658, 0x6666, 0x6666, 0x6666, 0x6666, 0x6666, 0x6666, 0x6666, 0x6666, 0x6666, 0x6666, 0x6666, 0x6666, 0x6666, 0x6666, 0x6666};
static const aion_gf aion_I  = {0xa0b0, 0x4a0e, 0x1b27, 0xc4ee, 0xe478, 0xad2f, 0x1806, 0x2f43, 0xd7a7, 0x3dfb, 0x0099, 0x2b4d, 0xdf0b, 0x4fc1, 0x2480, 0x2b83};

static void aion_set25519(aion_gf r, const aion_gf a) { for (int i = 0; i < 16; i++) r[i] = a[i]; }
static void aion_car25519(aion_gf o) {
    for (int i = 0; i < 16; i++) {
        o[i] += (1LL << 16);
        int64_t c = o[i] >> 16;
        o[(i + 1) * (i < 15)] += c - 1 + 37 * (c - 1) * (i == 15);
        o[i] -= (int64_t)((uint64_t)c << 16);
    }
}
static void aion_sel25519(aion_gf p, aion_gf q, int b) {
    int64_t c = ~(int64_t)(b - 1);
    for (int i = 0; i < 16; i++) { int64_t t = c & (p[i] ^ q[i]); p[i] ^= t; q[i] ^= t; }
}
static void aion_pack25519(uint8_t o[32], const aion_gf n) {
    aion_gf m, t;
    for (int i = 0; i < 16; i++) t[i] = n[i];
    aion_car25519(t); aion_car25519(t); aion_car25519(t);
    for (int j = 0; j < 2; j++) {
        m[0] = t[0] - 0xffed;
        for (int i = 1; i < 15; i++) { m[i] = t[i] - 0xffff - ((m[i-1] >> 16) & 1); m[i-1] &= 0xffff; }
        m[15] = t[15] - 0x7fff - ((m[14] >> 16) & 1);
        int b = (int)((m[15] >> 16) & 1);
        m[14] &= 0xffff;
        aion_sel25519(t, m, 1 - b);
    }
    for (int i = 0; i < 16; i++) { o[2*i] = (uint8_t)(t[i] & 0xff); o[2*i+1] = (uint8_t)(t[i] >> 8); }
}
static void aion_unpack25519(aion_gf o, const uint8_t n[32]) {
    for (int i = 0; i < 16; i++) o[i] = (int64_t)n[2*i] + ((int64_t)n[2*i+1] << 8);
    o[15] &= 0x7fff;
}
static void aion_A(aion_gf o, const aion_gf a, const aion_gf b) { for (int i = 0; i < 16; i++) o[i] = a[i] + b[i]; }
static void aion_Z(aion_gf o, const aion_gf a, const aion_gf b) { for (int i = 0; i < 16; i++) o[i] = a[i] - b[i]; }
static void aion_M(aion_gf o, const aion_gf a, const aion_gf b) {
    int64_t t[31] = {0};
    for (int i = 0; i < 16; i++) for (int j = 0; j < 16; j++) t[i+j] += a[i] * b[j];
    for (int i = 0; i < 15; i++) t[i] += 38 * t[i+16];
    for (int i = 0; i < 16; i++) o[i] = t[i];
    aion_car25519(o); aion_car25519(o);
}
static void aion_S(aion_gf o, const aion_gf a) { aion_M(o, a, a); }
static void aion_inv25519(aion_gf o, const aion_gf i) {
    aion_gf c;
    for (int a = 0; a < 16; a++) c[a] = i[a];
    for (int a = 253; a >= 0; a--) { aion_S(c, c); if (a != 2 && a != 4) aion_M(c, c, i); }
    for (int a = 0; a < 16; a++) o[a] = c[a];
}
static void aion_pow2523(aion_gf o, const aion_gf i) {
    aion_gf c;
    for (int a = 0; a < 16; a++) c[a] = i[a];
    for (int a = 250; a >= 0; a--) { aion_S(c, c); if (a != 1) aion_M(c, c, i); }
    for (int a = 0; a < 16; a++) o[a] = c[a];
}
static int aion_neq25519(const aion_gf a, const aion_gf b) {
    uint8_t c[32], d[32]; aion_pack25519(c, a); aion_pack25519(d, b);
    uint32_t diff = 0; for (int i = 0; i < 32; i++) diff |= (uint32_t)(c[i] ^ d[i]);
    return diff != 0;
}
static uint8_t aion_par25519(const aion_gf a) { uint8_t d[32]; aion_pack25519(d, a); return d[0] & 1; }

static void aion_ed_add(aion_gf p[4], aion_gf q[4]) {
    aion_gf a, b, c, d, t, e, f, g, h;
    aion_Z(a, p[1], p[0]); aion_Z(t, q[1], q[0]); aion_M(a, a, t);
    aion_A(b, p[0], p[1]); aion_A(t, q[0], q[1]); aion_M(b, b, t);
    aion_M(c, p[3], q[3]); aion_M(c, c, aion_D2);
    aion_M(d, p[2], q[2]); aion_A(d, d, d);
    aion_Z(e, b, a); aion_Z(f, d, c); aion_A(g, d, c); aion_A(h, b, a);
    aion_M(p[0], e, f); aion_M(p[1], h, g); aion_M(p[2], g, f); aion_M(p[3], e, h);
}
static void aion_ed_cswap(aion_gf p[4], aion_gf q[4], uint8_t b) {
    for (int i = 0; i < 4; i++) aion_sel25519(p[i], q[i], b);
}
static void aion_ed_pack(uint8_t r[32], aion_gf p[4]) {
    aion_gf tx, ty, zi;
    aion_inv25519(zi, p[2]);
    aion_M(tx, p[0], zi); aion_M(ty, p[1], zi);
    aion_pack25519(r, ty);
    r[31] ^= (uint8_t)(aion_par25519(tx) << 7);
}
static void aion_ed_scalarmult(aion_gf p[4], aion_gf q[4], const uint8_t s[32]) {
    aion_set25519(p[0], aion_gf0); aion_set25519(p[1], aion_gf1);
    aion_set25519(p[2], aion_gf1); aion_set25519(p[3], aion_gf0);
    for (int i = 255; i >= 0; i--) {
        uint8_t b = (s[i/8] >> (i & 7)) & 1;
        aion_ed_cswap(p, q, b);
        aion_ed_add(q, p); aion_ed_add(p, p);
        aion_ed_cswap(p, q, b);
    }
}
static void aion_ed_scalarbase(aion_gf p[4], const uint8_t s[32]) {
    aion_gf q[4];
    aion_set25519(q[0], aion_X); aion_set25519(q[1], aion_Y);
    aion_set25519(q[2], aion_gf1); aion_M(q[3], aion_X, aion_Y);
    aion_ed_scalarmult(p, q, s);
}
static int aion_ed_unpackneg(aion_gf r[4], const uint8_t p[32]) {
    aion_gf t, chk, num, den, den2, den4, den6;
    aion_set25519(r[2], aion_gf1);
    aion_unpack25519(r[1], p);
    aion_S(num, r[1]);
    aion_M(den, num, aion_D);
    aion_Z(num, num, r[2]);
    aion_A(den, r[2], den);
    aion_S(den2, den); aion_S(den4, den2); aion_M(den6, den4, den2);
    aion_M(t, den6, num); aion_M(t, t, den);
    aion_pow2523(t, t); aion_M(t, t, num); aion_M(t, t, den); aion_M(t, t, den);
    aion_M(r[0], t, den);
    aion_S(chk, r[0]); aion_M(chk, chk, den);
    if (aion_neq25519(chk, num)) aion_M(r[0], r[0], aion_I);
    aion_S(chk, r[0]); aion_M(chk, chk, den);
    if (aion_neq25519(chk, num)) return -1;
    if (aion_par25519(r[0]) == (p[31] >> 7)) aion_Z(r[0], aion_gf0, r[0]);
    aion_M(r[3], r[0], r[1]);
    return 0;
}

static const uint64_t aion_L[32] = {
    0xed, 0xd3, 0xf5, 0x5c, 0x1a, 0x63, 0x12, 0x58, 0xd6, 0x9c, 0xf7, 0xa2, 0xde, 0xf9, 0xde, 0x14,
    0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x10
};
static void aion_modL(uint8_t r[32], int64_t x[64]) {
    for (int i = 63; i >= 32; i--) {
        int64_t carry = 0;
        for (int j = i - 32; j < i - 12; j++) {
            x[j] += carry - 16 * x[i] * (int64_t)aion_L[j - (i - 32)];
            carry = (x[j] + 128) >> 8;
            x[j] -= (int64_t)((uint64_t)carry << 8);
        }
        x[i - 12] += carry;
        x[i] = 0;
    }
    int64_t carry = 0;
    for (int j = 0; j < 32; j++) {
        x[j] += carry - (x[31] >> 4) * (int64_t)aion_L[j];
        carry = x[j] >> 8;
        x[j] &= 255;
    }
    for (int j = 0; j < 32; j++) x[j] -= carry * (int64_t)aion_L[j];
    for (int i = 0; i < 32; i++) { x[i+1] += x[i] >> 8; r[i] = (uint8_t)(x[i] & 255); }
}
static void aion_reduce(uint8_t r[64]) {
    int64_t x[64];
    for (int i = 0; i < 64; i++) x[i] = (int64_t)r[i];
    for (int i = 0; i < 64; i++) r[i] = 0;
    aion_modL(r, x);
}

static int aion_hex_nibble(char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    if (c >= 'A' && c <= 'F') return c - 'A' + 10;
    return -1;
}
static int aion_hex_decode_fixed(const AionStr hex, uint8_t* out, int64_t nbytes) {
    if (hex.len != nbytes * 2) return 0;
    for (int64_t i = 0; i < nbytes; i++) {
        int hi = aion_hex_nibble(hex.data[2*i]);
        int lo = aion_hex_nibble(hex.data[2*i+1]);
        if (hi < 0 || lo < 0) return 0;
        out[i] = (uint8_t)((hi << 4) | lo);
    }
    return 1;
}
static AionStr aion_hex_encode_bytes(const uint8_t* in, int64_t nbytes) {
    static const char hx[] = "0123456789abcdef";
    AionStr out = aion_str_alloc(nbytes * 2);
    char* dst = (char*)out.data;
    for (int64_t i = 0; i < nbytes; i++) {
        dst[2*i] = hx[in[i] >> 4];
        dst[2*i+1] = hx[in[i] & 15];
    }
    return out;
}

static AionStr aion_ed25519_pubkey(AionStr seed_hex) {
    uint8_t seed[32], d[64], pk[32];
    if (!aion_hex_decode_fixed(seed_hex, seed, 32)) aion_fail("ed25519_pubkey: seed must be 64 hex chars");
    aion_sha512(d, seed, 32);
    d[0] &= 248; d[31] &= 127; d[31] |= 64;
    aion_gf p[4];
    aion_ed_scalarbase(p, d);
    aion_ed_pack(pk, p);
    return aion_hex_encode_bytes(pk, 32);
}

static AionStr aion_ed25519_sign(AionStr seed_hex, AionStr msg) {
    uint8_t seed[32], d[64], pk[32], r[64], h[64], sig[64];
    if (!aion_hex_decode_fixed(seed_hex, seed, 32)) aion_fail("ed25519_sign: seed must be 64 hex chars");
    aion_sha512(d, seed, 32);
    d[0] &= 248; d[31] &= 127; d[31] |= 64;
    aion_gf p[4];
    aion_ed_scalarbase(p, d);
    aion_ed_pack(pk, p);

    size_t mlen = (size_t)msg.len;
    aion_mem_track_add((int64_t)(mlen + 64));
    uint8_t* buf = (uint8_t*)aion_xmalloc(mlen + 64);
    memcpy(buf, d + 32, 32);
    if (mlen > 0) memcpy(buf + 32, msg.data, mlen);
    aion_sha512(r, buf, mlen + 32);
    aion_reduce(r);
    aion_ed_scalarbase(p, r);
    aion_ed_pack(sig, p);

    memcpy(buf, sig, 32);
    memcpy(buf + 32, pk, 32);
    if (mlen > 0) memcpy(buf + 64, msg.data, mlen);
    aion_sha512(h, buf, mlen + 64);
    aion_reduce(h);
    aion_mem_track_sub((int64_t)(mlen + 64));
    free(buf);

    int64_t x[64] = {0};
    for (int i = 0; i < 32; i++) x[i] = (int64_t)r[i];
    for (int i = 0; i < 32; i++) for (int j = 0; j < 32; j++) x[i+j] += (int64_t)h[i] * (int64_t)d[j];
    aion_modL(sig + 32, x);
    return aion_hex_encode_bytes(sig, 64);
}

static int aion_ed25519_scalar_is_canonical(const uint8_t s[32]) {
    if ((s[31] & 224) != 0) return 0;
    for (int i = 31; i >= 0; i--) {
        uint8_t li = (uint8_t)aion_L[i];
        if (s[i] < li) return 1;
        if (s[i] > li) return 0;
    }
    return 0; // s == L is non-canonical
}

static int64_t aion_ed25519_verify(AionStr pub_hex, AionStr msg, AionStr sig_hex) {
    uint8_t pk[32], sig[64], h[64], t[32];
    if (!aion_hex_decode_fixed(pub_hex, pk, 32)) return 0;
    if (!aion_hex_decode_fixed(sig_hex, sig, 64)) return 0;
    // RFC 8032 / FIPS 186-5 / Go crypto/ed25519: reject non-canonical S >= L (prevents tx/sig malleability).
    if (!aion_ed25519_scalar_is_canonical(sig + 32)) return 0;
    aion_gf p[4], q[4];
    if (aion_ed_unpackneg(q, pk) != 0) return 0;

    size_t mlen = (size_t)msg.len;
    aion_mem_track_add((int64_t)(mlen + 64));
    uint8_t* buf = (uint8_t*)aion_xmalloc(mlen + 64);
    memcpy(buf, sig, 32);
    memcpy(buf + 32, pk, 32);
    if (mlen > 0) memcpy(buf + 64, msg.data, mlen);
    aion_sha512(h, buf, mlen + 64);
    aion_reduce(h);
    aion_mem_track_sub((int64_t)(mlen + 64));
    free(buf);

    aion_ed_scalarmult(p, q, h);
    aion_ed_scalarbase(q, sig + 32);
    aion_ed_add(p, q);
    aion_ed_pack(t, p);
    uint32_t diff = 0;
    for (int i = 0; i < 32; i++) diff |= (uint32_t)(t[i] ^ sig[i]);
    return diff == 0 ? 1 : 0;
}

#ifndef AION_SIM_MODE
static AionSliceU8 aion_csprng_bytes(int64_t n) {
    if (n <= 0) return AionSliceU8_new(0);
    if (n > 16777216) aion_fail("csprng_bytes: length exceeds 16 MiB limit");
    AionSliceU8 out = AionSliceU8_new(n);
#if defined(__APPLE__) || defined(__FreeBSD__) || defined(__OpenBSD__) || defined(__NetBSD__)
    arc4random_buf(out->data, (size_t)n);
#else
    FILE* ur = fopen("/dev/urandom", "rb");
    if (!ur) aion_fail("csprng_bytes: cannot open /dev/urandom");
    size_t got = fread(out->data, 1, (size_t)n, ur);
    fclose(ur);
    if (got != (size_t)n) aion_fail("csprng_bytes: short read from /dev/urandom");
#endif
    return out;
}
#endif // !AION_SIM_MODE
`
