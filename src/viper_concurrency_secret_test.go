package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Phase 14A: Live Silicon tests for Mutex[T] lock invariants and Chan[T] message invariants.
func TestViperConcurrencyMutexAndChanInvariants(t *testing.T) {
	okSrc := `package conc_ok

type VaultState struct {
    balance i64
    limit   i64
} invariant (s) s.balance >= 0 && s.limit >= 0 && s.balance <= s.limit

func deposit_vault(m Mutex[VaultState], amt i64) i64
    requires amt >= 0 && amt <= 100
    ensures result >= 0
{
    var bal i64 = 0
    with mut s := m {
        if s.balance <= s.limit - amt {
            s.balance = s.balance + amt
        }
        bal = s.balance
    }
    return bal
}

func update_bounded_mutex(m Mutex[i64] invariant (v) v >= 0 && v <= 1000, delta i64) i64
    requires delta >= 0 && delta <= 100
    ensures result >= 0 && result <= 1000
{
    var out i64 = 0
    with mut cur := m {
        if cur <= 1000 - delta {
            cur = cur + delta
        }
        out = cur
    }
    return out
}

func reset_bounded_mutex(m Mutex[i64] invariant (v) v >= 0 && v <= 1000) i64
    ensures result >= 0 && result <= 1000
{
    mutex_set(m, 50)
    return mutex_get(m)
}

func make_safe_mutex() i64
    ensures result >= 0
{
    var m Mutex[i64] invariant (v) v >= 0 = make(Mutex[i64] invariant (v) v >= 0, 10)
    return mutex_get(m)
}

func send_positive_job(ch Chan[i64] invariant (msg) msg > 0, job_id i64) i64
    requires job_id > 0
{
    return chan_send(ch, job_id)
}

func recv_positive_job(ch Chan[i64] invariant (msg) msg > 0) i64
    ensures result > 0
{
    v, ok := chan_recv(ch)
    if ok {
        return v
    }
    return 1
}
`
	// Verify formatter idempotence on resource invariants first.
	fmt1, fdiag := formatAionSource("conc_ok.ao", okSrc)
	if fdiag != nil {
		t.Fatalf("fmt okSrc: %+v", fdiag)
	}
	fmt2, fdiag := formatAionSource("conc_ok.ao", fmt1)
	if fdiag != nil || fmt1 != fmt2 {
		t.Fatalf("fmt not idempotent on resource invariants: %+v", fdiag)
	}

	vInfo, vDiag, vpr := runLiveSiliconSrc(t, "conc_ok.ao", okSrc)
	if !strings.Contains(vpr, "mutex_inv") || !strings.Contains(vpr, "resource_inv") || !strings.Contains(vpr, "mutex_init_inv") {
		t.Fatalf("expected resource invariant assertions in emitted .vpr:\n%s", vpr)
	}
	if !hasLiveNativeSilicon() {
		t.Skip("live native Silicon unavailable; verified Viper emission and fmt only")
	}
	if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
		t.Fatalf("expected concurrency invariants to verify cleanly in Silicon, diag=%+v info=%+v\nVPR:\n%s", vDiag, vInfo, vpr)
	}

	// Negative tests (each must be rejected by live Silicon!)
	negCases := []struct {
		name string
		src  string
	}{
		{
			name: "mutex_struct_inv_broken_on_unlock",
			src: `package neg_mu_struct

type VaultState struct {
    balance i64
    limit   i64
} invariant (s) s.balance >= 0 && s.limit >= 0 && s.balance <= s.limit

func broken_withdraw(m Mutex[VaultState], amt i64) i64
    requires amt > 0 && amt <= 100
{
    with mut s := m {
        s.balance = s.balance - amt
    }
    return 0
}
`,
		},
		{
			name: "mutex_inline_inv_broken_on_mutex_set",
			src: `package neg_mu_set

func broken_set(m Mutex[i64] invariant (v) v >= 0 && v <= 1000) i64 {
    return mutex_set(m, -5)
}
`,
		},
		{
			name: "mutex_inline_inv_broken_on_make",
			src: `package neg_mu_make

func broken_make() i64 {
    var m Mutex[i64] invariant (v) v >= 0 = make(Mutex[i64] invariant (v) v >= 0, -1)
    return mutex_get(m)
}
`,
		},
		{
			name: "chan_inline_inv_broken_on_send",
			src: `package neg_chan_send

func broken_send(ch Chan[i64] invariant (msg) msg > 0) i64 {
    return chan_send(ch, 0)
}
`,
		},
	}

	for _, nc := range negCases {
		t.Run(nc.name, func(t *testing.T) {
			vi, vd, vp := runLiveSiliconSrc(t, nc.name+".ao", nc.src)
			if vd == nil && vi != nil && vi.Verdict == "verified" {
				t.Fatalf("expected Silicon to REJECT %s, but it verified!\nVPR:\n%s", nc.name, vp)
			}
		})
	}
}

// Phase 14B: Red-team tests for `@secret` non-interference (`E109_SECRET_FLOW_LEAK`)
// plus valid cryptographic/declassify boundary execution and zero-leak C compilation.
func TestSecretFlowNonInterferenceRedTeam(t *testing.T) {
	redTeamCases := []struct {
		name string
		src  string
	}{
		{
			name: "direct_net_cap_leak",
			src: `package sec_net

func leak_net(net Net, fd i64, @secret token str) i64 {
    return net.write(fd, token)
}
`,
		},
		{
			name: "direct_dir_cap_leak",
			src: `package sec_dir

func leak_dir(dir Dir, @secret api_key str) i64 {
    return dir.write_str("dump.txt", api_key)
}
`,
		},
		{
			name: "direct_io_cap_leak",
			src: `package sec_io

func leak_io(io IO, @secret api_key str) i64 {
    return io.println(api_key)
}
`,
		},
		{
			name: "direct_ambient_print_leak",
			src: `package sec_print

func leak_print(@secret pin i64) i64 {
    print_i64(pin)
    return 0
}
`,
		},
		{
			name: "struct_field_smuggling",
			src: `package sec_struct

type PublicLog struct {
    msg str
}

func smuggle_struct(@secret key str) PublicLog {
    return PublicLog{msg: key}
}
`,
		},
		{
			name: "slice_smuggling",
			src: `package sec_slice

func smuggle_slice(mut out []i64, @secret pin i64) i64 {
    if len(out) > 0 {
        out[0] = pin
    }
    return 0
}
`,
		},
		{
			name: "direct_return_secret_struct_field",
			src: `package sec_ret

type Creds struct {
    user str
    @secret api_key str
}

func leak_return(c Creds) str {
    return c.api_key
}
`,
		},
		{
			name: "implicit_control_flow_branch_leak",
			src: `package sec_branch

func leak_branch(@secret pin i64) i64 {
    var pub_flag i64 = 0
    if pin == 1234 {
        pub_flag = 1
    }
    return pub_flag
}
`,
		},
		{
			name: "pass_secret_to_public_helper_param",
			src: `package sec_helper

func log_public(s str) i64 {
    return len(s)
}

func leak_via_helper(@secret token str) i64 {
    return log_public(token)
}
`,
		},
	}

	for _, rc := range redTeamCases {
		t.Run(rc.name, func(t *testing.T) {
			f, d := parseFile(rc.name+".ao", rc.src)
			if d != nil {
				t.Fatalf("parse %s: %+v", rc.name, d)
			}
			diag := checkFile(f)
			if diag == nil {
				t.Fatalf("expected E109_SECRET_FLOW_LEAK for %s, but check passed", rc.name)
			}
			if diag.ErrorCode != "E109_SECRET_FLOW_LEAK" {
				t.Fatalf("expected E109_SECRET_FLOW_LEAK for %s, got %s: %s", rc.name, diag.ErrorCode, diag.Message)
			}
		})
	}

	// Positive case: legal boundaries (`sha256_hex`, `ed25519_sign`, `declassify`, `@secret` local vars & struct fields)
	// must pass Checker, fmt idempotence, AND compile+run natively with 0 leaks!
	okSecretSrc := `package sec_ok

type Creds struct {
    user str
    @secret api_key str
    @secret seed_hex str
}

func fingerprint_user(c Creds) str {
    return sha256_hex(c.api_key)
}

func sign_audit_msg(c Creds, msg str) str {
    return ed25519_sign(c.seed_hex, msg)
}

func audit_last_digit(@secret pin i64) i64 {
    @secret var masked i64 = pin % 10
    return declassify(masked)
}

func main(os OS) i64 {
    var io IO = os.io()
    var c Creds = Creds{
        user: "alice",
        api_key: "sk-super-secret-value",
        seed_hex: "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f",
    }
    var fp str = fingerprint_user(c)
    var sig str = sign_audit_msg(c, "tx-42")
    var d i64 = audit_last_digit(9876)
    io.println(c.user + ":" + i64_to_str(len(fp)) + ":" + i64_to_str(len(sig)) + ":" + i64_to_str(d))
    return 0
}
`
	f, diag := parseFile("secret_ok.ao", okSecretSrc)
	if diag != nil {
		t.Fatalf("parse okSecretSrc: %+v", diag)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("check okSecretSrc failed unexpectedly: %+v", diag)
	}
	fmt1, fdiag := formatAionSource("secret_ok.ao", okSecretSrc)
	if fdiag != nil {
		t.Fatalf("fmt okSecretSrc: %+v", fdiag)
	}
	fmt2, fdiag := formatAionSource("secret_ok.ao", fmt1)
	if fdiag != nil || fmt1 != fmt2 {
		t.Fatalf("fmt not idempotent on @secret code: %+v", fdiag)
	}

	// Build and run end-to-end with native C codegen!
	tmpDir := t.TempDir()
	aoPath := filepath.Join(tmpDir, "secret_ok.ao")
	if err := os.WriteFile(aoPath, []byte(okSecretSrc), 0644); err != nil {
		t.Fatalf("write aoPath: %v", err)
	}
	binPath := filepath.Join("..", "bin", "aionc")
	cmd := exec.Command(binPath, "run", aoPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("aionc run secret_ok.ao failed: %v\n%s", err, string(out))
	}
	got := strings.TrimSpace(string(out))
	want := "alice:64:128:6"
	if got != want {
		t.Fatalf("secret_ok.ao output = %q, want %q", got, want)
	}
}
