package main

import (
	"strings"
	"testing"
)

// A mistyped inline private key must not be echoed back in the error.
func TestB3PrivateKeyErrorHidesInput(t *testing.T) {
	for _, in := range []string{
		strings.Repeat("ab", 31) + "zz",       // 32 bytes, one bad pair
		"deadbeef" + strings.Repeat("0", 55), // odd length
	} {
		_, err := loadEd25519PrivateKey(in)
		if err == nil {
			t.Fatalf("bad key %q accepted", in)
		}
		if strings.Contains(err.Error(), in) || strings.Contains(err.Error(), "deadbeef") || strings.Contains(err.Error(), "abab") {
			t.Fatalf("error repeats the key material: %v", err)
		}
	}
}
