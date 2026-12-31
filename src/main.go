package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

func printUsage(w io.Writer) {
	fmt.Fprint(w, `usage: aionc <command> [flags] <file.ao|pkgdir> [-- run-args...]

Core commands (SPEC.md):
  check        Type-check, borrow-check, and prove contracts (--report, --emit-cert, --dep-cert, --strict-caps, --json)
  audit        Machine-auditable capability, FFI/extern, @secret, @derive, proof & elision report (--json, --strict-caps, --viper, --require-proven, --forbid-extern, --forbid-caps)
  run          Compile to C11 and execute with zero-GC Perceus RC (--dev, --no-proof-opt, --report-elided, --strict-caps)
  build        Compile to a native executable or C library (-o <out>, --buildmode=c-archive|c-shared, --dev, -g, --c-src <file.c>, --no-proof-opt, --atomic-rc)
  test         Run *_test.ao suites in parallel and enforce 0 Perceus RC leaks (-j N, --release, -v, --json)
  doc          Generate package documentation from AST, doc comments, and contracts (--format=md|text, --all)
  fmt          Format .ao files into canonical style (-w, --check, -d)
  version      Print aionc version, spec, commit, and platform (--json)
  verify-cert  Verify a content-addressed .cert.json against source (--min-obligations N, --pubkey, --offline, --dep-cert)
  cert         Certificate tools: cert keygen [-o <prefix>] | cert export-gnosight [--pkg-path <p>] [--pubkey <pub>] [--allow-unsigned] [-o <out>] <cert.json>
  sandbox      Run code in the 3-layer capability + OS kernel sandbox (pre-audit)
  mcp-sandbox  Serve the sandbox over stdio MCP JSON-RPC (pre-audit)
  emit-c       Emit C11 source (-o <file.c>, --atomic-rc, --no-main, --freestanding, --viper-opt)
  emit-smt     Emit QF_LIA SMT-LIB2 verification queries
  emit-vpr     Emit native Aion Viper IVL (.vpr) verification model
  viper-setup  Install zero-Docker native Viper (JRE + viperserver.jar) into ~/.aion/solver/
  viper-daemon Manage persistent local ViperServer daemon (start|stop|status)
  viper-doctor Check local Viper (native JVM/ViperServer/OS-sandbox/Z3/Docker/Lean 4) readiness
  prove-assist Synthesize Houdini loop invariants & mutation-guided ensures (--fn, --apply, --mutate-suggest, --json)
  emit-gno     Emit Gno source with gnoprove contract annotations
  lsp          Start the built-in Language Server Protocol server
  mod          Module commands: mod init <module> | mod get <mod>@<ref> [--url <git_url>] | mod tidy [--upgrade] | mod graph <target> | mod verify [--viper] [--pubkey <pub>] [--offline] <target>
               mod get/tidy fetch over https only; --allow-git-protocol file,ssh,http opts in to the others
  init         Scaffold a new verified Aion project (aion.mod, core contract, tests, CI, MCP hint)
  clean        Remove cached .aion/ build/cert artifacts

Experimental commands & flags (unaudited):
  sim          Deterministic chaos simulator & fault shrinker [experimental]
  emit-mlir    Emit experimental MLIR lowering [experimental]
  emit-metal   Emit experimental Apple Metal MSL [experimental]
  emit-cuda    Emit experimental NVIDIA CUDA C [experimental]
  emit-ssa     Dump experimental mid-level SSA IR [experimental]
  port-eval    Differential Python-to-Aion porting harness [experimental]
  --target=metal  Build with experimental Metal GPU dispatch [experimental]
`)
}

// argSpec says what a command accepts; runs means arguments after `--` go to a program.
type argSpec struct {
	flags, values string
	max           int
	runs          bool
}

const sourceFlags = "--json --report --stats --rc-stats -v --verbose --atomic-rc --strict-caps --proof-opt --no-proof-opt " +
	"--report-elided -g --debug --dev --release --no-cache --no-auto-certs --target=metal --gnoprove " +
	"--asan --tsan --freestanding --no-main " +
	"--viper --viper-opt --gnoprove-auto-fold --viper-auto-fold --gnoprove-auto-frame " +
	"--gnoprove-local --viper-local --viper-daemon --no-viper-daemon --viper-docker " +
	"--viper-no-sandbox --gnoprove-incremental --viper-incremental --gnoprove-isolate " +
	"--viper-isolate --viper-profile --gnoprove-mutate --viper-mutate --offline --verify-lean " +
	"--gnoprove-keep-temp --viper-keep-temp --no-overflow --no-vacuity --no-warm --no-strict-ai"

const sourceValues = "-j --jobs -o --c-src --dep-cert --emit-cert --min-obligations --tol --py-arg --gnoprove-fn " +
	"--viper-fn --gnoprove-backend --viper-backend --gnoprove-bin --viper-jar --viper-z3 " +
	"--viper-boogie --boogie-exe --viper-image --viper-image-carbon --gnoprove-mutate-limit " +
	"--viper-mutate-limit --gnoprove-sarif --viper-sarif --lean-manifest --sign-cert --pubkey " +
	"--export-smt2 --export-lean --gnoprove-cert --buildmode"

var commandArgs = map[string]argSpec{
	"check":       {sourceFlags, sourceValues, 1, false},
	"build":       {sourceFlags, sourceValues, 1, false},
	"run":         {sourceFlags, sourceValues, 1, true},
	"test":        {sourceFlags + " --cover --cover-json", sourceValues + " --timeout", 1 << 30, false},
	"verify-cert": {sourceFlags, sourceValues, 2, false},
	"port-eval":   {sourceFlags, sourceValues, 2, false},
	"emit-c":      {sourceFlags, sourceValues, 1, false},
	"emit-smt":    {sourceFlags, sourceValues, 1, false},
	"emit-gno":    {sourceFlags, sourceValues, 1, false},
	"emit-vpr":    {sourceFlags, sourceValues, 1, false},
	"emit-ssa":    {sourceFlags, sourceValues, 1, false},
	"emit-metal":  {sourceFlags, sourceValues, 1, false},
	"emit-mlir":   {sourceFlags, sourceValues, 1, false},
	"emit-cuda":   {sourceFlags, sourceValues, 1, false},
	"sim": {"--json --partition --crash-wal --shrink",
		"--seed --seeds --workers --drop-bps --delay-ms --fault-file --shrink-out --timeout-ms --dep-cert", 1, true},
	"sandbox":              {"--json", "--dep-cert", 1, true},
	"prove-assist":         {"--apply --mutate-suggest --json", "--fn --mutate-limit --backend", 1, false},
	"mod init":             {"", "", 2, false},
	"mod get":              {"", "--url --allow-git-protocol", 3, false},
	"mod tidy":             {"--upgrade", "--allow-git-protocol", 1, false},
	"mod graph":            {"", "", 1, false},
	"mod verify":           {"--viper --offline --no-viper-daemon", "--pubkey --backend --viper-backend", 1, false},
	"cert keygen":          {"", "-o", 0, false},
	"cert export-gnosight": {"-h --help --allow-unsigned", "--pkg-path --scope --pubkey -o --out", 1, false},
	"init":                 {"-h --help", "-m --module", 1, false},
	"doc":                  {"--all", "--format", 1, false},
	"store":                {"--json", "", 2, false},
	"clean":                {"", "", 1, false},
	"expand":               {"--json", "", 1, false},
	"version":              {"--json", "", 0, false},
	"--version":            {"--json", "", 0, false},
	"-V":                   {"--json", "", 0, false},
	"lsp":                  {"--stdio", "", 0, false},
	"gnoprove-doctor":      {"", "--gnoprove-bin", 0, false},
	"viper-doctor":         {"", "--viper-jar --viper-z3", 0, false},
	"viper-daemon":         {"", "", 1, false},
	"viper-warm-stop":      {"", "", 0, false},
}

// checkArgs refuses what cmd would otherwise ignore: an unknown option, an option
// without its value, or an argument too many. Commands not listed check their own.
func checkArgs(cmd string, args []string) error {
	name := cmd
	if (cmd == "mod" || cmd == "cert") && len(args) > 0 {
		name, args = cmd+" "+args[0], args[1:]
	}
	spec, ok := commandArgs[name]
	if !ok {
		return nil
	}
	count := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if name == "sandbox" {
			if extra, handled, _ := new(SandboxPolicy).ParsePolicyFlag(args, i); handled || strings.HasPrefix(a, "--dep-cert=") {
				i += extra
				continue
			}
		}
		switch {
		case a == "--":
			if !spec.runs && i+1 < len(args) {
				return fmt.Errorf("aionc %s: \"--\" passes arguments to a program, but %s does not run one", name, name)
			}
			return nil
		case slices.Contains(strings.Fields(spec.values), a):
			if i++; i == len(args) {
				return fmt.Errorf("aionc %s: option %q needs a value", name, a)
			}
			if n, err := strconv.Atoi(args[i]); (a == "-j" || a == "--jobs") && (err != nil || n < 1) {
				return fmt.Errorf("aionc %s: %s needs a number above 0, got %q", name, a, args[i])
			}
		case slices.Contains(strings.Fields(spec.flags), a), name == "test" && strings.HasPrefix(a, "--timeout="), name == "doc" && strings.HasPrefix(a, "--format="), name == "build" && strings.HasPrefix(a, "--buildmode="):
		case strings.HasPrefix(a, "-") && a != "-":
			return fmt.Errorf("aionc %s: unknown option %q (see `aionc help`)", name, a)
		default:
			if count++; count == 1 && name == "mod get" && strings.LastIndex(a, "@") > 0 {
				spec.max-- // module@ref is one argument instead of two
			}
			if count <= spec.max {
				continue
			}
			switch {
			case spec.runs:
				return fmt.Errorf("aionc %s: unexpected argument %q; arguments for the program go after `--`", name, a)
			case spec.max == 1:
				return fmt.Errorf("aionc %s: takes only one target, also got %q", name, a)
			}
			return fmt.Errorf("aionc %s: unexpected argument %q", name, a)
		}
	}
	return nil
}

// exitKernels ends an emit command, with an error when a kernel has no form on that target.
func exitKernels(refused []string) {
	for _, r := range refused {
		fmt.Fprintln(os.Stderr, "kernel "+r)
	}
	if len(refused) > 0 {
		os.Exit(1)
	}
	os.Exit(0)
}

func main() {
	if len(os.Args) < 2 {
		printUsage(os.Stderr)
		os.Exit(2)
	}
	cmd := os.Args[1]
	if cmd == "help" || cmd == "--help" || cmd == "-h" {
		printUsage(os.Stdout)
		os.Exit(0)
	}
	if err := checkArgs(cmd, os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if cmd == "version" || cmd == "--version" || cmd == "-V" {
		os.Exit(runVersionCLI(os.Args[2:]))
	}
	if cmd == "fmt" {
		os.Exit(runFmtCLI(os.Args[2:]))
	}
	if cmd == "doc" {
		os.Exit(runDocCLI(os.Args[2:]))
	}
	if cmd == "init" {
		os.Exit(runInitCLI(os.Args[2:]))
	}
	if cmd == "lsp" {
		os.Exit(runLSPServer())
	}
	if cmd == "sandbox" {
		os.Exit(runSandboxCLI(os.Args[2:]))
	}
	if cmd == "mcp-sandbox" {
		os.Exit(runMCPSandboxCLI(os.Args[2:]))
	}
	if cmd == "sim" {
		os.Exit(runSimCLI(os.Args[2:]))
	}
	if cmd == "gnoprove-doctor" {
		bin := ""
		for i := 2; i < len(os.Args); i++ {
			if os.Args[i] == "--gnoprove-bin" && i+1 < len(os.Args) {
				bin = os.Args[i+1]
			}
		}
		os.Exit(runGnoproveDoctor(bin))
	}
	if cmd == "viper-setup" {
		os.Exit(runViperSetup(os.Args[2:]))
	}
	if cmd == "viper-daemon" {
		os.Exit(runViperDaemonCLI(os.Args[2:], defaultViperConfig()))
	}
	if cmd == "viper-doctor" {
		vcfg := defaultViperConfig()
		for i := 2; i < len(os.Args); i++ {
			if os.Args[i] == "--viper-jar" && i+1 < len(os.Args) {
				i++
				vcfg.LocalJar = os.Args[i]
			} else if os.Args[i] == "--viper-z3" && i+1 < len(os.Args) {
				i++
				vcfg.Z3Path = os.Args[i]
			}
		}
		os.Exit(runViperDoctor(vcfg))
	}
	if cmd == "viper-warm-stop" {
		os.Exit(stopViperWarmContainer())
	}
	if cmd == "prove-assist" {
		os.Exit(runProveAssistCLI(os.Args[2:]))
	}
	if cmd == "cert" {
		if len(os.Args) >= 3 && os.Args[2] == "keygen" {
			prefix := "aion-cert"
			for i := 3; i < len(os.Args); i++ {
				if os.Args[i] == "-o" && i+1 < len(os.Args) {
					i++
					prefix = os.Args[i]
				}
			}
			privPath, pubPath, pubHex, err := generateCertKeypair(prefix)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			fmt.Printf("generated Ed25519 cert keypair:\n  private: %s (mode 0600)\n  public:  %s\n  pubkey:  %s\n", privPath, pubPath, pubHex)
			os.Exit(0)
		}
		if len(os.Args) >= 3 && os.Args[2] == "export-gnosight" {
			os.Exit(runCertExportGnoSightCLI(os.Args[3:]))
		}
		fmt.Fprintln(os.Stderr, "usage: aionc cert <keygen [-o <prefix>] | export-gnosight [--pkg-path <path>] [--scope package|excerpt] [--pubkey <pub>] [--allow-unsigned] [-o <out.json>] <cert.json>>")
		os.Exit(2)
	}
	if cmd == "mod" {
		if len(os.Args) >= 3 && (os.Args[2] == "get" || os.Args[2] == "tidy") {
			os.Exit(runModLockCmd(os.Args[2:]))
		}
		if len(os.Args) >= 4 && os.Args[2] == "graph" {
			os.Exit(printModGraph(os.Args[3]))
		}
		if len(os.Args) >= 4 && os.Args[2] == "init" {
			dir := "."
			if len(os.Args) >= 5 {
				dir = os.Args[4]
			}
			os.Exit(runModInit(os.Args[3], dir))
		}
		if len(os.Args) >= 4 && os.Args[2] == "verify" {
			mvOpts := ModVerifyOpts{ViperCfg: defaultViperConfig()}
			target := ""
			for i := 3; i < len(os.Args); i++ {
				switch os.Args[i] {
				case "--viper":
					mvOpts.UseViper = true
					mvOpts.ViperCfg.Enabled = true
				case "--offline":
					mvOpts.Offline = true
				case "--pubkey":
					if i+1 < len(os.Args) {
						i++
						mvOpts.PubKeyPath = os.Args[i]
					}
				case "--backend", "--viper-backend":
					if i+1 < len(os.Args) {
						i++
						mvOpts.ViperCfg.Backend = os.Args[i]
						mvOpts.ViperCfg.BackendExplicit = true
					}
				case "--no-viper-daemon":
					mvOpts.ViperCfg.UseDaemon = false
				default:
					if target == "" {
						target = os.Args[i]
					}
				}
			}
			if target == "" {
				fmt.Fprintln(os.Stderr, "usage: aionc mod verify [--viper] [--pubkey <pub>] [--offline] <file.ao|pkgdir>")
				os.Exit(2)
			}
			os.Exit(runModVerifyWithOpts(target, mvOpts))
		}
		fmt.Fprintln(os.Stderr, "usage: aionc mod <init <module> [dir] | get <module>@<ref> [--url <git_url>] [dir] | tidy [--upgrade] [dir] | graph <file.ao|pkgdir> | verify [--viper] [--pubkey <pub>] [--offline] <file.ao|pkgdir>>")
		os.Exit(2)
	}
	if cmd == "store" {
		sub := "stats"
		target := "."
		asJSONStore := false
		for _, a := range os.Args[2:] {
			switch a {
			case "--json":
				asJSONStore = true
			case "stats", "clean":
				sub = a
			default:
				target = a
			}
		}
		store := &IncStore{Root: resolveCacheRoot(target)}
		if store.Root == "" {
			fmt.Fprintln(os.Stderr, "aionc store: nothing is remembered here, as AION_CACHE_DIR is a relative path or inside the project")
			os.Exit(1)
		}
		if sub == "clean" {
			_ = os.RemoveAll(filepath.Join(store.Root, "store"))
			_ = os.RemoveAll(filepath.Join(store.Root, "pch"))
			_ = os.RemoveAll(filepath.Join(store.Root, "build"))
			_ = os.RemoveAll(filepath.Join(store.Root, "obj"))
			fmt.Printf("cleaned incremental store under %s\n", store.Root)
			os.Exit(0)
		}
		st := store.Stats()
		if asJSONStore {
			b, _ := json.MarshalIndent(st, "", "  ")
			fmt.Println(string(b))
		} else {
			fmt.Printf("store=%s prove=%d viper=%d test=%d pch=%d build=%d certs=%d bytes=%d\n",
				st.Root, st.ProveEntries, st.ViperEntries, st.TestEntries, st.PCHEntries, st.BuildEntries, st.CertEntries, st.TotalBytes)
		}
		os.Exit(0)
	}
	if cmd == "audit" {
		os.Exit(runAuditCLI(os.Args[2:]))
	}
	if cmd == "expand" {
		asJSONExp := false
		target := ""
		for _, a := range os.Args[2:] {
			if a == "--json" {
				asJSONExp = true
			} else if target == "" {
				target = a
			}
		}
		if target == "" {
			fmt.Fprintln(os.Stderr, "usage: aionc expand <file.ao>")
			os.Exit(2)
		}
		expanded, diag := expandFileToSource(target)
		if diag != nil {
			printDiagnostic(*diag, asJSONExp)
			os.Exit(1)
		}
		fmt.Print(expanded)
		os.Exit(0)
	}
	if cmd == "clean" {
		target := "."
		if len(os.Args) >= 3 {
			target = os.Args[2]
		}
		if mod, ok := findAionMod(target); ok {
			cacheDir := filepath.Join(mod.Root, ".aion")
			_ = os.RemoveAll(cacheDir)
			fmt.Printf("cleaned %s\n", cacheDir)
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, "aionc clean: no aion.mod found")
		os.Exit(1)
	}
	if cmd != "test" && len(os.Args) < 3 {
		printUsage(os.Stderr)
		os.Exit(2)
	}
	asJSON := false
	verbose := false
	reportProver := false
	filePath := ""
	outBin := "a.out"
	outExplicit := false
	freestandingFlag := false
	noMainFlag := false
	var cSources []string
	certOut := ""
	signCertKey := ""
	verifyPubKey := ""
	verifyOffline := false
	exportSMT2DirPath := ""
	exportLeanPath := ""
	verifyLeanFlag := false
	minObligations := 0
	var depCerts []string
	var pyArgs []string
	var runArgs []string
	tol := 1e-5
	gpCfg := GnoproveConfig{
		Backend:       "silicon",
		CheckOverflow: true,
		Vacuity:       true,
		StrictAI:      true,
		Warm:          true,
	}
	vpCfg := defaultViperConfig()
	var pos []string
	var cfg CompilerConfig
	trCfg := defaultTestRunConfig()

	noAutoCerts := false
	args := os.Args[2:]
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			runArgs = append(runArgs, args[i+1:]...)
			break
		}
		switch args[i] {
		case "--json":
			asJSON = true
		case "--report":
			reportProver = true
		case "-v", "--verbose":
			verbose = true
		case "--atomic-rc":
			cfg.ForceAtomicRC = true
		case "--strict-caps":
			cfg.StrictCaps = true
		case "--proof-opt":
			cfg.NoProofOpt = false
		case "--no-proof-opt":
			cfg.NoProofOpt = true
		case "--report-elided":
			cfg.ReportElided = true
		case "--stats":
			trCfg.Stats = true
		case "--rc-stats":
			cfg.RCStats = true
		case "-g", "--debug":
			cfg.DebugInfo = true
		case "--dev":
			cfg.DevBuild = true
		case "--release":
			cfg.DevBuild = false
			trCfg.Release = true
		case "-j", "--jobs":
			if i+1 < len(args) {
				i++
				if n, err := strconv.Atoi(args[i]); err == nil && n > 0 {
					trCfg.Jobs = n
				}
			}
		case "--no-cache":
			cfg.NoCache = true
		case "--no-auto-certs":
			noAutoCerts = true
		case "--target=metal":
			cfg.TargetMetal = true
		case "--asan":
			cfg.ASan = true
		case "--tsan":
			cfg.TSan = true
			cfg.ForceAtomicRC = true
		case "--cover":
			trCfg.Cover = true
			cfg.Cover = true
			cfg.NoProofOpt = true
		case "--cover-json":
			trCfg.Cover = true
			trCfg.CoverJSON = true
			cfg.Cover = true
			cfg.NoProofOpt = true
		case "--freestanding":
			freestandingFlag = true
		case "--no-main":
			noMainFlag = true
		case "--buildmode":
			if i+1 < len(args) {
				i++
				cfg.BuildMode = args[i]
			}
		case "-o":
			if i+1 < len(args) {
				i++
				outBin = args[i]
				outExplicit = true
			}
		case "--c-src":
			if i+1 < len(args) {
				i++
				cSources = append(cSources, args[i])
			}
		case "--dep-cert":
			if i+1 < len(args) {
				i++
				depCerts = append(depCerts, args[i])
			}
		case "--emit-cert":
			if i+1 < len(args) {
				i++
				certOut = args[i]
			}
		case "--min-obligations":
			if i+1 < len(args) {
				i++
				v, err := strconv.Atoi(args[i])
				if err != nil || v < 0 {
					fmt.Fprintf(os.Stderr, "invalid --min-obligations %q\n", args[i])
					os.Exit(2)
				}
				minObligations = v
			}
		case "--tol":
			if i+1 < len(args) {
				i++
				v, err := strconv.ParseFloat(args[i], 64)
				if err != nil {
					fmt.Fprintf(os.Stderr, "invalid --tol %q: %v\n", args[i], err)
					os.Exit(2)
				}
				tol = v
			}
		case "--py-arg":
			if i+1 < len(args) {
				i++
				pyArgs = append(pyArgs, args[i])
			}
		case "--gnoprove":
			gpCfg.Enabled = true
		case "--viper":
			vpCfg.Enabled = true
		case "--viper-opt":
			cfg.ViperOpt = true
			vpCfg.OptElide = true
			vpCfg.Enabled = true
		case "--gnoprove-fn":
			if i+1 < len(args) {
				i++
				if gpCfg.OnlyFns == nil {
					gpCfg.OnlyFns = map[string]bool{}
				}
				for _, part := range strings.Split(args[i], ",") {
					p := strings.TrimSpace(part)
					if p != "" {
						gpCfg.OnlyFns[p] = true
					}
				}
			}
		case "--viper-fn":
			if i+1 < len(args) {
				i++
				if vpCfg.OnlyFns == nil {
					vpCfg.OnlyFns = map[string]bool{}
				}
				for _, part := range strings.Split(args[i], ",") {
					p := strings.TrimSpace(part)
					if p != "" {
						vpCfg.OnlyFns[p] = true
					}
				}
			}
		case "--gnoprove-backend":
			if i+1 < len(args) {
				i++
				gpCfg.Backend = args[i]
				gpCfg.BackendExplicit = true
			}
		case "--viper-backend":
			if i+1 < len(args) {
				i++
				vpCfg.Backend = args[i]
				vpCfg.BackendExplicit = true
			}
		case "--gnoprove-bin":
			if i+1 < len(args) {
				i++
				gpCfg.BinPath = args[i]
			}
		case "--viper-jar":
			if i+1 < len(args) {
				i++
				vpCfg.LocalJar = args[i]
			}
		case "--viper-z3":
			if i+1 < len(args) {
				i++
				vpCfg.Z3Path = args[i]
			}
		case "--viper-boogie", "--boogie-exe":
			if i+1 < len(args) {
				i++
				vpCfg.BoogiePath = args[i]
			}
		case "--viper-image":
			if i+1 < len(args) {
				i++
				vpCfg.SiliconImage = args[i]
			}
		case "--viper-image-carbon":
			if i+1 < len(args) {
				i++
				vpCfg.CarbonImage = args[i]
			}
		case "--gnoprove-auto-fold":
			gpCfg.AutoFold = true
		case "--viper-auto-fold":
			vpCfg.AutoFold = true
		case "--gnoprove-auto-frame":
			gpCfg.AutoFrame = true
		case "--gnoprove-local":
			gpCfg.Local = true
		case "--viper-local":
			vpCfg.Local = true
		case "--viper-daemon":
			vpCfg.UseDaemon = true
		case "--no-viper-daemon":
			vpCfg.UseDaemon = false
		case "--viper-docker":
			vpCfg.ForceDocker = true
		case "--viper-no-sandbox":
			vpCfg.NoSandbox = true
		case "--gnoprove-incremental":
			gpCfg.Incremental = true
		case "--viper-incremental":
			vpCfg.Incremental = true
		case "--gnoprove-isolate":
			gpCfg.Isolate = true
		case "--viper-isolate":
			vpCfg.Isolate = true
		case "--viper-profile":
			vpCfg.Profile = true
		case "--gnoprove-mutate":
			gpCfg.Mutate = true
		case "--viper-mutate":
			vpCfg.Mutate = true
		case "--gnoprove-mutate-limit":
			if i+1 < len(args) {
				i++
				v, err := strconv.Atoi(args[i])
				if err != nil || v < 0 {
					fmt.Fprintf(os.Stderr, "invalid --gnoprove-mutate-limit %q\n", args[i])
					os.Exit(2)
				}
				gpCfg.MutateLimit = v
			}
		case "--viper-mutate-limit":
			if i+1 < len(args) {
				i++
				v, err := strconv.Atoi(args[i])
				if err != nil || v < 0 {
					fmt.Fprintf(os.Stderr, "invalid --viper-mutate-limit %q\n", args[i])
					os.Exit(2)
				}
				vpCfg.MutateLimit = v
			}
		case "--gnoprove-sarif":
			if i+1 < len(args) {
				i++
				gpCfg.SarifOut = args[i]
			}
		case "--viper-sarif":
			if i+1 < len(args) {
				i++
				vpCfg.SarifOut = args[i]
			}
		case "--lean-manifest":
			if i+1 < len(args) {
				i++
				vpCfg.LeanManifest = args[i]
			}
		case "--sign-cert":
			if i+1 < len(args) {
				i++
				signCertKey = args[i]
			}
		case "--pubkey":
			if i+1 < len(args) {
				i++
				verifyPubKey = args[i]
			}
		case "--offline":
			verifyOffline = true
		case "--export-smt2":
			if i+1 < len(args) {
				i++
				exportSMT2DirPath = args[i]
			}
		case "--export-lean":
			if i+1 < len(args) {
				i++
				exportLeanPath = args[i]
			}
		case "--verify-lean":
			verifyLeanFlag = true
		case "--gnoprove-cert":
			if i+1 < len(args) {
				i++
				gpCfg.CertOut = args[i]
			}
		case "--gnoprove-keep-temp":
			gpCfg.KeepTemp = true
		case "--viper-keep-temp":
			vpCfg.KeepTemp = true
		case "--no-overflow":
			gpCfg.CheckOverflow = false
			vpCfg.CheckOverflow = false
		case "--no-vacuity":
			gpCfg.Vacuity = false
			vpCfg.Vacuity = false
		case "--no-warm":
			gpCfg.Warm = false
			vpCfg.Warm = false
		case "--no-strict-ai":
			gpCfg.StrictAI = false
			vpCfg.StrictAI = false
		default:
			if strings.HasPrefix(args[i], "--buildmode=") {
				cfg.BuildMode = strings.TrimPrefix(args[i], "--buildmode=")
				continue
			}
			pos = append(pos, args[i])
		}
	}
	trust := DepTrust{Viper: &vpCfg}
	if verifyPubKey != "" {
		pk, kerr := loadEd25519PublicKey(verifyPubKey)
		if kerr != nil {
			fmt.Fprintln(os.Stderr, kerr)
			os.Exit(2)
		}
		trust.PubKey = pk
	}
	if cfg.ASan && cfg.TSan {
		fmt.Fprintln(os.Stderr, "aionc: --asan and --tsan cannot be used together")
		os.Exit(2)
	}
	if cmd == "test" {
		trCfg.Compiler = cfg
		os.Exit(runTestsWithConfig(pos, depCerts, cSources, verbose, asJSON, &vpCfg, trust.PubKey, trCfg))
	}
	if len(pos) > 0 {
		filePath = pos[0]
	}
	if filePath == "" {
		fmt.Fprintln(os.Stderr, "missing input .ao file")
		os.Exit(2)
	}
	if mod, ok := findAionMod(filePath); ok && mod.StrictCaps {
		cfg.StrictCaps = true
	}

	var devBC *devBinCacheContext
	if cmd == "build" && devBinArgsAllowed(args) {
		if bc, ok := prepareDevBinCache(filePath, cfg, resolveCacheRoot(filePath)); ok {
			if tryDevBinCacheHit(bc, outBin) {
				os.Exit(0)
			}
			devBC = bc
			trust.trace = newDevLoadTrace()
		}
	}

	cleanupDeps := func() {}
	mod, hasMod := findAionMod(filePath)
	autoMod := hasMod && mod.AutoCerts
	autoCertDir := ""
	if autoMod {
		autoCertDir = filepath.Join(mod.Root, ".aion", "certs")
	}
	// A --dep-cert not signed with --pubkey is only taken after its package is proved again.
	needsCerts := cmd == "check" || cmd == "build" || cmd == "emit-c" || cmd == "emit-smt" || cmd == "emit-gno" || cmd == "emit-vpr"
	if cmd == "run" || !noAutoCerts && (len(depCerts) > 0 || needsCerts) {
		cacheDir := autoCertDir
		proveCtx := withCompilerConfig(context.Background(), cfg)
		if cmd != "run" && len(depCerts) == 0 && !autoMod {
			proveCtx = context.WithValue(proveCtx, stdOnlyKey{}, true) // other packages need a certificate or a module
		}
		autoCerts, clean, d, err := autoProveDepsKeyed(proveCtx, filePath, depCerts, cacheDir, &vpCfg, nil, trust.PubKey)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if d != nil {
			printDiagnostic(*d, asJSON)
			os.Exit(1)
		}
		depCerts = autoCerts
		cleanupDeps = clean
	}
	defer cleanupDeps()

	u, diag, err := loadUnitTrusted(filePath, depCerts, nil, trust)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if diag != nil {
		printDiagnostic(*diag, asJSON)
		os.Exit(1)
	}

	tCheckStart := time.Now()
	f := u.File
	f.SetCfg(cfg)
	f.ReadImported = cmd == "emit-gno"
	if diag := checkAndLower(f); diag != nil {
		printDiagnostic(*diag, asJSON)
		os.Exit(1)
	}

	needElisions := cmd == "run" || cmd == "build" || cmd == "emit-c" || cmd == "port-eval" || cfg.ReportElided || cfg.ViperOpt
	var incStore *IncStore
	if !needElisions && !cfg.NoCache {
		incStore = openIncStore(filePath)
	}
	obs, proveStats, diag := proveFileCtxWithCache(context.Background(), f, incStore, needElisions)
	if cmd == "check" && reportProver && !needElisions && diag == nil {
		// Saved results do not say which checks are removed; the report counts them.
		_, _, diag = proveFileCtxWithCache(context.Background(), f, nil, true)
	}
	if diag != nil {
		printDiagnostic(*diag, asJSON)
		os.Exit(1)
	}
	if trCfg.Stats && cmd == "check" {
		fmt.Fprintf(os.Stderr, "stats: prove_hits=%d prove_misses=%d elapsed=%.1fms\n",
			proveStats.Hits, proveStats.Misses, float64(time.Since(tCheckStart).Microseconds())/1000.0)
	}
	switch cmd {
	case "check":
		if !gpCfg.Enabled && !vpCfg.Enabled {
			diag = refuseNopanic(f) // with a second prover, only after that one has looked
		}
	case "verify-cert": // judged with the prover the certificate names
	case "emit-vpr", "emit-gno", "emit-smt":
		for _, w := range uncheckedNopanic(f) {
			fmt.Fprintln(os.Stderr, w)
		}
	default:
		diag = settleNopanic(f, obs, &vpCfg)
	}
	if diag != nil {
		printDiagnostic(*diag, asJSON)
		os.Exit(1)
	}

	switch cmd {
	case "check":
		if !gpCfg.Enabled && !vpCfg.Enabled {
			for _, w := range uncheckedRuleParts(f) {
				fmt.Fprintln(os.Stderr, w)
			}
		}
		var gpInfo *GnoproveInfo
		var vpInfo *ViperInfo
		removed := removedByBuiltin(f, obs, nil)
		if gpCfg.Enabled {
			gpObs, info, gpDiag := runGnoproveVerify(f, gpCfg)
			gpInfo = info
			if gpDiag != nil {
				printDiagnostic(*gpDiag, asJSON)
				os.Exit(1)
			}
			if info != nil && info.Verdict == "verified" && len(info.VerifiedFns) > 0 {
				obs = applyTier2Discharge(obs, info.VerifiedFns, "gnoprove-"+info.Backend, gpObs)
			} else {
				obs = append(obs, gpObs...)
			}
		}
		if vpCfg.Enabled {
			vpObs, info, emitted, vpDiag := runViperVerify(f, vpCfg)
			vpInfo = info
			if vpDiag != nil {
				printDiagnostic(*vpDiag, asJSON)
				os.Exit(1)
			}
			if info != nil && info.Verdict == "verified" && len(info.VerifiedFns) > 0 {
				obs = applyTier2Discharge(obs, info.VerifiedFns, "viper-"+info.Backend, vpObs)
				dischargeNopanic(f, obs, emitted, info)
				removed = removedByBuiltin(f, obs, info)
				if cfg.ViperOpt {
					mergeViperElisions(f, emitted, info)
				}
			} else {
				obs = append(obs, vpObs...)
			}
		}
		if d := refuseNopanic(f); d != nil {
			printDiagnostic(*d, asJSON)
			os.Exit(1)
		}
		if exportSMT2DirPath != "" {
			exRes, exErr := exportSMT2Dir(f, exportSMT2DirPath)
			if exErr != nil {
				fmt.Fprintln(os.Stderr, exErr)
				os.Exit(1)
			}
			if !asJSON {
				fmt.Printf("exported %d SMT-LIB2 VC(s) to %s (skipped=%d)\n", len(exRes.Files), exportSMT2DirPath, len(exRes.Skipped))
			}
		}
		if exportLeanPath != "" {
			leanSum, exErr := exportLeanFileWithOptions(f, exportLeanPath, verifyLeanFlag)
			if exErr != nil {
				fmt.Fprintln(os.Stderr, exErr)
				os.Exit(1)
			}
			if verifyLeanFlag {
				if _, vErr := verifyLeanFile(exportLeanPath, ""); vErr != nil {
					printDiagnostic(Diagnostic{
						ErrorCode: "E311_VIPER_LEAN_FAILED",
						File:      f.Path,
						Span:      Span{Line: 1, Col: 1},
						Message:   vErr.Error(),
					}, asJSON)
					os.Exit(1)
				}
			}
			if !asJSON {
				if verifyLeanFlag {
					fmt.Printf("verified Lean 4 proofs (0 sorry, proved=%d, skipped=%d) -> %s (manifest: %s)\n",
						leanSum.ProvedCount, leanSum.SkippedCount, exportLeanPath, leanSum.ManifestPath)
				} else {
					fmt.Printf("exported Lean 4 proofs (unchecked=%d, sorry=%d, skipped=%d) to %s (manifest: %s); add --verify-lean to check them\n",
						leanSum.ProvedCount, leanSum.SorryCount, leanSum.SkippedCount, exportLeanPath, leanSum.ManifestPath)
				}
			}
		} else if verifyLeanFlag {
			fmt.Fprintln(os.Stderr, "error: --verify-lean requires --export-lean <out.lean>")
			os.Exit(2)
		}
		if certOut != "" {
			var certBytes []byte
			if signCertKey != "" {
				priv, kerr := loadEd25519PrivateKey(signCertKey)
				if kerr != nil {
					fmt.Fprintln(os.Stderr, kerr)
					os.Exit(2)
				}
				var serr error
				certBytes, serr = makeSignedCertWithTier2(u, obs, gpInfo, vpInfo, priv)
				if serr != nil {
					fmt.Fprintln(os.Stderr, serr)
					os.Exit(1)
				}
			} else {
				certBytes = makeCertWithTier2(u, obs, gpInfo, vpInfo)
			}
			if err := writeFileAtomic(certOut, certBytes, 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
		for _, w := range unprovenDecreases(f) {
			fmt.Fprintln(os.Stderr, w)
		}
		if reportProver {
			c := certForWithTier2(u, obs, gpInfo, vpInfo)
			if asJSON {
				b, _ := json.MarshalIndent(map[string]any{
					"status":         c.Status,
					"fully_proven":   c.FullyProven,
					"prover_info":    c.ProverInfo,
					"trust_summary":  c.TrustSummary,
					"removed_checks": removed,
				}, "", "  ")
				fmt.Println(string(b))
			} else {
				pi := c.ProverInfo
				z3State := "missing (not installed in PATH)"
				if pi.Z3Available {
					z3State = "available (" + pi.Z3Path + ")"
				}
				if pi.Viper != nil && pi.Viper.Available {
					mutExtra := ""
					if pi.Viper.Mutation != nil {
						m := pi.Viper.Mutation
						mutExtra = fmt.Sprintf(" mutate=%d/%d(%.1f%%)", m.Killed, m.Evaluated, m.KillRate)
						if m.TimedOut+m.Invalid > 0 {
							mutExtra += fmt.Sprintf(" timed_out=%d invalid=%d", m.TimedOut, m.Invalid)
						}
					}
					if len(pi.Viper.NotChecked) > 0 {
						mutExtra += " not_checked=" + strings.Join(pi.Viper.NotChecked, ",")
					}
					fmt.Printf("prover=%s status=%s builtin=%d z3=%d viper=%d unknown=%d viper_backend=%s overflow=%t vacuity=%t strict_ai=%t covered=%d vpr_lines=%d%s\n",
						pi.Builtin, c.Status, pi.ObligationsBuiltin, pi.ObligationsZ3, pi.ObligationsViper, pi.ObligationsUnknown,
						pi.Viper.Backend, pi.Viper.CheckOverflow, pi.Viper.Vacuity, pi.Viper.StrictAI, pi.Viper.Covered, pi.Viper.VprLines, mutExtra)
				} else if pi.Gnoprove != nil && pi.Gnoprove.Available {
					mutExtra := ""
					if pi.Gnoprove.Mutation != nil {
						m := pi.Gnoprove.Mutation
						mutExtra = fmt.Sprintf(" mutate=%d/%d(%.1f%%)", m.Killed, m.Evaluated, m.KillRate)
					}
					fmt.Printf("prover=%s status=%s builtin=%d z3=%d gnoprove=%d unknown=%d gnoprove_backend=%s overflow=%t vacuity=%t strict_ai=%t covered=%d vpr_lines=%d%s\n",
						pi.Builtin, c.Status, pi.ObligationsBuiltin, pi.ObligationsZ3, pi.ObligationsGnoprove, pi.ObligationsUnknown,
						pi.Gnoprove.Backend, pi.Gnoprove.CheckOverflow, pi.Gnoprove.Vacuity, pi.Gnoprove.StrictAI, pi.Gnoprove.Covered, pi.Gnoprove.VprLines, mutExtra)
				} else {
					fmt.Printf("prover=%s status=%s builtin=%d z3=%d unknown=%d z3_status=%s\n",
						pi.Builtin, c.Status, pi.ObligationsBuiltin, pi.ObligationsZ3, pi.ObligationsUnknown, z3State)
				}
				for _, l := range append(trustLines(c), removed.lines()...) {
					fmt.Println(l)
				}
			}
		}
		if cfg.ReportElided && f.Elisions != nil {
			stats := f.Elisions.SummaryStats()
			if _, ok := funcMapHasMain(f); ok {
				if _, err := genC(f); err == nil {
					stats = f.Elisions.Stats
				}
			}
			fmt.Println(formatElisionReport(stats, asJSON))
		}
		os.Exit(0)
	case "verify-cert":
		if len(pos) < 2 {
			fmt.Fprintln(os.Stderr, "usage: aionc verify-cert [--viper|--gnoprove] [--pubkey <pub>] [--offline] [--min-obligations N] <file.ao> <cert.json>")
			os.Exit(2)
		}
		cvOpts := CertVerifyOpts{Offline: verifyOffline}
		if verifyPubKey != "" {
			pk, kerr := loadEd25519PublicKey(verifyPubKey)
			if kerr != nil {
				fmt.Fprintln(os.Stderr, kerr)
				os.Exit(2)
			}
			cvOpts.PubKey = pk
		}
		got, err := verifyCertSnapshot(u, obs, pos[1], gpCfg, vpCfg, cvOpts)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if minObligations > 0 {
			provenCnt := 0
			for _, o := range got.Obligations {
				if o.Status == "proven" {
					provenCnt++
				}
			}
			if provenCnt < minObligations {
				fmt.Fprintf(os.Stderr, "E308_CERT_VACUOUS: certificate has only %d proven obligations, require >= %d\n", provenCnt, minObligations)
				os.Exit(1)
			}
		}
		os.Exit(0)
	case "run":
		if _, ok := funcMapHasMain(f); !ok {
			printDiagnostic(Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          f.Path,
				Span:          Span{Line: 1, Col: 1},
				Message:       "missing entry point: `func main` is required to run an executable",
				SuggestedEdit: "define `func main() i64`",
			}, asJSON)
			os.Exit(1)
		}
		if cfg.ViperOpt {
			_, info, emitted, vpDiag := runViperVerify(f, vpCfg)
			if vpDiag != nil {
				printDiagnostic(*vpDiag, asJSON)
				os.Exit(1)
			}
			mergeViperElisions(f, emitted, info)
		}
		tmpDir, err := os.MkdirTemp("", "aion_run_*")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		tmpBin := filepath.Join(tmpDir, "prog")
		if err := buildNative(f, tmpBin, cSources); err != nil {
			_ = os.RemoveAll(tmpDir)
			printDiagnostic(buildDiagnostic(f, err), asJSON)
			os.Exit(1)
		}
		if cfg.ReportElided && f.Elisions != nil {
			fmt.Fprintln(os.Stderr, formatElisionReport(f.Elisions.Stats, asJSON))
		}
		c := exec.Command(tmpBin, runArgs...)
		c.Stdin = os.Stdin
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		runErr := c.Run()
		_ = os.RemoveAll(tmpDir)
		cleanupDeps()
		if runErr != nil {
			if ee, ok := runErr.(*exec.ExitError); ok {
				os.Exit(ee.ExitCode())
			}
			fmt.Fprintln(os.Stderr, runErr)
			os.Exit(1)
		}
		os.Exit(0)
	case "build":
		if cfg.BuildMode != "" {
			if cfg.BuildMode != "c-archive" && cfg.BuildMode != "c-shared" {
				fmt.Fprintf(os.Stderr, "invalid --buildmode %q (expected c-archive or c-shared)\n", cfg.BuildMode)
				os.Exit(2)
			}
			cfg.ForceAtomicRC = true
			f.SetCfg(cfg)
			if !outExplicit {
				if cfg.BuildMode == "c-archive" {
					outBin = "libaion.a"
				} else if runtime.GOOS == "darwin" {
					outBin = "libaion.dylib"
				} else {
					outBin = "libaion.so"
				}
			}
			if cfg.ViperOpt {
				_, info, emitted, vpDiag := runViperVerify(f, vpCfg)
				if vpDiag != nil {
					printDiagnostic(*vpDiag, asJSON)
					os.Exit(1)
				}
				mergeViperElisions(f, emitted, info)
			}
			if err := buildCLibCtx(context.Background(), f, outBin, cSources); err != nil {
				printDiagnostic(buildDiagnostic(f, err), asJSON)
				os.Exit(1)
			}
			os.Exit(0)
		}
		if _, ok := funcMapHasMain(f); !ok {
			printDiagnostic(Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          f.Path,
				Span:          Span{Line: 1, Col: 1},
				Message:       "missing entry point: `func main` is required to build an executable",
				SuggestedEdit: "define `func main() i64`",
			}, asJSON)
			os.Exit(1)
		}
		if cfg.ViperOpt {
			_, info, emitted, vpDiag := runViperVerify(f, vpCfg)
			if vpDiag != nil {
				printDiagnostic(*vpDiag, asJSON)
				os.Exit(1)
			}
			mergeViperElisions(f, emitted, info)
		}
		if err := buildNative(f, outBin, cSources); err != nil {
			printDiagnostic(buildDiagnostic(f, err), asJSON)
			os.Exit(1)
		}
		if devBC != nil && trust.trace != nil {
			storeDevBinCache(devBC, trust.trace, f, outBin, autoCertDir, depCerts)
		}
		if cfg.ReportElided && f.Elisions != nil {
			fmt.Println(formatElisionReport(f.Elisions.Stats, asJSON))
		}
		os.Exit(0)
	case "emit-c":
		if cfg.ViperOpt {
			_, info, emitted, vpDiag := runViperVerify(f, vpCfg)
			if vpDiag != nil {
				printDiagnostic(*vpDiag, asJSON)
				os.Exit(1)
			}
			mergeViperElisions(f, emitted, info)
		}
		var csrc string
		var err error
		_, hasMainFn := funcMapHasMain(f)
		if freestandingFlag {
			csrc, err = genCFreestanding(f, noMainFlag)
		} else if len(cExportsInFile(f)) > 0 && !hasMainFn {
			err = fmt.Errorf("file defines export \"C\" functions without `func main`; use `aionc build --buildmode=c-archive|c-shared` to emit C ABI wrappers and header")
		} else {
			csrc, err = genC(f)
			if err == nil && noMainFlag {
				csrc = stripCMain(csrc)
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if outExplicit {
			if err := os.WriteFile(outBin, []byte(csrc), 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		} else {
			fmt.Print(csrc)
		}
		os.Exit(0)
	case "emit-vpr":
		res, err := emitViperWithSourceMap(f, ViperEmitOptions{
			OnlyFns:       vpCfg.OnlyFns,
			ForVerify:     len(vpCfg.OnlyFns) > 0,
			CheckOverflow: vpCfg.CheckOverflow,
			AutoFold:      vpCfg.AutoFold,
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Print(res.Source)
		os.Exit(0)
	case "emit-gno":
		out, err := emitGnoWithOptions(f, GnoEmitOptions{
			Complete:  true,
			OnlyFns:   gpCfg.OnlyFns,
			ForVerify: false,
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Print(out)
		os.Exit(0)
	case "emit-smt":
		out, err := emitSMT(f)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Print(out)
		os.Exit(0)
	case "emit-ssa":
		fmt.Print(FormatSSA(buildSSAModule(f)))
		os.Exit(0)
	case "emit-metal":
		mod := buildSSAModule(f)
		fmt.Print(emitMetalFromSSA(mod))
		exitKernels(mod.RefusedKernels(false, true))
	case "emit-mlir":
		mod := buildSSAModule(f)
		fmt.Print(emitMLIRFromSSA(mod))
		exitKernels(mod.RefusedKernels(true, false))
	case "emit-cuda":
		mod := buildSSAModule(f)
		fmt.Print(emitCUDAFromSSA(mod))
		exitKernels(mod.RefusedKernels(true, true))
	case "port-eval":
		if len(pos) < 2 {
			fmt.Fprintln(os.Stderr, "usage: aionc port-eval [--tol 1e-5] [--dep-cert c.json] [--json] [--py-arg arg] <file.ao> <ref.py>")
			os.Exit(2)
		}
		os.Exit(runPortEval(f, pos[1], pyArgs, tol, cSources, asJSON))
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		os.Exit(2)
	}
}
