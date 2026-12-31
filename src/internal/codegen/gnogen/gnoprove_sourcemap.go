package gnogen

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// AionSourceLoc maps a generated Gno line/clause back to its originating `.ao` source location.
type AionSourceLoc struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	EndCol  int    `json:"end_col,omitempty"`
	Kind    string `json:"kind"` // "struct_inv", "fn", "requires", "ensures", "preserves", "decreases", "nopanic", "invariant", "proof_assert", "stmt"
	Func    string `json:"func,omitempty"`
	GnoLine int    `json:"gno_line"`
	GnoText string `json:"gno_text,omitempty"`
}

// GnoSourceMap links every emitted Gno line (post-gofmt) and every function contract/statement
// back to exact Aion `.ao` file, line, and column coordinates.
type GnoSourceMap struct {
	Lines    map[int]AionSourceLoc
	ByFunc   map[string][]AionSourceLoc
	FnHeader map[string]AionSourceLoc
}

// GnoEmitResult holds lowered Gno source along with its exact `.ao` <-> `.gno` source map.
type GnoEmitResult struct {
	Source    string
	SourceMap *GnoSourceMap
}

type rawGnoLocEntry struct {
	section string // "hdr" or "fn"
	rawLine int    // 1-based line within its section buffer
	loc     AionSourceLoc
}

func stripAllWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// alignSourceMapAfterGofmt aligns pre-gofmt section line entries to exact 1-based line numbers
// in the final `format.Source` output.
func alignSourceMapAfterGofmt(hdrSrc, fnSrc, formattedSrc string, rawEntries []rawGnoLocEntry) *GnoSourceMap {
	sm := &GnoSourceMap{
		Lines:    map[int]AionSourceLoc{},
		ByFunc:   map[string][]AionSourceLoc{},
		FnHeader: map[string]AionSourceLoc{},
	}
	hdrLineCount := strings.Count(hdrSrc, "\n")
	rawLines := strings.Split(hdrSrc+fnSrc, "\n")
	fmtLines := strings.Split(formattedSrc, "\n")

	// Map each 1-based raw line -> 1-based formatted line in monotone order.
	rawToFmt := make([]int, len(rawLines)+1)
	fi := 0
	for ri := 0; ri < len(rawLines); ri++ {
		rn := stripAllWhitespace(rawLines[ri])
		if rn == "" {
			if fi < len(fmtLines) {
				rawToFmt[ri+1] = fi + 1
			}
			continue
		}
		matched := false
		for scan := fi; scan < len(fmtLines); scan++ {
			if stripAllWhitespace(fmtLines[scan]) == rn {
				rawToFmt[ri+1] = scan + 1
				fi = scan + 1
				matched = true
				break
			}
		}
		if !matched {
			// Fallback if gofmt broke/merged a token slightly: match leading prefix.
			prefix := rn
			if len(prefix) > 16 {
				prefix = prefix[:16]
			}
			for scan := fi; scan < len(fmtLines); scan++ {
				if strings.Contains(stripAllWhitespace(fmtLines[scan]), prefix) {
					rawToFmt[ri+1] = scan + 1
					fi = scan + 1
					matched = true
					break
				}
			}
		}
		if !matched && fi < len(fmtLines) {
			rawToFmt[ri+1] = fi + 1
		}
	}

	for _, e := range rawEntries {
		combinedRaw := e.rawLine
		if e.section == "fn" {
			combinedRaw = hdrLineCount + e.rawLine
		}
		gnoLine := combinedRaw
		if combinedRaw >= 1 && combinedRaw < len(rawToFmt) && rawToFmt[combinedRaw] > 0 {
			gnoLine = rawToFmt[combinedRaw]
		}
		loc := e.loc
		loc.GnoLine = gnoLine
		if gnoLine >= 1 && gnoLine <= len(fmtLines) {
			loc.GnoText = strings.TrimSpace(fmtLines[gnoLine-1])
		}
		sm.Lines[gnoLine] = loc
		if loc.Func != "" {
			sm.ByFunc[loc.Func] = append(sm.ByFunc[loc.Func], loc)
			if loc.Kind == "fn" {
				sm.FnHeader[loc.Func] = loc
			}
		}
	}
	return sm
}

// LookupLine maps a 1-based `.gno` line to its exact `.ao` location (or nearest preceding
// mapped line in the same function/block).
func (sm *GnoSourceMap) LookupLine(gnoLine int) (AionSourceLoc, bool) {
	if sm == nil || gnoLine <= 0 {
		return AionSourceLoc{}, false
	}
	if loc, ok := sm.Lines[gnoLine]; ok && loc.Line > 0 {
		return loc, true
	}
	// Search slightly backwards for synthetic lines (e.g. closing brace or auto-frame lines).
	for back := 1; back <= 12 && gnoLine-back >= 1; back++ {
		if loc, ok := sm.Lines[gnoLine-back]; ok && loc.Line > 0 {
			return loc, true
		}
	}
	return AionSourceLoc{}, false
}

var (
	reViperAssertion = regexp.MustCompile(`Assertion\s+(.+?)\s+might not hold`)
	reViperPrecond   = regexp.MustCompile(`Precondition of\s+([A-Za-z_][A-Za-z0-9_]*)\s+might not hold`)
	reViperLoopInv   = regexp.MustCompile(`Loop invariant\s+(.+?)\s+might not`)
	reViperOverflow  = regexp.MustCompile(`(?:&&|<=?)\s*([^&<=;]+?)\s*<=?\s*9223372036854775807`)
	reViperBoundsFn  = regexp.MustCompile(`bounds\(([^)]+)\)`)
	reUnitGnoLine    = regexp.MustCompile(`(?:[^\s:"]*/)?unit\.gno:(\d+)`)
)

func normalizeSpecSnippet(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "// @")
	s = strings.TrimPrefix(s, "//@")
	s = strings.TrimSpace(s)
	for _, kw := range []string{"ensures ", "requires ", "invariant ", "assert ", "preserves ", "decreases "} {
		s = strings.TrimPrefix(s, kw)
	}
	// Normalize result0/result1 -> result and remove whitespace for robust matching.
	s = strings.ReplaceAll(s, "result0", "result")
	s = strings.ReplaceAll(s, "int64(", "(")
	return stripAllWhitespace(s)
}

func matchEntryBySnippet(entries []AionSourceLoc, kind, snippet string) (AionSourceLoc, bool) {
	want := normalizeSpecSnippet(snippet)
	if want == "" {
		return AionSourceLoc{}, false
	}
	// Exact normalized match first.
	for _, e := range entries {
		if kind != "" && e.Kind != kind {
			continue
		}
		if normalizeSpecSnippet(e.GnoText) == want {
			return e, true
		}
	}
	// Substring match (handles conjunctive `ensures a && b` where Viper reports only `b`).
	for _, e := range entries {
		if kind != "" && e.Kind != kind {
			continue
		}
		gt := normalizeSpecSnippet(e.GnoText)
		if gt != "" && (strings.Contains(gt, want) || strings.Contains(want, gt)) {
			return e, true
		}
	}
	return AionSourceLoc{}, false
}

// ResolveDiagnostic pinpoints the exact `.ao` file, line, and column for a gnoprove diagnostic.
// For Viper/Silicon verification failures where gnoprove only reports the function header line,
// this matches the failing clause/assertion/overflow/callee back to the exact `.ao` contract
// or statement line.
func (sm *GnoSourceMap) ResolveDiagnostic(d gnoproveJSONDiag, fallbackFile string) AionSourceLoc {
	if sm == nil {
		return AionSourceLoc{File: fallbackFile, Line: 1, Col: 1}
	}
	entries := sm.ByFunc[d.Func]
	if len(entries) > 0 && (d.Kind == "verification_failure" || d.Kind == "vacuity") {
		msg := d.Message
		gen := d.Generated
		low := strings.ToLower(msg + " " + gen)

		// 1. Postcondition failure -> pinpoint exact `ensures` clause in `.ao`.
		if strings.Contains(msg, "Postcondition") {
			if m := reViperAssertion.FindStringSubmatch(msg); len(m) == 2 {
				if loc, ok := matchEntryBySnippet(entries, "ensures", m[1]); ok {
					return loc
				}
			}
			if gen != "" {
				if loc, ok := matchEntryBySnippet(entries, "ensures", gen); ok {
					return loc
				}
			}
		}

		// 2. Loop invariant failure -> pinpoint exact `invariant` clause in `.ao`.
		if strings.Contains(msg, "Loop invariant") {
			if m := reViperLoopInv.FindStringSubmatch(msg); len(m) == 2 {
				if loc, ok := matchEntryBySnippet(entries, "invariant", m[1]); ok {
					return loc
				}
			}
			if gen != "" {
				if loc, ok := matchEntryBySnippet(entries, "invariant", gen); ok {
					return loc
				}
			}
		}

		// 3. Callee precondition failure -> pinpoint exact call-site statement in `.ao`.
		if m := reViperPrecond.FindStringSubmatch(msg); len(m) == 2 {
			callee := m[1] + "("
			for _, e := range entries {
				if e.Kind == "stmt" && strings.Contains(e.GnoText, callee) {
					return e
				}
			}
		}

		// 4. Overflow / division-by-zero -> pinpoint exact arithmetic statement in `.ao`.
		if strings.Contains(low, "overflow") || strings.Contains(low, "bounds(") || strings.Contains(low, "9223372036854775807") {
			if m := reViperBoundsFn.FindStringSubmatch(msg + " " + gen); len(m) == 2 {
				if loc, ok := matchEntryBySnippet(entries, "stmt", m[1]); ok {
					return loc
				}
			}
			if m := reViperOverflow.FindStringSubmatch(msg + " " + gen); len(m) == 2 {
				if loc, ok := matchEntryBySnippet(entries, "stmt", m[1]); ok {
					return loc
				}
			}
			// Also match arithmetic operator statements (`+`, `-`, `*`) in body.
			for _, op := range []string{"+", "*", "-", "/"} {
				if strings.Contains(gen, op) || strings.Contains(msg, " "+op+" ") {
					for _, e := range entries {
						if e.Kind == "stmt" && strings.Contains(e.GnoText, op) {
							return e
						}
					}
				}
			}
		}
		if strings.Contains(low, "division by zero") || strings.Contains(low, "divisor") {
			for _, e := range entries {
				if e.Kind == "stmt" && (strings.Contains(e.GnoText, "/") || strings.Contains(e.GnoText, "%")) {
					return e
				}
			}
		}

		// 5. Explicit `proof_assert(...)` failure -> pinpoint exact `proof_assert` line in `.ao`.
		if strings.Contains(msg, "Assert might fail") {
			if m := reViperAssertion.FindStringSubmatch(msg); len(m) == 2 {
				if loc, ok := matchEntryBySnippet(entries, "proof_assert", m[1]); ok {
					return loc
				}
			}
			if gen != "" {
				if loc, ok := matchEntryBySnippet(entries, "proof_assert", gen); ok {
					return loc
				}
			}
		}

		// 6. Vacuity -> pinpoint first `requires` clause if present.
		if d.Kind == "vacuity" {
			for _, e := range entries {
				if e.Kind == "requires" {
					return e
				}
			}
		}
	}

	if loc, ok := sm.LookupLine(d.Line); ok {
		return loc
	}
	if d.Func != "" {
		if loc, ok := sm.FnHeader[d.Func]; ok {
			return loc
		}
	}
	return AionSourceLoc{File: fallbackFile, Line: 1, Col: 1}
}

// rewriteGnoRefsInText replaces temp `unit.gno:<line>` references with `<aionFile>:<aionLine>`.
func (sm *GnoSourceMap) rewriteGnoRefsInText(s string) string {
	if sm == nil || !strings.Contains(s, "unit.gno:") {
		return s
	}
	return reUnitGnoLine.ReplaceAllStringFunc(s, func(m string) string {
		sub := reUnitGnoLine.FindStringSubmatch(m)
		if len(sub) != 2 {
			return m
		}
		n, err := strconv.Atoi(sub[1])
		if err != nil {
			return m
		}
		if loc, ok := sm.LookupLine(n); ok && loc.File != "" && loc.Line > 0 {
			return loc.File + ":" + strconv.Itoa(loc.Line)
		}
		return m
	})
}

// adaptHintToAion translates gnoprove's Gno-flavored remediation hints into native Aion contract syntax.
func adaptHintToAion(hint string) string {
	if hint == "" {
		return ""
	}
	r := strings.NewReplacer(
		"`//@ requires`", "`requires`",
		"`//@ ensures`", "`ensures`",
		"`//@ invariant`", "`invariant`",
		"`//@ owns(...)`", "`mut` parameter",
		"`//@ reads(...)`", "read-only parameter",
		"`//@ nopanic`", "`nopanic`",
	)
	return r.Replace(hint)
}

// parseGnoproveCounterexample converts gnoprove's `where` assignment string
// (e.g. `a = 9223372036854775807, b = 1`) into a structured JSON-friendly map.
func parseGnoproveCounterexample(where string) map[string]any {
	where = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(where), "where:"))
	if where == "" {
		return nil
	}
	out := map[string]any{}
	for _, part := range strings.Split(where, ",") {
		part = strings.TrimSpace(part)
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" {
			continue
		}
		if iv, err := strconv.ParseInt(v, 10, 64); err == nil {
			out[k] = iv
		} else if bv, err := strconv.ParseBool(v); err == nil {
			out[k] = bv
		} else {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// remapSARIFToAion rewrites temp `unit.gno` artifact URIs and line numbers inside
// a SARIF 2.1.0 report back to exact `.ao` source files, lines, and columns.
func remapSARIFToAion(raw []byte, sm *GnoSourceMap, defaultFile string) []byte {
	if sm == nil || len(raw) == 0 {
		return raw
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw
	}
	runs, ok := doc["runs"].([]any)
	if !ok {
		return raw
	}
	for _, rAny := range runs {
		run, ok := rAny.(map[string]any)
		if !ok {
			continue
		}
		results, ok := run["results"].([]any)
		if !ok {
			continue
		}
		for _, resAny := range results {
			res, ok := resAny.(map[string]any)
			if !ok {
				continue
			}
			msgText := ""
			if msgObj, ok := res["message"].(map[string]any); ok {
				if t, ok := msgObj["text"].(string); ok {
					msgText = sm.rewriteGnoRefsInText(adaptHintToAion(t))
					msgObj["text"] = msgText
				}
			}
			locs, ok := res["locations"].([]any)
			if !ok {
				continue
			}
			for _, lAny := range locs {
				lObj, ok := lAny.(map[string]any)
				if !ok {
					continue
				}
				phys, ok := lObj["physicalLocation"].(map[string]any)
				if !ok {
					continue
				}
				gnoLine := 0
				if reg, ok := phys["region"].(map[string]any); ok {
					if sl, ok := reg["startLine"].(float64); ok {
						gnoLine = int(sl)
					}
				}
				// Try clause-aware resolution if message begins with `<func>: `.
				var fnName string
				if colon := strings.Index(msgText, ": "); colon > 0 && !strings.ContainsAny(msgText[:colon], " \t") {
					fnName = msgText[:colon]
				}
				mapped := sm.ResolveDiagnostic(gnoproveJSONDiag{
					Kind:    "verification_failure",
					Line:    gnoLine,
					Func:    fnName,
					Message: msgText,
				}, defaultFile)
				if mapped.File != "" {
					uri := filepath.ToSlash(mapped.File)
					phys["artifactLocation"] = map[string]any{"uri": uri}
				}
				if mapped.Line > 0 {
					reg := map[string]any{"startLine": mapped.Line}
					if mapped.Col > 0 {
						reg["startColumn"] = mapped.Col
					}
					phys["region"] = reg
				}
			}
		}
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return raw
	}
	return append(out, '\n')
}
