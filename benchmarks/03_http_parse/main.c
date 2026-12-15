#include <stdint.h>
#include <stdio.h>
#include <string.h>

static int64_t parse_http_len(const uint8_t* buf, int64_t n) {
    int64_t i = 0;
    uint64_t m_hash = 0;
    while (i < n) {
        uint8_t b = buf[i];
        if (b == 32) { i++; break; }
        m_hash = m_hash * 31ULL + (uint64_t)b;
        i++;
    }
    int64_t p_len = 0;
    while (i < n) {
        uint8_t b = buf[i];
        if (b == 32) { i++; break; }
        p_len++;
        i++;
    }
    while (i < n) {
        uint8_t b = buf[i++];
        if (b == 10) break;
    }
    int64_t hdrs = 0;
    uint64_t clen = 0;
    while (i < n) {
        int64_t line_start = i;
        int64_t colon = -1;
        while (i < n) {
            uint8_t b = buf[i];
            if (b == 58 && colon < 0) colon = i;
            i++;
            if (b == 10) break;
        }
        if (i - line_start <= 2) break;
        hdrs++;
        if (colon >= line_start && colon - line_start == 14) {
            if (buf[line_start] == 67 && buf[line_start + 13] == 104) {
                for (int64_t j = colon + 1; j < i; j++) {
                    int64_t d = (int64_t)buf[j];
                    if (d >= 48 && d <= 57) clen = clen * 10ULL + (uint64_t)(d - 48);
                }
            }
        }
    }
    return (int64_t)(m_hash + (uint64_t)(p_len * 17) + (uint64_t)(hdrs * 131) + clen);
}

int main(int argc, char** argv) {
    int64_t iters = 500000;
    if (argc >= 2 && strcmp(argv[1], "--smoke") == 0) iters = 5000;
    const char* s1 = "POST /v1/clearing/settle?batch=42 HTTP/1.1\r\nHost: api.aion.local\r\nUser-Agent: bench/1.0\r\nContent-Type: application/json\r\nContent-Length: 2048\r\nX-Request-Id: req-998877\r\n\r\n";
    const char* s2 = "GET /v1/accounts/alice/balance HTTP/1.1\r\nHost: api.aion.local\r\nAccept: */*\r\nContent-Length: 0\r\n\r\n";
    int64_t n1 = (int64_t)strlen(s1), n2 = (int64_t)strlen(s2);
    uint64_t acc = 0;
    for (int64_t i = 0; i < iters; i++) {
        if ((i & 1) == 0) acc += (uint64_t)parse_http_len((const uint8_t*)s1, n1);
        else acc += (uint64_t)parse_http_len((const uint8_t*)s2, n2);
    }
    printf("CHECKSUM=%lld\n", (long long)(int64_t)acc);
    return 0;
}
