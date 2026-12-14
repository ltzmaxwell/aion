package main

// OS-level kernel confinement emitted into sandboxed binaries and invoked at the
// start of C main() before user aion_main() executes:
//   - POSIX setrlimit (RLIMIT_CORE=0, RLIMIT_CPU, RLIMIT_NOFILE, RLIMIT_FSIZE; Linux RLIMIT_AS)
//   - Linux PR_SET_NO_NEW_PRIVS + Landlock LSM filesystem confinement + seccomp-bpf syscall filter
// On macOS, this complements the host-applied Seatbelt (sandbox-exec) profile.
const aionCSandboxOSRuntime = `
#if defined(AION_SANDBOX_MODE) && !defined(AION_SIM_MODE)
#include <sys/resource.h>

#ifdef __linux__
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <linux/seccomp.h>
#include <linux/filter.h>
#include <linux/audit.h>
#include <stddef.h>

#ifndef PR_SET_NO_NEW_PRIVS
#define PR_SET_NO_NEW_PRIVS 38
#endif
#ifndef SECCOMP_RET_KILL_PROCESS
#define SECCOMP_RET_KILL_PROCESS 0x80000000U
#endif

// Minimal Landlock ABI v1 structs/constants (zero external header dependency).
#ifndef SYS_landlock_create_ruleset
#if defined(__x86_64__) || defined(__aarch64__)
#define SYS_landlock_create_ruleset 444
#define SYS_landlock_add_rule       445
#define SYS_landlock_restrict_self  446
#endif
#endif

typedef struct {
    uint64_t handled_access_fs;
} aion_ll_ruleset_attr;

typedef struct {
    uint64_t allowed_access;
    int32_t  parent_fd;
} __attribute__((packed)) aion_ll_path_beneath_attr;

#define AION_LL_FS_EXEC       (1ULL << 0)
#define AION_LL_FS_WRITE_FILE (1ULL << 1)
#define AION_LL_FS_READ_FILE  (1ULL << 2)
#define AION_LL_FS_READ_DIR   (1ULL << 3)
#define AION_LL_FS_REMOVE_DIR (1ULL << 4)
#define AION_LL_FS_REMOVE_FIL (1ULL << 5)
#define AION_LL_FS_MAKE_CHAR  (1ULL << 6)
#define AION_LL_FS_MAKE_DIR   (1ULL << 7)
#define AION_LL_FS_MAKE_REG   (1ULL << 8)
#define AION_LL_FS_MAKE_SOCK  (1ULL << 9)
#define AION_LL_FS_MAKE_FIFO  (1ULL << 10)
#define AION_LL_FS_MAKE_BLOCK (1ULL << 11)
#define AION_LL_FS_MAKE_SYM   (1ULL << 12)

static void aion_ll_allow_path(int ruleset_fd, const char* path, uint64_t access) {
#ifdef O_PATH
    int fd = open(path, O_PATH | O_CLOEXEC);
#else
    int fd = open(path, O_RDONLY | O_CLOEXEC);
#endif
    if (fd < 0) return;
    aion_ll_path_beneath_attr attr;
    attr.allowed_access = access;
    attr.parent_fd = fd;
    (void)syscall(SYS_landlock_add_rule, ruleset_fd, 1 /* LANDLOCK_RULE_PATH_BENEATH */, &attr, 0);
    close(fd);
}

static void aion_sandbox_linux_landlock(void) {
#ifdef SYS_landlock_create_ruleset
    uint64_t handled =
        AION_LL_FS_EXEC | AION_LL_FS_WRITE_FILE | AION_LL_FS_READ_FILE | AION_LL_FS_READ_DIR |
        AION_LL_FS_REMOVE_DIR | AION_LL_FS_REMOVE_FIL | AION_LL_FS_MAKE_CHAR | AION_LL_FS_MAKE_DIR |
        AION_LL_FS_MAKE_REG | AION_LL_FS_MAKE_SOCK | AION_LL_FS_MAKE_FIFO | AION_LL_FS_MAKE_BLOCK |
        AION_LL_FS_MAKE_SYM;
    aion_ll_ruleset_attr attr;
    attr.handled_access_fs = handled;
    int rfd = (int)syscall(SYS_landlock_create_ruleset, &attr, sizeof(attr), 0);
    if (rfd < 0) {
        // Older kernel or container without Landlock LSM; seccomp-bpf still enforces confinement.
        return;
    }
    uint64_t ro_access = AION_LL_FS_READ_FILE | AION_LL_FS_READ_DIR;
    uint64_t lib_access = AION_LL_FS_READ_FILE | AION_LL_FS_READ_DIR | AION_LL_FS_EXEC;
    aion_ll_allow_path(rfd, "/usr/lib", lib_access);
    aion_ll_allow_path(rfd, "/lib", lib_access);
    aion_ll_allow_path(rfd, "/lib64", lib_access);
    aion_ll_allow_path(rfd, "/usr/lib64", lib_access);
    aion_ll_allow_path(rfd, "/dev/null", AION_LL_FS_READ_FILE | AION_LL_FS_WRITE_FILE);
    aion_ll_allow_path(rfd, "/dev/zero", AION_LL_FS_READ_FILE);
    aion_ll_allow_path(rfd, "/dev/urandom", AION_LL_FS_READ_FILE);
    aion_ll_allow_path(rfd, "/dev/random", AION_LL_FS_READ_FILE);
#ifdef AION_SANDBOX_ALLOW_NET
    aion_ll_allow_path(rfd, "/etc/resolv.conf", AION_LL_FS_READ_FILE);
    aion_ll_allow_path(rfd, "/etc/hosts", AION_LL_FS_READ_FILE);
    aion_ll_allow_path(rfd, "/etc/nsswitch.conf", AION_LL_FS_READ_FILE);
    aion_ll_allow_path(rfd, "/etc/services", AION_LL_FS_READ_FILE);
#endif
#ifdef AION_SANDBOX_ALLOW_EXEC
    aion_ll_allow_path(rfd, "/bin", lib_access);
    aion_ll_allow_path(rfd, "/usr/bin", lib_access);
    aion_ll_allow_path(rfd, "/etc/ld.so.cache", AION_LL_FS_READ_FILE);
#endif
#ifdef AION_SANDBOX_DIR_ROOT
#if defined(AION_SANDBOX_DIR_RO) && AION_SANDBOX_DIR_RO == 0
    uint64_t dir_access =
        AION_LL_FS_READ_FILE | AION_LL_FS_READ_DIR | AION_LL_FS_WRITE_FILE |
        AION_LL_FS_REMOVE_DIR | AION_LL_FS_REMOVE_FIL | AION_LL_FS_MAKE_DIR | AION_LL_FS_MAKE_REG;
    aion_ll_allow_path(rfd, AION_SANDBOX_DIR_ROOT, dir_access);
#else
    aion_ll_allow_path(rfd, AION_SANDBOX_DIR_ROOT, ro_access);
#endif
#else
    (void)ro_access;
#endif
    (void)syscall(SYS_landlock_restrict_self, rfd, 0);
    close(rfd);
#endif
}

static void aion_sandbox_linux_seccomp(void) {
#if defined(__x86_64__) || defined(__aarch64__)
#if defined(__x86_64__)
    const uint32_t expected_arch = AUDIT_ARCH_X86_64;
#else
    const uint32_t expected_arch = AUDIT_ARCH_AARCH64;
#endif
    struct sock_filter f[512];
    int n = 0;
#define AION_BPF_EMIT(code, jt, jf, k) do { \
    if (n < 508) { f[n++] = (struct sock_filter)BPF_JUMP((code), (k), (jt), (jf)); } \
} while (0)
#define AION_BPF_STMT(code, k) do { \
    if (n < 508) { f[n++] = (struct sock_filter)BPF_STMT((code), (k)); } \
} while (0)
#define AION_DENY_SYS(nr) do { \
    AION_BPF_EMIT(BPF_JMP | BPF_JEQ | BPF_K, 0, 1, (uint32_t)(nr)); \
    AION_BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | (EPERM & SECCOMP_RET_DATA)); \
} while (0)

    // Verify architecture first.
    AION_BPF_STMT(BPF_LD | BPF_W | BPF_ABS, (uint32_t)offsetof(struct seccomp_data, arch));
    AION_BPF_EMIT(BPF_JMP | BPF_JEQ | BPF_K, 1, 0, expected_arch);
    AION_BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS);

    // Load syscall number.
    AION_BPF_STMT(BPF_LD | BPF_W | BPF_ABS, (uint32_t)offsetof(struct seccomp_data, nr));

    // Always deny privilege/kernel/namespace/ptrace syscalls.
#ifdef __NR_ptrace
    AION_DENY_SYS(__NR_ptrace);
#endif
#ifdef __NR_mount
    AION_DENY_SYS(__NR_mount);
#endif
#ifdef __NR_umount2
    AION_DENY_SYS(__NR_umount2);
#endif
#ifdef __NR_pivot_root
    AION_DENY_SYS(__NR_pivot_root);
#endif
#ifdef __NR_chroot
    AION_DENY_SYS(__NR_chroot);
#endif
#ifdef __NR_setuid
    AION_DENY_SYS(__NR_setuid);
#endif
#ifdef __NR_setgid
    AION_DENY_SYS(__NR_setgid);
#endif
#ifdef __NR_setreuid
    AION_DENY_SYS(__NR_setreuid);
#endif
#ifdef __NR_setregid
    AION_DENY_SYS(__NR_setregid);
#endif
#ifdef __NR_setresuid
    AION_DENY_SYS(__NR_setresuid);
#endif
#ifdef __NR_setresgid
    AION_DENY_SYS(__NR_setresgid);
#endif
#ifdef __NR_bpf
    AION_DENY_SYS(__NR_bpf);
#endif
#ifdef __NR_kexec_load
    AION_DENY_SYS(__NR_kexec_load);
#endif
#ifdef __NR_init_module
    AION_DENY_SYS(__NR_init_module);
#endif
#ifdef __NR_finit_module
    AION_DENY_SYS(__NR_finit_module);
#endif
#ifdef __NR_delete_module
    AION_DENY_SYS(__NR_delete_module);
#endif
#ifdef __NR_reboot
    AION_DENY_SYS(__NR_reboot);
#endif
#ifdef __NR_swapon
    AION_DENY_SYS(__NR_swapon);
#endif
#ifdef __NR_swapoff
    AION_DENY_SYS(__NR_swapoff);
#endif
#ifdef __NR_perf_event_open
    AION_DENY_SYS(__NR_perf_event_open);
#endif
#ifdef __NR_userfaultfd
    AION_DENY_SYS(__NR_userfaultfd);
#endif
#ifdef __NR_io_uring_setup
    AION_DENY_SYS(__NR_io_uring_setup);
#endif
#ifdef __NR_keyctl
    AION_DENY_SYS(__NR_keyctl);
#endif
#ifdef __NR_add_key
    AION_DENY_SYS(__NR_add_key);
#endif
#ifdef __NR_request_key
    AION_DENY_SYS(__NR_request_key);
#endif
#ifdef __NR_unshare
    AION_DENY_SYS(__NR_unshare);
#endif
#ifdef __NR_setns
    AION_DENY_SYS(__NR_setns);
#endif
#ifdef __NR_sethostname
    AION_DENY_SYS(__NR_sethostname);
#endif
#ifdef __NR_setdomainname
    AION_DENY_SYS(__NR_setdomainname);
#endif
#ifdef __NR_acct
    AION_DENY_SYS(__NR_acct);
#endif
#ifdef __NR_process_vm_readv
    AION_DENY_SYS(__NR_process_vm_readv);
#endif
#ifdef __NR_process_vm_writev
    AION_DENY_SYS(__NR_process_vm_writev);
#endif

#ifndef AION_SANDBOX_ALLOW_NET
#ifdef __NR_socket
    AION_DENY_SYS(__NR_socket);
#endif
#ifdef __NR_socketpair
    AION_DENY_SYS(__NR_socketpair);
#endif
#ifdef __NR_connect
    AION_DENY_SYS(__NR_connect);
#endif
#ifdef __NR_bind
    AION_DENY_SYS(__NR_bind);
#endif
#ifdef __NR_listen
    AION_DENY_SYS(__NR_listen);
#endif
#ifdef __NR_accept
    AION_DENY_SYS(__NR_accept);
#endif
#ifdef __NR_accept4
    AION_DENY_SYS(__NR_accept4);
#endif
#ifdef __NR_sendto
    AION_DENY_SYS(__NR_sendto);
#endif
#ifdef __NR_recvfrom
    AION_DENY_SYS(__NR_recvfrom);
#endif
#ifdef __NR_sendmsg
    AION_DENY_SYS(__NR_sendmsg);
#endif
#ifdef __NR_recvmsg
    AION_DENY_SYS(__NR_recvmsg);
#endif
#endif // !AION_SANDBOX_ALLOW_NET

#ifndef AION_SANDBOX_ALLOW_EXEC
#ifdef __NR_execve
    AION_DENY_SYS(__NR_execve);
#endif
#ifdef __NR_execveat
    AION_DENY_SYS(__NR_execveat);
#endif
#ifdef __NR_fork
    AION_DENY_SYS(__NR_fork);
#endif
#ifdef __NR_vfork
    AION_DENY_SYS(__NR_vfork);
#endif
#ifndef AION_SANDBOX_ALLOW_SPAWN
#ifdef __NR_clone
    AION_DENY_SYS(__NR_clone);
#endif
#ifdef __NR_clone3
    AION_DENY_SYS(__NR_clone3);
#endif
#endif // !AION_SANDBOX_ALLOW_SPAWN
#endif // !AION_SANDBOX_ALLOW_EXEC

#ifndef AION_SANDBOX_DIR_ROOT
#if !defined(AION_SANDBOX_ALLOW_NET) && !defined(AION_SANDBOX_ALLOW_EXEC)
#ifdef __NR_open
    AION_DENY_SYS(__NR_open);
#endif
#ifdef __NR_openat
    AION_DENY_SYS(__NR_openat);
#endif
#ifdef __NR_openat2
    AION_DENY_SYS(__NR_openat2);
#endif
#endif
#ifdef __NR_creat
    AION_DENY_SYS(__NR_creat);
#endif
#ifdef __NR_mkdir
    AION_DENY_SYS(__NR_mkdir);
#endif
#ifdef __NR_mkdirat
    AION_DENY_SYS(__NR_mkdirat);
#endif
#ifdef __NR_unlink
    AION_DENY_SYS(__NR_unlink);
#endif
#ifdef __NR_unlinkat
    AION_DENY_SYS(__NR_unlinkat);
#endif
#ifdef __NR_rename
    AION_DENY_SYS(__NR_rename);
#endif
#ifdef __NR_renameat
    AION_DENY_SYS(__NR_renameat);
#endif
#ifdef __NR_renameat2
    AION_DENY_SYS(__NR_renameat2);
#endif
#ifdef __NR_symlink
    AION_DENY_SYS(__NR_symlink);
#endif
#ifdef __NR_symlinkat
    AION_DENY_SYS(__NR_symlinkat);
#endif
#ifdef __NR_link
    AION_DENY_SYS(__NR_link);
#endif
#ifdef __NR_linkat
    AION_DENY_SYS(__NR_linkat);
#endif
#ifdef __NR_chmod
    AION_DENY_SYS(__NR_chmod);
#endif
#ifdef __NR_fchmodat
    AION_DENY_SYS(__NR_fchmodat);
#endif
#ifdef __NR_chown
    AION_DENY_SYS(__NR_chown);
#endif
#ifdef __NR_fchownat
    AION_DENY_SYS(__NR_fchownat);
#endif
#elif defined(AION_SANDBOX_DIR_RO) && AION_SANDBOX_DIR_RO == 1
#ifdef __NR_mkdir
    AION_DENY_SYS(__NR_mkdir);
#endif
#ifdef __NR_mkdirat
    AION_DENY_SYS(__NR_mkdirat);
#endif
#ifdef __NR_unlink
    AION_DENY_SYS(__NR_unlink);
#endif
#ifdef __NR_unlinkat
    AION_DENY_SYS(__NR_unlinkat);
#endif
#ifdef __NR_rename
    AION_DENY_SYS(__NR_rename);
#endif
#ifdef __NR_renameat
    AION_DENY_SYS(__NR_renameat);
#endif
#ifdef __NR_renameat2
    AION_DENY_SYS(__NR_renameat2);
#endif
#ifdef __NR_symlink
    AION_DENY_SYS(__NR_symlink);
#endif
#ifdef __NR_symlinkat
    AION_DENY_SYS(__NR_symlinkat);
#endif
#ifdef __NR_link
    AION_DENY_SYS(__NR_link);
#endif
#ifdef __NR_linkat
    AION_DENY_SYS(__NR_linkat);
#endif
#ifdef __NR_truncate
    AION_DENY_SYS(__NR_truncate);
#endif
#ifdef __NR_ftruncate
    AION_DENY_SYS(__NR_ftruncate);
#endif
#ifdef __NR_chmod
    AION_DENY_SYS(__NR_chmod);
#endif
#ifdef __NR_fchmodat
    AION_DENY_SYS(__NR_fchmodat);
#endif
#endif

    AION_BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW);
#undef AION_DENY_SYS
#undef AION_BPF_STMT
#undef AION_BPF_EMIT

    struct sock_fprog prog;
    prog.len = (unsigned short)n;
    prog.filter = f;
    if (prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &prog) != 0) {
        aion_fail("sandbox OS confinement error: seccomp-bpf filter install failed");
    }
#endif
}
#endif // __linux__

static void aion_set_rlimit_capped(int resource, rlim_t want) {
    struct rlimit cur;
    if (getrlimit(resource, &cur) != 0) return;
    rlim_t val = want;
    if (cur.rlim_max != RLIM_INFINITY && val > cur.rlim_max) {
        val = cur.rlim_max;
    }
    struct rlimit next;
    next.rlim_cur = val;
    next.rlim_max = val;
    (void)setrlimit(resource, &next);
}

static void aion_sandbox_os_init(void) {
    // 1. Kernel resource limits (both macOS & Linux).
    aion_set_rlimit_capped(RLIMIT_CORE, 0);
#ifdef AION_SANDBOX_TIMEOUT_MS
    rlim_t cpu_secs = (rlim_t)((AION_SANDBOX_TIMEOUT_MS + 999LL) / 1000LL) + 2U;
    if (cpu_secs < 2U) cpu_secs = 2U;
    aion_set_rlimit_capped(RLIMIT_CPU, cpu_secs);
#endif
    aion_set_rlimit_capped(RLIMIT_NOFILE, 128);
#if !defined(AION_SANDBOX_DIR_ROOT) || (defined(AION_SANDBOX_DIR_RO) && AION_SANDBOX_DIR_RO == 1)
    aion_set_rlimit_capped(RLIMIT_FSIZE, 0);
#else
    rlim_t max_fsize = 64ULL * 1024ULL * 1024ULL;
#ifdef AION_MAX_MEM_BYTES
    if ((uint64_t)AION_MAX_MEM_BYTES * 2ULL > (uint64_t)max_fsize) {
        max_fsize = (rlim_t)((uint64_t)AION_MAX_MEM_BYTES * 2ULL);
    }
#endif
    aion_set_rlimit_capped(RLIMIT_FSIZE, max_fsize);
#endif

#ifdef __linux__
#ifdef AION_MAX_MEM_BYTES
    aion_set_rlimit_capped(RLIMIT_AS, (rlim_t)((uint64_t)AION_MAX_MEM_BYTES + 256ULL * 1024ULL * 1024ULL));
#endif
    if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) != 0) {
        aion_fail("sandbox OS confinement error: PR_SET_NO_NEW_PRIVS failed");
    }
    aion_sandbox_linux_landlock();
    aion_sandbox_linux_seccomp();
#endif
}
#endif // AION_SANDBOX_MODE && !AION_SIM_MODE
`
