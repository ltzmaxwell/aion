//go:build linux || darwin

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// Sizes near the i64 limit stop with a message; they never overflow on the way to the length test.
func TestGPUBlockSizesDoNotOverflow(t *testing.T) {
	wrapper, err := filepath.Abs("../scripts/cc_san.sh")
	if err != nil {
		t.Fatal(err)
	}
	toolsAionc(t) // build the compiler itself without the sanitizer
	t.Setenv("CC", wrapper)
	t.Setenv("ASAN_OPTIONS", "detect_leaks=0")
	const huge = "9223372036854775776"
	for _, call := range []string{"gpu.matvec_q8_0(1, " + huge + ", x, q)", "gpu.matvec_q4_0(1, " + huge + ", x, q)", "gpu.matmul_q8_0(1, 1, " + huge + ", x, q)"} {
		src := "package main\nfunc main(os OS) i64 {\n    gpu := os.gpu()\n    x := make([]f32, 32)\n    q := make([]u8, 34)\n    r := " + call + "\n    return len(r)\n}\n"
		_, errOut, code := runAionc(t, writeTree(t, map[string]string{"a.ao": src}), "run", "a.ao")
		if code == 0 || strings.Contains(errOut, "runtime error") || !strings.Contains(errOut, "sizes too large") {
			t.Errorf("%s: rc=%d\n%s", call, code, errOut)
		}
	}
}
