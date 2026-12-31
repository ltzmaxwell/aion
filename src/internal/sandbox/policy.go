package sandbox

import (
	"bytes"
	"fmt"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"aionc/internal/diag"
)

type Policy struct {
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

func (p *Policy) Clone() *Policy {
	if p == nil {
		return DefaultPolicy()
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
func (p *Policy) Validate() error {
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
	if p.AllowExec && p.AllowNet {
		return fmt.Errorf("sandbox policy cannot combine exec and net: spawned host binaries bypass the --allow-net host allowlist")
	}
	if (p.AllowDirRO || p.AllowDirRW) && p.DirRoot == "" {
		return fmt.Errorf("sandbox policy grants Dir capability without --dir <root>")
	}
	if p.DirRoot != "" {
		if _, err := CanonicalDirRoot(p.DirRoot); err != nil {
			return err
		}
	}
	for i, entry := range p.NetAllow {
		c, err := CanonicalNetAllow(entry)
		if err != nil {
			return err
		}
		p.NetAllow[i] = c
	}
	return nil
}

// canonicalDirRoot is dir made absolute with symlinks resolved; it must be a directory.
func CanonicalDirRoot(dir string) (string, error) {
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
func CanonicalNetAllow(entry string) (string, error) {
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
	} else if !ValidNetHostName(host) {
		return bad("host must be an IP address or a DNS name")
	}
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}

func ValidNetHostName(h string) bool {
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

func (p *Policy) SummaryMap() map[string]any {
	cp := p.Clone()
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

func DefaultPolicy() *Policy {
	return &Policy{
		AllowIO:        true,
		MaxMemBytes:    64 * 1024 * 1024,
		TimeoutMs:      5000,
		MaxOutputBytes: 65536,
	}
}

func (p *Policy) ApplyAllowCaps(csv string) error {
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

func (p *Policy) CheckCapMethod(capName, methName, file string, sp diag.Span) *diag.Diagnostic {
	if p == nil {
		return nil
	}
	deny := func(reason, fix string) *diag.Diagnostic {
		return &diag.Diagnostic{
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
		if (methName == "listen" || methName == "listen_shared" || methName == "listen_addr" || methName == "accept_timeout" || methName == "udp_bind") && !p.AllowNetListen {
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

func CEscapeString(s string) string {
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

func (p *Policy) CDefines() string {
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
		fmt.Fprintf(&b, "#define AION_SANDBOX_DIR_ROOT %s\n", CEscapeString(p.DirRoot))
		if p.AllowDirRW {
			b.WriteString("#define AION_SANDBOX_DIR_RO 0\n")
		} else {
			b.WriteString("#define AION_SANDBOX_DIR_RO 1\n")
		}
	}
	if p.AllowNet {
		b.WriteString("#define AION_SANDBOX_ALLOW_NET 1\n")
		fmt.Fprintf(&b, "#define AION_SANDBOX_NET_ALLOW %s\n", CEscapeString(strings.Join(p.NetAllow, ",")))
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


type LimitedBuffer struct {
	Buf       bytes.Buffer
	Limit     int64
	Truncated bool
}

func (lb *LimitedBuffer) Write(p []byte) (int, error) {
	if lb.Limit <= 0 {
		return lb.Buf.Write(p)
	}
	rem := lb.Limit - int64(lb.Buf.Len())
	if rem <= 0 {
		lb.Truncated = true
		return len(p), nil
	}
	if int64(len(p)) > rem {
		lb.Buf.Write(p[:rem])
		lb.Truncated = true
		return len(p), nil
	}
	return lb.Buf.Write(p)
}


// parsePolicyFlag parses shared policy flags for both `aionc sandbox` and `aionc mcp-sandbox`.
// Returns (extraArgsConsumed, matched, err).
func (p *Policy) ParsePolicyFlag(args []string, i int) (int, bool, error) {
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
		return 1, true, p.ApplyAllowCaps(v)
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
		return 0, true, p.ApplyAllowCaps(strings.TrimPrefix(arg, "--allow-caps="))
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

