package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func kernelModule(t *testing.T, src string) *SSAModule {
	t.Helper()
	f, diag := parseFile("k.ao", src)
	if diag == nil {
		diag = resolveConsts(f)
	}
	if diag == nil {
		diag = checkFile(f)
	}
	if diag != nil {
		t.Fatalf("%s: %s\n%s", diag.ErrorCode, diag.Message, src)
	}
	return buildSSAModule(f)
}

// A kernel whose turns depend on each other, or that needs something the target lacks, must not
// appear in any output: the text carries an error with the reason instead.
func TestKernelRefusals(t *testing.T) {
	loop := func(body string) string { return "\tvar i i64 = 0\n\tfor i < n {\n" + body + "\n\t}\n" }
	cases := []struct{ name, body, why string }{
		{"running sum", "\tvar acc f32 = 0.0\n" + loop("acc = acc + x[i]\nout[i] = acc\ni = i + 1"), "acc carries"},
		{"last value seen", "\tvar last f32 = 0.0\n" + loop("if x[i] > 1.0 { last = x[i] }\nout[i] = last\ni += 1"), "last carries"},
		{"sum only", "\tvar acc f32 = 0.0\n" + loop("acc = acc + x[i]\ni = i + 1"), "acc carries"},
		{"previous output", "\tvar i i64 = 1\n\tfor i < n {\nout[i] = out[i - 1] + x[i]\ni = i + 1\n\t}\n", "out is read at a place"},
		{"fixed output read", loop("out[i] = out[0] + x[i]\ni = i + 1"), "out is read at a place"},
		{"write elsewhere", loop("out[n - 1 - i] = x[i]\ni = i + 1"), "only out[i] may be written"},
		{"write one place", loop("out[0] = x[i]\ni = i + 1"), "only out[i] may be written"},
		{"break", loop("if x[i] > 4.0 { break }\nout[i] = x[i]\ni = i + 1"), "break stops"},
		{"return", loop("if x[i] > 4.0 { return }\nout[i] = x[i]\ni = i + 1"), "return stops"},
		{"continue", loop("if x[i] > 4.0 { i = i + 1\ncontinue }\nout[i] = x[i]\ni = i + 1"), "changed inside"},
		{"sometimes faster", loop("out[i] = x[i]\nif x[i] > 4.0 { i = i + 1 }\ni = i + 1"), "i is changed inside"},
		{"early increase", loop("i = i + 1\nout[i] = x[i]"), "last statement"},
		{"growing step", "\tvar i i64 = 1\n\tfor i < n {\nout[i] = x[i]\ni = i * 2\n\t}\n", "must have the form"},
		{"moving limit", "\tvar m i64 = n\n" + strings.Replace(loop("out[i] = x[i]\nm = m + 1\ni = i + 1"), "i < n", "i < m", 1), "limit depends on m"},
		{"limit from index", strings.Replace(loop("out[i] = x[i]\ni = i + 1"), "i < n", "i < n - i", 1), "limit depends on i"},
		{"two loops", loop("out[i] = x[i]\ni = i + 1") + "\ti = 0\n\tfor i < n {\nout[i] = out[i] * 2.0\ni = i + 1\n\t}\n", "nothing may follow the loop"},
		{"write before loop", "\tout[0] = 1.0\n" + loop("out[i] = x[i]\ni = i + 1"), "outside the loop"},
		{"no loop", "\tout[0] = x[0]\n", "needs one loop"},
		{"helper", loop("out[i] = twice(x[i])\ni = i + 1"), "calls twice"},
		{"whole slice", loop("y := out\nout[i] = y[0]\ni = i + 1"), "out is used as a whole"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			src := "package k\n\n@pure\nfunc twice(v f32) f32 {\n\treturn v * 2.0\n}\n\n@kernel\nfunc kk(x []f32, mut out []f32, n i64) {\n" + tc.body + "}\n"
			mod := kernelModule(t, src)
			for what, text := range map[string]string{"metal": emitMetalFromSSA(mod), "cuda": emitCUDAFromSSA(mod), "mlir": emitMLIRFromSSA(mod)} {
				if !strings.Contains(text, tc.why) || !strings.Contains(text, "not_generated") && !strings.Contains(text, "#error") {
					t.Errorf("%s: want a refusal with %q, got:\n%s", what, tc.why, text)
				}
				if strings.Contains(FormatSSA(mod), "kind=parallel") && strings.Contains(tc.why, "carries") {
					t.Errorf("emit-ssa calls the loop parallel:\n%s", FormatSSA(mod))
				}
				if strings.Contains(text, "kernel void kk") || strings.Contains(text, "__global__ void kk") || strings.Contains(text, "@kk(") {
					t.Errorf("%s: the kernel was emitted as well:\n%s", what, text)
				}
			}
		})
	}

	mod := kernelModule(t, "package k\n\n@kernel\nfunc d(x []f64, mut out []f64, n i64) {\n"+loop("out[i] = x[i] + 0.1\ni = i + 1")+"}\n")
	if msl := emitMetalFromSSA(mod); !strings.Contains(msl, "Metal has no 64-bit floats") || strings.Contains(msl, "kernel void d") {
		t.Errorf("Metal has no f64, yet:\n%s", msl)
	}
	if cu := emitCUDAFromSSA(mod); !strings.Contains(cu, "const double* __restrict__ x") || !strings.Contains(cu, "0.1)") {
		t.Errorf("CUDA keeps f64:\n%s", cu)
	}
}

// Every kernel has the parameters (x []f32, k []i64, b []u8, mut out []f32, mut oi []i64, n i64)
// and uses only operations that give the same bits on every target.
const sameKernels = `package main

const GAIN f32 = 2.5

@kernel
func stride(x []f32, k []i64, b []u8, mut out []f32, mut oi []i64, n i64) {
	var i i64 = n - 14
	for i <= n - 2 {
		out[i] = x[i] * GAIN
		oi[i] = k[i]
		i += 3
	}
}

@kernel
func ints(x []f32, k []i64, b []u8, mut out []f32, mut oi []i64, n i64) {
	var i i64 = 0
	for n > i {
		var w i32 = i32(k[i])
		var c u8 = b[i] / 3
		w = w * 3 - 7
		if c > 20 && w % 5 != 0 {
			w = -w
		}
		oi[i] = i64(w) + (k[i] >> 3) + ((k[i] ^ 85) << 2) + i64(c) + i64(i8(k[i])) + i64(u16(k[i]))
		out[i] = f32(c) + f32(k[i])
		i = 1 + i
	}
}

@kernel
func guarded(x []f32, k []i64, b []u8, mut out []f32, mut oi []i64, n i64) {
	scale := 1.0 / 3.0
	var i i64 = 0
	for i < len(x) {
		var v f32 = x[n - 1 - i]
		if i > 0 && x[i - 1] > 2.0 {
			v = v + x[i - 1]
		} else {
			if i + 1 >= n || !(x[i + 1] < 4.0) {
				v = -v
			}
		}
		out[i] = v * scale
		oi[i] = oi[i] + i
		i++
	}
}

@kernel
func toint(x []f32, k []i64, b []u8, mut out []f32, mut oi []i64, n i64) {
	var i i64 = 0
	for i < n {
		h := x[i] * 1.0e9
		oi[i] = i64(h) + i64(i32(h)) + i64(u8(x[i])) + i64(i8(x[i] * 10.0)) + i64(u32(h))
		if x[i] != x[i] {
			out[i] = 1.0
		} else {
			out[i] = sqrt(x[i] * x[i])
		}
		i = i + 1
	}
}

@kernel
func names(device []f32, half []i64, uint []u8, mut thread []f32, mut kernel []i64, n i64) {
	var tid i64 = 0
	for tid < n {
		gsize := device[tid] + 1.0
		vec := half[tid] + i64(uint[tid])
		thread[tid] = gsize
		kernel[tid] = vec
		tid = tid + 1
	}
}
`

const nestedKernel = `
@kernel
func window(x []f32, k []i64, b []u8, mut out []f32, mut oi []i64, n i64) {
	var i i64 = 0
	for i < n {
		var s f32 = 0.0
		var j i64 = 0
		for j < 8 {
			if j > i { break }
			s = s + x[i - j]
			j = j + 1
		}
		out[i] = s
		oi[i] = j
		i = i + 1
	}
}
`

// kernelDriver is the Aion main that prints what each kernel computes on the CPU.
func kernelDriver(names []string) string {
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, `
func run_%s(io IO) {
		var x []f32 = make([]f32, 24)
		var k []i64 = make([]i64, 24)
		var b []u8 = make([]u8, 24)
		var o []f32 = make([]f32, 24)
		var q []i64 = make([]i64, 24)
		var i i64 = 0
		for i < 24 {
			x[i] = f32(i) * 1.25 - 6.0
			k[i] = i * 1234567 - 9999999
			b[i] = u8(i * 10)
			q[i] = 100 - i
			i = i + 1
		}
		x[5] = f32_from_bits(2143289344)
		x[6] = f32_from_bits(2139095040)
		%s(x, k, b, mut o, mut q, 24)
		var s str = "%s"
		i = 0
		for i < 24 {
			s = s + " " + i64_to_str(f32_to_bits(o[i])) + "," + i64_to_str(q[i])
			i = i + 1
		}
		io.println(s)
}
`, n, n, n)
	}
	b.WriteString("\nfunc main(os OS) {\n\tio := os.io()\n")
	for _, n := range names {
		fmt.Fprintf(&b, "\trun_%s(io)\n", n)
	}
	b.WriteString("}\n")
	return b.String()
}

const kernelInputsC = `
static float x[24], o[24]; static long long k[24], q[24]; static unsigned char b[24];
static void fill() {
  for (int i = 0; i < 24; i++) { x[i] = i * 1.25f - 6.0f; k[i] = i * 1234567LL - 9999999; b[i] = i * 10; o[i] = 0; q[i] = 100 - i; }
  unsigned nan = 2143289344u, inf = 2139095040u; memcpy(&x[5], &nan, 4); memcpy(&x[6], &inf, 4);
}
static void show(const char* name) {
  printf("%s", name);
  for (int i = 0; i < 24; i++) { unsigned u; memcpy(&u, &o[i], 4); printf(" %lld,%lld", (long long)u, q[i]); }
  puts("");
}
`

func runTool(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return string(out)
}

func kernelsOf(src string) []string {
	var names []string
	for _, m := range regexp.MustCompile(`@kernel\nfunc (\w+)`).FindAllStringSubmatch(src, -1) {
		names = append(names, m[1])
	}
	return names
}

// cpuKernelOutput builds and runs the program with the C back end.
func cpuKernelOutput(t *testing.T, src string) string {
	t.Helper()
	dir := writeTree(t, map[string]string{"k.ao": src + kernelDriver(kernelsOf(src))})
	if _, errOut, code := runAionc(t, dir, "build", "k.ao", "-o", "prog"); code != 0 {
		t.Fatalf("build: %s", errOut)
	}
	return runTool(t, dir, filepath.Join(dir, "prog"))
}

func sameLines(t *testing.T, what, want, got string) {
	t.Helper()
	w, g := strings.Split(strings.TrimSpace(want), "\n"), strings.Split(strings.TrimSpace(got), "\n")
	if len(w) != len(g) {
		t.Fatalf("%s: %d lines, want %d:\n%s", what, len(g), len(w), got)
	}
	for i := range w {
		if w[i] != g[i] {
			t.Errorf("%s differs from the CPU build:\n cpu %s\n got %s", what, w[i], g[i])
		}
	}
}

func TestCUDAKernelsMatchCPU(t *testing.T) {
	t.Parallel()
	src := sameKernels + nestedKernel
	want := cpuKernelOutput(t, src)
	var c strings.Builder
	c.WriteString("#include <cstdio>\n#include <cstring>\n#include \"k.cuda\"\n" + kernelInputsC + "int main() { blockDim.x = 5; gridDim.x = 2;\n")
	for _, n := range kernelsOf(src) {
		lens := ""
		if n == "guarded" {
			lens = ", 24"
		}
		// Threads run last to first: a kernel that needs another order shows here.
		fmt.Fprintf(&c, "fill(); for (int g = 1; g >= 0; g--) for (int t = 4; t >= 0; t--) { blockIdx.x = g; threadIdx.x = t; %s(x, k, b, o, q, 24%s); } show(\"%s\");\n", n, lens, n)
	}
	c.WriteString("}\n")
	dir := writeTree(t, map[string]string{
		"k.cuda":         emitCUDAFromSSA(kernelModule(t, src)),
		"main.cpp":       c.String(),
		"cuda_runtime.h": "#define __global__\n#define __restrict__\nstruct D3 { unsigned x; };\nstatic D3 blockIdx, blockDim, threadIdx, gridDim;\n",
	})
	runTool(t, dir, "c++", "-Wall", "-Werror", "-Wno-unused-parameter", "-Wno-parentheses-equality", "-fsanitize=undefined", "-fno-sanitize-recover", "-I", ".", "main.cpp", "-o", "prog")
	sameLines(t, "CUDA text", want, runTool(t, dir, filepath.Join(dir, "prog")))
}

func TestMetalKernelsMatchCPU(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Metal needs macOS")
	}
	src := sameKernels + nestedKernel
	want := cpuKernelOutput(t, src)
	var c strings.Builder
	c.WriteString("#import <Foundation/Foundation.h>\n#import <Metal/Metal.h>\n" + kernelInputsC + `
static id<MTLDevice> dev; static id<MTLLibrary> lib;
static int run(const char* name, int threads) {
  NSError* e = nil;
  id<MTLComputePipelineState> p = [dev newComputePipelineStateWithFunction:[lib newFunctionWithName:@(name)] error:&e];
  if (!p) { printf("%s: no pipeline\n", name); return 1; }
  id<MTLCommandBuffer> cb = [[dev newCommandQueue] commandBuffer];
  id<MTLComputeCommandEncoder> en = [cb computeCommandEncoder];
  [en setComputePipelineState:p];
  id<MTLBuffer> ob = [dev newBufferWithBytes:o length:sizeof o options:0], qb = [dev newBufferWithBytes:q length:sizeof q options:0];
  [en setBuffer:[dev newBufferWithBytes:x length:sizeof x options:0] offset:0 atIndex:0];
  [en setBuffer:[dev newBufferWithBytes:k length:sizeof k options:0] offset:0 atIndex:1];
  [en setBuffer:[dev newBufferWithBytes:b length:sizeof b options:0] offset:0 atIndex:2];
  [en setBuffer:ob offset:0 atIndex:3]; [en setBuffer:qb offset:0 atIndex:4];
  long n = 24; [en setBytes:&n length:8 atIndex:5]; [en setBytes:&n length:8 atIndex:6];
  [en dispatchThreads:MTLSizeMake(threads, 1, 1) threadsPerThreadgroup:MTLSizeMake(threads, 1, 1)];
  [en endEncoding]; [cb commit]; [cb waitUntilCompleted];
  memcpy(o, ob.contents, sizeof o); memcpy(q, qb.contents, sizeof q);
  return cb.error != nil;
}
int main(void) { @autoreleasepool {
  dev = MTLCreateSystemDefaultDevice(); if (!dev) { puts("no device"); return 0; }
  NSError* e = nil;
  lib = [dev newLibraryWithSource:[NSString stringWithContentsOfFile:@"k.metal" encoding:NSUTF8StringEncoding error:nil] options:nil error:&e];
  if (!lib) { printf("%s\n", e.description.UTF8String); return 1; }
`)
	for _, n := range kernelsOf(src) {
		fmt.Fprintf(&c, "  fill(); if (run(\"%s\", 7)) return 1; show(\"%s\");\n", n, n)
	}
	c.WriteString("} return 0; }\n")
	dir := writeTree(t, map[string]string{"k.metal": emitMetalFromSSA(kernelModule(t, src)), "main.m": c.String()})
	runTool(t, dir, "clang", "-fobjc-arc", "-framework", "Metal", "-framework", "Foundation", "main.m", "-o", "prog")
	got := runTool(t, dir, filepath.Join(dir, "prog"))
	if strings.HasPrefix(got, "no device") {
		t.Skip("no Metal device")
	}
	sameLines(t, "Metal text", want, got)
}

// llvmTool finds an MLIR tool in PATH or where Homebrew puts it.
func llvmTool(t *testing.T, name string) string {
	t.Helper()
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, d := range []string{"/opt/homebrew/opt/llvm/bin", "/usr/local/opt/llvm/bin"} {
		if _, err := os.Stat(filepath.Join(d, name)); err == nil {
			return filepath.Join(d, name)
		}
	}
	t.Skipf("%s is not installed", name)
	return ""
}

func TestMLIRKernelsMatchCPU(t *testing.T) {
	t.Parallel()
	opt, translate := llvmTool(t, "mlir-opt"), llvmTool(t, "mlir-translate")
	clang := filepath.Join(filepath.Dir(translate), "clang") // the text must match this LLVM's version
	if _, err := os.Stat(clang); err != nil {
		t.Skip("no clang beside mlir-translate")
	}
	want := cpuKernelOutput(t, sameKernels)
	var c strings.Builder
	c.WriteString("#include <stdio.h>\n#include <string.h>\n" + kernelInputsC)
	names := kernelsOf(sameKernels)
	const slice = "void*, void*, long long, long long, long long"
	for _, n := range names {
		fmt.Fprintf(&c, "void %s(%s, %s, %s, %s, %s, long long);\n", n, slice, slice, slice, slice, slice)
	}
	c.WriteString("#define S(p) p, p, 0, 24, 1\nint main(void) {\n")
	for _, n := range names {
		fmt.Fprintf(&c, "fill(); %s(S(x), S(k), S(b), S(o), S(q), 24); show(\"%s\");\n", n, n)
	}
	c.WriteString("}\n")
	mod := kernelModule(t, sameKernels+nestedKernel)
	mlir := emitMLIRFromSSA(mod)
	if !strings.Contains(mlir, `kernel = "window", reason = "line`) {
		t.Errorf("the loop inside a loop should be refused:\n%s", mlir)
	}
	dir := writeTree(t, map[string]string{"k.mlir": emitMLIRFromSSA(kernelModule(t, sameKernels)), "bad.mlir": mlir, "main.c": c.String()})
	if out, err := exec.Command(opt, filepath.Join(dir, "bad.mlir")).CombinedOutput(); err == nil {
		t.Errorf("mlir-opt accepted a file with a refused kernel:\n%s", out)
	}
	runTool(t, dir, opt, "k.mlir", "--convert-scf-to-cf", "--convert-cf-to-llvm", "--convert-math-to-llvm", "--convert-arith-to-llvm",
		"--expand-strided-metadata", "--finalize-memref-to-llvm", "--convert-func-to-llvm", "--convert-arith-to-llvm", "--reconcile-unrealized-casts", "-o", "low.mlir")
	runTool(t, dir, translate, "--mlir-to-llvmir", "low.mlir", "-o", "k.ll")
	runTool(t, dir, clang, "-Wno-override-module", "k.ll", "main.c", "-lm", "-o", "prog")
	sameLines(t, "MLIR text", want, runTool(t, dir, filepath.Join(dir, "prog")))
}
