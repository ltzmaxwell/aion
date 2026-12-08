package main

import (
	"strings"
	"testing"
)

func TestConstGenericsAndSSAAcceleratorBackends(t *testing.T) {
	src := `package ktest

func tile_idx[const TILE i64](bid i64, tid i64, n_tiles i64) i64
	requires bid >= 0 && bid < n_tiles && tid >= 0 && tid < TILE && n_tiles > 0
	ensures  result >= 0 && result < n_tiles * TILE
{
	return bid * TILE + tid
}

@kernel
func swiglu_k(gate []f32, up []f32, mut out []f32, n i64)
	requires n >= 0 && n <= len(gate) && n <= len(up) && n <= len(out)
{
	var i i64 = 0
	for i < n
		invariant i >= 0 && i <= n
	{
		g := gate[i]
		out[i] = (g / (1.0 + exp(-g))) * up[i]
		i = i + 1
	}
}

func use_const_generic(b i64, t i64, nb i64) i64
	requires b >= 0 && b < nb && t >= 0 && t < 64 && nb > 0
	ensures  result >= 0 && result < nb * 64
{
	return tile_idx[64](b, t, nb)
}
`
	f, diag := parseFile("ktest.ao", src)
	if diag != nil {
		t.Fatalf("parse failed: %s: %s", diag.ErrorCode, diag.Message)
	}
	if diag := monomorphizeFile(f); diag != nil {
		t.Fatalf("monomorphize failed: %s: %s", diag.ErrorCode, diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("check failed: %s: %s", diag.ErrorCode, diag.Message)
	}
	obs, pdiag := proveFile(f)
	if pdiag != nil {
		t.Fatalf("prove failed: %s: %s", pdiag.ErrorCode, pdiag.Message)
	}
	for _, o := range obs {
		if o.Status != "proven" {
			t.Errorf("unproven obligation in %s: %s (%s)", o.Fn, o.Formula, o.Status)
		}
	}

	mod := buildSSAModule(f)
	ssaTxt := FormatSSA(mod)
	if !strings.Contains(ssaTxt, "noalias @reuse_inplace") {
		t.Errorf("expected MVS noalias + @reuse_inplace in SSA:\n%s", ssaTxt)
	}
	if !strings.Contains(ssaTxt, "kind=parallel") {
		t.Errorf("expected parallel loop classification in SSA:\n%s", ssaTxt)
	}

	msl := emitMetalFromSSA(mod)
	if !strings.Contains(msl, "kernel void swiglu_k") || !strings.Contains(msl, "thread_position_in_grid") {
		t.Errorf("unexpected Metal MSL:\n%s", msl)
	}

	mlir := emitMLIRFromSSA(mod)
	if !strings.Contains(mlir, "scf.parallel") || !strings.Contains(mlir, "math.exp") || !strings.Contains(mlir, "llvm.noalias") {
		t.Errorf("unexpected MLIR:\n%s", mlir)
	}

	cuda := emitCUDAFromSSA(mod)
	if !strings.Contains(cuda, "__global__ void swiglu_k") || !strings.Contains(cuda, "__restrict__") || !strings.Contains(cuda, "expf(") {
		t.Errorf("unexpected CUDA:\n%s", cuda)
	}
}

func TestKernelStaticGuards(t *testing.T) {
	// Rejects non-accelerator host parameter (str) inside @kernel
	badType := `package kbad
@kernel
func bad_k(name str) {
}
`
	f, _ := parseFile("kbad.ao", badType)
	diag := checkFile(f)
	if diag == nil || diag.ErrorCode != "E108_KERNEL_UNSUPPORTED" {
		t.Fatalf("expected E108_KERNEL_UNSUPPORTED, got: %+v", diag)
	}

	// Rejects ambient side effects inside @kernel
	badEffect := `package kbad2
@kernel
func bad_io(n i64) {
	print_i64(n)
}
`
	f2, _ := parseFile("kbad2.ao", badEffect)
	diag2 := checkFile(f2)
	if diag2 == nil || diag2.ErrorCode != "E106_IMPURE_EFFECT" {
		t.Fatalf("expected E106_IMPURE_EFFECT, got: %+v", diag2)
	}
}
