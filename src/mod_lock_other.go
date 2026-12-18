//go:build !unix

package main

// lockCacheEntry has no file lock here: concurrent fetches of one entry are not guarded.
func lockCacheEntry(dir string) (func(), error) {
	return func() {}, nil
}
