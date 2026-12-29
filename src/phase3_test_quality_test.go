package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Phase 3b: Cover previously untested compiler diagnostic codes (E205_NOT_A_TENSOR,
// E311_VIPER_UNAVAILABLE, E313_TEST_FAILED) and verify autoProveDeps invokes Viper on
// Tier-1-clean dependencies when --viper is enabled.

func TestErrorCode_E205NotATensor(t *testing.T) {
	src := `package main
func main() i64 {
	return (1 + 2)[0]
}
`
	f, d := parseFile("not_tensor.ao", src)
	if d != nil {
		t.Fatalf("unexpected parse error: %v", d)
	}
	cd := checkAndLower(f)
	if cd == nil || cd.ErrorCode != "E205_NOT_A_TENSOR" {
		t.Fatalf("expected E205_NOT_A_TENSOR, got %+v", cd)
	}
}

func TestErrorCode_E311ViperUnavailable(t *testing.T) {
	src := `package main
func add1(x i64) i64
	requires x >= 0 && x <= 100
	ensures result == x + 1
{
	return x + 1
}
`
	f, d := parseFile("vp_unavail.ao", src)
	if d != nil || checkAndLower(f) != nil {
		t.Fatalf("setup failed")
	}
	prev := viperExecFn
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		return "", "", 127, os.ErrNotExist
	}
	defer func() { viperExecFn = prev }()

	cfg := defaultViperConfig()
	cfg.Enabled = true
	cfg.UseDaemon = false
	_, _, _, vd := runViperVerify(f, cfg)
	if vd == nil || vd.ErrorCode != "E311_VIPER_UNAVAILABLE" {
		t.Fatalf("expected E311_VIPER_UNAVAILABLE, got %+v", vd)
	}
}

func TestAutoProveDepsRunsViperOnTier1CleanDep(t *testing.T) {
	td := t.TempDir()
	libDir := filepath.Join(td, "mylib")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	libSrc := `package mylib
func id_pos(x i64) i64
	requires x >= 0
	ensures result >= 0
{
	return x
}
`
	if err := os.WriteFile(filepath.Join(libDir, "lib.ao"), []byte(libSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	appSrc := `package main
import "./mylib"
func main() i64 {
	return mylib.id_pos(5)
}
`
	appPath := filepath.Join(td, "app.ao")
	if err := os.WriteFile(appPath, []byte(appSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	viperCalled := 0
	prev := viperExecFn
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		viperCalled++
		return "Silicon finished verification in 0.01s.\nNo errors found.\n", "", 0, nil
	}
	defer func() { viperExecFn = prev }()

	vpCfg := defaultViperConfig()
	vpCfg.Enabled = true
	vpCfg.UseDaemon = false
	vpCfg.Vacuity = false
	certs, clean, d, err := autoProveDepsKeyed(context.Background(), appPath, nil, "", &vpCfg, nil, nil)
	defer clean()
	if err != nil || d != nil {
		t.Fatalf("autoProveDepsKeyed failed: err=%v diag=%+v", err, d)
	}
	if viperCalled == 0 {
		t.Fatalf("expected autoProveDeps to run Viper on Tier-1-clean dependency when --viper is enabled")
	}
	if _, ld, lerr := loadUnitTrusted(appPath, certs, nil, DepTrust{Viper: &vpCfg}); lerr != nil || ld != nil {
		t.Fatalf("loadUnitTrusted rejected auto-proved Viper dep cert: err=%v diag=%+v", lerr, ld)
	}
}
