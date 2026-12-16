package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	AionVal       *portNum `json:"aion_val,omitempty"`
	PyVal         *portNum `json:"py_val,omitempty"`
	MaxAbsDiff    portNum  `json:"max_abs_diff"`
	Tol           float64  `json:"tol"`
	RCLeaks       int      `json:"rc_leaks"`
	AionMs        float64  `json:"aion_ms"`
	PyMs          float64  `json:"py_ms"`
}

// portNum is a printed number. Whole numbers are kept exactly: a float64 cannot tell 2^53 from 2^53+1.
type portNum struct {
	f     float64
	whole *big.Int // nil unless the number was written as plain digits
}

// MarshalJSON writes NaN and infinities as strings, because JSON has no number for them.
func (n portNum) MarshalJSON() ([]byte, error) {
	switch {
	case n.whole != nil:
		return []byte(n.whole.String()), nil
	case math.IsNaN(n.f):
		return []byte(`"NaN"`), nil
	case math.IsInf(n.f, 1):
		return []byte(`"Infinity"`), nil
	case math.IsInf(n.f, -1):
		return []byte(`"-Infinity"`), nil
	}
	return json.Marshal(n.f)
}

func (n portNum) String() string {
	if n.whole != nil {
		return n.whole.String()
	}
	return fmt.Sprintf("%.17g", n.f)
}

// absDiff is |a-b|, and whether it is within tol. Whole numbers are compared without rounding.
func (a portNum) absDiff(b portNum, tol float64) (portNum, bool) {
	if a.whole != nil && b.whole != nil {
		d := new(big.Int).Sub(a.whole, b.whole)
		d.Abs(d)
		f, _ := new(big.Float).SetInt(d).Float64()
		return portNum{f: f, whole: d}, new(big.Rat).SetInt(d).Cmp(new(big.Rat).SetFloat64(tol)) <= 0
	}
	d := math.Abs(a.f - b.f)
	if math.IsNaN(d) {
		return portNum{f: math.Inf(1)}, false
	}
	return portNum{f: d}, !math.IsInf(d, 0) && d <= tol
}

func emitPortReport(r portReport, asJSON bool) {
	if asJSON {
		b, err := json.Marshal(r)
		if err != nil {
			b = []byte(`{"status":"fail","error_code":"E400_PORT_INTERNAL"}`)
		}
		fmt.Println(string(b))
		return
	}
	if r.Status == "pass" {
		fmt.Printf("PASS count=%d max_abs_diff=%.6g tol=%.6g rc_leaks=%d aion=%.2fms py=%.2fms\n",
			r.Count, r.MaxAbsDiff.f, r.Tol, r.RCLeaks, r.AionMs, r.PyMs)
		return
	}
	fmt.Fprintf(os.Stderr, "FAIL %s: %s (max_abs_diff=%.6g tol=%.6g)\n", r.ErrorCode, r.Message, r.MaxAbsDiff.f, r.Tol)
}

var plainDigits = regexp.MustCompile(`^([+-]?[0-9]+)(\.0*)?$`)

func parseNums(out string) ([]portNum, error) {
	fields := strings.Fields(out)
	vals := make([]portNum, len(fields))
	for i, s := range fields {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("token %d (%q) is not numeric: %v", i, s, err)
		}
		vals[i].f = v
		if m := plainDigits.FindStringSubmatch(s); m != nil {
			vals[i].whole, _ = new(big.Int).SetString(m[1], 10)
		}
	}
	return vals, nil
}

// runPortEval compiles and executes an Aion program alongside a Python reference
// script, checking numeric parity within tol and zero Perceus RC leaks.
func runPortEval(f *File, pyScript string, pyArgs []string, tol float64, cSources []string, asJSON bool) int {
	if math.IsNaN(tol) || math.IsInf(tol, 0) || tol < 0 {
		emitPortReport(portReport{Status: "fail", ErrorCode: "E406_PORT_TOLERANCE",
			Message: fmt.Sprintf("the tolerance must be a number that is 0 or more, not %v", tol)}, asJSON)
		return 2
	}
	tmpDir, err := os.MkdirTemp("", "aion_port_eval_*")
	if err != nil {
		emitPortReport(portReport{Status: "fail", ErrorCode: "E400_PORT_INTERNAL", Message: err.Error(), Tol: tol}, asJSON)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	binPath := filepath.Join(tmpDir, "aion_port_bin")
	if err := buildNative(f, binPath, cSources); err != nil {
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

	if len(aVals) == 0 {
		emitPortReport(portReport{Status: "fail", ErrorCode: "E402_PORT_COUNT_MISMATCH", Tol: tol, AionMs: aionMs, PyMs: pyMs,
			Message: "neither program printed a number, so nothing was compared"}, asJSON)
		return 1
	}

	var maxDiff portNum
	mismatchIdx := -1
	for i := range aVals {
		diff, ok := aVals[i].absDiff(pVals[i], tol)
		if diff.f > maxDiff.f || i == 0 {
			maxDiff = diff
		}
		if !ok && mismatchIdx < 0 {
			mismatchIdx = i
		}
	}

	if mismatchIdx >= 0 {
		av, pv := aVals[mismatchIdx], pVals[mismatchIdx]
		diff, _ := av.absDiff(pv, tol)
		emitPortReport(portReport{
			Status:        "fail",
			ErrorCode:     "E401_PORT_MISMATCH",
			Message:       fmt.Sprintf("mismatch at index %d: aion=%s py=%s (diff=%.6g > tol=%.6g)", mismatchIdx, av, pv, diff.f, tol),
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
