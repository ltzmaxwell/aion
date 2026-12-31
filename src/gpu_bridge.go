package main

import (
	"sort"

	"aionc/internal/gpu"
)

type (
	SSAModule = gpu.SSAModule
	SSAFunc   = gpu.SSAFunc
	SSAParam  = gpu.SSAParam
	SSABlock  = gpu.SSABlock
	SSAInstr  = gpu.SSAInstr
	SSALoop   = gpu.SSALoop
)

const aionMetalObjCRuntime = gpu.MetalObjCRuntime

func buildSSAModule(f *File) *SSAModule      { return gpu.BuildSSAModule(&f.File) }
func FormatSSA(mod *SSAModule) string        { return gpu.FormatSSA(mod) }
func emitMetalFromSSA(mod *SSAModule) string { return gpu.EmitMetalFromSSA(mod) }
func emitCUDAFromSSA(mod *SSAModule) string  { return gpu.EmitCUDAFromSSA(mod) }
func emitMLIRFromSSA(mod *SSAModule) string  { return gpu.EmitMLIRFromSSA(mod) }
func nodeName(n any) string                  { return gpu.NodeName(n) }

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func isFloatTy(ty string) bool {
	return ty == "f32" || ty == "f64" || ty == "flit"
}
