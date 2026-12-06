package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type portReport struct {
	Status        string   `json:"status"`
	ErrorCode     string   `json:"error_code,omitempty"`
	Message       string   `json:"message,omitempty"`
	Count         int      `json:"count,omitempty"`
	AionCount     int      `json:"aion_count,omitempty"`
	PyCount       int      `json:"py_count,omitempty"`
	MismatchIndex *int     `json:"mismatch_index,omitempty"`
	AionVal       *float64 `json:"aion_val,omitempty"`
	PyVal         *float64 `json:"py_val,omitempty"`
	MaxAbsDiff    float64  `json:"max_abs_diff"`
	Tol           float64  `json:"tol"`
	RCLeaks       int      `json:"rc_leaks"`
	AionMs        float64  `json:"aion_ms"`
	PyMs          float64  `json:"py_ms"`
}

func emitPortReport(r portReport, asJSON bool) {
	if asJSON {
		b, _ := json.Marshal(r)
		fmt.Println(string(b))
		return
	}
	if r.Status == "pass" {
		fmt.Printf("PASS count=%d max_abs_diff=%.6g tol=%.6g rc_leaks=%d aion=%.2fms py=%.2fms\n",
			r.Count, r.MaxAbsDiff, r.Tol, r.RCLeaks, r.AionMs, r.PyMs)
		return
	}
	fmt.Fprintf(os.Stderr, "FAIL %s: %s (max_abs_diff=%.6g tol=%.6g)\n", r.ErrorCode, r.Message, r.MaxAbsDiff, r.Tol)
}

func parseNums(out string) ([]float64, error) {
	fields := strings.Fields(out)
	vals := make([]float64, len(fields))
	for i, s := range fields {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("token %d (%q) is not numeric: %v", i, s, err)
		}
		vals[i] = v
	}
	return vals, nil
}

// runPortEval compiles and executes an Aion program alongside a Python reference
// script, checking numeric parity within tol and zero Perceus RC leaks.
func runPortEval(f *File, pyScript string, pyArgs []string, tol float64, cSources []string, blas bool, target string, asJSON bool) int {
	tmpDir, err := os.MkdirTemp("", "aion_port_eval_*")
	if err != nil {
		emitPortReport(portReport{Status: "fail", ErrorCode: "E400_PORT_INTERNAL", Message: err.Error(), Tol: tol}, asJSON)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	binPath := filepath.Join(tmpDir, "aion_port_bin")
	if err := buildNative(f, binPath, cSources, blas, target); err != nil {
		emitPortReport(portReport{Status: "fail", ErrorCode: "E400_PORT_BUILD", Message: err.Error(), Tol: tol}, asJSON)
		return 1
	}

	var aOut, aErr bytes.Buffer
	t0 := time.Now()
	aCmd := exec.Command(binPath)
	aCmd.Stdout = &aOut
	aCmd.Stderr = &aErr
	if err := aCmd.Run(); err != nil {
		msg := fmt.Sprintf("aion binary failed: %v (%s)", err, strings.TrimSpace(aErr.String()))
		emitPortReport(portReport{Status: "fail", ErrorCode: "E404_PORT_RUNTIME", Message: msg, Tol: tol}, asJSON)
		return 1
	}
	aionMs := float64(time.Since(t0).Microseconds()) / 1000.0

	rcLeaks := 0
	for _, line := range strings.Split(aErr.String(), "\n") {
		if strings.Contains(line, "leak") {
			rcLeaks++
		}
	}
	if rcLeaks > 0 {
		emitPortReport(portReport{
			Status:    "fail",
			ErrorCode: "E403_PORT_LEAK",
			Message:   strings.TrimSpace(aErr.String()),
			Tol:       tol,
			RCLeaks:   rcLeaks,
			AionMs:    aionMs,
		}, asJSON)
		return 1
	}

	var pOut, pErr bytes.Buffer
	pyCmdArgs := append([]string{pyScript}, pyArgs...)
	t1 := time.Now()
	pCmd := exec.Command("python3", pyCmdArgs...)
	pCmd.Stdout = &pOut
	pCmd.Stderr = &pErr
	if err := pCmd.Run(); err != nil {
		msg := fmt.Sprintf("python reference failed: %v (%s)", err, strings.TrimSpace(pErr.String()))
		emitPortReport(portReport{Status: "fail", ErrorCode: "E405_PORT_PY_ERROR", Message: msg, Tol: tol, AionMs: aionMs}, asJSON)
		return 1
	}
	pyMs := float64(time.Since(t1).Microseconds()) / 1000.0

	aVals, err := parseNums(aOut.String())
	if err != nil {
		emitPortReport(portReport{Status: "fail", ErrorCode: "E404_PORT_RUNTIME", Message: "aion stdout: " + err.Error(), Tol: tol, AionMs: aionMs, PyMs: pyMs}, asJSON)
		return 1
	}
	pVals, err := parseNums(pOut.String())
	if err != nil {
		emitPortReport(portReport{Status: "fail", ErrorCode: "E405_PORT_PY_ERROR", Message: "python stdout: " + err.Error(), Tol: tol, AionMs: aionMs, PyMs: pyMs}, asJSON)
		return 1
	}

	if len(aVals) != len(pVals) {
		emitPortReport(portReport{
			Status:    "fail",
			ErrorCode: "E402_PORT_COUNT_MISMATCH",
			Message:   fmt.Sprintf("aion emitted %d values, python emitted %d values", len(aVals), len(pVals)),
			AionCount: len(aVals),
			PyCount:   len(pVals),
			Tol:       tol,
			AionMs:    aionMs,
			PyMs:      pyMs,
		}, asJSON)
		return 1
	}

	maxDiff := 0.0
	mismatchIdx := -1
	for i := range aVals {
		diff := math.Abs(aVals[i] - pVals[i])
		if math.IsNaN(diff) || math.IsInf(diff, 0) {
			if mismatchIdx < 0 {
				mismatchIdx = i
			}
			maxDiff = math.Inf(1)
			continue
		}
		if diff > maxDiff {
			maxDiff = diff
		}
		if diff > tol && mismatchIdx < 0 {
			mismatchIdx = i
		}
	}

	if mismatchIdx >= 0 {
		av, pv := aVals[mismatchIdx], pVals[mismatchIdx]
		emitPortReport(portReport{
			Status:        "fail",
			ErrorCode:     "E401_PORT_MISMATCH",
			Message:       fmt.Sprintf("mismatch at index %d: aion=%.17g py=%.17g (diff=%.6g > tol=%.6g)", mismatchIdx, av, pv, math.Abs(av-pv), tol),
			Count:         len(aVals),
			MismatchIndex: &mismatchIdx,
			AionVal:       &av,
			PyVal:         &pv,
			MaxAbsDiff:    maxDiff,
			Tol:           tol,
			RCLeaks:       0,
			AionMs:        aionMs,
			PyMs:          pyMs,
		}, asJSON)
		return 1
	}

	emitPortReport(portReport{
		Status:     "pass",
		Count:      len(aVals),
		MaxAbsDiff: maxDiff,
		Tol:        tol,
		RCLeaks:    0,
		AionMs:     aionMs,
		PyMs:       pyMs,
	}, asJSON)
	return 0
}
