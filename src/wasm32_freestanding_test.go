package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestWasm32FreestandingEndToEnd builds a pure verified Aion package via the
// `aionc emit-c --freestanding --no-main` CLI, verifies zero libc/POSIX headers,
// compiles & links a standalone `.wasm` module with `clang --target=wasm32 -nostdlib`
// (when wasm32 LLVM + wasm-ld are installed), and executes the exported WebAssembly
// functions live in Node.js (when `node` is installed), asserting exact outputs and
// zero Perceus leaks (`aion_live_allocs == 0`). Also always executes a native C11
// harness so every CI runner exercises the generated freestanding C end-to-end.
func TestWasm32FreestandingEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	aioncBin := filepath.Join(tmp, "aionc")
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

	// 1. Emit freestanding C via `aionc emit-c --freestanding --no-main` CLI.
	cOut, err := exec.Command(aioncBin, "emit-c", "--freestanding", "--no-main", progPath).CombinedOutput()
	if err != nil {
		t.Fatalf("aionc emit-c --freestanding --no-main failed: %v\n%s", err, string(cOut))
	}
	csrc := string(cOut)
	for _, forbidden := range []string{
		"#include <stdio.h>",
		"#include <stdlib.h>",
		"#include <pthread.h>",
		"#include <unistd.h>",
		"#include <sys/",
		"int main(int argc",
	} {
		if strings.Contains(csrc, forbidden) {
			t.Fatalf("freestanding C output unexpectedly contains %q", forbidden)
		}
	}

	genPath := filepath.Join(tmp, "vault_gen.c")
	if err := os.WriteFile(genPath, cOut, 0o644); err != nil {
		t.Fatal(err)
	}

	// Expected: 100 + 50 - 20 + 100 + (skip -5000) + 7 = 237; ops = 5 => 237 * 100 + 5 = 23705.
	// 2. Always compile & execute via native C11 host harness to verify exact result + 0 Perceus leaks.
	nativeHarness := `#include "vault_gen.c"
int main(void) {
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
	nativeBin := filepath.Join(tmp, "native_vault")
	if out, err := exec.Command(cc, "-O2", "-std=c11", "-Wno-parentheses-equality", "-Wno-unused-function", nativeHarnessPath, "-o", nativeBin).CombinedOutput(); err != nil {
		t.Fatalf("native compile of freestanding C failed: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(nativeBin).CombinedOutput(); err != nil {
		t.Fatalf("native execution of freestanding C failed: %v\n%s", err, string(out))
	}

	// 3. Compile & link a standalone freestanding `.wasm` binary when a wasm32-capable clang + lld are available.
	wasmHarness := `#include "vault_gen.c"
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

	var wasmClang string
	var probeObj string
	for _, cand := range []string{"/opt/homebrew/opt/llvm/bin/clang", cc} {
		if _, serr := os.Stat(cand); serr != nil {
			continue
		}
		pObj := filepath.Join(tmp, "probe.wasm.o")
		if err := exec.Command(cand, "--target=wasm32", "-O2", "-std=c11", "-ffreestanding",
			"-Wno-parentheses-equality", "-Wno-unused-function", "-c", wasmHarnessPath, "-o", pObj).Run(); err == nil {
			wasmClang = cand
			probeObj = pObj
			break
		}
	}
	if wasmClang == "" {
		t.Logf("skipping wasm32 binary link/exec: no wasm32-capable clang found")
		return
	}

	// Verify the compiled wasm32 relocatable object starts with the WebAssembly magic header
	// and has ZERO undefined libc/POSIX symbols when llvm-nm is available.
	objBytes, err := os.ReadFile(probeObj)
	if err != nil || len(objBytes) < 64 || string(objBytes[:4]) != "\x00asm" {
		t.Fatalf("invalid wasm32 object file (err=%v, len=%d)", err, len(objBytes))
	}
	if nmBin := filepath.Join(filepath.Dir(wasmClang), "llvm-nm"); func() bool { _, e := os.Stat(nmBin); return e == nil }() {
		nmOut, nmErr := exec.Command(nmBin, "-u", probeObj).CombinedOutput()
		if nmErr == nil {
			for _, badSym := range []string{"printf", "malloc", "free", "pthread_", "open", "read", "write", "exit", "abort"} {
				for _, line := range strings.Split(string(nmOut), "\n") {
					fields := strings.Fields(line)
					if len(fields) >= 2 && (fields[1] == badSym || strings.HasPrefix(fields[1], badSym)) {
						t.Fatalf("wasm32 freestanding object has forbidden undefined host symbol %q:\n%s", fields[1], string(nmOut))
					}
				}
			}
			t.Logf("verified wasm32 object (%d bytes) has zero libc/POSIX undefined symbols", len(objBytes))
		}
	}

	wasmPath := filepath.Join(tmp, "vault.wasm")
	linkArgs := []string{
		"--target=wasm32", "-O2", "-std=c11", "-ffreestanding", "-nostdlib",
		"-Wno-parentheses-equality", "-Wno-unused-function",
		"-Wl,--no-entry", "-Wl,--export-dynamic",
		wasmHarnessPath, "-o", wasmPath,
	}
	linkOut, linkErr := exec.Command(wasmClang, linkArgs...).CombinedOutput()
	if linkErr != nil {
		// On Linux/macOS without lld (`wasm-ld`), object compilation already succeeded above.
		if strings.Contains(string(linkOut), "unable to execute command") || strings.Contains(string(linkOut), "wasm-ld") {
			t.Logf("wasm32 object verified via %s, skipping final .wasm link (wasm-ld unavailable): %s", wasmClang, strings.TrimSpace(string(linkOut)))
			return
		}
		t.Fatalf("wasm32 freestanding link failed via %s: %v\n%s", wasmClang, linkErr, string(linkOut))
	}

	// Verify `.wasm` magic header (`\0asm\x01\x00\x00\x00`).
	wasmBytes, err := os.ReadFile(wasmPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(wasmBytes) < 64 || string(wasmBytes[:4]) != "\x00asm" {
		t.Fatalf("invalid .wasm output (len=%d)", len(wasmBytes))
	}
	t.Logf("built standalone freestanding wasm32 module via %s (%d bytes)", wasmClang, len(wasmBytes))

	// 4. Execute the compiled `.wasm` module live in Node.js WebAssembly runtime if installed!
	nodePath, err := exec.LookPath("node")
	if err != nil {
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
