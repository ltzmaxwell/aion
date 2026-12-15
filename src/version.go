package main

import (
	"encoding/json"
	"fmt"
	"runtime"
)

// Build metadata injected via -ldflags in src/Makefile and release workflows.
var (
	aionVersion   = "v0.9.0-dev"
	aionGitCommit = "dev"
	aionBuildDate = "unknown"
)

type versionInfo struct {
	Version   string `json:"version"`
	Spec      string `json:"spec"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
	GoVersion string `json:"go_version"`
	Platform  string `json:"platform"`
	Prover    string `json:"prover"`
	Z3Path    string `json:"z3_path,omitempty"`
}

func runVersionCLI(args []string) int {
	asJSON := false
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		}
	}
	info := versionInfo{
		Version:   aionVersion,
		Spec:      "v0.8-core",
		Commit:    aionGitCommit,
		BuildDate: aionBuildDate,
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
		Prover:    proverID,
		Z3Path:    findZ3Binary(),
	}
	if asJSON {
		b, _ := json.MarshalIndent(info, "", "  ")
		fmt.Println(string(b))
		return 0
	}
	fmt.Printf("aionc %s (spec %s, commit %s, built %s, %s, %s)\n",
		info.Version, info.Spec, info.Commit, info.BuildDate, info.GoVersion, info.Platform)
	return 0
}
