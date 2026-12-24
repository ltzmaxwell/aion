package main

// Zero-GC Perceus RC runtime for AionStr and dynamic slices ([]u8, []i64, []f32, []str).
const aionCSysRuntime = `
static inline int aion_rc_dec_check(void* ptr) {
    AION_STAT_INC(aion_stat_rc_decs);
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
#ifdef AION_SINGLE_THREADED
    if (--h->rc == 0) {
        aion_live_allocs--;
        return 1;
    }
    return 0;
#else
    if (__atomic_sub_fetch(&h->rc, 1, __ATOMIC_ACQ_REL) == 0) {
        __atomic_sub_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
        return 1;
    }
    return 0;
#endif
}

static inline void aion_rc_free_header(void* ptr) {
    AION_STAT_INC(aion_stat_rc_frees);
    AionRcHeader* h = ((AionRcHeader*)ptr) - 1;
    aion_mem_track_sub(h->size + (int64_t)sizeof(AionRcHeader));
    if (h->arena != NULL) {
        aion_arena_chunk_release(h->arena);
    } else {
        free(h);
    }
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

static inline AionStr aion_str_litn(const char* s, int64_t n) {
    return (AionStr){ s, n, 0 };
}

static int64_t aion_print_s(AionStr s) {
    if (s.len > 0) fwrite(s.data, 1, (size_t)s.len, stdout);
    return 0;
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
    if (a.len == 0 || a.data == b.data) return 1;
    return memcmp(a.data, b.data, (size_t)a.len) == 0 ? 1 : 0;
}

static AionStr aion_str_concat(AionStr a, AionStr b) {
    if (a.len == 0) {
        aion_str_inc(b);
        return b;
    }
    if (b.len == 0) {
        aion_str_inc(a);
        return a;
    }
    AionStr r = aion_str_alloc(a.len + b.len);
    char* p = (char*)r.data;
    memcpy(p, a.data, (size_t)a.len);
    memcpy(p + a.len, b.data, (size_t)b.len);
    p[a.len + b.len] = '\0';
    return r;
}

static AionStr aion_str_slice(AionStr s, int64_t lo, int64_t hi) {
    if (lo < 0) lo = 0;
    if (hi > s.len) hi = s.len;
    if (lo >= hi) return aion_str_lit("");
    if (lo == 0 && hi == s.len) {
        aion_str_inc(s);
        return s;
    }
    int64_t n = hi - lo;
    AionStr r = aion_str_alloc(n);
    memcpy((char*)r.data, s.data + lo, (size_t)n);
    ((char*)r.data)[n] = '\0';
    return r;
}

static int64_t aion_str_find(AionStr s, AionStr sub) {
    if (sub.len == 0) return 0;
    if (sub.len > s.len) return -1;
    unsigned char first = (unsigned char)sub.data[0];
    if (sub.len == 1) {
        const void* p = memchr(s.data, (int)first, (size_t)s.len);
        return p != NULL ? (int64_t)((const char*)p - s.data) : -1;
    }
    const char* cur = s.data;
    int64_t rem = s.len - sub.len + 1;
    size_t tail = (size_t)(sub.len - 1);
    while (rem > 0) {
        const char* p = (const char*)memchr(cur, (int)first, (size_t)rem);
        if (p == NULL) return -1;
        if (memcmp(p + 1, sub.data + 1, tail) == 0) {
            return (int64_t)(p - s.data);
        }
        rem -= (int64_t)(p - cur) + 1;
        cur = p + 1;
    }
    return -1;
}

static int64_t aion_str_byte(AionStr s, int64_t i) {
    if (i < 0 || i >= s.len) aion_fail_oob("str", i, s.len);
    return (int64_t)(uint8_t)s.data[i];
}

static inline int64_t aion_str_byte_unchecked(AionStr s, int64_t i) {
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
// DROP frees a container that reached count zero. AION_DROP_LATER queues it, for element
// types that can nest to any depth: a direct call would recurse once per level.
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
    s->len = n; s->cap = cap; \
    s->data = data; \
    for (int64_t i = 0; i < n; i++) s->data[i] = (ZERO_EXPR); \
    return s; \
} \
static inline void NAME##_inc(NAME s) { if (s != NULL) aion_rc_inc(s); } \
static inline void NAME##_destroy(void* _raw) { \
    NAME s = (NAME)_raw; \
    for (int64_t i = 0; i < s->len; i++) { T _e = s->data[i]; (void)_e; DEC_ELEM; } \
    if (s->cap < 0) { \
        aion_mem_track_sub(-s->cap); \
        munmap((void*)s->data, (size_t)(-s->cap)); \
    } else { \
        aion_mem_track_sub((int64_t)((size_t)s->cap * sizeof(T))); \
        free(s->data); \
    } \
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
    if (AION_UNLIKELY(s == NULL)) { \
        NAME r = NAME##_new(0); \
        *sp = r; \
        return r; \
    } \
    if (AION_LIKELY(s->cap >= 0 && aion_rc_is_unique(s))) return s; \
    NAME r = NAME##_cow_slow(s); \
    *sp = r; \
    return r; \
} \
static AION_NOINLINE_COLD void NAME##_grow(NAME s) { \
    if (s->cap < 0) { \
        if (s->len > INT64_MAX / 2) aion_fail("slice growth overflow"); \
        int64_t new_cap = s->len > 0 ? s->len * 2 : 4; \
        size_t new_bytes = aion_checked_mul_size(new_cap, sizeof(T), "slice growth overflow"); \
        aion_mem_track_add((int64_t)new_bytes); \
        T* nd = (T*)aion_xmalloc(new_bytes); \
        if (s->len > 0) memcpy(nd, s->data, (size_t)s->len * sizeof(T)); \
        munmap((void*)s->data, (size_t)(-s->cap)); \
        aion_mem_track_sub(-s->cap); \
        s->data = nd; \
        s->cap = new_cap; \
    } else { \
        int64_t old_cap = s->cap; \
        if (old_cap > INT64_MAX / 2) aion_fail("slice growth overflow"); \
        int64_t new_cap = old_cap > 0 ? old_cap * 2 : 4; \
        size_t new_bytes = aion_checked_mul_size(new_cap, sizeof(T), "slice growth overflow"); \
        size_t old_bytes = (size_t)old_cap * sizeof(T); \
        aion_mem_track_add((int64_t)(new_bytes - old_bytes)); \
        s->data = (T*)aion_xrealloc(s->data, new_bytes); \
        s->cap = new_cap; \
    } \
} \
static inline int64_t NAME##_push(NAME s, T val) { \
    if (AION_UNLIKELY(s == NULL)) aion_fail(AION_MSG_PUSH_NIL_SLICE); \
    if (AION_UNLIKELY(s->cap < 0 || s->len >= s->cap)) NAME##_grow(s); \
    { T _e = val; (void)_e; INC_ELEM; } \
    s->data[s->len++] = val; \
    return s->len; \
} \
static NAME NAME##_append(NAME s, T val) { \
    int64_t _len = s != NULL ? s->len : 0; \
    NAME r = NAME##_new(_len); \
    for (int64_t i = 0; i < _len; i++) { \
        T _e = s->data[i]; (void)_e; INC_ELEM; \
        r->data[i] = _e; \
    } \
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
    for (int64_t i = 0; i < n; i++) { \
        T _e = s->data[lo + i]; (void)_e; INC_ELEM; \
        r->data[i] = _e; \
    } \
    return r; \
} \
static inline T NAME##_get(NAME s, int64_t i) { \
    int64_t _len = s != NULL ? s->len : 0; \
    if (AION_UNLIKELY(i < 0 || i >= _len)) aion_fail_oob("slice", i, _len); \
    return s->data[i]; \
} \
static inline T NAME##_get_unchecked(NAME s, int64_t i) { \
    return s->data[i]; \
} \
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
    if (s.len > 0) memcpy(b->data, s.data, (size_t)s.len);
    return b;
}

static AionStr aion_bytes_to_str(AionSliceU8 b) {
    if (b == NULL || b->len <= 0) return aion_str_lit("");
    AionStr s = aion_str_alloc(b->len);
    if (b->len > 0) memcpy((char*)s.data, b->data, (size_t)b->len);
    ((char*)s.data)[b->len] = '\0';
    return s;
}

static AionSliceI64 aion_file_read_bytes(const char* path, int64_t off, int64_t count) {
    FILE* f = fopen(path, "rb");
    if (!f || fseek(f, (long)off, SEEK_SET) != 0) aion_fail("file_read_bytes: open/seek failed");
    AionSliceI64 s = AionSliceI64_new(count);
    uint8_t* raw = (uint8_t*)aion_scratch_alloc(count, 1, 0);
    if (fread(raw, 1, (size_t)count, f) != (size_t)count) aion_fail("file_read_bytes: short read");
    for (int64_t i = 0; i < count; i++) s->data[i] = (int64_t)raw[i];
    aion_scratch_free(raw, count, 1);
    fclose(f);
    return s;
}

// Deterministic lexicographically sorted maps (zero GC via Perceus RC).
static int aion_str_cmp(AionStr a, AionStr b) {
    int64_t m = a.len < b.len ? a.len : b.len;
    if (m > 0) {
        int c = memcmp(a.data, b.data, (size_t)m);
        if (c != 0) return c;
    }
    return a.len < b.len ? -1 : (a.len > b.len ? 1 : 0);
}

#define AION_DEFINE_MAP(NAME, VT, ZERO_V, INC_V, DEC_V) \
    AION_DEFINE_MAP_X(NAME, VT, ZERO_V, INC_V, DEC_V, AION_DROP_NOW)

#define AION_DEFINE_MAP_X(NAME, VT, ZERO_V, INC_V, DEC_V, DROP) \
typedef struct { AionStr k; VT v; } NAME##Entry; \
typedef struct NAME##Body { int64_t len; int64_t cap; NAME##Entry* data; } NAME##Body; \
typedef struct NAME##Body* NAME; \
static NAME NAME##_new(void) { \
    NAME m = (NAME)aion_rc_alloc((int64_t)sizeof(NAME##Body)); \
    m->len = 0; m->cap = 8; \
    aion_mem_track_add((int64_t)((size_t)m->cap * sizeof(NAME##Entry))); \
    m->data = (NAME##Entry*)aion_xmalloc(aion_checked_mul_size(m->cap, sizeof(NAME##Entry), "map allocation size overflow")); \
    return m; \
} \
static inline void NAME##_inc(NAME m) { if (m != NULL) aion_rc_inc(m); } \
static inline void NAME##_destroy(void* _raw) { \
    NAME m = (NAME)_raw; \
    for (int64_t i = 0; i < m->len; i++) { \
        aion_str_dec(m->data[i].k); \
        { VT _v = m->data[i].v; (void)_v; DEC_V; } \
    } \
    aion_mem_track_sub((int64_t)((size_t)m->cap * sizeof(NAME##Entry))); \
    free(m->data); \
    aion_rc_free_header(m); \
} \
static inline void NAME##_dec(NAME m) { \
    if (m != NULL && aion_rc_dec_check(m)) DROP(m, NAME##_destroy); \
} \
static inline NAME NAME##_cow(NAME* mp) { \
    NAME m = *mp; \
    if (AION_UNLIKELY(m == NULL)) { \
        NAME r = NAME##_new(); \
        *mp = r; \
        return r; \
    } \
    if (aion_rc_is_unique(m)) return m; \
    NAME r = (NAME)aion_rc_alloc((int64_t)sizeof(NAME##Body)); \
    r->len = m->len; \
    r->cap = m->cap > 8 ? m->cap : 8; \
    aion_mem_track_add((int64_t)((size_t)r->cap * sizeof(NAME##Entry))); \
    r->data = (NAME##Entry*)aion_xmalloc(aion_checked_mul_size(r->cap, sizeof(NAME##Entry), "map allocation size overflow")); \
    for (int64_t i = 0; i < m->len; i++) { \
        aion_str_inc(m->data[i].k); \
        { VT _v = m->data[i].v; (void)_v; INC_V; } \
        r->data[i] = m->data[i]; \
    } \
    NAME##_dec(m); \
    *mp = r; \
    return r; \
} \
static int64_t NAME##_find(NAME m, AionStr k, int* found) { \
    if (m == NULL) { *found = 0; return 0; } \
    int64_t lo = 0, hi = m->len; \
    while (lo < hi) { \
        int64_t mid = lo + (hi - lo) / 2; \
        int c = aion_str_cmp(m->data[mid].k, k); \
        if (c == 0) { *found = 1; return mid; } \
        if (c < 0) lo = mid + 1; else hi = mid; \
    } \
    *found = 0; \
    return lo; \
} \
static int64_t NAME##_set(NAME m, AionStr k, VT v) { \
    if (m == NULL) aion_fail(AION_MSG_MAP_SET_NIL_MAP); \
    int found = 0; \
    int64_t idx = NAME##_find(m, k, &found); \
    if (found) { \
        { VT _v = v; (void)_v; INC_V; } \
        { VT _v = m->data[idx].v; (void)_v; DEC_V; } \
        m->data[idx].v = v; \
        return m->len; \
    } \
    if (m->len >= m->cap) { \
        int64_t old_cap = m->cap; \
        if (old_cap > INT64_MAX / 2) aion_fail("map growth overflow"); \
        int64_t new_cap = old_cap > 0 ? old_cap * 2 : 8; \
        size_t new_bytes = aion_checked_mul_size(new_cap, sizeof(NAME##Entry), "map growth overflow"); \
        size_t old_bytes = (size_t)old_cap * sizeof(NAME##Entry); \
        aion_mem_track_add((int64_t)(new_bytes - old_bytes)); \
        m->data = (NAME##Entry*)aion_xrealloc(m->data, new_bytes); \
        m->cap = new_cap; \
    } \
    if (idx < m->len) memmove(&m->data[idx + 1], &m->data[idx], (size_t)(m->len - idx) * sizeof(NAME##Entry)); \
    aion_str_inc(k); \
    { VT _v = v; (void)_v; INC_V; } \
    m->data[idx].k = k; \
    m->data[idx].v = v; \
    m->len++; \
    return m->len; \
} \
static int64_t NAME##_has(NAME m, AionStr k) { \
    int found = 0; \
    NAME##_find(m, k, &found); \
    return found ? 1 : 0; \
} \
static VT NAME##_get(NAME m, AionStr k) { \
    int found = 0; \
    int64_t idx = NAME##_find(m, k, &found); \
    if (!found) return (ZERO_V); \
    return m->data[idx].v; \
} \
static int64_t NAME##_del(NAME m, AionStr k) { \
    if (m == NULL) return 0; \
    int found = 0; \
    int64_t idx = NAME##_find(m, k, &found); \
    if (!found) return 0; \
    aion_str_dec(m->data[idx].k); \
    { VT _v = m->data[idx].v; (void)_v; DEC_V; } \
    if (idx + 1 < m->len) memmove(&m->data[idx], &m->data[idx + 1], (size_t)(m->len - idx - 1) * sizeof(NAME##Entry)); \
    m->len--; \
    return 1; \
} \
static AionSliceStr NAME##_keys(NAME m) { \
    if (m == NULL) return AionSliceStr_new(0); \
    AionSliceStr ks = AionSliceStr_new(m->len); \
    for (int64_t i = 0; i < m->len; i++) { \
        aion_str_inc(m->data[i].k); \
        ks->data[i] = m->data[i].k; \
    } \
    return ks; \
}

// Integer and bool keys, in ascending order. KSLICE is the slice type of K.
#define AION_DEFINE_MAP_INT(NAME, K, KSLICE, VT, ZERO_V, INC_V, DEC_V, DROP) \
typedef struct { K k; VT v; } NAME##Entry; \
typedef struct NAME##Body { int64_t len; int64_t cap; NAME##Entry* data; } NAME##Body; \
typedef struct NAME##Body* NAME; \
static NAME NAME##_new(void) { \
    NAME m = (NAME)aion_rc_alloc((int64_t)sizeof(NAME##Body)); \
    m->len = 0; m->cap = 8; \
    aion_mem_track_add((int64_t)((size_t)m->cap * sizeof(NAME##Entry))); \
    m->data = (NAME##Entry*)aion_xmalloc(aion_checked_mul_size(m->cap, sizeof(NAME##Entry), "map allocation size overflow")); \
    return m; \
} \
static inline void NAME##_inc(NAME m) { if (m != NULL) aion_rc_inc(m); } \
static inline void NAME##_destroy(void* _raw) { \
    NAME m = (NAME)_raw; \
    for (int64_t i = 0; i < m->len; i++) { \
        { VT _v = m->data[i].v; (void)_v; DEC_V; } \
    } \
    aion_mem_track_sub((int64_t)((size_t)m->cap * sizeof(NAME##Entry))); \
    free(m->data); \
    aion_rc_free_header(m); \
} \
static inline void NAME##_dec(NAME m) { \
    if (m != NULL && aion_rc_dec_check(m)) DROP(m, NAME##_destroy); \
} \
static inline NAME NAME##_cow(NAME* mp) { \
    NAME m = *mp; \
    if (AION_UNLIKELY(m == NULL)) { \
        NAME r = NAME##_new(); \
        *mp = r; \
        return r; \
    } \
    if (aion_rc_is_unique(m)) return m; \
    NAME r = (NAME)aion_rc_alloc((int64_t)sizeof(NAME##Body)); \
    r->len = m->len; \
    r->cap = m->cap > 8 ? m->cap : 8; \
    aion_mem_track_add((int64_t)((size_t)r->cap * sizeof(NAME##Entry))); \
    r->data = (NAME##Entry*)aion_xmalloc(aion_checked_mul_size(r->cap, sizeof(NAME##Entry), "map allocation size overflow")); \
    for (int64_t i = 0; i < m->len; i++) { \
        { VT _v = m->data[i].v; (void)_v; INC_V; } \
        r->data[i] = m->data[i]; \
    } \
    NAME##_dec(m); \
    *mp = r; \
    return r; \
} \
static int64_t NAME##_find(NAME m, K k, int* found) { \
    if (m == NULL) { *found = 0; return 0; } \
    int64_t lo = 0, hi = m->len; \
    while (lo < hi) { \
        int64_t mid = lo + (hi - lo) / 2; \
        K mk = m->data[mid].k; \
        if (mk == k) { *found = 1; return mid; } \
        if (mk < k) lo = mid + 1; else hi = mid; \
    } \
    *found = 0; \
    return lo; \
} \
static int64_t NAME##_set(NAME m, K k, VT v) { \
    if (m == NULL) aion_fail(AION_MSG_MAP_SET_NIL_MAP); \
    int found = 0; \
    int64_t idx = NAME##_find(m, k, &found); \
    if (found) { \
        { VT _v = v; (void)_v; INC_V; } \
        { VT _v = m->data[idx].v; (void)_v; DEC_V; } \
        m->data[idx].v = v; \
        return m->len; \
    } \
    if (m->len >= m->cap) { \
        int64_t old_cap = m->cap; \
        if (old_cap > INT64_MAX / 2) aion_fail("map growth overflow"); \
        int64_t new_cap = old_cap > 0 ? old_cap * 2 : 8; \
        size_t new_bytes = aion_checked_mul_size(new_cap, sizeof(NAME##Entry), "map growth overflow"); \
        size_t old_bytes = (size_t)old_cap * sizeof(NAME##Entry); \
        aion_mem_track_add((int64_t)(new_bytes - old_bytes)); \
        m->data = (NAME##Entry*)aion_xrealloc(m->data, new_bytes); \
        m->cap = new_cap; \
    } \
    if (idx < m->len) memmove(&m->data[idx + 1], &m->data[idx], (size_t)(m->len - idx) * sizeof(NAME##Entry)); \
    { VT _v = v; (void)_v; INC_V; } \
    m->data[idx].k = k; \
    m->data[idx].v = v; \
    m->len++; \
    return m->len; \
} \
static int64_t NAME##_has(NAME m, K k) { \
    int found = 0; \
    NAME##_find(m, k, &found); \
    return found ? 1 : 0; \
} \
static VT NAME##_get(NAME m, K k) { \
    int found = 0; \
    int64_t idx = NAME##_find(m, k, &found); \
    if (!found) return (ZERO_V); \
    return m->data[idx].v; \
} \
static int64_t NAME##_del(NAME m, K k) { \
    if (m == NULL) return 0; \
    int found = 0; \
    int64_t idx = NAME##_find(m, k, &found); \
    if (!found) return 0; \
    { VT _v = m->data[idx].v; (void)_v; DEC_V; } \
    if (idx + 1 < m->len) memmove(&m->data[idx], &m->data[idx + 1], (size_t)(m->len - idx - 1) * sizeof(NAME##Entry)); \
    m->len--; \
    return 1; \
} \
static KSLICE NAME##_keys(NAME m) { \
    if (m == NULL) return KSLICE##_new(0); \
    KSLICE ks = KSLICE##_new(m->len); \
    for (int64_t i = 0; i < m->len; i++) ks->data[i] = m->data[i].k; \
    return ks; \
}

AION_DEFINE_MAP(AionMapStrI64, int64_t, 0,                (void)0,          (void)0)
AION_DEFINE_MAP(AionMapStrStr, AionStr, aion_str_lit(""), aion_str_inc(_v), aion_str_dec(_v))

// Weak references: the high half of a Ref object's size counts the AionWeak values that point to
// it, plus one while the object lives, so the header is freed once, by whoever leaves last.
typedef void* AionWeak;
#define AION_WEAK_ONE ((int64_t)1 << 32)
#ifdef AION_SINGLE_THREADED
#define AION_WEAK_ADD(h, n) ((h)->size += (n))
#define AION_WEAK_LOAD(p) (*(p))
#else
#define AION_WEAK_LOAD(p) __atomic_load_n((p), __ATOMIC_ACQUIRE)
#define AION_WEAK_ADD(h, n) __atomic_add_fetch(&(h)->size, (n), __ATOMIC_ACQ_REL)
#endif
static inline void aion_weak_inc(AionWeak w) {
    if (w == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)w) - 1;
    if (AION_UNLIKELY(AION_WEAK_LOAD(&h->size) > INT64_MAX - 2 * AION_WEAK_ONE)) aion_fail("too many weak references to one object");
    AION_WEAK_ADD(h, AION_WEAK_ONE);
}
static inline void aion_weak_dec(AionWeak w) {
    if (w == NULL) return;
    AionRcHeader* h = ((AionRcHeader*)w) - 1;
    if (AION_WEAK_ADD(h, -AION_WEAK_ONE) < AION_WEAK_ONE) aion_rc_free_header(w);
}
static AionWeak aion_weak_new(void* p) {
    if (p == NULL) return NULL;
    AionRcHeader* h = ((AionRcHeader*)p) - 1;
#ifdef AION_SINGLE_THREADED
    if (h->size < AION_WEAK_ONE) h->size += AION_WEAK_ONE;
#else
    int64_t cur = __atomic_load_n(&h->size, __ATOMIC_ACQUIRE);
    while (cur < AION_WEAK_ONE &&
           !__atomic_compare_exchange_n(&h->size, &cur, cur + AION_WEAK_ONE, 0, __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE)) {}
#endif
    aion_weak_inc(p);
    return p;
}
// Returns the object with one more reference to it, or NULL once its last reference is gone.
static void* aion_weak_get(AionWeak w) {
    if (w == NULL) return NULL;
    AionRcHeader* h = ((AionRcHeader*)w) - 1;
#ifdef AION_SINGLE_THREADED
    if (h->rc == 0) return NULL;
    h->rc++;
#else
    int64_t cur = __atomic_load_n(&h->rc, __ATOMIC_ACQUIRE);
    do {
        if (cur == 0) return NULL;
    } while (!__atomic_compare_exchange_n(&h->rc, &cur, cur + 1, 0, __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE));
#endif
    AION_STAT_INC(aion_stat_rc_incs);
    return w;
}
// Frees the memory of a Ref object whose fields are dropped, unless a weak reference is left.
static inline void aion_ref_free_header(void* p) {
    AionRcHeader* h = ((AionRcHeader*)p) - 1;
    if (AION_UNLIKELY(AION_WEAK_LOAD(&h->size) >= AION_WEAK_ONE)) aion_weak_dec(p);
    else aion_rc_free_header(p);
}

// Identity map: Ref keys -> i64 by object identity (SPEC.md §2.2). Each key holds one RC
// reference; entries stay in insertion order so drops never depend on addresses.
typedef struct { void* k; void (*dec)(void*); int64_t v; } AionIdMapEntry;
typedef struct AionIdMapBody { int64_t len; int64_t cap; AionIdMapEntry* data; int64_t icap; int64_t* idx; } AionIdMapBody;
typedef struct AionIdMapBody* AionIdMap;
typedef struct { int64_t r0; int r1; } AionIdMap_GetRes;
static AionIdMap AionIdMap_new(void) {
    AionIdMap m = (AionIdMap)aion_rc_alloc((int64_t)sizeof(AionIdMapBody));
    m->len = 0; m->cap = 0; m->data = NULL; m->icap = 0; m->idx = NULL;
    return m;
}
static inline void AionIdMap_inc(AionIdMap m) { if (m != NULL) aion_rc_inc(m); }
static inline void AionIdMap_dec(AionIdMap m) {
    if (m != NULL && aion_rc_dec_check(m)) {
        for (int64_t i = 0; i < m->len; i++) m->data[i].dec(m->data[i].k);
        aion_mem_track_sub((int64_t)((size_t)m->cap * sizeof(AionIdMapEntry) + (size_t)m->icap * sizeof(int64_t)));
        free(m->data);
        free(m->idx);
        aion_rc_free_header(m);
    }
}
static inline uint64_t aion_idmap_hash(void* k) {
    uint64_t h = (uint64_t)(uintptr_t)k;
    h ^= h >> 33; h *= 0xff51afd7ed558ccdULL; h ^= h >> 33;
    return h;
}
// Slot in m->idx holding k, or the empty slot where k belongs (idx stores entry index + 1).
static int64_t aion_idmap_slot(AionIdMap m, void* k) {
    uint64_t mask = (uint64_t)m->icap - 1;
    uint64_t s = aion_idmap_hash(k) & mask;
    while (m->idx[s] != 0 && m->data[m->idx[s] - 1].k != k) s = (s + 1) & mask;
    return (int64_t)s;
}
static void aion_idmap_reindex(AionIdMap m, int64_t icap) {
    size_t bytes = aion_checked_mul_size(icap, sizeof(int64_t), "idmap growth overflow");
    aion_mem_track_add((int64_t)bytes - (int64_t)((size_t)m->icap * sizeof(int64_t)));
    free(m->idx);
    m->idx = (int64_t*)aion_xmalloc(bytes);
    memset(m->idx, 0, bytes);
    m->icap = icap;
    for (int64_t i = 0; i < m->len; i++) m->idx[aion_idmap_slot(m, m->data[i].k)] = i + 1;
}
static inline AionIdMap AionIdMap_cow(AionIdMap* mp) {
    AionIdMap m = *mp;
    if (AION_UNLIKELY(m == NULL)) { *mp = AionIdMap_new(); return *mp; }
    if (aion_rc_is_unique(m)) return m;
    AionIdMap r = AionIdMap_new();
    if (m->len > 0) {
        size_t bytes = aion_checked_mul_size(m->len, sizeof(AionIdMapEntry), "idmap allocation size overflow");
        aion_mem_track_add((int64_t)bytes);
        r->data = (AionIdMapEntry*)aion_xmalloc(bytes);
        r->cap = m->len;
        for (int64_t i = 0; i < m->len; i++) { aion_rc_inc(m->data[i].k); r->data[i] = m->data[i]; }
        r->len = m->len;
        aion_idmap_reindex(r, m->icap);
    }
    AionIdMap_dec(m);
    *mp = r;
    return r;
}
static int64_t AionIdMap_put(AionIdMap m, void* k, void (*dec)(void*), int64_t v) {
    if (m == NULL) aion_fail(AION_MSG_IDMAP_NIL_MAP);
    if (k == NULL) aion_fail(AION_MSG_IDMAP_NIL_KEY);
    if (m->icap > 0) {
        int64_t s = aion_idmap_slot(m, k);
        if (m->idx[s] != 0) { m->data[m->idx[s] - 1].v = v; return m->len; }
    }
    if (m->len >= m->cap) {
        int64_t old_cap = m->cap;
        if (old_cap > INT64_MAX / 4) aion_fail("idmap growth overflow");
        int64_t new_cap = old_cap > 0 ? old_cap * 2 : 8;
        size_t new_bytes = aion_checked_mul_size(new_cap, sizeof(AionIdMapEntry), "idmap growth overflow");
        aion_mem_track_add((int64_t)(new_bytes - (size_t)old_cap * sizeof(AionIdMapEntry)));
        m->data = (AionIdMapEntry*)aion_xrealloc(m->data, new_bytes);
        m->cap = new_cap;
    }
    if ((m->len + 1) * 2 > m->icap) aion_idmap_reindex(m, m->icap > 0 ? m->icap * 2 : 16);
    aion_rc_inc(k);
    m->data[m->len].k = k; m->data[m->len].dec = dec; m->data[m->len].v = v;
    m->len++;
    m->idx[aion_idmap_slot(m, k)] = m->len;
    return m->len;
}
static AionIdMap_GetRes AionIdMap_get(AionIdMap m, void* k) {
    AionIdMap_GetRes r = {0, 0};
    if (m == NULL || k == NULL || m->icap == 0) return r;
    int64_t s = aion_idmap_slot(m, k);
    if (m->idx[s] != 0) { r.r0 = m->data[m->idx[s] - 1].v; r.r1 = 1; }
    return r;
}
static inline int64_t AionIdMap_len(AionIdMap m) { return m == NULL ? 0 : m->len; }

// Self-contained FIPS 180-4 SHA-256 (zero external deps, RC-owned 64-char hex AionStr).
static uint32_t aion_rotr32(uint32_t x, uint32_t n) { return (x >> n) | (x << (32 - n)); }

static AionStr aion_sha256_hex(AionStr s) {
    static const uint32_t K[64] = {
        0x428a2f98u,0x71374491u,0xb5c0fbcfu,0xe9b5dba5u,0x3956c25bu,0x59f111f1u,0x923f82a4u,0xab1c5ed5u,
        0xd807aa98u,0x12835b01u,0x243185beu,0x550c7dc3u,0x72be5d74u,0x80deb1feu,0x9bdc06a7u,0xc19bf174u,
        0xe49b69c1u,0xefbe4786u,0x0fc19dc6u,0x240ca1ccu,0x2de92c6fu,0x4a7484aau,0x5cb0a9dcu,0x76f988dau,
        0x983e5152u,0xa831c66du,0xb00327c8u,0xbf597fc7u,0xc6e00bf3u,0xd5a79147u,0x06ca6351u,0x14292967u,
        0x27b70a85u,0x2e1b2138u,0x4d2c6dfcu,0x53380d13u,0x650a7354u,0x766a0abbu,0x81c2c92eu,0x92722c85u,
        0xa2bfe8a1u,0xa81a664bu,0xc24b8b70u,0xc76c51a3u,0xd192e819u,0xd6990624u,0xf40e3585u,0x106aa070u,
        0x19a4c116u,0x1e376c08u,0x2748774cu,0x34b0bcb5u,0x391c0cb3u,0x4ed8aa4au,0x5b9cca4fu,0x682e6ff3u,
        0x748f82eeu,0x78a5636fu,0x84c87814u,0x8cc70208u,0x90befffau,0xa4506cebu,0xbef9a3f7u,0xc67178f2u
    };
    uint32_t H[8] = {
        0x6a09e667u,0xbb67ae85u,0x3c6ef372u,0xa54ff53au,
        0x510e527fu,0x9b05688cu,0x1f83d9abu,0x5be0cd19u
    };
    uint64_t len = (uint64_t)(s.len > 0 ? s.len : 0);
    uint64_t padded = ((len + 9 + 63) / 64) * 64;
    aion_mem_track_add((int64_t)padded);
    uint8_t* msg = (uint8_t*)aion_xmalloc((size_t)padded);
    memset(msg, 0, (size_t)padded);
    if (len > 0) memcpy(msg, s.data, (size_t)len);
    msg[len] = 0x80u;
    uint64_t bitlen = len * 8u;
    for (int i = 0; i < 8; i++) msg[padded - 1 - i] = (uint8_t)((bitlen >> (8 * i)) & 0xFFu);
    for (uint64_t off = 0; off < padded; off += 64) {
        uint32_t w[64];
        for (int i = 0; i < 16; i++) {
            const uint8_t* p = msg + off + 4 * i;
            w[i] = ((uint32_t)p[0] << 24) | ((uint32_t)p[1] << 16) | ((uint32_t)p[2] << 8) | (uint32_t)p[3];
        }
        for (int i = 16; i < 64; i++) {
            uint32_t s0 = aion_rotr32(w[i-15], 7) ^ aion_rotr32(w[i-15], 18) ^ (w[i-15] >> 3);
            uint32_t s1 = aion_rotr32(w[i-2], 17) ^ aion_rotr32(w[i-2], 19) ^ (w[i-2] >> 10);
            w[i] = w[i-16] + s0 + w[i-7] + s1;
        }
        uint32_t a=H[0], b=H[1], c=H[2], d=H[3], e=H[4], f=H[5], g=H[6], h=H[7];
        for (int i = 0; i < 64; i++) {
            uint32_t S1 = aion_rotr32(e, 6) ^ aion_rotr32(e, 11) ^ aion_rotr32(e, 25);
            uint32_t ch = (e & f) ^ ((~e) & g);
            uint32_t t1 = h + S1 + ch + K[i] + w[i];
            uint32_t S0 = aion_rotr32(a, 2) ^ aion_rotr32(a, 13) ^ aion_rotr32(a, 22);
            uint32_t maj = (a & b) ^ (a & c) ^ (b & c);
            uint32_t t2 = S0 + maj;
            h=g; g=f; f=e; e=d+t1; d=c; c=b; b=a; a=t1+t2;
        }
        H[0]+=a; H[1]+=b; H[2]+=c; H[3]+=d; H[4]+=e; H[5]+=f; H[6]+=g; H[7]+=h;
    }
    aion_mem_track_sub((int64_t)padded);
    free(msg);
    static const char hex[] = "0123456789abcdef";
    AionStr out = aion_str_alloc(64);
    char* o = (char*)out.data;
    for (int i = 0; i < 8; i++) {
        for (int j = 0; j < 8; j++) {
            o[i * 8 + j] = hex[(H[i] >> (28 - 4 * j)) & 0xFu];
        }
    }
    return out;
}

// Text file helpers for append-only tx logs & persistence (zero GC, 0 leaks).
static int64_t aion_file_exists(AionStr path) {
    FILE* f = fopen(path.data, "rb");
    if (!f) return 0;
    fclose(f);
    return 1;
}

static AionStr aion_file_read_text(AionStr path) {
    FILE* f = fopen(path.data, "rb");
    if (!f) return aion_str_lit("");
    fseek(f, 0, SEEK_END);
    long sz = ftell(f);
    if (sz <= 0) { fclose(f); return aion_str_lit(""); }
    fseek(f, 0, SEEK_SET);
    AionStr out = aion_str_alloc((int64_t)sz);
    size_t got = fread((char*)out.data, 1, (size_t)sz, f);
    ((char*)out.data)[got] = '\0';
    out.len = (int64_t)got;
    fclose(f);
    return out;
}

static int64_t aion_file_append_line(AionStr path, AionStr line) {
    FILE* f = fopen(path.data, "ab");
    if (!f) aion_fail("file_append_line: open failed");
    if (line.len > 0) fwrite(line.data, 1, (size_t)line.len, f);
    fputc('\n', f);
    fclose(f);
    return 0;
}

#include <dirent.h>
static AionSliceStr aion_dir_list(AionStr path) {
    AionSliceStr out = AionSliceStr_new(0);
    DIR* d = opendir(path.data);
    if (!d) return out;
    struct dirent* ent;
    while ((ent = readdir(d)) != NULL) {
        if (strcmp(ent->d_name, ".") == 0 || strcmp(ent->d_name, "..") == 0) continue;
        int64_t n = (int64_t)strlen(ent->d_name);
        AionStr s = aion_str_alloc(n);
        memcpy((char*)s.data, ent->d_name, (size_t)n);
        AionSliceStr_push(out, s);
        aion_str_dec(s);
    }
    closedir(d);
    for (int64_t i = 0; i < out->len; i++) {
        for (int64_t j = i + 1; j < out->len; j++) {
            if (aion_str_cmp(out->data[j], out->data[i]) < 0) {
                AionStr tmp = out->data[i];
                out->data[i] = out->data[j];
                out->data[j] = tmp;
            }
        }
    }
    return out;
}

#include <fcntl.h>
#include <signal.h>
#include <sys/stat.h>
#include <unistd.h>

static volatile sig_atomic_t aion_sig_shutdown_flag = 0;
static void aion_sig_shutdown_handler(int sig) {
    (void)sig;
    aion_sig_shutdown_flag = 1;
}
static int64_t aion_sig_trap_shutdown(void) {
#ifdef AION_SANDBOX_MODE
    aion_fail("sandbox violation: signal trapping denied");
#endif
    aion_sig_shutdown_flag = 0;
    signal(SIGINT, aion_sig_shutdown_handler);
    signal(SIGTERM, aion_sig_shutdown_handler);
    return 0;
}
static int64_t aion_sig_shutdown_requested(void) {
    return aion_sig_shutdown_flag ? 1LL : 0LL;
}

static AionStr aion_env_get(AionStr key) {
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_ALLOW_ENV)
    (void)key;
    aion_fail("sandbox violation: env capability denied");
#endif
    if (!key.data || key.len <= 0) return aion_str_lit("");
    const char* v = getenv(key.data);
    if (!v) return aion_str_lit("");
    int64_t n = (int64_t)strlen(v);
    AionStr out = aion_str_alloc(n);
    if (n > 0) memcpy((char*)out.data, v, (size_t)n);
    return out;
}

static int aion_env_has(AionStr key) {
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_ALLOW_ENV)
    (void)key;
    aion_fail("sandbox violation: env capability denied");
#endif
    if (!key.data || key.len <= 0) return 0;
    return getenv(key.data) != NULL ? 1 : 0;
}

static int64_t aion_file_rename(AionStr oldp, AionStr newp) {
    if (!oldp.data || !newp.data) return -1;
    return rename(oldp.data, newp.data) == 0 ? 0LL : -1LL;
}

static int64_t aion_file_remove(AionStr p) {
    if (!p.data) return -1;
    return remove(p.data) == 0 ? 0LL : -1LL;
}

static int64_t aion_dir_mkdir_all(AionStr p) {
    if (!p.data || p.len <= 0) return -1;
    char* tmp = (char*)aion_scratch_alloc(p.len + 1, 1, 0);
    memcpy(tmp, p.data, (size_t)p.len);
    tmp[p.len] = '\0';
    for (int64_t i = 1; i < p.len; i++) {
        if (tmp[i] == '/') {
            tmp[i] = '\0';
            mkdir(tmp, 0755);
            tmp[i] = '/';
        }
    }
    int rc = mkdir(tmp, 0755);
    struct stat st;
    int ok = (rc == 0 || (stat(tmp, &st) == 0 && S_ISDIR(st.st_mode)));
    aion_scratch_free(tmp, p.len + 1, 1);
    return ok ? 0LL : -1LL;
}

static int64_t aion_file_open(AionStr path, int64_t mode) {
    int flags = O_RDONLY;
    if (mode == 1) flags = O_RDWR | O_CREAT;
    else if (mode == 2) flags = O_RDWR | O_CREAT | O_TRUNC;
    int fd = open(path.data, flags, 0644);
    return (int64_t)fd;
}

static AionSliceU8 aion_file_pread(int64_t fd, int64_t off, int64_t n) {
    if (fd < 0 || n <= 0) return AionSliceU8_new(0);
    AionSliceU8 out = AionSliceU8_new(n);
    ssize_t got = pread((int)fd, out->data, (size_t)n, (off_t)off);
    if (got < 0) got = 0;
    out->len = (int64_t)got;
    return out;
}

static int64_t aion_file_pwrite(int64_t fd, int64_t off, AionSliceU8 data) {
    if (fd < 0 || data == NULL || data->len <= 0) return 0;
    ssize_t w = pwrite((int)fd, data->data, (size_t)data->len, (off_t)off);
    return (int64_t)w;
}

static int64_t aion_file_fsync(int64_t fd) {
    if (fd < 0) return -1;
    return (int64_t)fsync((int)fd);
}

static int64_t aion_file_size(int64_t fd) {
    if (fd < 0) return -1;
    struct stat st;
    if (fstat((int)fd, &st) != 0) return -1;
    return (int64_t)st.st_size;
}

static int64_t aion_file_close(int64_t fd) {
    if (fd >= 0) close((int)fd);
    return 0;
}

// IEEE-754 f64 runtime helpers (M48).
static int64_t aion_f32_to_bits(float x) {
    uint32_t b = 0;
    memcpy(&b, &x, sizeof(float));
    return (int64_t)b;
}

static float aion_f32_from_bits(int64_t b) {
    uint32_t u = (uint32_t)b;
    float x = 0.0f;
    memcpy(&x, &u, sizeof(float));
    return x;
}

static int64_t aion_f64_to_bits(double x) {
    int64_t b = 0;
    memcpy(&b, &x, sizeof(double));
    return b;
}

static double aion_f64_from_bits(int64_t b) {
    double x = 0.0;
    memcpy(&x, &b, sizeof(double));
    return x;
}

static int aion_f64_is_nan(double x) { return isnan(x) ? 1 : 0; }
static int aion_f64_is_inf(double x) { return isinf(x) ? 1 : 0; }
static double aion_f64_nan(void) { return NAN; }
static double aion_f64_inf(int64_t sign) { return sign < 0 ? -INFINITY : INFINITY; }

static AionStr aion_f64_to_str(double x) {
    char buf[64];
    if (isnan(x)) {
        snprintf(buf, sizeof(buf), "NaN");
    } else if (isinf(x)) {
        snprintf(buf, sizeof(buf), "%s", signbit(x) ? "-Inf" : "+Inf");
    } else {
        snprintf(buf, sizeof(buf), "%.15g", x);
        if (strtod(buf, NULL) != x) {
            snprintf(buf, sizeof(buf), "%.16g", x);
            if (strtod(buf, NULL) != x) {
                snprintf(buf, sizeof(buf), "%.17g", x);
            }
        }
    }
    int64_t n = (int64_t)strlen(buf);
    AionStr out = aion_str_alloc(n);
    if (n > 0) memcpy((char*)out.data, buf, (size_t)n);
    return out;
}

static double aion_str_to_f64(AionStr s) {
    if (!s.data || s.len <= 0) return 0.0;
    return strtod(s.data, NULL);
}
`
