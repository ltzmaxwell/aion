#include <errno.h>
#include <inttypes.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef struct {
    int64_t id;
    char *symbol;
    size_t symbol_len;
    int64_t qty;
    int64_t price_cents;
    bool urgent;
} Order;

static char *encode_order(const Order *o, size_t *out_len) {
    char *buf = (char *)malloc(256);
    size_t pos = 0;
    pos += (size_t)snprintf(buf + pos, 256 - pos, "{\"id\":%" PRId64 ",\"symbol\":\"", o->id);
    for (size_t i = 0; i < o->symbol_len; i++) {
        unsigned char c = (unsigned char)o->symbol[i];
        if (c == '"' || c == '\\') {
            buf[pos++] = '\\';
            buf[pos++] = (char)c;
        } else if (c == '\n') {
            buf[pos++] = '\\'; buf[pos++] = 'n';
        } else if (c == '\r') {
            buf[pos++] = '\\'; buf[pos++] = 'r';
        } else if (c == '\t') {
            buf[pos++] = '\\'; buf[pos++] = 't';
        } else {
            buf[pos++] = (char)c;
        }
    }
    pos += (size_t)snprintf(buf + pos, 256 - pos, "\",\"qty\":%" PRId64 ",\"price_cents\":%" PRId64 ",\"urgent\":%s}",
                            o->qty, o->price_cents, o->urgent ? "true" : "false");
    buf[pos] = '\0';
    *out_len = pos;
    return buf;
}

static size_t skip_ws(const char *s, size_t n, size_t p) {
    while (p < n && (s[p] == ' ' || s[p] == '\t' || s[p] == '\n' || s[p] == '\r')) p++;
    return p;
}

static bool parse_str(const char *s, size_t n, size_t *pp, char **out, size_t *out_len) {
    size_t p = *pp;
    if (p >= n || s[p] != '"') return false;
    p++;
    char *buf = (char *)malloc(n - p + 1);
    size_t len = 0;
    while (p < n) {
        unsigned char c = (unsigned char)s[p];
        if (c == '"') {
            buf[len] = '\0';
            *out = buf;
            *out_len = len;
            *pp = p + 1;
            return true;
        }
        if (c < 0x20) { free(buf); return false; }
        if (c == '\\') {
            p++;
            if (p >= n) { free(buf); return false; }
            switch (s[p]) {
                case '"': case '\\': case '/': buf[len++] = s[p]; break;
                case 'b': buf[len++] = '\b'; break;
                case 'f': buf[len++] = '\f'; break;
                case 'n': buf[len++] = '\n'; break;
                case 'r': buf[len++] = '\r'; break;
                case 't': buf[len++] = '\t'; break;
                default: free(buf); return false;
            }
            p++;
            continue;
        }
        buf[len++] = (char)c;
        p++;
    }
    free(buf);
    return false;
}

static bool parse_i64(const char *s, size_t n, size_t *pp, int64_t *out) {
    size_t p = *pp;
    size_t start = p;
    if (p < n && s[p] == '-') p++;
    if (p >= n || s[p] < '0' || s[p] > '9') return false;
    if (s[p] == '0' && p + 1 < n && s[p + 1] >= '0' && s[p + 1] <= '9') return false;
    while (p < n && s[p] >= '0' && s[p] <= '9') p++;
    char tmp[32];
    size_t len = p - start;
    if (len >= sizeof(tmp)) return false;
    memcpy(tmp, s + start, len);
    tmp[len] = '\0';
    errno = 0;
    char *endp = NULL;
    long long v = strtoll(tmp, &endp, 10);
    if (errno != 0 || endp != tmp + len) return false;
    *out = (int64_t)v;
    *pp = p;
    return true;
}

static bool parse_bool(const char *s, size_t n, size_t *pp, bool *out) {
    size_t p = *pp;
    if (p + 4 <= n && memcmp(s + p, "true", 4) == 0) { *out = true; *pp = p + 4; return true; }
    if (p + 5 <= n && memcmp(s + p, "false", 5) == 0) { *out = false; *pp = p + 5; return true; }
    return false;
}

static bool decode_order(const char *s, size_t n, Order *o) {
    memset(o, 0, sizeof(*o));
    size_t p = skip_ws(s, n, 0);
    if (p >= n || s[p] != '{') return false;
    p++;
    uint8_t seen = 0;
    for (;;) {
        p = skip_ws(s, n, p);
        if (p >= n) { free(o->symbol); o->symbol = NULL; return false; }
        if (s[p] == '}') { p++; break; }
        if (seen != 0) {
            if (s[p] != ',') { free(o->symbol); o->symbol = NULL; return false; }
            p = skip_ws(s, n, p + 1);
        }
        char *key = NULL;
        size_t klen = 0;
        if (!parse_str(s, n, &p, &key, &klen)) { free(o->symbol); o->symbol = NULL; return false; }
        p = skip_ws(s, n, p);
        if (p >= n || s[p] != ':') { free(key); free(o->symbol); o->symbol = NULL; return false; }
        p = skip_ws(s, n, p + 1);
        bool ok = false;
        if (klen == 2 && memcmp(key, "id", 2) == 0) {
            ok = !(seen & 1) && parse_i64(s, n, &p, &o->id);
            seen |= 1;
        } else if (klen == 6 && memcmp(key, "symbol", 6) == 0) {
            ok = !(seen & 2) && parse_str(s, n, &p, &o->symbol, &o->symbol_len);
            seen |= 2;
        } else if (klen == 3 && memcmp(key, "qty", 3) == 0) {
            ok = !(seen & 4) && parse_i64(s, n, &p, &o->qty);
            seen |= 4;
        } else if (klen == 11 && memcmp(key, "price_cents", 11) == 0) {
            ok = !(seen & 8) && parse_i64(s, n, &p, &o->price_cents);
            seen |= 8;
        } else if (klen == 6 && memcmp(key, "urgent", 6) == 0) {
            ok = !(seen & 16) && parse_bool(s, n, &p, &o->urgent);
            seen |= 16;
        }
        free(key);
        if (!ok) { free(o->symbol); o->symbol = NULL; return false; }
    }
    p = skip_ws(s, n, p);
    if (p != n || seen != 31 || !(o->qty > 0 && o->price_cents >= 0)) {
        free(o->symbol); o->symbol = NULL;
        return false;
    }
    return true;
}

int main(int argc, char **argv) {
    int64_t rounds = 100000;
    if (argc >= 2 && strcmp(argv[1], "--smoke") == 0) rounds = 2000;
    const char *syms[4] = {"BTC/USD", "ETH\"X", "SOL\\1", "AION-V1"};
    const char *bad[5] = {
        "{\"id\":1,\"symbol\":\"A\",\"qty\":0,\"price_cents\":100,\"urgent\":true}",
        "{\"id\":1,\"symbol\":\"A\",\"qty\":2,\"price_cents\":-5,\"urgent\":false}",
        "{\"id\":1,\"symbol\":\"A\",\"qty\":2,\"price_cents\":10,\"urgent\":true,\"extra\":1}",
        "{\"id\":1,\"id\":2,\"symbol\":\"A\",\"qty\":2,\"price_cents\":10,\"urgent\":true}",
        "{\"id\":1,\"symbol\":\"A\",\"qty\":2,\"price_cents\":10,\"urgent\":true} trailing"
    };
    uint64_t checksum = 0;
    int64_t err_count = 0;
    for (int64_t r = 0; r < rounds; r++) {
        if (r % 10 == 9) {
            int64_t bidx = (r / 10) % 5;
            Order dec;
            if (decode_order(bad[bidx], strlen(bad[bidx]), &dec)) {
                checksum += (uint64_t)dec.id;
                free(dec.symbol);
            } else {
                err_count++;
                checksum += (uint64_t)(17 + bidx);
            }
        } else {
            Order ord = {
                .id = r + 1,
                .symbol = (char *)syms[r & 3],
                .symbol_len = strlen(syms[r & 3]),
                .qty = (r % 97) + 1,
                .price_cents = (r * 37) % 100000,
                .urgent = (r & 1) == 0,
            };
            size_t raw_len = 0;
            char *raw = encode_order(&ord, &raw_len);
            Order dec;
            if (decode_order(raw, raw_len, &dec)) {
                int64_t u = dec.urgent ? 1 : 0;
                int64_t val = dec.id + dec.qty * 31 + dec.price_cents * 7 + (int64_t)raw_len * 13 + (int64_t)dec.symbol_len * 5 + u;
                checksum += (uint64_t)val;
                free(dec.symbol);
            } else {
                err_count++;
            }
            free(raw);
        }
    }
    checksum += (uint64_t)(err_count * 1009);
    printf("CHECKSUM=%" PRId64 "\n", (int64_t)checksum);
    return 0;
}
