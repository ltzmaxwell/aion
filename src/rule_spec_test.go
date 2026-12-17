package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// specEntries is every list item, table row and paragraph of SPEC.md §1-§8, by line number,
// and the section of each.
func specEntries(spec string) (out, sections map[int]string) {
	out, sections = map[int]string{}, map[int]string{}
	section, in, table := "", false, false
	for i, line := range strings.Split(spec, "\n") {
		if m := regexp.MustCompile(`^## §(\d+)`).FindStringSubmatch(line); m != nil {
			in = m[1] <= "8" && len(m[1]) == 1
		}
		if m := regexp.MustCompile(`^##+ (§[\d.]+)`).FindStringSubmatch(line); m != nil {
			section = m[1]
		}
		text := strings.TrimSpace(line)
		row := strings.HasPrefix(text, "|")
		head := row && !table // the first row names the columns
		table = row
		if !in || text == "" || strings.HasPrefix(text, "#") || strings.HasPrefix(text, "---") || head || strings.HasPrefix(text, "| :") {
			continue
		}
		out[i+1], sections[i+1] = text, section
	}
	return out, sections
}

// Every quote in eval/rules is in SPEC.md, and every rule of SPEC.md §1-§8 is quoted by a
// rule or listed in eval/rules/elsewhere.txt with the reason.
func TestRulesCoverSpec(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../SPEC.md")
	if err != nil {
		t.Fatal(err)
	}
	entries, sections := specEntries(string(raw))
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
