package viperrun

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	defaultViperServerDownloadURL = "https://github.com/viperproject/viperserver/releases/download/v.26.08-release/viperserver.jar"
	pinnedDockerViperServerSHA256 = "6d11d2b73efe97b97026050f13d966c5ec599cf70d43022346382e065a49cf7c"
	pinnedDockerGobraJarSHA256    = "2c53fee3e340da961822c2e728044aff447739020aeff06f667d7721c3a20e21"
	defaultBoogieReleaseBaseURL   = "https://github.com/viperproject/boogie-builder/releases/download/7449a7a899c02c95"
	defaultLean4Version           = "4.16.0"
)

type viperSolverManifest struct {
	JarPath      string `json:"jar_path"`
	JarSHA256    string `json:"jar_sha256"`
	JarSource    string `json:"jar_source"`
	JavaPath     string `json:"java_path,omitempty"`
	Z3Path       string `json:"z3_path,omitempty"`
	BoogiePath   string `json:"boogie_path,omitempty"`
	BoogieSHA256 string `json:"boogie_sha256,omitempty"`
	LeanPath     string `json:"lean_path,omitempty"`
	LeanVersion  string `json:"lean_version,omitempty"`
	UpdatedAt    string `json:"updated_at"`
}

func viperSolverDir() string {
	if v := os.Getenv("AION_SOLVER_DIR"); v != "" {
		return v
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".aion", "solver")
	}
	return filepath.Join(os.TempDir(), "aion-solver")
}

// findViperJava locates a real working Java 17+ runtime (NOT macOS's `/usr/bin/java` stub).
func findViperJava(explicit string) (bin string, version string) {
	cands := []string{}
	if explicit != "" {
		cands = append(cands, explicit)
	}
	if v := os.Getenv("AION_JAVA"); v != "" {
		cands = append(cands, v)
	}
	sdir := viperSolverDir()
	cands = append(cands,
		filepath.Join(sdir, "jre", "Contents", "Home", "bin", "java"), // macOS Temurin JRE
		filepath.Join(sdir, "jre", "bin", "java"),                     // Linux Temurin JRE
		"/opt/homebrew/opt/openjdk/bin/java",
		"/opt/homebrew/opt/openjdk@21/bin/java",
		"/opt/homebrew/opt/openjdk@17/bin/java",
		"/usr/local/opt/openjdk/bin/java",
	)
	if p := findExecOnCommonPath("java"); p != "" {
		cands = append(cands, p)
	}

	seen := map[string]bool{}
	for _, c := range cands {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		if st, err := os.Stat(c); err != nil || st.IsDir() {
			continue
		}
		cmd := exec.Command(c, "-version")
		out, err := cmd.CombinedOutput()
		if err != nil {
			continue
		}
		txt := strings.TrimSpace(string(out))
		if txt == "" || strings.Contains(txt, "Unable to locate a Java Runtime") {
			continue
		}
		firstLine := strings.SplitN(txt, "\n", 2)[0]
		return c, strings.TrimSpace(firstLine)
	}
	return "", ""
}

func sha256FileHex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func viperHasNativeSilicon(cfg ViperConfig) (javaBin, jarPath, z3Bin string, ok bool) {
	javaBin, _ = findViperJava("")
	jarPath = findViperLocalJar(cfg.LocalJar)
	z3Bin = findViperZ3(cfg.Z3Path)
	return javaBin, jarPath, z3Bin, javaBin != "" && jarPath != "" && z3Bin != ""
}

// findViperBoogie locates a native self-contained Boogie binary for zero-Docker Carbon.
func findViperBoogie(explicit string) string {
	cands := []string{}
	if explicit != "" {
		cands = append(cands, explicit)
	}
	for _, envName := range []string{"AION_BOOGIE", "BOOGIE_EXE"} {
		if v := os.Getenv(envName); v != "" {
			cands = append(cands, v)
		}
	}
	sdir := viperSolverDir()
	bdir := filepath.Join(sdir, "boogie")
	cands = append(cands,
		filepath.Join(bdir, "Boogie"),
		filepath.Join(bdir, "boogie"),
		filepath.Join(bdir, "Binaries", "Boogie"),
		filepath.Join(bdir, "Binaries", "boogie"),
	)
	// Also scan one level down in ~/.aion/solver/boogie in case upstream zip wraps a directory.
	if ents, err := os.ReadDir(bdir); err == nil {
		for _, ent := range ents {
			if ent.IsDir() {
				cands = append(cands,
					filepath.Join(bdir, ent.Name(), "Boogie"),
					filepath.Join(bdir, ent.Name(), "boogie"),
					filepath.Join(bdir, ent.Name(), "Binaries", "Boogie"),
				)
			}
		}
	}
	if p := findExecOnCommonPath("Boogie"); p != "" {
		cands = append(cands, p)
	}
	if p := findExecOnCommonPath("boogie"); p != "" {
		cands = append(cands, p)
	}
	seen := map[string]bool{}
	for _, c := range cands {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		if st, err := os.Stat(c); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return c
		}
	}
	return ""
}

func viperHasNativeCarbon(cfg ViperConfig) (javaBin, jarPath, z3Bin, boogieBin string, ok bool) {
	javaBin, jarPath, z3Bin, silOK := viperHasNativeSilicon(cfg)
	boogieBin = findViperBoogie(cfg.BoogiePath)
	return javaBin, jarPath, z3Bin, boogieBin, silOK && boogieBin != ""
}

// findLeanBinary locates a working Lean 4 compiler (`lean --version`) across AION_LEAN,
// `~/.aion/solver/lean/bin/lean`, `~/.elan/bin/lean`, and PATH.
func findLeanBinary(explicit string) (bin string, version string) {
	cands := []string{}
	if explicit != "" {
		cands = append(cands, explicit)
	}
	if v := os.Getenv("AION_LEAN"); v != "" {
		cands = append(cands, v)
	}
	sdir := viperSolverDir()
	cands = append(cands, filepath.Join(sdir, "lean", "bin", "lean"))
	if home, err := os.UserHomeDir(); err == nil {
		cands = append(cands, filepath.Join(home, ".elan", "bin", "lean"))
	}
	if p := findExecOnCommonPath("lean"); p != "" {
		cands = append(cands, p)
	}
	seen := map[string]bool{}
	for _, c := range cands {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		if st, err := os.Stat(c); err != nil || st.IsDir() {
			continue
		}
		out, err := exec.Command(c, "--version").CombinedOutput()
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		chosen := ""
		for _, ln := range lines {
			t := strings.TrimSpace(ln)
			if strings.HasPrefix(t, "Lean (") || strings.HasPrefix(t, "Lean version") {
				chosen = t
				break
			}
		}
		if chosen == "" {
			for _, ln := range lines {
				t := strings.TrimSpace(ln)
				if strings.Contains(strings.ToLower(t), "lean") {
					chosen = t
					break
				}
			}
		}
		if chosen != "" {
			return c, chosen
		}
	}
	return "", ""
}

// runViperSetup implements `aionc viper-setup [--from-docker | --download] [--jre] [--carbon] [--lean] [--all] [--force]`
// to install a zero-Docker native host solver stack in `~/.aion/solver/`.
func runViperSetup(args []string) int {
	fromDocker := false
	fromDownload := false
	installJRE := false
	installCarbon := false
	installLean := false
	force := false
	for _, a := range args {
		switch a {
		case "--from-docker":
			fromDocker = true
		case "--download":
			fromDownload = true
		case "--jre":
			installJRE = true
		case "--carbon":
			installCarbon = true
		case "--lean":
			installLean = true
		case "--all":
			installCarbon = true
			installLean = true
		case "--force":
			force = true
		case "-h", "--help":
			fmt.Println("usage: aionc viper-setup [--from-docker | --download] [--jre] [--carbon] [--lean] [--all] [--force]")
			fmt.Println("  Installs native zero-Docker Viper Silicon/Carbon/Lean 4 stack into ~/.aion/solver/")
			fmt.Println("  --from-docker  Extract pinned viperserver.jar/gobra.jar from local Docker image")
			fmt.Println("  --download     Download official viperserver.jar release from viperproject")
			fmt.Println("  --jre          Force install portable Adoptium Temurin 21 JRE into ~/.aion/solver/jre")
			fmt.Println("  --carbon       Install self-contained Boogie into ~/.aion/solver/boogie (zero-Docker Carbon)")
			fmt.Println("  --lean         Install portable Lean 4 into ~/.aion/solver/lean (for --verify-lean)")
			fmt.Println("  --all          Install Silicon + Carbon (Boogie) + Lean 4")
			fmt.Println("  --force        Re-install even if already present")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "unknown viper-setup flag %q\n", a)
			return 2
		}
	}

	sdir := viperSolverDir()
	if err := os.MkdirAll(sdir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "viper-setup: failed to create %s: %v\n", sdir, err)
		return 1
	}

	fmt.Printf("aionc viper-setup -> %s\n\n", sdir)

	// 1. Ensure real native Java 17+ runtime (auto-install portable Temurin 21 JRE if missing)
	javaBin, javaVer := findViperJava("")
	if javaBin == "" || installJRE {
		fmt.Println("  [1/3] Installing portable Adoptium Temurin 21 JRE (isolated under ~/.aion/solver/jre)...")
		jb, jv, err := installPortableTemurinJRE(sdir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  [ERR] JRE install failed: %v\n", err)
			return 1
		}
		javaBin, javaVer = jb, jv
		fmt.Printf("  [OK]  Native JRE installed: %s (%s)\n", javaBin, javaVer)
	} else {
		fmt.Printf("  [OK]  Native JRE found:     %s (%s)\n", javaBin, javaVer)
	}

	// 2. Ensure viperserver.jar (supports BOTH ViperServer persistent daemon AND Silicon/Carbon CLI!)
	jarPath := filepath.Join(sdir, "viperserver.jar")
	jarSource := "existing"
	if _, err := os.Stat(jarPath); err != nil || force {
		extracted := false
		if !fromDownload {
			if _, running := viperDockerAvailable(); running {
				fmt.Println("  [2/3] Extracting pinned viperserver.jar from local Docker image...")
				if err := extractViperJarFromDocker(jarPath); err == nil {
					extracted = true
					jarSource = "docker:" + defaultViperCarbonImage
				} else if fromDocker {
					fmt.Fprintf(os.Stderr, "  [ERR] Docker extraction failed: %v\n", err)
					return 1
				} else {
					fmt.Printf("  [INFO] Local Docker extraction skipped (%v); falling back to official release download...\n", err)
				}
			} else if fromDocker {
				fmt.Fprintln(os.Stderr, "  [ERR] --from-docker requested but Docker daemon is not running")
				return 1
			}
		}
		if !extracted {
			fmt.Printf("  [2/3] Downloading official viperserver.jar from %s...\n", defaultViperServerDownloadURL)
			if err := downloadFileAtomic(defaultViperServerDownloadURL, jarPath); err != nil {
				fmt.Fprintf(os.Stderr, "  [ERR] Download failed: %v\n", err)
				return 1
			}
			jarSource = defaultViperServerDownloadURL
		}
	}
	jarSHA, err := sha256FileHex(jarPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "  [ERR] Failed to hash %s: %v\n", jarPath, err)
		return 1
	}
	fmt.Printf("  [OK]  ViperServer JAR:      %s (sha256:%s...)\n", jarPath, jarSHA[:16])

	// 3. Verify native Z3 SMT solver
	z3 := findViperZ3("")
	if z3 == "" {
		fmt.Println("  [WARN] Z3 not found — install via `brew install z3` or `apt install z3` or set AION_Z3")
	} else {
		fmt.Printf("  [OK]  Z3 SMT solver:        %s\n", z3)
	}

	// 4. Optional zero-Docker native Carbon / Boogie backend
	boogieBin := findViperBoogie("")
	boogieSHA := ""
	if installCarbon && (boogieBin == "" || force) {
		fmt.Println("  [+]   Installing self-contained Boogie for zero-Docker Carbon (~/.aion/solver/boogie)...")
		bb, bsha, berr := installPortableBoogie(sdir)
		if berr != nil {
			fmt.Fprintf(os.Stderr, "  [ERR] Boogie install failed: %v\n", berr)
			return 1
		}
		boogieBin, boogieSHA = bb, bsha
		fmt.Printf("  [OK]  Native Boogie:        %s (sha256:%s...)\n", boogieBin, boogieSHA[:16])
	} else if boogieBin != "" {
		boogieSHA, _ = sha256FileHex(boogieBin)
		fmt.Printf("  [OK]  Native Boogie found:  %s\n", boogieBin)
	}

	// 5. Optional portable Lean 4 kernel (`--verify-lean`)
	leanBin, leanVer := findLeanBinary("")
	if installLean && (leanBin == "" || force) {
		fmt.Printf("  [+]   Installing portable Lean 4 (v%s) into ~/.aion/solver/lean...\n", defaultLean4Version)
		lb, lv, lerr := installPortableLean4(sdir)
		if lerr != nil {
			fmt.Fprintf(os.Stderr, "  [ERR] Lean 4 install failed: %v\n", lerr)
			return 1
		}
		leanBin, leanVer = lb, lv
		fmt.Printf("  [OK]  Native Lean 4:        %s (%s)\n", leanBin, leanVer)
	} else if leanBin != "" {
		fmt.Printf("  [OK]  Native Lean 4 found:  %s (%s)\n", leanBin, leanVer)
	}

	manifest := viperSolverManifest{
		JarPath:      jarPath,
		JarSHA256:    jarSHA,
		JarSource:    jarSource,
		JavaPath:     javaBin,
		Z3Path:       z3,
		BoogiePath:   boogieBin,
		BoogieSHA256: boogieSHA,
		LeanPath:     leanBin,
		LeanVersion:  leanVer,
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if mb, err := json.MarshalIndent(manifest, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(sdir, "manifest.json"), mb, 0o644)
	}

	fmt.Println()
	if javaBin != "" && jarPath != "" && z3 != "" {
		if boogieBin != "" {
			fmt.Println("Summary: ZERO-DOCKER NATIVE VIPER (SILICON + CARBON) READY! Run `aionc viper-doctor` or `aionc check --viper --viper-backend both <file.ao>`.")
		} else {
			fmt.Println("Summary: ZERO-DOCKER NATIVE VIPER READY! Run `aionc viper-doctor` or `aionc check --viper <file.ao>`.")
		}
		return 0
	}
	fmt.Println("Summary: PARTIAL — install Z3 to complete native zero-Docker setup.")
	return 1
}

func extractViperJarFromDocker(destPath string) error {
	dockerBin, running := viperDockerAvailable()
	if !running {
		return fmt.Errorf("docker daemon not running")
	}
	// Prefer viperserver.jar from pinned Carbon image (includes both ViperServerRunner & SiliconRunner!)
	type imgSpec struct {
		image    string
		srcPath  string
		wantHash string
	}
	specs := []imgSpec{
		{defaultViperCarbonImage, "/viper/backends/viperserver.jar", pinnedDockerViperServerSHA256},
		{defaultViperSiliconImage, "/gobra/gobra.jar", pinnedDockerGobraJarSHA256},
	}
	var lastErr error
	for _, sp := range specs {
		// Only inspect locally cached images first so we don't unexpectedly pull 1GB when offline
		chk := exec.Command(dockerBin, "image", "inspect", sp.image)
		chk.Env = gnoproveEnv()
		if err := chk.Run(); err != nil {
			lastErr = fmt.Errorf("image %s not cached locally", sp.image)
			continue
		}
		createCmd := exec.Command(dockerBin, "create", sp.image)
		createCmd.Env = gnoproveEnv()
		cidBytes, err := createCmd.Output()
		if err != nil {
			lastErr = fmt.Errorf("docker create %s: %v", sp.image, err)
			continue
		}
		cid := strings.TrimSpace(string(cidBytes))
		tmpDest := destPath + ".tmp"
		cpCmd := exec.Command(dockerBin, "cp", cid+":"+sp.srcPath, tmpDest)
		cpCmd.Env = gnoproveEnv()
		cpOut, cpErr := cpCmd.CombinedOutput()
		_ = exec.Command(dockerBin, "rm", "-f", cid).Run()
		if cpErr != nil {
			_ = os.Remove(tmpDest)
			lastErr = fmt.Errorf("docker cp %s: %v (%s)", sp.srcPath, cpErr, strings.TrimSpace(string(cpOut)))
			continue
		}
		gotHash, err := sha256FileHex(tmpDest)
		if err != nil {
			_ = os.Remove(tmpDest)
			return err
		}
		if sp.wantHash != "" && gotHash != sp.wantHash {
			_ = os.Remove(tmpDest)
			return fmt.Errorf("extracted JAR SHA-256 mismatch: got %s, want %s", gotHash, sp.wantHash)
		}
		if err := os.Rename(tmpDest, destPath); err != nil {
			_ = os.Remove(tmpDest)
			return err
		}
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("no cached Viper Docker image found")
}

func adoptiumJREURL(goos, goarch string) (string, error) {
	var apiOS, apiArch string
	switch goos {
	case "darwin":
		apiOS = "mac"
	case "linux":
		apiOS = "linux"
	default:
		return "", fmt.Errorf("automatic portable JRE download unsupported on %s/%s; install Java 17+ manually", goos, goarch)
	}
	switch goarch {
	case "arm64":
		apiArch = "aarch64"
	case "amd64":
		apiArch = "x64"
	default:
		return "", fmt.Errorf("automatic portable JRE download unsupported on arch %s", goarch)
	}
	return fmt.Sprintf("https://api.adoptium.net/v3/binary/latest/21/ga/%s/%s/jre/hotspot/normal/eclipse", apiOS, apiArch), nil
}

func installPortableTemurinJRE(solverDir string) (string, string, error) {
	url, err := adoptiumJREURL(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", "", err
	}
	tgzPath := filepath.Join(solverDir, "temurin21-jre.tar.gz")
	defer os.Remove(tgzPath)
	if err := downloadFileAtomic(url, tgzPath); err != nil {
		return "", "", fmt.Errorf("download JRE (%s): %w", url, err)
	}
	stageDir := filepath.Join(solverDir, "jre.staging")
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", "", err
	}
	if err := extractTarGzStrip1(tgzPath, stageDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", "", fmt.Errorf("extract JRE: %w", err)
	}
	finalDir := filepath.Join(solverDir, "jre")
	_ = os.RemoveAll(finalDir)
	if err := os.Rename(stageDir, finalDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", "", err
	}
	jb, jv := findViperJava("")
	if jb == "" {
		return "", "", fmt.Errorf("extracted JRE under %s but failed to locate executable java binary", finalDir)
	}
	return jb, jv, nil
}

func downloadFileAtomic(url, destPath string) error {
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	tmpPath := destPath + ".part"
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, destPath)
}

func extractTarGzStrip1(tgzPath, destDir string) error {
	f, err := os.Open(tgzPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	cleanDest := filepath.Clean(destDir)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		parts := strings.SplitN(name, "/", 2)
		if len(parts) < 2 || parts[1] == "" {
			continue
		}
		rel := filepath.Clean(parts[1])
		if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return fmt.Errorf("unsafe tar entry path %q", hdr.Name)
		}
		target := filepath.Join(cleanDest, rel)
		if !strings.HasPrefix(target, cleanDest+string(os.PathSeparator)) && target != cleanDest {
			return fmt.Errorf("tar path escape %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(hdr.Mode)&0o777|0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			wf, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return err
			}
			if _, err := io.Copy(wf, tr); err != nil {
				_ = wf.Close()
				return err
			}
			_ = wf.Close()
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		}
	}
	return nil
}

func boogieDownloadURL(goos, goarch string) (string, error) {
	switch goos {
	case "darwin":
		if goarch == "arm64" {
			return defaultBoogieReleaseBaseURL + "/boogie-osx-arm.zip", nil
		}
		return defaultBoogieReleaseBaseURL + "/boogie-osx.zip", nil
	case "linux":
		if goarch == "amd64" {
			return defaultBoogieReleaseBaseURL + "/boogie-linux.zip", nil
		}
		return "", fmt.Errorf("automatic portable Boogie download unsupported on linux/%s; install Boogie manually and set AION_BOOGIE", goarch)
	default:
		return "", fmt.Errorf("automatic portable Boogie download unsupported on %s/%s; install Boogie manually and set AION_BOOGIE", goos, goarch)
	}
}

func lean4DownloadURL(goos, goarch, ver string) (string, error) {
	if ver == "" {
		ver = defaultLean4Version
	}
	var suffix string
	switch goos {
	case "darwin":
		switch goarch {
		case "arm64":
			suffix = "darwin_aarch64"
		case "amd64":
			suffix = "darwin"
		default:
			return "", fmt.Errorf("unsupported Lean 4 macOS arch %s", goarch)
		}
	case "linux":
		switch goarch {
		case "arm64":
			suffix = "linux_aarch64"
		case "amd64":
			suffix = "linux"
		default:
			return "", fmt.Errorf("unsupported Lean 4 Linux arch %s", goarch)
		}
	default:
		return "", fmt.Errorf("automatic portable Lean 4 download unsupported on %s/%s; install elan/lean manually", goos, goarch)
	}
	return fmt.Sprintf("https://github.com/leanprover/lean4/releases/download/v%s/lean-%s-%s.zip", ver, ver, suffix), nil
}

// extractZipSafe unpacks a `.zip` archive into `destDir` using pure Go `archive/zip`
// with strict zip-slip path traversal rejection and optional strip-1 top directory removal.
func extractZipSafe(zipPath, destDir string, strip1 bool) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	cleanDest := filepath.Clean(destDir)
	for _, f := range zr.File {
		rawName := strings.TrimPrefix(filepath.ToSlash(f.Name), "./")
		if rawName == "" {
			continue
		}
		if strip1 {
			parts := strings.SplitN(rawName, "/", 2)
			if len(parts) < 2 || parts[1] == "" {
				continue
			}
			rawName = parts[1]
		}
		rel := filepath.Clean(filepath.FromSlash(rawName))
		if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) || rel == "." {
			return fmt.Errorf("unsafe zip entry path %q", f.Name)
		}
		target := filepath.Join(cleanDest, rel)
		if !strings.HasPrefix(target, cleanDest+string(os.PathSeparator)) && target != cleanDest {
			return fmt.Errorf("zip path escape %q", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := f.Mode()
		// Reject symlinks escaping destDir
		if mode&os.ModeSymlink != 0 {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			linkBytes, _ := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			linkTarget := strings.TrimSpace(string(linkBytes))
			if filepath.IsAbs(linkTarget) {
				return fmt.Errorf("unsafe absolute zip symlink %q -> %q", f.Name, linkTarget)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(target), linkTarget))
			if !strings.HasPrefix(resolved, cleanDest+string(os.PathSeparator)) && resolved != cleanDest {
				return fmt.Errorf("unsafe zip symlink escape %q -> %q", f.Name, linkTarget)
			}
			_ = os.Remove(target)
			if err := os.Symlink(linkTarget, target); err != nil {
				return err
			}
			continue
		}
		perm := mode.Perm()
		if perm == 0 {
			perm = 0o644
		}
		base := filepath.Base(target)
		if base == "Boogie" || base == "boogie" || base == "lean" || base == "leanc" || base == "lake" ||
			strings.HasSuffix(base, ".dylib") || strings.HasSuffix(base, ".so") {
			perm |= 0o755
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		wf, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			_ = rc.Close()
			return err
		}
		if _, err := io.Copy(wf, rc); err != nil {
			_ = wf.Close()
			_ = rc.Close()
			return err
		}
		_ = wf.Close()
		_ = rc.Close()
	}
	return nil
}

func installPortableBoogie(solverDir string) (string, string, error) {
	url, err := boogieDownloadURL(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", "", err
	}
	zipPath := filepath.Join(solverDir, "boogie.zip")
	defer os.Remove(zipPath)
	if err := downloadFileAtomic(url, zipPath); err != nil {
		return "", "", fmt.Errorf("download Boogie (%s): %w", url, err)
	}
	stageDir := filepath.Join(solverDir, "boogie.staging")
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", "", err
	}
	if err := extractZipSafe(zipPath, stageDir, false); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", "", fmt.Errorf("extract Boogie: %w", err)
	}
	// Ensure Boogie executable bit is set wherever it unpacked inside stageDir.
	var foundRel string
	_ = filepath.WalkDir(stageDir, func(p string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return nil
		}
		nm := d.Name()
		if nm == "Boogie" || nm == "boogie" {
			_ = os.Chmod(p, 0o755)
			if foundRel == "" {
				if r, err := filepath.Rel(stageDir, p); err == nil {
					foundRel = r
				}
			}
		}
		return nil
	})
	if foundRel == "" {
		_ = os.RemoveAll(stageDir)
		return "", "", fmt.Errorf("extracted Boogie archive under %s but could not locate Boogie binary", stageDir)
	}
	finalDir := filepath.Join(solverDir, "boogie")
	_ = os.RemoveAll(finalDir)
	if err := os.Rename(stageDir, finalDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", "", err
	}
	binPath := filepath.Join(finalDir, foundRel)
	sha, err := sha256FileHex(binPath)
	if err != nil {
		return "", "", err
	}
	return binPath, sha, nil
}

func installPortableLean4(solverDir string) (string, string, error) {
	url, err := lean4DownloadURL(runtime.GOOS, runtime.GOARCH, defaultLean4Version)
	if err != nil {
		return "", "", err
	}
	zipPath := filepath.Join(solverDir, "lean4.zip")
	defer os.Remove(zipPath)
	if err := downloadFileAtomic(url, zipPath); err != nil {
		return "", "", fmt.Errorf("download Lean 4 (%s): %w", url, err)
	}
	stageDir := filepath.Join(solverDir, "lean.staging")
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", "", err
	}
	if err := extractZipSafe(zipPath, stageDir, true); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", "", fmt.Errorf("extract Lean 4: %w", err)
	}
	leanBin := filepath.Join(stageDir, "bin", "lean")
	if _, err := os.Stat(leanBin); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", "", fmt.Errorf("extracted Lean 4 archive under %s but bin/lean missing", stageDir)
	}
	_ = os.Chmod(leanBin, 0o755)
	finalDir := filepath.Join(solverDir, "lean")
	_ = os.RemoveAll(finalDir)
	if err := os.Rename(stageDir, finalDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", "", err
	}
	lb, lv := findLeanBinary(filepath.Join(finalDir, "bin", "lean"))
	if lb == "" {
		return "", "", fmt.Errorf("installed Lean 4 at %s but `lean --version` failed", finalDir)
	}
	return lb, lv, nil
}
