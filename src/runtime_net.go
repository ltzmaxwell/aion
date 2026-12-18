package main

// Minimal POSIX TCP/UDP/Unix socket runtime for zero-GC Aion networking (std/http, apps/aion-http, apps/aion-land).
// Hardened with a generational socket handle table (prevents forged fd 0/1/2/file-fd access)
// and runtime sandbox allowlist guards on TCP, UDP, DNS lookup, and Unix domain sockets.
const aionCNetRuntime = `
#ifndef AION_SIM_MODE
#include <sys/socket.h>
#include <sys/un.h>
#include <sys/time.h>
#include <netinet/in.h>
#include <arpa/inet.h>
#include <netdb.h>
#include <unistd.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <sys/resource.h>
#ifdef __linux__
#include <sys/syscall.h>
#endif
#ifdef __APPLE__
#include <libproc.h>
#endif
` + aionCNetAddrClass + `

// Close-on-exec from creation: atomic on Linux; elsewhere set at once, and an Exec child
// also closes every descriptor above stderr (aion_exec_child_close_fds), closing the gap.
static int aion_socket_cloexec(int domain, int type) {
#ifdef __linux__
    return socket(domain, type | SOCK_CLOEXEC, 0);
#else
    int fd = socket(domain, type, 0);
    if (fd >= 0) fcntl(fd, F_SETFD, FD_CLOEXEC);
    return fd;
#endif
}

static int aion_accept_cloexec(int fd) {
#ifdef __linux__
    return accept4(fd, NULL, NULL, SOCK_CLOEXEC);
#else
    int cfd = accept(fd, NULL, NULL);
    if (cfd >= 0) fcntl(cfd, F_SETFD, FD_CLOEXEC);
    return cfd;
#endif
}

static int aion_pipe_cloexec(int fds[2]) {
#ifdef __linux__
    return pipe2(fds, O_CLOEXEC);
#else
    if (pipe(fds) != 0) return -1;
    fcntl(fds[0], F_SETFD, FD_CLOEXEC);
    fcntl(fds[1], F_SETFD, FD_CLOEXEC);
    return 0;
#endif
}

#ifdef __APPLE__
static struct proc_fdinfo aion_exec_child_fds[4096];
#endif
// In a forked child before exec: close every fd >= 3 but keep (async-signal-safe calls only).
static void aion_exec_child_close_fds(int keep) {
#if defined(__linux__) && defined(SYS_close_range)
    int ok = 1;
    if (keep > 3 && syscall(SYS_close_range, 3U, (unsigned)(keep - 1), 0U) != 0) ok = 0;
    if (ok && syscall(SYS_close_range, (unsigned)(keep < 3 ? 3 : keep + 1), ~0U, 0U) == 0) return;
#elif defined(__APPLE__)
    int nb = proc_pidinfo(getpid(), PROC_PIDLISTFDS, 0, aion_exec_child_fds, (int)sizeof(aion_exec_child_fds));
    if (nb > 0 && (size_t)nb < sizeof(aion_exec_child_fds)) {
        for (int i = 0; i < nb / (int)sizeof(struct proc_fdinfo); i++) {
            int fd = aion_exec_child_fds[i].proc_fd;
            if (fd > 2 && fd != keep) close(fd);
        }
        return;
    }
#endif
    struct rlimit rl;
    long maxfd = 65536;
    if (getrlimit(RLIMIT_NOFILE, &rl) == 0 && rl.rlim_cur != RLIM_INFINITY) maxfd = (long)rl.rlim_cur;
    for (long fd = 3; fd < maxfd; fd++) {
        if (fd != keep) close((int)fd);
    }
}

static int64_t aion_flush_stdout(void) {
    fflush(stdout);
    return 0;
}

typedef struct {
    int os_fd;
    uint32_t gen;
    int32_t in_use;
} AionNetFdSlot;

#define AION_MAX_NET_FDS 1024
// One read buffer is at most 1 GiB (it is allocated up front), so max_bytes + 1 cannot overflow.
#define AION_NET_READ_MAX (1LL << 30)
static AionNetFdSlot aion_net_fd_tab[AION_MAX_NET_FDS];
static pthread_mutex_t aion_net_fd_mu = PTHREAD_MUTEX_INITIALIZER;

static int64_t aion_net_fd_alloc(int os_fd) {
    if (os_fd < 0) return -1;
    fcntl(os_fd, F_SETFD, FD_CLOEXEC);
    pthread_mutex_lock(&aion_net_fd_mu);
    for (int i = 0; i < AION_MAX_NET_FDS; i++) {
        if (!aion_net_fd_tab[i].in_use) {
            uint32_t g = (aion_net_fd_tab[i].gen + 1U) & 0x7FFFFFFFU;
            if (g == 0U) g = 1U;
            aion_net_fd_tab[i].gen = g;
            aion_net_fd_tab[i].os_fd = os_fd;
            aion_net_fd_tab[i].in_use = 1;
            pthread_mutex_unlock(&aion_net_fd_mu);
            return ((int64_t)g << 20) | (int64_t)(i + 1);
        }
    }
    pthread_mutex_unlock(&aion_net_fd_mu);
    close(os_fd);
    return -1;
}

static int aion_net_fd_lookup(int64_t handle) {
    if (handle <= 0) {
        aion_fail("capability violation: invalid or closed network socket handle");
    }
    int64_t slot_num = (handle & 0xFFFFFLL) - 1;
    uint32_t gen = (uint32_t)((uint64_t)handle >> 20);
    if (slot_num < 0 || slot_num >= AION_MAX_NET_FDS || gen == 0U) {
        aion_fail("capability violation: invalid or closed network socket handle");
    }
    pthread_mutex_lock(&aion_net_fd_mu);
    AionNetFdSlot s = aion_net_fd_tab[slot_num];
    pthread_mutex_unlock(&aion_net_fd_mu);
    if (!s.in_use || s.gen != gen) {
        aion_fail("capability violation: invalid or closed network socket handle");
    }
    return s.os_fd;
}

static int64_t aion_net_fd_close(int64_t handle) {
    if (handle <= 0) {
        aion_fail("capability violation: invalid or closed network socket handle");
    }
    int64_t slot_num = (handle & 0xFFFFFLL) - 1;
    uint32_t gen = (uint32_t)((uint64_t)handle >> 20);
    if (slot_num < 0 || slot_num >= AION_MAX_NET_FDS || gen == 0U) {
        aion_fail("capability violation: invalid or closed network socket handle");
    }
    pthread_mutex_lock(&aion_net_fd_mu);
    AionNetFdSlot* s = &aion_net_fd_tab[slot_num];
    if (!s->in_use || s->gen != gen) {
        pthread_mutex_unlock(&aion_net_fd_mu);
        aion_fail("capability violation: invalid or closed network socket handle");
    }
    int os_fd = s->os_fd;
    s->in_use = 0;
    s->os_fd = -1;
    pthread_mutex_unlock(&aion_net_fd_mu);
    close(os_fd);
    return 0;
}

#ifdef AION_SANDBOX_NET_ALLOW
static int aion_net_allow_has(const char* target, size_t n) {
    const char* p = AION_SANDBOX_NET_ALLOW;
    while (*p) {
        const char* comma = strchr(p, ',');
        size_t len = comma ? (size_t)(comma - p) : strlen(p);
        if (len == n && memcmp(p, target, len) == 0) return 1;
        if (!comma) break;
        p = comma + 1;
    }
    return 0;
}
#endif

static void aion_sandbox_check_net_dest(AionStr host, int64_t port) {
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_ALLOW_NET)
    (void)host; (void)port;
    aion_fail("sandbox violation: net capability denied");
#endif
#ifdef AION_SANDBOX_NET_ALLOW
    if (!host.data || host.len <= 0 || port < 1 || port > 65535) {
        aion_fail("sandbox violation: net destination denied");
    }
    if (memchr(host.data, '\0', (size_t)host.len) != NULL) {
        aion_fail("sandbox violation: NUL byte in net host");
    }
    char target[512];
    int n;
    if (memchr(host.data, ':', (size_t)host.len) != NULL && host.data[0] != '[') {
        // IPv6 entries are written [addr]:port in the allowlist.
        n = snprintf(target, sizeof(target), "[%.*s]:%lld", (int)host.len, host.data, (long long)port);
    } else {
        n = snprintf(target, sizeof(target), "%.*s:%lld", (int)host.len, host.data, (long long)port);
    }
    if (n <= 0 || (size_t)n >= sizeof(target)) {
        aion_fail("sandbox violation: net destination denied");
    }
    if (!aion_net_allow_has(target, (size_t)n)) aion_fail("sandbox violation: net destination denied");
#else
    (void)host; (void)port;
#endif
}

static void aion_sandbox_check_net_host(AionStr host) {
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_ALLOW_NET)
    (void)host;
    aion_fail("sandbox violation: net capability denied");
#endif
#ifdef AION_SANDBOX_NET_ALLOW
    if (!host.data || host.len <= 0) {
        aion_fail("sandbox violation: net host lookup denied");
    }
    if (memchr(host.data, '\0', (size_t)host.len) != NULL) {
        aion_fail("sandbox violation: NUL byte in net host");
    }
    const char* allow = AION_SANDBOX_NET_ALLOW;
    int matched = 0;
    const char* p = allow;
    while (*p) {
        const char* comma = strchr(p, ',');
        size_t elen = comma ? (size_t)(comma - p) : strlen(p);
        const char* colon = NULL;
        for (size_t i = elen; i > 0; i--) {
            if (p[i - 1] == ':') { colon = p + (i - 1); break; }
        }
        const char* hstart = p;
        size_t hlen = colon ? (size_t)(colon - p) : elen;
        if (hlen >= 2 && hstart[0] == '[' && hstart[hlen - 1] == ']') {
            hstart++;
            hlen -= 2;
        }
        if (hlen == (size_t)host.len && memcmp(hstart, host.data, hlen) == 0) {
            matched = 1;
            break;
        }
        if (!comma) break;
        p = comma + 1;
    }
    if (!matched) aion_fail("sandbox violation: net host lookup denied");
#else
    (void)host;
#endif
}

// An internal address is used only if "<ip>:<port>" (or "localhost:<port>" for loopback)
// is itself allowlisted, so an allowed name cannot be pointed at internal services.
static int aion_net_ip4_permitted(struct in_addr a, int64_t port) {
#ifdef AION_SANDBOX_NET_ALLOW
    uint32_t h = ntohl(a.s_addr);
    if (!aion_net_ip4_internal(h)) return 1;
    char ip[INET_ADDRSTRLEN];
    char t[64];
    if (inet_ntop(AF_INET, &a, ip, sizeof(ip)) == NULL) return 0;
    int n = snprintf(t, sizeof(t), "%s:%lld", ip, (long long)port);
    if (n > 0 && (size_t)n < sizeof(t) && aion_net_allow_has(t, (size_t)n)) return 1;
    if ((h >> 24) == 127U) {
        n = snprintf(t, sizeof(t), "localhost:%lld", (long long)port);
        if (n > 0 && (size_t)n < sizeof(t) && aion_net_allow_has(t, (size_t)n)) return 1;
    }
    return 0;
#else
    (void)a; (void)port;
    return 1;
#endif
}

// Thread-safe IPv4 resolution (getaddrinfo) of an already allowlisted host; the
// address that passes the check is the one connected to, so nothing is re-resolved.
static int aion_net_resolve4(AionStr host, int64_t port, struct sockaddr_in* out) {
    char name[256];
    if (!host.data || host.len <= 0 || (size_t)host.len >= sizeof(name) || port < 1 || port > 65535) return -1;
    if (memchr(host.data, '\0', (size_t)host.len) != NULL) return -1;
    memcpy(name, host.data, (size_t)host.len);
    name[host.len] = '\0';
    memset(out, 0, sizeof(*out));
    out->sin_family = AF_INET;
    out->sin_port = htons((uint16_t)port);
    struct in_addr cand[16];
    int nc = 0;
    if (strcmp(name, "localhost") == 0) {
        cand[nc++].s_addr = htonl(INADDR_LOOPBACK);
    } else {
        struct addrinfo hints, *res = NULL;
        memset(&hints, 0, sizeof(hints));
        hints.ai_family = AF_INET;
        hints.ai_socktype = SOCK_STREAM;
        if (getaddrinfo(name, NULL, &hints, &res) != 0 || res == NULL) return -1;
        for (struct addrinfo* p = res; p != NULL && nc < 16; p = p->ai_next) {
            if (p->ai_family == AF_INET) cand[nc++] = ((struct sockaddr_in*)p->ai_addr)->sin_addr;
        }
        freeaddrinfo(res);
    }
    for (int i = 0; i < nc; i++) {
        if (aion_net_ip4_permitted(cand[i], port)) {
            out->sin_addr = cand[i];
            return 0;
        }
    }
    if (nc > 0) aion_fail("sandbox violation: net host resolves to an internal (loopback/private/link-local) address that is not allowlisted");
    return -1;
}

static int64_t aion_tcp_listen(int64_t port) {
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_NET_LISTEN)
    (void)port;
    aion_fail("sandbox violation: net listen denied");
#endif
    int fd = aion_socket_cloexec(AF_INET, SOCK_STREAM);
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
    return aion_net_fd_alloc(fd);
}

static int64_t aion_tcp_port(int64_t fd) {
    int os_fd = aion_net_fd_lookup(fd);
    struct sockaddr_in addr;
    socklen_t alen = sizeof(addr);
    if (getsockname(os_fd, (struct sockaddr*)&addr, &alen) < 0) return -1;
    return (int64_t)ntohs(addr.sin_port);
}

static int64_t aion_tcp_accept(int64_t fd) {
    int os_fd = aion_net_fd_lookup(fd);
    int cfd = aion_accept_cloexec(os_fd);
    return aion_net_fd_alloc(cfd);
}

static int64_t aion_tcp_accept_timeout(int64_t fd, int64_t ms) {
    int os_fd = aion_net_fd_lookup(fd);
    struct pollfd pfd;
    pfd.fd = os_fd;
    pfd.events = POLLIN;
    pfd.revents = 0;
    int timeout_ms = ms < 0 ? 0 : (ms > 2147483647LL ? 2147483647 : (int)ms);
    int r = poll(&pfd, 1, timeout_ms);
    if (r <= 0) return -1;
    int cfd = aion_accept_cloexec(os_fd);
    return aion_net_fd_alloc(cfd);
}

static int64_t aion_tcp_connect(AionStr host, int64_t port) {
    aion_sandbox_check_net_dest(host, port);
    if (!host.data || host.len <= 0 || port < 1 || port > 65535) return -1;
    int fd = aion_socket_cloexec(AF_INET, SOCK_STREAM);
    if (fd < 0) return -1;
    struct sockaddr_in addr;
    if (aion_net_resolve4(host, port, &addr) != 0) { close(fd); return -1; }
    if (connect(fd, (struct sockaddr*)&addr, sizeof(addr)) < 0) {
        close(fd);
        return -1;
    }
    return aion_net_fd_alloc(fd);
}

static int64_t aion_tcp_set_timeout(int64_t fd, int64_t ms) {
    int os_fd = aion_net_fd_lookup(fd);
    struct timeval tv;
    tv.tv_sec = (time_t)(ms / 1000LL);
    tv.tv_usec = (suseconds_t)((ms % 1000LL) * 1000LL);
    setsockopt(os_fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
    setsockopt(os_fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof(tv));
    return 0;
}

// Reads a complete HTTP/1.1 request (headers + Content-Length body) or raw TCP frame up to max_bytes.
static AionStr aion_tcp_read(int64_t fd, int64_t max_bytes) {
    int os_fd = aion_net_fd_lookup(fd);
    if (max_bytes <= 0) max_bytes = 65536;
    if (max_bytes > AION_NET_READ_MAX) max_bytes = AION_NET_READ_MAX;
    aion_mem_track_add(max_bytes + 1);
    char* buf = (char*)aion_xmalloc((size_t)max_bytes + 1);
    int64_t total = 0;
    int64_t want_total = -1;
    int is_http = -1;
    while (total < max_bytes) {
        ssize_t n = read(os_fd, buf + total, (size_t)(max_bytes - total));
        if (n <= 0) break;
        total += (int64_t)n;
        buf[total] = '\0';
        if (is_http < 0) {
            if ((total >= 4 && (memcmp(buf, "GET ", 4) == 0 || memcmp(buf, "PUT ", 4) == 0)) ||
                (total >= 5 && (memcmp(buf, "POST ", 5) == 0 || memcmp(buf, "HEAD ", 5) == 0 || memcmp(buf, "HTTP/", 5) == 0)) ||
                (total >= 7 && memcmp(buf, "DELETE ", 7) == 0)) {
                is_http = 1;
            } else {
                is_http = 0;
            }
        }
        if (is_http == 0) break;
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
    aion_mem_track_sub(max_bytes + 1);
    return out;
}

static int64_t aion_tcp_write(int64_t fd, AionStr data) {
    int os_fd = aion_net_fd_lookup(fd);
    int64_t sent = 0;
    while (sent < data.len) {
        ssize_t n = write(os_fd, data.data + sent, (size_t)(data.len - sent));
        if (n <= 0) break;
        sent += (int64_t)n;
    }
    return sent;
}

static int64_t aion_tcp_close(int64_t fd) {
    return aion_net_fd_close(fd);
}

static AionSliceU8 aion_tcp_read_bytes(int64_t fd, int64_t max_bytes) {
    int os_fd = aion_net_fd_lookup(fd);
    if (max_bytes <= 0) return AionSliceU8_new(0);
    if (max_bytes > AION_NET_READ_MAX) max_bytes = AION_NET_READ_MAX;
    AionSliceU8 out = AionSliceU8_new(max_bytes);
    ssize_t n = read(os_fd, out->data, (size_t)max_bytes);
    if (n <= 0) { out->len = 0; return out; }
    out->len = (int64_t)n;
    return out;
}

static int64_t aion_tcp_write_bytes(int64_t fd, AionSliceU8 data) {
    int os_fd = aion_net_fd_lookup(fd);
    if (data == NULL) return -1;
    int64_t sent = 0;
    while (sent < data->len) {
        ssize_t n = write(os_fd, data->data + sent, (size_t)(data->len - sent));
        if (n <= 0) return sent > 0 ? sent : -1;
        sent += (int64_t)n;
    }
    return sent;
}

static AionSliceStr aion_net_lookup_host(AionStr host) {
    aion_sandbox_check_net_host(host);
    AionSliceStr out = AionSliceStr_new(0);
    if (!host.data || host.len <= 0) return out;
    struct addrinfo hints, *res = NULL;
    memset(&hints, 0, sizeof(hints));
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_STREAM;
    if (getaddrinfo(host.data, NULL, &hints, &res) != 0 || res == NULL) {
        return out;
    }
    for (struct addrinfo* p = res; p != NULL; p = p->ai_next) {
        char ipbuf[INET6_ADDRSTRLEN];
        const char* r = NULL;
        if (p->ai_family == AF_INET) {
            struct sockaddr_in* sin = (struct sockaddr_in*)p->ai_addr;
            r = inet_ntop(AF_INET, &sin->sin_addr, ipbuf, sizeof(ipbuf));
        } else if (p->ai_family == AF_INET6) {
            struct sockaddr_in6* sin6 = (struct sockaddr_in6*)p->ai_addr;
            r = inet_ntop(AF_INET6, &sin6->sin6_addr, ipbuf, sizeof(ipbuf));
        }
        if (r != NULL) {
            int64_t n = (int64_t)strlen(ipbuf);
            int dup = 0;
            for (int64_t j = 0; j < out->len; j++) {
                if (out->data[j].len == n && memcmp(out->data[j].data, ipbuf, (size_t)n) == 0) {
                    dup = 1;
                    break;
                }
            }
            if (!dup) {
                AionStr s = aion_str_alloc(n);
                memcpy((char*)s.data, ipbuf, (size_t)n);
                AionSliceStr_push(out, s);
                aion_str_dec(s);
            }
        }
    }
    freeaddrinfo(res);
    return out;
}

static int64_t aion_udp_bind(int64_t port) {
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_NET_LISTEN)
    (void)port;
    aion_fail("sandbox violation: net listen denied");
#endif
    int fd = aion_socket_cloexec(AF_INET, SOCK_DGRAM);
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
    return aion_net_fd_alloc(fd);
}

static int64_t aion_udp_send_to(int64_t fd, AionStr host, int64_t port, AionSliceU8 data) {
    aion_sandbox_check_net_dest(host, port);
    int os_fd = aion_net_fd_lookup(fd);
    if (!host.data || host.len <= 0 || port < 1 || port > 65535 || data == NULL) return -1;
    struct sockaddr_in addr;
    if (aion_net_resolve4(host, port, &addr) != 0) return -1;
    ssize_t n = sendto(os_fd, data->data, (size_t)data->len, 0, (struct sockaddr*)&addr, sizeof(addr));
    return n < 0 ? -1 : (int64_t)n;
}

static AionSliceStr aion_udp_recv_from(int64_t fd, int64_t max_bytes, int64_t timeout_ms) {
    int os_fd = aion_net_fd_lookup(fd);
    AionSliceStr out = AionSliceStr_new(0);
    if (max_bytes <= 0) max_bytes = 65536;
    if (max_bytes > AION_NET_READ_MAX) max_bytes = AION_NET_READ_MAX;
    if (timeout_ms >= 0) {
        struct pollfd pfd;
        pfd.fd = os_fd;
        pfd.events = POLLIN;
        pfd.revents = 0;
        int tms = timeout_ms > 2147483647LL ? 2147483647 : (int)timeout_ms;
        int r = poll(&pfd, 1, tms);
        if (r <= 0) return out;
    }
    aion_mem_track_add(max_bytes + 1);
    char* buf = (char*)aion_xmalloc((size_t)max_bytes + 1);
    struct sockaddr_in from;
    socklen_t flen = sizeof(from);
    ssize_t n = recvfrom(os_fd, buf, (size_t)max_bytes, 0, (struct sockaddr*)&from, &flen);
    if (n < 0) {
        free(buf);
        aion_mem_track_sub(max_bytes + 1);
        return out;
    }
    char ipbuf[INET_ADDRSTRLEN];
    inet_ntop(AF_INET, &from.sin_addr, ipbuf, sizeof(ipbuf));
    AionStr hs = aion_str_alloc((int64_t)strlen(ipbuf));
    memcpy((char*)hs.data, ipbuf, strlen(ipbuf));
    AionStr ps = aion_i64_to_str((int64_t)ntohs(from.sin_port));
    AionStr ds = aion_str_alloc((int64_t)n);
    if (n > 0) memcpy((char*)ds.data, buf, (size_t)n);
    free(buf);
    aion_mem_track_sub(max_bytes + 1);
    AionSliceStr_push(out, hs); aion_str_dec(hs);
    AionSliceStr_push(out, ps); aion_str_dec(ps);
    AionSliceStr_push(out, ds); aion_str_dec(ds);
    return out;
}

static int64_t aion_unix_listen(AionStr path) {
#ifdef AION_SANDBOX_MODE
    (void)path;
    aion_fail("sandbox violation: unix domain sockets are denied in sandbox");
#endif
    if (!path.data || path.len <= 0 || (size_t)path.len >= sizeof(((struct sockaddr_un*)0)->sun_path)) return -1;
    int fd = aion_socket_cloexec(AF_UNIX, SOCK_STREAM);
    if (fd < 0) return -1;
    struct sockaddr_un addr;
    memset(&addr, 0, sizeof(addr));
    addr.sun_family = AF_UNIX;
    memcpy(addr.sun_path, path.data, (size_t)path.len);
    addr.sun_path[path.len] = '\0';
    unlink(addr.sun_path);
    if (bind(fd, (struct sockaddr*)&addr, sizeof(addr)) < 0) {
        close(fd);
        return -1;
    }
    if (listen(fd, 32) < 0) {
        close(fd);
        return -1;
    }
    return aion_net_fd_alloc(fd);
}

static int64_t aion_unix_connect(AionStr path) {
#ifdef AION_SANDBOX_MODE
    (void)path;
    aion_fail("sandbox violation: unix domain sockets are denied in sandbox");
#endif
    if (!path.data || path.len <= 0 || (size_t)path.len >= sizeof(((struct sockaddr_un*)0)->sun_path)) return -1;
    int fd = aion_socket_cloexec(AF_UNIX, SOCK_STREAM);
    if (fd < 0) return -1;
    struct sockaddr_un addr;
    memset(&addr, 0, sizeof(addr));
    addr.sun_family = AF_UNIX;
    memcpy(addr.sun_path, path.data, (size_t)path.len);
    addr.sun_path[path.len] = '\0';
    if (connect(fd, (struct sockaddr*)&addr, sizeof(addr)) < 0) {
        close(fd);
        return -1;
    }
    return aion_net_fd_alloc(fd);
}
#endif // !AION_SIM_MODE
`

// aionCNetAddrClass flags addresses that are not publicly routable. It needs only
// <string.h>, <stdint.h> and <netinet/in.h>, so tests compile it on its own.
const aionCNetAddrClass = `
/* IPv4 in host byte order: 0/8, 10/8, 100.64/10, 127/8, 169.254/16, 172.16/12,
   192.168/16, 224/4 multicast and 240/4 reserved (incl. 255.255.255.255). */
static inline int aion_net_ip4_internal(uint32_t a) {
    uint32_t o = a >> 24;
    return o == 0U || o == 10U || o == 127U || o >= 224U ||
           (a & 0xFFC00000U) == 0x64400000U ||
           (a & 0xFFFF0000U) == 0xA9FE0000U ||
           (a & 0xFFF00000U) == 0xAC100000U ||
           (a & 0xFFFF0000U) == 0xC0A80000U;
}

/* IPv6: fc00::/7, fe80::/10, fec0::/10, ff00::/8, and IPv4 embedded in
   ::/96 (covers :: and ::1), ::ffff:0:0/96 or 64:ff9b::/96 is judged as IPv4. */
static inline int aion_net_ip6_internal(const unsigned char* b) {
    static const unsigned char nat64[12] = {0x00, 0x64, 0xFF, 0x9B};
    static const unsigned char mapped[12] = {0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xFF, 0xFF};
    static const unsigned char zero[12] = {0};
    if ((b[0] & 0xFEU) == 0xFCU || b[0] == 0xFFU) return 1;
    if (b[0] == 0xFEU && (b[1] & 0x80U) == 0x80U) return 1;
    if (memcmp(b, zero, 12) == 0 || memcmp(b, mapped, 12) == 0 || memcmp(b, nat64, 12) == 0) {
        return aion_net_ip4_internal(((uint32_t)b[12] << 24) | ((uint32_t)b[13] << 16) | ((uint32_t)b[14] << 8) | (uint32_t)b[15]);
    }
    return 0;
}
`
