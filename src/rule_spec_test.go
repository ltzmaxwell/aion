package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// specEntries is every list item, table row and paragraph of SPEC.md §1-§8, by line number,
// and the section of each. Only fenced `ebnf` grammar blocks are skipped; an unclosed `ebnf`
// fence returns a non-nil error so normative prose can never silently escape coverage.
func specEntries(spec string) (out, sections map[int]string, err error) {
	out, sections = map[int]string{}, map[int]string{}
	section, in, table, inEbnf := "", false, false, false
	ebnfStart := 0
	for i, line := range strings.Split(spec, "\n") {
		text := strings.TrimSpace(line)
		if inEbnf {
			if text == "```" {
				inEbnf = false
				continue
			}
			if strings.HasPrefix(text, "```") || strings.HasPrefix(line, "## ") {
				return nil, nil, fmt.Errorf("SPEC.md:%d: unclosed ```ebnf block (hit %q at line %d)", ebnfStart, text, i+1)
			}
			continue
		}
		if text == "```ebnf" {
			inEbnf = true
			ebnfStart = i + 1
			continue
		}
		if m := regexp.MustCompile(`^## §(\d+)`).FindStringSubmatch(line); m != nil {
			in = m[1] <= "8" && len(m[1]) == 1
		}
		if m := regexp.MustCompile(`^##+ (§[\d.]+)`).FindStringSubmatch(line); m != nil {
			section = m[1]
		}
		row := strings.HasPrefix(text, "|")
		head := row && !table // the first row names the columns
		table = row
		if !in || text == "" || strings.HasPrefix(text, "#") || strings.HasPrefix(text, "---") || head || strings.HasPrefix(text, "| :") {
			continue
		}
		out[i+1], sections[i+1] = text, section
	}
	if inEbnf {
		return nil, nil, fmt.Errorf("SPEC.md:%d: unclosed ```ebnf block", ebnfStart)
	}
	return out, sections, nil
}

// Every quote in eval/rules is in SPEC.md, and every rule of SPEC.md §1-§8 is quoted by a
// rule or listed in eval/rules/elsewhere.txt with the reason.
func TestRulesCoverSpec(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../SPEC.md")
	if err != nil {
		t.Fatal(err)
	}
	entries, sections, err := specEntries(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	covered := map[int]bool{}
	mark := func(at, quote string) {
		found := false
		if strings.HasPrefix(quote, "§") {
			for n := range entries {
				if sections[n] == quote {
					covered[n], found = true, true
				}
			}
		}
		for n, text := range entries {
			if strings.Contains(text, quote) {
				covered[n], found = true, true
			}
		}
		if !found {
			t.Errorf("%s: not in SPEC.md §1-§8: %s", at, quote)
		}
	}
	for _, r := range readRules(t) {
		for _, q := range r.quotes {
			mark(r.at, q)
		}
	}
	list, err := os.ReadFile("../eval/rules/elsewhere.txt")
	if err != nil {
		t.Fatal(err)
	}
	for n, line := range strings.Split(string(list), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		at := fmt.Sprintf("elsewhere.txt:%d", n+1)
		quote, why, ok := strings.Cut(line, " => ")
		if !ok || why == "" {
			t.Errorf("%s: want `words of SPEC.md => reason`", at)
			continue
		}
		mark(at, quote)
	}
	for n, text := range entries {
		lead := strings.HasSuffix(strings.Trim(text, "*"), ":") && !strings.HasPrefix(text, "-") // the items follow
		if !covered[n] && !lead {
			t.Errorf("SPEC.md:%d has no rule in eval/rules: %.160s", n, text)
		}
	}
}

// ebnfPendingNonterminals lists grammar nonterminals referenced by earlier sections of SPEC.md
// whose defining EBNF blocks land in later Phase 8 PRs (S2: Types/Generics, S3: Statements/Decls).
// Stale entries fail TestSpecEBNFIntegrity; this map must be empty by S5.
var ebnfPendingNonterminals = map[string]string{
	"Type":      "defined in §2 (PR S2)",
	"TypeArgs":  "defined in §2 (PR S2)",
	"ParamList": "defined in §4 (PR S3)",
	"RetSpec":   "defined in §4 (PR S3)",
	"Contract":  "defined in §4 (PR S3)",
	"Block":     "defined in §4 (PR S3)",
	"PassMode":  "defined in §4 (PR S3)",
}

// TestSpecEBNFIntegrity checks every ```ebnf block in SPEC.md:
//   - all ```ebnf fences are balanced,
//   - every nonterminal is defined at most once,
//   - every referenced nonterminal is defined (or explicitly listed in ebnfPendingNonterminals),
//   - no entry in ebnfPendingNonterminals is stale (already defined or unused),
//   - if Appendix A is present, its ```ebnf block matches the exact concatenation of §1-§8 ```ebnf blocks.
func TestSpecEBNFIntegrity(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../SPEC.md")
	if err != nil {
		t.Fatal(err)
	}
	spec := string(raw)
	var inlineBlocks []string
	var appendixBlocks []string
	inEbnf := false
	inAppendix := false
	ebnfStart := 0
	var cur []string
	for i, line := range strings.Split(spec, "\n") {
		trim := strings.TrimSpace(line)
		if !inEbnf && strings.HasPrefix(line, "## Appendix A") {
			inAppendix = true
		}
		if inEbnf {
			if trim == "```" {
				inEbnf = false
				block := strings.Join(cur, "\n")
				if inAppendix {
					appendixBlocks = append(appendixBlocks, block)
				} else {
					inlineBlocks = append(inlineBlocks, block)
				}
				cur = nil
				continue
			}
			if strings.HasPrefix(trim, "```") || strings.HasPrefix(line, "## ") {
				t.Fatalf("SPEC.md:%d: unclosed ```ebnf block (hit %q at line %d)", ebnfStart, trim, i+1)
			}
			cur = append(cur, line)
			continue
		}
		if trim == "```ebnf" {
			inEbnf = true
			ebnfStart = i + 1
			cur = nil
		}
	}
	if inEbnf {
		t.Fatalf("SPEC.md:%d: unclosed ```ebnf block", ebnfStart)
	}
	if len(inlineBlocks) == 0 {
		t.Fatal("SPEC.md contains no ```ebnf grammar blocks")
	}

	// Parse definitions (LHS = RHS .) and references in inline EBNF blocks.
	defined := map[string]bool{}
	referenced := map[string]bool{}
	lhsRe := regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]*)\s*=(.*)$`)
	tokRe := regexp.MustCompile(`"(?:[^"\\]|\\.)*"|/\*.*?\*/|[A-Za-z][A-Za-z0-9_]*`)

	scanRHS := func(rhs string) {
		for _, tok := range tokRe.FindAllString(rhs, -1) {
			if strings.HasPrefix(tok, `"`) || strings.HasPrefix(tok, `/*`) {
				continue
			}
			referenced[tok] = true
		}
	}

	for _, blk := range inlineBlocks {
		for _, line := range strings.Split(blk, "\n") {
			trim := strings.TrimSpace(line)
			if trim == "" || strings.HasPrefix(trim, "/*") {
				continue
			}
			if m := lhsRe.FindStringSubmatch(trim); m != nil {
				name := m[1]
				if defined[name] {
					t.Errorf("EBNF nonterminal %q defined more than once", name)
				}
				defined[name] = true
				scanRHS(m[2])
			} else {
				scanRHS(trim)
			}
		}
	}

	for ref := range referenced {
		if !defined[ref] && ebnfPendingNonterminals[ref] == "" {
			t.Errorf("EBNF nonterminal %q is referenced but never defined in SPEC.md", ref)
		}
	}
	for pending, why := range ebnfPendingNonterminals {
		if defined[pending] {
			t.Errorf("ebnfPendingNonterminals[%q] (%s) is now defined; remove it from the allowlist", pending, why)
		} else if !referenced[pending] {
			t.Errorf("ebnfPendingNonterminals[%q] (%s) is not referenced in SPEC.md; remove stale entry", pending, why)
		}
	}

	if inAppendix {
		got := strings.TrimSpace(strings.Join(appendixBlocks, "\n\n"))
		want := strings.TrimSpace(strings.Join(inlineBlocks, "\n\n"))
		if got != want {
			t.Errorf("SPEC.md Appendix A EBNF drifted from inline §1-§8 ```ebnf blocks (regenerate Appendix A from inline blocks)")
		}
	}
}
