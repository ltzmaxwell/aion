#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef struct { const char* k; int64_t v; } Entry;

static int cmp_entry(const void* a, const void* b) {
    return strcmp(((const Entry*)a)->k, ((const Entry*)b)->k);
}

static int64_t fnv1a_str(const char* s, size_t n) {
    uint64_t h = 1469598103934665603ULL;
    for (size_t i = 0; i < n; i++) {
        h = (h ^ (uint64_t)(uint8_t)s[i]) * 1099511628211ULL;
    }
    return (int64_t)h;
}

static int find_key(Entry* e, int n, const char* k) {
    int lo = 0, hi = n - 1;
    while (lo <= hi) {
        int mid = (lo + hi) / 2;
        int c = strcmp(e[mid].k, k);
        if (c == 0) return mid;
        if (c < 0) lo = mid + 1;
        else hi = mid - 1;
    }
    return -1;
}

int main(int argc, char** argv) {
    int64_t rounds = 12000;
    if (argc >= 2 && strcmp(argv[1], "--smoke") == 0) rounds = 300;
    const char* keys[16] = {
        "acct_09", "acct_02", "acct_15", "acct_00",
        "acct_11", "acct_04", "acct_13", "acct_06",
        "acct_01", "acct_14", "acct_07", "acct_03",
        "acct_12", "acct_05", "acct_10", "acct_08",
    };
    Entry entries[16];
    for (int i = 0; i < 16; i++) {
        entries[i].k = keys[i];
        entries[i].v = (int64_t)(i + 1) * 100;
    }
    qsort(entries, 16, sizeof(Entry), cmp_entry);

    uint64_t checksum = 0;
    char buf[1024];
    for (int64_t r = 0; r < rounds; r++) {
        int idx = find_key(entries, 16, keys[r & 15]);
        entries[idx].v += (r & 31) + 1;
        if ((r & 15) == 15) {
            size_t pos = 0;
            buf[pos++] = '{';
            for (int j = 0; j < 16; j++) {
                if (j > 0) buf[pos++] = ',';
                pos += (size_t)snprintf(buf + pos, sizeof(buf) - pos, "\"%s\":%lld", entries[j].k, (long long)entries[j].v);
            }
            buf[pos++] = '}';
            buf[pos] = '\0';
            checksum += (uint64_t)fnv1a_str(buf, pos);
        }
    }
    printf("CHECKSUM=%lld\n", (long long)(int64_t)checksum);
    return 0;
}
