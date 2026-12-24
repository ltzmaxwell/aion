package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Sandbox checks that planted bugs (eval/mutation) showed no test depended on.

// Every capability method is refused under a policy that grants nothing, and allowed by its grant.
func TestSandboxMutCapMethodTable(t *testing.T) {
	cases := []struct {
		capName, meth string
		grant         func(*SandboxPolicy) // nil: refused whatever is granted
	}{
		{"OS", "io", func(p *SandboxPolicy) { p.AllowIO = true }},
		{"OS", "dir", func(p *SandboxPolicy) { p.AllowDirRO = true }},
		{"OS", "net", func(p *SandboxPolicy) { p.AllowNet = true }},
		{"OS", "clock", func(p *SandboxPolicy) { p.AllowClock = true }},
		{"OS", "rand", func(p *SandboxPolicy) { p.AllowRand = true }},
		{"OS", "csprng_bytes", func(p *SandboxPolicy) { p.AllowRand = true }},
		{"OS", "spawn", func(p *SandboxPolicy) { p.AllowSpawn = true }},
		{"OS", "gpu", func(p *SandboxPolicy) { p.AllowGPU = true }},
		{"OS", "env", func(p *SandboxPolicy) { p.AllowEnv = true }},
		{"OS", "temp_dir", func(p *SandboxPolicy) { p.AllowEnv = true }},
		{"OS", "args", func(p *SandboxPolicy) { p.AllowIO = true }},
		{"OS", "exec", func(p *SandboxPolicy) { p.AllowExec = true }},
		{"OS", "trap_shutdown", nil},
		{"Dir", "read_text", func(p *SandboxPolicy) { p.AllowDirRO = true }},
		{"Dir", "write_str", func(p *SandboxPolicy) { p.AllowDirRW = true }},
		{"Exec", "run", func(p *SandboxPolicy) { p.AllowExec = true }},
		{"Net", "connect", func(p *SandboxPolicy) { p.AllowNet = true }},
		{"Net", "listen", func(p *SandboxPolicy) { p.AllowNet, p.AllowNetListen = true, true }},
		{"Net", "listen_shared", func(p *SandboxPolicy) { p.AllowNet, p.AllowNetListen = true, true }},
		{"Net", "unix_connect", nil},
		{"Clock", "now_ms", func(p *SandboxPolicy) { p.AllowClock = true }},
		{"Rand", "next", func(p *SandboxPolicy) { p.AllowRand = true }},
		{"Spawn", "go", func(p *SandboxPolicy) { p.AllowSpawn = true }},
		{"IO", "println", func(p *SandboxPolicy) { p.AllowIO = true }},
		{"GPU", "run", func(p *SandboxPolicy) { p.AllowGPU = true }},
	}
	all := func(p *SandboxPolicy) {
		*p = SandboxPolicy{AllowIO: true, AllowDirRO: true, AllowDirRW: true, AllowNet: true, AllowNetListen: true,
			AllowClock: true, AllowRand: true, AllowSpawn: true, AllowGPU: true, AllowEnv: true, AllowExec: true}
	}
	for _, tc := range cases {
		if d := (&SandboxPolicy{}).checkCapMethod(tc.capName, tc.meth, "a.ao", Span{}); d == nil || d.ErrorCode != "E108_SANDBOX_CAP_DENIED" {
			t.Errorf("%s.%s allowed under a policy that grants nothing", tc.capName, tc.meth)
		}
		p := &SandboxPolicy{}
		if tc.grant == nil {
			all(p)
		} else {
			tc.grant(p)
		}
		if d := p.checkCapMethod(tc.capName, tc.meth, "a.ao", Span{}); (d == nil) != (tc.grant != nil) {
			t.Errorf("%s.%s with its grant: %+v", tc.capName, tc.meth, d)
		}
	}
	if d := (&SandboxPolicy{AllowDirRO: true}).checkCapMethod("Dir", "write_str", "a.ao", Span{}); d == nil {
		t.Errorf("Dir.write_str allowed under read-only Dir")
	}
}

// Sandboxed imports name a std/ package by letters, digits, `_` and `-` only, and its
// sources may not be symlinks out of the stdlib.
func TestSandboxMutStdImportNames(t *testing.T) {
	root := t.TempDir()
	stdRoot, outside := filepath.Join(root, "std"), filepath.Join(root, "outside")
	for _, d := range []string{filepath.Join(stdRoot, "aZz09_-"), filepath.Join(stdRoot, "lnk"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	src := "package x\n\nfunc one() i64 {\n    return 1\n}\n"
	for _, p := range []string{filepath.Join(stdRoot, "aZz09_-", "x.ao"), filepath.Join(outside, "evil.ao")} {
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prev := sandboxStdlibRootForTests
	sandboxStdlibRootForTests = stdRoot
	t.Cleanup(func() { sandboxStdlibRootForTests = prev })
	pol := defaultSandboxPolicy()
	if _, d := resolveSandboxImportDir("a.ao", Import{Path: "std/aZz09_-"}, pol); d != nil {
		t.Fatalf("std package named with every allowed kind of character refused: %s", d.Message)
	}
	for _, bad := range []string{"std/a.b", "std/a b", "std/a+b"} {
		if _, d := resolveSandboxImportDir("a.ao", Import{Path: bad}, pol); d == nil || !strings.Contains(d.Message, "invalid character") {
			t.Errorf("import %q: want an invalid-character refusal, got %+v", bad, d)
		}
	}
	if err := os.Symlink(filepath.Join(outside, "evil.ao"), filepath.Join(stdRoot, "lnk", "evil.ao")); err != nil {
		t.Skipf("no symlinks: %v", err)
	}
	if _, d := resolveSandboxImportDir("a.ao", Import{Path: "std/lnk"}, pol); d == nil || !strings.Contains(d.Message, "symlinked source") {
		t.Fatalf("std package with a source symlinked out of the stdlib: %+v", d)
	}
}

// In strict capability mode a plain function may still be passed as a value.
func TestStrictCapsMutPlainFunctionValue(t *testing.T) {
	src := "func neg(x i64) i64 {\n    return 0 - x\n}\n\nfunc apply(f func(i64) i64) i64 {\n    return f(-5)\n}\n\nfunc main(os OS) i64 {\n    return apply(neg)\n}\n"
	if d := checkStrictSrc(t, src); d != nil {
		t.Fatalf("plain function value refused in strict mode: %+v", d)
	}
}

func TestSandboxMutPolicyInputs(t *testing.T) {
	if err := (&SandboxPolicy{}).applyAllowCaps("io,nett"); err == nil {
		t.Errorf("unknown capability name accepted")
	}
	if d, err := canonicalDirRoot(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Errorf("--dir that does not exist accepted as %q", d)
	}
}
