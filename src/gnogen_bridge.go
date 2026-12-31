package main

import "aionc/internal/codegen/gnogen"

// Thin delegation wrappers bridging root `package main` to `aionc/internal/codegen/gnogen`.

type (
	GnoEmitOptions   = gnogen.GnoEmitOptions
	GnoEmitResult    = gnogen.GnoEmitResult
	GnoSourceMap     = gnogen.GnoSourceMap
	AionSourceLoc    = gnogen.AionSourceLoc
	gnoproveJSONDiag = gnogen.GnoproveJSONDiag
)

func emitGno(f *File) (string, error) { return gnogen.Emit(f) }
func emitGnoWithOptions(f *File, opts GnoEmitOptions) (string, error) {
	return gnogen.EmitWithOptions(f, opts)
}
func emitGnoWithSourceMap(f *File, opts GnoEmitOptions) (*GnoEmitResult, error) {
	return gnogen.EmitWithSourceMap(f, opts)
}
func gnoPanicMsg(k CheckKind, args ...any) string { return gnogen.PanicMsg(k, args...) }
func sortedFnNames(m map[string]bool) []string    { return gnogen.SortedFnNames(m) }
func adaptHintToAion(hint string) string          { return gnogen.AdaptHintToAion(hint) }
func parseGnoproveCounterexample(where string) map[string]any {
	return gnogen.ParseGnoproveCounterexample(where)
}
func remapSARIFToAion(raw []byte, sm *GnoSourceMap, defaultFile string) []byte {
	return gnogen.RemapSARIFToAion(raw, sm, defaultFile)
}
