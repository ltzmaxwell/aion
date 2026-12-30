package toolutil

import (
	"context"
	"fmt"
	"time"
)

// CompilerConfig carries per-invocation checker, prover, and codegen flags so
// concurrent checks, builds, LSP requests, and tests never share mutable globals.
type CompilerConfig struct {
	StrictCaps    bool
	ForceAtomicRC bool
	DebugInfo     bool
	RCStats       bool
	DevBuild      bool
	NoCache       bool
	TargetMetal   bool
	NoProofOpt    bool
	ViperOpt      bool
	ReportElided  bool
	SimMode       bool
	ASan          bool
	TSan          bool
	Cover         bool
	TestHooks     bool
	BuildMode     string // "", "c-archive", "c-shared"
	CLibPrefix    string // C ABI prefix derived from output library basename
}

// CacheSalt returns a deterministic fingerprint of every CompilerConfig field
// that can alter generated code, proof verdicts, or runtime behavior.
func (c CompilerConfig) CacheSalt() string {
	return fmt.Sprintf("atomic=%t|strict=%t|noproof=%t|vopt=%t|rep=%t|dev=%t|dbg=%t|rcstats=%t|metal=%t|sim=%t|asan=%t|tsan=%t|cover=%t|thooks=%t|bmode=%s|cpfx=%s",
		c.ForceAtomicRC, c.StrictCaps, c.NoProofOpt, c.ViperOpt, c.ReportElided, c.DevBuild,
		c.DebugInfo, c.RCStats, c.TargetMetal, c.SimMode, c.ASan, c.TSan, c.Cover, c.TestHooks, c.BuildMode, c.CLibPrefix)
}

// TestRunConfig carries per-invocation `aionc test` runner options.
type TestRunConfig struct {
	Compiler  CompilerConfig
	Jobs      int
	Release   bool
	Stats     bool
	Cover     bool
	CoverJSON bool
	Timeout   time.Duration
}

type compilerCfgCtxKey struct{}

// WithCompilerConfig returns a context carrying cfg.
func WithCompilerConfig(ctx context.Context, cfg CompilerConfig) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, compilerCfgCtxKey{}, cfg)
}

// CtxCompilerConfig extracts CompilerConfig from ctx, or zero value if unset.
func CtxCompilerConfig(ctx context.Context) CompilerConfig {
	if ctx != nil {
		if cfg, ok := ctx.Value(compilerCfgCtxKey{}).(CompilerConfig); ok {
			return cfg
		}
	}
	return CompilerConfig{}
}

// WithNoCache sets NoCache on ctx's CompilerConfig when noCache is true.
func WithNoCache(ctx context.Context, noCache bool) context.Context {
	if !noCache {
		return ctx
	}
	cfg := CtxCompilerConfig(ctx)
	cfg.NoCache = true
	return WithCompilerConfig(ctx, cfg)
}

// CtxNoCache reports whether ctx disables caching.
func CtxNoCache(ctx context.Context) bool {
	return CtxCompilerConfig(ctx).NoCache
}
