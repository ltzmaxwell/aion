package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

func runFmtCLI(args []string) int {
	writeBack := false
	checkOnly := false
	listDiff := false
	asJSON := false
	var targets []string
	for _, a := range args {
		switch a {
		case "-w", "--write":
			writeBack = true
		case "--check", "-l":
			checkOnly = true
		case "-d", "--diff":
			listDiff = true
		case "--json":
			asJSON = true
		case "-h", "--help":
			fmt.Fprintln(os.Stdout, "usage: aionc fmt [-w|--write] [--check] [-d|--diff] <file.ao|dir... | ->")
			return 0
		default:
			if strings.HasPrefix(a, "-") && a != "-" {
				fmt.Fprintf(os.Stderr, "aionc fmt: unknown flag %q\n", a)
				return 2
			}
			targets = append(targets, a)
		}
	}
	if len(targets) == 0 {
		fmt.Fprintln(os.Stderr, "usage: aionc fmt [-w|--write] [--check] [-d|--diff] <file.ao|dir... | ->")
		return 2
	}

	// Single stdin mode: `aionc fmt -`
	if len(targets) == 1 && targets[0] == "-" {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		formatted, diag := formatAionSource("<stdin>", string(raw))
		if diag != nil {
			printDiagnostic(*diag, asJSON)
			return 1
		}
		if checkOnly {
			if formatted != string(raw) {
				fmt.Fprintln(os.Stderr, "<stdin>")
				return 1
			}
			return 0
		}
		fmt.Print(formatted)
		return 0
	}

	files, err := collectFmtFiles(targets)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "aionc fmt: no .ao files found")
		return 2
	}

	unformatted := 0
	for _, path := range files {
		rawBytes, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		raw := string(rawBytes)
		formatted, diag := formatAionSource(path, raw)
		if diag != nil {
			printDiagnostic(*diag, asJSON)
			return 1
		}
		changed := formatted != raw
		if checkOnly {
			if changed {
				fmt.Println(path)
				unformatted++
			}
			continue
		}
		if listDiff {
			if changed {
				fmt.Printf("--- %s (original)\n+++ %s (formatted)\n", path, path)
				origL := strings.Split(raw, "\n")
				fmtL := strings.Split(formatted, "\n")
				maxL := len(origL)
				if len(fmtL) > maxL {
					maxL = len(fmtL)
				}
				for i := 0; i < maxL; i++ {
					var o, n string
					if i < len(origL) {
						o = origL[i]
					}
					if i < len(fmtL) {
						n = fmtL[i]
					}
					if o != n {
						fmt.Printf("L%d - %s\nL%d + %s\n", i+1, o, i+1, n)
					}
				}
			}
			continue
		}
		if writeBack {
			if changed {
				if err := os.WriteFile(path, []byte(formatted), 0o644); err != nil {
					fmt.Fprintln(os.Stderr, err)
					return 2
				}
			}
			continue
		}
		fmt.Print(formatted)
	}
	if checkOnly && unformatted > 0 {
		return 1
	}
	return 0
}
