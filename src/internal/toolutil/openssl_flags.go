package toolutil

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// OpenSSLConfig describes discovered OpenSSL 3 compiler/linker flags and CA paths.
type OpenSSLConfig struct {
	CFlags  []string
	LDFlags []string
	LibDirs []string
	CAPaths []string
}

func appendUniquePath(dst []string, p string) []string {
	if p == "" {
		return dst
	}
	for _, existing := range dst {
		if existing == p {
			return dst
		}
	}
	return append(dst, p)
}

// ResolveOpenSSLConfig locates OpenSSL 3 headers, libraries, and CA bundle paths.
func ResolveOpenSSLConfig() (OpenSSLConfig, error) {
	var cfg OpenSSLConfig

	tryPrefix := func(prefix string) (OpenSSLConfig, bool) {
		incDir := filepath.Join(prefix, "include")
		libDir := filepath.Join(prefix, "lib")
		if _, err := os.Stat(filepath.Join(incDir, "openssl", "ssl.h")); err != nil {
			return OpenSSLConfig{}, false
		}
		realLibDir := libDir
		if r, err := filepath.EvalSymlinks(libDir); err == nil {
			realLibDir = r
		}
		out := OpenSSLConfig{
			CFlags:  []string{"-I" + incDir},
			LDFlags: []string{"-L" + libDir, "-lssl", "-lcrypto"},
		}
		out.LibDirs = appendUniquePath(out.LibDirs, libDir)
		out.LibDirs = appendUniquePath(out.LibDirs, realLibDir)
		if runtime.GOOS == "darwin" {
			out.LDFlags = append(out.LDFlags, "-Wl,-rpath,"+realLibDir)
		}
		for _, ca := range []string{
			filepath.Join(prefix, "cert.pem"),
			"/opt/homebrew/etc/openssl@3/cert.pem",
			"/usr/local/etc/openssl@3/cert.pem",
			"/etc/ssl/cert.pem",
		} {
			if _, err := os.Stat(ca); err == nil {
				out.CAPaths = appendUniquePath(out.CAPaths, ca)
				if rca, err := filepath.EvalSymlinks(ca); err == nil {
					out.CAPaths = appendUniquePath(out.CAPaths, rca)
				}
				break
			}
		}
		return out, true
	}

	if envPrefix := strings.TrimSpace(os.Getenv("AION_OPENSSL_PREFIX")); envPrefix != "" {
		if c, ok := tryPrefix(envPrefix); ok {
			return c, nil
		}
		return OpenSSLConfig{}, fmt.Errorf("AION_OPENSSL_PREFIX=%q does not contain include/openssl/ssl.h", envPrefix)
	}

	if runtime.GOOS == "darwin" {
		for _, p := range []string{
			"/opt/homebrew/opt/openssl@3",
			"/usr/local/opt/openssl@3",
		} {
			if c, ok := tryPrefix(p); ok {
				return c, nil
			}
		}
	}

	if pkgCfg, err := exec.LookPath("pkg-config"); err == nil {
		if outC, errC := exec.Command(pkgCfg, "--cflags", "openssl").Output(); errC == nil {
			if outL, errL := exec.Command(pkgCfg, "--libs", "openssl").Output(); errL == nil {
				cfg.CFlags = strings.Fields(string(outC))
				cfg.LDFlags = strings.Fields(string(outL))
				for _, f := range cfg.LDFlags {
					if strings.HasPrefix(f, "-L") {
						d := strings.TrimPrefix(f, "-L")
						cfg.LibDirs = appendUniquePath(cfg.LibDirs, d)
						realD := d
						if r, rerr := filepath.EvalSymlinks(d); rerr == nil {
							realD = r
							cfg.LibDirs = appendUniquePath(cfg.LibDirs, r)
						}
						if runtime.GOOS == "darwin" {
							cfg.LDFlags = append(cfg.LDFlags, "-Wl,-rpath,"+realD)
						}
						break
					}
				}
				return cfg, nil
			}
		}
	}

	for _, hdr := range []string{"/usr/include/openssl/ssl.h", "/usr/local/include/openssl/ssl.h"} {
		if _, err := os.Stat(hdr); err == nil {
			cfg.LDFlags = []string{"-lssl", "-lcrypto"}
			if strings.HasPrefix(hdr, "/usr/local/") {
				cfg.CFlags = []string{"-I/usr/local/include"}
				cfg.LDFlags = []string{"-L/usr/local/lib", "-lssl", "-lcrypto"}
				cfg.LibDirs = appendUniquePath(cfg.LibDirs, "/usr/local/lib")
			}
			return cfg, nil
		}
	}

	return OpenSSLConfig{}, fmt.Errorf("OpenSSL 3 development headers/libraries not found (install openssl@3 on macOS or libssl-dev on Linux, or set AION_OPENSSL_PREFIX)")
}
