package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func nnPackages(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs("../packages")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// Every gradient must match finite differences, also when some or all rows of
// a batch carry no label.
func TestNNGradients(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("testdata/nn_gradcheck.ao")
	if err != nil {
		t.Fatal(err)
	}
	dir := writeTree(t, map[string]string{"gc.ao": strings.ReplaceAll(string(src), "PACKAGES", nnPackages(t))})
	so, se, code := runAionc(t, dir, "run", "gc.ao")
	if code != 0 || !strings.Contains(so, "case 20 ") || !strings.HasSuffix(strings.TrimSpace(so), "total bad=0") {
		t.Fatalf("rc=%d\n%s%s", code, so, se)
	}
}

// A shape that does not fit stops the program with both shapes in the message.
func TestNNShapeErrors(t *testing.T) {
	cases := []struct{ name, stmt, want string }{
		{"add swapped", `_ = nn.add(mut t, c(mut t, 2, 3), c(mut t, 3, 2))`, "add: shape mismatch: a is [2, 3], b is [3, 2]"},
		{"add fewer rows", `_ = nn.add(mut t, c(mut t, 1, 2), c(mut t, 2, 2))`, "a is [1, 2], b is [2, 2]"},
		{"mul", `_ = nn.mul(mut t, c(mut t, 4, 1), c(mut t, 2, 2))`, "mul: shape mismatch: a is [4, 1], b is [2, 2]"},
		{"linear", `_ = nn.linear_op(mut t, gpu, c(mut t, 2, 2), c(mut t, 2, 5))`, "x is [2, 2], W is [2, 5]"},
		{"long gamma", `_ = nn.rms_norm_op(mut t, c(mut t, 1, 2), c(mut t, 1, 5), 0.001)`, "gamma is [1, 5]"},
		{"bias", `_ = nn.bias_add(mut t, c(mut t, 2, 4), c(mut t, 2, 4))`, "bias_add: shape mismatch: b is [2, 4]"},
		{"long target", `_ = nn.mse_loss(mut t, c(mut t, 1, 2), full(9))`, "pred is [1, 2], target has 9 values"},
		{"few labels", `_ = nn.cross_entropy(mut t, c(mut t, 3, 2), make([]i64, 2))`, "target_ids is [2, 1]"},
		{"attention", `_ = nn.causal_attn(mut t, gpu, c(mut t, 2, 8), c(mut t, 2, 4), c(mut t, 2, 2), 1, 2, 4, 2, 2)`, "v is [2, 2]"},
		{"data", `_ = nn.const_tensor(mut t, 2, 2, full(3))`, "data has shape [2, 2] but 3 values"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"m.ao": `package main
import "` + nnPackages(t) + `/nn"
func full(n i64) []f32 { return make([]f32, n) }
func c(mut t Tape, r i64, k i64) i64 { return nn.const_tensor(mut t, r, k, full(r * k)) }
func main(os OS) {
	gpu := os.gpu()
	_ = gpu.is_available()
	var t Tape = nn.new_tape()
	` + tc.stmt + `
	io := os.io()
	io.println("no error")
}
`})
			so, se, code := runAionc(t, dir, "run", "m.ao")
			if code == 0 || !strings.Contains(so+se, tc.want) {
				t.Fatalf("rc=%d, want %q in\n%s%s", code, tc.want, so, se)
			}
		})
	}
}

// Head counts that do not divide are refused by the contract when they are
// known, and by the runtime when they are not.
func TestAttentionHeadCountsMustDivide(t *testing.T) {
	t.Parallel()
	prog := func(call string) string {
		return `package main
import "` + nnPackages(t) + `/nn"
func z(n i64) []f32 { return make([]f32, n) }
func raw(gpu GPU, nh i64, nkv i64) i64 {
	return gpu.causal_attn_fwd(z(64), z(64), z(64), z(64), z(64), 1, 2, nh, nkv, 2)
}
func main(os OS) {
	gpu := os.gpu()
	var t Tape = nn.new_tape()
	` + call + `
}
`
	}
	cases := []struct{ name, call, want string }{
		{"contract", `q := nn.const_tensor(mut t, 2, 6, z(12))
	k := nn.const_tensor(mut t, 2, 4, z(8))
	_ = nn.causal_attn(mut t, gpu, q, k, k, 1, 2, 3, 2, 2)`, "E301_CONTRACT_VIOLATION"},
		{"runtime", `_ = raw(gpu, 3, 2)
	_ = t`, "n_heads"},
		{"valid", `_ = raw(gpu, 4, 2)
	_ = t`, ""},
	}
	for _, tc := range cases {
		dir := writeTree(t, map[string]string{"m.ao": prog(tc.call)})
		so, se, code := runAionc(t, dir, "run", "m.ao")
		if (code == 0) != (tc.want == "") || !strings.Contains(so+se, tc.want) {
			t.Fatalf("%s: rc=%d, want %q in\n%s%s", tc.name, code, tc.want, so, se)
		}
	}
}
