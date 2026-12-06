package main

import (
	"fmt"
	"strconv"
	"strings"
)

// Objective-C Metal runtime linked into `build --target=metal` binaries. MSL is
// compiled once at startup; each kernel's pipeline is built on first dispatch.
const aionMetalRuntime = `#import <Metal/Metal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef struct { void* p; int64_t bytes; int32_t kind; } AionMArg; // kind: 0 tensor, 1 mut tensor, 2 bytes
extern const char* aion_msl_src;

static id<MTLDevice> aion_dev;
static id<MTLCommandQueue> aion_q;
static id<MTLLibrary> aion_lib;
static id<MTLComputePipelineState> aion_pipes[64];
static id<MTLComputePipelineState> aion_gemm_pipe;
static int aion_gpu = 0;
static long aion_dispatches = 0;
static long aion_gemms = 0;

static void aion_metal_report(void) {
    if (aion_gpu) {
        if (aion_gemms > 0) fprintf(stderr, "aion-metal: gpu dispatches=%ld gemms=%ld\n", aion_dispatches, aion_gemms);
        else fprintf(stderr, "aion-metal: gpu dispatches=%ld\n", aion_dispatches);
    } else fprintf(stderr, "aion-metal: cpu-fallback\n");
}

__attribute__((constructor)) static void aion_metal_init(void) {
    atexit(aion_metal_report);
    const char* off = getenv("AION_METAL_DISABLE");
    if (off && strcmp(off, "1") == 0) return;
    @autoreleasepool {
        aion_dev = MTLCreateSystemDefaultDevice();
        if (!aion_dev) return;
        NSError* err = nil;
        aion_lib = [aion_dev newLibraryWithSource:@(aion_msl_src) options:nil error:&err];
        if (!aion_lib) {
            if (getenv("AION_METAL_DEBUG")) fprintf(stderr, "%s\n", err.localizedDescription.UTF8String);
            return;
        }
        aion_q = [aion_dev newCommandQueue];
        aion_gpu = aion_q != nil;
    }
}

// Runs kernel k on one threadgroup; returns 0 (caller runs the C body) if the GPU path is unavailable.
int aion_metal_dispatch(int k, const char* name, int n, AionMArg* a, int ntg, const int64_t* tg) {
    if (!aion_gpu || k >= 64 || n > 31) return 0;
    @autoreleasepool {
        if (!aion_pipes[k]) {
            id<MTLFunction> f = [aion_lib newFunctionWithName:@(name)];
            NSError* err = nil;
            if (f) aion_pipes[k] = [aion_dev newComputePipelineStateWithFunction:f error:&err];
            if (!aion_pipes[k]) return 0;
        }
        id<MTLComputePipelineState> ps = aion_pipes[k];
        id<MTLCommandBuffer> cb = [aion_q commandBuffer];
        id<MTLComputeCommandEncoder> enc = [cb computeCommandEncoder];
        [enc setComputePipelineState:ps];
        NSMutableArray* bufs = [NSMutableArray arrayWithCapacity:n];
        for (int i = 0; i < n; i++) {
            if (a[i].kind == 2) {
                [enc setBytes:a[i].p length:(NSUInteger)a[i].bytes atIndex:i];
                [bufs addObject:[NSNull null]];
                continue;
            }
            id<MTLBuffer> b = a[i].bytes > 0
                ? [aion_dev newBufferWithBytes:a[i].p length:(NSUInteger)a[i].bytes options:MTLResourceStorageModeShared]
                : [aion_dev newBufferWithLength:16 options:MTLResourceStorageModeShared];
            if (!b) return 0;
            [bufs addObject:b];
            [enc setBuffer:b offset:0 atIndex:i];
        }
        for (int j = 0; j < ntg; j++) [enc setThreadgroupMemoryLength:(NSUInteger)((tg[j] + 15) & ~15) atIndex:j];
        NSUInteger maxT = ps.maxTotalThreadsPerThreadgroup < 256 ? ps.maxTotalThreadsPerThreadgroup : 256;
        NSUInteger nt = 1;
        while ((nt << 1) <= maxT) nt <<= 1;
        [enc dispatchThreadgroups:MTLSizeMake(1, 1, 1) threadsPerThreadgroup:MTLSizeMake(nt, 1, 1)];
        [enc endEncoding];
        [cb commit];
        [cb waitUntilCompleted];
        if (cb.status != MTLCommandBufferStatusCompleted) return 0;
        for (int i = 0; i < n; i++)
            if (a[i].kind == 1 && a[i].bytes > 0) memcpy(a[i].p, [(id<MTLBuffer>)bufs[i] contents], (size_t)a[i].bytes);
    }
    aion_dispatches++;
    return 1;
}

typedef struct { int32_t ta, tb; int64_t m, n, k; } AionGemmParams;

// Dispatches row-major C[m,n] = op(A)[m,k] * op(B)[k,n] on Metal GPU; returns 0 to fall back to CPU.
int aion_metal_sgemm(int ta, int tb, int64_t m, int64_t n, int64_t k, const float* a, const float* b, float* c) {
    if (!aion_gpu || m <= 0 || n <= 0 || k <= 0) return 0;
    @autoreleasepool {
        if (!aion_gemm_pipe) {
            id<MTLFunction> f = [aion_lib newFunctionWithName:@"aion_metal_sgemm_k"];
            NSError* err = nil;
            if (f) aion_gemm_pipe = [aion_dev newComputePipelineStateWithFunction:f error:&err];
            if (!aion_gemm_pipe) return 0;
        }
        size_t ab = (size_t)(m * k) * sizeof(float);
        size_t bb = (size_t)(k * n) * sizeof(float);
        size_t cb_sz = (size_t)(m * n) * sizeof(float);
        id<MTLBuffer> ba = [aion_dev newBufferWithBytes:a length:ab options:MTLResourceStorageModeShared];
        id<MTLBuffer> bbuf = [aion_dev newBufferWithBytes:b length:bb options:MTLResourceStorageModeShared];
        id<MTLBuffer> bc = [aion_dev newBufferWithLength:cb_sz options:MTLResourceStorageModeShared];
        if (!ba || !bbuf || !bc) return 0;
        AionGemmParams gp = { ta, tb, m, n, k };
        id<MTLCommandBuffer> cmd = [aion_q commandBuffer];
        id<MTLComputeCommandEncoder> enc = [cmd computeCommandEncoder];
        [enc setComputePipelineState:aion_gemm_pipe];
        [enc setBuffer:ba offset:0 atIndex:0];
        [enc setBuffer:bbuf offset:0 atIndex:1];
        [enc setBuffer:bc offset:0 atIndex:2];
        [enc setBytes:&gp length:sizeof(gp) atIndex:3];
        MTLSize tg = MTLSizeMake(16, 16, 1);
        MTLSize grid = MTLSizeMake((NSUInteger)((n + 15) / 16), (NSUInteger)((m + 15) / 16), 1);
        [enc dispatchThreadgroups:grid threadsPerThreadgroup:tg];
        [enc endEncoding];
        [cmd commit];
        [cmd waitUntilCompleted];
        if (cmd.status != MTLCommandBufferStatusCompleted) return 0;
        memcpy(c, [bc contents], cb_sz);
    }
    aion_gemms++;
    return 1;
}
`

// metalDispatch emits, after a @kernel's host-side prologue (shape and requires
// checks), a GPU dispatch that returns early on success; args follow emit-metal's slots.
func (g *cgen) metalDispatch(fn *FnDecl, k int) string {
	var args, tg []string
	var b strings.Builder
	for _, p := range fn.Params {
		if p.Type.Name == "Tensor" {
			kind := 0
			if p.Mode == ModeMut {
				kind = 1
			}
			args = append(args, fmt.Sprintf("{%s.data, %s.len * 4, %d}", p.Name, p.Name, kind))
			if p.Type.Mem == "local" {
				tg = append(tg, p.Name+".len * 4")
			}
			continue
		}
		switch valTy(p.Type) {
		case "bool":
			fmt.Fprintf(&b, "    uint8_t _mb_%s = (uint8_t)%s;\n", p.Name, p.Name)
			args = append(args, fmt.Sprintf("{&_mb_%s, 1, 2}", p.Name))
		default:
			args = append(args, fmt.Sprintf("{(void*)&%s, sizeof(%s), 2}", p.Name, p.Name))
		}
	}
	for _, d := range fn.DimParams {
		args = append(args, fmt.Sprintf("{(void*)&%s, 8, 2}", d))
	}
	tgs := "NULL"
	if len(tg) > 0 {
		tgs = "(const int64_t[]){" + strings.Join(tg, ", ") + "}"
	}
	fmt.Fprintf(&b, "    if (aion_metal_dispatch(%d, %s, %d, (AionMArg[]){%s}, %d, %s)) return 0;\n",
		k, strconv.Quote(fn.Name), len(args), strings.Join(args, ", "), len(tg), tgs)
	return b.String()
}

const aionMetalGemmMSL = `
struct AionGemmParams { int ta; int tb; long m; long n; long k; };
kernel void aion_metal_sgemm_k(
    device const float* A [[buffer(0)]],
    device const float* B [[buffer(1)]],
    device float* C [[buffer(2)]],
    constant AionGemmParams& P [[buffer(3)]],
    uint2 gid [[thread_position_in_grid]])
{
    long row = long(gid.y);
    long col = long(gid.x);
    if (row >= P.m || col >= P.n) return;
    float acc = 0.0f;
    for (long p = 0; p < P.k; p++) {
        float av = P.ta ? A[p * P.m + row] : A[row * P.k + p];
        float bv = P.tb ? B[col * P.k + p] : B[p * P.n + col];
        acc += av * bv;
    }
    C[row * P.n + col] = acc;
}
`

const aionMetalDecls = `#define AION_METAL 1
#include <stdint.h>
typedef struct { void* p; int64_t bytes; int32_t kind; } AionMArg;
int aion_metal_dispatch(int k, const char* name, int n, AionMArg* a, int ntg, const int64_t* tg);
int aion_metal_sgemm(int ta, int tb, int64_t m, int64_t n, int64_t k, const float* a, const float* b, float* c);
`
