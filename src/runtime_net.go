package main

// Minimal POSIX TCP socket runtime for zero-GC Aion networking (std/http, apps/aion-http, apps/aion-land).
const aionCNetRuntime = `
#include <sys/socket.h>
#include <netinet/in.h>
#include <arpa/inet.h>
#include <unistd.h>

static int64_t aion_flush_stdout(void) {
    fflush(stdout);
    return 0;
}

static int64_t aion_tcp_listen(int64_t port) {
    int fd = socket(AF_INET, SOCK_STREAM, 0);
    if (fd < 0) return -1;
    int yes = 1;
    setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &yes, sizeof(yes));
    struct sockaddr_in addr;
    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    addr.sin_port = htons((uint16_t)port);
    if (bind(fd, (struct sockaddr*)&addr, sizeof(addr)) < 0) {
        close(fd);
        return -1;
    }
    if (listen(fd, 64) < 0) {
        close(fd);
        return -1;
    }
    return (int64_t)fd;
}

static int64_t aion_tcp_port(int64_t fd) {
    struct sockaddr_in addr;
    socklen_t alen = sizeof(addr);
    if (getsockname((int)fd, (struct sockaddr*)&addr, &alen) < 0) return -1;
    return (int64_t)ntohs(addr.sin_port);
}

static int64_t aion_tcp_accept(int64_t fd) {
    int cfd = accept((int)fd, NULL, NULL);
    return (int64_t)cfd;
}

// Reads a complete HTTP/1.1 request (headers + Content-Length body) up to max_bytes.
static AionStr aion_tcp_read(int64_t fd, int64_t max_bytes) {
    if (max_bytes <= 0) max_bytes = 65536;
    char* buf = (char*)malloc((size_t)max_bytes + 1);
    int64_t total = 0;
    int64_t want_total = -1;
    while (total < max_bytes) {
        ssize_t n = read((int)fd, buf + total, (size_t)(max_bytes - total));
        if (n <= 0) break;
        total += (int64_t)n;
        buf[total] = '\0';
        if (want_total < 0) {
            char* sep = strstr(buf, "\r\n\r\n");
            if (sep != NULL) {
                int64_t hdr_end = (int64_t)(sep - buf) + 4;
                int64_t cl = 0;
                for (char* p = buf; p < sep; ) {
                    char* nl = strstr(p, "\r\n");
                    if (!nl) nl = sep;
                    if (nl - p > 15 &&
                        (p[0]=='C'||p[0]=='c') && (p[1]=='o'||p[1]=='O') &&
                        (p[7]=='-') && (p[8]=='L'||p[8]=='l')) {
                        char* colon = strchr(p, ':');
                        if (colon && colon < nl) cl = (int64_t)strtoll(colon + 1, NULL, 10);
                    }
                    p = (nl == sep) ? sep : nl + 2;
                }
                want_total = hdr_end + cl;
            }
        }
        if (want_total >= 0 && total >= want_total) break;
    }
    AionStr out = aion_str_alloc(total);
    if (total > 0) memcpy((char*)out.data, buf, (size_t)total);
    free(buf);
    return out;
}

static int64_t aion_tcp_write(int64_t fd, AionStr data) {
    int64_t sent = 0;
    while (sent < data.len) {
        ssize_t n = write((int)fd, data.data + sent, (size_t)(data.len - sent));
        if (n <= 0) break;
        sent += (int64_t)n;
    }
    return sent;
}

static int64_t aion_tcp_close(int64_t fd) {
    if (fd >= 0) close((int)fd);
    return 0;
}
`
