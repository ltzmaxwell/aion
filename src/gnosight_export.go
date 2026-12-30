package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"aionc/internal/cert"
)

func exportGnoSightCert(c Cert, opts GnoSightExportOpts) (*GnoSightCert, error) {
	if opts.ProverVersion == "" {
		opts.ProverVersion = aionVersion
	}
	if opts.ProverCommit == "" {
		opts.ProverCommit = aionGitCommit
	}
	return cert.ExportGnoSight(c, opts)
}

func runCertExportGnoSightCLI(args []string) int {
	var opts GnoSightExportOpts
	outPath := ""
	certPath := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--pkg-path":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing value for --pkg-path")
				return 2
			}
			i++
			opts.PkgPath = args[i]
		case "--scope":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing value for --scope")
				return 2
			}
			i++
			opts.Scope = args[i]
		case "--pubkey":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing value for --pubkey")
				return 2
			}
			i++
			opts.PubKeyPath = args[i]
		case "--allow-unsigned":
			opts.AllowUnsigned = true
		case "-o", "--out":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing value for -o")
				return 2
			}
			i++
			outPath = args[i]
		case "-h", "--help":
			fmt.Println("usage: aionc cert export-gnosight [--pkg-path <path>] [--scope package|excerpt] [--pubkey <pub>] [--allow-unsigned] [-o <out.json>] <cert.json>")
			return 0
		default:
			if strings.HasPrefix(args[i], "-") {
				fmt.Fprintf(os.Stderr, "unknown cert export-gnosight flag %q\n", args[i])
				return 2
			}
			if certPath == "" {
				certPath = args[i]
			}
		}
	}
	if certPath == "" {
		fmt.Fprintln(os.Stderr, "usage: aionc cert export-gnosight [--pkg-path <path>] [--scope package|excerpt] [--pubkey <pub>] [--allow-unsigned] [-o <out.json>] <cert.json>")
		return 2
	}
	raw, err := os.ReadFile(certPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var c Cert
	if err := decodeStrictJSON(raw, &c); err != nil {
		fmt.Fprintf(os.Stderr, "E304_CERT_INVALID: %v\n", err)
		return 1
	}
	gs, err := exportGnoSightCert(c, opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	b, _ := json.MarshalIndent(gs, "", "  ")
	b = append(b, '\n')
	if outPath != "" {
		if err := writeFileAtomic(outPath, b, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Printf("exported GnoSight aion/cert/v1 (%s) -> %s\n", gs.Result.Verdict, outPath)
		return 0
	}
	_, _ = os.Stdout.Write(b)
	return 0
}
