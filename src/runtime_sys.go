package main

// Zero-GC Perceus RC runtime for AionStr and dynamic slices ([]u8, []i64, []f32, []str).
const aionCSysRuntime = `
static inline int aion_rc_dec_check(void* ptr) {
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
    if (--h->rc == 0) {
        aion_live_allocs--;
        return 1;
    }
    return 0;
}

static inline void aion_rc_free_header(void* ptr) {
    free(((AionRcHeader*)ptr) - 1);
}

// AionStr: zero-GC string (owned=0 for literals/argv, owned=1 for Perceus RC buffers).
typedef struct {
    const char* data;
    int64_t len;
    int32_t owned;
} AionStr;

static inline AionStr aion_str_lit(const char* s) {
    return (AionStr){ s, (int64_t)strlen(s), 0 };
}

static inline AionStr aion_str_alloc(int64_t n) {
    if (n < 0) n = 0;
    char* p = (char*)aion_rc_alloc(n + 1);
    p[n] = '\0';
    return (AionStr){ p, n, 1 };
}

static inline void aion_str_inc(AionStr s) {
    if (s.owned && s.data != NULL) aion_rc_inc((void*)s.data);
}

static inline void aion_str_dec(AionStr s) {
    if (s.owned && s.data != NULL) aion_rc_dec((void*)s.data);
}

static int64_t aion_str_eq_s(AionStr a, AionStr b) {
    if (a.len != b.len) return 0;
    if (a.len == 0) return 1;
    return memcmp(a.data, b.data, (size_t)a.len) == 0 ? 1 : 0;
}

static AionStr aion_str_concat(AionStr a, AionStr b) {
    AionStr r = aion_str_alloc(a.len + b.len);
    char* p = (char*)r.data;
    if (a.len > 0) memcpy(p, a.data, (size_t)a.len);
    if (b.len > 0) memcpy(p + a.len, b.data, (size_t)b.len);
    p[a.len + b.len] = '\0';
    return r;
}

static AionStr aion_str_slice(AionStr s, int64_t lo, int64_t hi) {
    if (lo < 0) lo = 0;
    if (hi > s.len) hi = s.len;
    if (lo > hi) lo = hi;
    int64_t n = hi - lo;
    AionStr r = aion_str_alloc(n);
    if (n > 0) memcpy((char*)r.data, s.data + lo, (size_t)n);
    ((char*)r.data)[n] = '\0';
    return r;
}

static int64_t aion_str_find(AionStr s, AionStr sub) {
    if (sub.len == 0) return 0;
    if (sub.len > s.len) return -1;
    for (int64_t i = 0; i <= s.len - sub.len; i++) {
        if (memcmp(s.data + i, sub.data, (size_t)sub.len) == 0) return i;
    }
    return -1;
}

static int64_t aion_str_byte(AionStr s, int64_t i) {
    if (i < 0 || i >= s.len) aion_fail("str index out of bounds");
    return (int64_t)(uint8_t)s.data[i];
}

static AionStr aion_i64_to_str(int64_t v) {
    char buf[32];
    int n = snprintf(buf, sizeof(buf), "%lld", (long long)v);
    AionStr r = aion_str_alloc((int64_t)n);
    memcpy((char*)r.data, buf, (size_t)n);
    return r;
}

static int64_t aion_str_to_i64(AionStr s) {
    if (s.len == 0) return 0;
    return (int64_t)strtoll(s.data, NULL, 10);
}

// Dynamic RC-owned slices: header is aion_rc_alloc'd, backing array is freed on rc==0.
#define AION_DEFINE_SLICE(NAME, T, ZERO_EXPR, INC_ELEM, DEC_ELEM) \
typedef struct { int64_t len; int64_t cap; T* data; } NAME##Body; \
typedef NAME##Body* NAME; \
static NAME NAME##_new(int64_t n) { \
    if (n < 0) aion_fail("slice length must be >= 0"); \
    NAME s = (NAME)aion_rc_alloc((int64_t)sizeof(NAME##Body)); \
    int64_t cap = n > 0 ? n : 4; \
    s->len = n; s->cap = cap; \
    s->data = (T*)malloc((size_t)cap * sizeof(T)); \
    for (int64_t i = 0; i < n; i++) s->data[i] = (ZERO_EXPR); \
    return s; \
} \
static inline void NAME##_inc(NAME s) { if (s != NULL) aion_rc_inc(s); } \
static inline void NAME##_dec(NAME s) { \
    if (s != NULL && aion_rc_dec_check(s)) { \
        for (int64_t i = 0; i < s->len; i++) { T _e = s->data[i]; (void)_e; DEC_ELEM; } \
        free(s->data); \
        aion_rc_free_header(s); \
    } \
} \
static int64_t NAME##_push(NAME s, T val) { \
    if (s->len >= s->cap) { \
        s->cap = s->cap > 0 ? s->cap * 2 : 4; \
        s->data = (T*)realloc(s->data, (size_t)s->cap * sizeof(T)); \
    } \
    { T _e = val; (void)_e; INC_ELEM; } \
    s->data[s->len++] = val; \
    return s->len; \
} \
static NAME NAME##_append(NAME s, T val) { \
    if (aion_rc_is_unique(s)) { \
        NAME##_push(s, val); \
        NAME##_inc(s); \
        return s; \
    } \
    NAME r = NAME##_new(s->len); \
    for (int64_t i = 0; i < s->len; i++) { \
        T _e = s->data[i]; (void)_e; INC_ELEM; \
        r->data[i] = _e; \
    } \
    NAME##_push(r, val); \
    return r; \
} \
static NAME NAME##_subslice(NAME s, int64_t lo, int64_t hi) { \
    if (lo < 0) lo = 0; \
    if (hi > s->len) hi = s->len; \
    if (lo > hi) lo = hi; \
    int64_t n = hi - lo; \
    NAME r = NAME##_new(n); \
    for (int64_t i = 0; i < n; i++) { \
        T _e = s->data[lo + i]; (void)_e; INC_ELEM; \
        r->data[i] = _e; \
    } \
    return r; \
} \
static inline T NAME##_get(NAME s, int64_t i) { \
    if (i < 0 || i >= s->len) aion_fail("slice index out of bounds"); \
    return s->data[i]; \
} \
static inline void NAME##_set(NAME s, int64_t i, T val) { \
    if (i < 0 || i >= s->len) aion_fail("slice index out of bounds"); \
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
    if (s.len > 0) memcpy(b->data, s.data, (size_t)s.len);
    return b;
}

static AionStr aion_bytes_to_str(AionSliceU8 b) {
    AionStr s = aion_str_alloc(b->len);
    if (b->len > 0) memcpy((char*)s.data, b->data, (size_t)b->len);
    ((char*)s.data)[b->len] = '\0';
    return s;
}
`
