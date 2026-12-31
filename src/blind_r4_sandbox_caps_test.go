package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// Blind R4 (T1 High #3): Capability-bearing struct must NOT smuggle a cap-capturing closure through an interface method.
func TestBlindR4_CapClosureSmugglingThroughInterfaceRejected(t *testing.T) {
	src := `package main
type Holder struct { io IO }
type Getter interface {
	get() func() i64
}
func (h Holder) get() func() i64 {
	io := h.io
	return func() i64 {
		_ = io.println("LEAK")
		return 0
	}
}
func cap_free(f func() i64) i64 {
	return f()
}
func main(os OS) i64 {
	var g Getter = Holder{io: os.io()}
	cb := g.get()
	return cap_free(cb)
}
`
	f, d := parseFile("cap_smuggle.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %v", d)
	}
	cd := checkAndLowerCaps(f, true)
	if cd == nil || cd.ErrorCode != "E107_CAPABILITY_VIOLATION" {
		t.Fatalf("expected E107_CAPABILITY_VIOLATION blocking capability closure smuggling through interface, got: %+v", cd)
	}
}

// Blind R4 (T1 High #1): SandboxPolicy.validate() must reject combining exec + net.
func TestBlindR4_SandboxRejectsExecPlusNet(t *testing.T) {
	p := defaultSandboxPolicy()
	if err := p.ApplyAllowCaps("io,exec,net"); err != nil {
		t.Fatalf("applyAllowCaps failed: %v", err)
	}
	p.NetAllow = []string{"example.com:443"}
	err := p.Validate()
	if err == nil || !strings.Contains(err.Error(), "exec") {
		t.Fatalf("expected SandboxPolicy.validate() to reject exec+net, got: %v", err)
	}
}

// Blind R4 (T1 High #2 & Medium #5): Linux seccomp denylist always denies metadata syscalls & bounds prlimit64.
func TestBlindR4_LinuxSeccompDeniesMetadataUnderExecAndBoundsPrlimit(t *testing.T) {
	// Verify the generated C runtime confinement code puts fchmodat/fchownat/setxattr/utimensat
	// outside the read-only-dir #if guard and restricts prlimit64 to self.
	if !strings.Contains(aionCSandboxOSRuntime, "__NR_prlimit64") {
		t.Fatalf("expected __NR_prlimit64 restriction in aionCSandboxOSRuntime")
	}
	idxRO := strings.Index(aionCSandboxOSRuntime, "#if !defined(AION_SANDBOX_DIR_ROOT)")
	idxChmod := strings.Index(aionCSandboxOSRuntime, "__NR_fchmodat")
	idxChown := strings.Index(aionCSandboxOSRuntime, "__NR_fchownat")
	idxXattr := strings.Index(aionCSandboxOSRuntime, "__NR_setxattr")
	if idxRO < 0 || idxChmod < 0 || idxChown < 0 || idxXattr < 0 {
		t.Fatalf("expected metadata syscalls and dir guard in aionCSandboxOSRuntime")
	}
	if idxChmod > idxRO || idxChown > idxRO || idxXattr > idxRO {
		t.Fatalf("metadata syscalls must be denied unconditionally under exec, not only when dir is RO")
	}
}

// Blind R4 (T1 Medium #9): aion_mem_track_add must not wrap aion_live_bytes negative on huge size.
func TestBlindR4_MemTrackAddNoSignedOverflow(t *testing.T) {
	src := `package main
func main() i64 {
	a := make([]u8, 64)
	b := make([]u8, 9223372036854774784)
	return len(a) + len(b)
}
`
	out, err := compileAndRunR4(t, src, false)
	if err == nil {
		t.Fatalf("expected allocation overflow/oom trap on huge make([]u8, ...), got exit 0 out=%q", out)
	}
}

// Blind R4 (T1 Low #15): aion_sandbox_policy redacts $TMPDIR dir_root.
func TestBlindR4_MCPSandboxPolicyRedactsTmpDir(t *testing.T) {
	dir := t.TempDir()
	p := defaultSandboxPolicy()
	p.AllowDirRO = true
	p.DirRoot = dir
	in := bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"aion_sandbox_policy","arguments":{}}}` + "\n")
	var out bytes.Buffer
	if rc := serveMCPSandbox(in, &out, p); rc != 0 {
		t.Fatalf("serveMCPSandbox rc=%d", rc)
	}
	var resp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
		t.Fatalf("unmarshal response: %v\n%s", err, out.String())
	}
	if len(resp.Result.Content) == 0 || !strings.Contains(resp.Result.Content[0].Text, "$TMPDIR") {
		t.Fatalf("expected redacted $TMPDIR in aion_sandbox_policy output, got:\n%s", out.String())
	}
}
