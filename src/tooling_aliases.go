package main

import (
	"context"
	"crypto/ed25519"
	"os"

	"aionc/internal/cert"
	"aionc/internal/toolutil"
)

// Thin re-exports and delegation wrappers into internal/toolutil and internal/cert.
type (
	CompilerConfig = toolutil.CompilerConfig
	TestRunConfig  = toolutil.TestRunConfig
	openSSLConfig  = toolutil.OpenSSLConfig

	Dep                   = cert.Dep
	Obligation            = cert.Obligation
	UnprovenCall          = cert.UnprovenCall
	HiddenPromise         = cert.HiddenPromise
	UnshownEnd            = cert.UnshownEnd
	Unconfirmed           = cert.Unconfirmed
	GnoproveMutantOutcome = cert.GnoproveMutantOutcome
	GnoproveMutateInfo    = cert.GnoproveMutateInfo
	GnoproveMappedDiag    = cert.GnoproveMappedDiag
	GnoproveInfo          = cert.GnoproveInfo
	ViperMethodTiming     = cert.ViperMethodTiming
	ViperMutantOutcome    = cert.ViperMutantOutcome
	ViperMutateInfo       = cert.ViperMutateInfo
	ViperLeanInfo         = cert.ViperLeanInfo
	ViperSourceLoc        = cert.ViperSourceLoc
	ViperMappedDiag       = cert.ViperMappedDiag
	ViperInfo             = cert.ViperInfo
	TrustSummary          = cert.TrustSummary
	ProverInfo            = cert.ProverInfo
	Cert                  = cert.Cert
	CertVerifyOpts        = cert.CertVerifyOpts
	GnoSightCert          = cert.GnoSightCert
	GnoSightPackage       = cert.GnoSightPackage
	GnoSightProver        = cert.GnoSightProver
	GnoSightBackend       = cert.GnoSightBackend
	GnoSightRequire       = cert.GnoSightRequire
	GnoSightVacuity       = cert.GnoSightVacuity
	GnoSightResult        = cert.GnoSightResult
	GnoSightAttestation   = cert.GnoSightAttestation
	GnoSightExportOpts    = cert.GnoSightExportOpts
)

const (
	proverID      = cert.ProverID
	certSigDomain = cert.CertSigDomain
)

func decodeStrictJSON(raw []byte, v any) error { return toolutil.DecodeStrictJSON(raw, v) }
func withCompilerConfig(ctx context.Context, cfg CompilerConfig) context.Context {
	return toolutil.WithCompilerConfig(ctx, cfg)
}
func ctxCompilerConfig(ctx context.Context) CompilerConfig { return toolutil.CtxCompilerConfig(ctx) }
func withNoCache(ctx context.Context, noCache bool) context.Context {
	return toolutil.WithNoCache(ctx, noCache)
}
func ctxNoCache(ctx context.Context) bool          { return toolutil.CtxNoCache(ctx) }
func resolveOpenSSLConfig() (openSSLConfig, error) { return toolutil.ResolveOpenSSLConfig() }
func certSignPayload(c Cert) []byte                { return cert.SignPayload(c) }
func generateCertKeypair(prefix string) (string, string, string, error) {
	return cert.GenerateKeypair(prefix)
}
func writeNewFile(path string, data []byte, perm os.FileMode) error {
	return cert.WriteNewFile(path, data, perm)
}
func loadEd25519PrivateKey(pathOrHex string) (ed25519.PrivateKey, error) {
	return cert.LoadEd25519PrivateKey(pathOrHex)
}
func loadEd25519PublicKey(pathOrHex string) (ed25519.PublicKey, error) {
	return cert.LoadEd25519PublicKey(pathOrHex)
}
func signCert(c *Cert, priv ed25519.PrivateKey) error { return cert.Sign(c, priv) }
func verifyCertSignature(c Cert, pub ed25519.PublicKey) error {
	return cert.VerifySignature(c, pub)
}
func buildCert(fileHash, pkg string, deps []Dep, obs []Obligation) Cert {
	return cert.Build(fileHash, pkg, deps, obs)
}
func buildCertFull(fileHash, pkg string, deps []Dep, obs []Obligation, trust *TrustSummary, pi *ProverInfo) Cert {
	return cert.BuildFull(fileHash, pkg, deps, obs, trust, pi)
}
func certSelfCheck(c Cert) error               { return cert.SelfCheck(c) }
func normalizeCertForHash(c Cert) Cert         { return cert.NormalizeForHash(c) }
func depsEqual(a, b []Dep) bool                { return cert.DepsEqual(a, b) }
func jsonEqual(a, b any) bool                  { return cert.JSONEqual(a, b) }
func tier2RunBackend(recorded string) string   { return cert.Tier2RunBackend(recorded) }
func trustListedFns(ts *TrustSummary) []string { return cert.TrustListedFns(ts) }
