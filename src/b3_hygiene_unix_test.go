//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A FIFO serves different bytes on each read; Windows has no mkfifo.
func TestB3MinObligationsSingleRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.ao"), []byte(leanClampSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, e, code := runAionc(t, dir, "check", "--emit-cert", "real.json", "a.ao"); code != 0 {
		t.Fatalf("check --emit-cert: %d %s", code, e)
	}
	real, _ := os.ReadFile(filepath.Join(dir, "real.json"))
	ob := `{"fn":"x","kind":"ensures","status":"proven"}`
	fake := []byte(`{"obligations":[` + strings.TrimSuffix(strings.Repeat(ob+",", 50), ",") + `]}`)
	fifo := filepath.Join(dir, "c.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan struct{})
	go func() {
		for i, data := range [][]byte{real, fake} {
			if i > 0 {
				time.Sleep(300 * time.Millisecond) // let the first reader see EOF
			}
			for {
				fh, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
				if err == nil {
					_, _ = fh.Write(data)
					_ = fh.Close()
					break
				}
				select {
				case <-done:
					return
				case <-time.After(20 * time.Millisecond):
				}
			}
		}
	}()
	_, e, code := runAionc(t, dir, "verify-cert", "--min-obligations", "50", "a.ao", "c.json")
	close(done)
	if code == 0 || !strings.Contains(e, "E308_CERT_VACUOUS") {
		t.Fatalf("verify-cert counted unverified bytes: exit %d, %s", code, e)
	}
}
