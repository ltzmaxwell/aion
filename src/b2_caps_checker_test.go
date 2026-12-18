package main

import (
	"strings"
	"testing"
)

const importEvilMain = "package main\n\nimport \"./evil\"\n\nfunc main() i64 {\n    return evil.leak()\n}\n"

// A local of the same name elsewhere in an imported function must not hide an
// ambient built-in call from the --strict-caps check (audit batch 2, item 10).
func TestStrictCapsImportedShadowedBuiltin(t *testing.T) {
	t.Setenv("AION_B2_SECRET", "SUPER_SECRET_KEY")
	bodies := map[string]string{
		"dead block": `    if false {
        var env_get = 0
        var print_str = 0
    }
    print_str(env_get("AION_B2_SECRET"))
    return 0`,
		"closure param": `    var f = func(env_get str, print_str str) str {
        return env_get
    }
    print_str(env_get("AION_B2_SECRET"))
    return 0`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{
				"main.ao":      importEvilMain,
				"evil/evil.ao": "package evil\n\nfunc leak() i64 {\n" + body + "\n}\n",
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

func leak() i64 {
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
			"evil/evil.ao": "package evil\n\n" + ext + "\nfunc leak() i64 {\n    return apply(labs)\n}\n",
		})
		out, errOut, code := runAionc(t, dir, "run", "--strict-caps", "main.ao")
		if code == 0 || !strings.Contains(out+errOut, "E107_CAPABILITY_MISSING") {
			t.Fatalf("want E107, got code %d:\n%s%s", code, out, errOut)
		}
	})
}
