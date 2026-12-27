package main

import (
	"strconv"
	"strings"
	"testing"
)

// Every key that `std/crypto` takes may stay `@secret` in the caller, and what is made from it stays `@secret` too.
func TestCryptoTakesSecretKeys(t *testing.T) {
	const raw, hex = "[]u8", "str"
	calls := []struct{ kind, names, call string }{
		{hex, "a", "crypto.DerivePubkey(k)"},
		{hex, "a", `crypto.SignMsg(k, "m")`},
		{hex, "a", `crypto.X509SelfSignedEd25519(k, "a", "a", 0, 1)`},
		{hex, "a", `crypto.X509IssueEd25519(k, "a", pub, "b", "b", false, 0, 1)`},
		{hex, "a", `crypto.X509IssueWithExtensions(k, "a", pub, "b", pub, 0, 1)`},
		{raw, "a", "crypto.HmacSha256(k, pub)"},
		{raw, "a", "crypto.HmacSha512(k, pub)"},
		{raw, "a", "crypto.HkdfExtractSha256(pub, k)"},
		{raw, "a", "crypto.HkdfExtractSha256(k, pub)"},
		{raw, "a, b", "crypto.HkdfExpandSha256(k, pub, 32)"},
		{raw, "a, b", "crypto.Chacha20Xor(k, pub, u32(1), pub)"},
		{raw, "a, b", "crypto.Poly1305Mac(k, pub)"},
		{raw, "a", "crypto.Poly1305Verify(k, pub, pub)"},
		{raw, "a, b", "crypto.Chacha20poly1305Seal(k, pub, pub, pub)"},
		{raw, "a, b", "crypto.Chacha20poly1305Open(k, pub, pub, pub)"},
		{raw, "a, b", "crypto.AesGcmSeal(k, pub, pub, pub)"},
		{raw, "a, b", "crypto.AesGcmOpen(k, pub, pub, pub)"},
		{raw, "a, b", "crypto.Aes128GcmSeal(k, pub, pub, pub)"},
		{raw, "a, b", "crypto.Aes128GcmOpen(k, pub, pub, pub)"},
		{raw, "a, b", "crypto.Aes256GcmSeal(k, pub, pub, pub)"},
		{raw, "a, b", "crypto.Aes256GcmOpen(k, pub, pub, pub)"},
		{raw, "a, b", "crypto.X25519ScalarMult(k, pub)"},
		{raw, "a, b", "crypto.X25519Pubkey(k)"},
		{raw, "a, b", "crypto.X25519Dh(k, pub)"},
		{raw, "a, b, c", "crypto.X25519KeypairFromSeed(k)"},
		{raw, "a", "crypto.ConstantTimeEq(k, pub)"},
		{raw, "a", "crypto.ConstantTimeEq(pub, k)"},
	}
	var good strings.Builder
	good.WriteString("package main\nimport \"std/crypto\"\n")
	for i, c := range calls {
		good.WriteString("func f" + strconv.Itoa(i) + "(@secret k " + c.kind + ", pub []u8) {\n    " + c.names + " := " + c.call + "\n    _ = declassify(a)" + strings.NewReplacer("a, b, c", "\n    _ = b\n    _ = c", "a, b", "\n    _ = b", "a", "").Replace(c.names) + "\n}\n")
	}
	good.WriteString("func main() i64 { print_str(\"ok\")\n return 0 }\n")
	out, d := runM84Program(t, good.String(), false)
	if d != nil || out != "ok" {
		t.Fatalf("out %q, diagnostic %+v", out, d)
	}
	for _, body := range []string{
		"    a := crypto.HmacSha256(k, pub)\n    return a\n",
		"    a, ok := crypto.X25519Dh(k, pub)\n    if ok { return pub }\n    return a\n",
	} {
		_, d := runM84Program(t, "package main\nimport \"std/crypto\"\nfunc g(@secret k []u8, pub []u8) []u8 {\n"+body+"}\nfunc main() i64 { return 0 }\n", false)
		if d == nil || d.ErrorCode != "E109_SECRET_FLOW_LEAK" {
			t.Errorf("want E109_SECRET_FLOW_LEAK, got %+v for:\n%s", d, body)
		}
	}
}
