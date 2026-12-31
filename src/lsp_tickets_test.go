package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The editor may offer only ticket methods the compiler has, with their parameters and result.
func TestEditorTicketMethodsExist(t *testing.T) {
	for key, d := range newLSPWorkspace(t.TempDir()).CapMethods() {
		spec, ok := capMethodLookup(d.Container, d.Name, Span{})
		if !ok {
			t.Errorf("%s does not exist", key)
			continue
		}
		params := d.Detail[strings.Index(d.Detail, d.Name+"(")+len(d.Name)+1:]
		n := 0
		if !strings.HasPrefix(params, ")") {
			n = strings.Count(params, ",") + 1
		}
		if n != spec.nArgs || d.Type.Name != spec.ret.Name || d.Type.DType != spec.ret.DType {
			t.Errorf("%s: %s, but it takes %d and gives %s", key, d.Detail, spec.nArgs, formatTypeRefShort(spec.ret))
		}
	}
}

func TestShortCaseNameSaysHowToWriteIt(t *testing.T) {
	refusals(t, "package main\n\nfunc main() i64 {\n    x := ", "\n    _ = x\n    return 0\n}\n", [][2]string{
		{"Ok(1)", "write the type before it, such as `Result[i64, str].Ok`"},
		{"Err(\"x\")", "such as `Result[i64, str].Err`"},
		{"Some(1)", "such as `Option[i64].Some`"},
		{"None", "such as `Option[i64].None`"},
	})
}

// The date in a log line is the real one, not the time since the computer started.
func TestLogTimeIsTheDate(t *testing.T) {
	out, diag := runM84Program(t, `package main

import "std/log"

func main(os OS) i64 {
    _ = log.NewLogger(os.io(), 0, "x").InfoTimed(os.clock(), "hi")
    return 0
}
`, true)
	i := strings.Index(out, "ts_ms=")
	if diag != nil || i < 0 {
		t.Fatalf("%q %v", out, diag)
	}
	var ms int64
	if _, err := fmt.Sscanf(out[i:], "ts_ms=%d", &ms); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(time.UnixMilli(ms)); d < -time.Minute || d > time.Minute {
		t.Fatalf("%q is %v off", out, d)
	}
}
