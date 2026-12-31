package main

import (
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// calm asks for `nopanic` on every function, takes it back where it is not proven, and returns
// how many functions keep it. It is -1 when the program itself is refused.
func (p *mprog) calm(dir string) int {
	for _, f := range p.fns {
		f.nopanic = true
	}
	for {
		b := &ruleBench{dir: dir}
		u, _, d, stage := b.prove("calm", useEverything(p.text())+ruleMain)
		if d != nil && stage != "nopanic" {
			return -1
		}
		unproven := map[int]bool{}
		for _, r := range u.File.Nopanic {
			if len(r.Gaps) > 0 {
				unproven[r.Ct.Span.Line] = true
			}
		}
		kept, again := 0, false
		for _, f := range p.fns {
			if f.nopanic && unproven[f.calmLine] {
				f.nopanic, again = false, true
			} else if f.nopanic {
				kept++
			}
		}
		if !again {
			return kept
		}
	}
}

// inputPool makes values of any type. Refs of one type are often the same object.
type inputPool struct {
	r    *rand.Rand
	refs map[*mtype][]*mshared
	deep int
}

func (c *inputPool) value(t *mtype) (v mval, ok bool) {
	c.deep++
	defer func() { c.deep-- }()
	switch t.kind {
	case "int", "bool":
		return randomInputs(c.r, t), true
	case "str":
		return []string{"", "a", "ab", "xyz"}[c.r.Intn(4)], true
	case "float":
		return []float64{0, 1, -0.5, 1.25}[c.r.Intn(4)], true
	case "struct":
		l := &mlist{}
		for _, f := range t.fields {
			v, ok := c.value(f.t)
			if !ok {
				return nil, false
			}
			l.e = append(l.e, v)
		}
		return l, true
	case "slice":
		l := &mlist{}
		for n := c.r.Intn(4); n > 0 && c.deep < 5; n-- {
			v, ok := c.value(t.elem)
			if !ok {
				return nil, false
			}
			l.e = append(l.e, v)
		}
		return l, true
	case "map":
		return t.zero(), true
	case "enum":
		i := c.r.Intn(len(t.fields))
		if t.fields[i].t == nil {
			return &mchoice{n: i}, true
		}
		v, ok := c.value(t.fields[i].t)
		return &mchoice{n: i, p: v}, ok
	case "ref":
		old := c.refs[t]
		if len(old) > 0 && c.r.Intn(2) == 0 {
			return old[c.r.Intn(len(old))], true
		} else if c.deep > 3 || c.r.Intn(3) == 0 {
			return (*mshared)(nil), true
		}
		v, ok := c.value(t.elem)
		if !ok {
			return nil, false
		}
		s := &mshared{s: v.(*mlist)}
		c.refs[t] = append(c.refs[t], s)
		return s, true
	}
	return nil, false
}

// inputsFor makes the arguments of one call of fn, if it has only values that can be made here.
func inputsFor(fn *mfunc, r *rand.Rand) (args []mval, ok bool) {
	c := &inputPool{r: r, refs: map[*mtype][]*mshared{}}
	ps := fn.ps
	if fn.recv != nil {
		ps = append([]mparam{*fn.recv}, ps...)
	}
	for _, p := range ps {
		v, ok := c.value(p.t)
		if !ok || fn.generic {
			return nil, false
		}
		args = append(args, v)
	}
	return args, true
}

func inputText(fn *mfunc, in []mval) (out string) {
	var show func(v mval) string
	show = func(v mval) string {
		switch x := v.(type) {
		case *mlist:
			var es []string
			for _, e := range x.e {
				es = append(es, show(e))
			}
			return "{" + strings.Join(es, " ") + "}"
		case *mshared:
			if x == nil {
				return "nil"
			}
			return fmt.Sprintf("%p", x)
		case *mchoice:
			return fmt.Sprintf("variant %d %v", x.n, x.p)
		}
		return fmt.Sprint(v)
	}
	for _, v := range in {
		out += show(v) + "; "
	}
	return out
}

// TestRandomNopanic: no function with a proven `nopanic` may stop. AION_RANDOM_N and
// AION_RANDOM_SEED work as in TestRandomPrograms.
func TestRandomNopanic(t *testing.T) {
	number := func(name string, def int) int {
		if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return n
		}
		return def
	}
	n, first := number("AION_RANDOM_N", 60), number("AION_RANDOM_SEED", 1)
	var mu sync.Mutex
	var wg sync.WaitGroup
	refused, proven, all := 0, 0, 0
	slots := make(chan bool, 8)
	for i := 0; i < n; i++ {
		seed := int64(first + i)
		dir := t.TempDir()
		wg.Add(1)
		slots <- true
		go func() {
			defer func() { <-slots; wg.Done() }()
			var p *mprog
			kept := -1
			for more := 6; more >= 0 && kept < 0; more -= 2 { // a short function is often plainly wrong
				if p = randomProgWith(seed, more); p.answer(seed, 0) != nil {
					kept = p.calm(dir)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if kept < 0 {
				refused++
				return
			}
			proven += kept
			all += len(p.fns)
			r := rand.New(rand.NewSource(seed))
			for _, fn := range p.fns {
				for i := 0; fn.nopanic && i < 60; i++ {
					in, ok := inputsFor(fn, r)
					if !ok {
						break
					}
					said := inputText(fn, in)
					m := &machine{}
					if p.runFn(m, fn, in); len(m.alarms) > 0 {
						t.Errorf("seed %d: %s, input %s\n%s", seed, m.alarms[0], said, useEverything(p.text()))
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	t.Log(fmt.Sprintf("%d of %d functions are proven `nopanic`, %d programs refused", proven, all, refused))
	if proven*10 < all {
		t.Errorf("too few proofs to show anything")
	}
}
