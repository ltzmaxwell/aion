package toolutil

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// WriteFileAtomic writes data via a same-directory temp file + rename so concurrent
// builds/tests never observe half-written certs, lockfiles, or cached binaries.
func WriteFileAtomic(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if perm&0o111 != 0 {
		// A program started meanwhile would hold the file open for a moment, and Linux
		// then refuses to run it ("text file busy").
		syscall.ForkLock.RLock()
		defer syscall.ForkLock.RUnlock()
	}
	tf, err := os.CreateTemp(dir, ".aion_tmp_*")
	if err != nil {
		return err
	}
	tmpName := tf.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tf.Write(data); err != nil {
		_ = tf.Close()
		return err
	}
	if err := tf.Chmod(perm); err != nil {
		_ = tf.Close()
		return err
	}
	if err := tf.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// PathInside reports whether dir is project or below it, following symbolic links where possible.
func PathInside(dir, project string) bool {
	real := func(p string) string {
		abs, err := filepath.Abs(p)
		if err != nil {
			return p
		}
		rest := ""
		for cur := abs; ; cur = filepath.Dir(cur) {
			if r, err := filepath.EvalSymlinks(cur); err == nil {
				return filepath.Join(r, rest)
			}
			if cur == filepath.Dir(cur) {
				return abs
			}
			rest = filepath.Join(filepath.Base(cur), rest)
		}
	}
	rel, err := filepath.Rel(real(project), real(dir))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
