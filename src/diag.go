package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
)

type Span struct {
	Line   int `json:"line"`
	Col    int `json:"col"`
	EndCol int `json:"end_col"`
}

type Diagnostic struct {
	ErrorCode      string         `json:"error_code"`
	File           string         `json:"file"`
	Span           Span           `json:"span"`
	Message        string         `json:"message"`
	Counterexample map[string]any `json:"counterexample,omitempty"`
	SuggestedEdit  string         `json:"suggested_edit,omitempty"`
}

func (d Diagnostic) Error() string {
	d = d.withSourceNames()
	return fmt.Sprintf("%s:%d:%d: [%s] %s", d.File, d.Span.Line, d.Span.Col, d.ErrorCode, d.Message)
}

// withSourceNames hides the compiler's internal local names (see scope_names.go).
func (d Diagnostic) withSourceNames() Diagnostic {
	d.Message = sourceNames(d.Message)
	d.SuggestedEdit = sourceNames(d.SuggestedEdit)
	if len(d.Counterexample) > 0 {
		ce := make(map[string]any, len(d.Counterexample))
		for k, v := range d.Counterexample {
			ce[sourceNames(k)] = v
		}
		d.Counterexample = ce
	}
	return d
}

// MarshalJSON keeps internal names out of every JSON output (CLI, editor, MCP).
func (d Diagnostic) MarshalJSON() ([]byte, error) {
	type plain Diagnostic
	return json.Marshal(plain(d.withSourceNames()))
}

func printDiagnostic(d Diagnostic, asJSON bool) {
	if asJSON {
		b, _ := json.Marshal(d)
		fmt.Fprintln(os.Stdout, string(b))
		return
	}
	fmt.Fprintln(os.Stderr, d.Error())
}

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
		if len(r.gaps) == 0 {
			proven[fmt.Sprintf("%s:%d:%d", r.fn.Name, r.ct.Span.Line, r.ct.Span.Col)] = true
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
