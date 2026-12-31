package main

import "aionc/internal/viperemit"

// Thin delegation wrappers bridging root `package main` to `aionc/internal/viperemit`.

type (
	ViperEmitOptions  = viperemit.ViperEmitOptions
	leanManifest      = viperemit.LeanManifest
	leanExportSummary = viperemit.LeanExportSummary
	smtExportResult   = viperemit.SMTExportResult
)

var leanLeavesOut = viperemit.LeanLeavesOut

func emitViper(f *File) (string, error) { return viperemit.Emit(f) }
func emitViperWithSourceMap(f *File, opts ViperEmitOptions) (*ViperEmitResult, error) {
	return viperemit.EmitWithSourceMap(f, opts)
}
func isViperIntType(aionTy string) bool       { return viperemit.IsIntType(aionTy) }
func viperSkipsMain(f *File, fn *FnDecl) bool { return viperemit.SkipsMain(f, fn) }

func exportSMT2Dir(f *File, outDir string) (*smtExportResult, error) {
	return viperemit.ExportSMT2Dir(f, outDir)
}
func leanModelsStop(msg string) bool { return viperemit.LeanModelsStop(msg) }
func exportLeanFile(f *File, outLeanPath string) (string, error) {
	return viperemit.ExportLeanFile(f, outLeanPath)
}
func exportLeanFileWithOptions(f *File, outLeanPath string, onlyProved bool) (*leanExportSummary, error) {
	return viperemit.ExportLeanFileWithOptions(f, outLeanPath, onlyProved)
}
func leanAxiomReport(src, out string) error { return viperemit.LeanAxiomReport(src, out) }
func markLeanProved(leanPath string, src []byte) error {
	return viperemit.MarkLeanProved(leanPath, src)
}
func leanRecheck(text string) error { return viperemit.LeanRecheck(text) }
func verifyLeanFile(leanPath, explicitLeanBin string) (string, error) {
	return viperemit.VerifyLeanFile(leanPath, explicitLeanBin)
}
