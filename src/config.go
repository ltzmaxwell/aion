package main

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
}

// CacheSalt returns a deterministic fingerprint of every CompilerConfig field
// that can alter generated code, proof verdicts, or runtime behavior.
func (c CompilerConfig) CacheSalt() string {
	return fmt.Sprintf("atomic=%t|strict=%t|noproof=%t|vopt=%t|dev=%t|dbg=%t|rcstats=%t|metal=%t|sim=%t",
		c.ForceAtomicRC, c.StrictCaps, c.NoProofOpt, c.ViperOpt, c.DevBuild,
		c.DebugInfo, c.RCStats, c.TargetMetal, c.SimMode)
}

// TestRunConfig carries per-invocation `aionc test` runner options.
type TestRunConfig struct {
	Compiler CompilerConfig
	Jobs     int
	Release  bool
	Stats    bool
	Timeout  time.Duration
}

func defaultTestRunConfig() TestRunConfig {
	return TestRunConfig{
		Timeout: defaultTestTimeout,
	}
}

type noCacheCtxKey struct{}

func withNoCache(ctx context.Context, noCache bool) context.Context {
	if !noCache {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, noCacheCtxKey{}, true)
}

func ctxNoCache(ctx context.Context) bool {
	return ctx != nil && ctx.Value(noCacheCtxKey{}) != nil
}

func (f *File) cfg() CompilerConfig {
	if f != nil && f.Config != nil {
		return *f.Config
	}
	return CompilerConfig{}
}

func (f *File) setCfg(c CompilerConfig) {
	if f == nil {
		return
	}
	cp := c
	f.Config = &cp
}

func (f *File) mutateCfg(fn func(*CompilerConfig)) {
	if f == nil || fn == nil {
		return
	}
	c := f.cfg()
	fn(&c)
	f.Config = &c
}
