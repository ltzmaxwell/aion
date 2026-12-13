package main

import (
	"fmt"
	"strings"
)

// First-class non-forgeable capability tickets (DESIGN.md Pillars 1 & 3):
// OS, Dir, Net, Clock, Rand, Spawn, IO, GPU.

func isCapType(name string) bool {
	switch name {
	case "OS", "Dir", "Net", "Clock", "Rand", "Spawn", "IO", "GPU":
		return true
	}
	return false
}

func isCapManagedRC(ty string) bool {
	return ty == "cap:Dir" || ty == "cap:Rand"
}

func capCType(ty string) string {
	switch ty {
	case "cap:OS":
		return "AionCapOS"
	case "cap:Dir":
		return "AionCapDir"
	case "cap:Net":
		return "AionCapNet"
	case "cap:Clock":
		return "AionCapClock"
	case "cap:Rand":
		return "AionCapRand"
	case "cap:Spawn":
		return "AionCapSpawn"
	case "cap:IO":
		return "AionCapIO"
	case "cap:GPU":
		return "AionCapGPU"
	}
	return "AionCapOS"
}

type capMethodSpec struct {
	nArgs int
	ret   TypeRef
}

func capMethodLookup(capName, method string, sp Span) (capMethodSpec, bool) {
	switch capName {
	case "OS":
		switch method {
		case "dir":
			return capMethodSpec{1, TypeRef{Name: "Dir", Span: sp}}, true
		case "net":
			return capMethodSpec{0, TypeRef{Name: "Net", Span: sp}}, true
		case "clock":
			return capMethodSpec{0, TypeRef{Name: "Clock", Span: sp}}, true
		case "rand":
			return capMethodSpec{0, TypeRef{Name: "Rand", Span: sp}}, true
		case "rand_seeded":
			return capMethodSpec{1, TypeRef{Name: "Rand", Span: sp}}, true
		case "spawn":
			return capMethodSpec{0, TypeRef{Name: "Spawn", Span: sp}}, true
		case "io":
			return capMethodSpec{0, TypeRef{Name: "IO", Span: sp}}, true
		case "gpu":
			return capMethodSpec{0, TypeRef{Name: "GPU", Span: sp}}, true
		case "env":
			return capMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		case "csprng_bytes":
			return capMethodSpec{1, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "trap_shutdown":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "shutdown_requested":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "Dir":
		switch method {
		case "read_str":
			return capMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		case "write_str":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "read_bytes":
			return capMethodSpec{1, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "mmap_bytes":
			return capMethodSpec{1, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "read_range":
			return capMethodSpec{3, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "write_bytes":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "file_size":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "exists":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "sub":
			return capMethodSpec{1, TypeRef{Name: "Dir", Span: sp}}, true
		case "list":
			return capMethodSpec{0, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "list_dir":
			return capMethodSpec{1, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		}
	case "Net":
		switch method {
		case "listen":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "connect":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "accept_timeout":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "read":
			return capMethodSpec{2, TypeRef{Name: "str", Span: sp}}, true
		case "write":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "close":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "port":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "Clock":
		switch method {
		case "now_ms":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "sleep_ms":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "Rand":
		switch method {
		case "next_i64":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "range":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "Spawn":
		switch method {
		case "run":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "join":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "IO":
		switch method {
		case "println", "print":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "args_len":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "args_get":
			return capMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		}
	case "GPU":
		switch method {
		case "is_available":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "backend_name":
			return capMethodSpec{0, TypeRef{Name: "str", Span: sp}}, true
		case "set_deterministic":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "sgemm", "sgemm_nt", "sgemm_tn", "bf16_matmul_nt", "matmul_q8_0":
			return capMethodSpec{5, TypeRef{Name: "Slice", DType: "f32", Span: sp}}, true
		case "matvec_q8_0", "matvec_q4_0":
			return capMethodSpec{4, TypeRef{Name: "Slice", DType: "f32", Span: sp}}, true
		case "bf16_to_f32", "f16_to_f32":
			return capMethodSpec{2, TypeRef{Name: "Slice", DType: "f32", Span: sp}}, true
		case "causal_attn_fwd":
			return capMethodSpec{10, TypeRef{Name: "i64", Span: sp}}, true
		case "causal_attn_bwd":
			return capMethodSpec{13, TypeRef{Name: "i64", Span: sp}}, true
		case "adamw_step":
			return capMethodSpec{12, TypeRef{Name: "i64", Span: sp}}, true
		}
	}
	return capMethodSpec{}, false
}

func capTicketForBuiltin(name string) string {
	switch {
	case strings.HasPrefix(name, "file_"), strings.HasPrefix(name, "dir_"):
		return "Dir"
	case strings.HasPrefix(name, "tcp_"):
		return "Net"
	case strings.HasPrefix(name, "time_"), strings.HasPrefix(name, "sleep_"):
		return "Clock"
	case strings.HasPrefix(name, "thread_"), strings.HasPrefix(name, "mutex_"), strings.HasPrefix(name, "chan_"):
		return "Spawn"
	case strings.HasPrefix(name, "print_"), strings.HasPrefix(name, "args_"):
		return "IO"
	}
	return "OS"
}

func (g *cgen) emitCapCall(recvName, capTy, methName string, args []CallArg, sp Span) (string, string) {
	capName := strings.TrimPrefix(capTy, "cap:")
	recvC := g.varRef(recvName)
	argv := func(i int) (string, string) { return g.expr(args[i].Expr) }
	switch capName {
	case "OS":
		switch methName {
		case "dir":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_os_dir(%s, %s)", recvC, p), "cap:Dir"), "cap:Dir"
		case "net":
			return fmt.Sprintf("aion_cap_os_net(%s)", recvC), "cap:Net"
		case "clock":
			return fmt.Sprintf("aion_cap_os_clock(%s)", recvC), "cap:Clock"
		case "rand":
			return g.hoistTemp(fmt.Sprintf("aion_cap_os_rand(%s)", recvC), "cap:Rand"), "cap:Rand"
		case "rand_seeded":
			sc, st := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_os_rand_seeded(%s, %s)", recvC, g.val(sc, st, "i64")), "cap:Rand"), "cap:Rand"
		case "spawn":
			return fmt.Sprintf("aion_cap_os_spawn(%s)", recvC), "cap:Spawn"
		case "io":
			return fmt.Sprintf("aion_cap_os_io(%s)", recvC), "cap:IO"
		case "gpu":
			return fmt.Sprintf("aion_cap_os_gpu(%s)", recvC), "cap:GPU"
		case "env":
			k, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_env_get(%s)", k), "str"), "str"
		case "csprng_bytes":
			nc, nt := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_csprng_bytes(%s)", g.val(nc, nt, "i64")), "slice:u8"), "slice:u8"
		case "trap_shutdown":
			return "aion_sig_trap_shutdown()", "i64"
		case "shutdown_requested":
			return "aion_sig_shutdown_requested()", "i64"
		}
	case "Dir":
		switch methName {
		case "read_str":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_read_str(%s, %s)", recvC, p), "str"), "str"
		case "write_str":
			p, _ := argv(0)
			d, _ := argv(1)
			return fmt.Sprintf("aion_cap_dir_write_str(%s, %s, %s)", recvC, p, d), "i64"
		case "read_bytes":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_read_bytes(%s, %s)", recvC, p), "slice:u8"), "slice:u8"
		case "mmap_bytes":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_mmap_bytes(%s, %s)", recvC, p), "slice:u8"), "slice:u8"
		case "read_range":
			p, _ := argv(0)
			oc, ot := argv(1)
			nc, nt := argv(2)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_read_range(%s, %s, %s, %s)", recvC, p, g.val(oc, ot, "i64"), g.val(nc, nt, "i64")), "slice:u8"), "slice:u8"
		case "write_bytes":
			p, _ := argv(0)
			d, _ := argv(1)
			return fmt.Sprintf("aion_cap_dir_write_bytes(%s, %s, %s)", recvC, p, d), "i64"
		case "file_size":
			p, _ := argv(0)
			return fmt.Sprintf("aion_cap_dir_file_size(%s, %s)", recvC, p), "i64"
		case "exists":
			p, _ := argv(0)
			return fmt.Sprintf("aion_cap_dir_exists(%s, %s)", recvC, p), "i64"
		case "sub":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_sub(%s, %s)", recvC, p), "cap:Dir"), "cap:Dir"
		case "list":
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_list(%s)", recvC), "slice:str"), "slice:str"
		case "list_dir":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_list_dir(%s, %s)", recvC, p), "slice:str"), "slice:str"
		}
	case "Net":
		switch methName {
		case "listen":
			pc, pt := argv(0)
			return fmt.Sprintf("aion_tcp_listen(%s)", g.val(pc, pt, "i64")), "i64"
		case "connect":
			hc, _ := argv(0)
			pc, pt := argv(1)
			return fmt.Sprintf("aion_tcp_connect(%s, %s)", hc, g.val(pc, pt, "i64")), "i64"
		case "accept_timeout":
			fc, ft := argv(0)
			mc, mt := argv(1)
			return fmt.Sprintf("aion_tcp_accept_timeout(%s, %s)", g.val(fc, ft, "i64"), g.val(mc, mt, "i64")), "i64"
		case "read":
			fc, ft := argv(0)
			nc, nt := argv(1)
			return g.hoistTemp(fmt.Sprintf("aion_tcp_read(%s, %s)", g.val(fc, ft, "i64"), g.val(nc, nt, "i64")), "str"), "str"
		case "write":
			fc, ft := argv(0)
			sc, _ := argv(1)
			return fmt.Sprintf("aion_tcp_write(%s, %s)", g.val(fc, ft, "i64"), sc), "i64"
		case "close":
			fc, ft := argv(0)
			return fmt.Sprintf("aion_tcp_close(%s)", g.val(fc, ft, "i64")), "i64"
		case "port":
			fc, ft := argv(0)
			return fmt.Sprintf("aion_tcp_port(%s)", g.val(fc, ft, "i64")), "i64"
		}
	case "Clock":
		switch methName {
		case "now_ms":
			return "aion_time_ms()", "i64"
		case "sleep_ms":
			mc, mt := argv(0)
			return fmt.Sprintf("aion_sleep_ms(%s)", g.val(mc, mt, "i64")), "i64"
		}
	case "Rand":
		switch methName {
		case "next_i64":
			return fmt.Sprintf("aion_cap_rand_next(%s)", recvC), "i64"
		case "range":
			lc, lt := argv(0)
			hc, ht := argv(1)
			return fmt.Sprintf("aion_cap_rand_range(%s, %s, %s)", recvC, g.val(lc, lt, "i64"), g.val(hc, ht, "i64")), "i64"
		}
	case "Spawn":
		switch methName {
		case "run":
			fc, ft := argv(0)
			g.tempSeq++
			tmp := fmt.Sprintf("_thr_%d", g.tempSeq)
			fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(ft), tmp, fc)
			return fmt.Sprintf("aion_thread_spawn(%s.fn, %s.env, %s.inc, %s.dec)", tmp, tmp, tmp, tmp), "i64"
		case "join":
			hc, ht := argv(0)
			return fmt.Sprintf("aion_thread_join(%s)", g.val(hc, ht, "i64")), "i64"
		}
	case "IO":
		switch methName {
		case "println":
			sc, _ := argv(0)
			return fmt.Sprintf("aion_cap_io_println(%s)", sc), "i64"
		case "print":
			sc, _ := argv(0)
			return fmt.Sprintf("aion_print_str((%s).data)", sc), "i64"
		case "args_len":
			return "aion_args_len()", "i64"
		case "args_get":
			ic, it := argv(0)
			return fmt.Sprintf("aion_str_lit(aion_args_get(%s))", g.val(ic, it, "i64")), "str"
		}
	case "GPU":
		switch methName {
		case "is_available":
			return fmt.Sprintf("aion_cap_gpu_is_available(%s)", recvC), "i64"
		case "backend_name":
			return fmt.Sprintf("aion_cap_gpu_backend_name(%s)", recvC), "str"
		case "set_deterministic":
			vc, vt := argv(0)
			return fmt.Sprintf("aion_cap_gpu_set_deterministic(%s, %s)", recvC, g.val(vc, vt, "i64")), "i64"
		case "sgemm", "sgemm_nt", "sgemm_tn", "bf16_matmul_nt", "matmul_q8_0":
			mc, mt := argv(0)
			nc, nt := argv(1)
			kc, kt := argv(2)
			ac, _ := argv(3)
			bc, _ := argv(4)
			return g.hoistTemp(fmt.Sprintf("aion_cap_gpu_%s(%s, %s, %s, %s, %s, %s)", methName, recvC, g.val(mc, mt, "i64"), g.val(nc, nt, "i64"), g.val(kc, kt, "i64"), ac, bc), "slice:f32"), "slice:f32"
		case "matvec_q8_0", "matvec_q4_0":
			rc, rt := argv(0)
			cc, ct := argv(1)
			xc, _ := argv(2)
			qc, _ := argv(3)
			return g.hoistTemp(fmt.Sprintf("aion_cap_gpu_%s(%s, %s, %s, %s, %s)", methName, recvC, g.val(rc, rt, "i64"), g.val(cc, ct, "i64"), xc, qc), "slice:f32"), "slice:f32"
		case "bf16_to_f32", "f16_to_f32":
			rc, _ := argv(0)
			nc, nt := argv(1)
			return g.hoistTemp(fmt.Sprintf("aion_cap_gpu_%s(%s, %s, %s)", methName, recvC, rc, g.val(nc, nt, "i64")), "slice:f32"), "slice:f32"
		case "causal_attn_fwd":
			qc, _ := argv(0)
			kc, _ := argv(1)
			vc, _ := argv(2)
			pc, _ := argv(3)
			oc, _ := argv(4)
			bc, bt := argv(5)
			tc, tt := argv(6)
			hc, ht := argv(7)
			kvhc, kvht := argv(8)
			hdc, hdt := argv(9)
			return fmt.Sprintf("aion_cap_gpu_causal_attn_fwd(%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)",
				recvC, qc, kc, vc, pc, oc,
				g.val(bc, bt, "i64"), g.val(tc, tt, "i64"), g.val(hc, ht, "i64"), g.val(kvhc, kvht, "i64"), g.val(hdc, hdt, "i64")), "i64"
		case "causal_attn_bwd":
			doc, _ := argv(0)
			qc, _ := argv(1)
			kc, _ := argv(2)
			vc, _ := argv(3)
			pc, _ := argv(4)
			dqc, _ := argv(5)
			dkc, _ := argv(6)
			dvc, _ := argv(7)
			bc, bt := argv(8)
			tc, tt := argv(9)
			hc, ht := argv(10)
			kvhc, kvht := argv(11)
			hdc, hdt := argv(12)
			return fmt.Sprintf("aion_cap_gpu_causal_attn_bwd(%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)",
				recvC, doc, qc, kc, vc, pc, dqc, dkc, dvc,
				g.val(bc, bt, "i64"), g.val(tc, tt, "i64"), g.val(hc, ht, "i64"), g.val(kvhc, kvht, "i64"), g.val(hdc, hdt, "i64")), "i64"
		case "adamw_step":
			wc, _ := argv(0)
			mc, _ := argv(1)
			vc, _ := argv(2)
			gc, _ := argv(3)
			lrc, lrt := argv(4)
			wdc, wdt := argv(5)
			b1c, b1t := argv(6)
			b2c, b2t := argv(7)
			epc, ept := argv(8)
			bc1c, bc1t := argv(9)
			bc2c, bc2t := argv(10)
			csc, cst := argv(11)
			return fmt.Sprintf("aion_cap_gpu_adamw_step(%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)",
				recvC, wc, mc, vc, gc,
				g.val(lrc, lrt, "f32"), g.val(wdc, wdt, "f32"), g.val(b1c, b1t, "f32"), g.val(b2c, b2t, "f32"),
				g.val(epc, ept, "f32"), g.val(bc1c, bc1t, "f32"), g.val(bc2c, bc2t, "f32"), g.val(csc, cst, "f32")), "i64"
		}
	}
	g.fail(sp, "unknown capability method %s.%s", capName, methName)
	return "0LL", "i64"
}

const aionCCapsRuntime = `
// First-class non-forgeable capability tickets (DESIGN.md Pillars 1 & 3)
typedef struct { int64_t _token; } AionCapOS;
typedef struct { AionStr root; int32_t readonly; } AionCapDir;
typedef struct { int64_t _token; } AionCapNet;
typedef struct { int64_t _token; } AionCapClock;
typedef struct { uint64_t state; } AionCapRandBody;
typedef AionCapRandBody* AionCapRand;
typedef struct { int64_t _token; } AionCapSpawn;
typedef struct { int64_t _token; } AionCapIO;

static inline void aion_cap_dir_inc(AionCapDir d) { aion_str_inc(d.root); }
static inline void aion_cap_dir_dec(AionCapDir d) { aion_str_dec(d.root); }

static inline void aion_cap_rand_inc(AionCapRand r) { if (r != NULL) aion_rc_inc(r); }
static inline void aion_cap_rand_dec(AionCapRand r) {
    if (r != NULL && aion_rc_dec_check(r)) {
        aion_rc_free_header(r);
    }
}

static inline void aion_cap_check_token(int64_t tok, const char* name) {
    if (tok != 1) aion_fail(name);
}

static AionCapDir aion_cap_dir_sub(AionCapDir d, AionStr rel);

static inline AionCapDir aion_cap_os_dir(AionCapOS os, AionStr root) {
    aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket");
#ifdef AION_SANDBOX_DIR_ROOT
    AionCapDir base = (AionCapDir){ aion_str_lit(AION_SANDBOX_DIR_ROOT), AION_SANDBOX_DIR_RO };
    if (root.len == 0 || (root.len == 1 && root.data[0] == '.')) {
        return base;
    }
    return aion_cap_dir_sub(base, root);
#else
    aion_str_inc(root);
    return (AionCapDir){ root, 0 };
#endif
}
static inline AionCapNet   aion_cap_os_net(AionCapOS os)   { aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket"); return (AionCapNet){1}; }
static inline AionCapClock aion_cap_os_clock(AionCapOS os) { aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket"); return (AionCapClock){1}; }
static inline AionCapSpawn aion_cap_os_spawn(AionCapOS os) { aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket"); return (AionCapSpawn){1}; }
static inline AionCapIO    aion_cap_os_io(AionCapOS os)    { aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket"); return (AionCapIO){1}; }

static inline AionCapRand aion_cap_os_rand_seeded(AionCapOS os, int64_t seed) {
    aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket");
    AionCapRand r = (AionCapRand)aion_rc_alloc((int64_t)sizeof(AionCapRandBody));
    uint64_t s = (uint64_t)seed;
    if (s == 0) s = 0x9e3779b97f4a7c15ULL;
    r->state = s;
    return r;
}

#ifndef AION_SIM_MODE
static inline AionCapRand aion_cap_os_rand(AionCapOS os) {
    return aion_cap_os_rand_seeded(os, aion_time_ms() ^ 0x517cc1b727220a95LL);
}
#endif // !AION_SIM_MODE

static inline int64_t aion_cap_rand_next(AionCapRand r) {
    if (r == NULL) aion_fail("nil Rand capability");
    // Deterministic SplitMix64 step
    uint64_t z = (r->state += 0x9e3779b97f4a7c15ULL);
    z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9ULL;
    z = (z ^ (z >> 27)) * 0x94d049bb133111ebULL;
    z = z ^ (z >> 31);
    return (int64_t)(z & 0x7fffffffffffffffULL);
}

static inline int64_t aion_cap_rand_range(AionCapRand r, int64_t lo, int64_t hi) {
    if (hi <= lo) aion_fail("Rand.range requires hi > lo");
    uint64_t span = (uint64_t)(hi - lo);
    uint64_t v = (uint64_t)aion_cap_rand_next(r);
    return lo + (int64_t)(v % span);
}

#include <errno.h>

static void aion_cap_dir_validate_rel(AionStr rel) {
    if (rel.len <= 0) aion_fail("capability violation: empty relative path");
    if (rel.data[0] == '/' || rel.data[0] == '\\') {
        aion_fail("capability violation: absolute path escapes Dir root");
    }
    for (int64_t i = 0; i < rel.len; i++) {
        if (rel.data[i] == '\0') aion_fail("capability violation: NUL byte in path");
        if (rel.data[i] == '\\') aion_fail("capability violation: backslash in relative path");
        if (rel.data[i] == '.' && i + 1 < rel.len && rel.data[i + 1] == '.') {
            int left_ok = (i == 0 || rel.data[i - 1] == '/');
            int right_ok = (i + 2 == rel.len || rel.data[i + 2] == '/');
            if (left_ok && right_ok) {
                aion_fail("capability violation: '..' path escapes Dir root");
            }
        }
    }
}

static AionStr aion_cap_dir_join_safe(AionCapDir d, AionStr rel) {
    aion_cap_dir_validate_rel(rel);
    AionStr slash = aion_str_lit("/");
    AionStr p1 = aion_str_concat(d.root, slash);
    AionStr full = aion_str_concat(p1, rel);
    aion_str_dec(p1);
    return full;
}

#ifndef AION_SIM_MODE
static int aion_cap_dir_open_root(AionCapDir d) {
    int fd = open(d.root.data, O_RDONLY | O_DIRECTORY | O_NOFOLLOW);
    if (fd < 0 && (errno == ELOOP || errno == ENOTDIR)) {
        aion_fail("capability violation: symlink escapes Dir root");
    }
    return fd;
}

// Walk all intermediate components under d.root using openat(..., O_DIRECTORY | O_NOFOLLOW)
// and return an open fd to the parent directory plus the final leaf component name.
// Returns -1 if an intermediate directory does not exist (and never follows symlinks).
static int aion_cap_dir_open_parent(AionCapDir d, AionStr rel, char* leaf_out, size_t leaf_cap) {
    aion_cap_dir_validate_rel(rel);
    int cur = aion_cap_dir_open_root(d);
    if (cur < 0) return -1;
    int64_t pos = 0;
    while (pos < rel.len && rel.data[pos] == '/') pos++;
    while (pos < rel.len) {
        int64_t start = pos;
        while (pos < rel.len && rel.data[pos] != '/') pos++;
        int64_t clen = pos - start;
        int64_t next_pos = pos;
        while (next_pos < rel.len && rel.data[next_pos] == '/') next_pos++;
        int is_last = (next_pos >= rel.len);
        if (clen == 1 && rel.data[start] == '.') {
            if (is_last) {
                if (leaf_cap < 2) { close(cur); aion_fail("capability violation: path too long"); }
                leaf_out[0] = '.';
                leaf_out[1] = '\0';
                return cur;
            }
            pos = next_pos;
            continue;
        }
        if ((size_t)clen + 1 > leaf_cap) {
            close(cur);
            aion_fail("capability violation: path component too long");
        }
        char comp[1024];
        if ((size_t)clen + 1 > sizeof(comp)) {
            close(cur);
            aion_fail("capability violation: path component too long");
        }
        memcpy(comp, rel.data + start, (size_t)clen);
        comp[clen] = '\0';
        if (is_last) {
            memcpy(leaf_out, comp, (size_t)clen + 1);
            return cur;
        }
        int next_fd = openat(cur, comp, O_RDONLY | O_DIRECTORY | O_NOFOLLOW);
        int saved = errno;
        close(cur);
        if (next_fd < 0) {
            if (saved == ELOOP || saved == ENOTDIR) {
                aion_fail("capability violation: symlink escapes Dir root");
            }
            return -1;
        }
        cur = next_fd;
        pos = next_pos;
    }
    close(cur);
    aion_fail("capability violation: empty relative path");
    return -1;
}

static AionStr aion_cap_dir_read_str(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return aion_str_lit("");
    int fd = openat(pfd, leaf, O_RDONLY | O_NOFOLLOW);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return aion_str_lit("");
    }
    struct stat st;
    if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size <= 0) {
        close(fd);
        return aion_str_lit("");
    }
    int64_t sz = (int64_t)st.st_size;
    AionStr out = aion_str_alloc(sz);
    int64_t off = 0;
    while (off < sz) {
        ssize_t n = read(fd, (char*)out.data + off, (size_t)(sz - off));
        if (n <= 0) break;
        off += (int64_t)n;
    }
    ((char*)out.data)[off] = '\0';
    out.len = off;
    close(fd);
    return out;
}

static int64_t aion_cap_dir_write_str(AionCapDir d, AionStr rel, AionStr data) {
    if (d.readonly) aion_fail("sandbox violation: read-only Dir");
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    int fd = openat(pfd, leaf, O_WRONLY | O_CREAT | O_TRUNC | O_NOFOLLOW, 0644);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return -1;
    }
    int64_t off = 0;
    while (off < data.len) {
        ssize_t n = write(fd, data.data + off, (size_t)(data.len - off));
        if (n <= 0) { close(fd); return -1; }
        off += (int64_t)n;
    }
    if (close(fd) != 0) return -1;
    return 0;
}

static int64_t aion_cap_dir_exists(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return 0;
    struct stat st;
    int rc = fstatat(pfd, leaf, &st, AT_SYMLINK_NOFOLLOW);
    close(pfd);
    if (rc != 0) return 0;
    if (S_ISLNK(st.st_mode)) aion_fail("capability violation: symlink escapes Dir root");
    return 1;
}

static AionCapDir aion_cap_dir_sub(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd >= 0) {
        int sfd = openat(pfd, leaf, O_RDONLY | O_DIRECTORY | O_NOFOLLOW);
        int saved = errno;
        close(pfd);
        if (sfd < 0 && (saved == ELOOP || saved == ENOTDIR)) {
            aion_fail("capability violation: symlink escapes Dir root");
        }
        if (sfd >= 0) close(sfd);
    }
    AionStr full = aion_cap_dir_join_safe(d, rel);
    return (AionCapDir){ full, d.readonly };
}

static AionSliceStr aion_cap_dir_list_fd(int dirfd) {
    AionSliceStr out = AionSliceStr_new(0);
    if (dirfd < 0) return out;
    DIR* dp = fdopendir(dirfd);
    if (!dp) { close(dirfd); return out; }
    struct dirent* ent;
    while ((ent = readdir(dp)) != NULL) {
        if (strcmp(ent->d_name, ".") == 0 || strcmp(ent->d_name, "..") == 0) continue;
        int64_t n = (int64_t)strlen(ent->d_name);
        AionStr s = aion_str_alloc(n);
        memcpy((char*)s.data, ent->d_name, (size_t)n);
        AionSliceStr_push(out, s);
        aion_str_dec(s);
    }
    closedir(dp);
    for (int64_t i = 0; i < out->len; i++) {
        for (int64_t j = i + 1; j < out->len; j++) {
            if (aion_str_cmp(out->data[j], out->data[i]) < 0) {
                AionStr tmp = out->data[i];
                out->data[i] = out->data[j];
                out->data[j] = tmp;
            }
        }
    }
    return out;
}

static AionSliceStr aion_cap_dir_list(AionCapDir d) {
    int fd = aion_cap_dir_open_root(d);
    return aion_cap_dir_list_fd(fd);
}

static AionSliceStr aion_cap_dir_list_dir(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return AionSliceStr_new(0);
    int sfd = openat(pfd, leaf, O_RDONLY | O_DIRECTORY | O_NOFOLLOW);
    int saved = errno;
    close(pfd);
    if (sfd < 0) {
        if (saved == ELOOP || saved == ENOTDIR) {
            aion_fail("capability violation: symlink escapes Dir root");
        }
        return AionSliceStr_new(0);
    }
    return aion_cap_dir_list_fd(sfd);
}

static AionSliceU8 aion_cap_dir_read_bytes(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return AionSliceU8_new(0);
    int fd = openat(pfd, leaf, O_RDONLY | O_NOFOLLOW);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return AionSliceU8_new(0);
    }
    struct stat st;
    if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size <= 0) {
        close(fd);
        return AionSliceU8_new(0);
    }
    int64_t sz = (int64_t)st.st_size;
    AionSliceU8 out = AionSliceU8_new(sz);
    int64_t off = 0;
    while (off < sz) {
        ssize_t n = read(fd, out->data + off, (size_t)(sz - off));
        if (n <= 0) break;
        off += (int64_t)n;
    }
    out->len = off;
    close(fd);
    return out;
}

// Zero-copy POSIX mmap read-only slice backed by OS virtual memory (auto-munmap on RC==0, CoW-safe).
static AionSliceU8 aion_cap_dir_mmap_bytes(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return AionSliceU8_new(0);
    int fd = openat(pfd, leaf, O_RDONLY | O_NOFOLLOW);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return AionSliceU8_new(0);
    }
    struct stat st;
    if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size <= 0) {
        close(fd);
        return AionSliceU8_new(0);
    }
    int64_t sz = (int64_t)st.st_size;
    void* ptr = mmap(NULL, (size_t)sz, PROT_READ, MAP_PRIVATE, fd, 0);
    close(fd);
    if (ptr == MAP_FAILED) {
        return aion_cap_dir_read_bytes(d, rel);
    }
    AionSliceU8 out = (AionSliceU8)aion_rc_alloc((int64_t)sizeof(AionSliceU8Body));
    out->len = sz;
    out->cap = -sz; // Negative cap marks read-only mmap backing (munmap on dec, CoW on mut)
    out->data = (uint8_t*)ptr;
    return out;
}

static AionSliceU8 aion_cap_dir_read_range(AionCapDir d, AionStr rel, int64_t offset, int64_t count) {
    if (offset < 0 || count <= 0) return AionSliceU8_new(0);
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return AionSliceU8_new(0);
    int fd = openat(pfd, leaf, O_RDONLY | O_NOFOLLOW);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return AionSliceU8_new(0);
    }
    AionSliceU8 out = AionSliceU8_new(count);
    int64_t got = 0;
    while (got < count) {
        ssize_t n = pread(fd, out->data + got, (size_t)(count - got), (off_t)(offset + got));
        if (n <= 0) break;
        got += (int64_t)n;
    }
    out->len = got;
    close(fd);
    return out;
}

static int64_t aion_cap_dir_write_bytes(AionCapDir d, AionStr rel, AionSliceU8 data) {
    if (d.readonly) aion_fail("sandbox violation: read-only Dir");
    if (data == NULL) return -1;
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    int fd = openat(pfd, leaf, O_WRONLY | O_CREAT | O_TRUNC | O_NOFOLLOW, 0644);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return -1;
    }
    int64_t off = 0;
    while (off < data->len) {
        ssize_t n = write(fd, data->data + off, (size_t)(data->len - off));
        if (n <= 0) { close(fd); return -1; }
        off += (int64_t)n;
    }
    if (close(fd) != 0) return -1;
    return 0;
}

static int64_t aion_cap_dir_file_size(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    struct stat st;
    int rc = fstatat(pfd, leaf, &st, AT_SYMLINK_NOFOLLOW);
    close(pfd);
    if (rc != 0) return -1;
    if (S_ISLNK(st.st_mode)) aion_fail("capability violation: symlink escapes Dir root");
    return (int64_t)st.st_size;
}
#endif // !AION_SIM_MODE

static inline int64_t aion_cap_io_println(AionStr s) {
    aion_print_str(s.data);
    aion_print_str("\n");
    fflush(stdout);
    return 0;
}
`
