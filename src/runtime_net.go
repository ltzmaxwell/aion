package main

// Minimal POSIX TCP/UDP/Unix socket runtime for zero-GC Aion networking (std/http, apps/aion-http, apps/aion-land).
// Hardened with a generational socket handle table (prevents forged fd 0/1/2/file-fd access)
// and runtime sandbox allowlist guards on TCP, UDP, DNS lookup, and Unix domain sockets.
const aionCNetRuntime = `
#ifndef AION_SIM_MODE
#include <sys/socket.h>
#include <sys/un.h>
#include <sys/time.h>
#include <time.h>
#include <netinet/in.h>
#include <arpa/inet.h>
#include <netdb.h>
#include <unistd.h>
#include <fcntl.h>
#include <poll.h>
#include <errno.h>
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
    if (cfd >= 0) {
        fcntl(cfd, F_SETFD, FD_CLOEXEC);
        int fl = fcntl(cfd, F_GETFL, 0);
        if (fl >= 0 && (fl & O_NONBLOCK)) fcntl(cfd, F_SETFL, fl & ~O_NONBLOCK);
    }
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

// Writes to a socket; a peer that hung up yields -1 (EPIPE), never a SIGPIPE that kills the process.
static ssize_t aion_sock_write(int fd, const void* buf, size_t len) {
#if defined(MSG_NOSIGNAL)
    ssize_t n = send(fd, buf, len, MSG_NOSIGNAL);
#else
#if defined(SO_NOSIGPIPE)
    int one = 1;
    setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof(one));
#endif
    ssize_t n = send(fd, buf, len, 0);
#endif
    if (n < 0 && errno == ENOTSOCK) n = write(fd, buf, len);
    return n;
}

static int64_t aion_flush_stdout(void) {
    fflush(stdout);
    return 0;
}

typedef struct {
    int os_fd;
    uint32_t gen;
    int32_t in_use;
    int32_t closing; // closed by the program; the OS fd stays open until refs drops to 0
    uint32_t refs;   // calls currently using os_fd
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
            aion_net_fd_tab[i].closing = 0;
            aion_net_fd_tab[i].refs = 0;
            pthread_mutex_unlock(&aion_net_fd_mu);
            return ((int64_t)g << 20) | (int64_t)(i + 1);
        }
    }
    pthread_mutex_unlock(&aion_net_fd_mu);
    close(os_fd);
    return -1;
}

// Locks the table and returns the live slot named by handle, or traps.
static AionNetFdSlot* aion_net_fd_slot_locked(int64_t handle) {
    int64_t slot_num = (handle & 0xFFFFFLL) - 1;
    uint32_t gen = (uint32_t)((uint64_t)handle >> 20);
    if (handle <= 0 || slot_num < 0 || slot_num >= AION_MAX_NET_FDS || gen == 0U) {
        aion_fail("capability violation: invalid or closed network socket handle");
    }
    pthread_mutex_lock(&aion_net_fd_mu);
    AionNetFdSlot* s = &aion_net_fd_tab[slot_num];
    if (!s->in_use || s->closing || s->gen != gen) {
        pthread_mutex_unlock(&aion_net_fd_mu);
        aion_fail("capability violation: invalid or closed network socket handle");
    }
    return s;
}

// Pins the handle's OS fd for one call; every aion_net_fd_get needs one aion_net_fd_put.
static int aion_net_fd_get(int64_t handle, AionNetFdSlot** slot_out) {
    AionNetFdSlot* s = aion_net_fd_slot_locked(handle);
    s->refs++;
    int os_fd = s->os_fd;
    pthread_mutex_unlock(&aion_net_fd_mu);
    *slot_out = s;
    return os_fd;
}

static void aion_net_fd_put(AionNetFdSlot* s) {
    pthread_mutex_lock(&aion_net_fd_mu);
    int os_fd = -1;
    if (s->refs > 0 && --s->refs == 0 && s->closing) {
        os_fd = s->os_fd;
        s->os_fd = -1;
        s->closing = 0;
        s->in_use = 0;
    }
    pthread_mutex_unlock(&aion_net_fd_mu);
    if (os_fd >= 0) close(os_fd);
}

// Waits up to timeout_ms (< 0: no limit) for input on a pinned fd. It polls in short steps
// because shutdown() does not wake a poll/accept on every socket kind on every OS.
static int aion_net_poll_in(AionNetFdSlot* s, int os_fd, int64_t timeout_ms) {
    int64_t waited = 0;
    for (;;) {
        if (__atomic_load_n(&s->closing, __ATOMIC_ACQUIRE)) return 0;
        int64_t step = 100;
        if (timeout_ms >= 0 && timeout_ms - waited < step) step = timeout_ms - waited;
        struct pollfd pfd;
        pfd.fd = os_fd;
        pfd.events = POLLIN;
        pfd.revents = 0;
        int r = poll(&pfd, 1, (int)step);
        if (r > 0) return __atomic_load_n(&s->closing, __ATOMIC_ACQUIRE) ? 0 : 1;
        if (r < 0 && errno != EINTR) return -1;
        waited += step;
        if (timeout_ms >= 0 && waited >= timeout_ms) return 0;
    }
}

// Closing a handle in use wakes the users (shutdown) and leaves the close to the last one,
// so the OS fd number cannot be reused while a call still holds it.
static int64_t aion_net_fd_close(int64_t handle) {
    AionNetFdSlot* s = aion_net_fd_slot_locked(handle);
    int os_fd = s->os_fd;
    if (s->refs > 0) {
        s->closing = 1;
        shutdown(os_fd, SHUT_RDWR);
        pthread_mutex_unlock(&aion_net_fd_mu);
        return 0;
    }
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

static int64_t aion_tcp_listen_addr_opt(AionStr host, int64_t port, int shared) {
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_NET_LISTEN)
    (void)host; (void)port; (void)shared;
    aion_fail("sandbox violation: net listen denied");
#endif
    if (!host.data || host.len <= 0 || host.len >= 64 || port < 0 || port > 65535) return -1;
    if (memchr(host.data, '\0', (size_t)host.len) != NULL) return -1;
    char hbuf[64];
    memcpy(hbuf, host.data, (size_t)host.len);
    hbuf[host.len] = '\0';
    struct sockaddr_in addr;
    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    if (strcmp(hbuf, "localhost") == 0) {
        addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    } else if (inet_pton(AF_INET, hbuf, &addr.sin_addr) != 1) {
        return -1;
    }
#if defined(AION_SANDBOX_MODE)
    if (addr.sin_addr.s_addr != htonl(INADDR_LOOPBACK)) {
        aion_fail("sandbox violation: non-loopback net listen denied");
    }
#endif
    int fd = aion_socket_cloexec(AF_INET, SOCK_STREAM);
    if (fd < 0) return -1;
    int yes = 1;
    setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &yes, sizeof(yes));
    if (shared && setsockopt(fd, SOL_SOCKET, SO_REUSEPORT, &yes, sizeof(yes)) != 0) {
        close(fd);
        return -1;
    }
    addr.sin_port = htons((uint16_t)port);
    if (bind(fd, (struct sockaddr*)&addr, sizeof(addr)) < 0) {
        close(fd);
        return -1;
    }
    if (listen(fd, 128) < 0) {
        close(fd);
        return -1;
    }
    int lfl = fcntl(fd, F_GETFL, 0);
    if (lfl >= 0) fcntl(fd, F_SETFL, lfl | O_NONBLOCK);
    return aion_net_fd_alloc(fd);
}

static int64_t aion_tcp_listen_opt(int64_t port, int shared) {
    return aion_tcp_listen_addr_opt(aion_str_lit("127.0.0.1"), port, shared);
}

static int64_t aion_tcp_listen(int64_t port) { return aion_tcp_listen_opt(port, 0); }
static int64_t aion_tcp_listen_addr(AionStr host, int64_t port) { return aion_tcp_listen_addr_opt(host, port, 0); }
// Each program that shares the port must ask for it; the system refuses other users.
static int64_t aion_tcp_listen_shared(int64_t port) { return aion_tcp_listen_opt(port, 1); }

static AionStr aion_tcp_peer_addr(int64_t fd) {
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    struct sockaddr_in addr;
    socklen_t alen = sizeof(addr);
    int rc = getpeername(os_fd, (struct sockaddr*)&addr, &alen);
    aion_net_fd_put(slot);
    if (rc < 0 || addr.sin_family != AF_INET) return aion_str_lit("");
    char ipbuf[INET_ADDRSTRLEN];
    if (inet_ntop(AF_INET, &addr.sin_addr, ipbuf, sizeof(ipbuf)) == NULL) return aion_str_lit("");
    size_t n = strlen(ipbuf);
    AionStr out = aion_str_alloc((int64_t)n);
    if (n > 0) memcpy((char*)out.data, ipbuf, n);
    return out;
}

// Non-trapping shutdown(SHUT_RDWR) to wake blocked reader/writer threads cleanly before single-owner close.
static int64_t aion_tcp_shutdown(int64_t handle) {
    int64_t slot_num = (handle & 0xFFFFFLL) - 1;
    uint32_t gen = (uint32_t)((uint64_t)handle >> 20);
    if (handle <= 0 || slot_num < 0 || slot_num >= AION_MAX_NET_FDS || gen == 0U) return -1;
    pthread_mutex_lock(&aion_net_fd_mu);
    AionNetFdSlot* s = &aion_net_fd_tab[slot_num];
    if (!s->in_use || s->closing || s->gen != gen) {
        pthread_mutex_unlock(&aion_net_fd_mu);
        return -1;
    }
    s->refs++;
    int os_fd = s->os_fd;
    pthread_mutex_unlock(&aion_net_fd_mu);
    int rc = shutdown(os_fd, SHUT_RDWR);
    aion_net_fd_put(s);
    return rc == 0 ? 0 : -1;
}

static int64_t aion_tcp_port(int64_t fd) {
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    struct sockaddr_in addr;
    socklen_t alen = sizeof(addr);
    int rc = getsockname(os_fd, (struct sockaddr*)&addr, &alen);
    aion_net_fd_put(slot);
    if (rc < 0) return -1;
    return (int64_t)ntohs(addr.sin_port);
}

static int64_t aion_mono_ms(void) {
    struct timespec ts;
    if (clock_gettime(CLOCK_MONOTONIC, &ts) != 0) return 0;
    return (int64_t)ts.tv_sec * 1000LL + (int64_t)(ts.tv_nsec / 1000000LL);
}

static int aion_tcp_accept_wait(AionNetFdSlot* slot, int os_fd, int64_t timeout_ms) {
    int64_t deadline = timeout_ms >= 0 ? (aion_mono_ms() + timeout_ms) : -1;
    for (;;) {
        int64_t rem = -1;
        if (deadline >= 0) {
            rem = deadline - aion_mono_ms();
            if (rem < 0) rem = 0;
        }
        int pr = aion_net_poll_in(slot, os_fd, rem);
        if (pr <= 0) return -1;
        int cfd = aion_accept_cloexec(os_fd);
        if (cfd >= 0) return cfd;
        int e = errno;
        if (e == EAGAIN || e == EWOULDBLOCK || e == EINTR || e == ECONNABORTED) {
            if (deadline >= 0 && aion_mono_ms() >= deadline) return -1;
            continue;
        }
        return -1;
    }
}

static int64_t aion_tcp_accept(int64_t fd) {
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    int cfd = aion_tcp_accept_wait(slot, os_fd, -1);
    aion_net_fd_put(slot);
    return aion_net_fd_alloc(cfd);
}

static int64_t aion_tcp_accept_timeout(int64_t fd, int64_t ms) {
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    int cfd = aion_tcp_accept_wait(slot, os_fd, ms < 0 ? 0 : ms);
    aion_net_fd_put(slot);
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

// Connect with a bounded TCP handshake timeout (note: DNS resolution runs before connect; use IP literals for strict deadlines).
static int64_t aion_tcp_connect_timeout(AionStr host, int64_t port, int64_t timeout_ms) {
    if (!host.data || host.len <= 0 || memchr(host.data, '\0', (size_t)host.len) != NULL || port < 1 || port > 65535) return -1;
    aion_sandbox_check_net_dest(host, port);
    if (timeout_ms <= 0) timeout_ms = 1;
    if (timeout_ms > 3600000LL) timeout_ms = 3600000LL;
    struct sockaddr_in addr;
    if (aion_net_resolve4(host, port, &addr) != 0) return -1;
    int fd = aion_socket_cloexec(AF_INET, SOCK_STREAM);
    if (fd < 0) return -1;
    int orig_fl = fcntl(fd, F_GETFL, 0);
    if (orig_fl < 0 || fcntl(fd, F_SETFL, orig_fl | O_NONBLOCK) < 0) {
        close(fd);
        return -1;
    }
    int rc = connect(fd, (struct sockaddr*)&addr, sizeof(addr));
    if (rc < 0) {
        if (errno != EINPROGRESS && errno != EINTR) {
            close(fd);
            return -1;
        }
        int64_t deadline = aion_mono_ms() + timeout_ms;
        for (;;) {
            int64_t rem = deadline - aion_mono_ms();
            if (rem <= 0) {
                close(fd);
                return -1;
            }
            struct pollfd pfd;
            pfd.fd = fd;
            pfd.events = POLLOUT;
            pfd.revents = 0;
            int pr = poll(&pfd, 1, (int)rem);
            if (pr < 0 && errno == EINTR) continue;
            if (pr <= 0) {
                close(fd);
                return -1;
            }
            int so_err = 0;
            socklen_t so_len = sizeof(so_err);
            if (getsockopt(fd, SOL_SOCKET, SO_ERROR, &so_err, &so_len) < 0 || so_err != 0) {
                close(fd);
                return -1;
            }
            break;
        }
    }
    if (fcntl(fd, F_SETFL, orig_fl) < 0) {
        close(fd);
        return -1;
    }
    return aion_net_fd_alloc(fd);
}

static int64_t aion_tcp_set_timeout(int64_t fd, int64_t ms) {
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    struct timeval tv;
    tv.tv_sec = (time_t)(ms / 1000LL);
    tv.tv_usec = (suseconds_t)((ms % 1000LL) * 1000LL);
    setsockopt(os_fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
    setsockopt(os_fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof(tv));
    aion_net_fd_put(slot);
    return 0;
}

// Reads a complete HTTP/1.1 request (headers + Content-Length body) or raw TCP frame up to max_bytes.
static AionStr aion_tcp_read(int64_t fd, int64_t max_bytes) {
    if (max_bytes <= 0) max_bytes = 65536;
    if (max_bytes > AION_NET_READ_MAX) max_bytes = AION_NET_READ_MAX;
    aion_mem_track_add(max_bytes + 1);
    char* buf = (char*)aion_xmalloc((size_t)max_bytes + 1);
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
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
    aion_net_fd_put(slot);
    AionStr out = aion_str_alloc(total);
    if (total > 0) memcpy((char*)out.data, buf, (size_t)total);
    free(buf);
    aion_mem_track_sub(max_bytes + 1);
    return out;
}

static int64_t aion_tcp_write(int64_t fd, AionStr data) {
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    int64_t sent = 0;
    while (sent < data.len) {
        ssize_t n = aion_sock_write(os_fd, data.data + sent, (size_t)(data.len - sent));
        if (n <= 0) break;
        sent += (int64_t)n;
    }
    aion_net_fd_put(slot);
    return sent > 0 || data.len == 0 ? sent : -1;
}

static int64_t aion_tcp_close(int64_t fd) {
    return aion_net_fd_close(fd);
}

static AionSliceU8 aion_tcp_read_bytes(int64_t fd, int64_t max_bytes) {
    if (max_bytes < 0) max_bytes = 0;
    if (max_bytes > AION_NET_READ_MAX) max_bytes = AION_NET_READ_MAX;
    AionSliceU8 out = AionSliceU8_new(max_bytes);
    out->len = 0;
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    ssize_t n = max_bytes > 0 ? read(os_fd, out->data, (size_t)max_bytes) : 0;
    aion_net_fd_put(slot);
    if (n > 0) out->len = (int64_t)n;
    return out;
}

static int64_t aion_tcp_write_bytes(int64_t fd, AionSliceU8 data) {
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    int64_t sent = 0;
    while (data != NULL && sent < data->len) {
        ssize_t n = aion_sock_write(os_fd, data->data + sent, (size_t)(data->len - sent));
        if (n <= 0) break;
        sent += (int64_t)n;
    }
    aion_net_fd_put(slot);
    if (data == NULL) return -1;
    return sent > 0 || data->len == 0 ? sent : -1;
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
    if (port < 0 || port > 65535) return -1; // htons would wrap it onto another port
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
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    struct sockaddr_in addr;
    ssize_t n = -1;
    if (host.data && host.len > 0 && port >= 1 && port <= 65535 && data != NULL &&
        aion_net_resolve4(host, port, &addr) == 0) {
        n = sendto(os_fd, data->data, (size_t)data->len, 0, (struct sockaddr*)&addr, sizeof(addr));
    }
    aion_net_fd_put(slot);
    return n < 0 ? -1 : (int64_t)n;
}

static AionSliceStr aion_udp_recv_from(int64_t fd, int64_t max_bytes, int64_t timeout_ms) {
    AionSliceStr out = AionSliceStr_new(0);
    if (max_bytes <= 0) max_bytes = 65536;
    if (max_bytes > AION_NET_READ_MAX) max_bytes = AION_NET_READ_MAX;
    aion_mem_track_add(max_bytes + 1);
    char* buf = (char*)aion_xmalloc((size_t)max_bytes + 1);
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    int ready = aion_net_poll_in(slot, os_fd, timeout_ms) > 0;
    struct sockaddr_in from;
    memset(&from, 0, sizeof(from));
    socklen_t flen = sizeof(from);
    ssize_t n = ready ? recvfrom(os_fd, buf, (size_t)max_bytes, 0, (struct sockaddr*)&from, &flen) : -1;
    aion_net_fd_put(slot);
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

#endif // !AION_SIM_MODE
`

// aionCNetUnixRuntime holds the Unix socket calls. They need a writable Dir (so it comes after
// the caps runtime): the path is walked from the Dir root without following symlinks, the
// address names the parent directory by fd, and only a socket file is ever unlinked.
const aionCNetUnixRuntime = `
#ifndef AION_SIM_MODE
#if defined(__APPLE__)
extern int pthread_fchdir_np(int fd); // per-thread working directory (libSystem, macOS 10.12+)
#endif

static int64_t aion_unix_open(AionCapDir d, AionStr rel, int listening) {
#ifdef AION_SANDBOX_MODE
    (void)d; (void)rel; (void)listening;
    aion_fail("sandbox violation: unix domain sockets are denied in sandbox");
#endif
    aion_cap_dir_check(d);
    if (d->readonly) aion_fail("sandbox violation: unix socket on read-only Dir");
    char leaf[256];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    struct stat st;
    int exists = fstatat(pfd, leaf, &st, AT_SYMLINK_NOFOLLOW) == 0;
    if (strcmp(leaf, ".") == 0 || (exists && !S_ISSOCK(st.st_mode)) || (!exists && !listening) ||
        (exists && listening && unlinkat(pfd, leaf, 0) != 0)) {
        close(pfd);
        return -1;
    }
    struct sockaddr_un addr;
    memset(&addr, 0, sizeof(addr));
    addr.sun_family = AF_UNIX;
    int fd = aion_socket_cloexec(AF_UNIX, SOCK_STREAM);
    int rc = -1;
    if (fd >= 0) {
#if defined(__linux__)
        // /proc/self/fd/N resolves to the inode N names, so no path is walked again.
        int tfd = listening ? -1 : openat(pfd, leaf, O_PATH | O_NOFOLLOW | O_CLOEXEC);
        int n = listening ? snprintf(addr.sun_path, sizeof(addr.sun_path), "/proc/self/fd/%d/%s", pfd, leaf)
                          : snprintf(addr.sun_path, sizeof(addr.sun_path), "/proc/self/fd/%d", tfd);
        if ((listening || (tfd >= 0 && fstat(tfd, &st) == 0 && S_ISSOCK(st.st_mode))) &&
            n > 0 && (size_t)n < sizeof(addr.sun_path)) {
            rc = listening ? bind(fd, (struct sockaddr*)&addr, sizeof(addr)) : connect(fd, (struct sockaddr*)&addr, sizeof(addr));
        }
        if (tfd >= 0) close(tfd);
#elif defined(__APPLE__)
        size_t n = strlen(leaf);
        if (n < sizeof(addr.sun_path) && pthread_fchdir_np(pfd) == 0) {
            memcpy(addr.sun_path, leaf, n + 1);
            rc = listening ? bind(fd, (struct sockaddr*)&addr, sizeof(addr)) : connect(fd, (struct sockaddr*)&addr, sizeof(addr));
            if (pthread_fchdir_np(-1) != 0) aion_fail("runtime: cannot restore the thread working directory");
        }
#endif
        if (rc == 0 && listening) rc = listen(fd, 32);
        if (rc != 0) { close(fd); fd = -1; }
    }
    close(pfd);
    return fd < 0 ? -1 : aion_net_fd_alloc(fd);
}

static int64_t aion_unix_listen(AionCapDir d, AionStr rel) { return aion_unix_open(d, rel, 1); }
static int64_t aion_unix_connect(AionCapDir d, AionStr rel) { return aion_unix_open(d, rel, 0); }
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
