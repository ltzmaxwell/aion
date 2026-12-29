package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestGoPortLedgerMatchesCode verifies every function listed in docs/GO_PORT_LEDGER.md
// as ported is actually exported by that stdlib package and called in its go_port_test.ao.
func TestGoPortLedgerMatchesCode(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../docs/GO_PORT_LEDGER.md")
	if err != nil {
		t.Fatal(err)
	}
	reFunc := regexp.MustCompile(`(?m)^func\s+(?:\([^)]+\)\s+)?([A-Z][A-Za-z0-9_]*)\b`)
	reTick := regexp.MustCompile("`([A-Z][A-Za-z0-9_]*)`")
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "| `std/") {
			continue
		}
		cols := strings.Split(line, "|")
		if len(cols) < 6 {
			t.Fatalf("malformed ledger row: %s", line)
		}
		pkg := strings.Trim(strings.TrimSpace(cols[1]), "`")
		rel := strings.TrimPrefix(pkg, "std/")
		dir := filepath.Join("stdlib", filepath.FromSlash(rel))
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		exports := map[string]bool{}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".ao") && !strings.HasSuffix(e.Name(), "_test.ao") {
				b, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
				if rerr != nil {
					t.Fatal(rerr)
				}
				for _, m := range reFunc.FindAllStringSubmatch(string(b), -1) {
					exports[m[1]] = true
				}
			}
		}
		testBytes, err := os.ReadFile(filepath.Join(dir, "go_port_test.ao"))
		if err != nil {
			t.Fatalf("read %s/go_port_test.ao: %v", dir, err)
		}
		testSrc := string(testBytes)
		names := reTick.FindAllStringSubmatch(cols[3], -1)
		if len(names) == 0 {
			t.Fatalf("ledger row %s lists no ported functions", pkg)
		}
		for _, m := range names {
			fn := m[1]
			if !exports[fn] {
				t.Errorf("ledger %s lists %q which is not an exported function in %s", pkg, fn, dir)
			}
			callRe := regexp.MustCompile(`\b` + regexp.QuoteMeta(fn) + `(?:\[[^\]]+\])?\s*\(`)
			if !callRe.MatchString(testSrc) {
				t.Errorf("ledger %s lists %q which is not called in %s/go_port_test.ao", pkg, fn, dir)
			}
		}
		rows++
	}
	if rows != 17 {
		t.Fatalf("expected 17 Phase 2 rows in docs/GO_PORT_LEDGER.md, found %d", rows)
	}
}

// TestStdlibDifferencesGoSide checks every Go-column claim in the Standard library
// differences table of docs/DIFFERENCES_FROM_GO.md against live Go stdlib behavior.
func TestStdlibDifferencesGoSide(t *testing.T) {
	t.Parallel()
	// 1. strings.Repeat / bytes.Repeat negative count panics in Go.
	for _, tc := range []struct {
		name string
		fn   func()
	}{
		{"strings.Repeat(-1)", func() { _ = strings.Repeat("ab", -1) }},
		{"bytes.Repeat(-1)", func() { _ = bytes.Repeat([]byte("ab"), -1) }},
	} {
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			tc.fn()
		}()
		if !panicked {
			t.Errorf("Go %s did not panic", tc.name)
		}
	}

	// 2-7. url.Parse and url.ParseQuery claims.
	u, err := url.Parse("http://[::1]:8080/a")
	if err != nil || u.Host != "[::1]:8080" {
		t.Errorf("Go url.Parse ipv6: host=%q err=%v", u.Host, err)
	}
	u, err = url.Parse("http://a%40b@h/")
	if err != nil || u.User.Username() != "a@b" {
		t.Errorf("Go url.Parse user: user=%q err=%v", u.User.Username(), err)
	}
	u, err = url.Parse("mailto:x@y")
	if err != nil || u.Opaque != "x@y" || u.Path != "" {
		t.Errorf("Go url.Parse opaque: opaque=%q path=%q err=%v", u.Opaque, u.Path, err)
	}
	u, err = url.Parse("http://host:99999/")
	if err != nil || u.Port() != "99999" {
		t.Errorf("Go url.Parse port 99999: port=%q err=%v", u.Port(), err)
	}
	u, err = url.Parse("http://[fe80::1%25eth0]:80/")
	if err != nil || u.Hostname() != "fe80::1%eth0" || u.Host != "[fe80::1%eth0]:80" {
		t.Errorf("Go url.Parse ipv6 zone: host=%q hostname=%q err=%v", u.Host, u.Hostname(), err)
	}
	u, err = url.Parse("///evil.com/")
	if err != nil || u.String() != "///evil.com/" {
		t.Errorf("Go url.Parse ///: str=%q err=%v", u.String(), err)
	}
	q, err := url.ParseQuery("a=1&a=2")
	if err != nil || q.Get("a") != "1" {
		t.Errorf("Go url.ParseQuery repeated: got %q err=%v", q.Get("a"), err)
	}

	// 8. strconv overflow claims.
	iv, err := strconv.Atoi("9223372036854775808")
	if !errors.Is(err, strconv.ErrRange) || iv != math.MaxInt64 {
		t.Errorf("Go strconv.Atoi overflow: v=%d err=%v", iv, err)
	}
	fv, err := strconv.ParseFloat("1e310", 64)
	if !errors.Is(err, strconv.ErrRange) || !math.IsInf(fv, 1) {
		t.Errorf("Go strconv.ParseFloat overflow: v=%v err=%v", fv, err)
	}

	// 9. encoding/json nesting depth (10000 allowed, 10001 rejected) & invalid UTF-8 -> U+FFFD.
	okJSON := strings.Repeat("[", 10000) + strings.Repeat("]", 10000)
	if !json.Valid([]byte(okJSON)) {
		t.Error("Go json.Valid rejected depth 10000")
	}
	if json.Valid([]byte("[" + okJSON + "]")) {
		t.Error("Go json.Valid accepted depth 10001")
	}
	var js string
	if err := json.Unmarshal([]byte{'"', 0xFF, '"'}, &js); err != nil || js != "\uFFFD" {
		t.Errorf("Go json invalid UTF-8: got %q err=%v", js, err)
	}

	// 10. io.CopyN short source returns (3, io.EOF).
	n, err := io.CopyN(io.Discard, strings.NewReader("abc"), 10)
	if n != 3 || !errors.Is(err, io.EOF) {
		t.Errorf("Go io.CopyN short: n=%d err=%v", n, err)
	}

	// 11-13. bufio ReadString, Peek, Scanner claims.
	rd := bufio.NewReader(strings.NewReader("gamma"))
	line, err := rd.ReadString('\n')
	if line != "gamma" || !errors.Is(err, io.EOF) {
		t.Errorf("Go bufio.ReadString EOF: line=%q err=%v", line, err)
	}
	rd2 := bufio.NewReaderSize(strings.NewReader("hi"), 16)
	p, err := rd2.Peek(10)
	if string(p) != "hi" || !errors.Is(err, io.EOF) {
		t.Errorf("Go bufio.Peek past EOF: p=%q err=%v", p, err)
	}
	if _, err := rd2.Peek(-1); !errors.Is(err, bufio.ErrNegativeCount) {
		t.Errorf("Go bufio.Peek(-1): err=%v", err)
	}
	rd3 := bufio.NewReaderSize(strings.NewReader(strings.Repeat("a", 32)), 16)
	if _, err := rd3.Peek(20); !errors.Is(err, bufio.ErrBufferFull) {
		t.Errorf("Go bufio.Peek > buf: err=%v", err)
	}
	sc := bufio.NewScanner(strings.NewReader(strings.Repeat("a", 70000)))
	if sc.Scan() || !errors.Is(sc.Err(), bufio.ErrTooLong) {
		t.Errorf("Go bufio.Scanner > 64KB: err=%v", sc.Err())
	}
}
