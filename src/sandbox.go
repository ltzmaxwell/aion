package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type SandboxPolicy struct {
	AllowIO         bool
	AllowDirRO      bool
	AllowDirRW      bool
	ForceDirRO      bool // set by --dir-ro / --dir-ro=; overrides --allow-caps=dir regardless of flag order
	AllowNet        bool
	AllowNetListen  bool
	AllowClock      bool
	AllowRand       bool
	AllowSpawn      bool
	AllowGPU        bool
	AllowEnv        bool
	AllowExec       bool
	DirRoot         string
	NetAllow        []string // host:port allowlist
	MaxMemBytes     int64
	TimeoutMs       int64
	TimeoutExplicit bool
	MaxOutputBytes  int64
	RequireProven   bool
	DevBuild        bool
}

func (p *SandboxPolicy) clone() *SandboxPolicy {
	if p == nil {
		return defaultSandboxPolicy()
	}
	cp := *p
	if len(p.NetAllow) > 0 {
		cp.NetAllow = append([]string(nil), p.NetAllow...)
	}
	if cp.ForceDirRO {
		cp.AllowDirRW = false
	}
	return &cp
}

// validate checks the policy and drops grants whose capability is off (a --dir without
// dir caps, an --allow-net list without net), so no later stage can act on them.
func (p *SandboxPolicy) validate() error {
	if p == nil {
		return fmt.Errorf("nil sandbox policy")
	}
	if p.ForceDirRO {
		p.AllowDirRW = false
	}
	if !p.AllowNet {
		p.AllowNetListen = false
		p.NetAllow = nil
	}
	if !p.AllowDirRO && !p.AllowDirRW {
		p.DirRoot = ""
	}
	if (p.AllowDirRO || p.AllowDirRW) && p.DirRoot == "" {
		return fmt.Errorf("sandbox policy grants Dir capability without --dir <root>")
	}
	if p.DirRoot != "" {
		if _, err := canonicalDirRoot(p.DirRoot); err != nil {
			return err
		}
	}
	for i, entry := range p.NetAllow {
		c, err := canonicalNetAllow(entry)
		if err != nil {
			return err
		}
		p.NetAllow[i] = c
	}
	return nil
}

// canonicalDirRoot is dir made absolute with symlinks resolved; it must be a directory.
func canonicalDirRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("invalid sandbox --dir: %v", err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("invalid sandbox --dir %q: %v", dir, err)
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", fmt.Errorf("invalid sandbox --dir %q: %v", dir, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("sandbox --dir %q is not a directory", dir)
	}
	return real, nil
}

// canonicalNetAllow checks one --allow-net entry and spells it the way the C runtime
// compares it: host:port, port in decimal, IPv6 in brackets and canonical form.
func canonicalNetAllow(entry string) (string, error) {
	bad := func(why string) (string, error) {
		return "", fmt.Errorf("invalid --allow-net entry %q: %s", entry, why)
	}
	host, port, err := net.SplitHostPort(entry)
	if err != nil {
		return bad("want host:port, with IPv6 in brackets")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return bad("port must be 1-65535")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return bad("IPv6 zones are not supported")
		}
		host = ip.String()
	} else if !validNetHostName(host) {
		return bad("host must be an IP address or a DNS name")
	}
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}

func validNetHostName(h string) bool {
	if h == "" || len(h) > 253 || h[0] == '.' || h[0] == '-' || strings.Contains(h, "..") {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (p *SandboxPolicy) summaryMap() map[string]any {
	cp := p.clone()
	var caps []string
	if cp.AllowIO {
		caps = append(caps, "io")
	}
	if cp.AllowDirRW {
		caps = append(caps, "dir-rw")
	} else if cp.AllowDirRO {
		caps = append(caps, "dir-ro")
	}
	if cp.AllowNetListen {
		caps = append(caps, "net-listen")
	} else if cp.AllowNet {
		caps = append(caps, "net")
	}
	if cp.AllowClock {
		caps = append(caps, "clock")
	}
	if cp.AllowRand {
		caps = append(caps, "rand")
	}
	if cp.AllowSpawn {
		caps = append(caps, "spawn")
	}
	if cp.AllowGPU {
		caps = append(caps, "gpu")
	}
	if cp.AllowEnv {
		caps = append(caps, "env")
	}
	if cp.AllowExec {
		caps = append(caps, "exec")
	}
	if len(caps) == 0 {
		caps = []string{"none"}
	}
	netAllow := cp.NetAllow
	if netAllow == nil {
		netAllow = []string{}
	}
	return map[string]any{
		"allowed_caps":     caps,
		"dir_root":         cp.DirRoot,
		"dir_read_only":    cp.AllowDirRO && !cp.AllowDirRW,
		"net_allow":        netAllow,
		"max_mem_bytes":    cp.MaxMemBytes,
		"timeout_ms":       cp.TimeoutMs,
		"max_output_bytes": cp.MaxOutputBytes,
		"require_proven":   cp.RequireProven,
		"dev_build":        cp.DevBuild,
	}
}

var activeSandboxPolicy *SandboxPolicy

func defaultSandboxPolicy() *SandboxPolicy {
	return &SandboxPolicy{
		AllowIO:        true,
		MaxMemBytes:    64 * 1024 * 1024,
		TimeoutMs:      5000,
		MaxOutputBytes: 65536,
	}
}

func (p *SandboxPolicy) applyAllowCaps(csv string) error {
	p.AllowIO = false
	p.AllowDirRO = false
	p.AllowDirRW = false
	p.AllowNet = false
	p.AllowNetListen = false
	p.AllowClock = false
	p.AllowRand = false
	p.AllowSpawn = false
	p.AllowGPU = false
	p.AllowEnv = false
	p.AllowExec = false
	if strings.TrimSpace(csv) == "" || strings.TrimSpace(csv) == "none" {
		return nil
	}
	for _, raw := range strings.Split(csv, ",") {
		tok := strings.ToLower(strings.TrimSpace(raw))
		switch tok {
		case "":
		case "none":
		case "io":
			p.AllowIO = true
		case "dir-ro", "dir_ro":
			p.AllowDirRO = true
		case "dir-rw", "dir_rw", "dir":
			p.AllowDirRO = true
			p.AllowDirRW = true
		case "net":
			p.AllowNet = true
		case "net-listen", "net_listen":
			p.AllowNet = true
			p.AllowNetListen = true
		case "clock":
			p.AllowClock = true
		case "rand":
			p.AllowRand = true
		case "spawn":
			p.AllowSpawn = true
		case "gpu":
			p.AllowGPU = true
		case "env":
			p.AllowEnv = true
		case "exec":
			p.AllowExec = true
		default:
			return fmt.Errorf("unknown sandbox capability %q (allowed: none,io,dir-ro,dir-rw,net,net-listen,clock,rand,spawn,gpu,env,exec)", tok)
		}
	}
	if p.ForceDirRO {
		p.AllowDirRW = false
	}
	return nil
}

func (p *SandboxPolicy) checkCapMethod(capName, methName, file string, sp Span) *Diagnostic {
	if p == nil {
		return nil
	}
	deny := func(reason, fix string) *Diagnostic {
		return &Diagnostic{
			ErrorCode:     "E108_SANDBOX_CAP_DENIED",
			File:          file,
			Span:          sp,
			Message:       fmt.Sprintf("sandbox policy denies %s.%s: %s", capName, methName, reason),
			SuggestedEdit: fix,
		}
	}
	switch capName {
	case "OS":
		switch methName {
		case "io":
			if !p.AllowIO {
				return deny("IO capability not granted", "pass --allow-caps=io or remove IO usage")
			}
		case "dir":
			if !p.AllowDirRO && !p.AllowDirRW {
				return deny("Dir capability not granted", "pass --allow-caps=io,dir-ro --dir <path> or remove filesystem access")
			}
		case "net":
			if !p.AllowNet {
				return deny("Net capability not granted", "pass --allow-caps=io,net --allow-net host:port or remove networking")
			}
		case "clock":
			if !p.AllowClock {
				return deny("Clock capability not granted", "pass --allow-caps=io,clock or remove wall-clock calls")
			}
		case "rand", "rand_seeded", "csprng_bytes":
			if !p.AllowRand {
				return deny("Rand capability not granted", "pass --allow-caps=io,rand or use deterministic pure logic")
			}
		case "spawn":
			if !p.AllowSpawn {
				return deny("Spawn capability not granted", "pass --allow-caps=io,spawn or run single-threaded")
			}
		case "gpu":
			if !p.AllowGPU {
				return deny("GPU capability not granted", "pass --allow-caps=io,gpu")
			}
		case "env", "has_env", "temp_dir":
			if !p.AllowEnv {
				return deny("OS.env capability not granted", "pass --allow-caps=io,env or avoid reading host environment variables")
			}
		case "args":
			if !p.AllowIO {
				return deny("IO capability not granted", "pass --allow-caps=io or remove OS.args usage")
			}
		case "exec":
			if !p.AllowExec {
				return deny("Exec capability not granted", "pass --allow-caps=io,exec or avoid spawning subprocesses")
			}
		case "trap_shutdown":
			return deny("signal trapping is disabled in sandbox", "remove OS.trap_shutdown calls from sandboxed code")
		}
	case "Dir":
		if !p.AllowDirRO && !p.AllowDirRW {
			return deny("Dir capability not granted", "pass --allow-caps=io,dir-ro --dir <path>")
		}
		switch methName {
		case "write_str", "write_bytes", "write_atomic", "mkdir_all", "remove", "rename", "fd_write", "fd_fsync":
			if !p.AllowDirRW {
				return deny("Dir is read-only under current sandbox policy", "remove write calls or grant --allow-caps=io,dir-rw")
			}
		}
	case "Exec":
		if !p.AllowExec {
			return deny("Exec capability not granted", "pass --allow-caps=io,exec")
		}
	case "Net":
		if !p.AllowNet {
			return deny("Net capability not granted", "pass --allow-caps=io,net --allow-net host:port")
		}
		if methName == "unix_connect" || methName == "unix_listen" {
			return deny("Unix domain sockets are disabled in sandbox", "use TCP/UDP to an allowlisted host:port instead of Unix sockets")
		}
		if (methName == "listen" || methName == "accept_timeout" || methName == "udp_bind") && !p.AllowNetListen {
			return deny("Net listening is disabled in sandbox", "use outbound connect to an allowlisted host or pass --allow-caps=net-listen")
		}
	case "Clock":
		if !p.AllowClock {
			return deny("Clock capability not granted", "pass --allow-caps=io,clock")
		}
	case "Rand":
		if !p.AllowRand {
			return deny("Rand capability not granted", "pass --allow-caps=io,rand")
		}
	case "Spawn":
		if !p.AllowSpawn {
			return deny("Spawn capability not granted", "pass --allow-caps=io,spawn")
		}
	case "IO":
		if !p.AllowIO {
			return deny("IO capability not granted", "pass --allow-caps=io")
		}
	case "GPU":
		if !p.AllowGPU {
			return deny("GPU capability not granted", "pass --allow-caps=io,gpu")
		}
	}
	return nil
}

func cEscapeString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '?':
			b.WriteString(`\?`) // -std=c11 turns `??/` into a backslash (trigraph)
		default:
			if c >= 32 && c < 127 {
				b.WriteByte(c)
			} else {
				// 3-digit octal escape never greedily consumes following hex digits (unlike \xHH).
				fmt.Fprintf(&b, "\\%03o", c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func (p *SandboxPolicy) cDefines() string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("#define AION_SANDBOX_MODE 1\n")
	if p.MaxMemBytes > 0 {
		fmt.Fprintf(&b, "#define AION_MAX_MEM_BYTES %dLL\n", p.MaxMemBytes)
	}
	if p.TimeoutMs > 0 {
		fmt.Fprintf(&b, "#define AION_SANDBOX_TIMEOUT_MS %dLL\n", p.TimeoutMs)
	}
	if p.DirRoot != "" && (p.AllowDirRO || p.AllowDirRW) {
		fmt.Fprintf(&b, "#define AION_SANDBOX_DIR_ROOT %s\n", cEscapeString(p.DirRoot))
		if p.AllowDirRW {
			b.WriteString("#define AION_SANDBOX_DIR_RO 0\n")
		} else {
			b.WriteString("#define AION_SANDBOX_DIR_RO 1\n")
		}
	}
	if p.AllowNet {
		b.WriteString("#define AION_SANDBOX_ALLOW_NET 1\n")
		fmt.Fprintf(&b, "#define AION_SANDBOX_NET_ALLOW %s\n", cEscapeString(strings.Join(p.NetAllow, ",")))
		if p.AllowNetListen {
			b.WriteString("#define AION_SANDBOX_NET_LISTEN 1\n")
		}
	}
	if p.AllowExec {
		b.WriteString("#define AION_SANDBOX_ALLOW_EXEC 1\n")
	}
	if p.AllowEnv {
		b.WriteString("#define AION_SANDBOX_ALLOW_ENV 1\n")
	}
	if p.AllowSpawn {
		b.WriteString("#define AION_SANDBOX_ALLOW_SPAWN 1\n")
	}
	return b.String()
}

type SandboxResult struct {
	OK            bool               `json:"ok"`
	Stage         string             `json:"stage"`
	ExitCode      int                `json:"exit_code"`
	TimedOut      bool               `json:"timed_out,omitempty"`
	OSConfinement string             `json:"os_confinement,omitempty"`
	Stdout        string             `json:"stdout"`
	Stderr        string             `json:"stderr"`
	Leaks         int                `json:"leaks"`
	DurationMs    int64              `json:"duration_ms"`
	ElidedChecks  *ProofElisionStats `json:"elided_checks,omitempty"`
	Diagnostic    *Diagnostic        `json:"diagnostic,omitempty"`
	Error         string             `json:"error,omitempty"`
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int64
	truncated bool
}

func (lb *limitedBuffer) Write(p []byte) (int, error) {
	if lb.limit <= 0 {
		return lb.buf.Write(p)
	}
	rem := lb.limit - int64(lb.buf.Len())
	if rem <= 0 {
		lb.truncated = true
		return len(p), nil
	}
	if int64(len(p)) > rem {
		lb.buf.Write(p[:rem])
		lb.truncated = true
		return len(p), nil
	}
	return lb.buf.Write(p)
}

// sandboxBuildFloor is the least time a sandboxed build gets; a variable so tests can shrink it.
var sandboxBuildFloor = 60 * time.Second

// sandboxBuildTimeout bounds the whole build: load, check, prove (every z3 query), C and cc.
func sandboxBuildTimeout(policy *SandboxPolicy) time.Duration {
	if policy == nil {
		return sandboxBuildFloor
	}
	const maxMs = int64(24 * time.Hour / time.Millisecond)
	ms := min(policy.TimeoutMs, maxMs/6) * 6
	return max(time.Duration(ms)*time.Millisecond, sandboxBuildFloor)
}

func executeSandboxed(aoPath string, policy *SandboxPolicy, runArgs []string, depCerts []string) SandboxResult {
	t0 := time.Now()
	res := SandboxResult{Stage: "load"}

	// Every caller's policy is checked here, not only the CLI's.
	if err := policy.validate(); err != nil {
		res.Error = err.Error()
		res.ExitCode = 2
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	if policy.DirRoot != "" {
		real, err := canonicalDirRoot(policy.DirRoot)
		if err != nil {
			res.Error = err.Error()
			res.ExitCode = 2
			res.DurationMs = time.Since(t0).Milliseconds()
			return res
		}
		policy.DirRoot = real
	}

	prevStrict := strictCapsFlag
	prevPolicy := activeSandboxPolicy
	prevNoCache := noCacheFlag
	prevDevBuild := devBuildFlag
	strictCapsFlag = true
	activeSandboxPolicy = policy
	noCacheFlag = true
	devBuildFlag = policy.DevBuild
	defer func() {
		strictCapsFlag = prevStrict
		activeSandboxPolicy = prevPolicy
		noCacheFlag = prevNoCache
		devBuildFlag = prevDevBuild
	}()

	compileTimeout := sandboxBuildTimeout(policy)
	buildCtx, buildCancel := context.WithTimeout(context.Background(), compileTimeout)
	defer buildCancel()
	buildTimedOut := func() bool {
		if buildCtx.Err() == nil {
			return false
		}
		res.TimedOut = true
		res.ExitCode = 124
		res.Diagnostic = nil
		res.Error = fmt.Sprintf("sandbox build timeout exceeded (%v)", compileTimeout)
		res.DurationMs = time.Since(t0).Milliseconds()
		return true
	}

	// Auto-prove imported dependencies under the active sandbox policy (never trust
	// caller-supplied --dep-cert to bypass sandbox policy or contract verification).
	autoCerts, cleanDeps, d, err := autoProveDepsCtx(buildCtx, aoPath, nil, "", nil)
	defer cleanDeps()
	if buildTimedOut() {
		return res
	}
	if err != nil {
		res.Error = err.Error()
		res.ExitCode = 2
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	if d != nil {
		res.Stage = "check"
		res.Diagnostic = d
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	// If the caller explicitly passed --dep-cert files, ensure none are stale/forged compared
	// against the freshly checked & proven dependency certificates.
	if len(depCerts) > 0 {
		supplied, serr := loadCerts(depCerts)
		if serr != nil {
			res.Error = serr.Error()
			res.ExitCode = 1
			res.DurationMs = time.Since(t0).Milliseconds()
			return res
		}
		proven, _ := loadCerts(autoCerts)
		for pkg, sc := range supplied {
			if pc, ok := proven[pkg]; ok {
				if sc.FileHash != pc.FileHash || sc.CertHash != pc.CertHash || sc.Status != "proven" {
					res.Stage = "check"
					res.Diagnostic = &Diagnostic{
						ErrorCode: "E304_CERT_INVALID",
						File:      aoPath,
						Message:   fmt.Sprintf("sandbox rejected --dep-cert for %q: does not match freshly verified certificate", pkg),
					}
					res.ExitCode = 1
					res.DurationMs = time.Since(t0).Milliseconds()
					return res
				}
			}
		}
	}

	u, diag, err := loadUnit(aoPath, autoCerts)
	if buildTimedOut() {
		return res
	}
	if err != nil {
		res.Error = err.Error()
		res.ExitCode = 2
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	if diag != nil {
		res.Diagnostic = diag
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}

	res.Stage = "check"
	diag = checkFile(u.File)
	if buildTimedOut() {
		return res
	}
	if diag != nil {
		res.Diagnostic = diag
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}

	res.Stage = "prove"
	obs, diag := proveFileCtx(buildCtx, u.File)
	if buildTimedOut() {
		return res
	}
	if diag == nil {
		diag = refuseNopanic(u.File)
	}
	if diag != nil {
		res.Diagnostic = diag
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	if policy.RequireProven {
		for _, o := range obs {
			if o.Status != "proven" {
				res.Diagnostic = &Diagnostic{
					ErrorCode: "E305_CERT_UNPROVEN",
					File:      aoPath,
					Span:      Span{Line: o.Line, Col: o.Col},
					Message:   fmt.Sprintf("sandbox --require-proven: obligation in %q (%s) has status %q", o.Fn, o.Formula, o.Status),
				}
				res.ExitCode = 1
				res.DurationMs = time.Since(t0).Milliseconds()
				return res
			}
		}
	}

	res.Stage = "build"
	tmpDir, err := os.MkdirTemp("", "aion_sandbox_*")
	if err != nil {
		res.Error = err.Error()
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	defer os.RemoveAll(tmpDir)
	if realTmp, rerr := filepath.EvalSymlinks(tmpDir); rerr == nil {
		tmpDir = realTmp
	}
	binPath := filepath.Join(tmpDir, "sandbox_prog")
	if err := buildNativeCtx(buildCtx, u.File, binPath, nil); err != nil {
		if !buildTimedOut() {
			res.Error = err.Error()
			res.ExitCode = 1
			res.DurationMs = time.Since(t0).Milliseconds()
		}
		return res
	}
	if u.File.Elisions != nil {
		st := u.File.Elisions.Stats
		res.ElidedChecks = &st
	}

	res.Stage = "run"
	timeout := time.Duration(policy.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd, confLabel, perr := prepareSandboxExec(policy, tmpDir, binPath, runArgs)
	if perr != nil {
		res.Error = fmt.Sprintf("sandbox OS confinement setup failed: %v", perr)
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	res.OSConfinement = confLabel
	if policy.DirRoot != "" {
		cmd.Dir = policy.DirRoot
	} else {
		cmd.Dir = tmpDir
	}
	// Strip host environment variables in sandboxed child unless explicitly allowed.
	if !policy.AllowEnv {
		cmd.Env = []string{}
	}
	stdoutBuf := &limitedBuffer{limit: policy.MaxOutputBytes}
	stderrBuf := &limitedBuffer{limit: policy.MaxOutputBytes}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	timedOut, runErr := runSandboxCmd(ctx, cmd)
	res.Stdout = stdoutBuf.buf.String()
	res.Stderr = stderrBuf.buf.String()
	if stdoutBuf.truncated {
		res.Stdout += "\n[stdout truncated at sandbox limit]"
	}
	if stderrBuf.truncated {
		res.Stderr += "\n[stderr truncated at sandbox limit]"
	}
	res.DurationMs = time.Since(t0).Milliseconds()

	if timedOut || ctx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.ExitCode = 124
		res.Error = fmt.Sprintf("sandbox timeout exceeded (%d ms)", policy.TimeoutMs)
		return res
	}
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
			if res.ExitCode == 99 && strings.Contains(res.Stderr, "aion leak detected") {
				res.Leaks = 1
			}
		} else {
			res.ExitCode = 1
			res.Error = runErr.Error()
		}
		return res
	}
	res.OK = true
	res.ExitCode = 0
	return res
}

// parsePolicyFlag parses shared policy flags for both `aionc sandbox` and `aionc mcp-sandbox`.
// Returns (extraArgsConsumed, matched, err).
func (p *SandboxPolicy) parsePolicyFlag(args []string, i int) (int, bool, error) {
	arg := args[i]
	needVal := func(name string) (string, error) {
		if i+1 >= len(args) {
			return "", fmt.Errorf("missing value for %s", name)
		}
		return args[i+1], nil
	}
	parsePosInt := func(name, raw string) (int64, error) {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 1 {
			return 0, fmt.Errorf("invalid %s %q", name, raw)
		}
		return v, nil
	}
	addNetAllow := func(csv string) {
		p.AllowNet = true
		for _, h := range strings.Split(csv, ",") {
			if h = strings.TrimSpace(h); h != "" {
				p.NetAllow = append(p.NetAllow, h)
			}
		}
	}
	switch arg {
	case "--dev":
		p.DevBuild = true
		return 0, true, nil
	case "--require-proven":
		p.RequireProven = true
		return 0, true, nil
	case "--no-net":
		p.AllowNet = false
		p.AllowNetListen = false
		p.NetAllow = nil
		return 0, true, nil
	case "--allow-caps":
		v, err := needVal(arg)
		if err != nil {
			return 0, true, err
		}
		return 1, true, p.applyAllowCaps(v)
	case "--dir", "--dir-ro":
		v, err := needVal(arg)
		if err != nil {
			return 0, true, err
		}
		p.DirRoot = v
		if arg == "--dir-ro" {
			p.ForceDirRO = true
			p.AllowDirRO = true
			p.AllowDirRW = false
		}
		return 1, true, nil
	case "--dir-rw":
		v, err := needVal(arg)
		if err != nil {
			return 0, true, err
		}
		p.DirRoot = v
		p.ForceDirRO = false
		p.AllowDirRO = true
		p.AllowDirRW = true
		return 1, true, nil
	case "--allow-net":
		v, err := needVal(arg)
		if err != nil {
			return 0, true, err
		}
		addNetAllow(v)
		return 1, true, nil
	case "--max-mem-mb":
		v, err := needVal(arg)
		if err != nil {
			return 0, true, err
		}
		mb, err := parsePosInt(arg, v)
		if err != nil {
			return 1, true, err
		}
		if mb > math.MaxInt64/(1024*1024) {
			return 1, true, fmt.Errorf("--max-mem-mb value %d overflows int64 bytes", mb)
		}
		p.MaxMemBytes = mb * 1024 * 1024
		return 1, true, nil
	case "--timeout-ms":
		v, err := needVal(arg)
		if err != nil {
			return 0, true, err
		}
		ms, err := parsePosInt(arg, v)
		if err != nil {
			return 1, true, err
		}
		p.TimeoutMs = ms
		p.TimeoutExplicit = true
		return 1, true, nil
	case "--max-output":
		v, err := needVal(arg)
		if err != nil {
			return 0, true, err
		}
		n, err := parsePosInt(arg, v)
		if err != nil {
			return 1, true, err
		}
		p.MaxOutputBytes = n
		return 1, true, nil
	}
	switch {
	case strings.HasPrefix(arg, "--allow-caps="):
		return 0, true, p.applyAllowCaps(strings.TrimPrefix(arg, "--allow-caps="))
	case strings.HasPrefix(arg, "--dir="):
		p.DirRoot = strings.TrimPrefix(arg, "--dir=")
		return 0, true, nil
	case strings.HasPrefix(arg, "--dir-ro="):
		p.DirRoot = strings.TrimPrefix(arg, "--dir-ro=")
		p.ForceDirRO = true
		p.AllowDirRO = true
		p.AllowDirRW = false
		return 0, true, nil
	case strings.HasPrefix(arg, "--dir-rw="):
		p.DirRoot = strings.TrimPrefix(arg, "--dir-rw=")
		p.ForceDirRO = false
		p.AllowDirRO = true
		p.AllowDirRW = true
		return 0, true, nil
	case strings.HasPrefix(arg, "--allow-net="):
		addNetAllow(strings.TrimPrefix(arg, "--allow-net="))
		return 0, true, nil
	case strings.HasPrefix(arg, "--max-mem-mb="):
		mb, err := parsePosInt("--max-mem-mb", strings.TrimPrefix(arg, "--max-mem-mb="))
		if err != nil {
			return 0, true, err
		}
		if mb > math.MaxInt64/(1024*1024) {
			return 0, true, fmt.Errorf("--max-mem-mb value %d overflows int64 bytes", mb)
		}
		p.MaxMemBytes = mb * 1024 * 1024
		return 0, true, nil
	case strings.HasPrefix(arg, "--timeout-ms="):
		ms, err := parsePosInt("--timeout-ms", strings.TrimPrefix(arg, "--timeout-ms="))
		if err != nil {
			return 0, true, err
		}
		p.TimeoutMs = ms
		p.TimeoutExplicit = true
		return 0, true, nil
	case strings.HasPrefix(arg, "--max-output="):
		n, err := parsePosInt("--max-output", strings.TrimPrefix(arg, "--max-output="))
		if err != nil {
			return 0, true, err
		}
		p.MaxOutputBytes = n
		return 0, true, nil
	}
	return 0, false, nil
}

// readSandboxStdin reads `aionc sandbox -` input, capped like MCP source code.
func readSandboxStdin(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxMCPSourceBytes+1))
	if err == nil && len(data) > maxMCPSourceBytes {
		err = fmt.Errorf("sandbox source on stdin exceeds max size (%d bytes)", maxMCPSourceBytes)
	}
	return data, err
}

func runSandboxCLI(args []string) int {
	policy := defaultSandboxPolicy()
	asJSON := false
	var depCerts []string
	var runArgs []string
	var pos []string

	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			runArgs = append(runArgs, args[i+1:]...)
			break
		}
		if args[i] == "--json" {
			asJSON = true
			continue
		}
		if args[i] == "--dep-cert" {
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing value for --dep-cert")
				return 2
			}
			i++
			depCerts = append(depCerts, args[i])
			continue
		}
		if strings.HasPrefix(args[i], "--dep-cert=") {
			depCerts = append(depCerts, strings.TrimPrefix(args[i], "--dep-cert="))
			continue
		}
		extra, handled, err := policy.parsePolicyFlag(args, i)
		if handled {
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
			i += extra
			continue
		}
		if strings.HasPrefix(args[i], "--") {
			fmt.Fprintf(os.Stderr, "unknown sandbox flag %q\n", args[i])
			return 2
		}
		pos = append(pos, args[i])
	}

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: aionc sandbox [--allow-caps io,dir-ro] [--dir <path>] [--allow-net host:port] [--max-mem-mb 64] [--timeout-ms 5000] [--require-proven] [--json] <file.ao | -> [-- args...]")
		return 2
	}
	if err := policy.validate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	target := pos[0]
	var cleanupTmp func()
	if target == "-" {
		data, err := readSandboxStdin(os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		td, err := os.MkdirTemp("", "aion_stdin_*")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		cleanupTmp = func() { _ = os.RemoveAll(td) }
		target = filepath.Join(td, "stdin.ao")
		if err := os.WriteFile(target, data, 0o644); err != nil {
			cleanupTmp()
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	if cleanupTmp != nil {
		defer cleanupTmp()
	}

	res := executeSandboxed(target, policy, runArgs, depCerts)
	if asJSON {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
	} else {
		if res.Stdout != "" {
			fmt.Print(res.Stdout)
		}
		if res.Stderr != "" {
			fmt.Fprint(os.Stderr, res.Stderr)
		}
		if res.Diagnostic != nil {
			printDiagnostic(*res.Diagnostic, false)
		}
		if res.Error != "" {
			fmt.Fprintln(os.Stderr, res.Error)
		}
	}
	if res.OK {
		return 0
	}
	if res.ExitCode != 0 {
		return res.ExitCode
	}
	return 1
}
