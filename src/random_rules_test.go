package main

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// addRules gives most structs one or two rules that their zero value keeps.
func (p *mprog) addRules(seed int64) (any bool) {
	r := rand.New(rand.NewSource(seed ^ 0x5ead))
	var rule func(place string, t *mtype, depth int) []string
	rule = func(place string, t *mtype, depth int) (out []string) {
		switch t.kind {
		case "int":
			return []string{place + " <= 5", place + " >= 0", place + " != 7", place + " + 3 > 0", place + " <= 100"}
		case "str", "slice":
			return []string{"len(" + place + ") <= 2", "len(" + place + ") != 1"}
		case "bool":
			return []string{"!" + place}
		case "struct":
			for _, f := range t.fields {
				if depth < 2 {
					out = append(out, rule(place+"."+f.name, f.t, depth+1)...)
				}
			}
		}
		return out
	}
	for _, t := range p.types {
		t.rules = nil
		if t.kind != "struct" || r.Intn(4) == 0 {
			continue
		}
		all := rule("x", t, 0)
		for n := 1 + r.Intn(2); n > 0 && len(all) > 0; n-- {
			a := all[r.Intn(len(all))]
			if r.Intn(4) == 0 {
				a += " || " + all[r.Intn(len(all))]
			}
			t.rules, any = append(t.rules, a), true
		}
	}
	return any
}

// TestRandomStructRules: removing the proven checks changes nothing in programs whose structs have
// rules, and the Gno output says the same. AION_RANDOM_N and AION_RANDOM_SEED work as in
// TestRandomPrograms.
func TestRandomStructRules(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	number := func(name string, def int) int {
		if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return n
		}
		return def
	}
	n, first := number("AION_RANDOM_N", 60), number("AION_RANDOM_SEED", 1)
	rb := &randomBench{t: t, cc: cc, gno: true, rules: true, tally: map[string]int{}}
	const batch = 60
	for at := 0; at < n; at += batch {
		var cases []*randomCase
		var wg sync.WaitGroup
		made := make([]*randomCase, batch)
		slots := make(chan bool, 8)
		for i := at; i < min(n, at+batch); i++ {
			seed, dir := int64(first+i), t.TempDir()
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				slots <- true
				defer func() { <-slots }()
				for try := int64(0); try < 8; try++ { // a rule that is always broken is refused
					p := randomProg(seed)
					if !p.addRules(seed + try<<32) {
						return
					}
					if c := p.answer(seed, i-at); c == nil {
						return
					} else if ok, why := c.allowed(dir); ok {
						made[i-at] = c
						return
					} else if why != "" && !strings.Contains(why, "struct invariant of") && !strings.Contains(why, "E320_CLOSURE_COPY_CHANGED") && !strings.Contains(why, "E102_MUT_ALIAS") {
						t.Errorf("seed %d: %s\n%s", seed, why, c.rule.code)
						return
					}
				}
			}(i)
		}
		wg.Wait()
		for _, c := range made {
			if c != nil {
				cases = append(cases, c)
			}
		}
		for _, f := range rb.ask(cases, "") {
			t.Errorf("seed %d: %s\n%s", f.c.seed, f.text, f.c.rule.code)
		}
	}
	t.Log(fmt.Sprint(rb.tally))
}
