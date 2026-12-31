package toolutil

import (
	"os"
	"os/exec"
	"strings"
	"sync"
)

var (
	z3PathOnce sync.Once
	z3PathVal  string
)

// FindZ3Binary locates the z3 solver executable on PATH or standard Homebrew/Unix locations.
func FindZ3Binary() string {
	z3PathOnce.Do(func() {
		for _, cand := range []string{"z3", "/opt/homebrew/bin/z3", "/usr/local/bin/z3"} {
			if p, err := exec.LookPath(cand); err == nil {
				z3PathVal = p
				return
			}
		}
	})
	return z3PathVal
}

// SolverEnv returns the current environment with /usr/local/bin and /opt/homebrew/bin
// prepended to PATH so local solver tools (z3, java, boogie, lean) are discoverable.
func SolverEnv() []string {
	curPath := os.Getenv("PATH")
	extraPath := "/usr/local/bin:/opt/homebrew/bin"
	if curPath != "" {
		extraPath = extraPath + ":" + curPath
	}
	env := os.Environ()
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			env[i] = "PATH=" + extraPath
			return env
		}
	}
	return append(env, "PATH="+extraPath)
}

// ToolchainEnvVars lists every environment variable that can influence C compilation,
// linking, stdlib resolution, or cache behavior.
var ToolchainEnvVars = []string{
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

func WriteToolchainEnvHash(h interface{ Write([]byte) (int, error) }) {
	for _, k := range ToolchainEnvVars {
		v, set := os.LookupEnv(k)
		if set {
			_, _ = h.Write([]byte(k + "=1:" + v + "\x00"))
		} else {
			_, _ = h.Write([]byte(k + "=0\x00"))
		}
	}
}
