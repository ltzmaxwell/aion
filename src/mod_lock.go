package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// ModRequire represents a `require <module> <ref> [url]` directive in `aion.mod`.
type ModRequire struct {
	Module string
	Ref    string
	URL    string // optional explicit Git URL; defaults to https://<Module>.git
}

// AionLock is the canonical `aion.lock` lockfile pinning remote/Git dependencies
// to exact 40-char Git commits, source tree SHA-256 hashes, and proof cert hashes.
type AionLock struct {
	LockVersion  int         `json:"lock_version"`
	Module       string      `json:"module"`
	Aion         string      `json:"aion"`
	Dependencies []LockedDep `json:"dependencies"`
}

// LockedDep pins one required module in `aion.lock`.
type LockedDep struct {
	Module       string          `json:"module"`
	URL          string          `json:"url"`
	RequestedRef string          `json:"requested_ref"`
	Commit       string          `json:"commit"`
	TreeHash     string          `json:"tree_hash"`
	Packages     []LockedPackage `json:"packages"`
}

// LockedPackage records the verified source and certificate hash of one package inside a LockedDep.
type LockedPackage struct {
	ImportPath string `json:"import_path"`
	SourceHash string `json:"source_hash"`
	CertHash   string `json:"cert_hash"`
	Status     string `json:"status"`
}

func validateModPath(modPath string) error {
	if modPath == "" || strings.HasPrefix(modPath, "-") || strings.HasPrefix(modPath, "/") || strings.HasSuffix(modPath, "/") {
		return fmt.Errorf("E309_LOCK_MISMATCH: invalid module path %q", modPath)
	}
	if strings.ContainsAny(modPath, "\x00\r\n\t \\") {
		return fmt.Errorf("E309_LOCK_MISMATCH: invalid characters in module path %q", modPath)
	}
	for _, seg := range strings.Split(modPath, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("E309_LOCK_MISMATCH: invalid path segment %q in module path %q", seg, modPath)
		}
		for _, r := range seg {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_') {
				return fmt.Errorf("E309_LOCK_MISMATCH: disallowed character %q in module path %q", r, modPath)
			}
		}
	}
	return nil
}

func validateGitRef(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, "\x00\r\n\t ") || strings.Contains(ref, "..") {
		return fmt.Errorf("E309_LOCK_MISMATCH: invalid git ref %q", ref)
	}
	return nil
}

func validateGitURL(rawURL string) error {
	if rawURL == "" {
		return nil
	}
	if strings.HasPrefix(rawURL, "-") || strings.ContainsAny(rawURL, "\x00\r\n\t ") {
		return fmt.Errorf("E309_LOCK_MISMATCH: invalid git URL %q", rawURL)
	}
	return nil
}

// resolveLockedPkgDir safely resolves impPath beneath cachedDir for module modPath,
// rejecting path traversal, non-prefix paths, and escapes outside cachedDir.
func resolveLockedPkgDir(cachedDir, modPath, impPath string) (string, error) {
	if impPath == "" || strings.ContainsAny(impPath, "\x00\r\n\t \\") {
		return "", fmt.Errorf("E309_LOCK_MISMATCH: invalid locked import path %q", impPath)
	}
	if impPath != modPath && !strings.HasPrefix(impPath, modPath+"/") {
		return "", fmt.Errorf("E309_LOCK_MISMATCH: locked import path %q is outside module %q", impPath, modPath)
	}
	pkgDir := cachedDir
	if impPath != modPath {
		rel := strings.TrimPrefix(impPath, modPath+"/")
		for _, seg := range strings.Split(rel, "/") {
			if seg == "" || seg == "." || seg == ".." {
				return "", fmt.Errorf("E309_LOCK_MISMATCH: path traversal segment %q in import path %q", seg, impPath)
			}
		}
		pkgDir = filepath.Join(cachedDir, filepath.FromSlash(rel))
	}
	absRoot, err := filepath.Abs(cachedDir)
	if err != nil {
		return "", err
	}
	absPkg, err := filepath.Abs(pkgDir)
	if err != nil {
		return "", err
	}
	if !isPathWithinRoot(absRoot, absPkg) {
		return "", fmt.Errorf("E309_LOCK_MISMATCH: locked package path %q escapes module root %q", impPath, modPath)
	}
	if realRoot, err1 := filepath.EvalSymlinks(absRoot); err1 == nil {
		if realPkg, err2 := filepath.EvalSymlinks(absPkg); err2 == nil {
			if !isPathWithinRoot(realRoot, realPkg) {
				return "", fmt.Errorf("E309_LOCK_MISMATCH: locked package symlink %q escapes module root %q", impPath, modPath)
			}
		}
	}
	return pkgDir, nil
}

func resolveGitURL(modRoot, modPath, explicitURL string) (string, error) {
	u := strings.TrimSpace(explicitURL)
	if u == "" {
		u = "https://" + modPath + ".git"
	}
	if strings.HasPrefix(u, "-") || strings.ContainsAny(u, "\x00\r\n\t ") {
		return "", fmt.Errorf("E309_LOCK_MISMATCH: invalid git URL %q", u)
	}
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "ssh://") || strings.HasPrefix(u, "git@") || strings.HasPrefix(u, "file://") {
		return u, nil
	}
	// Local filesystem path relative to modRoot -> normalized file:// URL.
	abs := u
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(modRoot, filepath.FromSlash(u))
	}
	abs = filepath.Clean(abs)
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		return "file:///" + slashed, nil
	}
	return "file://" + slashed, nil
}

func aionPkgCacheRoot() (string, error) {
	if env := strings.TrimSpace(os.Getenv("AION_PKG_CACHE")); env != "" {
		return filepath.Abs(env)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".aion", "pkg", "mod"), nil
	}
	uc, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(uc, "aion", "pkg", "mod"), nil
}

// realPath is p made absolute with symlinks resolved in its longest existing prefix.
func realPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	rest := ""
	for cur := abs; ; {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// cachedModuleSnapshot reports whether dir lies in the package cache and returns the fetched
// module snapshot holding it (the first `<module>@<commit>` directory under the cache root),
// with symlinks resolved; a cache path outside any snapshot is confined to dir itself.
func cachedModuleSnapshot(dir string) (snap string, ok bool) {
	cacheRoot, err := aionPkgCacheRoot()
	if err != nil {
		return "", false
	}
	root, real := realPath(cacheRoot), realPath(dir)
	if !isPathWithinRoot(root, real) {
		return "", false
	}
	rel, _ := filepath.Rel(root, real)
	cur := root
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, seg)
		if strings.Contains(seg, "@") {
			return cur, true
		}
	}
	return real, true
}

// modCacheDir is the cache entry of modPath at commit, a full 40-digit lowercase SHA. Upper
// case letters are written as '!' and the lower one, so a case-blind disk keeps two apart.
func modCacheDir(cacheRoot, modPath, commit string) (string, error) {
	if err := validateModPath(modPath); err != nil {
		return "", err
	}
	if !isFullCommitSHA(commit) {
		return "", fmt.Errorf("E309_LOCK_MISMATCH: invalid commit SHA %q (want 40 lowercase hex digits)", commit)
	}
	var enc strings.Builder
	for _, r := range modPath {
		if r >= 'A' && r <= 'Z' {
			enc.WriteByte('!')
			r += 'a' - 'A'
		}
		enc.WriteRune(r)
	}
	return filepath.Join(cacheRoot, filepath.FromSlash(enc.String())+"@"+commit), nil
}

func isFullCommitSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f') {
			return false
		}
	}
	return true
}

// hashModuleTree computes a deterministic SHA-256 digest over all files under root
// (excluding .git and .aion) and fails closed on symlinks.
func hashModuleTree(root string) (string, error) {
	var rels []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if p == root {
			return nil
		}
		name := d.Name()
		if d.IsDir() && (name == ".git" || name == ".aion") {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("E309_LOCK_MISMATCH: symlink %q is forbidden inside cached module %s", p, root)
		}
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		rels = append(rels, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(rels)
	h := sha256.New()
	h.Write([]byte("aion-mod-tree-v1\x00"))
	for _, rel := range rels {
		full := filepath.Join(root, filepath.FromSlash(rel))
		st, lerr := os.Lstat(full)
		if lerr != nil {
			return "", lerr
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("E309_LOCK_MISMATCH: symlink %q is forbidden inside cached module", rel)
		}
		raw, rerr := os.ReadFile(full)
		if rerr != nil {
			return "", rerr
		}
		fmt.Fprintf(h, "%s\x00%d\x00", rel, len(raw))
		h.Write(raw)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func loadAionLock(modRoot string) (*AionLock, bool, error) {
	lockPath := filepath.Join(modRoot, "aion.lock")
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var lk AionLock
	if err := decodeStrictJSON(raw, &lk); err != nil {
		return nil, true, fmt.Errorf("E309_LOCK_MISMATCH: invalid aion.lock JSON: %v", err)
	}
	if lk.LockVersion != 1 {
		return nil, true, fmt.Errorf("E309_LOCK_MISMATCH: unsupported aion.lock version %d", lk.LockVersion)
	}
	return &lk, true, nil
}

func writeAionLock(modRoot string, lk *AionLock) error {
	sort.Slice(lk.Dependencies, func(i, j int) bool {
		return lk.Dependencies[i].Module < lk.Dependencies[j].Module
	})
	for i := range lk.Dependencies {
		sort.Slice(lk.Dependencies[i].Packages, func(a, b int) bool {
			return lk.Dependencies[i].Packages[a].ImportPath < lk.Dependencies[i].Packages[b].ImportPath
		})
	}
	raw, err := json.MarshalIndent(lk, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeFileAtomic(filepath.Join(modRoot, "aion.lock"), raw, 0o644)
}

// writeFileAtomic writes data via a same-directory temp file + rename so concurrent
// builds/tests never observe half-written certs, lockfiles, or cached binaries.
func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tf, err := os.CreateTemp(dir, ".aion_tmp_*")
	if err != nil {
		return err
	}
	tmpName := tf.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tf.Write(data); err != nil {
		_ = tf.Close()
		return err
	}
	if err := tf.Chmod(perm); err != nil {
		_ = tf.Close()
		return err
	}
	if err := tf.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// resolveLockedImportDir maps an import path against pinned modules in `aion.lock`.
// Never used in sandbox mode (which resolves only fixed-root std/*).
func resolveLockedImportDir(mod *AionMod, impPath string) (string, bool) {
	if mod == nil {
		return "", false
	}
	lk, exists, err := loadAionLock(mod.Root)
	if err != nil || !exists {
		return "", false
	}
	cacheRoot, err := aionPkgCacheRoot()
	if err != nil {
		return "", false
	}
	bestIdx := -1
	bestLen := 0
	for i, dep := range lk.Dependencies {
		if impPath == dep.Module || strings.HasPrefix(impPath, dep.Module+"/") {
			if len(dep.Module) > bestLen {
				bestLen = len(dep.Module)
				bestIdx = i
			}
		}
	}
	if bestIdx < 0 {
		return "", false
	}
	dep := lk.Dependencies[bestIdx]
	listed := false
	for _, lp := range dep.Packages {
		if lp.ImportPath == impPath {
			listed = true
			break
		}
	}
	if !listed {
		return "", false
	}
	cachedDir, err := modCacheDir(cacheRoot, dep.Module, dep.Commit)
	if err != nil {
		return "", false
	}
	pkgDir, err := resolveLockedPkgDir(cachedDir, dep.Module, impPath)
	if err != nil {
		return "", false
	}
	return pkgDir, true
}

// gitProtocolOf names the transport git would use for u: https, http, ssh, file, or "" if unknown.
func gitProtocolOf(u string) string {
	for _, p := range []string{"https", "http", "ssh", "file"} {
		if strings.HasPrefix(u, p+"://") {
			return p
		}
	}
	if strings.HasPrefix(u, "git@") {
		return "ssh" // scp-like git@host:path
	}
	return ""
}

// parseGitProtocols reads the --allow-git-protocol list (comma-separated file, ssh, http).
func parseGitProtocols(list string) ([]string, error) {
	var out []string
	for _, p := range strings.Split(list, ",") {
		p = strings.TrimSpace(p)
		switch p {
		case "file", "ssh", "http":
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		case "https", "":
		default:
			return nil, fmt.Errorf("aionc mod: --allow-git-protocol takes file, ssh or http, not %q", p)
		}
	}
	return out, nil
}

// gitEnv is the whole environment git runs with: no user or system config (so no credential
// helpers, includeIf, url rewrites or hooks), no GIT_* from the caller, only allowed protocols.
func gitEnv(home string, allow []string) []string {
	env := []string{
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + home,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=" + strings.Join(append([]string{"https"}, allow...), ":"),
		"LC_ALL=C",
	}
	keep := []string{"PATH", "TMPDIR", "SYSTEMROOT", "WINDIR", "TEMP", "TMP", "SSL_CERT_FILE", "SSL_CERT_DIR",
		"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"}
	if slices.Contains(allow, "ssh") {
		keep = append(keep, "SSH_AUTH_SOCK")
	}
	for _, k := range keep {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// gitHardening is prepended to every git invocation.
var gitHardening = []string{
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.symlinks=false",
	"-c", "submodule.recurse=false",
	"-c", "core.fsmonitor=false",
	"-c", "protocol.ext.allow=never",
	"-c", "credential.helper=",
}

// fetchGitModule clones a Git repository into the content-addressed cache at the exact commit
// resolved from ref, strips .git, verifies no symlinks, and returns (commit, treeHash, cachedDir).
// Only https is fetched unless allow names file, ssh or http.
func fetchGitModule(cacheRoot, modPath, gitURL, ref string, allow []string) (string, string, string, error) {
	if err := validateModPath(modPath); err != nil {
		return "", "", "", err
	}
	if err := validateGitRef(ref); err != nil {
		return "", "", "", err
	}
	if proto := gitProtocolOf(gitURL); proto != "https" && !slices.Contains(allow, proto) {
		if proto == "" {
			return "", "", "", fmt.Errorf("aionc mod: git URL %q uses an unsupported protocol (https, or file/ssh/http with --allow-git-protocol)", gitURL)
		}
		return "", "", "", fmt.Errorf("aionc mod: git URL %q uses %s, which is off by default; pass --allow-git-protocol %s to allow it", gitURL, proto, proto)
	}
	if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
		return "", "", "", err
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return "", "", "", fmt.Errorf("aionc mod: git not found in PATH (required to fetch remote/git dependencies)")
	}
	tmpParent, err := os.MkdirTemp(cacheRoot, ".fetch_*")
	if err != nil {
		return "", "", "", err
	}
	defer os.RemoveAll(tmpParent)
	repoDir := filepath.Join(tmpParent, "repo")
	gitHome := filepath.Join(tmpParent, "home")
	if err := os.Mkdir(gitHome, 0o700); err != nil {
		return "", "", "", err
	}
	env := gitEnv(gitHome, allow)

	runGit := func(dir string, args ...string) (string, error) {
		cmd := exec.Command(gitBin, append(slices.Clone(gitHardening), args...)...)
		if dir != "" {
			cmd.Dir = dir
		}
		cmd.Env = env
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if rerr := cmd.Run(); rerr != nil {
			return "", fmt.Errorf("git %s failed: %v\n%s", strings.Join(args, " "), rerr, strings.TrimSpace(out.String()))
		}
		return strings.TrimSpace(out.String()), nil
	}

	if _, err := runGit("", "clone", "--no-checkout", "--template=", "--", gitURL, repoDir); err != nil {
		return "", "", "", err
	}
	if _, err := runGit(repoDir, "checkout", "--quiet", ref, "--"); err != nil {
		// Fall back to `git checkout --quiet <ref>` for branch/tag/commit refs when `--` is treated as pathspec.
		if _, err2 := runGit(repoDir, "checkout", "--quiet", ref); err2 != nil {
			return "", "", "", err2
		}
	}
	commit, err := runGit(repoDir, "rev-parse", "HEAD")
	if err != nil {
		return "", "", "", err
	}
	if !isFullCommitSHA(commit) {
		return "", "", "", fmt.Errorf("E309_LOCK_MISMATCH: unexpected git commit SHA %q", commit)
	}
	// Strip .git metadata so cached module is an immutable source snapshot.
	if err := os.RemoveAll(filepath.Join(repoDir, ".git")); err != nil {
		return "", "", "", err
	}
	treeHash, err := hashModuleTree(repoDir)
	if err != nil {
		return "", "", "", err
	}
	finalDir, err := modCacheDir(cacheRoot, modPath, commit)
	if err != nil {
		return "", "", "", err
	}
	if err := os.MkdirAll(filepath.Dir(finalDir), 0o755); err != nil {
		return "", "", "", err
	}
	unlock, err := lockCacheEntry(finalDir)
	if err != nil {
		return "", "", "", err
	}
	defer unlock()
	if st, serr := os.Stat(finalDir); serr == nil && st.IsDir() {
		existingHash, herr := hashModuleTree(finalDir)
		if herr == nil && existingHash == treeHash {
			return commit, treeHash, finalDir, nil
		}
		_ = os.RemoveAll(finalDir)
	}
	if err := os.Rename(repoDir, finalDir); err != nil {
		return "", "", "", err
	}
	return commit, treeHash, finalDir, nil
}

// discoverModulePackages finds all non-test library package directories inside a fetched module.
func discoverModulePackages(modDir, modPath string) ([]string, error) {
	pkgDirs := map[string]bool{}
	err := filepath.WalkDir(modDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == ".aion" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".ao") && !strings.HasSuffix(d.Name(), "_test.ao") {
			pkgDirs[filepath.Dir(p)] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []string
	for dir := range pkgDirs {
		// Include only library packages (whose declared package matches directory name and != "main").
		f, _, diag := loadPackage(dir)
		if diag != nil || f.Package == "main" {
			continue
		}
		out = append(out, dir)
	}
	sort.Strings(out)
	return out, nil
}

// certifyModulePackages proves every library package inside modDir, writes cached certs
// into certCacheDir, and returns the locked package metadata.
// A strict workspace, or a module declaring `caps strict` itself, certifies its packages strictly.
func certifyModulePackages(modDir, modPath, certCacheDir string, strict bool) ([]LockedPackage, error) {
	pkgDirs, err := discoverModulePackages(modDir, modPath)
	if err != nil {
		return nil, err
	}
	strict = strict || modDeclaresStrictCaps(modDir)
	var locked []LockedPackage
	for _, dir := range pkgDirs {
		rel, rerr := filepath.Rel(modDir, dir)
		if rerr != nil {
			return nil, rerr
		}
		impPath := modPath
		if rel != "." {
			impPath = modPath + "/" + filepath.ToSlash(rel)
		}
		depCerts, clean, d, aerr := autoProveDepsWithCache(dir, nil, certCacheDir)
		if aerr != nil {
			return nil, fmt.Errorf("%s: %v", impPath, aerr)
		}
		if d != nil {
			clean()
			return nil, fmt.Errorf("%s: [%s] %s", impPath, d.ErrorCode, d.Message)
		}
		u, ld, lerr := loadUnit(dir, depCerts)
		clean()
		if lerr != nil {
			return nil, fmt.Errorf("%s: %v", impPath, lerr)
		}
		if ld != nil {
			return nil, fmt.Errorf("%s: [%s] %s", impPath, ld.ErrorCode, ld.Message)
		}
		if cd := checkFileCaps(u.File, strict); cd != nil {
			return nil, fmt.Errorf("%s: [%s] %s", impPath, cd.ErrorCode, cd.Message)
		}
		obs, pd := proveFile(u.File)
		if pd != nil {
			return nil, fmt.Errorf("%s: [%s] %s", impPath, pd.ErrorCode, pd.Message)
		}
		if nd := refuseNopanic(u.File); nd != nil {
			return nil, fmt.Errorf("%s: [%s] %s", impPath, nd.ErrorCode, nd.Message)
		}
		c := certFor(u, obs)
		if c.Status != "proven" {
			return nil, fmt.Errorf("E305_CERT_UNPROVEN: dependency package %q is %s (unknown=%d)", impPath, c.Status, c.ProverInfo.ObligationsUnknown)
		}
		if certCacheDir != "" {
			cp := certCachePath(certCacheDir, u.File.Package, u.FileHash, dir)
			if err := writeFileAtomic(cp, makeCert(u, obs), 0o644); err != nil {
				return nil, err
			}
		}
		locked = append(locked, LockedPackage{
			ImportPath: impPath,
			SourceHash: u.FileHash,
			CertHash:   c.CertHash,
			Status:     c.Status,
		})
	}
	return locked, nil
}

var verifyingLockRoots = map[string]bool{}

// verifyAionLock checks that `aion.lock` matches `aion.mod` requires, every cached module
// exists and matches its pinned `tree_hash`, and every locked package source/cert hash matches.
func verifyAionLock(mod *AionMod) error {
	if mod == nil {
		return nil
	}
	if verifyingLockRoots[mod.Root] {
		return nil
	}
	verifyingLockRoots[mod.Root] = true
	defer delete(verifyingLockRoots, mod.Root)
	lk, exists, err := loadAionLock(mod.Root)
	if err != nil {
		return err
	}
	if !exists {
		if len(mod.Requires) > 0 {
			return fmt.Errorf("E309_LOCK_MISMATCH: aion.mod declares %d require(s) but aion.lock is missing (run `aionc mod tidy`)", len(mod.Requires))
		}
		return nil
	}
	byMod := map[string]LockedDep{}
	for _, dep := range lk.Dependencies {
		byMod[dep.Module] = dep
	}
	for _, req := range mod.Requires {
		dep, ok := byMod[req.Module]
		if !ok {
			return fmt.Errorf("E309_LOCK_MISMATCH: required module %q missing from aion.lock (run `aionc mod tidy`)", req.Module)
		}
		if dep.RequestedRef != req.Ref {
			return fmt.Errorf("E309_LOCK_MISMATCH: module %q ref mismatch (aion.mod=%q, aion.lock=%q; run `aionc mod tidy`)", req.Module, req.Ref, dep.RequestedRef)
		}
		wantURL, uerr := resolveGitURL(mod.Root, req.Module, req.URL)
		if uerr != nil {
			return uerr
		}
		if dep.URL != wantURL {
			return fmt.Errorf("E309_LOCK_MISMATCH: module %q URL mismatch (aion.mod=%q, aion.lock=%q)", req.Module, wantURL, dep.URL)
		}
	}
	cacheRoot, err := aionPkgCacheRoot()
	if err != nil {
		return err
	}
	certCacheDir := filepath.Join(mod.Root, ".aion", "certs")
	for _, dep := range lk.Dependencies {
		cachedDir, merr := modCacheDir(cacheRoot, dep.Module, dep.Commit)
		if merr != nil {
			return merr
		}
		if st, serr := os.Stat(cachedDir); serr != nil || !st.IsDir() {
			return fmt.Errorf("E309_LOCK_MISMATCH: cached module %s@%s missing at %s (run `aionc mod tidy`)", dep.Module, dep.Commit[:minInt(12, len(dep.Commit))], cachedDir)
		}
		gotTree, herr := hashModuleTree(cachedDir)
		if herr != nil {
			return herr
		}
		if gotTree != dep.TreeHash {
			return fmt.Errorf("E309_LOCK_MISMATCH: cached module %q tree_hash mismatch (expected %s, got %s)", dep.Module, dep.TreeHash, gotTree)
		}
		// Reject lockfiles that strip or omit library packages present in the cached module tree.
		discDirs, derr := discoverModulePackages(cachedDir, dep.Module)
		if derr != nil {
			return fmt.Errorf("E309_LOCK_MISMATCH: failed to enumerate packages in %q: %v", dep.Module, derr)
		}
		lockedPkgSet := make(map[string]bool, len(dep.Packages))
		for _, lp := range dep.Packages {
			lockedPkgSet[lp.ImportPath] = true
		}
		for _, ddir := range discDirs {
			rel, rerr := filepath.Rel(cachedDir, ddir)
			if rerr != nil {
				return rerr
			}
			wantImp := dep.Module
			if rel != "." {
				wantImp = dep.Module + "/" + filepath.ToSlash(rel)
			}
			if !lockedPkgSet[wantImp] {
				return fmt.Errorf("E309_LOCK_MISMATCH: module %q omits package %q from aion.lock", dep.Module, wantImp)
			}
		}
		for _, lp := range dep.Packages {
			if lp.Status != "proven" {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q has non-proven status %q", lp.ImportPath, lp.Status)
			}
			pkgDir, perr := resolveLockedPkgDir(cachedDir, dep.Module, lp.ImportPath)
			if perr != nil {
				return perr
			}
			f, srcHash, diag := loadPackage(pkgDir)
			if diag != nil {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q failed to load: %s", lp.ImportPath, diag.Message)
			}
			if srcHash != lp.SourceHash {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q source_hash mismatch (expected %s, got %s)", lp.ImportPath, lp.SourceHash, srcHash)
			}
			// If a local cached cert exists, verify it hasn't been tampered with, AND ALWAYS
			// re-prove live below so an attacker cannot poison both aion.lock and .aion/certs/.
			cp := certCachePath(certCacheDir, f.Package, srcHash, pkgDir)
			if certs, cerr := loadCerts([]string{cp}); cerr == nil {
				if c, ok := certs[f.Package]; ok {
					if certSelfCheck(c) != nil || c.FileHash != srcHash || c.Status != "proven" {
						return fmt.Errorf("E309_LOCK_MISMATCH: cached cert for %q failed integrity check", lp.ImportPath)
					}
					if c.CertHash != lp.CertHash {
						return fmt.Errorf("E309_LOCK_MISMATCH: cached cert hash for %q does not match aion.lock (%s != %s)", lp.ImportPath, c.CertHash, lp.CertHash)
					}
				}
			}
			// Always re-prove locked package live so unsigned local caches can never bypass verification.
			depCerts, clean, d, aerr := autoProveDepsWithCache(pkgDir, nil, "")
			if aerr != nil {
				return fmt.Errorf("E309_LOCK_MISMATCH: failed to verify locked package %q: %v", lp.ImportPath, aerr)
			}
			if d != nil {
				clean()
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q deps failed: %s", lp.ImportPath, d.Message)
			}
			u, ld, lerr := loadUnit(pkgDir, depCerts)
			clean()
			if lerr != nil {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q load failed: %v", lp.ImportPath, lerr)
			}
			if ld != nil {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q load failed: %s", lp.ImportPath, ld.Message)
			}
			if cd := checkFileCaps(u.File, mod.StrictCaps || modDeclaresStrictCaps(cachedDir)); cd != nil {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q check failed: %s", lp.ImportPath, cd.Message)
			}
			obs, pd := proveFile(u.File)
			if pd != nil {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q prove failed: %s", lp.ImportPath, pd.Message)
			}
			if nd := refuseNopanic(u.File); nd != nil {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q prove failed: %s", lp.ImportPath, nd.Message)
			}
			liveCert := certFor(u, obs)
			if liveCert.Status != "proven" {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q live status is %q (expected proven)", lp.ImportPath, liveCert.Status)
			}
			if liveCert.CertHash != lp.CertHash {
				return fmt.Errorf("E309_LOCK_MISMATCH: live cert hash for %q does not match aion.lock (%s != %s)", lp.ImportPath, liveCert.CertHash, lp.CertHash)
			}
		}
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// upsertAionModRequire adds or updates a `require` line in <modRoot>/aion.mod cleanly.
func upsertAionModRequire(modRoot string, req ModRequire) error {
	if err := validateModPath(req.Module); err != nil {
		return err
	}
	if err := validateGitRef(req.Ref); err != nil {
		return err
	}
	if err := validateGitURL(req.URL); err != nil {
		return err
	}
	modFile := filepath.Join(modRoot, "aion.mod")
	raw, err := os.ReadFile(modFile)
	if err != nil {
		return err
	}
	newLine := fmt.Sprintf("require %s %s", req.Module, req.Ref)
	if req.URL != "" {
		newLine += " " + req.URL
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	replaced := false
	for i, ln := range lines {
		fields := strings.Fields(strings.TrimSpace(ln))
		if len(fields) >= 3 && fields[0] == "require" && fields[1] == req.Module {
			lines[i] = newLine
			replaced = true
			break
		}
	}
	if !replaced {
		lines = append(lines, newLine)
	}
	return writeFileAtomic(modFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func runModLockCmd(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: aionc mod <get <module>@<ref> [--url <git_url>] [--allow-git-protocol <file,ssh,http>] [dir] | tidy [--upgrade] [--allow-git-protocol <file,ssh,http>] [dir]>")
		return 2
	}
	switch args[0] {
	case "get":
		return runModGet(args[1:])
	case "tidy":
		return runModTidy(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown mod subcommand %q\n", args[0])
		return 2
	}
}

func runModGet(args []string) int {
	gitURL := ""
	var allow []string
	var pos []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--url" && i+1 < len(args) {
			i++
			gitURL = args[i]
		} else if args[i] == "--allow-git-protocol" && i+1 < len(args) {
			i++
			var err error
			if allow, err = parseGitProtocols(args[i]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
		} else {
			pos = append(pos, args[i])
		}
	}
	if len(pos) == 0 {
		fmt.Fprintln(os.Stderr, "usage: aionc mod get <module>@<ref> [--url <git_url>] [--allow-git-protocol <file,ssh,http>] [dir]")
		return 2
	}
	var modPath, ref, dir string
	if idx := strings.LastIndex(pos[0], "@"); idx > 0 {
		modPath = pos[0][:idx]
		ref = pos[0][idx+1:]
		if len(pos) >= 2 {
			dir = pos[1]
		}
	} else if len(pos) >= 2 {
		modPath = pos[0]
		ref = pos[1]
		if len(pos) >= 3 {
			dir = pos[2]
		}
	} else {
		fmt.Fprintln(os.Stderr, "usage: aionc mod get <module>@<ref> [--url <git_url>] [--allow-git-protocol <file,ssh,http>] [dir]")
		return 2
	}
	if dir == "" {
		dir = "."
	}
	if err := validateModPath(modPath); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := validateGitRef(ref); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := validateGitURL(gitURL); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	mod, ok := findAionMod(dir)
	if !ok {
		fmt.Fprintf(os.Stderr, "aionc mod get: no aion.mod found in %s (run `aionc mod init <module>` first)\n", dir)
		return 1
	}
	modFilePath := filepath.Join(mod.Root, "aion.mod")
	origModBytes, origReadErr := os.ReadFile(modFilePath)
	if err := upsertAionModRequire(mod.Root, ModRequire{Module: modPath, Ref: ref, URL: gitURL}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	rc := runModTidyScoped(mod.Root, false, modPath, allow)
	if rc != 0 && origReadErr == nil {
		_ = writeFileAtomic(modFilePath, origModBytes, 0o644)
	}
	return rc
}

func runModTidy(args []string) int {
	upgrade := false
	dir := "."
	var allow []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--upgrade" {
			upgrade = true
		} else if a == "--allow-git-protocol" && i+1 < len(args) {
			i++
			var err error
			if allow, err = parseGitProtocols(args[i]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
		} else {
			dir = a
		}
	}
	return runModTidyScoped(dir, upgrade, "", allow)
}

// runModTidyScoped re-locks every require; allow lists the git protocols besides https it may fetch over.
func runModTidyScoped(dir string, upgradeAll bool, upgradeOnlyMod string, allow []string) int {
	mod, ok := findAionMod(dir)
	if !ok {
		fmt.Fprintf(os.Stderr, "aionc mod tidy: no aion.mod found in %s\n", dir)
		return 1
	}
	cacheRoot, err := aionPkgCacheRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	prevLock, hasPrev, _ := loadAionLock(mod.Root)
	prevByMod := map[string]LockedDep{}
	if hasPrev && prevLock != nil {
		for _, d := range prevLock.Dependencies {
			prevByMod[d.Module] = d
		}
	}
	certCacheDir := filepath.Join(mod.Root, ".aion", "certs")
	aionVer := mod.AionVer
	if aionVer == "" {
		aionVer = "0.8"
	}
	newLock := &AionLock{
		LockVersion:  1,
		Module:       mod.Module,
		Aion:         aionVer,
		Dependencies: []LockedDep{},
	}
	for _, req := range mod.Requires {
		if err := validateModPath(req.Module); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := validateGitRef(req.Ref); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		gitURL, err := resolveGitURL(mod.Root, req.Module, req.URL)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		var commit, treeHash, cachedDir string
		reused := false
		if !upgradeAll && req.Module != upgradeOnlyMod {
			if prev, okP := prevByMod[req.Module]; okP && prev.RequestedRef == req.Ref && prev.URL == gitURL {
				if cdir, cerr := modCacheDir(cacheRoot, prev.Module, prev.Commit); cerr == nil {
					if gotTree, herr := hashModuleTree(cdir); herr == nil && gotTree == prev.TreeHash {
						commit, treeHash, cachedDir = prev.Commit, prev.TreeHash, cdir
						reused = true
					}
				}
			}
		}
		if !reused {
			commit, treeHash, cachedDir, err = fetchGitModule(cacheRoot, req.Module, gitURL, req.Ref, allow)
			if err != nil {
				fmt.Fprintf(os.Stderr, "aionc mod tidy: failed to fetch %s@%s: %v\n", req.Module, req.Ref, err)
				return 1
			}
		}
		pkgs, err := certifyModulePackages(cachedDir, req.Module, certCacheDir, mod.StrictCaps)
		if err != nil {
			fmt.Fprintf(os.Stderr, "aionc mod tidy: failed to verify %s@%s: %v\n", req.Module, req.Ref, err)
			return 1
		}
		newLock.Dependencies = append(newLock.Dependencies, LockedDep{
			Module:       req.Module,
			URL:          gitURL,
			RequestedRef: req.Ref,
			Commit:       commit,
			TreeHash:     treeHash,
			Packages:     pkgs,
		})
		fmt.Printf("locked  %s@%s (%s, %d pkg(s) proven)\n", req.Module, req.Ref, commit[:12], len(pkgs))
	}
	if err := writeAionLock(mod.Root, newLock); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fmt.Printf("wrote %s (%d dependencies)\n", filepath.Join(mod.Root, "aion.lock"), len(newLock.Dependencies))
	return 0
}
