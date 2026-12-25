package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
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

	more []Diagnostic // other errors of the same run that do not follow from this one
}

// joinDiags makes one diagnostic of all: the first, which carries the others. The copies of a
// generic function repeat its errors; one of each is kept.
func joinDiags(all []Diagnostic) *Diagnostic {
	seen := map[string]bool{}
	all = slices.DeleteFunc(all, func(d Diagnostic) bool {
		key := d.Error()
		was := seen[key]
		seen[key] = true
		return was
	})
	if len(all) == 0 {
		return nil
	}
	d := all[0]
	d.more = append(append([]Diagnostic(nil), d.more...), all[1:]...)
	return &d
}

// each returns d without its companions, followed by them.
func (d Diagnostic) each() []Diagnostic {
	all := append([]Diagnostic{d}, d.more...)
	all[0].more = nil
	return all
}

func (d Diagnostic) Error() string {
	d = d.withSourceNames()
	return fmt.Sprintf("%s:%d:%d: [%s] %s%s", d.File, d.Span.Line, d.Span.Col, d.ErrorCode, d.Message, exampleText(d.Counterexample))
}

// exampleText lists the values of a counterexample: `; for example a=0, b=1`.
func exampleText(ce map[string]any) string {
	if len(ce) == 0 {
		return ""
	}
	parts := make([]string, 0, len(ce))
	for k, v := range ce {
		parts = append(parts, fmt.Sprintf("%s=%v", k, v))
	}
	sort.Strings(parts)
	return "; for example " + strings.Join(parts, ", ")
}

// withSourceNames hides the compiler's internal local names (see scope_names.go).
func (d Diagnostic) withSourceNames() Diagnostic {
	d.Message = messageText(d.Message)
	d.SuggestedEdit = messageText(d.SuggestedEdit)
	if len(d.Counterexample) > 0 {
		ce := make(map[string]any, len(d.Counterexample))
		for k, v := range d.Counterexample {
			if !strings.HasPrefix(k, "tmp"+shadowMark) { // the parser's own names
				ce[sourceNames(k)] = v
			}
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

// printDiagnostic prints d and the errors found with it, one line (or JSON object) each.
func printDiagnostic(d Diagnostic, asJSON bool) {
	const most = 20 // of the text form; more help nobody
	for i, one := range d.each() {
		switch {
		case asJSON:
			b, _ := json.Marshal(one)
			fmt.Fprintln(os.Stdout, string(b))
		case i == most:
			fmt.Fprintf(os.Stderr, "and %d more errors\n", len(d.more)+1-most)
			return
		default:
			fmt.Fprintln(os.Stderr, one.Error())
		}
	}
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
