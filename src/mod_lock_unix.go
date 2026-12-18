//go:build unix

package main

import (
	"os"
	"syscall"
)

// lockCacheEntry holds an exclusive lock on cache entry dir (through dir.lock) until the
// returned func is called, so two fetches never replace one entry at once.
func lockCacheEntry(dir string) (func(), error) {
	f, err := os.OpenFile(dir+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
