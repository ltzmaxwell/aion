package main

import (
	"archive/tar"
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
)

type viperSolverManifest struct {
	JarPath   string `json:"jar_path"`
	JarSHA256 string `json:"jar_sha256"`
	JarSource string `json:"jar_source"`
	JavaPath  string `json:"java_path,omitempty"`
	Z3Path    string `json:"z3_path,omitempty"`
	UpdatedAt string `json:"updated_at"`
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

// runViperSetup implements `aionc viper-setup [--from-docker | --download] [--jre] [--force]`
// to install a zero-Docker native host solver stack in `~/.aion/solver/`.
func runViperSetup(args []string) int {
	fromDocker := false
	fromDownload := false
	installJRE := false
	force := false
	for _, a := range args {
		switch a {
		case "--from-docker":
			fromDocker = true
		case "--download":
			fromDownload = true
		case "--jre":
			installJRE = true
		case "--force":
			force = true
		case "-h", "--help":
			fmt.Println("usage: aionc viper-setup [--from-docker | --download] [--jre] [--force]")
			fmt.Println("  Installs native zero-Docker Viper Silicon/ViperServer stack into ~/.aion/solver/")
			fmt.Println("  --from-docker  Extract pinned viperserver.jar/gobra.jar from local Docker image")
			fmt.Println("  --download     Download official viperserver.jar release from viperproject")
			fmt.Println("  --jre          Force install portable Adoptium Temurin 21 JRE into ~/.aion/solver/jre")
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

	// 2. Ensure viperserver.jar (supports BOTH ViperServer persistent daemon AND SiliconRunner CLI!)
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

	manifest := viperSolverManifest{
		JarPath:   jarPath,
		JarSHA256: jarSHA,
		JarSource: jarSource,
		JavaPath:  javaBin,
		Z3Path:    z3,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if mb, err := json.MarshalIndent(manifest, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(sdir, "manifest.json"), mb, 0o644)
	}

	fmt.Println()
	if javaBin != "" && jarPath != "" && z3 != "" {
		fmt.Println("Summary: ZERO-DOCKER NATIVE VIPER READY! Run `aionc viper-doctor` or `aionc check --viper <file.ao>`.")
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
