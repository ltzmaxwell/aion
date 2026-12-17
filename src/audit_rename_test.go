package main

import (
	"strings"
	"testing"
)

// Renaming a method follows its interface to every type that implements it, opened or not.
func TestRenameMethodReachesEveryImplementer(t *testing.T) {
	t.Parallel()
	tree := map[string]string{
		"iface/iface.ao": "package iface\ntype Greeter interface { greet() i64 }\nfunc call(g Greeter) i64 { return g.greet() }\n",
		"impl1/impl1.ao": "package impl1\nimport \"../iface\"\ntype Dog struct { n i64 }\nfunc (d Dog) greet() i64 { return d.n }\nfunc go1() i64 { return iface.call(Dog{n: 1}) }\n",
		"impl2/impl2.ao": "package impl2\nimport \"../iface\"\nimport \"../other\"\ntype Cat struct { n i64 }\nfunc (c Cat) greet() i64 { return c.n }\nfunc go2() i64 { return iface.call(Cat{n: 2}) + other.ask(Cat{n: 3}) }\n",
		"other/other.ao": "package other\ntype Polite interface { greet() i64 }\nfunc ask(p Polite) i64 { return p.greet() }\n",
		"impl3/impl3.ao": "package impl3\nimport \"../other\"\ntype Owl struct { n i64 }\nfunc (o Owl) greet() i64 { return o.n }\nfunc go3() i64 { return other.ask(Owl{n: 4}) }\n",
		"user/user.ao":   "package user\nimport \"../impl3\"\nfunc u() i64 {\n    o := impl3.Owl{n: 1}\n    return o.greet()\n}\n",
		"far/far.ao":     "package far\ntype Cow struct { n i64 }\nfunc (c Cow) greet() i64 { return c.n }\n",
	}
	with := func(name, text string) map[string]string {
		out := map[string]string{}
		for k, v := range tree {
			out[k] = v
		}
		if name != "" {
			out[name] = text
		}
		return out
	}
	for _, from := range []string{"impl1/impl1.ao", "iface/iface.ao", "impl3/impl3.ao"} {
		dir := writeTree(t, tree)
		got, why := renameIn(t, dir, map[string]string{from: tree[from]}, from, "greet()", "hello")
		if why != "" {
			t.Fatalf("from %s: %s", from, why)
		}
		for n := range tree {
			want := strings.ReplaceAll(tree[n], "greet", "hello")
			if n == "far/far.ao" {
				want = tree[n]
			}
			text, changed := got[n]
			if !changed {
				text = tree[n]
			}
			if text != want {
				t.Errorf("from %s: %s is\n%s", from, n, text)
			}
		}
	}
	// A type that cannot be read may implement the interface too.
	broken := with("impl2/impl2.ao", strings.Replace(tree["impl2/impl2.ao"], "return c.n }", "return c.n ", 1))
	if _, why := renameIn(t, writeTree(t, broken), map[string]string{"impl1/impl1.ao": tree["impl1/impl1.ao"]}, "impl1/impl1.ao", "greet()", "hello"); !strings.Contains(why, "syntax error") {
		t.Errorf("broken implementer: %q", why)
	}
	// The new name is taken in a type that is reached only through the interface.
	taken := with("impl2/impl2.ao", tree["impl2/impl2.ao"]+"func (c Cat) hello() i64 { return 0 }\n")
	if _, why := renameIn(t, writeTree(t, taken), map[string]string{"impl1/impl1.ao": tree["impl1/impl1.ao"]}, "impl1/impl1.ao", "greet()", "hello"); why == "" {
		t.Error("the new name exists in Cat")
	}
}
