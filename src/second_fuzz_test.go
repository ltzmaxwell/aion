package main

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// secondTally counts what Viper says about the built-in prover's proofs.
type secondTally struct {
	mu                         sync.Mutex
	files, proofs, confirmed   int
	guarded                    int // confirmed, given that a check left in the program stops it
	removed, removedConfirmed  int
	why, kinds                 map[string]int
	disputes, failed, unlooked []string
}

func newSecondTally() *secondTally {
	return &secondTally{why: map[string]int{}, kinds: map[string]int{}}
}

var (
	assumeMu    sync.Mutex
	assumeLines = map[string]map[int]string{} // by Viper program: the lines to put in another way
	assumeOnce  sync.Once
)

// afterChecks asks again with each failing operation that the program still checks at run time taken
// as passed, as the built-in prover does. It counts fn's proofs that Viper then confirms, or does not.
func (s *secondTally) afterChecks(f *File, obs []Obligation, fn string, cfg ViperConfig) (yes, no int) {
	assumeOnce.Do(func() {
		real := viperExecFn
		viperExecFn = func(path, backend string, c ViperConfig) (string, string, int, error) {
			if raw, err := os.ReadFile(path); err == nil {
				assumeMu.Lock()
				lines := strings.Split(string(raw), "\n")
				for n, put := range assumeLines[string(raw)] {
					lines[n-1] = put
				}
				assumeMu.Unlock()
				_ = os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644)
			}
			return real(path, backend, c)
		}
	})
	cfg.Incremental = false
	for try := 0; try < 25; try++ {
		_, info, em, d := runViperVerify(f, cfg)
		if d != nil && (d.ErrorCode != "E311_VIPER_FAILED" || info == nil || em == nil || len(info.Diagnostics) == 0) {
			return 0, 0
		}
		own, lines := 0, strings.Split(em.Source, "\n")
		put := map[int]string{}
		for _, x := range info.Diagnostics {
			if x.Func != "" && x.Func != fn && !strings.Contains(x.Func, fn) {
				continue // a method is verified on its own
			}
			own++
			if x.Disputed {
				s.disputes = append(s.disputes, fmt.Sprintf("%s:%d %s: after checks: %s", f.Path, x.Line, fn, x.Message))
				return 0, 0
			}
			if x.VprLine < 1 || x.VprLine > len(lines) {
				return 0, 0
			}
			switch l := strings.TrimSpace(lines[x.VprLine-1]); {
			case strings.HasPrefix(l, "assert "):
				put[x.VprLine] = "assume " + strings.TrimPrefix(l, "assert ")
			case strings.HasPrefix(l, "ensures ") && strings.HasPrefix(x.Message, "Postcondition"):
				put[x.VprLine] = "// " + l
			default:
				return 0, 0
			}
		}
		if own == 0 {
			info.Verdict, info.VerifiedFns = "verified", []string{fn}
			noteLooked(info, em)
			got, _ := confirm(f, obs, info)
			for _, o := range got {
				if o.Fn == fn && o.ConfirmedBy != "" {
					yes++
				} else if o.Fn == fn && builtinProved(o) {
					no++
				}
			}
			return yes, no
		}
		assumeMu.Lock()
		old := assumeLines[em.Source]
		if old == nil {
			old = map[int]string{}
			assumeLines[em.Source] = old
		}
		grew := false
		for n, l := range put {
			grew = grew || old[n] == ""
			old[n] = l
		}
		assumeMu.Unlock()
		if !grew {
			return 0, 0
		}
	}
	return 0, 0
}

// ask puts f's own functions to Viper: all at once, and one by one when that fails.
func (s *secondTally) ask(name string, f *File, obs []Obligation, keep func(string) bool) {
	s.mu.Lock()
	s.files++
	s.mu.Unlock()
	cfg := defaultViperConfig()
	cfg.Enabled = true
	fns := map[string]bool{}
	for _, o := range obs {
		if builtinProved(o) && keep(o.Fn) {
			fns[o.Fn] = true
		}
	}
	for fn := range fns {
		if d := f.funcNamed(fn); d == nil || d.Ghost || d.Imported {
			delete(fns, fn)
		}
	}
	if len(fns) == 0 {
		return
	}
	one := func(set map[string]bool) bool {
		c := cfg
		c.OnlyFns = set
		vobs, info, _, d := runViperVerify(f, c)
		s.mu.Lock()
		defer s.mu.Unlock()
		if d != nil {
			if len(set) > 1 {
				return false
			}
			for fn := range set {
				if yes, no := s.afterChecks(f, obs, fn, c); yes > 0 {
					s.proofs, s.guarded = s.proofs+yes+no, s.guarded+yes
					s.why["not looked at, after another failure"] += no
					continue
				}
				why := "the function has another failure in Viper"
				switch {
				case d.ErrorCode != "E311_VIPER_FAILED":
					why = d.ErrorCode
				case strings.Contains(d.Message, disputeNote):
					why = "disputed"
					s.disputes = append(s.disputes, fmt.Sprintf("%s:%d %s: %s", name, d.Span.Line, fn, d.Message))
				}
				if why != "disputed" {
					s.failed = append(s.failed, fmt.Sprintf("%s:%d %s: %s %.300s", name, d.Span.Line, fn, d.ErrorCode, d.Message))
				}
				for _, o := range obs {
					if o.Fn == fn && builtinProved(o) {
						w := why
						if why == "disputed" && o.Line != d.Span.Line {
							w = "the function has another failure in Viper"
						}
						s.proofs++
						s.why[w]++
						s.kinds[o.Kind+": no"]++
					}
				}
			}
			return true
		}
		merged := applyTier2Discharge(obs, info.VerifiedFns, "viper-silicon", vobs)
		all, _ := confirm(f, obs, info)
		_, open := confirm(f, obs, info)
		for _, u := range open {
			if set[u.Fn] {
				s.proofs++
				s.why[u.Why]++
				s.kinds[u.Kind+": no"]++
				if u.Why == whyNotSeen {
					s.unlooked = append(s.unlooked, fmt.Sprintf("%s:%d %s: proven by the built-in prover only: %s %s", name, u.Line, u.Fn, u.Kind, u.Claim))
				}
			}
		}
		for i, o := range all {
			if !set[o.Fn] {
				continue
			}
			if o.ConfirmedBy != "" {
				s.proofs, s.confirmed = s.proofs+1, s.confirmed+1
				s.kinds[o.Kind+": yes"]++
			}
			if o.Status != "proven" && merged[i].Status == "proven" {
				seen := false
				for _, l := range info.Looked()[o.Fn] {
					seen = seen || isPromise(l, o)
				}
				if !seen {
					s.unlooked = append(s.unlooked, fmt.Sprintf("%s:%d %s: called proven by Viper without a look: %s %s", name, o.Line, o.Fn, o.Kind, o.Claim))
				}
			}
		}
		r := removedByBuiltin(f, obs, info)
		for fn := range set {
			s.removed += r.Unconfirmed[fn]
		}
		s.removed, s.removedConfirmed = s.removed+r.Confirmed, s.removedConfirmed+r.Confirmed
		return true
	}
	if one(fns) {
		return
	}
	for fn := range fns {
		one(map[string]bool{fn: true})
	}
}

func (f *File) funcNamed(name string) *FnDecl {
	for _, fn := range f.Funcs {
		if fn.Name == name {
			return fn
		}
	}
	return nil
}

func (s *secondTally) log(t *testing.T) {
	t.Logf("%d programs: %d built-in proofs, %d confirmed; not confirmed: %v", s.files, s.proofs, s.confirmed, s.why)
	t.Logf("not counted above as confirmed: %d that hold where the run-time checks before them passed", s.guarded)
	t.Logf("by kind: %v", s.kinds)
	t.Logf("removed run-time checks in verified functions: %d, confirmed %d", s.removed, s.removedConfirmed)
	for _, l := range [][]string{s.disputes, s.failed, s.unlooked} {
		for _, x := range l {
			t.Log(x)
		}
	}
}

// TestSecondProverOver judges the programs and packages named in AION_SECOND_OVER.
func TestSecondProverOver(t *testing.T) {
	over := strings.Fields(os.Getenv("AION_SECOND_OVER"))
	if len(over) == 0 {
		t.Skip("set AION_SECOND_OVER to files or package directories")
	}
	needLiveSilicon(t)
	s := newSecondTally()
	sideBySide(len(over), func(i int) {
		certs, clean, d, err := autoProveDeps(over[i], nil)
		if d != nil || err != nil {
			t.Logf("SKIP %s: %+v %v", over[i], d, err)
			return
		}
		defer clean()
		u, d, err := loadUnit(over[i], certs)
		if err == nil && d == nil {
			d = checkFile(u.File)
		}
		var obs []Obligation
		if err == nil && d == nil {
			obs, d = proveFile(u.File)
		}
		if d != nil || err != nil {
			t.Logf("SKIP %s: %+v %v", over[i], d, err)
			return
		}
		s.ask(over[i], u.File, obs, func(string) bool { return true })
	})
	s.log(t)
	if len(s.disputes) > 0 {
		t.Errorf("%d disputes", len(s.disputes))
	}
}

// randomProgram writes a program the built-in prover accepts, and names the function to look at.
func randomProgram(kind string, seed int64, i int, path string) (src, own string) {
	switch kind {
	case "promises", "straight":
		body, _ := genFuzzCase(seed, i, "")
		if kind == "straight" && strings.Contains(body, " for ") {
			return "", "" // Viper knows a loop only by its invariant, so it can say less there
		}
		if kept, why := settleCase(path, useEverything(body)); why == "" {
			return fuzzPreamble + kept + "func main() i64 { return 0 }\n", fmt.Sprintf("c%d", i)
		}
	case "rules":
		src, _ = rulesProgram(seed, false)
		return src, "body"
	case "stops":
		g := &stopGen{r: rand.New(rand.NewSource(seed))}
		for try := 0; try < 400; try++ {
			text, _ := g.fn(i)
			text = useEverything(text)
			if _, body, _ := strings.Cut(text, "\n{\n"); regexp.MustCompile(`\b[rq]\b|defer`).MatchString(body) {
				continue // Viper refuses reads through a second name for an object
			}
			src := stopHead + text + "func main() i64 { return 0 }\n"
			if u, _, d, _ := proveSource(path, src); d == nil && refuseNopanic(u.File) == nil {
				return src, fmt.Sprintf("np%d", i)
			}
		}
	}
	return "", ""
}

// TestSecondProverFuzz asks Viper about random functions that the built-in prover accepted.
func TestSecondProverFuzz(t *testing.T) {
	needLiveSilicon(t)
	n, seed, kinds := 8, int64(5), []string{"promises", "stops"} // "rules" takes minutes
	if testing.Short() {
		n = 4
	}
	if v := os.Getenv("AION_SECOND_FUZZ"); v != "" { // "<programs> <seed> [<kind>]"
		kind := ""
		if got, err := fmt.Sscan(v, &n, &seed, &kind); got < 2 {
			t.Fatal(err)
		}
		if kind != "" {
			kinds = []string{kind}
		}
	}
	s, dir := newSecondTally(), t.TempDir()
	sideBySide(n, func(i int) {
		path := filepath.Join(dir, fmt.Sprintf("case%d.ao", i))
		src, own := randomProgram(kinds[i%len(kinds)], seed*100003+int64(i), i, path)
		if src == "" {
			return
		}
		u, obs, d, _ := proveSource(path, src)
		if d != nil {
			if kinds[i%len(kinds)] != "rules" { // these may break a rule for certain
				t.Errorf("%+v", d)
			}
			return
		}
		s.ask(path, u.File, obs, func(fn string) bool { return fn == own })
	})
	s.log(t)
	if keep := os.Getenv("AION_SECOND_KEEP"); keep != "" {
		_ = os.Rename(dir, keep)
	}
	if s.confirmed == 0 {
		t.Error("nothing was confirmed, so the test shows nothing")
	}
}
