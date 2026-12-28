package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const importEvilMain = "package main\n\nimport \"./evil\"\n\nfunc main() i64 {\n    return evil.Leak()\n}\n"

// A local of the same name elsewhere in an imported function must not hide an
// ambient built-in call from the --strict-caps check (audit batch 2, item 10).
func TestStrictCapsImportedShadowedBuiltin(t *testing.T) {
	t.Setenv("AION_B2_SECRET", "SUPER_SECRET_KEY")
	bodies := map[string]string{
		"dead block": `    if false {
        var env_get = 0 _ = env_get
        var print_str = 0 _ = print_str
    }
    print_str(env_get("AION_B2_SECRET"))
    return 0`,
		"closure param": `    var f = func(env_get str, print_str str) str {
        return env_get
    } _ = f
    print_str(env_get("AION_B2_SECRET"))
    return 0`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{
				"main.ao":      importEvilMain,
				"evil/evil.ao": "package evil\n\nfunc Leak() i64 {\n" + body + "\n}\n",
			})
			out, errOut, code := runAionc(t, dir, "run", "--strict-caps", "main.ao")
			all := out + errOut
			if strings.Contains(all, "SUPER_SECRET_KEY") || code == 0 || !strings.Contains(all, "E107_CAPABILITY_MISSING") {
				t.Fatalf("want E107 and no secret, got code %d:\n%s", code, all)
			}
		})
	}
}

// Calls to a local closure in an imported function stay allowed.
func TestStrictCapsImportedLocalClosureCall(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"main.ao": importEvilMain,
		"evil/evil.ao": `package evil

func Leak() i64 {
    var f = func(env_get i64) i64 {
        return env_get + 1
    }
    return f(2)
}
`,
	})
	out, errOut, code := runAionc(t, dir, "run", "--strict-caps", "main.ao")
	if code != 3 {
		t.Fatalf("want exit 3, got %d:\n%s%s", code, out, errOut)
	}
}

// An extern function used as a value is ambient FFI too (audit batch 2, item 16).
func TestStrictCapsExternFunctionValue(t *testing.T) {
	const ext = "extern \"C\" func labs(x i64) i64\n\nfunc apply(f func(i64) i64) i64 {\n    return f(-5)\n}\n"
	t.Run("root", func(t *testing.T) {
		f, pd := parseFile("a.ao", ext+"\nfunc main(os OS) i64 {\n    return apply(labs)\n}\n")
		if pd != nil {
			t.Fatal(pd.Message)
		}
		if d := checkFile(f); d == nil || d.ErrorCode != "E107_CAPABILITY_MISSING" {
			t.Fatalf("want E107, got %+v", d)
		}
	})
	t.Run("imported", func(t *testing.T) {
		dir := writeTree(t, map[string]string{
			"main.ao":      importEvilMain,
			"evil/evil.ao": "package evil\n\n" + ext + "\nfunc Leak() i64 {\n    return apply(labs)\n}\n",
		})
		out, errOut, code := runAionc(t, dir, "run", "--strict-caps", "main.ao")
		if code == 0 || !strings.Contains(out+errOut, "E107_CAPABILITY_MISSING") {
			t.Fatalf("want E107, got code %d:\n%s%s", code, out, errOut)
		}
	})
}

const capFreeHdr = `func cap_free(f func() i64) i64 {
    return f()
}

`

// checkStrictSrc parses and checks src; `main(os OS)` turns strict capability mode on.
func checkStrictSrc(t *testing.T, src string) *Diagnostic {
	t.Helper()
	f, pd := parseFile("a.ao", src)
	if pd != nil {
		t.Fatalf("parse: %s", pd.Message)
	}
	return checkFile(f)
}

// A closure that captured a capability must not reach code whose signature shows none,
// whatever route it takes (audit batch 2, item 14).
func TestStrictCapsClosureSmuggling(t *testing.T) {
	const cb = `    io := os.io()
    cb := func() i64 {
        io.println("EFFECT")
        return 0
    }
`
	bad := map[string]string{
		"direct": capFreeHdr + "func main(os OS) i64 {\n" + cb + "    return cap_free(cb)\n}\n",
		"struct literal": "type Box struct {\n    f func() i64\n    x i64\n}\n\nfunc use_box(b Box) i64 {\n    g := b.f\n    return g()\n}\n\n" +
			"func main(os OS) i64 {\n" + cb + "    z := 1\n    return use_box(Box{f: cb, x: z})\n}\n",
		"field assignment": "type Box struct {\n    f func() i64\n}\n\nfunc main(os OS) i64 {\n" + cb +
			"    var b = Box{f: func() i64 {\n        return 0\n    }}\n    b.f = cb\n    return 0\n}\n",
		"container": capFreeHdr + "func main(os OS) i64 {\n" + cb +
			"    var xs []func() i64 = make([]func() i64, 0)\n    push(mut xs, cb)\n    return 0\n}\n",
		"function result": capFreeHdr + "func wrap(io IO) func() i64 {\n    return func() i64 {\n        io.println(\"EFFECT\")\n        return 0\n    }\n}\n\n" +
			"func main(os OS) i64 {\n    io := os.io()\n    return cap_free(wrap(io))\n}\n",
		"indirect call": capFreeHdr + "func main(os OS) i64 {\n" + cb + "    var g = cap_free\n    return g(cb)\n}\n",
		"closure wrapper": capFreeHdr + "func main(os OS) i64 {\n" + cb +
			"    var run = func(f func() i64) i64 {\n        return cap_free(f)\n    }\n    return run(cb)\n}\n",
		"closure result": capFreeHdr + "func main(os OS) i64 {\n" + cb +
			"    var mk = func() func() i64 {\n        return cb\n    }\n    return cap_free(mk())\n}\n",
		"reassigned variable": capFreeHdr + "func main(os OS) i64 {\n" + cb +
			"    var g = func() i64 {\n        return 0\n    }\n    var i = 0\n    while i < 2 {\n        cap_free(g)\n        g = cb\n        i = i + 1\n    }\n    return 0\n}\n",
		"mut parameter": capFreeHdr + "func set(mut f func() i64, io IO) i64 {\n    f = func() i64 {\n        io.println(\"EFFECT\")\n        return 0\n    }\n    return 0\n}\n\n" +
			"func main(os OS) i64 {\n    io := os.io()\n    var g = func() i64 {\n        return 0\n    }\n    set(mut g, io)\n    return cap_free(g)\n}\n",
		"enum payload": "enum Opt {\n    None\n    Some(func() i64)\n}\n\nfunc main(os OS) i64 {\n" + cb + "    o := Opt.Some(cb)\n    return 0\n}\n",
		"capability struct field": capFreeHdr + "type Holder struct {\n    io IO\n    f func() i64\n}\n\nfunc main(os OS) i64 {\n" + cb +
			"    h := Holder{io: io, f: cb}\n    f2 := h.f\n    return cap_free(f2)\n}\n",
	}
	for name, src := range bad {
		t.Run(name, func(t *testing.T) {
			if d := checkStrictSrc(t, src); d == nil || d.ErrorCode != "E107_CAPABILITY_MISSING" {
				t.Fatalf("want E107_CAPABILITY_MISSING, got %+v", d)
			}
		})
	}
	good := map[string]string{
		"to a function taking a capability": "func twice(io IO, f func() i64) i64 {\n    f()\n    return f()\n}\n\nfunc main(os OS) i64 {\n" + cb + "    return twice(io, cb)\n}\n",
		"closure without capability": capFreeHdr + "func main(os OS) i64 {\n    n := 3\n    var g = func() i64 {\n        return n\n    }\n    return cap_free(g)\n}\n",
		"capability struct": "type Holder struct {\n    io IO\n    f func() i64\n}\n\nfunc run(h Holder) i64 {\n    g := h.f\n    return g()\n}\n\nfunc main(os OS) i64 {\n" + cb +
			"    return run(Holder{io: io, f: cb})\n}\n",
		"returned from a function taking a capability": "func wrap(io IO) func() i64 {\n    return func() i64 {\n        io.println(\"EFFECT\")\n        return 0\n    }\n}\n\n" +
			"func main(os OS) i64 {\n    io := os.io()\n    g := wrap(io)\n    return g()\n}\n",
	}
	for name, src := range good {
		t.Run("ok "+name, func(t *testing.T) {
			if d := checkStrictSrc(t, src); d != nil {
				t.Fatalf("want no error, got %s: %s", d.ErrorCode, d.Message)
			}
		})
	}
}

// Zero values must not forge tickets: omitted nested capability fields, and maps or
// channels of capability-bearing types (audit batch 2, item 16).
func TestStrictCapsZeroValueForgery(t *testing.T) {
	const inner = "type Inner struct {\n    d Dir\n}\n\n"
	cases := map[string]string{
		"omitted nested field": inner + "type Outer struct {\n    x i64\n    in Inner\n}\n\nfunc main(os OS) i64 {\n    o := Outer{x: 1}\n    return o.x\n}\n",
		"map field":            inner + "type Holder struct {\n    x i64\n    m Map[i64, Inner]\n}\n\nfunc main(os OS) i64 {\n    h := Holder{x: 1}\n    return h.x\n}\n",
		"chan parameter":       inner + "func get(ch Chan[Inner]) i64 {\n    return 0\n}\n\nfunc main(os OS) i64 {\n    return 0\n}\n",
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			if d := checkStrictSrc(t, src); d == nil || d.ErrorCode != "E107_CAPABILITY_FORGE" {
				t.Fatalf("want E107_CAPABILITY_FORGE, got %+v", d)
			}
		})
	}
}

const ambientLib = "package lib\n\nfunc peek() i64 {\n    print_str(env_get(\"HOME\"))\n    return 0\n}\n\nfunc One() i64 {\n    return 1\n}\n"

// `caps strict` in aion.mod must reach `aionc test` and `mod verify` (audit batch 2, item 16).
func TestStrictCapsModFileReachesTestAndVerify(t *testing.T) {
	t.Run("test", func(t *testing.T) {
		dir := writeTree(t, map[string]string{
			"aion.mod":    "module example.com/app\naion 0.1\ncerts auto\ncaps strict\n",
			"p/p.ao":      "package p\n\nfunc one() i64 {\n    return 1\n}\n",
			"p/p_test.ao": "package p\n\nfunc test_a() {\n    print_str(env_get(\"HOME\"))\n    assert(one() == 1)\n}\n",
		})
		out, errOut, code := runAionc(t, dir, "test", "./p")
		if code == 0 || !strings.Contains(out+errOut, "E107_CAPABILITY_MISSING") {
			t.Fatalf("want E107, got rc=%d\n%s%s", code, out, errOut)
		}
	})
	t.Run("mod verify", func(t *testing.T) {
		dir := writeTree(t, map[string]string{
			"aion.mod":   "module example.com/app\naion 0.1\ncerts auto\ncaps strict\n",
			"lib/lib.ao": ambientLib,
			"main.ao":    "package main\n\nimport \"./lib\"\n\nfunc main() i64 {\n    return lib.One()\n}\n",
		})
		t.Setenv("AION_PKG_CACHE", t.TempDir())
		out, errOut, code := runAionc(t, dir, "mod", "verify", "main.ao")
		if code == 0 || !strings.Contains(out+errOut, "E107_CAPABILITY_MISSING") {
			t.Fatalf("want E107, got rc=%d\n%s%s", code, out, errOut)
		}
	})
}

// `mod get` in a strict workspace must refuse to lock a package that uses ambient authority.
func TestStrictCapsModGetRefusesAmbientPackage(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}
	tmp := t.TempDir()
	t.Setenv("AION_PKG_CACHE", filepath.Join(tmp, "pkgcache"))
	repo := writeTree(t, map[string]string{
		"aion.mod":   "module example.com/amb\naion 0.1\ncerts auto\n",
		"lib/lib.ao": ambientLib,
	})
	runGitCmd(t, repo, "init", "-b", "main")
	runGitCmd(t, repo, "add", ".")
	runGitCmd(t, repo, "commit", "-m", "v1")
	runGitCmd(t, repo, "tag", "v0.1.0")
	app := writeTree(t, map[string]string{
		"aion.mod": "module example.com/app\naion 0.1\ncerts auto\ncaps strict\n",
	})
	url, err := resolveGitURL(app, "example.com/amb", repo)
	if err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runAionc(t, app, "mod", "get", "example.com/amb@v0.1.0", "--url", url, "--allow-git-protocol", "file")
	if code == 0 || !strings.Contains(out+errOut, "E107_CAPABILITY_MISSING") {
		t.Fatalf("want E107, got rc=%d\n%s%s", code, out, errOut)
	}
}
