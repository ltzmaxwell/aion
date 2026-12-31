package cgen

import (
	"strings"
	"sync"

	"aionc/internal/incstore"
)

// Host provides the minimal read-only host callbacks needed by `internal/codegen/cgen`
// without importing root `package main` (`pkg.go`, `audit.go`).
type Host struct {
	FindModInfo           func(hintPath string) (root, module string, ok bool)
	CanonicalStdlibRel    func(filePath string) (string, bool)
	CheckFreestandingCaps func(f *File) (declared, reachable, ambient []string)
}

var (
	hostMu sync.RWMutex
	host   Host
)

// SetHost configures the host callbacks used by C codegen helpers. Safe to call from `main.init()`.
func SetHost(h Host) {
	hostMu.Lock()
	host = h
	hostMu.Unlock()
}

type modInfo struct {
	Root   string
	Module string
}

func findAionMod(hintPath string) (*modInfo, bool) {
	hostMu.RLock()
	fn := host.FindModInfo
	hostMu.RUnlock()
	if fn == nil {
		return nil, false
	}
	root, mod, ok := fn(hintPath)
	if !ok {
		return nil, false
	}
	return &modInfo{Root: root, Module: mod}, true
}

func resolveCacheRoot(hintPath string) string {
	hostMu.RLock()
	fn := host.FindModInfo
	hostMu.RUnlock()
	if fn == nil {
		return incstore.ResolveCacheRoot(hintPath, nil) // fail closed
	}
	return incstore.ResolveCacheRoot(hintPath, func(p string) (string, bool) {
		root, _, ok := fn(p)
		return root, ok
	})
}

func canonicalStdlibRel(filePath string) (string, bool) {
	hostMu.RLock()
	fn := host.CanonicalStdlibRel
	hostMu.RUnlock()
	if fn == nil {
		return "", false // fail closed
	}
	return fn(filePath)
}

func isStdSqliteFile(filePath string) bool {
	rel, ok := canonicalStdlibRel(filePath)
	return ok && strings.HasPrefix(rel, "sqlite/")
}

type auditCapSummary struct {
	Declared       []string
	Reachable      []string
	AmbientEffects []string
}

func collectAuditCapabilities(f *File) auditCapSummary {
	hostMu.RLock()
	fn := host.CheckFreestandingCaps
	hostMu.RUnlock()
	if fn == nil {
		return auditCapSummary{AmbientEffects: []string{"freestanding capability audit host not configured"}}
	}
	decl, reach, amb := fn(f)
	return auditCapSummary{Declared: decl, Reachable: reach, AmbientEffects: amb}
}
