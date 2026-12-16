package main

import (
	"encoding/json"
	"fmt"
	"os"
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
