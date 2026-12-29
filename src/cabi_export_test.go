package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCABIArchiveDualLinkAndASanUBSan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX static archive + pthreads test")
	}
	cc, err := findCCompiler()
	if err != nil {
		t.Skip("no C compiler available")
	}
	if _, err := exec.LookPath("ar"); err != nil {
		t.Skip("ar not available")
	}

	dir := t.TempDir()

	alphaSrc := `package alpha

type Kind enum {
    Low
    Mid
    High
}

type Range struct {
    lo i64
    hi i64
    active bool
    kind Kind
    weights [4]i32
} invariant (r) r.lo <= r.hi

type DivPair struct {
    n i64
    d i64
} invariant (p) p.n % p.d == 0

export "C" func alpha_add(a i64, b i64) i64
    requires a >= 0 && b >= 0 && a + b <= 1000
    ensures result == a + b
{
    return a + b
}

export "C" func alpha_u64_pre(x u64) u64
    requires x - 1 < 10
{
    return x
}

export "C" func alpha_div_pre(a i64, b i64) i64
    requires b != 0 && a / b >= 0
{
    return a
}

export "C" func alpha_mod_pre(a i64, b i64) i64
    requires b != 0 && a % b == 0
{
    return a
}

export "C" func alpha_joined_len_head(xs []i64) i64
    requires len(xs) <= 1000 && len(xs) > 0 && xs[0] > 0
{
    if len(xs) > 0 {
        return xs[0]
    }
    return 0
}

export "C" func alpha_head_pos(xs []i64) i64
    requires xs[0] > 0
{
    return len(xs)
}

export "C" func alpha_shift_pre(x i64, s i64) i64
    requires (x << s) > 0
{
    return x
}

export "C" may_abort func alpha_preserves_pos(x i64) i64
    preserves x > 0
{
    return x
}

export "C" func alpha_check_divpair(p DivPair) i64 {
    return p.n
}

export "C" func alpha_sum_slice(xs []i64) i64
    requires len(xs) <= 1000
{
    var total i64 = 0
    var i i64 = 0
    for i < len(xs)
        invariant i >= 0 && i <= len(xs)
    {
        v := xs[i]
        if v >= -1000000 && v <= 1000000 && total >= -1000000000 && total <= 1000000000 {
            total = total + v
        }
        i++
    }
    return total
}

export "C" func alpha_norm_range(r Range) Range {
    var out Range = r
    if !r.active {
        out.kind = Kind.Low
    }
    return out
}

export "C" func alpha_greet(name str) str
    requires len(name) <= 1024
{
    return "hi:" + name
}

export "C" may_abort func alpha_may_abort(a i64, b i64) i64 {
    return a / b
}
`
	betaSrc := `package beta

export "C" func beta_mul(x i64, y i64) i64
    requires x >= -1000 && x <= 1000 && y >= -1000 && y <= 1000
{
    return x * y
}

export "C" func beta_echo_bytes(bs []u8) []u8
    requires len(bs) <= 1024
{
    var out []u8 = make([]u8, 0)
    var i i64 = 0
    for i < len(bs)
        invariant i >= 0 && i <= len(bs)
    {
        push(mut out, bs[i])
        i++
    }
    return out
}
`
	alphaAo := filepath.Join(dir, "alpha.ao")
	betaAo := filepath.Join(dir, "beta.ao")
	if err := os.WriteFile(alphaAo, []byte(alphaSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(betaAo, []byte(betaSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	alphaArc := filepath.Join(dir, "libalpha.a")
	betaArc := filepath.Join(dir, "libbeta.a")

	_, errOut, code := runAionc(t, dir, "build", "--buildmode=c-archive", "--asan", "-o", alphaArc, alphaAo)
	if code != 0 {
		t.Fatalf("build libalpha.a failed (code=%d):\n%s", code, errOut)
	}
	_, errOut, code = runAionc(t, dir, "build", "--buildmode=c-archive", "--asan", "-o", betaArc, betaAo)
	if code != 0 {
		t.Fatalf("build libbeta.a failed (code=%d):\n%s", code, errOut)
	}

	// Verify headers exist and document nopanic / may_abort / exit(1) honestly.
	alphaHBytes, err := os.ReadFile(filepath.Join(dir, "libalpha.h"))
	if err != nil {
		t.Fatalf("missing libalpha.h: %v", err)
	}
	alphaH := string(alphaHBytes)
	if !strings.Contains(alphaH, "nopanic: proven") || !strings.Contains(alphaH, "may_abort:") || !strings.Contains(alphaH, "exit(1)") {
		t.Fatalf("libalpha.h missing honest nopanic/may_abort/exit(1) docs:\n%s", alphaH)
	}
	if !strings.Contains(alphaH, "alpha_bytes_free") || !strings.Contains(alphaH, "alpha_shutdown") {
		t.Fatalf("libalpha.h missing library-prefixed helpers:\n%s", alphaH)
	}

	// Exact nm symbol allowlist check: EVERY defined external symbol in libalpha.a must be in the allowlist!
	if nmPath, err := exec.LookPath("nm"); err == nil {
		allowed := map[string]bool{
			"alpha_add": true, "alpha_u64_pre": true, "alpha_div_pre": true,
			"alpha_mod_pre": true, "alpha_joined_len_head": true,
			"alpha_head_pos": true, "alpha_shift_pre": true, "alpha_preserves_pos": true,
			"alpha_check_divpair": true, "alpha_sum_slice": true, "alpha_norm_range": true,
			"alpha_greet": true, "alpha_may_abort": true, "alpha_bytes_free": true, "alpha_shutdown": true,
		}
		nmOut, nmErr := exec.Command(nmPath, "-g", "--defined-only", alphaArc).CombinedOutput()
		if nmErr != nil {
			nmOut, nmErr = exec.Command(nmPath, "-g", "-U", alphaArc).CombinedOutput()
		}
		if nmErr != nil {
			t.Fatalf("nm failed on %s: %v\n%s", alphaArc, nmErr, string(nmOut))
		}
		found := map[string]bool{}
		for _, line := range strings.Split(string(nmOut), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 3 {
				continue
			}
			symType, sym := fields[1], fields[2]
			if symType != "T" && symType != "D" && symType != "B" && symType != "C" && symType != "S" && symType != "W" && symType != "V" && symType != "R" {
				continue
			}
			norm := strings.TrimPrefix(sym, "_")
			if strings.Contains(norm, "asan") || strings.Contains(norm, "ubsan") || strings.HasPrefix(norm, "sancov.") || strings.HasPrefix(norm, "llvm.") {
				continue
			}
			if !allowed[norm] {
				t.Fatalf("unexpected global symbol %q (%s) leaked from libalpha.a (line: %s)", sym, symType, line)
			}
			found[norm] = true
		}
		for want := range allowed {
			if !found[want] {
				t.Fatalf("expected exported symbol %q missing from libalpha.a", want)
			}
		}
	}

	// Pure C11 host linking BOTH independent Aion .a archives simultaneously under ASan+UBSan + pthreads!
	hostC := `#include <assert.h>
#include <limits.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

#include "libalpha.h"
#include "libbeta.h"

static void* worker_fn(void* arg) {
    int64_t tid = *(int64_t*)arg;
    for (int i = 0; i < 50; i++) {
        int64_t sum = 0;
        assert(alpha_add(tid, i, &sum) == alpha_OK);
        assert(sum == tid + i);

        int64_t prod = 0;
        assert(beta_mul(tid, i, &prod) == beta_OK);
        assert(prod == tid * i);

        const char* nm = "world";
        alpha_StrView sv = { (const uint8_t*)nm, 5 };
        alpha_Bytes out = { NULL, 0 };
        assert(alpha_greet(sv, &out) == alpha_OK);
        assert(out.len == 8 && memcmp(out.ptr, "hi:world", 8) == 0);
        alpha_bytes_free(out.ptr, out.len);
    }
    return NULL;
}

int main(void) {
    // 1. Happy path: primitives & requires
    int64_t res = 0;
    uint64_t ures = 0;
    assert(alpha_add(40, 2, &res) == alpha_OK && res == 42);
    assert(beta_mul(-7, 6, &res) == beta_OK && res == -42);
    assert(alpha_may_abort(21, 3, &res) == alpha_OK && res == 7);
    assert(alpha_u64_pre(5, &ures) == alpha_OK && ures == 5);
    assert(alpha_div_pre(10, 2, &res) == alpha_OK && res == 10);
    assert(alpha_shift_pre(1, 3, &res) == alpha_OK && res == 1);
    assert(alpha_preserves_pos(7, &res) == alpha_OK && res == 7);

    // 2. Hostile ingress (CP9 Blockers 1-4): NONE may abort/exit(1)!
    assert(alpha_add(1, 2, NULL) == alpha_ERR_NULL_ARG);
    assert(alpha_add(-1, 5, &res) == alpha_ERR_REQUIRES);
    assert(alpha_add(500, 501, &res) == alpha_ERR_REQUIRES);
    assert(alpha_add(INT64_MAX, 1, &res) == alpha_ERR_REQUIRES);
    // Blocker 1: u64 underflow in requires (0 - 1 < 10) & INT64_MIN / -1, and INT64_MIN % -1 == 0!
    assert(alpha_u64_pre(0, &ures) == alpha_ERR_REQUIRES);
    assert(alpha_div_pre(INT64_MIN, -1, &res) == alpha_ERR_REQUIRES);
    assert(alpha_mod_pre(INT64_MIN, -1, &res) == alpha_OK && res == INT64_MIN);
    assert(alpha_mod_pre(10, 0, &res) == alpha_ERR_REQUIRES);
    // Joined leading len conjunct checked BEFORE copying huge slice!
    int64_t dummy_joined = 42;
    alpha_SliceView_i64 sv_joined_huge = { &dummy_joined, ((int64_t)1 << 58) };
    assert(alpha_joined_len_head(sv_joined_huge, &res) == alpha_ERR_REQUIRES);
    alpha_SliceView_i64 sv_joined_ok = { &dummy_joined, 1 };
    assert(alpha_joined_len_head(sv_joined_ok, &res) == alpha_OK && res == 42);
    // Blocker 2: empty slice indexing & out-of-range shift in requires
    alpha_SliceView_i64 sv_empty = { NULL, 0 };
    assert(alpha_head_pos(sv_empty, &res) == alpha_ERR_REQUIRES);
    assert(alpha_shift_pre(1, 99, &res) == alpha_ERR_REQUIRES);
    assert(alpha_shift_pre(1, -1, &res) == alpha_ERR_REQUIRES);
    // preserves check on ingress
    assert(alpha_preserves_pos(0, &res) == alpha_ERR_REQUIRES);
    // Blocker 3: struct invariant with div-by-zero (p.n % p.d == 0 with d = 0)
    alpha_DivPair dp_ok = { 12, 4 };
    assert(alpha_check_divpair(dp_ok, &res) == alpha_OK && res == 12);
    alpha_DivPair dp_zero = { 12, 0 };
    assert(alpha_check_divpair(dp_zero, &res) == alpha_ERR_INVARIANT);
    alpha_DivPair dp_bad = { 13, 4 };
    assert(alpha_check_divpair(dp_bad, &res) == alpha_ERR_INVARIANT);

    // Blocker 4: huge lengths checked BEFORE copy (never OOM-aborts host!)
    int64_t dummy = 1;
    alpha_SliceView_i64 sv_huge_req = { &dummy, ((int64_t)1 << 58) };
    assert(alpha_sum_slice(sv_huge_req, &res) == alpha_ERR_REQUIRES);
    alpha_SliceView_i64 sv_huge_overflow = { &dummy, ((int64_t)1 << 61) };
    assert(alpha_sum_slice(sv_huge_overflow, &res) == alpha_ERR_BAD_LEN);
    const uint8_t ch = 'x';
    alpha_StrView str_huge_req = { &ch, ((int64_t)1 << 60) };
    alpha_Bytes gout = { NULL, 0 };
    assert(alpha_greet(str_huge_req, &gout) == alpha_ERR_REQUIRES);

    // 3. SliceView ingress: happy, empty NULL+0, hostile NULL+len>0, hostile negative len
    int64_t nums[3] = { 10, 20, 30 };
    alpha_SliceView_i64 sv_ok = { nums, 3 };
    assert(alpha_sum_slice(sv_ok, &res) == alpha_OK && res == 60);
    assert(alpha_sum_slice(sv_empty, &res) == alpha_OK && res == 0);

    alpha_SliceView_i64 sv_null = { NULL, 4 };
    assert(alpha_sum_slice(sv_null, &res) == alpha_ERR_NULL_ARG);

    alpha_SliceView_i64 sv_neg = { nums, -1 };
    assert(alpha_sum_slice(sv_neg, &res) == alpha_ERR_BAD_LEN);

    // 4. POD struct with invariant, bool, fieldless enum, [4]i32, and padding-zero check
    alpha_Range r_in;
    memset(&r_in, 0xAA, sizeof(r_in));
    r_in.lo = 3;
    r_in.hi = 9;
    r_in.active = 0;
    r_in.kind = alpha_Kind_High;
    r_in.weights[0] = 1; r_in.weights[1] = 2; r_in.weights[2] = 3; r_in.weights[3] = 4;

    alpha_Range r_out;
    memset(&r_out, 0x55, sizeof(r_out));
    assert(alpha_norm_range(r_in, &r_out) == alpha_OK);
    assert(r_out.lo == 3 && r_out.hi == 9 && r_out.active == 0 && r_out.kind == alpha_Kind_Low);
    assert(r_out.weights[0] == 1 && r_out.weights[3] == 4);

    alpha_Range r_ref;
    memset(&r_ref, 0, sizeof(r_ref));
    r_ref.lo = 3; r_ref.hi = 9; r_ref.active = 0; r_ref.kind = alpha_Kind_Low;
    r_ref.weights[0] = 1; r_ref.weights[1] = 2; r_ref.weights[2] = 3; r_ref.weights[3] = 4;
    assert(memcmp(&r_out, &r_ref, sizeof(alpha_Range)) == 0);

    alpha_Range r_bad_inv = r_in;
    r_bad_inv.lo = 10; r_bad_inv.hi = 2;
    assert(alpha_norm_range(r_bad_inv, &r_out) == alpha_ERR_INVARIANT);

    alpha_Range r_bad_bool = r_in;
    r_bad_bool.active = 2;
    assert(alpha_norm_range(r_bad_bool, &r_out) == alpha_ERR_BAD_BOOL);

    alpha_Range r_bad_enum = r_in;
    r_bad_enum.kind = 99;
    assert(alpha_norm_range(r_bad_enum, &r_out) == alpha_ERR_BAD_ENUM);

    // 5. Owned bytes return from beta + beta_bytes_free (plus empty StrView/Bytes)
    const uint8_t payload[4] = { 'A', 'I', 'O', 'N' };
    beta_SliceView_u8 bv = { payload, 4 };
    beta_Bytes bout = { NULL, 0 };
    assert(beta_echo_bytes(bv, &bout) == beta_OK);
    assert(bout.len == 4 && memcmp(bout.ptr, payload, 4) == 0);
    beta_bytes_free(bout.ptr, bout.len);

    beta_SliceView_u8 bv_empty = { NULL, 0 };
    assert(beta_echo_bytes(bv_empty, &bout) == beta_OK);
    assert(bout.len == 0 && bout.ptr == NULL);
    beta_bytes_free(bout.ptr, bout.len);

    // 6. Concurrent foreign OS threads calling into BOTH archives simultaneously
    pthread_t th[4];
    int64_t ids[4] = { 1, 2, 3, 4 };
    for (int i = 0; i < 4; i++) {
        assert(pthread_create(&th[i], NULL, worker_fn, &ids[i]) == 0);
    }
    for (int i = 0; i < 4; i++) {
        assert(pthread_join(th[i], NULL) == 0);
    }

    // 7. Idempotent shutdown (double-call safe)
    alpha_shutdown();
    alpha_shutdown();
    beta_shutdown();
    beta_shutdown();
    printf("DUAL_ARCHIVE_OK\n");
    return 0;
}
`
	hostCPath := filepath.Join(dir, "host.c")
	hostBin := filepath.Join(dir, "host")
	if err := os.WriteFile(hostCPath, []byte(hostC), 0o644); err != nil {
		t.Fatal(err)
	}

	compileArgs := []string{
		"-std=c11", "-Wall", "-Wextra", "-Werror",
		"-g", "-O1", "-fsanitize=address,undefined", "-fno-sanitize-recover=undefined",
		"-I", dir, hostCPath, alphaArc, betaArc, "-lm", "-lpthread", "-o", hostBin,
	}
	if out, cerr := exec.Command(cc, compileArgs...).CombinedOutput(); cerr != nil {
		t.Fatalf("C11 host dual-archive compile/link failed: %v\n%s", cerr, string(out))
	}
	runOut, runErr := exec.Command(hostBin).CombinedOutput()
	if runErr != nil {
		t.Fatalf("C11 host execution failed: %v\n%s", runErr, string(runOut))
	}
	if !strings.Contains(string(runOut), "DUAL_ARCHIVE_OK") {
		t.Fatalf("unexpected C11 host output: %q", string(runOut))
	}
}

func TestCABISharedAndPythonCtypes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX c-shared test")
	}
	if _, err := findCCompiler(); err != nil {
		t.Skip("no C compiler available")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}

	dir := t.TempDir()
	src := `package pydemo

import "std/strings"

export "C" func py_add(a i64, b i64) i64
    requires a >= 0 && b >= 0 && a + b <= 1000000
{
    return a + b
}

export "C" func py_upper_len(s str) i64
    requires len(s) <= 4096
{
    return len(s)
}

export "C" may_abort func py_tag(s str) str
    requires len(s) <= 256
{
    return "[" + strings.ToUpper(s) + "]"
}
`
	aoPath := filepath.Join(dir, "pydemo.ao")
	if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	ext := ".so"
	if runtime.GOOS == "darwin" {
		ext = ".dylib"
	}
	libPath := filepath.Join(dir, "libpydemo"+ext)

	_, errOut, code := runAionc(t, dir, "build", "--buildmode=c-shared", "-o", libPath, aoPath)
	if code != 0 {
		t.Fatalf("build c-shared failed (code=%d):\n%s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "libpydemo.h")); err != nil {
		t.Fatalf("missing generated header libpydemo.h: %v", err)
	}

	// Verify `aionc audit --json` reports exported C functions and may_abort honestly.
	auditOut, auditErr, auditCode := runAionc(t, dir, "audit", "--json", aoPath)
	if auditCode != 0 {
		t.Fatalf("audit --json failed (code=%d): %s", auditCode, auditErr)
	}
	var rep AuditReport
	if err := json.Unmarshal([]byte(auditOut), &rep); err != nil {
		t.Fatalf("invalid audit JSON: %v\n%s", err, auditOut)
	}
	if len(rep.Exports) != 3 {
		t.Fatalf("expected 3 audit export entries, got %+v", rep.Exports)
	}
	foundMayAbort := false
	for _, ex := range rep.Exports {
		if ex.Name == "py_tag" && ex.MayAbort && ex.ABI == "C" {
			foundMayAbort = true
		}
	}
	if !foundMayAbort {
		t.Fatalf("audit report missing may_abort export py_tag: %+v", rep.Exports)
	}

	pyScript := `
import ctypes, sys

lib = ctypes.CDLL(sys.argv[1])

class StrView(ctypes.Structure):
    _fields_ = [("ptr", ctypes.c_void_p), ("len", ctypes.c_int64)]

class Bytes(ctypes.Structure):
    _fields_ = [("ptr", ctypes.POINTER(ctypes.c_uint8)), ("len", ctypes.c_int64)]

lib.py_add.argtypes = [ctypes.c_int64, ctypes.c_int64, ctypes.POINTER(ctypes.c_int64)]
lib.py_add.restype = ctypes.c_int

lib.py_upper_len.argtypes = [StrView, ctypes.POINTER(ctypes.c_int64)]
lib.py_upper_len.restype = ctypes.c_int

lib.py_tag.argtypes = [StrView, ctypes.POINTER(Bytes)]
lib.py_tag.restype = ctypes.c_int

lib.pydemo_bytes_free.argtypes = [ctypes.POINTER(ctypes.c_uint8), ctypes.c_int64]
lib.pydemo_bytes_free.restype = None

lib.pydemo_shutdown.argtypes = []
lib.pydemo_shutdown.restype = None

out = ctypes.c_int64(0)
assert lib.py_add(19, 23, ctypes.byref(out)) == 0 and out.value == 42
assert lib.py_add(-1, 5, ctypes.byref(out)) == 1  # ERR_REQUIRES
assert lib.py_add(1, 2, None) == 3               # ERR_NULL_ARG

msg = b"aion-cabi"
buf = ctypes.create_string_buffer(msg)
sv = StrView(ctypes.addressof(buf), len(msg))
assert lib.py_upper_len(sv, ctypes.byref(out)) == 0 and out.value == len(msg)

bad_sv = StrView(None, 5)
assert lib.py_upper_len(bad_sv, ctypes.byref(out)) == 3  # ERR_NULL_ARG

neg_sv = StrView(ctypes.addressof(buf), -2)
assert lib.py_upper_len(neg_sv, ctypes.byref(out)) == 6  # ERR_BAD_LEN

bout = Bytes()
assert lib.py_tag(sv, ctypes.byref(bout)) == 0
got = bytes(bout.ptr[:bout.len])
assert got == b"[AION-CABI]", got
lib.pydemo_bytes_free(bout.ptr, bout.len)
lib.pydemo_shutdown()
print("PYTHON_CTYPES_OK")
`
	out, perr := exec.Command(pyBin, "-c", pyScript, libPath).CombinedOutput()
	if perr != nil {
		t.Fatalf("python3 ctypes test failed: %v\n%s", perr, string(out))
	}
	if !strings.Contains(string(out), "PYTHON_CTYPES_OK") {
		t.Fatalf("unexpected python3 output: %q", string(out))
	}
}

func TestCABINegativeCompileRefusals(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantCode string
	}{
		{
			name:     "capability_param",
			src:      "package p\nexport \"C\" func bad(o OS) i64 { return 0 }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "secret_param",
			src:      "package p\nexport \"C\" func bad(@secret k i64) i64 { return 0 }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "secret_return",
			src:      "package p\nexport \"C\" func bad(x i64) @secret i64 { return x }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "secret_struct_field",
			src:      "package p\ntype Cred struct { @secret token i64 }\nexport \"C\" func bad(c Cred) i64 { return 0 }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "generic_struct_param",
			src:      "package p\ntype Pair[T] struct { a T  b T }\nexport \"C\" func bad(x Pair[i64]) i64 { return x.a }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "reserved_libc_export_name",
			src:      "package p\nexport \"C\" func malloc(x i64) i64 { return x }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "reserved_generated_type_name",
			src:      "package p\ntype Status struct { code i64 }\nexport \"C\" func bad(s Status) i64 { return s.code }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "ref_param",
			src:      "package p\ntype Box struct { x i64 }\nexport \"C\" func bad(b Ref[Box]) i64 { return 0 }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "weak_param",
			src:      "package p\ntype Box struct { x i64 }\nexport \"C\" func bad(b Weak[Box]) i64 { return 0 }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "chan_param",
			src:      "package p\nexport \"C\" func bad(c Chan[i64]) i64 { return 0 }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "mutex_param",
			src:      "package p\nexport \"C\" func bad(m Mutex[i64]) i64 { return 0 }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "closure_param",
			src:      "package p\nexport \"C\" func bad(f func(i64) i64) i64 { return 0 }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "interface_param",
			src:      "package p\ntype Reader interface { Read() i64 }\nexport \"C\" func bad(r Reader) i64 { return 0 }\n",
			wantCode: "E215_C_EXPORT_TYPE",
		},
		{
			name:     "generic_export",
			src:      "package p\nexport \"C\" func bad[T](x T) T { return x }\n",
			wantCode: "E001_PARSE_ERROR",
		},
		{
			name:     "non_nopanic_without_may_abort",
			src:      "package p\nexport \"C\" func bad(a i64, b i64) i64 { return a / b }\n",
			wantCode: "E314_NOPANIC_UNPROVEN",
		},
		{
			name:     "non_executable_requires",
			src:      "package p\nghost func ok_val(x i64) bool { return x >= 0 }\nexport \"C\" func bad(x i64) i64\n    requires ok_val(x)\n{ return x }\n",
			wantCode: "E216_C_EXPORT_CONTRACT",
		},
		{
			name:     "non_executable_preserves",
			src:      "package p\nghost func ok_val(x i64) bool { return x >= 0 }\nexport \"C\" func bad(x i64) i64\n    preserves ok_val(x)\n{ return x }\n",
			wantCode: "E216_C_EXPORT_CONTRACT",
		},
		{
			name:     "user_call_in_requires",
			src:      "package p\nfunc helper(x i64) bool { return x > 0 }\nexport \"C\" func bad(x i64) i64\n    requires helper(x)\n{ return x }\n",
			wantCode: "E216_C_EXPORT_CONTRACT",
		},
		{
			name:     "slice_expr_in_requires",
			src:      "package p\nexport \"C\" func bad(s str) i64\n    requires len(s) > 1 && s[1:] != \"x\"\n{ return len(s) }\n",
			wantCode: "E216_C_EXPORT_CONTRACT",
		},
		{
			name:     "str_concat_in_requires",
			src:      "package p\nexport \"C\" func bad(s str) i64\n    requires s + \"!\" != \"\"\n{ return len(s) }\n",
			wantCode: "E216_C_EXPORT_CONTRACT",
		},
		{
			name:     "slice_expr_in_preserves",
			src:      "package p\nexport \"C\" may_abort func bad(xs []i64) i64\n    preserves len(xs[0:]) >= 0\n{ return len(xs) }\n",
			wantCode: "E216_C_EXPORT_CONTRACT",
		},
		{
			name:     "str_concat_in_preserves",
			src:      "package p\nexport \"C\" may_abort func bad(s str) i64\n    preserves s + \"x\" != \"\"\n{ return len(s) }\n",
			wantCode: "E216_C_EXPORT_CONTRACT",
		},
		{
			name:     "slice_expr_in_struct_invariant",
			src:      "package p\ntype Arr struct { a [4]i32 } invariant (x) len(x.a[0:2]) == 2\nexport \"C\" func bad(x Arr) i64 { return 0 }\n",
			wantCode: "E106_IMPURE_EFFECT",
		},
		{
			name:     "str_concat_in_struct_invariant",
			src:      "package p\ntype Tag struct { n i64 } invariant (x) \"a\" + \"b\" == \"ab\"\nexport \"C\" func bad(x Tag) i64 { return x.n }\n",
			wantCode: "E216_C_EXPORT_CONTRACT",
		},
		{
			name:     "struct_lit_in_requires",
			src:      "package p\ntype Box struct { n i64  xs []i64 }\nexport \"C\" func bad(x i64) i64\n    requires len((Box{n: x}).xs) == 0\n{ return x }\n",
			wantCode: "E216_C_EXPORT_CONTRACT",
		},
		{
			name:     "struct_lit_in_preserves",
			src:      "package p\ntype Box struct { n i64  xs []i64 }\nexport \"C\" may_abort func bad(x i64) i64\n    preserves len((Box{n: x}).xs) == 0\n{ return x }\n",
			wantCode: "E216_C_EXPORT_CONTRACT",
		},
		{
			name:     "struct_lit_in_struct_invariant",
			src:      "package p\ntype Inner struct { n i64 }\ntype Outer struct { n i64 } invariant (o) (Inner{n: o.n}).n >= 0\nexport \"C\" func bad(o Outer) i64 { return o.n }\n",
			wantCode: "E216_C_EXPORT_CONTRACT",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "bad.ao")
			if err := os.WriteFile(p, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			_, errOut, code := runAionc(t, dir, "check", p)
			if code == 0 {
				t.Fatalf("expected compile failure %s, but check succeeded", tc.wantCode)
			}
			if !strings.Contains(errOut, tc.wantCode) {
				t.Fatalf("expected error code %s, got:\n%s", tc.wantCode, errOut)
			}
		})
	}

	t.Run("emit_gno_refuses_export_c", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "ok.ao")
		src := "package p\nexport \"C\" func add(a i64, b i64) i64 requires a >= 0 && b >= 0 && a + b <= 100 { return a + b }\n"
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		_, errOut, code := runAionc(t, dir, "emit-gno", p)
		if code == 0 || !strings.Contains(errOut, "export") {
			t.Fatalf("expected emit-gno to refuse export \"C\", got code=%d err=%s", code, errOut)
		}
	})

	t.Run("emit_c_freestanding_refuses_export_c", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "ok.ao")
		src := "package p\nexport \"C\" func add(a i64, b i64) i64 requires a >= 0 && b >= 0 && a + b <= 100 { return a + b }\nfunc main() i64 { return 0 }\n"
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		_, errOut, code := runAionc(t, dir, "emit-c", "--freestanding", p)
		if code == 0 || !strings.Contains(errOut, "export") {
			t.Fatalf("expected emit-c --freestanding to refuse export \"C\", got code=%d err=%s", code, errOut)
		}
	})

	t.Run("c_archive_refuses_c_src", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "ok.ao")
		extra := filepath.Join(dir, "extra.c")
		src := "package p\nexport \"C\" func add(a i64, b i64) i64 requires a >= 0 && b >= 0 && a + b <= 100 { return a + b }\n"
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(extra, []byte("int helper(void) { return 1; }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, errOut, code := runAionc(t, dir, "build", "--buildmode=c-archive", "--c-src", extra, "-o", filepath.Join(dir, "libx.a"), p)
		if code == 0 || !strings.Contains(errOut, "--c-src") {
			t.Fatalf("expected c-archive to refuse --c-src, got code=%d err=%s", code, errOut)
		}
	})

	t.Run("buildmode_without_exports", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "noexp.ao")
		src := "package p\nfunc helper(x i64) i64 { return x }\n"
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		_, errOut, code := runAionc(t, dir, "build", "--buildmode=c-archive", "-o", filepath.Join(dir, "libx.a"), p)
		if code == 0 || !strings.Contains(errOut, "E217_C_EXPORT_NONE") {
			t.Fatalf("expected E217_C_EXPORT_NONE, got code=%d err=%s", code, errOut)
		}
	})
}
