package gpu_test

import (
	"strings"
	"testing"

	"aionc/internal/gpu"
	"aionc/internal/syntax"
)

func TestBuildSSAAndEmitAccelTargets(t *testing.T) {
	src := `package main

@kernel
func vec_add(a []f32, b []f32, mut out []f32, n i64) {
    var i i64 = 0
    while i < n {
        out[i] = a[i] + b[i]
        i = i + 1
    }
}
`
	f, diag := syntax.ParseFile("vec_add.ao", src)
	if diag != nil {
		t.Fatalf("parse failed: %+v", diag)
	}
	mod := gpu.BuildSSAModule(f)
	if mod == nil || len(mod.Funcs) != 1 {
		t.Fatalf("expected 1 SSA function, got %+v", mod)
	}
	ssaText := gpu.FormatSSA(mod)
	if !strings.Contains(ssaText, "vec_add") {
		t.Fatalf("unexpected SSA output:\n%s", ssaText)
	}
	metal := gpu.EmitMetalFromSSA(mod)
	if !strings.Contains(metal, "kernel void vec_add") {
		t.Fatalf("unexpected Metal output:\n%s", metal)
	}
	cuda := gpu.EmitCUDAFromSSA(mod)
	if !strings.Contains(cuda, "__global__ void vec_add") {
		t.Fatalf("unexpected CUDA output:\n%s", cuda)
	}
	mlir := gpu.EmitMLIRFromSSA(mod)
	if !strings.Contains(mlir, "func.func @vec_add") {
		t.Fatalf("unexpected MLIR output:\n%s", mlir)
	}
}
