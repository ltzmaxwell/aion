package main

import (
	"bytes"
	"context"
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
	"sync"
	"syscall"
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
	// Indirect: required by a locked module's own aion.mod, not by the root aion.mod.
	Indirect bool `json:"indirect,omitempty"`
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
	lk, _, exists, err := loadAionLockRaw(modRoot)
	return lk, exists, err
}

// loadAionLockRaw is loadAionLock that also returns the bytes it decoded.
func loadAionLockRaw(modRoot string) (*AionLock, []byte, bool, error) {
	lockPath := filepath.Join(modRoot, "aion.lock")
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, false, nil
		}
		return nil, nil, false, err
	}
	var lk AionLock
	if err := decodeStrictJSON(raw, &lk); err != nil {
		return nil, raw, true, fmt.Errorf("E309_LOCK_MISMATCH: invalid aion.lock JSON: %v", err)
	}
	if lk.LockVersion != 1 {
		return nil, raw, true, fmt.Errorf("E309_LOCK_MISMATCH: unsupported aion.lock version %d", lk.LockVersion)
	}
	return &lk, raw, true, nil
}

// lockOwner returns the index of the lock entry an import path resolves to: the longest
// module prefix, or -1 when none or two entries match. Resolution and verification both use it.
func lockOwner(lk *AionLock, impPath string) int {
	best, bestLen, tie := -1, 0, false
	for i, dep := range lk.Dependencies {
		if impPath != dep.Module && !strings.HasPrefix(impPath, dep.Module+"/") {
			continue
		}
		if len(dep.Module) > bestLen {
			best, bestLen, tie = i, len(dep.Module), false
		} else if len(dep.Module) == bestLen {
			tie = true
		}
	}
	if tie {
		return -1
	}
	return best
}

// checkModRequires rejects malformed, invalid or repeated `require` lines of an aion.mod.
func checkModRequires(mod *AionMod) error {
	if mod.BadRequire != "" {
		return fmt.Errorf("E309_LOCK_MISMATCH: malformed line %q in %s (want `require <module> <ref> [url]`)", mod.BadRequire, filepath.Join(mod.Root, "aion.mod"))
	}
	seen := map[string]bool{}
	for _, r := range mod.Requires {
		if err := validateModPath(r.Module); err != nil {
			return err
		}
		if err := validateGitRef(r.Ref); err != nil {
			return err
		}
		if err := validateGitURL(r.URL); err != nil {
			return err
		}
		if seen[r.Module] {
			return fmt.Errorf("E309_LOCK_MISMATCH: module %q is required twice in %s", r.Module, filepath.Join(mod.Root, "aion.mod"))
		}
		seen[r.Module] = true
	}
	return nil
}

// checkLockShape checks what needs no module cache: one entry per module, full commit ids,
// and every listed package owned by its own entry under lockOwner.
func checkLockShape(lk *AionLock) error {
	seenMod := map[string]bool{}
	for _, dep := range lk.Dependencies {
		if err := validateModPath(dep.Module); err != nil {
			return err
		}
		if seenMod[dep.Module] {
			return fmt.Errorf("E309_LOCK_MISMATCH: aion.lock pins module %q twice", dep.Module)
		}
		seenMod[dep.Module] = true
		if !isFullCommitSHA(dep.Commit) {
			return fmt.Errorf("E309_LOCK_MISMATCH: module %q: commit %q is not a full 40-character lowercase hex SHA", dep.Module, dep.Commit)
		}
	}
	seenImp := map[string]bool{}
	for i, dep := range lk.Dependencies {
		for _, lp := range dep.Packages {
			if lp.ImportPath != dep.Module && !strings.HasPrefix(lp.ImportPath, dep.Module+"/") {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked import path %q is outside module %q", lp.ImportPath, dep.Module)
			}
			if seenImp[lp.ImportPath] {
				return fmt.Errorf("E309_LOCK_MISMATCH: aion.lock lists package %q twice", lp.ImportPath)
			}
			seenImp[lp.ImportPath] = true
			if j := lockOwner(lk, lp.ImportPath); j != i {
				return fmt.Errorf("E309_LOCK_MISMATCH: package %q of module %q would load from another aion.lock entry", lp.ImportPath, dep.Module)
			}
		}
	}
	return nil
}

// resolveTransitiveGitURL resolves the URL of a require found in a fetched module's aion.mod;
// a local path there would name a place on this machine, so only URLs are taken.
func resolveTransitiveGitURL(modPath, rawURL string) (string, error) {
	u := strings.TrimSpace(rawURL)
	if u != "" {
		isURL := false
		for _, p := range []string{"https://", "http://", "ssh://", "git@", "file://"} {
			isURL = isURL || strings.HasPrefix(u, p)
		}
		if !isURL {
			return "", fmt.Errorf("E309_LOCK_MISMATCH: module %q is required by local path %q in a fetched module's aion.mod", modPath, u)
		}
	}
	return resolveGitURL("", modPath, u)
}

// cachedModRequires returns the aion.mod at the root of a fetched module, or nil if it has none.
func cachedModRequires(dir string) (*AionMod, error) {
	if _, err := os.Lstat(filepath.Join(dir, "aion.mod")); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	m, ok := findAionMod(dir)
	if !ok || !samePath(m.Root, dir) {
		return nil, fmt.Errorf("E309_LOCK_MISMATCH: cannot read aion.mod of cached module %s", dir)
	}
	if err := checkModRequires(m); err != nil {
		return nil, err
	}
	return m, nil
}

// samePath reports whether a and b name the same directory.
func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

// lockWant is one require the lock must pin, and who asked for it.
type lockWant struct {
	ref, url, by string
	direct       bool
}

// lockWants collects requires breadth-first, the root's first, and rejects two different
// refs or URLs for one module.
type lockWants struct {
	m     map[string]lockWant
	order []string
}

func (w *lockWants) add(r ModRequire, url, by string, direct bool) error {
	if w.m == nil {
		w.m = map[string]lockWant{}
	}
	if prev, ok := w.m[r.Module]; ok {
		if prev.ref != r.Ref || prev.url != url {
			return fmt.Errorf("E309_LOCK_MISMATCH: module %q is required as %s (%s) by %s and as %s (%s) by %s", r.Module, prev.ref, prev.url, prev.by, r.Ref, url, by)
		}
		return nil
	}
	w.m[r.Module] = lockWant{ref: r.Ref, url: url, by: by, direct: direct}
	w.order = append(w.order, r.Module)
	return nil
}

// addModuleRequires queues the requires of the fetched module at cachedDir.
func (w *lockWants) addModuleRequires(cachedDir, module string) error {
	sub, err := cachedModRequires(cachedDir)
	if err != nil || sub == nil {
		return err
	}
	for _, r := range sub.Requires {
		url, uerr := resolveTransitiveGitURL(r.Module, r.URL)
		if uerr != nil {
			return uerr
		}
		if err := w.add(r, url, module, false); err != nil {
			return err
		}
	}
	return nil
}

// checkLockClosure checks that lk pins exactly the requires of mod and, transitively, of every
// locked module's own aion.mod, each at its requested ref and URL, with an intact cached tree.
func checkLockClosure(mod *AionMod, lk *AionLock, cacheRoot string) error {
	byMod := map[string]LockedDep{}
	for _, dep := range lk.Dependencies {
		byMod[dep.Module] = dep
	}
	var w lockWants
	for _, req := range mod.Requires {
		url, err := resolveGitURL(mod.Root, req.Module, req.URL)
		if err != nil {
			return err
		}
		if err := w.add(req, url, "aion.mod", true); err != nil {
			return err
		}
	}
	for i := 0; i < len(w.order); i++ {
		name := w.order[i]
		want := w.m[name]
		dep, ok := byMod[name]
		if !ok {
			return fmt.Errorf("E309_LOCK_MISMATCH: required module %q (required by %s) missing from aion.lock (run `aionc mod tidy`)", name, want.by)
		}
		if dep.RequestedRef != want.ref {
			return fmt.Errorf("E309_LOCK_MISMATCH: module %q ref mismatch (aion.mod=%q, aion.lock=%q; run `aionc mod tidy`)", name, want.ref, dep.RequestedRef)
		}
		if dep.URL != want.url {
			return fmt.Errorf("E309_LOCK_MISMATCH: module %q URL mismatch (aion.mod=%q, aion.lock=%q)", name, want.url, dep.URL)
		}
		if dep.Indirect == want.direct {
			return fmt.Errorf("E309_LOCK_MISMATCH: module %q has indirect=%v in aion.lock, but it is required by %s (run `aionc mod tidy`)", name, dep.Indirect, want.by)
		}
		cachedDir, err := modCacheDir(cacheRoot, dep.Module, dep.Commit)
		if err != nil {
			return err
		}
		if st, serr := os.Stat(cachedDir); serr != nil || !st.IsDir() {
			return fmt.Errorf("E309_LOCK_MISMATCH: cached module %s@%s missing at %s (run `aionc mod tidy`)", dep.Module, dep.Commit[:minInt(12, len(dep.Commit))], cachedDir)
		}
		gotTree, err := hashModuleTree(cachedDir)
		if err != nil {
			return err
		}
		if gotTree != dep.TreeHash {
			return fmt.Errorf("E309_LOCK_MISMATCH: cached module %q tree_hash mismatch (expected %s, got %s)", dep.Module, dep.TreeHash, gotTree)
		}
		if err := w.addModuleRequires(cachedDir, name); err != nil {
			return err
		}
	}
	for _, dep := range lk.Dependencies {
		if _, ok := w.m[dep.Module]; !ok {
			return fmt.Errorf("E309_LOCK_MISMATCH: aion.lock pins module %q, which no require asks for (run `aionc mod tidy`)", dep.Module)
		}
	}
	return nil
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
	if perm&0o111 != 0 {
		// A program started meanwhile would hold the file open for a moment, and Linux
		// then refuses to run it ("text file busy").
		syscall.ForkLock.RLock()
		defer syscall.ForkLock.RUnlock()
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

// resolveLockedImportDir maps an import path made from the module rooted at mod.Root through a
// verified aion.lock: the root's own, or that of every root whose lock pins mod.Root as a
// fetched module (they must agree). Only modules mod itself requires resolve.
// Never used in sandbox mode (which resolves only fixed-root std/*).
func resolveLockedImportDir(mod *AionMod, impPath string) (string, bool) {
	if mod == nil {
		return "", false
	}
	allowed := map[string]bool{}
	required := false
	for _, r := range mod.Requires {
		allowed[r.Module] = true
		required = required || impPath == r.Module || strings.HasPrefix(impPath, r.Module+"/")
	}
	if !required {
		return "", false
	}
	locks := activeLocksFor(mod.Root)
	if len(locks) == 0 {
		if _, err := ensureAionLock(mod); err != nil {
			return "", false
		}
		locks = activeLocksFor(mod.Root)
	}
	got, found := "", false
	for _, al := range locks {
		dir, ok := al.pkgDir(impPath, allowed)
		if !ok || found && dir != got {
			return "", false
		}
		got, found = dir, true
	}
	return got, found
}

// activeLock is an aion.lock that passed verification (or is being written by mod tidy).
type activeLock struct {
	lk        *AionLock
	cacheRoot string
}

// pkgDir resolves impPath through lockOwner to a package listed in the lock, if its module is allowed.
func (al activeLock) pkgDir(impPath string, allowed map[string]bool) (string, bool) {
	i := lockOwner(al.lk, impPath)
	if i < 0 || !allowed[al.lk.Dependencies[i].Module] {
		return "", false
	}
	dep := al.lk.Dependencies[i]
	if !slicesContainsPkg(dep.Packages, impPath) {
		return "", false
	}
	cachedDir, err := modCacheDir(al.cacheRoot, dep.Module, dep.Commit)
	if err != nil {
		return "", false
	}
	dir, err := resolveLockedPkgDir(cachedDir, dep.Module, impPath)
	return dir, err == nil
}

func slicesContainsPkg(pkgs []LockedPackage, impPath string) bool {
	for _, lp := range pkgs {
		if lp.ImportPath == impPath {
			return true
		}
	}
	return false
}

// lockState holds the aion.lock files verified in this process: one run per root and content,
// and the active lock of each root, through which it and its fetched modules resolve imports.
var lockState = struct {
	sync.Mutex
	runs   map[string]*lockRun
	active map[string]activeLock
}{runs: map[string]*lockRun{}, active: map[string]activeLock{}}

type lockRun struct {
	done chan struct{}
	lk   *AionLock
	err  error
}

func setActiveLock(root string, al activeLock) {
	lockState.Lock()
	lockState.active[filepath.Clean(root)] = al
	lockState.Unlock()
}

func clearActiveLock(root string, lk *AionLock) {
	lockState.Lock()
	if cur, ok := lockState.active[filepath.Clean(root)]; ok && cur.lk == lk {
		delete(lockState.active, filepath.Clean(root))
	}
	lockState.Unlock()
}

// activeLocksFor returns the active lock of root dir, plus every active lock pinning dir as a module.
func activeLocksFor(dir string) []activeLock {
	lockState.Lock()
	defer lockState.Unlock()
	var out []activeLock
	for root, al := range lockState.active {
		if samePath(root, dir) {
			out = append(out, al)
			continue
		}
		if al.pins(dir) {
			out = append(out, al)
		}
	}
	return out
}

// pinnedModuleDir reports whether some active lock pins dir as a fetched module.
func pinnedModuleDir(dir string) bool {
	lockState.Lock()
	defer lockState.Unlock()
	for _, al := range lockState.active {
		if al.pins(dir) {
			return true
		}
	}
	return false
}

func resolveCanonicalPath(p string) string {
	clean := filepath.Clean(p)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return real
	}
	// Resolve the deepest existing ancestor so missing tails still match canonical symlinks (e.g. /var -> /private/var on macOS).
	cur := clean
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, real)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Join(parts...)
		}
	}
}

func pathWithinDir(dir, root string) bool {
	if samePath(dir, root) {
		return true
	}
	rd := resolveCanonicalPath(dir)
	rr := resolveCanonicalPath(root)
	rel, err := filepath.Rel(rr, rd)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (al activeLock) pins(dir string) bool {
	for _, dep := range al.lk.Dependencies {
		if cd, err := modCacheDir(al.cacheRoot, dep.Module, dep.Commit); err == nil && pathWithinDir(dir, cd) {
			return true
		}
	}
	return false
}

// lockCheckKey marks a context that proves packages of locked modules for verifyAionLock or
// mod tidy; their loads skip the lock gate, whose root may be the one being checked.
type lockCheckKey struct{}

func lockCheckCtx() context.Context {
	return context.WithValue(context.Background(), lockCheckKey{}, true)
}

// lockGate verifies, once per process and lock content, the aion.lock of the module that
// holds path. Modules fetched under an active lock are covered by that lock.
func lockGate(path string) *Diagnostic {
	mod, ok := findAionMod(path)
	if !ok || pinnedModuleDir(mod.Root) {
		return nil
	}
	if _, err := ensureAionLock(mod); err != nil {
		return diagAt(path, Span{}, "E309_LOCK_MISMATCH", err.Error())
	}
	return nil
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
		depCerts, clean, d, aerr := autoProveDepsKeyed(lockCheckCtx(), dir, nil, certCacheDir, nil, nil, nil)
		if aerr != nil {
			return nil, fmt.Errorf("%s: %v", impPath, aerr)
		}
		if d != nil {
			clean()
			return nil, fmt.Errorf("%s: [%s] %s", impPath, d.ErrorCode, d.Message)
		}
		u, ld, lerr := loadUnitTrusted(dir, depCerts, nil, DepTrust{inLockCheck: true})
		clean()
		if lerr != nil {
			return nil, fmt.Errorf("%s: %v", impPath, lerr)
		}
		if ld != nil {
			return nil, fmt.Errorf("%s: [%s] %s", impPath, ld.ErrorCode, ld.Message)
		}
		if cd := checkAndLowerCaps(u.File, strict); cd != nil {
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

// verifyAionLock checks that `aion.lock` pins exactly the requires of `aion.mod` and of every
// locked module, every cached module matches its `tree_hash`, and every locked package proves
// live to its pinned source/cert hash. It always checks again; loads use ensureAionLock.
func verifyAionLock(mod *AionMod) error {
	_, err := lockVerify(mod, true)
	return err
}

// ensureAionLock is verifyAionLock done once per root, requires and lock content in this
// process, failures included; concurrent callers wait for the one run.
func ensureAionLock(mod *AionMod) (*AionLock, error) {
	return lockVerify(mod, false)
}

func lockVerify(mod *AionMod, fresh bool) (*AionLock, error) {
	if mod == nil {
		return nil, nil
	}
	lk, raw, exists, err := loadAionLockRaw(mod.Root)
	if err != nil {
		return nil, err
	}
	cacheRoot, cerr := aionPkgCacheRoot()
	reqs, _ := json.Marshal(mod.Requires)
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%d\x00", filepath.Clean(mod.Root), cacheRoot, reqs, mod.BadRequire, len(raw))
	h.Write(raw)
	key := hex.EncodeToString(h.Sum(nil))

	lockState.Lock()
	run, ok := lockState.runs[key]
	if ok && fresh {
		select {
		case <-run.done:
			ok = false
		default:
		}
	}
	if ok {
		lockState.Unlock()
		<-run.done
		if run.err == nil && run.lk != nil {
			setActiveLock(mod.Root, activeLock{run.lk, cacheRoot})
		}
		return run.lk, run.err
	}
	run = &lockRun{done: make(chan struct{})}
	lockState.runs[key] = run
	lockState.Unlock()
	defer close(run.done)
	if cerr != nil && exists {
		run.err = cerr
	} else {
		run.lk, run.err = verifyLockNow(mod, lk, exists, cacheRoot)
	}
	return run.lk, run.err
}

func verifyLockNow(mod *AionMod, lk *AionLock, exists bool, cacheRoot string) (*AionLock, error) {
	if err := checkModRequires(mod); err != nil {
		return nil, err
	}
	if !exists {
		if len(mod.Requires) > 0 {
			return nil, fmt.Errorf("E309_LOCK_MISMATCH: aion.mod declares %d require(s) but aion.lock is missing (run `aionc mod tidy`)", len(mod.Requires))
		}
		return nil, nil
	}
	if err := checkLockShape(lk); err != nil {
		return nil, err
	}
	if err := checkLockClosure(mod, lk, cacheRoot); err != nil {
		return nil, err
	}
	// Fetched modules import their own requires through this lock while being proved.
	al := activeLock{lk, cacheRoot}
	setActiveLock(mod.Root, al)
	if err := proveLockedPackages(mod, lk, cacheRoot); err != nil {
		clearActiveLock(mod.Root, lk)
		return nil, err
	}
	return lk, nil
}

// modulePkgPaths lists the import paths of the library packages in the module at cachedDir.
func modulePkgPaths(cachedDir, module string) ([]string, error) {
	dirs, err := discoverModulePackages(cachedDir, module)
	if err != nil {
		return nil, fmt.Errorf("E309_LOCK_MISMATCH: failed to enumerate packages in %q: %v", module, err)
	}
	var out []string
	for _, d := range dirs {
		rel, rerr := filepath.Rel(cachedDir, d)
		if rerr != nil {
			return nil, rerr
		}
		imp := module
		if rel != "." {
			imp = module + "/" + filepath.ToSlash(rel)
		}
		out = append(out, imp)
	}
	return out, nil
}

// proveLockedPackages checks that every locked package is listed, loads to its source_hash and
// proves live to its cert_hash.
func proveLockedPackages(mod *AionMod, lk *AionLock, cacheRoot string) error {
	certCacheDir := filepath.Join(mod.Root, ".aion", "certs")
	for _, dep := range lk.Dependencies {
		cachedDir, merr := modCacheDir(cacheRoot, dep.Module, dep.Commit)
		if merr != nil {
			return merr
		}
		// Reject lockfiles that strip or omit library packages present in the cached module tree.
		imps, derr := modulePkgPaths(cachedDir, dep.Module)
		if derr != nil {
			return derr
		}
		for _, wantImp := range imps {
			if !slicesContainsPkg(dep.Packages, wantImp) {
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
			depCerts, clean, d, aerr := autoProveDepsKeyed(lockCheckCtx(), pkgDir, nil, "", nil, nil, nil)
			if aerr != nil {
				return fmt.Errorf("E309_LOCK_MISMATCH: failed to verify locked package %q: %v", lp.ImportPath, aerr)
			}
			if d != nil {
				clean()
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q deps failed: %s", lp.ImportPath, d.Message)
			}
			u, ld, lerr := loadUnitTrusted(pkgDir, depCerts, nil, DepTrust{inLockCheck: true})
			clean()
			if lerr != nil {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q load failed: %v", lp.ImportPath, lerr)
			}
			if ld != nil {
				return fmt.Errorf("E309_LOCK_MISMATCH: locked package %q load failed: %s", lp.ImportPath, ld.Message)
			}
			if cd := checkAndLowerCaps(u.File, mod.StrictCaps || modDeclaresStrictCaps(cachedDir)); cd != nil {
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
	if err := checkModRequires(mod); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	prevLock, hasPrev, _ := loadAionLock(mod.Root)
	prevByMod := map[string]LockedDep{}
	if hasPrev && prevLock != nil {
		for _, d := range prevLock.Dependencies {
			if _, dup := prevByMod[d.Module]; !dup {
				prevByMod[d.Module] = d
			}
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
	// Lock the requires of aion.mod, then those of every fetched module's own aion.mod.
	var w lockWants
	for _, req := range mod.Requires {
		gitURL, err := resolveGitURL(mod.Root, req.Module, req.URL)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := w.add(req, gitURL, "aion.mod", true); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	var cachedDirs []string
	for i := 0; i < len(w.order); i++ {
		name := w.order[i]
		want := w.m[name]
		var commit, treeHash, cachedDir string
		var err error
		reused := false
		var pinnedPrev *LockedDep
		if !upgradeAll && name != upgradeOnlyMod {
			if prev, okP := prevByMod[name]; okP && prev.RequestedRef == want.ref && prev.URL == want.url {
				pinnedPrev = &prev
				if cdir, cerr := modCacheDir(cacheRoot, prev.Module, prev.Commit); cerr == nil {
					if gotTree, herr := hashModuleTree(cdir); herr == nil && gotTree == prev.TreeHash {
						commit, treeHash, cachedDir = prev.Commit, prev.TreeHash, cdir
						reused = true
					}
				}
			}
		}
		if !reused {
			fetchRef := want.ref
			if pinnedPrev != nil && pinnedPrev.Commit != "" {
				// Cold cache without --upgrade: re-fetch the exact locked commit, never silently move a floating tag.
				fetchRef = pinnedPrev.Commit
			}
			commit, treeHash, cachedDir, err = fetchGitModule(cacheRoot, name, want.url, fetchRef, allow)
			if err != nil {
				fmt.Fprintf(os.Stderr, "aionc mod tidy: failed to fetch %s@%s: %v\n", name, fetchRef, err)
				return 1
			}
			if pinnedPrev != nil && (commit != pinnedPrev.Commit || treeHash != pinnedPrev.TreeHash) {
				fmt.Fprintf(os.Stderr, "aionc mod tidy: E309_LOCK_MISMATCH: %s@%s fetched commit/tree (%s/%s) does not match existing aion.lock (%s/%s); pass --upgrade to change pins\n",
					name, want.ref, commit, treeHash, pinnedPrev.Commit, pinnedPrev.TreeHash)
				return 1
			}
		}
		if err := w.addModuleRequires(cachedDir, name); err != nil {
			fmt.Fprintf(os.Stderr, "aionc mod tidy: %s@%s: %v\n", name, want.ref, err)
			return 1
		}
		imps, err := modulePkgPaths(cachedDir, name)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		var pkgs []LockedPackage
		for _, imp := range imps {
			pkgs = append(pkgs, LockedPackage{ImportPath: imp})
		}
		newLock.Dependencies = append(newLock.Dependencies, LockedDep{
			Module:       name,
			URL:          want.url,
			RequestedRef: want.ref,
			Commit:       commit,
			TreeHash:     treeHash,
			Packages:     pkgs,
			Indirect:     !want.direct,
		})
		cachedDirs = append(cachedDirs, cachedDir)
	}
	if err := checkLockShape(newLock); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// Proving a module resolves its own requires through the lock being written.
	provisional := &AionLock{Dependencies: append([]LockedDep(nil), newLock.Dependencies...)}
	setActiveLock(mod.Root, activeLock{provisional, cacheRoot})
	defer clearActiveLock(mod.Root, provisional)
	for i := range newLock.Dependencies {
		dep := &newLock.Dependencies[i]
		pkgs, err := certifyModulePackages(cachedDirs[i], dep.Module, certCacheDir, mod.StrictCaps)
		if err != nil {
			fmt.Fprintf(os.Stderr, "aionc mod tidy: failed to verify %s@%s: %v\n", dep.Module, dep.RequestedRef, err)
			return 1
		}
		dep.Packages = pkgs
		note := ""
		if dep.Indirect {
			note = ", indirect"
		}
		fmt.Printf("locked  %s@%s (%s, %d pkg(s) proven%s)\n", dep.Module, dep.RequestedRef, dep.Commit[:12], len(pkgs), note)
	}
	if err := writeAionLock(mod.Root, newLock); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fmt.Printf("wrote %s (%d dependencies)\n", filepath.Join(mod.Root, "aion.lock"), len(newLock.Dependencies))
	return 0
}
