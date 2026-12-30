package diag

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"aionc/internal/names"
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

	More []Diagnostic `json:"-"` // other errors of the same run that do not follow from this one
}

// JoinDiags makes one diagnostic of all: the first, which carries the others. The copies of a
// generic function repeat its errors; one of each is kept.
func JoinDiags(all []Diagnostic) *Diagnostic {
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
	d.More = append(append([]Diagnostic(nil), d.More...), all[1:]...)
	return &d
}

// Each returns d without its companions, followed by them.
func (d Diagnostic) Each() []Diagnostic {
	all := append([]Diagnostic{d}, d.More...)
	all[0].More = nil
	return all
}

func (d Diagnostic) Error() string {
	d = d.WithSourceNames()
	return fmt.Sprintf("%s:%d:%d: [%s] %s%s", d.File, d.Span.Line, d.Span.Col, d.ErrorCode, d.Message, ExampleText(d.Counterexample))
}

// ExampleText lists the values of a counterexample: `; for example a=0, b=1`.
func ExampleText(ce map[string]any) string {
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

// WithSourceNames hides the compiler's internal local names.
func (d Diagnostic) WithSourceNames() Diagnostic {
	d.Message = names.MessageText(d.Message)
	d.SuggestedEdit = names.MessageText(d.SuggestedEdit)
	if len(d.Counterexample) > 0 {
		ce := make(map[string]any, len(d.Counterexample))
		for k, v := range d.Counterexample {
			if !strings.HasPrefix(k, "tmp"+names.ShadowMark) { // the parser's own names
				ce[names.SourceNames(k)] = v
			}
		}
		d.Counterexample = ce
	}
	return d
}

// MarshalJSON keeps internal names out of every JSON output (CLI, editor, MCP).
func (d Diagnostic) MarshalJSON() ([]byte, error) {
	type plain Diagnostic
	return json.Marshal(plain(d.WithSourceNames()))
}

// PrintDiagnostic prints d and the errors found with it, one line (or JSON object) each.
func PrintDiagnostic(d Diagnostic, asJSON bool) {
	const most = 20 // of the text form; more help nobody
	for i, one := range d.Each() {
		switch {
		case asJSON:
			b, _ := json.Marshal(one)
			fmt.Fprintln(os.Stdout, string(b))
		case i == most:
			fmt.Fprintf(os.Stderr, "and %d more errors\n", len(d.More)+1-most)
			return
		default:
			fmt.Fprintln(os.Stderr, one.Error())
		}
	}
}
