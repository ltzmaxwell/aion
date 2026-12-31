package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSwitchIntWithFloatLiteralCase(t *testing.T) {
	src := `package main

func pick(n i64) i64 {
	switch n {
	case 1.5:
		return 7
	default:
		return 0
	}
}

func main() i64 {
	assert(pick(1) == 0, "1 must not match 1.5")
	assert(pick(2) == 0, "2 must not match 1.5")
	print_str("FLIT_SWITCH_OK\n")
	return 0
}
`
	tmp := t.TempDir()
	path := filepath.Join(tmp, "flit_switch.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, noOpt := range []bool{false, true} {
		out, err, _, _ := compileAndRunConformance(t, path, nil, false, noOpt, "")
		if err != nil {
			t.Fatalf("noOpt=%v failed: %v\n%s", noOpt, err, out)
		}
		if strings.TrimSpace(out) != "FLIT_SWITCH_OK" {
			t.Fatalf("noOpt=%v unexpected stdout: %q", noOpt, out)
		}
	}
}
