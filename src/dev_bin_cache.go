package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

const devBinCacheSchema = "aion-devbin-v1"

// devBinManifestFile pins one file's canonical path and SHA-256 content hash.
type devBinManifestFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// devBinManifestDir pins one package directory's sorted non-test .ao filenames.
type devBinManifestDir struct {
	Dir     string   `json:"dir"`
	Entries []string `json:"entries"`
}

// devBinManifest is written beside a cached --dev executable binary in
// <AION_CACHE_DIR>/devbin/<indexKey>.json and re-verified before every cache hit.
type devBinManifest struct {
	Schema        string               `json:"schema"`
	CompilerHash  string               `json:"compiler_hash"`
	ToolchainHash string               `json:"toolchain_hash"`
	CacheSalt     string               `json:"cache_salt"`
	OS            string               `json:"os"`
	Arch          string               `json:"arch"`
	CWD           string               `json:"cwd"`
	EntryTyped    string               `json:"entry_typed"`
	EntryAbs      string               `json:"entry_abs"`
	EntryIsDir    bool                 `json:"entry_is_dir"`
	Files         []devBinManifestFile `json:"files"`
	PkgDirs       []devBinManifestDir  `json:"pkg_dirs"`
	ModFiles      []devBinManifestFile `json:"mod_files"`
	MissingPaths  []string             `json:"missing_paths"`
	AutoCerts     []devBinManifestFile `json:"auto_certs"`
	UsesSqlite    bool                 `json:"uses_sqlite"`
	UsesTLS       bool                 `json:"uses_tls"`
	ExtraLibFP    string               `json:"extra_lib_fp"`
	BinSHA256     string               `json:"bin_sha256"`
}

// devLoadTrace records every filesystem observation made by the real package loader
// during a single build invocation so the manifest can never drift from loader semantics.
type devLoadTrace struct {
	ineligible bool
	files      map[string]string   // canonical path -> sha256(exact parsed bytes)
	pkgDirs    map[string][]string // canonical dir -> sorted non-test .ao basenames
	modFiles   map[string]string   // canonical path -> sha256(exact read bytes)
	missing    map[string]bool     // cleaned path that did not exist when probed
}

func newDevLoadTrace() *devLoadTrace {
	return &devLoadTrace{
		files:    map[string]string{},
		pkgDirs:  map[string][]string{},
		modFiles: map[string]string{},
		missing:  map[string]bool{},
	}
}

func (t *devLoadTrace) recordFile(path string, raw []byte) {
	if t == nil {
		return
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		t.ineligible = true
		return
	}
	h := sha256.Sum256(raw)
	sum := hex.EncodeToString(h[:])
	if prev, ok := t.files[abs]; ok && prev != sum {
		// File changed mid-build.
		t.ineligible = true
		return
	}
	t.files[abs] = sum
}

func (t *devLoadTrace) recordPkgDir(dir string, paths []string) {
	if t == nil {
		return
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.ineligible = true
		return
	}
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	sort.Strings(names)
	t.pkgDirs[abs] = names
}

func (t *devLoadTrace) recordModFile(path string, raw []byte) {
	if t == nil {
		return
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		t.ineligible = true
		return
	}
	h := sha256.Sum256(raw)
	sum := hex.EncodeToString(h[:])
	if prev, ok := t.modFiles[abs]; ok && prev != sum {
		t.ineligible = true
		return
	}
	t.modFiles[abs] = sum
}

func (t *devLoadTrace) recordMissing(path string) {
	if t == nil {
		return
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		t.ineligible = true
		return
	}
	t.missing[abs] = true
}

func devCacheFileSHA256(path string) (string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:]), true
}

// strictCompilerHash returns the SHA-256 of the running aionc executable + proverID,
// failing closed (ok=false) if the executable cannot be read.
func strictCompilerHash() (string, bool) {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return "", false
	}
	if realExe, rerr := filepath.EvalSymlinks(exe); rerr == nil && realExe != "" {
		exe = realExe
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		return "", false
	}
	h := sha256.New()
	h.Write([]byte(devBinCacheSchema + "\x00" + proverID + "\x00"))
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil)), true
}

// toolchainEnvVars lists every environment variable that can influence C compilation,
// linking, stdlib resolution, or cache behavior.
var toolchainEnvVars = []string{
	"CC",
	"AION_STDLIB",
	"AION_PKG_CACHE",
	"AION_OPENSSL_PREFIX",
	"AION_NO_SEPARATE_BUILD",
	"PATH",
	"PKG_CONFIG_PATH",
	"SDKROOT",
	"DEVELOPER_DIR",
	"MACOSX_DEPLOYMENT_TARGET",
	"CPATH",
	"C_INCLUDE_PATH",
	"LIBRARY_PATH",
	"COMPILER_PATH",
	"CCC_OVERRIDE_OPTIONS",
}

func writeToolchainEnvHash(h interface{ Write([]byte) (int, error) }) {
	for _, k := range toolchainEnvVars {
		v, set := os.LookupEnv(k)
		if set {
			_, _ = h.Write([]byte(k + "=1:" + v + "\x00"))
		} else {
			_, _ = h.Write([]byte(k + "=0\x00"))
		}
	}
}

// strictToolchainFingerprint hashes CC (path, strict --version, stat + wrapper bytes),
// host SDK path, z3 binary fingerprint, and all toolchainEnvVars. Fails closed on error.
func strictToolchainFingerprint() (string, bool) {
	cc, err := findCCompiler()
	if err != nil || cc == "" {
		return "", false
	}
	ccResolved, err := exec.LookPath(cc)
	if err != nil || ccResolved == "" {
		ccResolved = cc
	}
	// Run --version on the unresolved path (matching computeRuntimeProfileHash) so a
	// clang -> ccache symlink reports the underlying compiler's version rather than ccache's.
	verOut, err := exec.Command(ccResolved, "--version").CombinedOutput()
	if err != nil {
		return "", false
	}
	realCC := ccResolved
	if r, rerr := filepath.EvalSymlinks(ccResolved); rerr == nil && r != "" {
		realCC = r
	}
	st, err := os.Stat(realCC)
	if err != nil {
		return "", false
	}
	h := sha256.New()
	h.Write([]byte(devBinCacheSchema + "-tc\x00"))
	h.Write([]byte(runtime.GOOS + "/" + runtime.GOARCH + "\x00"))
	h.Write([]byte(ccResolved + "\x00" + realCC + "\x00"))
	h.Write(verOut)
	h.Write([]byte{0})
	fmt.Fprintf(h, "%d:%d\x00", st.Size(), st.ModTime().UnixNano())
	if st.Size() > 0 && st.Size() < 65536 {
		raw, rerr := os.ReadFile(realCC)
		if rerr != nil {
			return "", false
		}
		h.Write(raw)
		h.Write([]byte{0})
	}
	h.Write([]byte("sdk=" + hostSDKPath() + "\x00"))
	h.Write([]byte("z3=" + fileFingerprint(findZ3Binary()) + "\x00"))
	writeToolchainEnvHash(h)
	return hex.EncodeToString(h.Sum(nil)), true
}

func extraLibsFingerprint(usesSqlite, usesTLS bool) (string, bool) {
	h := sha256.New()
	h.Write([]byte("extra-libs-v1\x00"))
	if usesSqlite {
		h.Write([]byte("sqlite=1\x00"))
		sdk := hostSDKPath()
		candidates := []string{
			filepath.Join(sdk, "usr", "include", "sqlite3.h"),
			"/usr/include/sqlite3.h",
			"/usr/local/include/sqlite3.h",
			"/opt/homebrew/include/sqlite3.h",
			"/usr/lib/libsqlite3.dylib",
			"/usr/lib/x86_64-linux-gnu/libsqlite3.so",
			"/usr/lib/aarch64-linux-gnu/libsqlite3.so",
			"/usr/lib64/libsqlite3.so",
		}
		for _, c := range candidates {
			if c == "" {
				continue
			}
			if _, err := os.Stat(c); err == nil {
				h.Write([]byte(fileFingerprint(c) + "\x00"))
			}
		}
	}
	if usesTLS {
		h.Write([]byte("tls=1\x00"))
		sslCfg, err := resolveOpenSSLConfig()
		if err != nil {
			return "", false
		}
		h.Write([]byte(strings.Join(sslCfg.CFlags, " ") + "\x00"))
		h.Write([]byte(strings.Join(sslCfg.LDFlags, " ") + "\x00"))
		for _, fl := range sslCfg.CFlags {
			if strings.HasPrefix(fl, "-I") {
				inc := strings.TrimPrefix(fl, "-I")
				for _, hdr := range []string{"openssl/ssl.h", "openssl/opensslv.h"} {
					p := filepath.Join(inc, hdr)
					if _, err := os.Stat(p); err == nil {
						h.Write([]byte(fileFingerprint(p) + "\x00"))
					}
				}
			}
		}
		for _, fl := range sslCfg.LDFlags {
			if strings.HasPrefix(fl, "-L") {
				ld := strings.TrimPrefix(fl, "-L")
				for _, lib := range []string{"libssl.dylib", "libcrypto.dylib", "libssl.so", "libcrypto.so", "libssl.a", "libcrypto.a"} {
					p := filepath.Join(ld, lib)
					if _, err := os.Stat(p); err == nil {
						h.Write([]byte(fileFingerprint(p) + "\x00"))
					}
				}
			}
		}
		// Also probe standard system OpenSSL locations (e.g. Linux /usr without explicit -I/-L).
		for _, sysP := range []string{
			"/usr/include/openssl/ssl.h",
			"/usr/include/openssl/opensslv.h",
			"/usr/lib/x86_64-linux-gnu/libssl.so",
			"/usr/lib/x86_64-linux-gnu/libcrypto.so",
			"/usr/lib/aarch64-linux-gnu/libssl.so",
			"/usr/lib/aarch64-linux-gnu/libcrypto.so",
			"/usr/lib64/libssl.so",
			"/usr/lib64/libcrypto.so",
		} {
			if _, err := os.Stat(sysP); err == nil {
				h.Write([]byte(fileFingerprint(sysP) + "\x00"))
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

// devBinCacheContext holds pre-computed lookup coordinates for one eligible --dev build.
type devBinCacheContext struct {
	storeRoot     string
	indexKey      string
	manifestPath  string
	binPath       string
	compilerHash  string
	toolchainHash string
	cwd           string
	entryTyped    string
	entryAbs      string
	entryIsDir    bool
	cacheSalt     string
}

func prepareDevBinCache(
	entryTyped string,
	cfg CompilerConfig,
	storeRoot string,
) (*devBinCacheContext, bool) {
	if storeRoot == "" || entryTyped == "" {
		return nil, false
	}
	if !cfg.DevBuild || cfg.NoCache || cfg.BuildMode != "" ||
		cfg.ViperOpt || cfg.ReportElided || cfg.SimMode || cfg.TargetMetal ||
		cfg.DebugInfo || cfg.Cover || cfg.RCStats {
		return nil, false
	}
	if os.Getenv("AION_KEEP_USER_OBJ") == "1" {
		return nil, false
	}
	if runtime.GOOS == "darwin" && (cfg.ASan || cfg.TSan) {
		return nil, false
	}
	st, err := os.Stat(entryTyped)
	if err != nil {
		return nil, false
	}
	absEntry, err := filepath.Abs(entryTyped)
	if err != nil {
		return nil, false
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, false
	}
	compHash, ok := strictCompilerHash()
	if !ok {
		return nil, false
	}
	tcHash, ok := strictToolchainFingerprint()
	if !ok {
		return nil, false
	}

	h := sha256.New()
	h.Write([]byte(devBinCacheSchema + "\x00"))
	h.Write([]byte(compHash + "\x00"))
	h.Write([]byte(tcHash + "\x00"))
	h.Write([]byte(cfg.CacheSalt() + "\x00"))
	h.Write([]byte(runtime.GOOS + "/" + runtime.GOARCH + "\x00"))
	h.Write([]byte(cwd + "\x00"))
	h.Write([]byte(entryTyped + "\x00"))
	h.Write([]byte(absEntry + "\x00"))
	if st.IsDir() {
		h.Write([]byte("dir=1\x00"))
	} else {
		h.Write([]byte("dir=0\x00"))
	}
	key := hex.EncodeToString(h.Sum(nil))[:32]
	dir := filepath.Join(storeRoot, "devbin")
	return &devBinCacheContext{
		storeRoot:     storeRoot,
		indexKey:      key,
		manifestPath:  filepath.Join(dir, key+".json"),
		binPath:       filepath.Join(dir, key+".bin"),
		compilerHash:  compHash,
		toolchainHash: tcHash,
		cwd:           cwd,
		entryTyped:    entryTyped,
		entryAbs:      absEntry,
		entryIsDir:    st.IsDir(),
		cacheSalt:     cfg.CacheSalt(),
	}, true
}

func verifyManifestObservations(m *devBinManifest) bool {
	for _, miss := range m.MissingPaths {
		if _, err := os.Lstat(miss); !os.IsNotExist(err) {
			return false
		}
	}
	for _, mf := range m.ModFiles {
		sum, ok := devCacheFileSHA256(mf.Path)
		if !ok || sum != mf.SHA256 {
			return false
		}
	}
	for _, pd := range m.PkgDirs {
		paths, err := packageSources(pd.Dir, false)
		if err != nil {
			return false
		}
		if len(paths) != len(pd.Entries) {
			return false
		}
		got := make([]string, len(paths))
		for i, p := range paths {
			got[i] = filepath.Base(p)
		}
		sort.Strings(got)
		for i := range got {
			if got[i] != pd.Entries[i] {
				return false
			}
		}
	}
	for _, f := range m.Files {
		sum, ok := devCacheFileSHA256(f.Path)
		if !ok || sum != f.SHA256 {
			return false
		}
	}
	for _, ac := range m.AutoCerts {
		sum, ok := devCacheFileSHA256(ac.Path)
		if !ok || sum != ac.SHA256 {
			return false
		}
	}
	return true
}

// tryDevBinCacheHit validates the recorded loader manifest, extra library fingerprints,
// and cached binary SHA-256; on hit, atomically copies the cached binary to outBin.
func tryDevBinCacheHit(bc *devBinCacheContext, outBin string) bool {
	if bc == nil || outBin == "" {
		return false
	}
	raw, err := os.ReadFile(bc.manifestPath)
	if err != nil {
		return false
	}
	var m devBinManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	if m.Schema != devBinCacheSchema ||
		m.CompilerHash != bc.compilerHash ||
		m.ToolchainHash != bc.toolchainHash ||
		m.CacheSalt != bc.cacheSalt ||
		m.OS != runtime.GOOS ||
		m.Arch != runtime.GOARCH ||
		m.CWD != bc.cwd ||
		m.EntryTyped != bc.entryTyped ||
		m.EntryAbs != bc.entryAbs ||
		m.EntryIsDir != bc.entryIsDir ||
		m.BinSHA256 == "" {
		return false
	}
	if !verifyManifestObservations(&m) {
		return false
	}
	extraFP, ok := extraLibsFingerprint(m.UsesSqlite, m.UsesTLS)
	if !ok || extraFP != m.ExtraLibFP {
		return false
	}
	binBytes, err := os.ReadFile(bc.binPath)
	if err != nil {
		return false
	}
	bh := sha256.Sum256(binBytes)
	if hex.EncodeToString(bh[:]) != m.BinSHA256 {
		return false
	}
	if err := writeFileAtomic(outBin, binBytes, 0o755); err != nil {
		return false
	}
	return true
}

// storeDevBinCache builds and re-verifies the loader manifest (rejecting mid-build edits)
// and atomically persists the binary before its manifest.
func storeDevBinCache(
	bc *devBinCacheContext,
	trace *devLoadTrace,
	f *File,
	outBin string,
	autoCertDir string,
	autoCertPaths []string,
) {
	reason := storeDevBinCacheChecked(bc, trace, f, outBin, autoCertDir, autoCertPaths)
	if reason != "" && os.Getenv("AION_DEBUG_DEVCACHE") == "1" {
		fmt.Fprintf(os.Stderr, "devbin_store_skip: %s\n", reason)
	}
}

func storeDevBinCacheChecked(
	bc *devBinCacheContext,
	trace *devLoadTrace,
	f *File,
	outBin string,
	autoCertDir string,
	autoCertPaths []string,
) string {
	if bc == nil || trace == nil || f == nil {
		return "nil_ctx"
	}
	if trace.ineligible {
		return "trace_ineligible"
	}
	if len(trace.files) == 0 {
		return "no_files"
	}
	usesSqlite := fileUsesSqlite(f)
	usesTLS := fileUsesTLSSys(f)
	extraFP, ok := extraLibsFingerprint(usesSqlite, usesTLS)
	if !ok {
		return "extra_libs"
	}
	binBytes, err := os.ReadFile(outBin)
	if err != nil || len(binBytes) == 0 {
		return "read_bin"
	}
	bh := sha256.Sum256(binBytes)

	m := devBinManifest{
		Schema:        devBinCacheSchema,
		CompilerHash:  bc.compilerHash,
		ToolchainHash: bc.toolchainHash,
		CacheSalt:     bc.cacheSalt,
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		CWD:           bc.cwd,
		EntryTyped:    bc.entryTyped,
		EntryAbs:      bc.entryAbs,
		EntryIsDir:    bc.entryIsDir,
		UsesSqlite:    usesSqlite,
		UsesTLS:       usesTLS,
		ExtraLibFP:    extraFP,
		BinSHA256:     hex.EncodeToString(bh[:]),
	}
	for p, sum := range trace.files {
		m.Files = append(m.Files, devBinManifestFile{Path: p, SHA256: sum})
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })

	for d, entries := range trace.pkgDirs {
		cp := append([]string(nil), entries...)
		sort.Strings(cp)
		m.PkgDirs = append(m.PkgDirs, devBinManifestDir{Dir: d, Entries: cp})
	}
	sort.Slice(m.PkgDirs, func(i, j int) bool { return m.PkgDirs[i].Dir < m.PkgDirs[j].Dir })

	for p, sum := range trace.modFiles {
		m.ModFiles = append(m.ModFiles, devBinManifestFile{Path: p, SHA256: sum})
	}
	sort.Slice(m.ModFiles, func(i, j int) bool { return m.ModFiles[i].Path < m.ModFiles[j].Path })

	for p := range trace.missing {
		if _, foundMod := trace.modFiles[p]; foundMod {
			continue
		}
		if _, foundFile := trace.files[p]; foundFile {
			continue
		}
		if _, foundDir := trace.pkgDirs[p]; foundDir {
			continue
		}
		m.MissingPaths = append(m.MissingPaths, p)
	}
	sort.Strings(m.MissingPaths)

	if autoCertDir != "" {
		absAutoDir, err := filepath.Abs(autoCertDir)
		if err != nil {
			return "abs_auto_dir"
		}
		seenCert := map[string]bool{}
		for _, cp := range autoCertPaths {
			diskPath := cp
			wantHash := ""
			if at := strings.LastIndexByte(cp, '@'); at > 0 && len(cp)-at-1 == 64 {
				diskPath = cp[:at]
				wantHash = cp[at+1:]
			}
			absCP, err := filepath.Abs(diskPath)
			if err != nil || seenCert[absCP] {
				continue
			}
			if !pathInside(absCP, absAutoDir) {
				continue
			}
			sum, ok := devCacheFileSHA256(absCP)
			if !ok || (wantHash != "" && sum != wantHash) {
				return "read_auto_cert"
			}
			seenCert[absCP] = true
			m.AutoCerts = append(m.AutoCerts, devBinManifestFile{Path: absCP, SHA256: sum})
		}
		sort.Slice(m.AutoCerts, func(i, j int) bool { return m.AutoCerts[i].Path < m.AutoCerts[j].Path })
	}

	// Re-verify every filesystem observation against disk BEFORE storing so an edit
	// during the build can never file an old binary under new source contents.
	if !verifyManifestObservations(&m) {
		return "verify_manifest"
	}

	if err := os.MkdirAll(filepath.Dir(bc.manifestPath), 0o755); err != nil {
		return "mkdir"
	}
	// Write binary FIRST, manifest SECOND (atomic renames) so readers never see a
	// manifest referencing an unwritten/partial binary.
	if err := writeFileAtomic(bc.binPath, binBytes, 0o755); err != nil {
		return "write_bin"
	}
	mBytes, err := json.Marshal(&m)
	if err != nil {
		return "marshal"
	}
	if err := writeFileAtomic(bc.manifestPath, mBytes, 0o644); err != nil {
		return "write_manifest"
	}
	return ""
}

// devBinArgsAllowed enforces a strict CLI flag allowlist so any unknown or
// non-cacheable build flag fails closed by bypassing the whole-binary dev cache.
func devBinArgsAllowed(args []string) bool {
	posCount := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-o":
			if i+1 >= len(args) {
				return false
			}
			i++
		case "--dev", "--strict-caps", "--no-proof-opt", "--atomic-rc", "--asan", "--tsan":
			// Allowed safe flags.
		default:
			if strings.HasPrefix(a, "-") {
				return false
			}
			posCount++
			if posCount > 1 {
				return false
			}
		}
	}
	return posCount == 1
}

func fileUsesTLSSys(f *File) bool {
	if f == nil {
		return false
	}
	for _, fn := range f.Funcs {
		if strings.HasPrefix(fn.Name, "tls_sys.") || strings.Contains(fn.Name, "tls_sys_") ||
			strings.Contains(filepath.ToSlash(fn.File), "stdlib/tls/sys/") {
			return true
		}
	}
	return false
}
