#define _POSIX_C_SOURCE 200809L
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

typedef struct { int64_t balance; int64_t nonce; } Account;
typedef struct { int64_t from_id; int64_t to_id; int64_t amount; int64_t fee; } Receipt;

static int64_t now_ms(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (int64_t)ts.tv_sec * 1000LL + (int64_t)(ts.tv_nsec / 1000000LL);
}

static int cmp_i64(const void* a, const void* b) {
    int64_t x = *(const int64_t*)a, y = *(const int64_t*)b;
    return (x > y) - (x < y);
}

int main(int argc, char** argv) {
    int64_t n_batches = 100, txs_per_batch = 50000;
    if (argc >= 2 && strcmp(argv[1], "--smoke") == 0) {
        n_batches = 20;
        txs_per_batch = 1000;
    }
    const int64_t n_accts = 4096;
    Account* accts = (Account*)malloc((size_t)n_accts * sizeof(Account));
    for (int64_t i = 0; i < n_accts; i++) {
        accts[i].balance = 1000000000LL;
        accts[i].nonce = 0;
    }
    int64_t* latencies = (int64_t*)malloc((size_t)n_batches * sizeof(int64_t));
    uint64_t rng = 0x9e3779b97f4a7c15ULL;
    int64_t total_fees = 0;

    for (int64_t b = 0; b < n_batches; b++) {
        int64_t t0 = now_ms();
        Receipt* receipts = (Receipt*)calloc((size_t)txs_per_batch, sizeof(Receipt));
        for (int64_t t = 0; t < txs_per_batch; t++) {
            rng += 0x9e3779b97f4a7c15ULL;
            uint64_t z = rng;
            z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9ULL;
            z = (z ^ (z >> 27)) * 0x94d049bb133111ebULL;
            z ^= z >> 31;

            int64_t src = (int64_t)(z & 4095ULL);
            int64_t dst = (int64_t)((z >> 12) & 4095ULL);
            if (src == dst) dst = (dst + 1) & 4095;
            int64_t amt = (int64_t)((z >> 24) & 1023ULL) + 1;
            int64_t fee = (amt * 25LL) / 10000LL;
            int64_t debit = amt + fee;

            if (accts[src].balance >= debit) {
                accts[src].balance -= debit;
                accts[src].nonce++;
                accts[dst].balance += amt;
                total_fees += fee;
                receipts[t] = (Receipt){ src, dst, amt, fee };
            }
        }
        int64_t rsum = 0;
        for (int64_t k = 0; k < txs_per_batch; k++) {
            rsum = (int64_t)((uint64_t)rsum + (uint64_t)receipts[k].fee);
        }
        if (rsum < 0) total_fees += 0;
        free(receipts);
        latencies[b] = now_ms() - t0;
    }

    qsort(latencies, (size_t)n_batches, sizeof(int64_t), cmp_i64);
    uint64_t checksum = (uint64_t)total_fees;
    for (int64_t ci = 0; ci < n_accts; ci++) {
        checksum += (uint64_t)accts[ci].balance * (uint64_t)(ci + 1);
        checksum += (uint64_t)accts[ci].nonce;
    }
    int64_t p50 = latencies[n_batches / 2];
    int64_t p99_idx = (n_batches * 99) / 100;
    if (p99_idx >= n_batches) p99_idx = n_batches - 1;
    printf("CHECKSUM=%lld P50_MS=%lld P99_MS=%lld\n", (long long)(int64_t)checksum, (long long)p50, (long long)latencies[p99_idx]);
    free(latencies);
    free(accts);
    return 0;
}
