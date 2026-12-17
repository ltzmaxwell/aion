package main

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestPortEvalComparesHonestly(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	say := func(body string) string {
		return "package main\n\nfunc main(os OS) {\n\tio := os.io()\n\t" + body + "\n}\n"
	}
	cases := []struct {
		name, ao, py string
		args         []string
		code         int
		want         string
	}{
		{"same", say(`io.println("1 2.5 -3")`), "print(1, 2.5, -3.0)", nil, 0, `"status":"pass"`},
		{"big integers differ", say(`io.println("9007199254740993")`), "print(9007199254740992)", []string{"--tol", "0"}, 1, `"aion_val":9007199254740993`},
		{"big integer against float", say(`io.println("9007199254740993")`), "print(9007199254740992.0)", []string{"--tol", "0.5"}, 1, "E401_PORT_MISMATCH"},
		{"beyond i64", say(`io.println("18446744073709551615")`), "print(2**64-1)", []string{"--tol", "0"}, 0, `"max_abs_diff":0`},
		{"big integers within tolerance", say(`io.println("9007199254740993")`), "print(9007199254740992)", []string{"--tol", "1"}, 0, `"max_abs_diff":1`},
		{"two spellings of one float", say(`io.println("0.10000000000000001")`), "print(0.1)", []string{"--tol", "0"}, 0, `"max_abs_diff":0`},
		{"nothing printed", say(`let x = 1`), "pass", nil, 1, "neither program printed a number"},
		{"nan value", say(`io.println("nan")`), "print(float('nan'))", nil, 1, `"aion_val":"NaN"`},
		{"one infinity", say(`io.println("inf")`), "print(1.0)", nil, 1, `"max_abs_diff":"Infinity"`},
		{"nan tolerance", say(`io.println("1")`), "print(5)", []string{"--tol", "nan"}, 2, "tolerance"},
		{"infinite tolerance", say(`io.println("1")`), "print(5)", []string{"--tol", "inf"}, 2, "tolerance"},
		{"negative tolerance", say(`io.println("1")`), "print(1)", []string{"--tol", "-1"}, 2, "tolerance"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{"p.ao": tc.ao, "p.py": tc.py + "\n"})
			out, errOut, code := runAionc(t, dir, append([]string{"port-eval", "--json", "p.ao", "p.py"}, tc.args...)...)
			if code != tc.code || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d, want %d with %q\nstdout: %s\nstderr: %s", code, tc.code, tc.want, out, errOut)
			}
			if !json.Valid([]byte(out)) {
				t.Errorf("--json printed %q", out)
			}
		})
	}
}
