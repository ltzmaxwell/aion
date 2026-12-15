#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static int64_t weighted_sum(const uint8_t* data, int64_t n) {
    int64_t acc = 0;
    for (int64_t i = 0; i < n; i++) {
        acc += (int64_t)data[i] * 3;
    }
    return acc;
}

int main(int argc, char** argv) {
    const int64_t n = 8192;
    int64_t passes = 20000;
    if (argc >= 2 && strcmp(argv[1], "--smoke") == 0) passes = 200;
    uint8_t* data = (uint8_t*)malloc((size_t)n);
    for (int64_t i = 0; i < n; i++) {
        data[i] = (uint8_t)((i * 131 + 17) & 255);
    }
    uint64_t total = 0;
    for (int64_t p = 0; p < passes; p++) {
        int64_t idx = p & 8191;
        data[idx] = (uint8_t)((data[idx] + 1) & 255);
        total += (uint64_t)weighted_sum(data, n);
    }
    printf("CHECKSUM=%lld\n", (long long)(int64_t)total);
    free(data);
    return 0;
}
