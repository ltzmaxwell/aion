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
	return fmt.Sprintf("%s:%d:%d: [%s] %s", d.File, d.Span.Line, d.Span.Col, d.ErrorCode, d.Message)
}

func printDiagnostic(d Diagnostic, asJSON bool) {
	if asJSON {
		b, _ := json.Marshal(d)
		fmt.Fprintln(os.Stdout, string(b))
		return
	}
	fmt.Fprintln(os.Stderr, d.Error())
}
