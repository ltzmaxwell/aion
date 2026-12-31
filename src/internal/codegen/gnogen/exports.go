package gnogen

// Exported entry points for Gno code generation and gnoprove source-map remapping.

func Emit(f *File) (string, error) { return emitGno(f) }
func EmitWithOptions(f *File, opts GnoEmitOptions) (string, error) {
	return emitGnoWithOptions(f, opts)
}
func EmitWithSourceMap(f *File, opts GnoEmitOptions) (*GnoEmitResult, error) {
	return emitGnoWithSourceMap(f, opts)
}
func PanicMsg(k CheckKind, args ...any) string { return gnoPanicMsg(k, args...) }
func SortedFnNames(m map[string]bool) []string { return sortedFnNames(m) }
func AdaptHintToAion(hint string) string       { return adaptHintToAion(hint) }
func ParseGnoproveCounterexample(where string) map[string]any {
	return parseGnoproveCounterexample(where)
}
func RemapSARIFToAion(raw []byte, sm *GnoSourceMap, defaultFile string) []byte {
	return remapSARIFToAion(raw, sm, defaultFile)
}
func (sm *GnoSourceMap) RewriteGnoRefsInText(s string) string { return sm.rewriteGnoRefsInText(s) }
