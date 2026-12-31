package prover

import "sync"

// Host provides the optional Tier-2 Viper callback used by `settleNopanic` when
// verifying `nopanic` clauses against Tier-2 Viper without importing `viper_runner`.
type Host struct {
	RunViperVerify func(f *File, cfg ViperConfig) ([]Obligation, *ViperInfo, *ViperEmitResult, *Diagnostic)
}

var (
	hostMu sync.RWMutex
	host   Host
)

// SetHost configures the host callbacks used by prover helpers. Safe to call from `main.init()`.
func SetHost(h Host) {
	hostMu.Lock()
	host = h
	hostMu.Unlock()
}

func runViperVerify(f *File, cfg ViperConfig) ([]Obligation, *ViperInfo, *ViperEmitResult, *Diagnostic) {
	hostMu.RLock()
	fn := host.RunViperVerify
	hostMu.RUnlock()
	if fn == nil {
		return nil, nil, nil, nil
	}
	return fn(f, cfg)
}
