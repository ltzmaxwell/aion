//go:build unix

package viperrun

import "aionc/internal/sandbox"

func sbplQuote(s string) (string, error)            { return sandbox.SBPLQuote(s) }
func canonicalSandboxPath(p string) (string, error) { return sandbox.CanonicalPath(p) }
func appendAncestorLiterals(seen map[string]bool, out *[]string, p string) {
	sandbox.AppendAncestorLiterals(seen, out, p)
}
