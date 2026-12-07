package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: aionc <check|run|build|test|emit-mlir|emit-metal|emit-gno|emit-smt|verify-cert|port-eval> [--json] [-v] [--atomic-rc] [--emit-cert cert.json] [--dep-cert cert.json] [--tol 1e-5] [--py-arg arg] [--c-src file.c] [-o out] <file.ao> [-- run-args...]")
		os.Exit(2)
	}
	cmd := os.Args[1]
	if cmd != "test" && len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: aionc <check|run|build|test|emit-mlir|emit-metal|emit-gno|emit-smt|verify-cert|port-eval> [--json] [-v] [--atomic-rc] [--emit-cert cert.json] [--dep-cert cert.json] [--tol 1e-5] [--py-arg arg] [--c-src file.c] [-o out] <file.ao> [-- run-args...]")
		os.Exit(2)
	}
	asJSON := false
	verbose := false
	reportProver := false
	filePath := ""
	outBin := "a.out"
	var cSources []string
	certOut := ""
	minObligations := 0
	var depCerts []string
	var pyArgs []string
	var runArgs []string
	tol := 1e-5
	var pos []string
	blas := false
	target := ""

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
			forceAtomicRC = true
		case "--strict-caps":
			strictCapsFlag = true
		case "-o":
			if i+1 < len(args) {
				i++
				outBin = args[i]
			}
		case "--c-src":
			if i+1 < len(args) {
				i++
				cSources = append(cSources, args[i])
			}
		case "--target=ascend":
			target = "ascend"
		case "--target=metal":
			target = "metal"
		case "--blas":
			blas = true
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
		default:
			pos = append(pos, args[i])
		}
	}
	if cmd == "test" {
		os.Exit(runTests(pos, depCerts, cSources, blas, target, verbose, asJSON))
	}
	if len(pos) > 0 {
		filePath = pos[0]
	}
	if filePath == "" {
		fmt.Fprintln(os.Stderr, "missing input .ao file")
		os.Exit(2)
	}
	if mod, ok := findAionMod(filePath); ok && mod.StrictCaps {
		strictCapsFlag = true
	}

	cleanupDeps := func() {}
	if cmd == "run" {
		cacheDir := ""
		if mod, ok := findAionMod(filePath); ok && mod.AutoCerts {
			cacheDir = filepath.Join(mod.Root, ".aion", "certs")
		}
		autoCerts, clean, d, err := autoProveDepsWithCache(filePath, depCerts, cacheDir)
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
	} else if (cmd == "check" || cmd == "build" || cmd == "emit-smt") && len(depCerts) == 0 {
		if mod, ok := findAionMod(filePath); ok && mod.AutoCerts {
			cacheDir := filepath.Join(mod.Root, ".aion", "certs")
			autoCerts, clean, d, err := autoProveDepsWithCache(filePath, depCerts, cacheDir)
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
	}
	defer cleanupDeps()

	u, diag, err := loadUnit(filePath, depCerts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if diag != nil {
		printDiagnostic(*diag, asJSON)
		os.Exit(1)
	}

	f := u.File
	if diag := checkFile(f); diag != nil {
		printDiagnostic(*diag, asJSON)
		os.Exit(1)
	}

	obs, diag := proveFile(f)
	if diag != nil {
		printDiagnostic(*diag, asJSON)
		os.Exit(1)
	}

	switch cmd {
	case "check":
		if certOut != "" {
			if err := os.WriteFile(certOut, makeCert(u, obs), 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
		if reportProver {
			c := certFor(u, obs)
			if asJSON {
				b, _ := json.MarshalIndent(map[string]any{
					"status":        c.Status,
					"prover_info":   c.ProverInfo,
					"trust_summary": c.TrustSummary,
				}, "", "  ")
				fmt.Println(string(b))
			} else {
				pi := c.ProverInfo
				z3State := "missing (not installed in PATH)"
				if pi.Z3Available {
					z3State = "available (" + pi.Z3Path + ")"
				}
				fmt.Printf("prover=%s status=%s builtin=%d z3=%d unknown=%d z3_status=%s\n",
					pi.Builtin, c.Status, pi.ObligationsBuiltin, pi.ObligationsZ3, pi.ObligationsUnknown, z3State)
			}
		}
		os.Exit(0)
	case "verify-cert":
		if len(pos) < 2 {
			fmt.Fprintln(os.Stderr, "usage: aionc verify-cert [--min-obligations N] <file.ao> <cert.json>")
			os.Exit(2)
		}
		if err := verifyCert(u, obs, pos[1]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if minObligations > 0 {
			provenCnt := 0
			for _, o := range obs {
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
		hasExtern := false
		for _, fn := range f.Funcs {
			if fn.ExternABI != "" {
				hasExtern = true
				break
			}
		}
		if hasExtern && len(cSources) == 0 {
			code, err := evalFile(f)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			os.Exit(int(code))
		}
		tmpDir, err := os.MkdirTemp("", "aion_run_*")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		tmpBin := filepath.Join(tmpDir, "prog")
		if err := buildNative(f, tmpBin, cSources, blas, target); err != nil {
			_ = os.RemoveAll(tmpDir)
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		execArgs := append([]string{}, pos[1:]...)
		execArgs = append(execArgs, runArgs...)
		c := exec.Command(tmpBin, execArgs...)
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
		if err := buildNative(f, outBin, cSources, blas, target); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	case "emit-metal":
		out, err := emitMetal(f)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Print(out)
		os.Exit(0)
	case "emit-mlir":
		out, err := emitMLIR(f, target)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Print(out)
		os.Exit(0)
	case "emit-gno":
		out, err := emitGno(f)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Print(out)
		os.Exit(0)
	case "emit-smt":
		fmt.Print(emitSMT(f))
		os.Exit(0)
	case "port-eval":
		if len(pos) < 2 {
			fmt.Fprintln(os.Stderr, "usage: aionc port-eval [--tol 1e-5] [--dep-cert c.json] [--json] [--py-arg arg] <file.ao> <ref.py>")
			os.Exit(2)
		}
		os.Exit(runPortEval(f, pos[1], pyArgs, tol, cSources, blas, target, asJSON))
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		os.Exit(2)
	}
}
