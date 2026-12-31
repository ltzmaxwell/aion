package viperrun

import (
	"context"
	"net/http"
	"os/exec"
	"time"
)

// Public type aliases for external packages importing aionc/internal/viperrun.
type (
	Config      = ViperConfig
	SourceMap   = ViperSourceMap
	EmitResult  = ViperEmitResult
	SkippedFn   = ViperSkippedFn
	RawLocEntry = rawViperLocEntry
	DaemonState = viperDaemonState
)

const (
	DaemonProfileVersion = viperDaemonProfileVersion
	DefaultSiliconImage  = defaultViperSiliconImage
	DefaultCarbonImage   = defaultViperCarbonImage
	WarmContainerName    = warmViperContainerName
)

// ExecFn is the swappable execution seam for unit testing without spawning a real solver.
var ExecFn = execViperBackendReal

func init() {
	viperExecFn = func(path, backend string, cfg ViperConfig) (string, string, int, error) {
		return ExecFn(path, backend, cfg)
	}
}

// SetDaemonHTTPClient overrides the HTTP client used by daemon queries (test seam; nil restores default).
func SetDaemonHTTPClient(c *http.Client) *http.Client {
	prev := viperDaemonHTTPClient
	viperDaemonHTTPClient = c
	return prev
}

func DefaultConfig() Config               { return defaultViperConfig() }
func ParallelCores() int                  { return viperParallelCores() }
func ExecTimeout(b string) time.Duration  { return viperExecTimeout(b) }
func IsExecutableZ3(p string) bool        { return isExecutableZ3(p) }
func FindZ3(explicit string) string       { return findViperZ3(explicit) }
func FindLocalJar(explicit string) string { return findViperLocalJar(explicit) }
func FindExecOnCommonPath(n string) string {
	return findExecOnCommonPath(n)
}
func DockerAvailable() (string, bool) { return viperDockerAvailable() }
func RunDoctor(cfg Config) int        { return runViperDoctor(cfg) }
func StopWarmContainer() int          { return stopViperWarmContainer() }
func AuditStrictAI(vprSrc string) *Diagnostic {
	return auditViperStrictAI(vprSrc)
}
func BuildVacuityProbe(vprSrc string) (string, map[string]string, map[string]int) {
	return buildViperVacuityProbe(vprSrc)
}
func ExecBackendReal(vprPath, backend string, cfg Config) (string, string, int, error) {
	return execViperBackendReal(vprPath, backend, cfg)
}
func DockerHardening() []string        { return viperDockerHardening() }
func NativeConfinable(cfg Config) bool { return viperNativeConfinable(cfg) }
func BackendSucceeded(stdout, stderr string, exitCode int) bool {
	return viperBackendSucceeded(stdout, stderr, exitCode)
}
func Exec(path, backend string, cfg Config) (string, string, int, error) {
	return viperExec(path, backend, cfg)
}
func AnswerCrashed(stdout, stderr string, code int) bool {
	return viperAnswerCrashed(stdout, stderr, code)
}
func MatchesCrashLine(ln string) bool { return reViperCrash.MatchString(ln) }
func RunBackend(path, backend string, cfg Config) (string, string, int, bool, error) {
	return runViperBackend(path, backend, cfg)
}
func FailVerdict(d *Diagnostic) string { return viperFailVerdict(d) }
func CacheKey(vprSrc, backend string, cfg Config) string {
	return viperCacheKey(vprSrc, backend, cfg)
}
func SolverIdentity(cfg Config) string { return viperSolverIdentity(cfg) }
func SolverTag(cfg Config) string      { return viperSolverTag(cfg) }
func UniqueSorted(xs []string) []string {
	return uniqueSorted(xs)
}

// Daemon & setup exports.
func RunDaemonCLI(args []string, cfg Config) int { return runViperDaemonCLI(args, cfg) }
func RunSetup(args []string) int                 { return runViperSetup(args) }
func EnsureDaemonRunning(cfg Config) (*DaemonState, error) {
	return ensureViperDaemonRunning(cfg)
}
func StopDaemon() error                        { return stopViperDaemon() }
func LeaveDaemon(st *DaemonState, broken bool) { leaveViperDaemon(st, broken) }
func DaemonStatePath() string                  { return viperDaemonStatePath() }
func LoadDaemonState() (*DaemonState, bool)    { return loadViperDaemonState() }
func IsDaemonHealthy(st *DaemonState) bool     { return isViperDaemonHealthy(st) }
func ExecViaDaemon(vprPath, backend string, cfg Config) (string, string, int, error) {
	return execViperViaDaemon(vprPath, backend, cfg)
}
func QueryServerHTTP(baseURL, vprPath, backend, z3Path string) (string, string, int, error) {
	return queryViperServerHTTP(baseURL, vprPath, backend, z3Path)
}
func QueryServerHTTPWithBoogie(baseURL, vprPath, backend, z3Path, boogiePath string) (string, string, int, error) {
	return queryViperServerHTTPWithBoogie(baseURL, vprPath, backend, z3Path, boogiePath)
}
func ParseServerEventStream(raw, vprBase, backend string) (string, string, int, error) {
	return parseViperServerEventStream(raw, vprBase, backend)
}
func LockDaemon() func() { return lockViperDaemon() }

// Setup / toolchain discovery exports.
func FindJava(explicit string) (string, string) { return findViperJava(explicit) }
func FindBoogie(explicit string) string         { return findViperBoogie(explicit) }
func FindLeanBinary(explicit string) (string, string) {
	return findLeanBinary(explicit)
}
func HasNativeSilicon(cfg Config) (string, string, string, bool) {
	return viperHasNativeSilicon(cfg)
}
func HasNativeCarbon(cfg Config) (string, string, string, string, bool) {
	return viperHasNativeCarbon(cfg)
}
func SolverDir() string                      { return viperSolverDir() }
func SHA256FileHex(p string) (string, error) { return sha256FileHex(p) }
func AdoptiumJREURL(goos, goarch string) (string, error) {
	return adoptiumJREURL(goos, goarch)
}
func BoogieDownloadURL(goos, goarch string) (string, error) {
	return boogieDownloadURL(goos, goarch)
}
func Lean4DownloadURL(goos, goarch, ver string) (string, error) {
	return lean4DownloadURL(goos, goarch, ver)
}
func ExtractTarGzStrip1(tgzPath, destDir string) error {
	return extractTarGzStrip1(tgzPath, destDir)
}
func ExtractZipSafe(zipPath, destDir string, strip1 bool) error {
	return extractZipSafe(zipPath, destDir, strip1)
}

// SourceMap & SARIF exports.
func BuildSourceMap(preSrc, declSrc, fnSrc string, rawEntries []RawLocEntry, vprFnToAion, varToAion map[string]string) *SourceMap {
	return buildViperSourceMap(preSrc, declSrc, fnSrc, rawEntries, vprFnToAion, varToAion)
}
func PrettifyExpr(msg string) string {
	return prettifyViperExpr(msg)
}

// OS confinement exports (platform-implemented in sandbox_{unix,other}.go).
func OSSandboxAvailable() (string, bool) { return viperOSSandboxAvailable() }
func ProcessAlive(pid int) bool          { return viperProcessAlive(pid) }
func BuildSolverSeatbeltProfile(javaBin, jarPath, z3Bin, scratchDir string, allowLoopbackPort int) (string, error) {
	return buildViperSolverSeatbeltProfile(javaBin, jarPath, z3Bin, scratchDir, allowLoopbackPort)
}
func BuildSolverSeatbeltProfileWithBoogie(javaBin, jarPath, z3Bin, boogieBin, scratchDir string, allowLoopbackPort int) (string, error) {
	return buildViperSolverSeatbeltProfileWithBoogie(javaBin, jarPath, z3Bin, boogieBin, scratchDir, allowLoopbackPort)
}
func NewConfinedCmd(ctx context.Context, javaBin string, javaArgs []string, jarPath, z3Bin, scratchDir string, allowLoopbackPort int, disableSandbox bool) (*exec.Cmd, string, func(), error) {
	return newConfinedViperCmd(ctx, javaBin, javaArgs, jarPath, z3Bin, scratchDir, allowLoopbackPort, disableSandbox)
}
func NewConfinedCmdWithBoogie(ctx context.Context, javaBin string, javaArgs []string, jarPath, z3Bin, boogieBin, scratchDir string, allowLoopbackPort int, disableSandbox, require bool) (*exec.Cmd, string, func(), error) {
	return newConfinedViperCmdWithBoogie(ctx, javaBin, javaArgs, jarPath, z3Bin, boogieBin, scratchDir, allowLoopbackPort, disableSandbox, require)
}
