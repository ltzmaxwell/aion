package cruntime

// Minimal POSIX TCP/UDP/Unix socket runtime for zero-GC Aion networking (std/http, apps/aion-http, apps/aion-land).
// Hardened with a generational socket handle table (prevents forged fd 0/1/2/file-fd access)
// and runtime sandbox allowlist guards on TCP, UDP, DNS lookup, and Unix domain sockets.
const Net = `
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
#include <limits.h>
#include <poll.h>
#include <errno.h>
#include <pthread.h>
#include <sys/resource.h>
#ifdef __linux__
#include <sys/syscall.h>
#include <sys/epoll.h>
#include <sys/eventfd.h>
#endif
#if defined(__APPLE__) || defined(__FreeBSD__) || defined(__OpenBSD__) || defined(__NetBSD__)
#include <sys/event.h>
#endif
#ifdef __APPLE__
#include <libproc.h>
#endif
` + NetAddrClass + `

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
AION_GLOBAL struct proc_fdinfo aion_exec_child_fds[4096];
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
    int32_t shut;    // shutdown(SHUT_RDWR) requested; wakes blocked poll/accept/recv loops
    uint32_t refs;   // calls currently using os_fd
    pthread_mutex_t wr_mu; // serializes SO_SNDTIMEO save/restore on non-Linux write_timeout
    int32_t mu_init;
} AionNetFdSlot;

#define AION_MAX_NET_FDS 1024
// One read buffer is at most 1 GiB (it is allocated up front), so max_bytes + 1 cannot overflow.
#define AION_NET_READ_MAX (1LL << 30)
AION_GLOBAL AionNetFdSlot aion_net_fd_tab[AION_MAX_NET_FDS];
AION_GLOBAL pthread_mutex_t aion_net_fd_mu AION_INIT(PTHREAD_MUTEX_INITIALIZER);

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
            aion_net_fd_tab[i].shut = 0;
            aion_net_fd_tab[i].refs = 0;
            if (!aion_net_fd_tab[i].mu_init) {
                pthread_mutex_init(&aion_net_fd_tab[i].wr_mu, NULL);
                aion_net_fd_tab[i].mu_init = 1;
            }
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
        s->shut = 0;
        s->in_use = 0;
    }
    pthread_mutex_unlock(&aion_net_fd_mu);
    if (os_fd >= 0) close(os_fd);
}

static int aion_net_slot_stopped(AionNetFdSlot* s) {
    return __atomic_load_n(&s->closing, __ATOMIC_ACQUIRE) || __atomic_load_n(&s->shut, __ATOMIC_ACQUIRE);
}

static int64_t aion_mono_ms(void) {
    struct timespec ts;
    if (clock_gettime(CLOCK_MONOTONIC, &ts) != 0) return 0;
    return (int64_t)ts.tv_sec * 1000LL + (int64_t)(ts.tv_nsec / 1000000LL);
}

static int64_t aion_deadline_ms(int64_t timeout_ms) {
    if (timeout_ms < 0) return -1;
    int64_t now0 = aion_mono_ms();
    return (now0 >= 0 && timeout_ms > INT64_MAX - now0) ? INT64_MAX : (now0 + timeout_ms);
}

// Waits up to timeout_ms (< 0: no limit, 0: poll once) for input on a pinned fd.
// Uses a real monotonic deadline so EINTR never drops unelapsed wait time and close wakes it.
static int aion_net_poll_in(AionNetFdSlot* s, int os_fd, int64_t timeout_ms) {
    int64_t deadline = aion_deadline_ms(timeout_ms);
    int tried = 0;
    for (;;) {
        if (aion_net_slot_stopped(s)) return 0;
        int64_t step = 100;
        int64_t rem = -1;
        if (deadline >= 0) {
            rem = deadline - aion_mono_ms();
            if (rem <= 0) {
                if (tried) return 0;
                step = 0;
            } else if (rem < step) {
                step = rem;
            }
        }
        struct pollfd pfd;
        pfd.fd = os_fd;
        pfd.events = POLLIN;
        pfd.revents = 0;
        int r = poll(&pfd, 1, (int)step);
        if (r > 0) return aion_net_slot_stopped(s) ? 0 : 1;
        if (r < 0) {
            if (errno == EINTR) continue;
            return -1;
        }
        tried = 1;
        if (deadline >= 0 && rem <= 0) return 0;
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
    __atomic_store_n(&s->shut, 1, __ATOMIC_RELEASE);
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

static int aion_tcp_accept_wait(AionNetFdSlot* slot, int os_fd, int64_t timeout_ms) {
    int64_t deadline = aion_deadline_ms(timeout_ms);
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
            if (aion_net_slot_stopped(slot) || (deadline >= 0 && aion_mono_ms() >= deadline)) return -1;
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
                if (cl < 0) {
                    want_total = hdr_end;
                } else if (cl > max_bytes - hdr_end) {
                    want_total = max_bytes;
                } else {
                    want_total = hdr_end + cl;
                }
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

// Writes data under one total monotonic deadline (ms); returns bytes sent or -1.
// Linux uses MSG_DONTWAIT without touching socket options; non-Linux uses bounded SO_SNDTIMEO
// under a deadline-bounded per-slot lock (avoid mixing concurrent Net.write/set_timeout on one fd).
static int64_t aion_tcp_write_timeout(int64_t fd, AionStr data, int64_t timeout_ms) {
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    if (timeout_ms <= 0) {
        aion_net_fd_put(slot);
        return -1;
    }
    if (data.len <= 0) {
        aion_net_fd_put(slot);
        return 0;
    }
    int64_t deadline = aion_deadline_ms(timeout_ms);
    int64_t sent = 0;
#ifdef __linux__
    while (sent < data.len) {
        if (aion_net_slot_stopped(slot)) break;
        int64_t rem = deadline - aion_mono_ms();
        if (rem <= 0) break;
        int step = rem > 100 ? 100 : (int)rem;
        struct pollfd pfd;
        pfd.fd = os_fd;
        pfd.events = POLLOUT;
        pfd.revents = 0;
        int pr = poll(&pfd, 1, step);
        if (pr < 0) {
            if (errno == EINTR) continue;
            break;
        }
        if (pr == 0) continue;
        if (aion_net_slot_stopped(slot)) break;
        if (pfd.revents & (POLLERR | POLLHUP | POLLNVAL)) break;
        ssize_t n = send(os_fd, data.data + sent, (size_t)(data.len - sent), MSG_NOSIGNAL | MSG_DONTWAIT);
        if (n > 0) {
            sent += (int64_t)n;
            continue;
        }
        if (n < 0 && (errno == EINTR || errno == EAGAIN || errno == EWOULDBLOCK)) continue;
        break;
    }
#else
    int locked = 0;
    for (;;) {
        if (pthread_mutex_trylock(&slot->wr_mu) == 0) {
            locked = 1;
            break;
        }
        if (aion_net_slot_stopped(slot) || aion_mono_ms() >= deadline) break;
        struct timespec ts = {0, 1000000L};
        nanosleep(&ts, NULL);
    }
    if (!locked) {
        aion_net_fd_put(slot);
        return -1;
    }
    struct timeval orig_tv;
    socklen_t orig_len = sizeof(orig_tv);
    int have_orig = (getsockopt(os_fd, SOL_SOCKET, SO_SNDTIMEO, &orig_tv, &orig_len) == 0);
    while (sent < data.len) {
        if (aion_net_slot_stopped(slot)) break;
        int64_t rem = deadline - aion_mono_ms();
        if (rem <= 0) break;
        int step = rem > 50 ? 50 : (int)rem;
        struct pollfd pfd;
        pfd.fd = os_fd;
        pfd.events = POLLOUT;
        pfd.revents = 0;
        int pr = poll(&pfd, 1, step);
        if (pr < 0) {
            if (errno == EINTR) continue;
            break;
        }
        if (pr == 0) continue;
        if (aion_net_slot_stopped(slot)) break;
        if (pfd.revents & (POLLERR | POLLHUP | POLLNVAL)) break;
        rem = deadline - aion_mono_ms();
        if (rem <= 0) break;
        int send_ms = rem > 25 ? 25 : (int)rem;
        struct timeval tv;
        tv.tv_sec = (time_t)(send_ms / 1000);
        tv.tv_usec = (suseconds_t)((send_ms % 1000) * 1000);
        setsockopt(os_fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof(tv));
        size_t chunk = (size_t)(data.len - sent);
        if (chunk > 2048) chunk = 2048;
        ssize_t n = aion_sock_write(os_fd, data.data + sent, chunk);
        if (n > 0) {
            sent += (int64_t)n;
            continue;
        }
        if (n < 0 && (errno == EINTR || errno == EAGAIN || errno == EWOULDBLOCK)) continue;
        break;
    }
    if (have_orig) setsockopt(os_fd, SOL_SOCKET, SO_SNDTIMEO, &orig_tv, sizeof(orig_tv));
    pthread_mutex_unlock(&slot->wr_mu);
#endif
    aion_net_fd_put(slot);
    return sent > 0 ? sent : -1;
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
    if (max_bytes > 0) {
        struct timeval rtv = {0, 0};
        socklen_t rlen = sizeof(rtv);
        int64_t limit_ms = -1;
        if (getsockopt(os_fd, SOL_SOCKET, SO_RCVTIMEO, &rtv, &rlen) == 0 && (rtv.tv_sec > 0 || rtv.tv_usec > 0)) {
            int64_t sec = (int64_t)rtv.tv_sec;
            int64_t usec_ms = (int64_t)((rtv.tv_usec + 999) / 1000);
            if (sec >= (INT64_MAX - usec_ms) / 1000LL) {
                limit_ms = INT64_MAX;
            } else {
                limit_ms = sec * 1000LL + usec_ms;
            }
        }
        int64_t deadline = aion_deadline_ms(limit_ms);
        ssize_t n = -1;
        int tried = 0;
        for (;;) {
            if (deadline >= 0) {
                int64_t rem = deadline - aion_mono_ms();
                if (rem <= 0) {
                    if (tried) { n = -1; break; }
                    rem = 0;
                }
                int pr = aion_net_poll_in(slot, os_fd, rem);
                if (pr < 0) { n = -1; break; }
                if (pr == 0) {
                    if (aion_net_slot_stopped(slot) || aion_mono_ms() >= deadline) { n = -1; break; }
                    tried = 1;
                    continue;
                }
                tried = 1;
                n = recv(os_fd, out->data, (size_t)max_bytes, MSG_DONTWAIT);
                if (n >= 0) break;
                int e = errno;
                if (e == EAGAIN || e == EWOULDBLOCK || e == EINTR) {
                    if (aion_net_slot_stopped(slot) || aion_mono_ms() >= deadline) { n = -1; break; }
                    continue;
                }
                break;
            }
            tried = 1;
            n = read(os_fd, out->data, (size_t)max_bytes);
            if (n < 0 && errno == EINTR) continue;
            break;
        }
        if (n > 0) out->len = (int64_t)n;
    }
    aion_net_fd_put(slot);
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
    int64_t deadline = aion_deadline_ms(timeout_ms);
    struct sockaddr_in from;
    memset(&from, 0, sizeof(from));
    socklen_t flen = sizeof(from);
    ssize_t n = -1;
    int tried = 0;
    for (;;) {
        int64_t rem = -1;
        if (deadline >= 0) {
            rem = deadline - aion_mono_ms();
            if (rem <= 0) {
                if (tried) break;
                rem = 0;
            }
        }
        int pr = aion_net_poll_in(slot, os_fd, rem);
        if (pr < 0) break;
        if (pr == 0) {
            if (aion_net_slot_stopped(slot) || (deadline >= 0 && aion_mono_ms() >= deadline)) break;
            tried = 1;
            continue;
        }
        tried = 1;
        flen = sizeof(from);
        n = recvfrom(os_fd, buf, (size_t)max_bytes, MSG_DONTWAIT, (struct sockaddr*)&from, &flen);
        if (n >= 0) break;
        int e = errno;
        if (e == EAGAIN || e == EWOULDBLOCK || e == EINTR) {
            if (aion_net_slot_stopped(slot) || (deadline >= 0 && aion_mono_ms() >= deadline)) break;
            continue;
        }
        break;
    }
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

// NetUnix holds the Unix socket calls. They need a writable Dir (so it comes after
// the caps runtime): the path is walked from the Dir root without following symlinks, the
// address names the parent directory by fd, and only a socket file is ever unlinked.
const NetUnix = `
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
        if (rc == 0 && listening) {
            rc = listen(fd, 32);
            if (rc == 0) {
                int ufl = fcntl(fd, F_GETFL, 0);
                if (ufl >= 0) fcntl(fd, F_SETFL, ufl | O_NONBLOCK);
            }
        }
        if (rc != 0) { close(fd); fd = -1; }
    }
    close(pfd);
    return fd < 0 ? -1 : aion_net_fd_alloc(fd);
}

static int64_t aion_unix_listen(AionCapDir d, AionStr rel) { return aion_unix_open(d, rel, 1); }
static int64_t aion_unix_connect(AionCapDir d, AionStr rel) { return aion_unix_open(d, rel, 0); }

static AionSliceI64 aion_net_socketpair(void) {
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_ALLOW_NET)
    aion_fail("sandbox violation: net capability denied");
#endif
    AionSliceI64 out = AionSliceI64_new(0);
    int fds[2] = {-1, -1};
#ifdef __linux__
    if (socketpair(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0, fds) != 0) return out;
#else
    if (socketpair(AF_UNIX, SOCK_STREAM, 0, fds) != 0) return out;
    fcntl(fds[0], F_SETFD, FD_CLOEXEC);
    fcntl(fds[1], F_SETFD, FD_CLOEXEC);
#endif
    int64_t h0 = aion_net_fd_alloc(fds[0]);
    if (h0 <= 0) {
        close(fds[1]);
        return out;
    }
    int64_t h1 = aion_net_fd_alloc(fds[1]);
    if (h1 <= 0) {
        aion_net_fd_close(h0);
        return out;
    }
    AionSliceI64_push(out, h0);
    AionSliceI64_push(out, h1);
    return out;
}

// --- Opt-in non-blocking socket operations & OS Event Poller (kqueue / epoll) ---

static int aion_net_fd_is_live(int64_t handle) {
    int64_t slot_num = (handle & 0xFFFFFLL) - 1;
    uint32_t gen = (uint32_t)((uint64_t)handle >> 20);
    if (handle <= 0 || slot_num < 0 || slot_num >= AION_MAX_NET_FDS || gen == 0U) return 0;
    pthread_mutex_lock(&aion_net_fd_mu);
    AionNetFdSlot* s = &aion_net_fd_tab[slot_num];
    int live = (s->in_use && !s->closing && s->gen == gen) ? 1 : 0;
    pthread_mutex_unlock(&aion_net_fd_mu);
    return live;
}

static int64_t aion_net_set_nonblocking(int64_t fd, int64_t on) {
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    int flags = fcntl(os_fd, F_GETFL, 0);
    int rc = -1;
    if (flags >= 0) {
        int next = on ? (flags | O_NONBLOCK) : (flags & ~O_NONBLOCK);
        rc = fcntl(os_fd, F_SETFL, next);
    }
    aion_net_fd_put(slot);
    return rc < 0 ? -1 : 0;
}

// Non-blocking accept: returns >0 (new generational handle), 0 (EAGAIN/WouldBlock), or -1 (error).
static int64_t aion_net_try_accept(int64_t fd) {
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    int cfd = aion_accept_cloexec(os_fd);
    int saved_errno = errno;
    aion_net_fd_put(slot);
    if (cfd >= 0) return aion_net_fd_alloc(cfd);
    if (saved_errno == EAGAIN || saved_errno == EWOULDBLOCK) return 0;
    return -1;
}

// Non-blocking single read returning tagged byte slice:
//   len == 0          -> error
//   data[0] == 0      -> EOF (len == 1)
//   data[0] == 1      -> WouldBlock / EAGAIN (len == 1)
//   data[0] == 2      -> OK, payload is data[1..len)
static AionSliceU8 aion_net_try_read(int64_t fd, int64_t max_bytes) {
    if (max_bytes < 0) max_bytes = 0;
    if (max_bytes > AION_NET_READ_MAX - 1) max_bytes = AION_NET_READ_MAX - 1;
    AionSliceU8 out = AionSliceU8_new(max_bytes + 1);
    out->len = 0;
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
    if (max_bytes == 0) {
        aion_net_fd_put(slot);
        out->data[0] = 2;
        out->len = 1;
        return out;
    }
    ssize_t n = recv(os_fd, out->data + 1, (size_t)max_bytes, MSG_DONTWAIT);
    int saved_errno = errno;
    if (n < 0 && saved_errno == ENOTSOCK) {
        n = read(os_fd, out->data + 1, (size_t)max_bytes);
        saved_errno = errno;
    }
    aion_net_fd_put(slot);
    if (n > 0) {
        out->data[0] = 2;
        out->len = (int64_t)n + 1;
    } else if (n == 0) {
        out->data[0] = 0;
        out->len = 1;
    } else if (saved_errno == EAGAIN || saved_errno == EWOULDBLOCK) {
        out->data[0] = 1;
        out->len = 1;
    }
    return out;
}

// Non-blocking single write: returns >=0 bytes written, -2 on EAGAIN/WouldBlock, -1 on error.
static int64_t aion_net_try_write_bytes(int64_t fd, AionSliceU8 data) {
    if (data == NULL) return -1;
    if (data->len == 0) return 0;
    AionNetFdSlot* slot;
    int os_fd = aion_net_fd_get(fd, &slot);
#ifdef MSG_NOSIGNAL
    ssize_t n = send(os_fd, data->data, (size_t)data->len, MSG_DONTWAIT | MSG_NOSIGNAL);
#else
#ifdef SO_NOSIGPIPE
    int one = 1;
    setsockopt(os_fd, SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof(one));
#endif
    ssize_t n = send(os_fd, data->data, (size_t)data->len, MSG_DONTWAIT);
#endif
    int saved_errno = errno;
    if (n < 0 && saved_errno == ENOTSOCK) {
        n = write(os_fd, data->data, (size_t)data->len);
        saved_errno = errno;
    }
    aion_net_fd_put(slot);
    if (n >= 0) return (int64_t)n;
    if (saved_errno == EAGAIN || saved_errno == EWOULDBLOCK) return -2;
    return -1;
}

#define AION_POLL_READ  1LL
#define AION_POLL_WRITE 2LL
#define AION_POLL_ERR   4LL
#define AION_POLL_WAKE  8LL
#define AION_MAX_POLLERS 128
#define AION_POLLER_WAKE_IDENT ((uintptr_t)0xA10CAFE1ULL)

typedef struct {
    int poll_fd;
    int wake_fd;
    uint32_t gen;
    int32_t in_use;
    int32_t closing;
    uint32_t refs;
} AionPollerSlot;

AION_GLOBAL AionPollerSlot aion_poller_tab[AION_MAX_POLLERS];
AION_GLOBAL pthread_mutex_t aion_poller_mu AION_INIT(PTHREAD_MUTEX_INITIALIZER);

static int64_t aion_poller_alloc(int poll_fd, int wake_fd) {
    if (poll_fd < 0) return -1;
    pthread_mutex_lock(&aion_poller_mu);
    for (int i = 0; i < AION_MAX_POLLERS; i++) {
        if (!aion_poller_tab[i].in_use) {
            uint32_t g = (aion_poller_tab[i].gen + 1U) & 0x7FFFFFFFU;
            if (g == 0U) g = 1U;
            aion_poller_tab[i].gen = g;
            aion_poller_tab[i].poll_fd = poll_fd;
            aion_poller_tab[i].wake_fd = wake_fd;
            aion_poller_tab[i].in_use = 1;
            aion_poller_tab[i].closing = 0;
            aion_poller_tab[i].refs = 0;
            pthread_mutex_unlock(&aion_poller_mu);
            return ((int64_t)g << 20) | (int64_t)(i + 1);
        }
    }
    pthread_mutex_unlock(&aion_poller_mu);
    if (wake_fd >= 0) close(wake_fd);
    close(poll_fd);
    return -1;
}

static AionPollerSlot* aion_poller_slot_locked(int64_t handle) {
    int64_t slot_num = (handle & 0xFFFFFLL) - 1;
    uint32_t gen = (uint32_t)((uint64_t)handle >> 20);
    if (handle <= 0 || slot_num < 0 || slot_num >= AION_MAX_POLLERS || gen == 0U) {
        aion_fail("capability violation: invalid or closed poller handle");
    }
    pthread_mutex_lock(&aion_poller_mu);
    AionPollerSlot* s = &aion_poller_tab[slot_num];
    if (!s->in_use || s->closing || s->gen != gen) {
        pthread_mutex_unlock(&aion_poller_mu);
        aion_fail("capability violation: invalid or closed poller handle");
    }
    return s;
}

static int aion_poller_get(int64_t handle, AionPollerSlot** slot_out, int* wake_out) {
    AionPollerSlot* s = aion_poller_slot_locked(handle);
    s->refs++;
    int pfd = s->poll_fd;
    if (wake_out != NULL) *wake_out = s->wake_fd;
    pthread_mutex_unlock(&aion_poller_mu);
    *slot_out = s;
    return pfd;
}

static void aion_poller_put(AionPollerSlot* s) {
    pthread_mutex_lock(&aion_poller_mu);
    int pfd = -1;
    int wfd = -1;
    if (s->refs > 0 && --s->refs == 0 && __atomic_load_n(&s->closing, __ATOMIC_ACQUIRE)) {
        pfd = s->poll_fd;
        wfd = s->wake_fd;
        s->poll_fd = -1;
        s->wake_fd = -1;
        __atomic_store_n(&s->closing, 0, __ATOMIC_RELEASE);
        s->in_use = 0;
    }
    pthread_mutex_unlock(&aion_poller_mu);
    if (wfd >= 0) close(wfd);
    if (pfd >= 0) close(pfd);
}

static void aion_poller_trigger_wake_raw(int poll_fd, int wake_fd) {
#if defined(__APPLE__) || defined(__FreeBSD__) || defined(__OpenBSD__) || defined(__NetBSD__)
    (void)wake_fd;
    struct kevent ev;
    EV_SET(&ev, AION_POLLER_WAKE_IDENT, EVFILT_USER, 0, NOTE_TRIGGER, 0, NULL);
    (void)kevent(poll_fd, &ev, 1, NULL, 0, NULL);
#elif defined(__linux__)
    (void)poll_fd;
    if (wake_fd >= 0) {
        uint64_t one = 1;
        ssize_t r = write(wake_fd, &one, sizeof(one));
        (void)r;
    }
#else
    (void)poll_fd; (void)wake_fd;
#endif
}

static int64_t aion_poller_new(void) {
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_ALLOW_NET)
    aion_fail("sandbox violation: net capability denied");
#endif
#if defined(__APPLE__) || defined(__FreeBSD__) || defined(__OpenBSD__) || defined(__NetBSD__)
    int kq = kqueue();
    if (kq < 0) return -1;
    fcntl(kq, F_SETFD, FD_CLOEXEC);
    struct kevent ev;
    EV_SET(&ev, AION_POLLER_WAKE_IDENT, EVFILT_USER, EV_ADD | EV_CLEAR, 0, 0, NULL);
    if (kevent(kq, &ev, 1, NULL, 0, NULL) < 0) {
        close(kq);
        return -1;
    }
    return aion_poller_alloc(kq, -1);
#elif defined(__linux__)
    int ep = epoll_create1(EPOLL_CLOEXEC);
    if (ep < 0) return -1;
    int wfd = eventfd(0, EFD_NONBLOCK | EFD_CLOEXEC);
    if (wfd < 0) {
        close(ep);
        return -1;
    }
    struct epoll_event ev;
    memset(&ev, 0, sizeof(ev));
    ev.events = EPOLLIN;
    ev.data.u64 = 0ULL;
    if (epoll_ctl(ep, EPOLL_CTL_ADD, wfd, &ev) < 0) {
        close(wfd);
        close(ep);
        return -1;
    }
    return aion_poller_alloc(ep, wfd);
#else
    return -1;
#endif
}

static int64_t aion_poller_ctl(int64_t phandle, int64_t sock_handle, int64_t events, int is_mod) {
    AionPollerSlot* pslot;
    int pfd = aion_poller_get(phandle, &pslot, NULL);
    AionNetFdSlot* sslot;
    int sfd = aion_net_fd_get(sock_handle, &sslot);
    int rc = 0;
#if defined(__APPLE__) || defined(__FreeBSD__) || defined(__OpenBSD__) || defined(__NetBSD__)
    struct kevent ev;
    if (events & AION_POLL_READ) {
        EV_SET(&ev, (uintptr_t)sfd, EVFILT_READ, EV_ADD | EV_ENABLE, 0, 0, (void*)(uintptr_t)sock_handle);
        if (kevent(pfd, &ev, 1, NULL, 0, NULL) < 0) rc = -1;
    } else if (is_mod) {
        EV_SET(&ev, (uintptr_t)sfd, EVFILT_READ, EV_DELETE, 0, 0, NULL);
        if (kevent(pfd, &ev, 1, NULL, 0, NULL) < 0 && errno != ENOENT) rc = -1;
    }
    if (rc == 0) {
        if (events & AION_POLL_WRITE) {
            EV_SET(&ev, (uintptr_t)sfd, EVFILT_WRITE, EV_ADD | EV_ENABLE, 0, 0, (void*)(uintptr_t)sock_handle);
            if (kevent(pfd, &ev, 1, NULL, 0, NULL) < 0) rc = -1;
        } else if (is_mod) {
            EV_SET(&ev, (uintptr_t)sfd, EVFILT_WRITE, EV_DELETE, 0, 0, NULL);
            if (kevent(pfd, &ev, 1, NULL, 0, NULL) < 0 && errno != ENOENT) rc = -1;
        }
    }
#elif defined(__linux__)
    struct epoll_event ev;
    memset(&ev, 0, sizeof(ev));
    if (events & AION_POLL_READ) ev.events |= EPOLLIN;
    if (events & AION_POLL_WRITE) ev.events |= EPOLLOUT;
    ev.data.u64 = (uint64_t)sock_handle;
    rc = epoll_ctl(pfd, is_mod ? EPOLL_CTL_MOD : EPOLL_CTL_ADD, sfd, &ev);
    if (rc < 0 && !is_mod && errno == EEXIST) {
        rc = epoll_ctl(pfd, EPOLL_CTL_MOD, sfd, &ev);
    }
#else
    (void)pfd; (void)sfd; (void)events; (void)is_mod; rc = -1;
#endif
    aion_net_fd_put(sslot);
    aion_poller_put(pslot);
    return rc < 0 ? -1 : 0;
}

static int64_t aion_poller_add(int64_t phandle, int64_t sock_handle, int64_t events) {
    return aion_poller_ctl(phandle, sock_handle, events, 0);
}

static int64_t aion_poller_mod(int64_t phandle, int64_t sock_handle, int64_t events) {
    return aion_poller_ctl(phandle, sock_handle, events, 1);
}

static int64_t aion_poller_del(int64_t phandle, int64_t sock_handle) {
    AionPollerSlot* pslot;
    int pfd = aion_poller_get(phandle, &pslot, NULL);
    AionNetFdSlot* sslot;
    int sfd = aion_net_fd_get(sock_handle, &sslot);
    int rc = 0;
#if defined(__APPLE__) || defined(__FreeBSD__) || defined(__OpenBSD__) || defined(__NetBSD__)
    struct kevent ev;
    EV_SET(&ev, (uintptr_t)sfd, EVFILT_READ, EV_DELETE, 0, 0, NULL);
    if (kevent(pfd, &ev, 1, NULL, 0, NULL) < 0 && errno != ENOENT) rc = -1;
    EV_SET(&ev, (uintptr_t)sfd, EVFILT_WRITE, EV_DELETE, 0, 0, NULL);
    if (kevent(pfd, &ev, 1, NULL, 0, NULL) < 0 && errno != ENOENT) rc = -1;
#elif defined(__linux__)
    if (epoll_ctl(pfd, EPOLL_CTL_DEL, sfd, NULL) < 0 && errno != ENOENT) rc = -1;
#else
    (void)pfd; (void)sfd; rc = -1;
#endif
    aion_net_fd_put(sslot);
    aion_poller_put(pslot);
    return rc < 0 ? -1 : 0;
}

static int64_t aion_poller_wake(int64_t phandle) {
    AionPollerSlot* pslot;
    int wfd = -1;
    int pfd = aion_poller_get(phandle, &pslot, &wfd);
    aion_poller_trigger_wake_raw(pfd, wfd);
    aion_poller_put(pslot);
    return 0;
}

static int64_t aion_poller_close(int64_t phandle) {
    AionPollerSlot* s = aion_poller_slot_locked(phandle);
    int pfd = s->poll_fd;
    int wfd = s->wake_fd;
    if (s->refs > 0) {
        __atomic_store_n(&s->closing, 1, __ATOMIC_RELEASE);
        s->refs++; // keep poll_fd & wake_fd alive across wake so fds cannot be closed/reused mid-wake (C1)
        pthread_mutex_unlock(&aion_poller_mu);
        aion_poller_trigger_wake_raw(pfd, wfd);
        aion_poller_put(s);
        return 0;
    }
    s->in_use = 0;
    s->poll_fd = -1;
    s->wake_fd = -1;
    __atomic_store_n(&s->closing, 0, __ATOMIC_RELEASE);
    pthread_mutex_unlock(&aion_poller_mu);
    if (wfd >= 0) close(wfd);
    if (pfd >= 0) close(pfd);
    return 0;
}

static void aion_poller_emit_coalesced(AionSliceI64 out, int64_t fd_handle, int64_t mask) {
    for (int64_t i = 0; i + 1 < out->len; i += 2) {
        if (out->data[i] == fd_handle) {
            out->data[i + 1] |= mask;
            return;
        }
    }
    AionSliceI64_push(out, fd_handle);
    AionSliceI64_push(out, mask);
}

// Returns flat []i64 of (handle, mask) pairs. Every socket handle is revalidated against
// aion_net_fd_tab's generation under lock so closed/recycled OS fds never deliver stale events.
static AionSliceI64 aion_poller_wait(int64_t phandle, int64_t max_events, int64_t timeout_ms) {
    if (max_events <= 0) max_events = 1;
    if (max_events > 1024) max_events = 1024;
    AionSliceI64 out = AionSliceI64_new(0);
    // Pin poller handle; if it is already closing (same gen), return cleanly instead of trapping.
    int64_t slot_num = (phandle & 0xFFFFFLL) - 1;
    uint32_t gen = (uint32_t)((uint64_t)phandle >> 20);
    if (phandle <= 0 || slot_num < 0 || slot_num >= AION_MAX_POLLERS || gen == 0U) {
        aion_fail("capability violation: invalid or closed poller handle");
    }
    pthread_mutex_lock(&aion_poller_mu);
    AionPollerSlot* pslot = &aion_poller_tab[slot_num];
    if (!pslot->in_use || pslot->gen != gen) {
        pthread_mutex_unlock(&aion_poller_mu);
        aion_fail("capability violation: invalid or closed poller handle");
    }
    if (__atomic_load_n(&pslot->closing, __ATOMIC_ACQUIRE)) {
        pthread_mutex_unlock(&aion_poller_mu);
        return out;
    }
    pslot->refs++;
    int pfd = pslot->poll_fd;
    int wfd = pslot->wake_fd;
    pthread_mutex_unlock(&aion_poller_mu);
#if defined(__APPLE__) || defined(__FreeBSD__) || defined(__OpenBSD__) || defined(__NetBSD__)
    (void)wfd;
    size_t buf_bytes = (size_t)max_events * sizeof(struct kevent);
    aion_mem_track_add((int64_t)buf_bytes);
    struct kevent* evs = (struct kevent*)aion_xmalloc(buf_bytes);
    struct timespec ts;
    struct timespec* tsp = NULL;
    if (timeout_ms >= 0) {
        ts.tv_sec = (time_t)(timeout_ms / 1000LL);
        ts.tv_nsec = (long)((timeout_ms % 1000LL) * 1000000LL);
        tsp = &ts;
    }
    int n = kevent(pfd, NULL, 0, evs, (int)max_events, tsp);
    if (n > 0 && !__atomic_load_n(&pslot->closing, __ATOMIC_ACQUIRE)) {
        for (int i = 0; i < n; i++) {
            if (evs[i].filter == EVFILT_USER) {
                aion_poller_emit_coalesced(out, 0, AION_POLL_WAKE);
                continue;
            }
            int64_t sh = (int64_t)(uintptr_t)evs[i].udata;
            if (!aion_net_fd_is_live(sh)) continue;
            int64_t mask = 0;
            if (evs[i].filter == EVFILT_READ) mask |= AION_POLL_READ;
            if (evs[i].filter == EVFILT_WRITE) mask |= AION_POLL_WRITE;
            if (evs[i].flags & (EV_EOF | EV_ERROR)) mask |= AION_POLL_ERR;
            if (mask != 0) aion_poller_emit_coalesced(out, sh, mask);
        }
    }
    free(evs);
    aion_mem_track_sub((int64_t)buf_bytes);
#elif defined(__linux__)
    size_t buf_bytes = (size_t)max_events * sizeof(struct epoll_event);
    aion_mem_track_add((int64_t)buf_bytes);
    struct epoll_event* evs = (struct epoll_event*)aion_xmalloc(buf_bytes);
    int tmo = timeout_ms < 0 ? -1 : (timeout_ms > (int64_t)INT32_MAX ? (int)INT32_MAX : (int)timeout_ms);
    int n = epoll_wait(pfd, evs, (int)max_events, tmo);
    if (n > 0 && !__atomic_load_n(&pslot->closing, __ATOMIC_ACQUIRE)) {
        for (int i = 0; i < n; i++) {
            if (evs[i].data.u64 == 0ULL) {
                if (wfd >= 0) {
                    uint64_t cnt = 0;
                    ssize_t r = read(wfd, &cnt, sizeof(cnt));
                    (void)r;
                }
                aion_poller_emit_coalesced(out, 0, AION_POLL_WAKE);
                continue;
            }
            int64_t sh = (int64_t)evs[i].data.u64;
            if (!aion_net_fd_is_live(sh)) continue;
            int64_t mask = 0;
            if (evs[i].events & EPOLLIN) mask |= AION_POLL_READ;
            if (evs[i].events & EPOLLOUT) mask |= AION_POLL_WRITE;
            if (evs[i].events & (EPOLLERR | EPOLLHUP)) mask |= AION_POLL_ERR;
            if (mask != 0) aion_poller_emit_coalesced(out, sh, mask);
        }
    }
    free(evs);
    aion_mem_track_sub((int64_t)buf_bytes);
#else
    (void)pfd; (void)wfd; (void)timeout_ms;
#endif
    // Chain-wake any sibling blocked Wait(-1) threads when closing (C2).
    if (__atomic_load_n(&pslot->closing, __ATOMIC_ACQUIRE)) {
        aion_poller_trigger_wake_raw(pfd, wfd);
    }
    aion_poller_put(pslot);
    return out;
}
#endif // !AION_SIM_MODE
`

// NetAddrClass flags addresses that are not publicly routable. It needs only
// <string.h>, <stdint.h> and <netinet/in.h>, so tests compile it on its own.
const NetAddrClass = `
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
