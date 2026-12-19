package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ViperSourceLoc records an exact 1:1 link between a generated Viper IVL line
// and its originating `.ao` file, line, column, obligation category, and AST node.
type ViperSourceLoc struct {
	File      string `json:"file"`
	Line      int    `json:"line"`
	Col       int    `json:"col"`
	EndCol    int    `json:"end_col,omitempty"`
	Kind      string `json:"kind"` // "fn", "requires", "ensures", "preserves", "decreases", "invariant", "struct_inv", "proof_assert", "overflow", "unary_neg", "bounds", "div0", "shift", "nil_ref", "callee_pre", "exit_rule", "stmt"
	Func      string `json:"func,omitempty"`
	VprLine   int    `json:"vpr_line"`
	VprText   string `json:"vpr_text,omitempty"`
	IntType   string `json:"int_type,omitempty"` // for overflow/div0/unary_neg elision typing
	InvIdx    int    `json:"inv_idx,omitempty"`  // loop invariant index for ProofElisions
	ASTNode   any    `json:"-"`                  // exact AST node pointer for safe ProofElisions merging

	assumed bool // a declaration: Viper uses it, and checks nothing here
}

// ViperSourceMap links every generated `.vpr` line (and Viper identifier) back
// to exact Aion `.ao` source locations and original variable names.
type ViperSourceMap struct {
	Lines       map[int]ViperSourceLoc      // 1-based .vpr line -> Aion location
	ByFunc      map[string][]ViperSourceLoc // Aion fn name -> entries
	FnHeader    map[string]ViperSourceLoc   // Aion fn name -> fn header loc
	VprFnToAion map[string]string           // Viper method/fn ident -> Aion fn name
	VarToAion   map[string]string           // Viper var ident -> Aion var name
	ChecksByFn  map[string][]ViperSourceLoc // Aion fn name -> safety check entries eligible for --viper-opt
}

// ViperEmitResult holds the emitted Viper IVL source, exact 1:1 SourceMap,
// and accounting of emitted vs skipped functions.
type ViperEmitResult struct {
	Source      string
	SourceMap   *ViperSourceMap
	EmittedFns  []string
	ImportedFns []string
	SkippedFns  []ViperSkippedFn
}

// ViperSkippedFn records any function that could not be lowered (never silent).
type ViperSkippedFn struct {
	Func   string `json:"func"`
	Reason string `json:"reason"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
	Col    int    `json:"col,omitempty"`
}

// ViperMappedDiag represents a Silicon/Carbon diagnostic remapped directly to `.ao`.
type ViperMappedDiag struct {
	Kind           string         `json:"kind"`
	Category       string         `json:"category,omitempty"`
	Rule           string         `json:"rule,omitempty"`
	File           string         `json:"file"`
	Line           int            `json:"line"`
	Col            int            `json:"col"`
	EndCol         int            `json:"end_col,omitempty"`
	Func           string         `json:"func,omitempty"`
	VprLine        int            `json:"vpr_line,omitempty"`
	Message        string         `json:"message"`
	Counterexample map[string]any `json:"counterexample,omitempty"`
	Hint           string         `json:"hint,omitempty"`
	Disputed       bool           `json:"disputed,omitempty"` // the built-in prover proved what fails here
}

type rawViperLocEntry struct {
	section string // "pre", "decl", "fn"
	rawLine int    // 1-based line inside section
	loc     ViperSourceLoc
}

func buildViperSourceMap(preSrc, declSrc, fnSrc string, rawEntries []rawViperLocEntry, vprFnToAion, varToAion map[string]string) *ViperSourceMap {
	sm := &ViperSourceMap{
		Lines:       map[int]ViperSourceLoc{},
		ByFunc:      map[string][]ViperSourceLoc{},
		FnHeader:    map[string]ViperSourceLoc{},
		VprFnToAion: map[string]string{},
		VarToAion:   map[string]string{},
		ChecksByFn:  map[string][]ViperSourceLoc{},
	}
	for k, v := range vprFnToAion {
		sm.VprFnToAion[k] = v
	}
	for k, v := range varToAion {
		sm.VarToAion[k] = v
	}
	preLines := strings.Count(preSrc, "\n")
	declLines := strings.Count(declSrc, "\n")
	allLines := strings.Split(preSrc+declSrc+fnSrc, "\n")

	for _, e := range rawEntries {
		line := e.rawLine
		switch e.section {
		case "decl":
			line = preLines + e.rawLine
		case "fn":
			line = preLines + declLines + e.rawLine
		}
		loc := e.loc
		loc.assumed = e.section != "fn"
		loc.VprLine = line
		if line >= 1 && line <= len(allLines) {
			loc.VprText = strings.TrimSpace(allLines[line-1])
		}
		sm.Lines[line] = loc
		if loc.Func != "" {
			sm.ByFunc[loc.Func] = append(sm.ByFunc[loc.Func], loc)
			if loc.Kind == "fn" {
				sm.FnHeader[loc.Func] = loc
			}
			switch loc.Kind {
			case "overflow", "unary_neg", "bounds", "div0", "shift", "invariant", "simd":
				if loc.ASTNode != nil {
					sm.ChecksByFn[loc.Func] = append(sm.ChecksByFn[loc.Func], loc)
				}
			}
		}
	}
	return sm
}

// LookupVprLine resolves a 1-based Viper IVL line back to its exact `.ao` location.
func (sm *ViperSourceMap) LookupVprLine(vprLine int) (ViperSourceLoc, bool) {
	if sm == nil || vprLine <= 0 {
		return ViperSourceLoc{}, false
	}
	if loc, ok := sm.Lines[vprLine]; ok && loc.Line > 0 {
		return loc, true
	}
	for back := 1; back <= 6 && vprLine-back >= 1; back++ {
		if loc, ok := sm.Lines[vprLine-back]; ok && loc.Line > 0 {
			return loc, true
		}
	}
	return ViperSourceLoc{}, false
}

var (
	// Matches Silicon/Carbon line references like `(unit.vpr@142.5)`, `(unit.vpr@142.5--142.34)`, or `unit.vpr:142:5`.
	reVprAtPos     = regexp.MustCompile(`(?:[^\s:(]*/)?[A-Za-z0-9_.-]+\.vpr@(\d+)(?:\.(\d+))?(?:--\d+(?:\.\d+)?)?`)
	reVprColonPos  = regexp.MustCompile(`(?:[^\s:(]*/)?[A-Za-z0-9_.-]+\.vpr:(\d+)(?::(\d+))?`)
	reVprMethodRef = regexp.MustCompile(`\b(fn_[A-Za-z0-9_]+)\b`)
	reSiliconCexKV = regexp.MustCompile(`(?m)^\s*([A-Za-z_][A-Za-z0-9_]*)\s*(?:->|=)\s*(-?\d+|true|false|null|Seq\([^)]*\))\s*$`)
	reSLF4JLogLine = regexp.MustCompile(`^\d{2}:\d{2}:\d{2}\.\d{3}\s+\[`)
)

// ParseSiliconCarbonErrors parses raw stdout/stderr from Silicon or Carbon into
// exact `.ao`-mapped ViperMappedDiag entries with counterexamples and Aion hints.
func (sm *ViperSourceMap) ParseSiliconCarbonErrors(rawOutput, fallbackFile string) []ViperMappedDiag {
	var diags []ViperMappedDiag
	lines := strings.Split(rawOutput, "\n")

	// Check if standard numbered summary errors (`[0] ...`) are present; if so, skip
	// duplicate internal logger lines (`[assert.failed:...]`, `[postcondition.violated:...]`).
	hasNumberedSummary := false
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "[0] ") {
			hasNumberedSummary = true
			break
		}
	}

	seen := map[string]int{}
	for i := 0; i < len(lines); i++ {
		ln := strings.TrimSpace(lines[i])
		if ln == "" {
			continue
		}
		if reSLF4JLogLine.MatchString(ln) {
			continue
		}
		if hasNumberedSummary && strings.HasPrefix(ln, "[") && strings.Contains(ln, ":") && !strings.HasPrefix(ln, "[0]") {
			// Skip raw internal tag lines like `[assert.failed:assertion.false]` when `[0] ...` follows.
			if idx := strings.IndexByte(ln, ']'); idx > 1 {
				tag := ln[1:idx]
				if _, err := strconv.Atoi(tag); err != nil {
					continue
				}
			}
		}
		isErr := strings.Contains(ln, "might not hold") ||
			strings.Contains(ln, "might fail") ||
			strings.Contains(ln, "might not be preserved") ||
			strings.Contains(ln, "might not terminate") ||
			strings.Contains(ln, "insufficient permission") ||
			strings.Contains(ln, "Typechecker error") ||
			strings.Contains(ln, "Parse error") ||
			strings.Contains(ln, "Consistency error") ||
			strings.Contains(ln, "Verification failed") ||
			strings.HasPrefix(ln, "[") && strings.Contains(ln, "error")

		if !isErr {
			continue
		}
		// Avoid duplicating summary header lines when specific lines follow.
		if strings.HasPrefix(ln, "Silicon found ") || strings.HasPrefix(ln, "Carbon found ") {
			continue
		}

		vprLine := 0
		if m := reVprAtPos.FindStringSubmatch(ln); len(m) >= 2 {
			vprLine, _ = strconv.Atoi(m[1])
		} else if m := reVprColonPos.FindStringSubmatch(ln); len(m) >= 2 {
			vprLine, _ = strconv.Atoi(m[1])
		}

		// Collect any trailing counterexample block lines immediately following this error.
		var cexLines []string
		for j := i + 1; j < len(lines) && j <= i+24; j++ {
			sub := lines[j]
			trim := strings.TrimSpace(sub)
			if trim == "" {
				if len(cexLines) > 0 {
					break
				}
				continue
			}
			if strings.Contains(trim, "might not hold") || strings.Contains(trim, "might fail") ||
				strings.Contains(trim, "Silicon found ") || strings.Contains(trim, "Carbon found ") {
				break
			}
			if strings.HasPrefix(trim, "Counterexample") || strings.Contains(trim, "->") || strings.Contains(trim, " = ") {
				cexLines = append(cexLines, sub)
			}
		}

		loc := ViperSourceLoc{File: fallbackFile, Line: 1, Col: 1}
		if vprLine > 0 {
			if found, ok := sm.LookupVprLine(vprLine); ok {
				loc = found
			}
		}
		if loc.Func == "" {
			if m := reVprMethodRef.FindStringSubmatch(ln); len(m) == 2 {
				if sm != nil {
					if aionFn, ok := sm.VprFnToAion[m[1]]; ok {
						loc.Func = aionFn
						if loc.Line <= 1 {
							if hdr, ok2 := sm.FnHeader[aionFn]; ok2 {
								loc = hdr
							}
						}
					}
				}
			}
		}

		cex := sm.ParseViperCounterexample(strings.Join(cexLines, "\n"))
		cat, rule, hint := classifyViperFailure(ln, loc.Kind)
		cleanMsg := sourceNames(sm.rewriteVprRefsInText(ln))

		d := ViperMappedDiag{
			Kind:           "verification_failure",
			Category:       cat,
			Rule:           rule,
			File:           loc.File,
			Line:           loc.Line,
			Col:            maxInt(1, loc.Col),
			EndCol:         loc.EndCol,
			Func:           loc.Func,
			VprLine:        vprLine,
			Message:        cleanMsg,
			Counterexample: cex,
			Hint:           hint,
		}
		key := fmt.Sprintf("%s:%d:%d:%s", d.File, d.Line, d.VprLine, d.Category)
		if prevIdx, exists := seen[key]; exists {
			// Keep whichever duplicate carries richer counterexample info.
			if len(d.Counterexample) > len(diags[prevIdx].Counterexample) {
				diags[prevIdx] = d
			}
			continue
		}
		seen[key] = len(diags)
		diags = append(diags, d)
	}
	return diags
}

func (sm *ViperSourceMap) ParseViperCounterexample(block string) map[string]any {
	if strings.TrimSpace(block) == "" {
		return nil
	}
	out := map[string]any{}
	for _, m := range reSiliconCexKV.FindAllStringSubmatch(block, -1) {
		if len(m) != 3 {
			continue
		}
		rawVar := m[1]
		if strings.HasPrefix(rawVar, "__") || strings.HasPrefix(rawVar, "$") {
			continue
		}
		name := rawVar
		if sm != nil {
			if orig, ok := sm.VarToAion[rawVar]; ok {
				name = orig
			}
		}
		if strings.HasSuffix(name, "_out") {
			continue
		}
		rawVal := strings.TrimSpace(m[2])
		if iv, err := strconv.ParseInt(rawVal, 10, 64); err == nil {
			out[name] = iv
		} else if bv, err := strconv.ParseBool(rawVal); err == nil {
			out[name] = bv
		} else {
			out[name] = rawVal
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (sm *ViperSourceMap) rewriteVprRefsInText(s string) string {
	if sm == nil {
		return s
	}
	out := reVprAtPos.ReplaceAllStringFunc(s, func(m string) string {
		sub := reVprAtPos.FindStringSubmatch(m)
		if len(sub) >= 2 {
			if n, err := strconv.Atoi(sub[1]); err == nil {
				if loc, ok := sm.LookupVprLine(n); ok && loc.File != "" && loc.Line > 0 {
					return fmt.Sprintf("%s:%d", loc.File, loc.Line)
				}
			}
		}
		return m
	})
	out = reVprMethodRef.ReplaceAllStringFunc(out, func(m string) string {
		if orig, ok := sm.VprFnToAion[m]; ok {
			return orig
		}
		return m
	})
	return out
}

var (
	rePrettyADTField  = regexp.MustCompile(`get_T_[A-Za-z0-9_]+_T_[A-Za-z0-9_]+_f_([A-Za-z0-9_]+)\(([^()]+)\)`)
	rePrettyPRead     = regexp.MustCompile(`__aion_pread_[A-Za-z0-9_]+_([A-Za-z0-9_]+)\(([^()]+)\)`)
	rePrettyPChild    = regexp.MustCompile(`__aion_pchildfn_[A-Za-z0-9_]+_([A-Za-z0-9_]+)\(([^()]+)\)`)
	rePrettyPFn       = regexp.MustCompile(`\bpfn_([A-Za-z0-9_]+)\(`)
	rePrettyStructInv = regexp.MustCompile(`__aion_inv_([A-Za-z0-9_]+)\(`)
	rePrettyIfaceRef  = regexp.MustCompile(`__iface_refines_([A-Za-z0-9_]+)`)
)

// prettifyViperExpr renders internal Viper ADT/predicate/ghost names back into readable Aion syntax
// for developer-facing diagnostic hints (while preserving raw assertions in Message for precision).
func prettifyViperExpr(msg string) string {
	out := msg
	for i := 0; i < 4; i++ {
		next := rePrettyADTField.ReplaceAllString(out, "$2.$1")
		next = rePrettyPRead.ReplaceAllString(next, "$2.$1")
		next = rePrettyPChild.ReplaceAllString(next, "$2.$1")
		if next == out {
			break
		}
		out = next
	}
	out = rePrettyPFn.ReplaceAllString(out, "$1(")
	out = strings.ReplaceAll(out, "res0", "result")
	out = strings.ReplaceAll(out, "_out.", ".")
	out = regexp.MustCompile(`\b([A-Za-z0-9_]+)_in\.([A-Za-z0-9_]+)\b`).ReplaceAllString(out, "old($1.$2)")
	out = strings.ReplaceAll(out, "_in.", ".")
	return out
}

func classifyViperFailure(msg, locKind string) (category, rule, hint string) {
	low := strings.ToLower(msg)
	pretty := prettifyViperExpr(msg)
	prettySuffix := ""
	if pretty != msg {
		if idx := strings.Index(pretty, "Assertion "); idx >= 0 {
			frag := pretty[idx:]
			if cut := strings.Index(frag, " ("); cut > 0 {
				frag = frag[:cut]
			}
			prettySuffix = " [Aion: " + strings.TrimSpace(frag) + "]"
		}
	}
	switch {
	case rePrettyIfaceRef.MatchString(msg):
		return "refinement", "aion-viper/liskov-refinement", "concrete method must satisfy its interface behavioral contract" + prettySuffix
	case rePrettyStructInv.MatchString(msg):
		m := rePrettyStructInv.FindStringSubmatch(msg)
		return "invariant", "aion-viper/struct-invariant", fmt.Sprintf("ensure struct `%s` invariant holds after field mutation%s", m[1], prettySuffix)
	case locKind == "overflow" || locKind == "unary_neg" || strings.Contains(low, "ini8") || strings.Contains(low, "ini16") ||
		strings.Contains(low, "ini32") || strings.Contains(low, "ini64") || strings.Contains(low, "inu8") ||
		strings.Contains(low, "inu16") || strings.Contains(low, "inu32") || strings.Contains(low, "inu64") || strings.Contains(low, "overflow"):
		return "overflow", "aion-viper/overflow", "add upper/lower bounds in `requires` / `invariant`, or use `wrap_add`/`wrap_sub`/`wrap_mul` if wrapping is intended" + prettySuffix
	case locKind == "bounds" || strings.Contains(low, "bounds"):
		return "bounds", "aion-viper/bounds", "prove `0 <= i && i < len(s)` via `requires` or a loop `invariant`" + prettySuffix
	case locKind == "div0" || strings.Contains(low, "div0") || strings.Contains(low, "divisor"):
		return "div0", "aion-viper/div-by-zero", "require the divisor to be non-zero (`requires b != 0`) and guard `MIN / -1` for signed division" + prettySuffix
	case locKind == "shift" || strings.Contains(low, "shift"):
		return "shift", "aion-viper/shift-range", "ensure shift count satisfies `0 <= b && b < 64`" + prettySuffix
	case locKind == "nil_ref" || strings.Contains(low, "null"):
		return "nil_ref", "aion-viper/nil-deref", "guard `Ref[T]` dereference with `!is_nil(r)` or `requires r != nil`" + prettySuffix
	case locKind == "ensures" || strings.Contains(low, "postcondition"):
		return "postcondition", "aion-viper/postcondition", "strengthen `requires` / loop `invariant` or fix the return expression so `ensures` holds on all paths" + prettySuffix
	case locKind == "invariant" || strings.Contains(low, "loop invariant"):
		return "invariant", "aion-viper/loop-invariant", "ensure the loop `invariant` holds on entry and is preserved across every loop iteration (including `continue`)" + prettySuffix
	case locKind == "decreases" || strings.Contains(low, "terminate"):
		return "termination", "aion-viper/termination", "provide a strictly decreasing non-negative `decreases` measure" + prettySuffix
	case locKind == "callee_pre" || strings.Contains(low, "precondition"):
		return "precondition", "aion-viper/callee-precondition", "establish the callee's `requires` before the call site" + prettySuffix
	case locKind == "proof_assert" || strings.Contains(low, "assert might fail"):
		return "assertion", "aion-viper/proof-assert", "add missing intermediate facts or loop `invariant` needed for `proof_assert`" + prettySuffix
	default:
		return "verification", "aion-viper/verification-failure", "strengthen `requires` / `invariant` or inspect the Z3 counterexample" + prettySuffix
	}
}

// BuildViperSARIF builds a SARIF 2.1.0 report directly with `.ao` artifact URIs and line/col regions.
func BuildViperSARIF(diags []ViperMappedDiag, defaultFile string) []byte {
	results := make([]map[string]any, 0, len(diags))
	rulesSeen := map[string]bool{}
	rules := make([]map[string]any, 0)

	for _, d := range diags {
		ruleID := d.Rule
		if ruleID == "" {
			ruleID = "aion-viper/verification-failure"
		}
		if !rulesSeen[ruleID] {
			rulesSeen[ruleID] = true
			rules = append(rules, map[string]any{
				"id":               ruleID,
				"shortDescription": map[string]any{"text": "Aion Viper formal verification check: " + ruleID},
			})
		}
		file := d.File
		if file == "" {
			file = defaultFile
		}
		msgText := d.Message
		if d.Func != "" && !strings.HasPrefix(msgText, d.Func+":") {
			msgText = d.Func + ": " + msgText
		}
		if len(d.Counterexample) > 0 {
			keys := make([]string, 0, len(d.Counterexample))
			for k := range d.Counterexample {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, fmt.Sprintf("%s=%v", k, d.Counterexample[k]))
			}
			msgText += " [counterexample: " + strings.Join(parts, ", ") + "]"
		}
		if d.Hint != "" {
			msgText += " (hint: " + d.Hint + ")"
		}
		reg := map[string]any{
			"startLine":   maxInt(1, d.Line),
			"startColumn": maxInt(1, d.Col),
		}
		if d.EndCol > d.Col {
			reg["endColumn"] = d.EndCol
		}
		results = append(results, map[string]any{
			"ruleId":  ruleID,
			"level":   "error",
			"message": map[string]any{"text": msgText},
			"locations": []map[string]any{
				{
					"physicalLocation": map[string]any{
						"artifactLocation": map[string]any{"uri": filepath.ToSlash(file)},
						"region":           reg,
					},
				},
			},
		})
	}

	doc := map[string]any{
		"$schema": "https://json.schemastore.org/sarif-2.1.0.json",
		"version": "2.1.0",
		"runs": []map[string]any{
			{
				"tool": map[string]any{
					"driver": map[string]any{
						"name":           "aionc-viper",
						"informationUri": "https://github.com/ltzmaxwell/aion",
						"rules":          rules,
					},
				},
				"results": results,
			},
		},
	}
	b, _ := json.MarshalIndent(doc, "", "  ")
	return append(b, '\n')
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
