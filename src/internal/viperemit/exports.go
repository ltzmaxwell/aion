package viperemit

// Exported entry points for Viper `.vpr`, SMT2, and Lean 4 emission/verification.

type (
	LeanManifest      = leanManifest
	LeanExportSummary = leanExportSummary
	SMTExportResult   = smtExportResult
)

var LeanLeavesOut = leanLeavesOut

func Emit(f *File) (string, error) { return emitViper(f) }
func EmitWithSourceMap(f *File, opts ViperEmitOptions) (*ViperEmitResult, error) {
	return emitViperWithSourceMap(f, opts)
}
func IsIntType(aionTy string) bool       { return isViperIntType(aionTy) }
func SkipsMain(f *File, fn *FnDecl) bool { return viperSkipsMain(f, fn) }

func ExportSMT2Dir(f *File, outDir string) (*SMTExportResult, error) {
	return exportSMT2Dir(f, outDir)
}
func LeanModelsStop(msg string) bool { return leanModelsStop(msg) }
func ExportLeanFile(f *File, outLeanPath string) (string, error) {
	return exportLeanFile(f, outLeanPath)
}
func ExportLeanFileWithOptions(f *File, outLeanPath string, onlyProved bool) (*LeanExportSummary, error) {
	return exportLeanFileWithOptions(f, outLeanPath, onlyProved)
}
func LeanAxiomReport(src, out string) error                     { return leanAxiomReport(src, out) }
func MarkLeanProved(leanPath string, src []byte) error          { return markLeanProved(leanPath, src) }
func LeanRecheck(text string) error                             { return leanRecheck(text) }
func (doc *leanManifest) CheckedByLean(f *File) (string, error) { return doc.checkedByLean(f) }
func VerifyLeanFile(leanPath, explicitLeanBin string) (string, error) {
	return verifyLeanFile(leanPath, explicitLeanBin)
}
