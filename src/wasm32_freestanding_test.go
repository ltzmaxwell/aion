package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestWasm32FreestandingEndToEnd builds a pure verified Aion package via the
// `aionc emit-c --freestanding --no-main` CLI, enforces a strict `#include`
// allowlist (zero libc/POSIX headers), executes a native C11 harness proving
// exact results and live-allocation accounting, compiles a wasm32 relocatable
// object with strict undefined-symbol allowlist verification (when wasm32 clang
// is available), links a standalone `.wasm` module (when `wasm-ld` is present),
// and executes it live in Node.js (when `node` is present).
func TestWasm32FreestandingEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	exeSuffix := ""
	if runtime.GOOS == "windows" {
		exeSuffix = ".exe"
	}
	aioncBin := filepath.Join(tmp, "aionc"+exeSuffix)
	if out, err := exec.Command("go", "build", "-o", aioncBin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build aionc failed: %v\n%s", err, string(out))
	}

	progPath := filepath.Join(tmp, "vault.ao")
	src := `package main

type Vault struct {
    Balance i64
    Ops     i64
} invariant (v) v.Balance >= 0 && v.Ops >= 0

func apply_deltas(v Vault, deltas []i64) Vault
    requires v.Balance >= 0 && v.Balance <= 1000000
    requires v.Ops >= 0 && v.Ops <= 1000000
    requires len(deltas) <= 1000
    ensures result.Balance >= 0
{
    var bal i64 = v.Balance
    var ops i64 = v.Ops
    var i i64 = 0
    for i < len(deltas)
        invariant i >= 0
        invariant bal >= 0
        invariant ops >= 0
    {
        d := deltas[i]
        if d > 0 && d <= 1000 && bal <= 1000000000 {
            bal = bal + d
        } else if d < 0 && d >= -1000 && bal + d >= 0 {
            bal = bal + d
        }
        if ops < 1000000000 {
            ops = ops + 1
        }
        i++
    }
    return Vault{Balance: bal, Ops: ops}
}

func run_vault(initial i64) i64
    requires initial >= 0 && initial <= 1000000
{
    v := Vault{Balance: initial, Ops: 0}
    var ds []i64 = []i64{50, -20, 100, -5000, 7}
    out := apply_deltas(v, ds)
    return out.Balance * 100 + out.Ops
}

func main() i64 {
    return run_vault(100)
}
`
	if err := os.WriteFile(progPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Emit freestanding C via `aionc emit-c --freestanding --no-main` (stdout only via Output()).
	emitCmd := exec.Command(aioncBin, "emit-c", "--freestanding", "--no-main", progPath)
	cOut, err := emitCmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("aionc emit-c --freestanding --no-main failed: %v\n%s", err, stderr)
	}
	csrc := string(cOut)
	if strings.Contains(csrc, "int main(int argc") {
		t.Fatalf("freestanding --no-main C output must not contain host main()")
	}
	// Strict freestanding `#include <...>` allowlist (ISO C11 freestanding headers only).
	allowedHeaders := map[string]bool{
		"<stdint.h>":  true,
		"<stddef.h>":  true,
		"<stdbool.h>": true,
		"<limits.h>":  true,
		"<stdalign.h>": true,
		"<stdarg.h>":  true,
	}
	for _, line := range strings.Split(csrc, "\n") {
		tr := strings.TrimSpace(line)
		if !strings.HasPrefix(tr, "#include") {
			continue
		}
		inc := strings.TrimSpace(strings.TrimPrefix(tr, "#include"))
		if !allowedHeaders[inc] {
			t.Fatalf("freestanding C output contains non-freestanding include %q (line: %s)", inc, tr)
		}
	}

	genPath := filepath.Join(tmp, "vault_gen.c")
	if err := os.WriteFile(genPath, cOut, 0o644); err != nil {
		t.Fatal(err)
	}

	// Expected: 100 + 50 - 20 + 100 + (skip -5000) + 7 = 237; ops = 5 => 237 * 100 + 5 = 23705.
	// 2. Compile & execute via native C11 host harness, also verifying aion_live_allocs rises > 0 and drops back to 0.
	nativeHarness := `#include "vault_gen.c"
int main(void) {
    AionSliceI64 probe = AionSliceI64_new(4);
    if (aion_live_allocs <= 0) return 13;
    AionSliceI64_dec(probe);
    if (aion_live_allocs != 0) return 14;
    int64_t r1 = aion_main();
    if (r1 != 23705) return 10;
    int64_t r2 = aion_fn_run_vault(0);
    if (r2 != 13705) return 11;
    if (aion_live_allocs != 0) return 12;
    return 0;
}
`
	nativeHarnessPath := filepath.Join(tmp, "native_harness.c")
	if err := os.WriteFile(nativeHarnessPath, []byte(nativeHarness), 0o644); err != nil {
		t.Fatal(err)
	}
	cc, err := findCCompiler()
	if err != nil {
		t.Skipf("no C compiler available: %v", err)
	}
	nativeBin := filepath.Join(tmp, "native_vault"+exeSuffix)
	if out, err := exec.Command(cc, "-O2", "-std=c11", "-Wno-parentheses-equality", "-Wno-unused-function", nativeHarnessPath, "-o", nativeBin).CombinedOutput(); err != nil {
		t.Fatalf("native compile of freestanding C failed: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(nativeBin).CombinedOutput(); err != nil {
		t.Fatalf("native execution of freestanding C failed: %v\n%s", err, string(out))
	}

	// 3. Probe for a wasm32-capable clang using a TRIVIAL C file first, so real errors in vault_gen.c are ALWAYS fatal!
	trivialPath := filepath.Join(tmp, "trivial_probe.c")
	if err := os.WriteFile(trivialPath, []byte("int probe(void) { return 42; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	candidates := []string{"/opt/homebrew/opt/llvm/bin/clang"}
	if p, err := exec.LookPath("clang"); err == nil {
		candidates = append(candidates, p)
	}
	if p, err := exec.LookPath(cc); err == nil {
		candidates = append(candidates, p)
	}

	requireWasm := os.Getenv("AION_REQUIRE_WASM") == "1"

	var wasmClang string
	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		if _, serr := os.Stat(cand); serr != nil {
			continue
		}
		pObj := filepath.Join(tmp, "trivial.wasm.o")
		if err := exec.Command(cand, "--target=wasm32", "-O2", "-std=c11", "-ffreestanding", "-c", trivialPath, "-o", pObj).Run(); err == nil {
			wasmClang = cand
			break
		}
	}
	if wasmClang == "" {
		if requireWasm {
			t.Fatalf("AION_REQUIRE_WASM=1 but no wasm32-capable clang found")
		}
		t.Logf("skipping wasm32 object/module checks: no wasm32-capable clang found")
		return
	}

	wasmHarness := `#include "vault_gen.c"
#if defined(__wasm__)
// Minimal freestanding 128-bit multiply helper for wasm32 without compiler-rt.
__int128 __multi3(__int128 a, __int128 b) {
    uint64_t a_lo = (uint64_t)a, a_hi = (uint64_t)((unsigned __int128)a >> 64);
    uint64_t b_lo = (uint64_t)b, b_hi = (uint64_t)((unsigned __int128)b >> 64);
    uint64_t a0 = a_lo & 0xFFFFFFFFULL, a1 = a_lo >> 32;
    uint64_t b0 = b_lo & 0xFFFFFFFFULL, b1 = b_lo >> 32;
    uint64_t p00 = a0 * b0, p01 = a0 * b1, p10 = a1 * b0, p11 = a1 * b1;
    uint64_t mid = (p00 >> 32) + (p01 & 0xFFFFFFFFULL) + (p10 & 0xFFFFFFFFULL);
    uint64_t lo = (p00 & 0xFFFFFFFFULL) | (mid << 32);
    uint64_t hi = p11 + (p01 >> 32) + (p10 >> 32) + (mid >> 32) + a_lo * b_hi + a_hi * b_lo;
    return (__int128)(((unsigned __int128)hi << 64) | lo);
}
#endif
__attribute__((export_name("run_main")))
int64_t wasm_run_main(void) {
    return aion_main();
}
__attribute__((export_name("run_vault_init")))
int64_t wasm_run_vault_init(int64_t initial) {
    return aion_fn_run_vault(initial);
}
__attribute__((export_name("live_allocs")))
int64_t wasm_live_allocs(void) {
    return aion_live_allocs;
}
`
	wasmHarnessPath := filepath.Join(tmp, "wasm_harness.c")
	if err := os.WriteFile(wasmHarnessPath, []byte(wasmHarness), 0o644); err != nil {
		t.Fatal(err)
	}

	// Real compile of freestanding Aion C to wasm32 object is FATAL on any error!
	wasmObj := filepath.Join(tmp, "vault.wasm.o")
	if out, err := exec.Command(wasmClang, "--target=wasm32", "-O2", "-std=c11", "-ffreestanding",
		"-Wno-parentheses-equality", "-Wno-unused-function", "-c", wasmHarnessPath, "-o", wasmObj).CombinedOutput(); err != nil {
		t.Fatalf("wasm32 freestanding compile of vault_gen.c failed via %s: %v\n%s", wasmClang, err, string(out))
	}
	objBytes, err := os.ReadFile(wasmObj)
	if err != nil || len(objBytes) < 64 || string(objBytes[:4]) != "\x00asm" {
		t.Fatalf("invalid wasm32 object file (err=%v, len=%d)", err, len(objBytes))
	}

	// Strict undefined-symbol allowlist check when llvm-nm is available.
	nmBin := filepath.Join(filepath.Dir(wasmClang), "llvm-nm")
	if _, err := os.Stat(nmBin); err != nil {
		nmBin, _ = exec.LookPath("llvm-nm")
	}
	if nmBin != "" {
		nmOut, nmErr := exec.Command(nmBin, "-u", wasmObj).CombinedOutput()
		if nmErr != nil {
			t.Fatalf("llvm-nm -u failed on %s: %v\n%s", wasmObj, nmErr, string(nmOut))
		}
		// Only standard wasm32 ABI globals are allowed as undefined symbols.
		allowedUndef := map[string]bool{
			"__linear_memory":           true,
			"__indirect_function_table": true,
			"__stack_pointer":           true,
		}
		for _, line := range strings.Split(string(nmOut), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			sym := fields[len(fields)-1]
			if !allowedUndef[sym] {
				t.Fatalf("wasm32 freestanding object has unexpected undefined symbol %q:\n%s", sym, string(nmOut))
			}
		}
		t.Logf("verified wasm32 object (%d bytes) has zero external host/libc symbols", len(objBytes))
	}

	// 4. Locate `wasm-ld` UP FRONT before linking so real linker errors are ALWAYS fatal!
	wasmLD := filepath.Join(filepath.Dir(wasmClang), "wasm-ld")
	if _, err := os.Stat(wasmLD); err != nil {
		wasmLD, _ = exec.LookPath("wasm-ld")
	}
	if wasmLD == "" {
		if requireWasm {
			t.Fatalf("AION_REQUIRE_WASM=1 but wasm-ld not installed (checked alongside %s and PATH)", wasmClang)
		}
		t.Logf("wasm32 object verified via %s; skipping final .wasm link (wasm-ld not installed)", wasmClang)
		return
	}

	wasmPath := filepath.Join(tmp, "vault.wasm")
	linkCmd := exec.Command(wasmLD, "--no-entry", "--export-dynamic", wasmObj, "-o", wasmPath)
	if linkOut, linkErr := linkCmd.CombinedOutput(); linkErr != nil {
		t.Fatalf("wasm-ld freestanding link failed: %v\n%s", linkErr, string(linkOut))
	}
	wasmBytes, err := os.ReadFile(wasmPath)
	if err != nil || len(wasmBytes) < 64 || string(wasmBytes[:4]) != "\x00asm" {
		t.Fatalf("invalid .wasm module (err=%v, len=%d)", err, len(wasmBytes))
	}
	t.Logf("built standalone freestanding wasm32 module (%d bytes)", len(wasmBytes))

	// 5. Execute the linked `.wasm` module live in Node.js WebAssembly runtime (zero imports!) when node is installed.
	nodePath, err := exec.LookPath("node")
	if err != nil {
		if requireWasm {
			t.Fatalf("AION_REQUIRE_WASM=1 but node not installed: %v", err)
		}
		t.Logf("skipping live WebAssembly execution: node not installed")
		return
	}
	js := `
const fs = require('fs');
const bytes = fs.readFileSync(process.argv[1]);
WebAssembly.instantiate(bytes, {}).then(({ instance }) => {
    const e = instance.exports;
    const r1 = e.run_main();
    if (r1 !== 23705n) {
        console.error('unexpected run_main:', r1);
        process.exit(1);
    }
    const r2 = e.run_vault_init(0n);
    if (r2 !== 13705n) {
        console.error('unexpected run_vault_init(0):', r2);
        process.exit(2);
    }
    const leaks = e.live_allocs();
    if (leaks !== 0n) {
        console.error('wasm leaks:', leaks);
        process.exit(3);
    }
    console.log('WASM32_EXEC_OK', r1.toString(), r2.toString(), 'leaks=' + leaks.toString());
}).catch(err => {
    console.error(err);
    process.exit(4);
});
`
	out, err := exec.Command(nodePath, "-e", js, wasmPath).CombinedOutput()
	if err != nil {
		t.Fatalf("Node.js WebAssembly execution failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "WASM32_EXEC_OK 23705 13705 leaks=0") {
		t.Fatalf("unexpected WebAssembly output:\n%s", string(out))
	}
	t.Logf("live WebAssembly execution verified: %s", strings.TrimSpace(string(out)))
}
