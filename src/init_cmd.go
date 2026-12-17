package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// runInitCLI scaffolds a ready-to-verify Aion project with:
//   - aion.mod (caps strict, certs auto)
//   - core/vault.ao (capability-free verified accounting module)
//   - core/vault_test.ao (0-leak Perceus unit tests)
//   - main.ao (explicit OS capability entrypoint)
//   - .github/workflows/aion-ci.yml (CI gate)
//   - README.md (quickstart + MCP sandbox config hint)
func runInitCLI(args []string) int {
	targetDir := "."
	modName := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-m", "--module":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing value for --module")
				return 2
			}
			i++
			modName = strings.TrimSpace(args[i])
		case "-h", "--help":
			fmt.Println("usage: aionc init [dir] [--module <module-path>]")
			return 0
		default:
			if strings.HasPrefix(args[i], "-") {
				fmt.Fprintf(os.Stderr, "unknown init flag %q\n", args[i])
				return 2
			}
			targetDir = args[i]
		}
	}

	absDir, err := filepath.Abs(targetDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	baseName := sanitizeInitModuleSegment(filepath.Base(absDir))
	if modName == "" {
		modName = "example.com/" + baseName
	} else if err := validateModPath(modName); err != nil {
		fmt.Fprintf(os.Stderr, "aionc init: %v\n", err)
		return 1
	}

	files := map[string]string{
		"aion.mod": fmt.Sprintf("module %s\naion 0.1\ncerts auto\ncaps strict\n", modName),
		"core/vault.ao": `package core

// Verified pure accounting core: zero OS/IO/Net capabilities.
// Every return path is proven statically against integer overflow and conservation.

type Account struct {
    balance i64
}

func new_account(initial i64) Account
    requires initial >= 0 && initial <= 1000000000
    ensures result.balance == initial
{
    return Account{balance: initial}
}

func clamp_transfer(amount i64, max_limit i64) i64
    requires max_limit >= 0
    ensures result >= 0 && result <= max_limit
{
    if amount <= 0 {
        return 0
    }
    if amount > max_limit {
        return max_limit
    }
    return amount
}

func transfer(mut src Account, mut dst Account, amount i64) i64
    requires src.balance >= 0 && src.balance <= 1000000000
    requires dst.balance >= 0 && dst.balance <= 1000000000
    requires amount >= 0 && amount <= src.balance
    ensures src.balance >= 0 && dst.balance >= 0
    ensures src.balance + dst.balance == old(src.balance) + old(dst.balance)
    ensures result == amount
{
    src.balance = src.balance - amount
    dst.balance = dst.balance + amount
    return amount
}
`,
		"core/vault_test.ao": `package core

func test_clamp_transfer() {
    assert(clamp_transfer(-5, 100) == 0)
    assert(clamp_transfer(42, 100) == 42)
    assert(clamp_transfer(250, 100) == 100)
}

func test_transfer_conserves_supply() {
    var a Account = new_account(500)
    var b Account = new_account(200)
    moved := transfer(mut a, mut b, 125)
    assert(moved == 125)
    assert(a.balance == 375)
    assert(b.balance == 325)
    assert(a.balance + b.balance == 700)
}
`,
		"main.ao": fmt.Sprintf(`package main

import "%s/core"

func main(os OS) i64 {
    io := os.io()
    var alice = core.new_account(1000)
    var bob = core.new_account(250)
    amt := core.clamp_transfer(300, alice.balance)
    moved := core.transfer(mut alice, mut bob, amt)
    _ = io.println("moved=" + i64_to_str(moved) + " alice=" + i64_to_str(alice.balance) + " bob=" + i64_to_str(bob.balance))
    return 0
}
`, modName),
		".github/workflows/aion-ci.yml": `name: Aion CI
on: [push, pull_request]
jobs:
  verify:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install aionc
        run: curl -fsSL https://raw.githubusercontent.com/ltzmaxwell/aion/main/scripts/install.sh | sh
      - name: Format, prove & test (0 Perceus leaks)
        run: |
          export PATH="$HOME/.local/bin:$PATH"
          aionc fmt --check .
          aionc check --strict-caps --report ./core
          aionc test --strict-caps ./core
          aionc run --dev main.ao
`,
		"README.md": fmt.Sprintf("# %s\n\nVerified Aion project scaffolded by `aionc init`.\n\n## Quick Start\n\n```bash\n# 1. Static proof + capability audit (0 ambient authority in core/)\naionc check --strict-caps --report ./core\n\n# 2. Run unit tests (enforces 0 Perceus RC leaks)\naionc test --strict-caps ./core\n\n# 3. Compile & run fast dev build\naionc run --dev main.ao\n\n# 4. Generate ready-to-paste Claude Code / Cursor MCP sandbox config\naionc mcp-sandbox --dir-ro . --dev --print-config\n```\n", baseName),
	}

	// Refuse to overwrite any existing scaffold target file or follow any symlink in target paths.
	fileOrder := []string{
		"aion.mod",
		"core/vault.ao",
		"core/vault_test.ao",
		"main.ao",
		".github/workflows/aion-ci.yml",
		"README.md",
	}
	for _, relDir := range []string{"core", ".github", ".github/workflows"} {
		dp := filepath.Join(absDir, filepath.FromSlash(relDir))
		if st, lerr := os.Lstat(dp); lerr == nil {
			if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
				fmt.Fprintf(os.Stderr, "aionc init: %s already exists as non-directory/symlink (refusing to traverse or overwrite)\n", dp)
				return 1
			}
		} else if !os.IsNotExist(lerr) {
			fmt.Fprintf(os.Stderr, "aionc init: %v\n", lerr)
			return 1
		}
	}
	for _, rel := range fileOrder {
		full := filepath.Join(absDir, filepath.FromSlash(rel))
		if _, lerr := os.Lstat(full); lerr == nil {
			fmt.Fprintf(os.Stderr, "aionc init: %s already exists (refusing to overwrite existing file)\n", full)
			return 1
		} else if !os.IsNotExist(lerr) {
			fmt.Fprintf(os.Stderr, "aionc init: %v\n", lerr)
			return 1
		}
	}

	for _, rel := range fileOrder {
		body := files[rel]
		full := filepath.Join(absDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		f, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if _, werr := f.WriteString(body); werr != nil {
			_ = f.Close()
			fmt.Fprintln(os.Stderr, werr)
			return 1
		}
		if cerr := f.Close(); cerr != nil {
			fmt.Fprintln(os.Stderr, cerr)
			return 1
		}
	}

	fmt.Printf("initialized verified Aion project in %s (module %s)\n", absDir, modName)
	fmt.Println("Next steps:")
	if targetDir != "." {
		fmt.Printf("  cd %s\n", targetDir)
	}
	fmt.Println("  aionc check --strict-caps --report ./core")
	fmt.Println("  aionc test --strict-caps ./core")
	fmt.Println("  aionc run --dev main.ao")
	return 0
}

func sanitizeInitModuleSegment(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' {
			b.WriteByte(ch)
		}
	}
	if b.Len() == 0 {
		return "myapp"
	}
	return strings.ToLower(b.String())
}
