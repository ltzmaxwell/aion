package main

import (
	"fmt"
	"regexp"
	"strconv"

	"aionc/internal/diag"
)

func joinDiags(all []Diagnostic) *Diagnostic  { return diag.JoinDiags(all) }
func exampleText(ce map[string]any) string    { return diag.ExampleText(ce) }
func printDiagnostic(d Diagnostic, asJSON bool) { diag.PrintDiagnostic(d, asJSON) }

var codegenPos = regexp.MustCompile(`^(\d+):(\d+): (?:codegen: )?(.*)$`)

// buildDiagnostic turns a failed build into a diagnostic, so `--json` covers it too. A position
// is kept only for a one-file program: the generator does not say which file it means.
func buildDiagnostic(f *File, err error) Diagnostic {
	d := Diagnostic{ErrorCode: "E210_BUILD_FAILED", File: f.Path, Span: Span{Line: 1, Col: 1}, Message: err.Error()}
	m := codegenPos.FindStringSubmatch(err.Error())
	if m == nil {
		return d
	}
	d.Message = m[3]
	line, _ := strconv.Atoi(m[1])
	col, _ := strconv.Atoi(m[2])
	for _, fn := range f.Funcs {
		if fn.File != "" && fn.File != f.Path {
			if line > 0 {
				d.Message += fmt.Sprintf(" (line %d, column %d of one of the program's files)", line, col)
			}
			return d
		}
	}
	if line > 0 {
		d.Span = Span{Line: line, Col: col}
	}
	return d
}

// uncheckedNopanic lists the `nopanic` clauses that are not proven, for commands that only print.
func uncheckedNopanic(f *File) []string {
	var out []string
	proven := map[string]bool{}
	for _, r := range f.Nopanic {
		if len(r.Gaps) == 0 {
			proven[fmt.Sprintf("%s:%d:%d", r.Fn.Name, r.Ct.Span.Line, r.Ct.Span.Col)] = true
		}
	}
	for _, fn := range f.Funcs {
		for _, ct := range fn.Contracts {
			if !fn.Imported && isNopanic(ct) && !proven[fmt.Sprintf("%s:%d:%d", fn.Name, ct.Span.Line, ct.Span.Col)] {
				file := fn.File
				if file == "" {
					file = f.Path
				}
				out = append(out, fmt.Sprintf("%s:%d:%d: warning: `nopanic` on %q is not proven; `aionc check` says why",
					file, ct.Span.Line, ct.Span.Col, fn.Name))
			}
		}
	}
	return out
}
