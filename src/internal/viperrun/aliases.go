package viperrun

import (
	"sort"

	"aionc/internal/cert"
	"aionc/internal/diag"
	"aionc/internal/names"
	"aionc/internal/toolutil"
)

type (
	Span            = diag.Span
	Diagnostic      = diag.Diagnostic
	ViperSourceLoc  = cert.ViperSourceLoc
	ViperMappedDiag = cert.ViperMappedDiag
	ViperInfo       = cert.ViperInfo
	ViperLeanInfo   = cert.ViperLeanInfo
)

func sourceNames(s string) string { return names.SourceNames(s) }
func findZ3Binary() string        { return toolutil.FindZ3Binary() }
func gnoproveEnv() []string       { return toolutil.SolverEnv() }

func sortedFnNames(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
