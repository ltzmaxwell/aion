package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func compileCheckPureForFreestanding(t *testing.T, src string) *File {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "pure.ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(p, nil)
	if err != nil {
		t.Fatalf("loadUnit error: %v", err)
	}
	if diag != nil {
		t.Fatalf("loadUnit failed: %s", diag.Message)
	}
	f := u.File
	if cdiag := checkAndLower(f); cdiag != nil {
		t.Fatalf("checkAndLower failed: %s", cdiag.Message)
	}
	if _, pdiag := proveFile(f); pdiag != nil {
		t.Fatalf("proveFile failed: %s", pdiag.Message)
	}
	return f
}

func TestFreestandingCEmitPureLedgerAndWasm32Compile(t *testing.T) {
	src := `package main

func transfer_sum(mut bals []i64, s i64, d i64, amt i64) i64
	requires len(bals) >= 2
	requires s >= 0 && s < len(bals) && d >= 0 && d < len(bals) && s != d
	requires amt > 0 && amt <= 1000000
	requires bals[s] >= amt && bals[s] <= 1000000 && bals[d] >= 0 && bals[d] <= 1000000 - amt
	ensures result == bals[s] + bals[d]
{
	bals[s] = bals[s] - amt
	bals[d] = bals[d] + amt
	return bals[s] + bals[d]
}

func main() i64 {
	var xs []i64 = make([]i64, 2)
	xs[0] = 500
	xs[1] = 300
	return transfer_sum(mut xs, 0, 1, 125)
}
`
	f := compileCheckPureForFreestanding(t, src)
	csrc, err := genCFreestanding(f, true)
	if err != nil {
		t.Fatalf("genCFreestanding failed: %v", err)
	}

	// 1. Verify ZERO POSIX or libc headers are included in freestanding mode.
	for _, forbidden := range []string{
		"#include <pthread.h>",
		"#include <sys/",
		"#include <unistd.h>",
		"#include <stdio.h>",
		"#include <stdlib.h>",
		"#include <math.h>",
		"#include <poll.h>",
		"int main(int argc",
	} {
		if strings.Contains(csrc, forbidden) {
			t.Fatalf("freestanding C output must NOT contain %q", forbidden)
		}
	}

	// 2. Compile and execute a standalone native C harness exercising the freestanding static heap & 0 leaks.
	dir := t.TempDir()
	genPath := filepath.Join(dir, "gen.c")
	if err := os.WriteFile(genPath, []byte(csrc), 0o644); err != nil {
		t.Fatal(err)
	}
	harness := `#include "gen.c"
int main(void) {
    int64_t r = aion_main();
    if (r != 800) return 11;
    if (aion_live_allocs != 0) return 12;
    return 0;
}
`
	harnessPath := filepath.Join(dir, "harness.c")
	if err := os.WriteFile(harnessPath, []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	cc, err := findCCompiler()
	if err != nil {
		t.Skipf("no C compiler available: %v", err)
	}
	binPath := filepath.Join(dir, "fs_test")
	if out, err := exec.Command(cc, "-O2", "-std=c11", "-Wno-parentheses-equality", "-Wno-unused-function", harnessPath, "-o", binPath).CombinedOutput(); err != nil {
		t.Fatalf("native compile of freestanding C failed: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(binPath).CombinedOutput(); err != nil {
		t.Fatalf("native execution of freestanding C failed: %v\n%s", err, string(out))
	}

	// 3. If a wasm32-capable clang is available (e.g. Homebrew LLVM or Linux clang), verify true freestanding wasm32 compilation!
	wasmHarness := `#include "gen.c"
__attribute__((export_name("run")))
int64_t wasm_run(void) {
    return aion_main();
}
`
	wasmHarnessPath := filepath.Join(dir, "wasm_harness.c")
	if err := os.WriteFile(wasmHarnessPath, []byte(wasmHarness), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, cand := range []string{"/opt/homebrew/opt/llvm/bin/clang", cc} {
		if _, err := os.Stat(cand); err != nil {
			continue
		}
		wasmObj := filepath.Join(dir, "pure.wasm.o")
		cmd := exec.Command(cand, "--target=wasm32", "-O2", "-std=c11", "-ffreestanding", "-Wno-parentheses-equality", "-Wno-unused-function", "-c", wasmHarnessPath, "-o", wasmObj)
		if out, err := cmd.CombinedOutput(); err == nil {
			if st, serr := os.Stat(wasmObj); serr != nil || st.Size() < 512 {
				t.Fatalf("wasm32 object missing or suspiciously small: %v", st)
			} else {
				t.Logf("verified true wasm32 freestanding object build via %s (%d bytes)", cand, st.Size())
			}
			break
		} else if cand == "/opt/homebrew/opt/llvm/bin/clang" {
			t.Fatalf("wasm32 freestanding compile failed with %s: %v\n%s", cand, err, string(out))
		}
	}
}

func TestFreestandingCEmitRefusesImpurePrograms(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "refuses_OS_capability",
			src: `package main
func main(o OS) i64 {
	_ = o
	return 0
}
`,
			want: "zero capabilities",
		},
		{
			name: "refuses_ambient_print",
			src: `package main
func main() i64 {
	print_str("hi\n")
	return 0
}
`,
			want: "ambient impure",
		},
		{
			name: "refuses_extern_c",
			src: `package main
extern "C" func puts(s str) i64
func main() i64 {
	return puts("hi")
}
`,
			want: "forbids extern",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := compileCheckPureForFreestanding(t, tc.src)
			if _, err := genCFreestanding(f, true); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}
