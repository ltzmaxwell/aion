package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBitsDivRemStops verifies std/math/bits Div32/Div64/Rem32/Rem64 succeed on
// valid inputs and stop at runtime on division by zero or quotient overflow.
func TestBitsDivRemStops(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		call     string
		wantStop bool
	}{
		{"valid_calls", "q32, r32 := bits.Div32(u32(1), u32(0), u32(2))\n    assert(q32 == u32(2147483648) && r32 == u32(0), \"ok32\")\n    q64, r64 := bits.Div64(u64(1), u64(0), u64(2))\n    assert(q64 == u64(9223372036854775808) && r64 == u64(0), \"ok64\")\n    assert(bits.Rem32(u32(1), u32(3), u32(2)) == u32(1), \"rem32\")\n    assert(bits.Rem64(u64(1), u64(3), u64(2)) == u64(1), \"rem64\")", false},
		{"div32_zero", "xs := []u32{u32(0), u32(1), u32(0)}\n    _, _ = bits.Div32(xs[0], xs[1], xs[2])", true},
		{"div32_overflow", "xs := []u32{u32(5), u32(0), u32(5)}\n    _, _ = bits.Div32(xs[0], xs[1], xs[2])", true},
		{"rem32_zero", "xs := []u32{u32(0), u32(1), u32(0)}\n    _ = bits.Rem32(xs[0], xs[1], xs[2])", true},
		{"div64_zero", "xs := []u64{u64(0), u64(1), u64(0)}\n    _, _ = bits.Div64(xs[0], xs[1], xs[2])", true},
		{"div64_overflow", "xs := []u64{u64(5), u64(0), u64(5)}\n    _, _ = bits.Div64(xs[0], xs[1], xs[2])", true},
		{"rem64_zero", "xs := []u64{u64(0), u64(1), u64(0)}\n    _ = bits.Rem64(xs[0], xs[1], xs[2])", true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "aion.mod"), []byte("module bstop\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "bstop.ao"), []byte("package bstop\nfunc Dummy() i64 { return 0 }\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			src := "package bstop\nimport \"std/math/bits\"\nfunc test_stop() {\n    " + tc.call + "\n}\n"
			tp := filepath.Join(dir, "bstop_test.ao")
			if err := os.WriteFile(tp, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			res := runSingleTestGroup([]string{tp}, nil, nil, "", nil, nil, TestRunConfig{})
			var sb strings.Builder
			sb.WriteString(res.stdout)
			sb.WriteString("\n")
			sb.WriteString(res.stderr)
			sb.WriteString("\n")
			sb.WriteString(res.errMsg)
			if res.diag != nil {
				sb.WriteString("\n")
				sb.WriteString(res.diag.Error())
			}
			for _, f := range res.failures {
				sb.WriteString("\n")
				sb.WriteString(f.Error())
			}
			out := sb.String()
			if !tc.wantStop {
				if res.failed {
					t.Fatalf("expected %s to pass, got output:\n%s", tc.name, out)
				}
				return
			}
			if !res.failed {
				t.Fatalf("expected %s to stop at runtime, but it passed", tc.name)
			}
			if !strings.Contains(out, "precondition failed") {
				t.Fatalf("expected %s runtime output to mention precondition failed, got:\n%s", tc.name, out)
			}
		})
	}
}
