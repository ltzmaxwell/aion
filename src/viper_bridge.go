package main

import (
	"context"
	"os/exec"
	"time"

	"aionc/internal/viperrun"
)

type (
	ViperConfig      = viperrun.Config
	ViperSourceMap   = viperrun.SourceMap
	ViperEmitResult  = viperrun.EmitResult
	ViperSkippedFn   = viperrun.SkippedFn
	rawViperLocEntry = viperrun.RawLocEntry
	viperDaemonState = viperrun.DaemonState
)

const (
	viperDaemonProfileVersion = viperrun.DaemonProfileVersion
	defaultViperSiliconImage  = viperrun.DefaultSiliconImage
	defaultViperCarbonImage   = viperrun.DefaultCarbonImage
	warmViperContainerName    = viperrun.WarmContainerName
)

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func defaultViperConfig() ViperConfig           { return viperrun.DefaultConfig() }
func viperParallelCores() int                   { return viperrun.ParallelCores() }
func viperExecTimeout(b string) time.Duration   { return viperrun.ExecTimeout(b) }
func isExecutableZ3(p string) bool              { return viperrun.IsExecutableZ3(p) }
func findViperZ3(explicit string) string        { return viperrun.FindZ3(explicit) }
func findViperLocalJar(explicit string) string  { return viperrun.FindLocalJar(explicit) }
func findExecOnCommonPath(name string) string   { return viperrun.FindExecOnCommonPath(name) }
func viperDockerAvailable() (string, bool)      { return viperrun.DockerAvailable() }
func runViperDoctor(cfg ViperConfig) int        { return viperrun.RunDoctor(cfg) }
func stopViperWarmContainer() int               { return viperrun.StopWarmContainer() }
func auditViperStrictAI(vpr string) *Diagnostic { return viperrun.AuditStrictAI(vpr) }
func buildViperVacuityProbe(vpr string) (string, map[string]string, map[string]int) {
	return viperrun.BuildVacuityProbe(vpr)
}
func execViperBackendReal(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
	return viperrun.ExecBackendReal(vprPath, backend, cfg)
}
func viperDockerHardening() []string             { return viperrun.DockerHardening() }
func viperNativeConfinable(cfg ViperConfig) bool { return viperrun.NativeConfinable(cfg) }
func viperBackendSucceeded(stdout, stderr string, exitCode int) bool {
	return viperrun.BackendSucceeded(stdout, stderr, exitCode)
}
func viperExec(path, backend string, cfg ViperConfig) (string, string, int, error) {
	return viperrun.Exec(path, backend, cfg)
}
func viperAnswerCrashed(stdout, stderr string, code int) bool {
	return viperrun.AnswerCrashed(stdout, stderr, code)
}
func runViperBackend(path, backend string, cfg ViperConfig) (string, string, int, bool, error) {
	return viperrun.RunBackend(path, backend, cfg)
}
func viperFailVerdict(d *Diagnostic) string { return viperrun.FailVerdict(d) }
func viperCacheKey(vprSrc, backend string, cfg ViperConfig) string {
	return viperrun.CacheKey(vprSrc, backend, cfg)
}
func viperSolverIdentity(cfg ViperConfig) string { return viperrun.SolverIdentity(cfg) }
func viperSolverTag(cfg ViperConfig) string      { return viperrun.SolverTag(cfg) }
func uniqueSorted(xs []string) []string          { return viperrun.UniqueSorted(xs) }

func runViperDaemonCLI(args []string, cfg ViperConfig) int { return viperrun.RunDaemonCLI(args, cfg) }
func runViperSetup(args []string) int                      { return viperrun.RunSetup(args) }
func ensureViperDaemonRunning(cfg ViperConfig) (*viperDaemonState, error) {
	return viperrun.EnsureDaemonRunning(cfg)
}
func stopViperDaemon() error                             { return viperrun.StopDaemon() }
func leaveViperDaemon(st *viperDaemonState, broken bool) { viperrun.LeaveDaemon(st, broken) }
func viperDaemonStatePath() string                       { return viperrun.DaemonStatePath() }
func loadViperDaemonState() (*viperDaemonState, bool)    { return viperrun.LoadDaemonState() }
func isViperDaemonHealthy(st *viperDaemonState) bool     { return viperrun.IsDaemonHealthy(st) }
func execViperViaDaemon(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
	return viperrun.ExecViaDaemon(vprPath, backend, cfg)
}
func queryViperServerHTTP(baseURL, vprPath, backend, z3Path string) (string, string, int, error) {
	return viperrun.QueryServerHTTP(baseURL, vprPath, backend, z3Path)
}
func queryViperServerHTTPWithBoogie(baseURL, vprPath, backend, z3Path, boogiePath string) (string, string, int, error) {
	return viperrun.QueryServerHTTPWithBoogie(baseURL, vprPath, backend, z3Path, boogiePath)
}
func parseViperServerEventStream(raw, vprBase, backend string) (string, string, int, error) {
	return viperrun.ParseServerEventStream(raw, vprBase, backend)
}
func lockViperDaemon() func() { return viperrun.LockDaemon() }

func findViperJava(explicit string) (string, string) { return viperrun.FindJava(explicit) }
func findViperBoogie(explicit string) string         { return viperrun.FindBoogie(explicit) }
func findLeanBinary(explicit string) (string, string) {
	return viperrun.FindLeanBinary(explicit)
}
func viperHasNativeSilicon(cfg ViperConfig) (string, string, string, bool) {
	return viperrun.HasNativeSilicon(cfg)
}
func viperHasNativeCarbon(cfg ViperConfig) (string, string, string, string, bool) {
	return viperrun.HasNativeCarbon(cfg)
}
func viperSolverDir() string                 { return viperrun.SolverDir() }
func sha256FileHex(p string) (string, error) { return viperrun.SHA256FileHex(p) }
func adoptiumJREURL(goos, goarch string) (string, error) {
	return viperrun.AdoptiumJREURL(goos, goarch)
}
func boogieDownloadURL(goos, goarch string) (string, error) {
	return viperrun.BoogieDownloadURL(goos, goarch)
}
func lean4DownloadURL(goos, goarch, ver string) (string, error) {
	return viperrun.Lean4DownloadURL(goos, goarch, ver)
}
func extractTarGzStrip1(tgzPath, destDir string) error {
	return viperrun.ExtractTarGzStrip1(tgzPath, destDir)
}
func extractZipSafe(zipPath, destDir string, strip1 bool) error {
	return viperrun.ExtractZipSafe(zipPath, destDir, strip1)
}

func buildViperSourceMap(preSrc, declSrc, fnSrc string, rawEntries []rawViperLocEntry, vprFnToAion, varToAion map[string]string) *ViperSourceMap {
	return viperrun.BuildSourceMap(preSrc, declSrc, fnSrc, rawEntries, vprFnToAion, varToAion)
}
func BuildViperSARIF(diags []ViperMappedDiag, defaultFile string) []byte {
	return viperrun.BuildViperSARIF(diags, defaultFile)
}
func prettifyViperExpr(msg string) string { return viperrun.PrettifyExpr(msg) }

func viperOSSandboxAvailable() (string, bool) { return viperrun.OSSandboxAvailable() }
func viperProcessAlive(pid int) bool          { return viperrun.ProcessAlive(pid) }
func buildViperSolverSeatbeltProfile(javaBin, jarPath, z3Bin, scratchDir string, allowLoopbackPort int) (string, error) {
	return viperrun.BuildSolverSeatbeltProfile(javaBin, jarPath, z3Bin, scratchDir, allowLoopbackPort)
}
func buildViperSolverSeatbeltProfileWithBoogie(javaBin, jarPath, z3Bin, boogieBin, scratchDir string, allowLoopbackPort int) (string, error) {
	return viperrun.BuildSolverSeatbeltProfileWithBoogie(javaBin, jarPath, z3Bin, boogieBin, scratchDir, allowLoopbackPort)
}
func newConfinedViperCmd(ctx context.Context, javaBin string, javaArgs []string, jarPath, z3Bin, scratchDir string, allowLoopbackPort int, disableSandbox bool) (*exec.Cmd, string, func(), error) {
	return viperrun.NewConfinedCmd(ctx, javaBin, javaArgs, jarPath, z3Bin, scratchDir, allowLoopbackPort, disableSandbox)
}
func newConfinedViperCmdWithBoogie(ctx context.Context, javaBin string, javaArgs []string, jarPath, z3Bin, boogieBin, scratchDir string, allowLoopbackPort int, disableSandbox, require bool) (*exec.Cmd, string, func(), error) {
	return viperrun.NewConfinedCmdWithBoogie(ctx, javaBin, javaArgs, jarPath, z3Bin, boogieBin, scratchDir, allowLoopbackPort, disableSandbox, require)
}
