package checker

import (
	"strings"
	"sync"
)

// Host provides the minimal stdlib-path callback needed by the checker layer
// (`std/sqlite` internal builtin restriction) without importing package-loader orchestration.
type Host struct {
	CanonicalStdlibRel func(filePath string) (string, bool)
}

var (
	hostMu sync.RWMutex
	host   Host
)

// SetHost configures the host callbacks used by checker helpers (e.g. `std/sqlite` gating).
// Safe to call from `main.init()`.
func SetHost(h Host) {
	hostMu.Lock()
	host = h
	hostMu.Unlock()
}

func isStdSqliteFile(filePath string) bool {
	hostMu.RLock()
	fn := host.CanonicalStdlibRel
	hostMu.RUnlock()
	if fn == nil {
		return false // fail closed when no stdlib resolver is registered
	}
	rel, ok := fn(filePath)
	return ok && strings.HasPrefix(rel, "sqlite/")
}
