package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTypedChanSelectAndMutexEndToEnd(t *testing.T) {
	src := `package main

type PeerMsg struct {
	peer    str
	height  i64
	payload []u8
}

type ConsensusState struct {
	height    i64
	votes     i64
	last_peer str
}

func record_vote_early(m Mutex[ConsensusState], peer str, h i64) i64 {
	with mut st := m {
		st.votes = st.votes + 1
		if h > st.height {
			st.height = h
		}
		st.last_peer = peer
		return st.votes
	}
	return 0
}

func main() i64 {
	ch_msgs := make(Chan[PeerMsg], 8)
	ch_ticks := make(Chan[i64], 2)
	state := make(Mutex[ConsensusState], ConsensusState{height: 1, votes: 0, last_peer: "init"})

	// Test non-blocking try_send fullness + try_recv
	assert(chan_try_send(ch_ticks, 10) == 1)
	assert(chan_try_send(ch_ticks, 20) == 1)
	assert(chan_try_send(ch_ticks, 30) == 0)
	t0, ok0 := chan_try_recv(ch_ticks)
	assert(ok0 && t0 == 10)
	t1, ok1 := chan_try_recv(ch_ticks)
	assert(ok1 && t1 == 20)
	_, ok_empty := chan_try_recv(ch_ticks)
	assert(!ok_empty)

	// Test chan_recv_timeout returns ok=false on empty channel
	_, ok_to := chan_recv_timeout(ch_ticks, 15)
	assert(!ok_to)

	// Test chan_select timeout returns -1 when no channel ready
	sel_to := chan_select(15, ch_msgs, ch_ticks)
	assert(sel_to == -1)

	// Spawn 4 concurrent workers sending typed structs (with RC str + []u8) & mutating Mutex[ConsensusState]
	w1 := thread_spawn(func() i64 {
		_ = record_vote_early(state, "val1", 10)
		_ = chan_send(ch_msgs, PeerMsg{peer: "val1", height: 10, payload: str_to_bytes("prevote-1")})
		return 1
	})
	w2 := thread_spawn(func() i64 {
		_ = record_vote_early(state, "val2", 12)
		_ = chan_send(ch_msgs, PeerMsg{peer: "val2", height: 12, payload: str_to_bytes("prevote-2")})
		return 2
	})
	w3 := thread_spawn(func() i64 {
		_ = record_vote_early(state, "val3", 11)
		_ = chan_send(ch_msgs, PeerMsg{peer: "val3", height: 11, payload: str_to_bytes("prevote-3")})
		return 3
	})
	w4 := thread_spawn(func() i64 {
		_ = sleep_ms(10)
		_ = chan_send(ch_ticks, 99)
		return 4
	})

	var msg_count i64 = 0
	var height_sum i64 = 0
	var tick_sum i64 = 0
	for msg_count < 3 || tick_sum == 0 {
		idx := chan_select(2000, ch_msgs, ch_ticks)
		assert(idx == 0 || idx == 1)
		if idx == 0 {
			m, ok := chan_try_recv(ch_msgs)
			if ok {
				msg_count = msg_count + 1
				height_sum = height_sum + m.height
				assert(len(m.payload) == 9)
			}
		} else {
			tv, ok := chan_try_recv(ch_ticks)
			if ok {
				tick_sum = tick_sum + tv
			}
		}
	}

	assert(thread_join(w1) == 1)
	assert(thread_join(w2) == 2)
	assert(thread_join(w3) == 3)
	assert(thread_join(w4) == 4)
	assert(msg_count == 3)
	assert(height_sum == 33)
	assert(tick_sum == 99)

	// Verify Mutex state via mutex_get and mutex_set
	snap := mutex_get(state)
	assert(snap.votes == 3)
	assert(snap.height == 12)
	_ = mutex_set(state, ConsensusState{height: 42, votes: 7, last_peer: "final"})
	snap2 := mutex_get(state)
	assert(snap2.height == 42 && snap2.votes == 7 && snap2.last_peer == "final")

	// Close channel and verify recv returns ok=false
	_ = chan_close(ch_msgs)
	assert(chan_send(ch_msgs, PeerMsg{peer: "late", height: 1, payload: str_to_bytes("x")}) == -1)
	_, ok_closed := chan_recv(ch_msgs)
	assert(!ok_closed)

	print_str("CONCURRENCY_OK\n")
	return 0
}
`
	f, diag := parseFile("test_concurrency.ao", src)
	if diag != nil {
		t.Fatalf("parseFile failed: %s", diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile failed: %s (%s)", diag.ErrorCode, diag.Message)
	}
	csrc, err := genC(f)
	if err != nil {
		t.Fatalf("genC failed: %v", err)
	}
	if strings.Contains(csrc, "#define AION_SINGLE_THREADED 1") {
		t.Fatalf("expected atomic RC (no AION_SINGLE_THREADED) when Chan/Mutex/thread_spawn are used")
	}
	tmpBin := filepath.Join(t.TempDir(), "conc_test")
	if err := buildNative(f, tmpBin, nil); err != nil {
		t.Fatalf("buildNative failed: %v", err)
	}
	out, err := exec.Command(tmpBin).CombinedOutput()
	if err != nil {
		t.Fatalf("binary failed (%v):\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "CONCURRENCY_OK") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}

func TestThreadUnsafeCaptureRejected(t *testing.T) {
	src := `package main
func main() i64 {
	var x i64 = 0
	t := thread_spawn(func() i64 {
		x = x + 1
		return x
	})
	return thread_join(t)
}
`
	f, diag := parseFile("test_race.ao", src)
	if diag != nil {
		t.Fatalf("parseFile failed: %s", diag.Message)
	}
	diag = checkFile(f)
	if diag == nil || diag.ErrorCode != "E112_THREAD_UNSAFE_CAPTURE" {
		t.Fatalf("expected E112_THREAD_UNSAFE_CAPTURE, got: %#v", diag)
	}
}

func TestMutexSelfDeadlockRejected(t *testing.T) {
	src := `package main
func main() i64 {
	m := make(Mutex[i64], 10)
	with mut a := m {
		with mut b := m {
			a = b + 1
		}
	}
	return 0
}
`
	f, diag := parseFile("test_deadlock.ao", src)
	if diag != nil {
		t.Fatalf("parseFile failed: %s", diag.Message)
	}
	diag = checkFile(f)
	if diag == nil || diag.ErrorCode != "E102_MUT_ALIAS" {
		t.Fatalf("expected E102_MUT_ALIAS on nested mutex lock, got: %#v", diag)
	}
}

func TestRuntimeStackTraceAndDebugLineDirectives(t *testing.T) {
	src := `package main

func bad_index(xs []i64) i64 {
	return xs[9]
}

func step_node(xs []i64) i64 {
	return bad_index(xs)
}

func main() i64 {
	var xs []i64 = make([]i64, 3)
	return step_node(xs)
}
`
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "node_crash.ao")
	if err := os.WriteFile(srcPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	f, diag := parseFile(srcPath, src)
	if diag != nil {
		t.Fatalf("parseFile failed: %s", diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile failed: %s", diag.Message)
	}

	// 1. Release build must still emit readable .ao stack trace with exact indices & line numbers.
	binRel := filepath.Join(tmpDir, "crash_rel")
	if err := buildNative(f, binRel, nil); err != nil {
		t.Fatalf("buildNative release failed: %v", err)
	}
	out, err := exec.Command(binRel).CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit on OOB panic, got ok:\n%s", string(out))
	}
	s := string(out)
	for _, want := range []string{
		"slice index out of bounds: index 9, len 3",
		"node_crash.ao:4 (bad_index)",
		"node_crash.ao:8 (step_node)",
		"node_crash.ao:13 (main)",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("stack trace missing %q\n--- OUTPUT ---\n%s", want, s)
		}
	}

	// 2. Debug build (-g / --debug) must emit #line directives and compile cleanly with -g -O0.
	prevDebug := debugInfoFlag
	debugInfoFlag = true
	defer func() { debugInfoFlag = prevDebug }()
	csrc, err := genC(f)
	if err != nil {
		t.Fatalf("genC debug failed: %v", err)
	}
	if !strings.Contains(csrc, "#line 4 ") || !strings.Contains(csrc, "node_crash.ao") {
		t.Fatalf("expected #line directives in debug C output")
	}
	binDbg := filepath.Join(tmpDir, "crash_dbg")
	if err := buildNative(f, binDbg, nil); err != nil {
		t.Fatalf("buildNative debug failed: %v", err)
	}
}

func TestAionModReplaceAutoCertsAndBuildCache(t *testing.T) {
	ws := t.TempDir()
	modContent := `module example.com/tm2node
aion 0.1
replace ext/mathlib => ./vendor/mathlib
`
	if err := os.WriteFile(filepath.Join(ws, "aion.mod"), []byte(modContent), 0o644); err != nil {
		t.Fatal(err)
	}
	mathDir := filepath.Join(ws, "vendor", "mathlib")
	consDir := filepath.Join(ws, "pkg", "consensus")
	cmdDir := filepath.Join(ws, "cmd", "node")
	for _, d := range []string{mathDir, consDir, cmdDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(mathDir, "mathlib.ao"), []byte(`package mathlib
func AddPos(a i64, b i64) i64
	requires a >= 0 && b >= 0
	ensures result == a + b
{
	return a + b
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(consDir, "consensus.ao"), []byte(`package consensus
import "ext/mathlib"
func NextRound(r i64) i64
	requires r >= 0
	ensures result == r + 1
{
	return mathlib.AddPos(r, 1)
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(cmdDir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(`package main
import "example.com/tm2node/pkg/consensus"
func main() i64 {
	r := consensus.NextRound(41)
	assert(r == 42)
	print_str("MOD_DAG_OK\n")
	return 0
}
`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Auto-prove transitive DAG via aion.mod replace + module prefix into .aion/certs
	certCache := filepath.Join(ws, ".aion", "certs")
	certs, clean, d, err := autoProveDepsWithCache(mainPath, nil, certCache)
	if err != nil || d != nil {
		t.Fatalf("autoProveDepsWithCache failed: err=%v diag=%#v", err, d)
	}
	defer clean()
	if len(certs) != 2 {
		t.Fatalf("expected 2 cached dep certs (mathlib + consensus), got %d: %v", len(certs), certs)
	}

	cache := t.TempDir()
	t.Setenv("AION_CACHE_DIR", cache)
	// 2. Load & build (cold -> populates the build cache; warm -> hits cache!)
	u, d, err := loadUnit(mainPath, certs)
	if err != nil || d != nil {
		t.Fatalf("loadUnit failed: err=%v diag=%#v", err, d)
	}
	if d := checkFile(u.File); d != nil {
		t.Fatalf("checkFile failed: %s", d.Message)
	}
	out1 := filepath.Join(ws, "node1")
	if err := buildNative(u.File, out1, nil); err != nil {
		t.Fatalf("cold buildNative failed: %v", err)
	}
	cacheEntries, _ := filepath.Glob(filepath.Join(cache, "*.bin"))
	if len(cacheEntries) != 1 {
		t.Fatalf("expected 1 cached build artifact, got %v", cacheEntries)
	}
	out2 := filepath.Join(ws, "node2")
	if err := buildNative(u.File, out2, nil); err != nil {
		t.Fatalf("warm cached buildNative failed: %v", err)
	}
	res, err := exec.Command(out2).CombinedOutput()
	if err != nil || !strings.Contains(string(res), "MOD_DAG_OK") {
		t.Fatalf("cached binary execution failed: err=%v out=%s", err, string(res))
	}
}

func TestCircularImportDetected(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "aion.mod"), []byte("module example.com/cyc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirA := filepath.Join(ws, "a")
	dirB := filepath.Join(ws, "b")
	_ = os.MkdirAll(dirA, 0o755)
	_ = os.MkdirAll(dirB, 0o755)
	_ = os.WriteFile(filepath.Join(dirA, "a.ao"), []byte("package a\nimport \"example.com/cyc/b\"\nfunc Fa() i64 { return b.Fb() }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dirB, "b.ao"), []byte("package b\nimport \"example.com/cyc/a\"\nfunc Fb() i64 { return a.Fa() }\n"), 0o644)
	mainPath := filepath.Join(ws, "main.ao")
	_ = os.WriteFile(mainPath, []byte("package main\nimport \"example.com/cyc/a\"\nfunc main() i64 { return a.Fa() }\n"), 0o644)

	_, clean, d, err := autoProveDepsWithCache(mainPath, nil, "")
	defer clean()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d == nil || d.ErrorCode != "E307_PKG_CYCLE" {
		t.Fatalf("expected E307_PKG_CYCLE, got: %#v", d)
	}
}
