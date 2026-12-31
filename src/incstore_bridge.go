package main

import (
	"bytes"
	"context"
	"sync"

	"aionc/internal/incstore"
)

// Thin type aliases and forwarding wrappers bridging root `package main` to `aionc/internal/incstore`.

type (
	IncStore         = incstore.IncStore
	DefGraph         = incstore.DefGraph
	CachedLin        = incstore.CachedLin
	cachedLin        = incstore.CachedLin
	cachedEndCall    = incstore.CachedEndCall
	cachedKeptClause = incstore.CachedKeptClause
	cachedFnEnd      = incstore.CachedFnEnd
	CachedProveEntry = incstore.CachedProveEntry
	CachedViperEntry = incstore.CachedViperEntry
	CachedTestEntry  = incstore.CachedTestEntry
	ProveCacheStats  = incstore.ProveCacheStats
	IncStoreStats    = incstore.IncStoreStats
)

func findAionModRoot(hintPath string) (string, bool) {
	if mod, ok := findAionMod(hintPath); ok {
		return mod.Root, true
	}
	return "", false
}

func nextIncSuffix() string              { return incstore.NextIncSuffix() }
func fileFingerprint(path string) string { return incstore.FileFingerprint(path) }
func aionCompilerFingerprint() string    { return incstore.CompilerFingerprint() }
func resolveCacheRoot(hintPath string) string {
	return incstore.ResolveCacheRoot(hintPath, findAionModRoot)
}
func openIncStore(hintPath string) *IncStore { return incstore.Open(hintPath, findAionModRoot) }
func openIncStoreWithCache(hintPath string, enabled bool) *IncStore {
	return incstore.OpenWithCache(hintPath, enabled, findAionModRoot)
}
func ensureRuntimePCH(ctx context.Context, cc string, flags []string, prelude string, cacheRoot string) (string, error) {
	return incstore.EnsureRuntimePCH(ctx, cc, flags, prelude, cacheRoot)
}
func buildDefGraph(f *File) *DefGraph            { return incstore.BuildDefGraph(f) }
func hashConstDecl(cd *ConstDecl) string         { return incstore.HashConstDecl(cd) }
func hashStructDecl(sd *StructDecl) string       { return incstore.HashStructDecl(sd) }
func hashEnumDecl(ed *EnumDecl) string           { return incstore.HashEnumDecl(ed) }
func hashInterfaceDecl(id *InterfaceDecl) string { return incstore.HashInterfaceDecl(id) }
func hashFnSig(fn *FnDecl) string                { return incstore.HashFnSig(fn) }
func hashFnBody(fn *FnDecl) string               { return incstore.HashFnBody(fn) }
func hashBytes(b []byte) string                  { return incstore.HashBytes(b) }
func ccVersion(cc string) string                 { return incstore.CCVersion(cc) }
func getPCHLock(key string) *sync.Mutex          { return incstore.GetPCHLock(key) }
func writeCanonExprParams(buf *bytes.Buffer, e Expr, params map[string]string) {
	incstore.WriteCanonExprParams(buf, e, params)
}
func writeCanonExpr(buf *bytes.Buffer, e Expr)    { incstore.WriteCanonExpr(buf, e) }
func writeCanonStmts(buf *bytes.Buffer, s []Stmt) { incstore.WriteCanonStmts(buf, s) }
func writeCanonType(buf *bytes.Buffer, t TypeRef) { incstore.WriteCanonType(buf, t) }
func deleteCCVersion(cc string)                   { incstore.DeleteCCVersion(cc) }
