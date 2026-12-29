package cruntime

const SandboxOS = `
#if defined(AION_SANDBOX_MODE) && !defined(AION_SIM_MODE)
#include <sys/resource.h>

#ifdef __linux__
#include <sys/prctl.h>
#include <malloc.h>
#include <sys/syscall.h>
#include <linux/seccomp.h>
#include <linux/filter.h>
#include <linux/audit.h>
#include <stddef.h>
#include <errno.h>
#include <string.h>
#include <fcntl.h>
#include <signal.h>
#include <unistd.h>
#include <dirent.h>
#include <stdio.h>
#include <sys/stat.h>

#ifndef PR_SET_NO_NEW_PRIVS
#define PR_SET_NO_NEW_PRIVS 38
#endif
#ifndef SECCOMP_RET_KILL_PROCESS
#define SECCOMP_RET_KILL_PROCESS 0x80000000U
#endif

// Minimal Landlock structs/constants (zero external header dependency).
#ifndef SYS_landlock_create_ruleset
#if defined(__x86_64__) || defined(__aarch64__)
#define SYS_landlock_create_ruleset 444
#define SYS_landlock_add_rule       445
#define SYS_landlock_restrict_self  446
#endif
#endif

typedef struct {
    uint64_t handled_access_fs;
    uint64_t handled_access_net; /* ABI 4 */
    uint64_t scoped;             /* ABI 6 */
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
#define AION_LL_FS_REFER      (1ULL << 13) /* ABI 2 */
#define AION_LL_FS_TRUNCATE   (1ULL << 14) /* ABI 3 */
#define AION_LL_FS_IOCTL_DEV  (1ULL << 15) /* ABI 5 */

static uint64_t aion_ll_handled = 0;

// A path that does not exist is skipped; any other failure ends the program.
static void aion_ll_allow_path(int ruleset_fd, const char* path, uint64_t access, int nofollow) {
#ifdef O_PATH
    int flags = O_PATH | O_CLOEXEC;
#else
    int flags = O_RDONLY | O_CLOEXEC;
#endif
    if (nofollow) flags |= O_NOFOLLOW;
    int fd = open(path, flags);
    if (fd < 0) {
        if (errno == ENOENT && !nofollow) return;
        aion_fail("sandbox OS confinement error: cannot open a Landlock path");
    }
    struct stat st;
    if (fstat(fd, &st) != 0 || (nofollow && S_ISLNK(st.st_mode))) {
        aion_fail("sandbox OS confinement error: the sandbox directory is a symbolic link");
    }
    if (!S_ISDIR(st.st_mode)) {
        // Rights about directories may only be given on directories.
        access &= AION_LL_FS_EXEC | AION_LL_FS_WRITE_FILE | AION_LL_FS_READ_FILE | AION_LL_FS_TRUNCATE | AION_LL_FS_IOCTL_DEV;
    }
    aion_ll_path_beneath_attr attr;
    attr.allowed_access = access & aion_ll_handled;
    attr.parent_fd = fd;
    if (syscall(SYS_landlock_add_rule, ruleset_fd, 1 /* LANDLOCK_RULE_PATH_BENEATH */, &attr, 0) != 0) {
        aion_fail("sandbox OS confinement error: landlock_add_rule failed");
    }
    close(fd);
}

// Landlock limits which files the program may open. Without it the sandbox would not
// confine files, so the program stops unless AION_SANDBOX_UNSAFE_NO_LANDLOCK was given.
static void aion_sandbox_linux_landlock(void) {
#ifdef SYS_landlock_create_ruleset
    long abi = syscall(SYS_landlock_create_ruleset, NULL, 0, 1U /* LANDLOCK_CREATE_RULESET_VERSION */);
    if (abi < 1) {
#ifdef AION_SANDBOX_UNSAFE_NO_LANDLOCK
        return;
#else
        aion_fail("sandbox OS confinement error: this Linux kernel has no Landlock, so files cannot be confined");
#endif
    }
    aion_ll_handled = (AION_LL_FS_MAKE_SYM << 1) - 1;
    if (abi >= 2) aion_ll_handled |= AION_LL_FS_REFER;
    if (abi >= 3) aion_ll_handled |= AION_LL_FS_TRUNCATE;
    if (abi >= 5) aion_ll_handled |= AION_LL_FS_IOCTL_DEV;
    aion_ll_ruleset_attr attr;
    memset(&attr, 0, sizeof(attr));
    attr.handled_access_fs = aion_ll_handled;
    size_t attr_size = sizeof(attr.handled_access_fs);
    if (abi >= 6) {
        // No signals to, and no abstract unix sockets of, processes outside the sandbox.
        attr.scoped = 1 /* ABSTRACT_UNIX_SOCKET */ | 2 /* SIGNAL */;
        attr_size = sizeof(attr);
    }
    int rfd = (int)syscall(SYS_landlock_create_ruleset, &attr, attr_size, 0);
    if (rfd < 0) {
        aion_fail("sandbox OS confinement error: landlock_create_ruleset failed");
    }
    uint64_t ro_access = AION_LL_FS_READ_FILE | AION_LL_FS_READ_DIR;
    uint64_t lib_access = AION_LL_FS_READ_FILE | AION_LL_FS_READ_DIR | AION_LL_FS_EXEC;
    aion_ll_allow_path(rfd, "/usr/lib", lib_access, 0);
    aion_ll_allow_path(rfd, "/lib", lib_access, 0);
    aion_ll_allow_path(rfd, "/lib64", lib_access, 0);
    aion_ll_allow_path(rfd, "/usr/lib64", lib_access, 0);
    aion_ll_allow_path(rfd, "/dev/null", AION_LL_FS_READ_FILE | AION_LL_FS_WRITE_FILE | AION_LL_FS_TRUNCATE, 0);
    aion_ll_allow_path(rfd, "/dev/zero", AION_LL_FS_READ_FILE, 0);
    aion_ll_allow_path(rfd, "/dev/urandom", AION_LL_FS_READ_FILE, 0);
    aion_ll_allow_path(rfd, "/dev/random", AION_LL_FS_READ_FILE, 0);
#ifdef AION_SANDBOX_ALLOW_NET
    aion_ll_allow_path(rfd, "/etc/resolv.conf", AION_LL_FS_READ_FILE, 0);
    aion_ll_allow_path(rfd, "/etc/hosts", AION_LL_FS_READ_FILE, 0);
    aion_ll_allow_path(rfd, "/etc/nsswitch.conf", AION_LL_FS_READ_FILE, 0);
    aion_ll_allow_path(rfd, "/etc/services", AION_LL_FS_READ_FILE, 0);
    aion_ll_allow_path(rfd, "/etc/gai.conf", AION_LL_FS_READ_FILE, 0);
    aion_ll_allow_path(rfd, "/etc/ssl/certs", ro_access, 0);
    aion_ll_allow_path(rfd, "/etc/ssl/cert.pem", AION_LL_FS_READ_FILE, 0);
    aion_ll_allow_path(rfd, "/etc/pki/tls/certs", ro_access, 0);
    aion_ll_allow_path(rfd, "/etc/pki/ca-trust", ro_access, 0);
    aion_ll_allow_path(rfd, "/etc/ca-certificates", ro_access, 0);
#endif
#ifdef AION_SANDBOX_ALLOW_EXEC
    aion_ll_allow_path(rfd, "/bin", lib_access, 0);
    aion_ll_allow_path(rfd, "/usr/bin", lib_access, 0);
    aion_ll_allow_path(rfd, "/etc/ld.so.cache", AION_LL_FS_READ_FILE, 0);
#endif
#ifdef AION_SANDBOX_DIR_ROOT
#if defined(AION_SANDBOX_DIR_RO) && AION_SANDBOX_DIR_RO == 0
    uint64_t dir_access =
        AION_LL_FS_READ_FILE | AION_LL_FS_READ_DIR | AION_LL_FS_WRITE_FILE | AION_LL_FS_TRUNCATE |
        AION_LL_FS_REMOVE_DIR | AION_LL_FS_REMOVE_FIL | AION_LL_FS_MAKE_DIR | AION_LL_FS_MAKE_REG |
        AION_LL_FS_REFER;
    aion_ll_allow_path(rfd, AION_SANDBOX_DIR_ROOT, dir_access, 1);
#else
    aion_ll_allow_path(rfd, AION_SANDBOX_DIR_ROOT, ro_access, 1);
#endif
#else
    (void)ro_access;
#endif
    if (syscall(SYS_landlock_restrict_self, rfd, 0) != 0) {
        aion_fail("sandbox OS confinement error: landlock_restrict_self failed");
    }
    close(rfd);
#elif !defined(AION_SANDBOX_UNSAFE_NO_LANDLOCK)
    aion_fail("sandbox OS confinement error: no Landlock for this CPU, so files cannot be confined");
#endif
}

// The seccomp filter. Without the exec permission it lists the system calls a program may
// make and refuses every other one. With exec, the programs it starts need calls nobody can
// list, so it refuses the dangerous ones instead. Both kill a call from another ABI (x32, i386).
static struct sock_filter aion_bpf[640];
static int aion_bpf_n = 0;

static void aion_bpf_put(struct sock_filter x) {
    if (aion_bpf_n >= (int)(sizeof(aion_bpf) / sizeof(aion_bpf[0]))) {
        aion_fail("sandbox OS confinement error: seccomp filter too long");
    }
    aion_bpf[aion_bpf_n++] = x;
}

#define AION_J(code, k, jt, jf) aion_bpf_put((struct sock_filter)BPF_JUMP((code), (uint32_t)(k), (jt), (jf)))
#define AION_S(code, k) aion_bpf_put((struct sock_filter)BPF_STMT((code), (uint32_t)(k)))
#define AION_RET_ALLOW SECCOMP_RET_ALLOW
#define AION_RET_EPERM (SECCOMP_RET_ERRNO | (EPERM & SECCOMP_RET_DATA))
#define AION_RET_NOSYS (SECCOMP_RET_ERRNO | (ENOSYS & SECCOMP_RET_DATA))
#define AION_ARG_LO(i) (offsetof(struct seccomp_data, args) + 8 * (i)) /* little-endian low word */

// nr gets ret. The accumulator holds nr before and after.
static void aion_sc(uint32_t nr, uint32_t ret) {
    AION_J(BPF_JMP | BPF_JEQ | BPF_K, nr, 0, 1);
    AION_S(BPF_RET | BPF_K, ret);
}

// nr is allowed when argument i has none of the bits in forbidden, and all of required.
static void aion_sc_bits(uint32_t nr, int i, uint32_t forbidden, uint32_t required) {
    AION_J(BPF_JMP | BPF_JEQ | BPF_K, nr, 0, required ? 5 : 4);
    AION_S(BPF_LD | BPF_W | BPF_ABS, AION_ARG_LO(i));
    if (required) {
        AION_J(BPF_JMP | BPF_JSET | BPF_K, forbidden, 1, 0);
        AION_J(BPF_JMP | BPF_JSET | BPF_K, required, 1, 0);
    } else {
        AION_J(BPF_JMP | BPF_JSET | BPF_K, forbidden, 0, 1);
    }
    AION_S(BPF_RET | BPF_K, AION_RET_EPERM);
    AION_S(BPF_RET | BPF_K, AION_RET_ALLOW);
}

// nr is allowed when argument i is one of the m values.
static void aion_sc_one_of(uint32_t nr, int i, const uint32_t* vals, int m) {
    AION_J(BPF_JMP | BPF_JEQ | BPF_K, nr, 0, (uint8_t)(m + 3));
    AION_S(BPF_LD | BPF_W | BPF_ABS, AION_ARG_LO(i));
    for (int k = 0; k < m; k++) {
        AION_J(BPF_JMP | BPF_JEQ | BPF_K, vals[k], (uint8_t)(m - k), 0);
    }
    AION_S(BPF_RET | BPF_K, AION_RET_EPERM);
    AION_S(BPF_RET | BPF_K, AION_RET_ALLOW);
}

#define AION_SC(name, ret) aion_sc(__NR_##name, ret)

#define AION_CLONE_NEW_ANY 0x7e020000U /* CLONE_NEWNS|NEWCGROUP|NEWUTS|NEWIPC|NEWUSER|NEWPID|NEWNET */
#define AION_CLONE_THREAD_ 0x00010000U
#define AION_O_WRITE_ANY 0x00000643U /* O_WRONLY|O_RDWR|O_CREAT|O_TRUNC|O_APPEND */

// Calls every confined program may make.
static void aion_seccomp_common(uint32_t pid, uint32_t pgid) {
    uint32_t self_only[2] = {pid, 0};
#ifdef AION_SANDBOX_ALLOW_EXEC
    // Its own children have unknown pids: allow kill(0), kill(-own group) and kill(pid > 1).
    // Landlock (ABI 6) keeps those signals inside the sandbox.
    AION_J(BPF_JMP | BPF_JEQ | BPF_K, __NR_kill, 0, 7);
    AION_S(BPF_LD | BPF_W | BPF_ABS, AION_ARG_LO(0));
    AION_J(BPF_JMP | BPF_JEQ | BPF_K, 0, 3, 0);
    AION_J(BPF_JMP | BPF_JEQ | BPF_K, (uint32_t)(-(int32_t)pgid), 2, 0);
    AION_J(BPF_JMP | BPF_JGE | BPF_K, 0x80000000U, 2, 0);
    AION_J(BPF_JMP | BPF_JGT | BPF_K, 1, 0, 1);
    AION_S(BPF_RET | BPF_K, AION_RET_ALLOW);
    AION_S(BPF_RET | BPF_K, AION_RET_EPERM);
#else
    aion_sc_one_of(__NR_kill, 0, self_only, 2);
#endif
    aion_sc_one_of(__NR_tgkill, 0, self_only, 1);
    aion_sc_one_of(__NR_tkill, 0, self_only, 1);
#ifdef __NR_prlimit64
    aion_sc_one_of(__NR_prlimit64, 0, self_only, 2);
#endif
    // A new thread may not get new namespaces; a process may be forked only to run a program.
#if defined(AION_SANDBOX_ALLOW_EXEC)
    aion_sc_bits(__NR_clone, 0, AION_CLONE_NEW_ANY, 0);
#elif defined(AION_SANDBOX_ALLOW_SPAWN)
    aion_sc_bits(__NR_clone, 0, AION_CLONE_NEW_ANY, AION_CLONE_THREAD_);
#endif
    AION_SC(clone3, AION_RET_NOSYS); // its flags are in memory the filter cannot read; libc falls back to clone
}

static void aion_seccomp_allowlist(void) {
    static const uint32_t always[] = {
        __NR_read, __NR_write, __NR_readv, __NR_writev, __NR_pread64, __NR_pwrite64, __NR_lseek,
        __NR_close, __NR_fstat, __NR_newfstatat, __NR_statx, __NR_fcntl, __NR_dup, __NR_dup3,
        __NR_mmap, __NR_munmap, __NR_mprotect, __NR_mremap, __NR_madvise, __NR_brk,
        __NR_rt_sigaction, __NR_rt_sigprocmask, __NR_rt_sigreturn, __NR_sigaltstack,
        __NR_exit, __NR_exit_group, __NR_futex, __NR_set_robust_list, __NR_get_robust_list,
        __NR_set_tid_address, __NR_getpid, __NR_gettid, __NR_getppid, __NR_getuid, __NR_geteuid,
        __NR_getgid, __NR_getegid, __NR_getrandom, __NR_clock_gettime, __NR_clock_getres,
        __NR_clock_nanosleep, __NR_nanosleep, __NR_gettimeofday, __NR_sched_yield,
        __NR_sched_getaffinity, __NR_prlimit64, __NR_getrusage, __NR_uname, __NR_ppoll,
        __NR_pselect6, __NR_pipe2, __NR_eventfd2, __NR_getcwd, __NR_readlinkat, __NR_faccessat,
        __NR_membarrier, __NR_prctl,
#ifdef __NR_rseq
        __NR_rseq,
#endif
#ifdef __NR_faccessat2
        __NR_faccessat2,
#endif
#ifdef __NR_futex_waitv
        __NR_futex_waitv,
#endif
#ifdef __x86_64__
        __NR_arch_prctl, __NR_stat, __NR_lstat, __NR_access, __NR_readlink, __NR_poll,
        __NR_select, __NR_pipe, __NR_dup2, __NR_getrlimit, __NR_time,
#endif
#ifdef AION_SANDBOX_ALLOW_NET
        __NR_connect, __NR_bind, __NR_listen, __NR_accept, __NR_accept4, __NR_sendto,
        __NR_recvfrom, __NR_sendmsg, __NR_recvmsg, __NR_sendmmsg, __NR_recvmmsg, __NR_shutdown,
        __NR_getsockname, __NR_getpeername, __NR_setsockopt, __NR_getsockopt,
        __NR_epoll_create1, __NR_epoll_ctl, __NR_epoll_pwait,
#ifdef __x86_64__
        __NR_epoll_wait,
#endif
#endif
#ifdef AION_SANDBOX_DIR_ROOT
        __NR_getdents64, __NR_fstatfs, __NR_fsync, __NR_fdatasync,
#if defined(AION_SANDBOX_DIR_RO) && AION_SANDBOX_DIR_RO == 0
        __NR_mkdirat, __NR_unlinkat, __NR_ftruncate, __NR_fallocate,
#ifdef __NR_renameat
        __NR_renameat,
#endif
#ifdef __NR_renameat2
        __NR_renameat2,
#endif
#ifdef __x86_64__
        __NR_mkdir, __NR_rmdir, __NR_unlink, __NR_rename,
#endif
#endif
#endif
    };
    for (size_t k = 0; k < sizeof(always) / sizeof(always[0]); k++) {
        aion_sc(always[k], AION_RET_ALLOW);
    }
    // Only harmless ioctls: no TIOCSTI, which types into the terminal.
    static const uint32_t ioctls[] = {0x5401 /* TCGETS */, 0x5413 /* TIOCGWINSZ */,
        0x541B /* FIONREAD */, 0x5421 /* FIONBIO */, 0x5451 /* FIOCLEX */};
    aion_sc_one_of(__NR_ioctl, 1, ioctls, 5);
#ifdef AION_SANDBOX_ALLOW_NET
    static const uint32_t families[] = {1 /* AF_UNIX */, 2 /* AF_INET */, 10 /* AF_INET6 */,
        16 /* AF_NETLINK, for getaddrinfo */};
    aion_sc_one_of(__NR_socket, 0, families, 4);
    static const uint32_t unix_only[] = {1 /* AF_UNIX */};
    aion_sc_one_of(__NR_socketpair, 0, unix_only, 1);
#endif
    // Files: Landlock decides which; the filter decides whether they may be written.
#if defined(AION_SANDBOX_DIR_ROOT) && defined(AION_SANDBOX_DIR_RO) && AION_SANDBOX_DIR_RO == 0
    AION_SC(openat, AION_RET_ALLOW);
#ifdef __x86_64__
    AION_SC(open, AION_RET_ALLOW);
#endif
#elif defined(AION_SANDBOX_DIR_ROOT) || defined(AION_SANDBOX_ALLOW_NET)
    aion_sc_bits(__NR_openat, 2, AION_O_WRITE_ANY, 0);
#ifdef __x86_64__
    aion_sc_bits(__NR_open, 1, AION_O_WRITE_ANY, 0);
#endif
#endif
}

// With exec, the dangerous calls are refused and everything else is allowed.
static void aion_seccomp_denylist(void) {
    static const uint32_t deny[] = {
        __NR_ptrace, __NR_mount, __NR_umount2, __NR_pivot_root, __NR_chroot, __NR_setuid,
        __NR_setgid, __NR_setreuid, __NR_setregid, __NR_setresuid, __NR_setresgid, __NR_setfsuid,
        __NR_setfsgid, __NR_setgroups, __NR_bpf, __NR_kexec_load, __NR_kexec_file_load,
        __NR_init_module, __NR_finit_module, __NR_delete_module, __NR_reboot, __NR_swapon,
        __NR_swapoff, __NR_perf_event_open, __NR_userfaultfd, __NR_io_uring_setup,
        __NR_io_uring_enter, __NR_io_uring_register, __NR_keyctl, __NR_add_key, __NR_request_key,
        __NR_unshare, __NR_setns, __NR_sethostname, __NR_setdomainname, __NR_acct,
        __NR_process_vm_readv, __NR_process_vm_writev, __NR_personality, __NR_quotactl,
        __NR_setsid, __NR_setpgid, // leaving the process group escapes the kill at timeout
        __NR_memfd_create, __NR_open_by_handle_at, __NR_name_to_handle_at, __NR_mknodat,
        __NR_shmget, __NR_shmat, __NR_shmctl, __NR_shmdt, __NR_semget, __NR_semop, __NR_semctl,
        __NR_semtimedop, __NR_msgget, __NR_msgsnd, __NR_msgrcv, __NR_msgctl, __NR_mq_open,
        __NR_mq_unlink, __NR_mq_timedsend, __NR_mq_timedreceive, __NR_mq_notify, __NR_mq_getsetattr,
        __NR_vhangup, __NR_settimeofday, __NR_clock_settime, __NR_clock_adjtime, __NR_adjtimex,
        __NR_fanotify_init, __NR_syslog,
#ifdef __NR_lookup_dcookie
        __NR_lookup_dcookie,
#endif
#ifdef __NR_fsopen
        __NR_fsopen, __NR_fsconfig, __NR_fsmount, __NR_fspick, __NR_move_mount, __NR_open_tree,
#endif
#ifdef __NR_mount_setattr
        __NR_mount_setattr,
#endif
#ifdef __NR_pidfd_open
        __NR_pidfd_open, __NR_pidfd_send_signal,
#endif
#ifdef __NR_pidfd_getfd
        __NR_pidfd_getfd,
#endif
#ifdef __NR_openat2
        __NR_openat2,
#endif
#ifdef __x86_64__
        __NR_mknod, __NR_iopl, __NR_ioperm, __NR_uselib, __NR_modify_ldt,
        __NR_chmod, __NR_chown, __NR_lchown, __NR_utimes, __NR_utime, __NR_futimesat,
#endif
        // Landlock does not mediate metadata/xattr/timestamp syscalls, so deny them
        // even when dir-rw is granted under exec.
        __NR_fchmod, __NR_fchmodat, __NR_fchownat, __NR_fchown,
#ifdef __NR_fchmodat2
        __NR_fchmodat2,
#else
        452, /* __NR_fchmodat2 on both x86_64 and aarch64 (Linux 6.6+) */
#endif
#ifdef __NR_setxattrat
        __NR_setxattrat,
#endif
#ifdef __NR_removexattrat
        __NR_removexattrat,
#endif
        __NR_setxattr, __NR_lsetxattr, __NR_fsetxattr, __NR_removexattr, __NR_lremovexattr,
        __NR_fremovexattr, __NR_utimensat,
#ifndef AION_SANDBOX_ALLOW_NET
        __NR_socket, __NR_socketpair, __NR_connect, __NR_bind, __NR_listen, __NR_accept,
        __NR_accept4, __NR_sendto, __NR_recvfrom, __NR_sendmsg, __NR_recvmsg, __NR_sendmmsg,
        __NR_recvmmsg,
#endif
#if !defined(AION_SANDBOX_DIR_ROOT) || (defined(AION_SANDBOX_DIR_RO) && AION_SANDBOX_DIR_RO == 1)
#ifdef __NR_renameat
        __NR_renameat,
#endif
        __NR_mkdirat, __NR_unlinkat, __NR_symlinkat, __NR_linkat, __NR_truncate,
        __NR_ftruncate, __NR_fallocate, __NR_copy_file_range,
#ifdef __NR_renameat2
        __NR_renameat2,
#endif
#ifdef __x86_64__
        __NR_creat, __NR_mkdir, __NR_rmdir, __NR_unlink, __NR_rename, __NR_symlink, __NR_link,
#endif
#endif
    };
    for (size_t k = 0; k < sizeof(deny) / sizeof(deny[0]); k++) {
        aion_sc(deny[k], AION_RET_EPERM);
    }
    static const uint32_t tty_inject[] = {0x5412 /* TIOCSTI */, 0x541C /* TIOCLINUX */};
    for (int k = 0; k < 2; k++) {
        // ioctl(fd, cmd): refuse when cmd matches; reload nr afterwards.
        AION_J(BPF_JMP | BPF_JEQ | BPF_K, __NR_ioctl, 0, 4);
        AION_S(BPF_LD | BPF_W | BPF_ABS, AION_ARG_LO(1));
        AION_J(BPF_JMP | BPF_JEQ | BPF_K, tty_inject[k], 0, 1);
        AION_S(BPF_RET | BPF_K, AION_RET_EPERM);
        AION_S(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr));
    }
}

static void aion_sandbox_linux_seccomp(void) {
#if defined(__x86_64__) || defined(__aarch64__)
#if defined(__x86_64__)
    const uint32_t expected_arch = AUDIT_ARCH_X86_64;
#else
    const uint32_t expected_arch = AUDIT_ARCH_AARCH64;
#endif
    aion_bpf_n = 0;
    AION_S(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, arch));
    AION_J(BPF_JMP | BPF_JEQ | BPF_K, expected_arch, 1, 0);
    AION_S(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS);
    AION_S(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr));
#if defined(__x86_64__)
    AION_J(BPF_JMP | BPF_JGE | BPF_K, 0x40000000U /* __X32_SYSCALL_BIT */, 0, 1);
    AION_S(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS);
#endif
    aion_seccomp_common((uint32_t)getpid(), (uint32_t)getpgrp());
#ifdef AION_SANDBOX_ALLOW_EXEC
    aion_seccomp_denylist();
    AION_S(BPF_RET | BPF_K, AION_RET_ALLOW);
#else
    aion_seccomp_allowlist();
    AION_S(BPF_RET | BPF_K, AION_RET_NOSYS);
#endif
    struct sock_fprog prog;
    prog.len = (unsigned short)aion_bpf_n;
    prog.filter = aion_bpf;
    if (prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &prog) != 0) {
        aion_fail("sandbox OS confinement error: seccomp-bpf filter install failed");
    }
#else
    aion_fail("sandbox OS confinement error: no seccomp filter for this CPU");
#endif
}
#undef AION_SC
#undef AION_J
#undef AION_S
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

#define AION_SANDBOX_NPROC_MARGIN 256

#if defined(AION_SANDBOX_ALLOW_EXEC) || defined(AION_SANDBOX_ALLOW_SPAWN)
#ifdef __linux__
// Threads of this real user, which is what Linux compares RLIMIT_NPROC with.
static long aion_count_user_tasks(void) {
    DIR* d = opendir("/proc");
    if (!d) return -1;
    long total = 0;
    uid_t me = getuid();
    struct dirent* e;
    while ((e = readdir(d)) != NULL) {
        if (e->d_name[0] < '0' || e->d_name[0] > '9') continue;
        char path[64];
        snprintf(path, sizeof(path), "/proc/%s/status", e->d_name);
        FILE* f = fopen(path, "r");
        if (!f) continue;
        char line[256];
        long uid = -1, threads = 0;
        while (fgets(line, sizeof(line), f)) {
            if (sscanf(line, "Uid: %ld", &uid) == 1) continue;
            if (sscanf(line, "Threads: %ld", &threads) == 1) break;
        }
        fclose(f);
        if (uid == (long)me) total += threads > 0 ? threads : 1;
    }
    closedir(d);
    return total;
}
#else
#include <sys/sysctl.h>
// Processes of this real user, which is what macOS compares RLIMIT_NPROC with.
static long aion_count_user_tasks(void) {
    int mib[4] = {CTL_KERN, KERN_PROC, KERN_PROC_RUID, (int)getuid()};
    size_t len = 0;
    if (sysctl(mib, 4, NULL, &len, NULL, 0) != 0) return -1;
    return (long)(len / sizeof(struct kinfo_proc));
}
#endif
#endif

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

#if defined(AION_SANDBOX_ALLOW_EXEC) || defined(AION_SANDBOX_ALLOW_SPAWN)
    // The limit counts all of this user's processes (threads, on Linux), so add a margin to them.
    long mine = aion_count_user_tasks();
    if (mine < 0) aion_fail("sandbox OS confinement error: cannot count processes for RLIMIT_NPROC");
    aion_set_rlimit_capped(RLIMIT_NPROC, (rlim_t)mine + AION_SANDBOX_NPROC_MARGIN);
#endif

#ifdef __linux__
#if defined(__GLIBC__) && defined(M_ARENA_MAX)
    // One malloc area: each thread's own would reserve 64 MiB of the address-space limit.
    mallopt(M_ARENA_MAX, 1);
#endif
    // Die with the runner, so a crash of aionc cannot leave the program running.
    if (prctl(PR_SET_PDEATHSIG, SIGKILL, 0, 0, 0) != 0 || getppid() == 1) {
        aion_fail("sandbox OS confinement error: PR_SET_PDEATHSIG failed");
    }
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
