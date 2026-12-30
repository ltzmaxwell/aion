package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// stripDeclsCommentsStrings removes func declaration lines, line comments, and
// string literals so call-site checks cannot be fooled by declarations or prose.
func stripDeclsCommentsStrings(src string) string {
	var out strings.Builder
	for _, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "func ") {
			continue
		}
		var b strings.Builder
		for i := 0; i < len(line); {
			c := line[i]
			if c == '/' && i+1 < len(line) && line[i+1] == '/' {
				break
			}
			if c == '"' {
				i++
				for i < len(line) {
					if line[i] == '\\' && i+1 < len(line) {
						i += 2
						continue
					}
					if line[i] == '"' {
						i++
						break
					}
					i++
				}
				continue
			}
			if c == '`' {
				i++
				for i < len(line) && line[i] != '`' {
					i++
				}
				if i < len(line) {
					i++
				}
				continue
			}
			b.WriteByte(c)
			i++
		}
		out.WriteString(b.String())
		out.WriteByte('\n')
	}
	return out.String()
}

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
		callBody := stripDeclsCommentsStrings(string(testBytes))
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
			if !callRe.MatchString(callBody) {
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
	// 1. strings.Repeat / bytes.Repeat negative and huge-count panics in Go.
	for _, tc := range []struct {
		name string
		fn   func()
	}{
		{"strings.Repeat(-1)", func() { _ = strings.Repeat("ab", -1) }},
		{"bytes.Repeat(-1)", func() { _ = bytes.Repeat([]byte("ab"), -1) }},
		{"strings.Repeat(huge)", func() { _ = strings.Repeat("ab", math.MaxInt/2+1) }},
		{"bytes.Repeat(huge)", func() { _ = bytes.Repeat([]byte("ab"), math.MaxInt/2+1) }},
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

	// 2-8. url.Parse and url.ParseQuery claims.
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
	u, err = url.Parse("file:///home/adg/rabbits")
	if err != nil || u.String() != "file:///home/adg/rabbits" {
		t.Errorf("Go url.Parse file:///: str=%q err=%v", u.String(), err)
	}
	u, err = url.Parse("http://www.google.com/?")
	if err != nil || u.String() != "http://www.google.com/?" {
		t.Errorf("Go url.Parse bare ?: str=%q err=%v", u.String(), err)
	}
	q, err := url.ParseQuery("a=1&a=2")
	if err != nil || q.Get("a") != "1" {
		t.Errorf("Go url.ParseQuery repeated: got %q err=%v", q.Get("a"), err)
	}
	q2, err := url.ParseQuery("a=1&b=2;c=3")
	if err == nil || q2.Get("a") != "1" {
		t.Errorf("Go url.ParseQuery partial on bad pair: a=%q err=%v", q2.Get("a"), err)
	}

	// 9. strconv overflow claims (Atoi, ParseInt Max/Min, ParseFloat).
	iv, err := strconv.Atoi("9223372036854775808")
	if !errors.Is(err, strconv.ErrRange) || iv != math.MaxInt64 {
		t.Errorf("Go strconv.Atoi overflow: v=%d err=%v", iv, err)
	}
	iv2, err := strconv.ParseInt("-9223372036854775809", 10, 64)
	if !errors.Is(err, strconv.ErrRange) || iv2 != math.MinInt64 {
		t.Errorf("Go strconv.ParseInt min overflow: v=%d err=%v", iv2, err)
	}
	fv, err := strconv.ParseFloat("1e310", 64)
	if !errors.Is(err, strconv.ErrRange) || !math.IsInf(fv, 1) {
		t.Errorf("Go strconv.ParseFloat overflow: v=%v err=%v", fv, err)
	}

	// 10. encoding/json nesting depth (10000 allowed, 10001 rejected) & invalid UTF-8 -> U+FFFD.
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

	// 11. io.CopyN short source returns (3, io.EOF).
	n, err := io.CopyN(io.Discard, strings.NewReader("abc"), 10)
	if n != 3 || !errors.Is(err, io.EOF) {
		t.Errorf("Go io.CopyN short: n=%d err=%v", n, err)
	}

	// 12-14. bufio ReadString, Peek, NewWriterSize, Scanner claims.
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
	var b8 bytes.Buffer
	w8 := bufio.NewWriterSize(&b8, 8)
	_, _ = w8.WriteString("0123456789")
	if w8.Buffered() != 0 || b8.String() != "0123456789" {
		t.Errorf("Go bufio.NewWriterSize(8): buffered=%d out=%q", w8.Buffered(), b8.String())
	}
	var b16 bytes.Buffer
	w16 := bufio.NewWriterSize(&b16, 16)
	_, _ = w16.WriteString("0123456789abcdef")
	if w16.Buffered() != 16 || b16.String() != "" {
		t.Errorf("Go bufio.NewWriterSize(16): buffered=%d out=%q", w16.Buffered(), b16.String())
	}
	sc := bufio.NewScanner(strings.NewReader(strings.Repeat("a", 70000)))
	if sc.Scan() || !errors.Is(sc.Err(), bufio.ErrTooLong) {
		t.Errorf("Go bufio.Scanner > 64KB: err=%v", sc.Err())
	}
	// bufio.NewReaderSize(r, 8) uses minReadBufferSize=16 (not 4096) in Go.
	rdSmall := bufio.NewReaderSize(strings.NewReader("0123456789abcdefghij"), 8)
	_, _ = rdSmall.ReadByte()
	if rdSmall.Buffered() != 15 {
		t.Errorf("Go bufio.NewReaderSize(8): buffered=%d want 15", rdSmall.Buffered())
	}
	// bufio.Reader.ReadString on non-EOF error returns partial bytes + error in Go.
	errBoom := errors.New("boom")
	rdErr := bufio.NewReader(&errAfterReader{data: "abc", err: errBoom})
	gotLine, gotErr := rdErr.ReadString('\n')
	if gotLine != "abc" || !errors.Is(gotErr, errBoom) {
		t.Errorf("Go bufio.ReadString non-EOF err: line=%q err=%v", gotLine, gotErr)
	}
	// io.ReadAll and io.Copy succeed in Go after >100 empty (0, nil) reads (no limit).
	gotAll, errAll := io.ReadAll(&manyEmptyReader{empties: 105, data: "ok"})
	if errAll != nil || string(gotAll) != "ok" {
		t.Errorf("Go io.ReadAll >100 empties: got=%q err=%v", gotAll, errAll)
	}
	var dst bytes.Buffer
	gotCopy, errCopy := io.Copy(&dst, &manyEmptyReader{empties: 105, data: "ok"})
	if errCopy != nil || gotCopy != 2 || dst.String() != "ok" {
		t.Errorf("Go io.Copy >100 empties: n=%d dst=%q err=%v", gotCopy, dst.String(), errCopy)
	}
	// bufio.Reader.Read returns (0, nil) on a single empty read in Go.
	rdOneEmpty := bufio.NewReader(&manyEmptyReader{empties: 1, data: "x"})
	var oneBuf [4]byte
	if n, e := rdOneEmpty.Read(oneBuf[:]); n != 0 || e != nil {
		t.Errorf("Go bufio.Read single empty: n=%d err=%v want 0, nil", n, e)
	}
	// bufio.Scanner returns ErrBadReadCount and bufio.Reader panics when inner Reader claims n > len(p).
	scBadCount := bufio.NewScanner(&badCountReader{})
	if scBadCount.Scan() || !errors.Is(scBadCount.Err(), bufio.ErrBadReadCount) {
		t.Errorf("Go bufio.Scanner oversized read: err=%v want ErrBadReadCount", scBadCount.Err())
	}
	rdPanicked := false
	func() {
		defer func() {
			if recover() != nil {
				rdPanicked = true
			}
		}()
		_, _ = bufio.NewReader(&badCountReader{}).ReadString('\n')
	}()
	if !rdPanicked {
		t.Errorf("Go bufio.Reader oversized read: expected panic")
	}
	// bufio.NewReader(br) and bufio.NewWriter(bw) are idempotent in Go.
	br1 := bufio.NewReader(strings.NewReader("ab"))
	if bufio.NewReader(br1) != br1 {
		t.Errorf("Go bufio.NewReader(br) did not return same Reader")
	}
	bw1 := bufio.NewWriter(&bytes.Buffer{})
	if bufio.NewWriter(bw1) != bw1 {
		t.Errorf("Go bufio.NewWriter(bw) did not return same Writer")
	}
	// Large Write into empty default bufio.Writer writes directly with Buffered()==0 in Go (and returns 0, err on failure).
	var lgDst bytes.Buffer
	bwLg := bufio.NewWriter(&lgDst)
	if _, err := bwLg.Write(bytes.Repeat([]byte{'a'}, 10000)); err != nil || bwLg.Buffered() != 0 || lgDst.Len() != 10000 {
		t.Errorf("Go bufio.Writer 10000B Write: buf=%d dst=%d err=%v", bwLg.Buffered(), lgDst.Len(), err)
	}
	bwFail := bufio.NewWriter(&failWriter{err: errBoom})
	if n, err := bwFail.Write(bytes.Repeat([]byte{'a'}, 10000)); n != 0 || !errors.Is(err, errBoom) || bwFail.Buffered() != 0 {
		t.Errorf("Go bufio.Writer failed 10000B Write: n=%d buf=%d err=%v", n, bwFail.Buffered(), err)
	}
	// Large Read(10000) into empty default bufio.Reader bypasses buffer and returns 10000 bytes in Go.
	rdLg := bufio.NewReader(strings.NewReader(strings.Repeat("a", 10000)))
	lgBuf := make([]byte, 10000)
	if n, err := rdLg.Read(lgBuf); err != nil || n != 10000 {
		t.Errorf("Go bufio.Reader 10000B Read: n=%d err=%v", n, err)
	}
}

type failWriter struct{ err error }

func (w *failWriter) Write(p []byte) (int, error) { return 0, w.err }

type badCountReader struct{}

func (badCountReader) Read(p []byte) (int, error) { return len(p) + 1, nil }

type manyEmptyReader struct {
	empties int
	data    string
	done    bool
}

func (r *manyEmptyReader) Read(p []byte) (int, error) {
	if r.empties > 0 {
		r.empties--
		return 0, nil
	}
	if !r.done {
		r.done = true
		return copy(p, r.data), nil
	}
	return 0, io.EOF
}

type errAfterReader struct {
	data string
	sent bool
	err  error
}

func (r *errAfterReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		n := copy(p, r.data)
		return n, nil
	}
	return 0, r.err
}

// TestGoPortInventoryCoversAllGoTests verifies docs/GO_PORT_TESTS_INVENTORY.md
// integrity on every Go version (format, 620 rows across 33 files, concrete
// reasons, and adapted rows referencing real exports called in go_port_test.ao),
// and cross-checks GOROOT/src when running on Go 1.26.5 (or AION_CHECK_GOROOT=1).
func TestGoPortInventoryCoversAllGoTests(t *testing.T) {
	t.Parallel()
	// Load ledger exports per package so adapted rows are verified against real calls.
	ledgerRaw, err := os.ReadFile("../docs/GO_PORT_LEDGER.md")
	if err != nil {
		t.Fatal(err)
	}
	reTick := regexp.MustCompile("`([A-Za-z0-9_]+)`")
	ledgerExports := map[string]map[string]bool{}
	for _, line := range strings.Split(string(ledgerRaw), "\n") {
		if !strings.HasPrefix(line, "| `std/") {
			continue
		}
		cols := strings.Split(line, "|")
		if len(cols) < 6 {
			continue
		}
		pkg := strings.Trim(strings.TrimSpace(cols[1]), "`")
		m := map[string]bool{}
		for _, sm := range reTick.FindAllStringSubmatch(cols[3], -1) {
			m[sm[1]] = true
		}
		ledgerExports[pkg] = m
	}

	raw, err := os.ReadFile("../docs/GO_PORT_TESTS_INVENTORY.md")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	filesSeen := map[string]bool{}
	totalRows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "| `std/") {
			continue
		}
		cols := strings.Split(line, "|")
		if len(cols) < 6 {
			t.Fatalf("malformed inventory row: %s", line)
		}
		pkg := strings.Trim(strings.TrimSpace(cols[1]), "`")
		goFile := strings.Trim(strings.TrimSpace(cols[2]), "`")
		fn := strings.Trim(strings.TrimSpace(cols[3]), "`")
		status := strings.Trim(strings.TrimSpace(cols[4]), "`")
		reason := strings.TrimSpace(cols[5])
		key := goFile + ":" + fn
		if listed[key] {
			t.Errorf("duplicate inventory entry: %s", key)
		}
		listed[key] = true
		filesSeen[goFile] = true
		totalRows++
		if status != "adapted" && status != "deferred" && status != "skipped" {
			t.Errorf("invalid status %q for %s", status, key)
		}
		if reason == "" || strings.Contains(reason, "Phase 3 missing API or Go-internal helper test") {
			t.Errorf("vague or empty reason for %s: %q", key, reason)
		}
		if status == "adapted" {
			exports := ledgerExports[pkg]
			refs := reTick.FindAllStringSubmatch(reason, -1)
			matched := false
			for _, r := range refs {
				if exports[r[1]] {
					matched = true
					break
				}
			}
			if !matched {
				t.Errorf("adapted row %s (%s) must name at least one called export from docs/GO_PORT_LEDGER.md, got reason: %q", key, pkg, reason)
			}
		}
	}
	goFiles := []string{
		"strings/strings_test.go",
		"internal/strconv/atob_test.go", "internal/strconv/atoi_test.go", "internal/strconv/itoa_test.go",
		"internal/strconv/atof_test.go", "internal/strconv/ftoa_test.go", "strconv/quote_test.go",
		"unicode/utf8/utf8_test.go",
		"unicode/digit_test.go", "unicode/letter_test.go", "unicode/graphic_test.go",
		"path/path_test.go", "path/match_test.go",
		"sort/sort_test.go", "sort/search_test.go",
		"slices/slices_test.go", "slices/sort_test.go",
		"maps/maps_test.go",
		"bytes/bytes_test.go", "bytes/buffer_test.go", "bytes/compare_test.go",
		"encoding/base64/base64_test.go",
		"encoding/hex/hex_test.go",
		"net/url/url_test.go",
		"math/all_test.go",
		"io/io_test.go", "io/multi_test.go",
		"bufio/bufio_test.go", "bufio/scan_test.go",
		"regexp/all_test.go", "regexp/find_test.go",
		"encoding/json/scanner_test.go", "encoding/json/decode_test.go",
	}
	if totalRows != 620 {
		t.Errorf("expected 620 inventory rows across 33 Go 1.26.5 files, got %d", totalRows)
	}
	for _, gf := range goFiles {
		if !filesSeen["src/"+gf] {
			t.Errorf("expected Go file src/%s in docs/GO_PORT_TESTS_INVENTORY.md", gf)
		}
	}
	keys := make([]string, 0, len(listed))
	for k := range listed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	sum := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	const wantGo1265KeysSHA256 = "dcdf513ad28ed85a23a2918f90324a825718a23c105c5f822abf5804f97830cf"
	if got := hex.EncodeToString(sum[:]); got != wantGo1265KeysSHA256 {
		t.Errorf("inventory key set SHA-256 mismatch: got %s want %s", got, wantGo1265KeysSHA256)
	}
	if runtime.Version() != "go1.26.5" && os.Getenv("AION_CHECK_GOROOT") != "1" {
		t.Logf("skipping live GOROOT/src scan on %s (inventory targets go1.26.5; SHA-256 checked)", runtime.Version())
		return
	}
	reTest := regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]+)\(`)
	missing := 0
	found := map[string]bool{}
	for _, gf := range goFiles {
		b, rerr := os.ReadFile(filepath.Join(runtime.GOROOT(), "src", filepath.FromSlash(gf)))
		if rerr != nil {
			t.Fatalf("read Go stdlib test %s: %v", gf, rerr)
		}
		for _, m := range reTest.FindAllStringSubmatch(string(b), -1) {
			key := "src/" + gf + ":" + m[1]
			found[key] = true
			if !listed[key] {
				if missing < 10 {
					t.Errorf("unlisted Go test in docs/GO_PORT_TESTS_INVENTORY.md: %s", key)
				}
				missing++
			}
		}
	}
	for key := range listed {
		if !found[key] {
			t.Errorf("extra test in docs/GO_PORT_TESTS_INVENTORY.md not in Go 1.26.5: %s", key)
		}
	}
	if missing > 0 {
		t.Fatalf("%d Go Test* functions missing from docs/GO_PORT_TESTS_INVENTORY.md", missing)
	}
}
