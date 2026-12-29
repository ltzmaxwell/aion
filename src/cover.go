package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Track 8a: Statement-line coverage instrumentation & reporting (`aionc test --cover` / `--cover-json`).
// Maps atomic hit counters back to canonical `.ao` (file, line) pairs, pre-registering all declared
// non-ghost package functions (including dead/unreachable functions so they report 0%) and merging
// monomorphized generic instantiations back onto their generic source lines.

type coverKey struct {
	file string
	line int
}

type coverPoint struct {
	ID   int
	File string
	Func string
	Line int
}

type coverCollector struct {
	points []coverPoint
	byKey  map[coverKey]int
	funcs  map[string]*FnDecl
}

func isSyntheticTestFile(path string) bool {
	base := filepath.Base(path)
	return base == "zz_test_harness.ao" || base == "aion_test_report.ao" || base == "aion_test_report.c"
}

func canonicalCoverFuncName(fn *FnDecl) string {
	if fn == nil {
		return ""
	}
	if fn.Template != nil && fn.Template.Name != "" {
		return fn.Template.Name
	}
	if fn.Name == ownMainName {
		return "main"
	}
	return fn.Name
}

func isCoverSkippedFn(fn *FnDecl) bool {
	if fn == nil || fn.Imported || fn.Ghost || fn.ExternABI != "" || fn.File == "" || isSyntheticTestFile(fn.File) {
		return true
	}
	if fn.Template != nil && fn.Template.Imported {
		return true
	}
	return false
}

func newCoverCollector(f *File) *coverCollector {
	cc := &coverCollector{
		byKey: map[coverKey]int{},
		funcs: map[string]*FnDecl{},
	}
	if f == nil {
		return cc
	}
	for _, fn := range f.Funcs {
		cc.funcs[fn.Name] = fn
	}
	hasNonTest := false
	for _, fn := range f.Funcs {
		if isCoverSkippedFn(fn) {
			continue
		}
		if !strings.HasSuffix(filepath.Base(fn.File), "_test.ao") {
			hasNonTest = true
			break
		}
	}
	for _, fn := range f.Funcs {
		if isCoverSkippedFn(fn) {
			continue
		}
		if hasNonTest && strings.HasSuffix(filepath.Base(fn.File), "_test.ao") {
			continue
		}
		if fn.Name == harnessMainName || (fn.Name == "main" && isSyntheticTestFile(fn.File)) {
			continue
		}
		fnName := canonicalCoverFuncName(fn)
		ghostVars := map[string]bool{}
		for _, p := range fn.Params {
			if p.Ghost {
				ghostVars[p.Name] = true
			}
		}
		cc.walkStmts(fn.File, fnName, fn.Body, ghostVars)
	}
	return cc
}

func (cc *coverCollector) add(file, fnName string, line int) int {
	if file == "" || line <= 0 {
		return -1
	}
	k := coverKey{file: file, line: line}
	if id, ok := cc.byKey[k]; ok {
		return id
	}
	id := len(cc.points)
	cc.byKey[k] = id
	cc.points = append(cc.points, coverPoint{
		ID:   id,
		File: file,
		Func: fnName,
		Line: line,
	})
	return id
}

func (cc *coverCollector) Lookup(file string, line int) (int, bool) {
	if cc == nil || file == "" || line <= 0 {
		return -1, false
	}
	id, ok := cc.byKey[coverKey{file: file, line: line}]
	return id, ok
}

func (cc *coverCollector) isSkippedStmt(st Stmt, ghostVars map[string]bool) bool {
	switch s := st.(type) {
	case *GhostBlockStmt:
		return true
	case *VarDeclStmt:
		if s.Ghost {
			ghostVars[s.Name] = true
			return true
		}
		return false
	case *AssignStmt:
		return ghostVars[s.Name]
	case *FieldAssignStmt:
		return ghostVars[s.Base]
	case *IndexAssignStmt:
		return ghostVars[s.Base]
	case *ExprStmt:
		if ce, ok := s.Expr.(*CallExpr); ok {
			if fn := cc.funcs[ce.Callee]; fn != nil && fn.Ghost {
				return true
			}
			return isProofStmtCall(ce.Callee)
		}
	}
	return false
}

func (cc *coverCollector) walkStmts(file, fnName string, stmts []Stmt, ghostVars map[string]bool) {
	walkClosureExpr := func(e Expr) {
		visitExpr(e, func(x Expr) {
			if fl, ok := x.(*FnLitExpr); ok {
				childGhost := map[string]bool{}
				for k, v := range ghostVars {
					childGhost[k] = v
				}
				for _, p := range fl.Params {
					if p.Ghost {
						childGhost[p.Name] = true
					}
				}
				cc.walkStmts(file, fnName, fl.Body, childGhost)
			}
		}, nil)
	}
	for _, st := range stmts {
		if st == nil || cc.isSkippedStmt(st, ghostVars) {
			continue
		}
		if sp := st.stmtSpan(); sp.Line > 0 {
			cc.add(file, fnName, sp.Line)
		}
		switch s := st.(type) {
		case *VarDeclStmt:
			walkClosureExpr(s.Init)
		case *MultiVarDeclStmt:
			walkClosureExpr(s.Init)
		case *AssignStmt:
			walkClosureExpr(s.Value)
		case *MultiAssignStmt:
			walkClosureExpr(s.Init)
		case *FieldAssignStmt:
			walkClosureExpr(s.Value)
		case *IndexAssignStmt:
			walkClosureExpr(s.Index)
			walkClosureExpr(s.Value)
		case *ExprStmt:
			walkClosureExpr(s.Expr)
		case *ReturnStmt:
			walkClosureExpr(s.Value)
			for _, v := range s.Values {
				walkClosureExpr(v)
			}
		case *IfStmt:
			walkClosureExpr(s.Cond)
			cc.walkStmts(file, fnName, s.Then, ghostVars)
			cc.walkStmts(file, fnName, s.Else, ghostVars)
		case *WhileStmt:
			walkClosureExpr(s.Cond)
			cc.walkStmts(file, fnName, s.Body, ghostVars)
		case *MatchStmt:
			walkClosureExpr(s.Expr)
			for _, arm := range s.Arms {
				cc.walkStmts(file, fnName, arm.Body, ghostVars)
			}
		case *SwitchStmt:
			walkClosureExpr(s.Expr)
			for _, sc := range s.Cases {
				cc.walkStmts(file, fnName, sc.Body, ghostVars)
			}
		case *RegionStmt:
			cc.walkStmts(file, fnName, s.Body, ghostVars)
		case *WithStmt:
			walkClosureExpr(s.Target)
			cc.walkStmts(file, fnName, s.Body, ghostVars)
		case *DeferStmt:
			if s.Stmt != nil {
				cc.walkStmts(file, fnName, []Stmt{s.Stmt}, ghostVars)
			}
		}
	}
}

func (cc *coverCollector) emitC(out *bytes.Buffer) {
	n := len(cc.points)
	arrLen := n
	if arrLen == 0 {
		arrLen = 1
	}
	fmt.Fprintf(out, "\n// --- Aion Statement Coverage Runtime (Track 8a) ---\n")
	fmt.Fprintf(out, "typedef struct { const char* file; const char* fn; int64_t line; } AionCoverMeta;\n")
	fmt.Fprintf(out, "static uint64_t aion_cover_hits[%d];\n", arrLen)
	fmt.Fprintf(out, "static const int64_t aion_cover_count = %d;\n", n)
	fmt.Fprintf(out, "static const AionCoverMeta aion_cover_meta[%d] = {\n", arrLen)
	if n == 0 {
		fmt.Fprintf(out, "    {\"\", \"\", 0}\n")
	} else {
		for _, p := range cc.points {
			fmt.Fprintf(out, "    {%s, %s, %dLL},\n", cStrLit(p.File), cStrLit(p.Func), p.Line)
		}
	}
	fmt.Fprintf(out, "};\n")
	fmt.Fprintf(out, `static pthread_mutex_t aion_cover_mu = PTHREAD_MUTEX_INITIALIZER;
static int aion_cover_flushed = 0;
static void aion_cover_flush(void) {
    pthread_mutex_lock(&aion_cover_mu);
    if (aion_cover_flushed) {
        pthread_mutex_unlock(&aion_cover_mu);
        return;
    }
    const char* path = getenv("AION_COVER_OUT");
    if (!path || !path[0]) {
        aion_cover_flushed = 1;
        pthread_mutex_unlock(&aion_cover_mu);
        return;
    }
    size_t plen = strlen(path);
    char* tmp = (char*)malloc(plen + 8U);
    const char* dst = tmp ? tmp : path;
    if (tmp) {
        memcpy(tmp, path, plen);
        memcpy(tmp + plen, ".tmp", 5U);
    }
    FILE* fp = fopen(dst, "w");
    if (fp) {
        for (int64_t i = 0; i < aion_cover_count; i++) {
            uint64_t hits = __atomic_load_n(&aion_cover_hits[i], __ATOMIC_RELAXED);
            fprintf(fp, "%%s\t%%s\t%%lld\t%%llu\n",
                aion_cover_meta[i].file, aion_cover_meta[i].fn,
                (long long)aion_cover_meta[i].line, (unsigned long long)hits);
        }
        fclose(fp);
        if (tmp) rename(tmp, path);
    }
    free(tmp);
    aion_cover_flushed = 1;
    pthread_mutex_unlock(&aion_cover_mu);
}
`)
}

// CoverLineHit represents one instrumented statement line.
type CoverLineHit struct {
	Line int    `json:"line"`
	Func string `json:"func"`
	Hits uint64 `json:"hits"`
}

// CoverFuncReport summarizes coverage for a single function.
type CoverFuncReport struct {
	File         string  `json:"file"`
	Func         string  `json:"func"`
	CoveredLines int     `json:"covered_lines"`
	TotalLines   int     `json:"total_lines"`
	Percent      float64 `json:"percent"`
}

// CoverFileReport summarizes coverage for a single `.ao` file.
type CoverFileReport struct {
	File         string         `json:"file"`
	CoveredLines int            `json:"covered_lines"`
	TotalLines   int            `json:"total_lines"`
	Percent      float64        `json:"percent"`
	Lines        []CoverLineHit `json:"lines"`
}

// CoverReport holds complete statement-line coverage for a tested package.
type CoverReport struct {
	CoveredLines int               `json:"covered_lines"`
	TotalLines   int               `json:"total_lines"`
	Percent      float64           `json:"percent"`
	Files        []CoverFileReport `json:"files"`
	Funcs        []CoverFuncReport `json:"funcs"`
}

func parseCoverTSV(path string, baseDir string) (*CoverReport, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	type fnKey struct{ file, fn string }
	fileMap := map[string]*CoverFileReport{}
	fnMap := map[fnKey]*CoverFuncReport{}
	rep := &CoverReport{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) != 4 {
			continue
		}
		filePath := parts[0]
		if baseDir != "" {
			if rel, rerr := filepath.Rel(baseDir, filePath); rerr == nil && !strings.HasPrefix(rel, "..") {
				filePath = rel
			}
		}
		fnName := parts[1]
		lineNum, err1 := strconv.Atoi(parts[2])
		hits, err2 := strconv.ParseUint(parts[3], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		fr := fileMap[filePath]
		if fr == nil {
			fr = &CoverFileReport{File: filePath}
			fileMap[filePath] = fr
		}
		fr.TotalLines++
		rep.TotalLines++
		if hits > 0 {
			fr.CoveredLines++
			rep.CoveredLines++
		}
		fr.Lines = append(fr.Lines, CoverLineHit{Line: lineNum, Func: fnName, Hits: hits})

		fk := fnKey{file: filePath, fn: fnName}
		fnr := fnMap[fk]
		if fnr == nil {
			fnr = &CoverFuncReport{File: filePath, Func: fnName}
			fnMap[fk] = fnr
		}
		fnr.TotalLines++
		if hits > 0 {
			fnr.CoveredLines++
		}
	}
	pct := func(cov, tot int) float64 {
		if tot == 0 {
			return 0.0
		}
		return float64(cov) * 100.0 / float64(tot)
	}
	rep.Percent = pct(rep.CoveredLines, rep.TotalLines)
	for _, fr := range fileMap {
		sort.Slice(fr.Lines, func(i, j int) bool { return fr.Lines[i].Line < fr.Lines[j].Line })
		fr.Percent = pct(fr.CoveredLines, fr.TotalLines)
		rep.Files = append(rep.Files, *fr)
	}
	sort.Slice(rep.Files, func(i, j int) bool { return rep.Files[i].File < rep.Files[j].File })
	for _, fnr := range fnMap {
		fnr.Percent = pct(fnr.CoveredLines, fnr.TotalLines)
		rep.Funcs = append(rep.Funcs, *fnr)
	}
	sort.Slice(rep.Funcs, func(i, j int) bool {
		if rep.Funcs[i].File != rep.Funcs[j].File {
			return rep.Funcs[i].File < rep.Funcs[j].File
		}
		return rep.Funcs[i].Func < rep.Funcs[j].Func
	})
	return rep, nil
}
