package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSendInterfaceRejectsUnsafeCases(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantCode string
	}{
		{
			name: "ref_direct_cannot_implement_send_iface",
			src: `package main
type Getter interface {
    Send
    Get() i64
}
type Box struct { v i64 }
func (b Box) Get() i64 { return b.v }
func main() i64 {
    r := new(Box{v: 1})
    var g Getter = r
    return g.Get()
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "struct_holding_ref_cannot_implement_send_iface",
			src: `package main
type Getter interface {
    Send
    Get() i64
}
type Inner struct { v i64 }
type Holder struct { r Ref[Inner] }
func (h Holder) Get() i64 { return h.r.v }
func main() i64 {
    var g Getter = Holder{r: new(Inner{v: 7})}
    return g.Get()
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "struct_holding_weak_cannot_implement_send_iface",
			src: `package main
type Getter interface {
    Send
    Get() i64
}
type Inner struct { v i64 }
type Holder struct { w Weak[Inner] }
func (h Holder) Get() i64 { return 0 }
func main() i64 {
    var g Getter = Holder{w: Weak[Inner]{}}
    return g.Get()
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "struct_holding_rand_cannot_implement_send_iface",
			src: `package main
type Rng interface {
    Send
    Next() i64
}
type BadRng struct { r Rand }
func (b BadRng) Next() i64 {
    r := b.r
    return r.next_i64()
}
func main(os OS) i64 {
    var x Rng = BadRng{r: os.rand_seeded(1)}
    return x.Next()
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "struct_holding_nonsend_iface_cannot_implement_send_iface",
			src: `package main
type Local interface { Get() i64 }
type Shared interface {
    Send
    Get() i64
}
type Wrap struct { inner Local }
func (w Wrap) Get() i64 { return w.inner.Get() }
type Leaf struct { v i64 }
func (l Leaf) Get() i64 { return l.v }
func main() i64 {
    var l Local = Leaf{v: 1}
    var s Shared = Wrap{inner: l}
    return s.Get()
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "mut_receiver_method_cannot_implement_send_iface",
			src: `package main
type Bumper interface {
    Send
    Bump() i64
}
type Counter struct { v i64 }
func (c mut Counter) Bump() i64 {
    c.v = c.v + 1
    return c.v
}
func main() i64 {
    var b Bumper = Counter{v: 0}
    return b.Bump()
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "ref_receiver_method_cannot_implement_send_iface",
			src: `package main
type Getter interface {
    Send
    Get() i64
}
type Box struct { v i64 }
func (b Ref[Box]) Get() i64 {
    if b == nil { return 0 }
    return b.v
}
func main() i64 {
    var g Getter = Box{v: 3}
    return g.Get()
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "nonsend_iface_cannot_upcast_to_send_iface",
			src: `package main
type Local interface { Get() i64 }
type Shared interface {
    Send
    Get() i64
}
type Box struct { v i64 }
func (b Box) Get() i64 { return b.v }
func main() i64 {
    var l Local = Box{v: 1}
    var s Shared = l
    return s.Get()
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "nonsend_iface_still_rejected_across_spawn_and_chan",
			src: `package main
type Local interface { Get() i64 }
type Box struct { v i64 }
func (b Box) Get() i64 { return b.v }
func main() i64 {
    var ch Chan[Local] = make(Chan[Local], 1)
    _ = chan_send(ch, Box{v: 1})
    return 0
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "nonsend_iface_rejected_for_generic_send_bound",
			src: `package main
type Local interface { Get() i64 }
func take[T: Send](x T) i64 { return 0 }
type Box struct { v i64 }
func (b Box) Get() i64 { return b.v }
func main() i64 {
    var l Local = Box{v: 1}
    return take[Local](l)
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "value_receiver_direct_slice_write_rejected",
			src: `package main
type Putter interface {
    Send
    Put(v i64) i64
}
type Buf struct { xs []i64 }
func (b Buf) Put(v i64) i64 {
    b.xs[0] = v
    return b.xs[0]
}
func main() i64 {
    var p Putter = Buf{xs: []i64{1, 2}}
    return p.Put(9)
}
`,
			wantCode: "E103_IMMUTABLE_MUT",
		},
		{
			name: "unbounded_generic_box_ref_to_send_iface_rejected",
			src: `package main
type Tag interface {
    Send
    Kind() i64
}
type Inner struct { v i64 }
type GenBox[T] struct { val T }
func (g GenBox[T]) Kind() i64 { return 1 }
func wrap[T](x T) Tag {
    return GenBox[T]{val: x}
}
func main() i64 {
    var t Tag = wrap[Ref[Inner]](new(Inner{v: 7}))
    return t.Kind()
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "mutex_of_ref_rejected",
			src: `package main
type Inner struct { v i64 }
func main() i64 {
    _ = make(Mutex[Ref[Inner]], new(Inner{v: 1}))
    return 0
}
`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "mutex_of_struct_holding_ref_rejected",
			src: `package main
type Inner struct { v i64 }
type Wrap struct { r Ref[Inner] }
func main() i64 {
    _ = make(Mutex[Wrap], Wrap{r: new(Inner{v: 1})})
    return 0
}
`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "duplicate_send_marker_rejected",
			src: `package main
type Bad interface {
    Send
    Send
    Get() i64
}
func main() i64 { return 0 }
`,
			wantCode: "E001_PARSE_ERROR",
		},
		{
			name: "cannot_construct_external_SystemRand_literal",
			src: `package main
import "std/cap"
func main() i64 {
    var r cap.SystemRand = cap.SystemRand{st: make(Mutex[u64], u64(1))}
    return r.NextI64()
}
`,
			wantCode: "E316_PRIVATE_NAME",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, errs, code := runM86Aion(t, tc.src)
			all := out + errs
			if code == 0 || !strings.Contains(all, tc.wantCode) {
				t.Fatalf("expected %s (nonzero exit), got exit %d:\n%s", tc.wantCode, code, all)
			}
		})
	}
}

func makeTSanCCWrapper(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	w := filepath.Join(dir, "cc_tsan.sh")
	body := "#!/bin/sh\nexec cc -fsanitize=thread -fno-omit-frame-pointer -g \"$@\"\n"
	if err := os.WriteFile(w, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return w
}

func runAionWithCC(t *testing.T, src string, ccWrapper string) string {
	t.Helper()
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CC", ccWrapper)
	t.Setenv("ASAN_OPTIONS", "detect_leaks=0")
	t.Setenv("UBSAN_OPTIONS", "print_stacktrace=1:halt_on_error=1")
	t.Setenv("TSAN_OPTIONS", "halt_on_error=1")
	out, errs, code := runAionc(t, dir, "run", "--strict-caps", "--no-cache", mainPath)
	if code != 0 {
		t.Fatalf("run failed (exit %d):\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
	if hasSanitizerViolation(out + errs) {
		t.Fatalf("sanitizer violation:\n%s\n%s", out, errs)
	}
	return strings.TrimSpace(out)
}

func TestSendInterfaceRuntimeASanAndTSan(t *testing.T) {
	src := `package main

import "std/cap"

// Parser disambiguation: Send marker + method literally named Send(x i64)
type Sender interface {
    Send
    Send(x i64) i64
    Read() i64
}

type ReadOnly interface {
    Send
    Read() i64
}

type LocalView interface {
    Read() i64
}

type OneLineSend interface { Send; Read() i64 }

type CowMutator interface {
    Send
    MutCopy(v i64) i64
    Orig() i64
}

type CowBuf struct {
    xs []i64
    m  Map[str, i64]
}

func (b CowBuf) MutCopy(v i64) i64 {
    var local CowBuf = b
    local.xs[0] = v
    push(mut local.xs, v + 1)
    map_set(mut local.m, "k", v)
    return local.xs[0] + len(local.xs) + map_get(local.m, "k")
}

func (b CowBuf) Orig() i64 {
    return b.xs[0] + len(b.xs) + map_get(b.m, "k")
}

type GenSendBox[T] struct {
    val T
}

func (g GenSendBox[T]) Read() i64 { return 77 }

func wrap_send[T](x T) OneLineSend {
    return GenSendBox[T]{val: x}
}

type AtomicCounter struct {
    st Mutex[i64]
}

func AtomicCounterNew(init i64) AtomicCounter {
    return AtomicCounter{st: make(Mutex[i64], init)}
}

func (c AtomicCounter) Send(x i64) i64 {
    var out i64 = 0
    with mut v := c.st {
        v = v + x
        out = v
    }
    return out
}

func (c AtomicCounter) Read() i64 {
    return mutex_get(c.st)
}

func check_send_generic[T: Send](x T) T {
    return x
}

func pick_rng(wid i64, a cap.RandCap, b cap.RandCap) cap.RandCap {
    if wid % 2 == 1 {
        return b
    }
    return a
}

func worker_caps(clk cap.ClockCap, rng cap.RandCap, out cap.IOCap, fsys cap.FSCap, idx i64) i64 {
    _ = clk.NowMs()
    r := rng.Range(10, 20)
    assert(r >= 10 && r < 20, "range bounds")
    out.Println("w" + i64_to_str(idx))
    fname := "w" + i64_to_str(idx) + ".txt"
    match cap.WriteStr(fsys, fname, "ok" + i64_to_str(idx)) {
        Ok(_) => {}
        Err(_) => { assert(false, "WriteStr failed") }
    }
    match cap.ReadStr(fsys, fname) {
        Ok(got) => { assert(got == "ok" + i64_to_str(idx), "ReadStr mismatch") }
        Err(_) => { assert(false, "ReadStr failed") }
    }
    return r
}

func main(os OS) i64 {
    sp := os.spawn()
    io := os.io()

    // 1. Send interface shared across 4 threads + Chan[Sender] + Mutex[ReadOnly] + Send->LocalView upcast
    var s Sender = AtomicCounterNew(0)
    s = check_send_generic[Sender](s)
    var ro ReadOnly = s
    var lv LocalView = ro
    assert(lv.Read() == 0, "initial read via Send->LocalView upcast")

    ch := make(Chan[Sender], 4)
    mu := make(Mutex[ReadOnly], ro)
    var tids []i64 = make([]i64, 0)
    var i i64 = 0
    for i < 4 {
        _ = chan_send(ch, s)
        tid := sp.run(func() i64 {
            got, ok := chan_recv(ch)
            assert(ok, "recv Sender from Chan")
            var k i64 = 0
            for k < 50 {
                _ = got.Send(1)
                k++
            }
            cur := mutex_get(mu)
            return cur.Read()
        })
        push(mut tids, tid)
        i++
    }
    var j i64 = 0
    for j < len(tids) {
        r := sp.join(tids[j])
        assert(r > 0, "worker observed positive counter")
        j++
    }
    assert(s.Read() == 200, "4 * 50 = 200 increments")
    assert(lv.Read() == 200, "upcast view sees 200")

    // 1b. Condition 1 & 2: concurrent CoW slice/map mutations through value receiver on Send iface
    //     + unbounded generic GenSendBox[i64] -> OneLineSend
    var one OneLineSend = wrap_send[i64](9)
    assert(one.Read() == 77, "generic Send box with Send T")
    var initM Map[str, i64] = make(Map[str, i64])
    map_set(mut initM, "k", 10)
    var cb CowMutator = CowBuf{xs: []i64{5, 6}, m: initM}
    var cowTids []i64 = make([]i64, 0)
    var ci i64 = 0
    for ci < 4 {
        val := 100 + ci
        tid := sp.run(func() i64 {
            var k i64 = 0
            var acc i64 = 0
            for k < 50 {
                got := cb.MutCopy(val + k)
                assert(got == (val + k) * 2 + 3, "CoW detached copy result")
                acc = acc + cb.Orig()
                k++
            }
            return acc
        })
        push(mut cowTids, tid)
        ci++
    }
    var cj i64 = 0
    for cj < len(cowTids) {
        assert(sp.join(cowTids[cj]) == 50 * 17, "original CowBuf untouched across threads")
        cj++
    }
    assert(cb.Orig() == 17, "original CowBuf still 5 + 2 + 10 = 17")

    // 2. std/cap polymorphic Send interfaces crossing Spawn & Chan
    var clk cap.ClockCap = cap.FakeClockNew(100)
    var rng cap.RandCap = cap.FakeRandNew(u64(7))
    var sysRng cap.RandCap = cap.SystemRandNew(os.rand_seeded(99))
    var fio cap.IOCap = cap.FakeIONew()
    var mfs cap.FSCap = cap.MemFSNew()

    var capTids []i64 = make([]i64, 0)
    var w i64 = 0
    for w < 4 {
        wid := w
        useRng := pick_rng(wid, rng, sysRng)
        tid := sp.run(func() i64 {
            return worker_caps(clk, useRng, fio, mfs, wid)
        })
        push(mut capTids, tid)
        w++
    }
    var m i64 = 0
    for m < len(capTids) {
        rv := sp.join(capTids[m])
        assert(rv >= 10 && rv < 20, "worker_caps range")
        m++
    }
    _ = io.println("SEND_IFACE_OK")
    return 0
}
`
	t.Run("ASan_UBSan", func(t *testing.T) {
		got := runAionWithCC(t, src, makeSanitizerCCWrapper(t))
		if got != "SEND_IFACE_OK" {
			t.Fatalf("ASan+UBSan: want SEND_IFACE_OK, got %q", got)
		}
	})
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		t.Run("TSan", func(t *testing.T) {
			got := runAionWithCC(t, src, makeTSanCCWrapper(t))
			if got != "SEND_IFACE_OK" {
				t.Fatalf("TSan: want SEND_IFACE_OK, got %q", got)
			}
		})
	}
}

func TestSendInterfaceFmtAndViper(t *testing.T) {
	src := `package main

type Meter interface {
    Send
    Read() i64
        ensures result >= 0
}

type ConstMeter struct {
    v i64
}

func (m ConstMeter) Read() i64
    ensures result >= 0
{
    if m.v < 0 {
        return 0
    }
    return m.v
}

func use_meter(m Meter) i64
    ensures result >= 0
{
    return m.Read()
}

func main() i64 {
    return use_meter(ConstMeter{v: 5})
}
`
	formatted, diag := formatAionSource("meter.ao", src)
	if diag != nil {
		t.Fatalf("formatAionSource failed: %v", diag)
	}
	formatted2, diag := formatAionSource("meter.ao", formatted)
	if diag != nil {
		t.Fatalf("second formatAionSource failed: %v", diag)
	}
	if formatted != formatted2 {
		t.Fatalf("fmt not idempotent:\n--- first ---\n%s\n--- second ---\n%s", formatted, formatted2)
	}
	if !strings.Contains(formatted, "\tSend\n") && !strings.Contains(formatted, "    Send\n") {
		t.Fatalf("expected formatted output to preserve Send line:\n%s", formatted)
	}

	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(formatted), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code := runAionc(t, dir, "emit-vpr", mainPath)
	if code != 0 {
		t.Fatalf("emit-vpr failed (exit %d):\n%s\n%s", code, out, errs)
	}
	if !strings.Contains(out, "__iface_refines_Meter_ConstMeter_Read") {
		t.Fatalf("expected Viper Liskov refinement check for Send interface Meter, got:\n%s", out)
	}
}
