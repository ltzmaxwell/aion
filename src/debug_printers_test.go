package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDebugPrintersPythonUnitTests(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	debugDir := filepath.Join(repoRoot, "tools", "debug")
	pycDir := t.TempDir()

	// 1. Verify syntax compilation of both LLDB and GDB scripts into a temp dir (never dirty tools/debug/__pycache__).
	for _, script := range []string{"aion_lldb.py", "aion_gdb.py"} {
		srcPath := filepath.Join(debugDir, script)
		cfile := filepath.Join(pycDir, script+"c")
		if out, err := exec.Command(py, "-B", "-c",
			"import py_compile, sys; py_compile.compile(sys.argv[1], cfile=sys.argv[2], doraise=True)",
			srcPath, cfile,
		).CombinedOutput(); err != nil {
			t.Fatalf("py_compile %s failed: %v\n%s", script, err, string(out))
		}
	}

	// 2. Run thorough mock unit tests covering AionStr, AionSlice*, and multi-level B-Tree AionMap*,
	// including cycles, negative lengths, NULL pointers, unreadable memory, AionSlice_TreeNode, and GetRes*.
	pyTest := `
import sys
sys.dont_write_bytecode = True
sys.path.insert(0, ` + "`DEBUG_DIR`" + `)
import aion_lldb
import aion_gdb

# --- Pure string formatter checks (UTF-8, escapes, NUL, invalid bytes, truncation) ---
assert aion_lldb.format_aion_str_bytes(b"hello") == '"hello"'
assert aion_lldb.format_aion_str_bytes(b'a"b\\c\n\t\x00') == '"a\\"b\\\\c\\n\\t\\x00"'
assert aion_lldb.format_aion_str_bytes("你好".encode("utf-8")) == '"你好"'
assert aion_lldb.format_aion_str_bytes(b"\xff\xfe") == '"\\xff\\xfe"'
assert aion_lldb.format_aion_str_bytes(b"abcdef", total_len=10, max_bytes=4) == '"abcd"... (len=10)'
assert "invalid" in aion_lldb.format_aion_str_bytes(b"", total_len=-3)

assert aion_gdb.format_aion_str_bytes(b"hello") == "hello"
assert aion_gdb.format_aion_str_bytes(b"line1\nline2") == "line1\nline2"  # no double-escaping for GDB
assert aion_gdb.format_aion_str_bytes("世界".encode("utf-8")) == "世界"
assert aion_gdb.format_aion_str_bytes(b"abcdef", total_len=10, max_bytes=4) == "abcd... (len=10)"

# --- Mock LLDB objects (explicitly distinguishes synthetic vs non-synthetic views!) ---
class MockAddr:
    def __init__(self, valid=True): self._v = valid
    def IsValid(self): return self._v

class MockType:
    def __init__(self, name, size=8, pointee=None):
        self._name = name
        self._size = size
        self._pointee = pointee
    def GetName(self): return self._name
    def GetByteSize(self): return self._size
    def GetPointeeType(self): return self._pointee
    def IsValid(self): return True

class MockProc:
    def __init__(self, mem): self._mem = mem
    def ReadMemory(self, addr, n, err=None):
        if addr not in self._mem:
            if err is not None and hasattr(err, "SetErrorString"):
                err.SetErrorString("unreadable")
            return None
        return self._mem[addr][:n]

class MockTarget:
    def __init__(self, types): self._types = types
    def IsValid(self): return True
    def FindFirstType(self, name): return self._types.get(name)

class MockLLDBVal:
    def __init__(self, name="", tname="", is_ptr=False, uval=0, sval=0, val_str=None,
                 children=None, deref=None, mem=None, target=None, typ=None, addr_map=None,
                 load_addr=0, synthetic_wrapper=False):
        self._name = name
        self._tname = tname
        self._is_ptr = is_ptr
        self._uval = uval
        self._sval = sval
        self._val_str = val_str
        self._children = children or {}
        self._deref = deref
        self._proc = MockProc(mem or {})
        self._target = target
        self._type = typ or MockType(tname)
        self._addr_map = addr_map or {}
        self._load_addr = load_addr
        self._synthetic_wrapper = synthetic_wrapper
    def IsValid(self): return True
    def GetNonSyntheticValue(self):
        if self._synthetic_wrapper:
            return self._deref
        return self
    def TypeIsPointerType(self): return self._is_ptr
    def GetValueAsUnsigned(self, default=0): return self._uval
    def GetValueAsSigned(self, default=0): return self._sval
    def GetValue(self): return self._val_str
    def GetSummary(self): return None
    def GetTypeName(self): return self._tname
    def GetType(self): return self._type
    def GetProcess(self): return self._proc
    def GetTarget(self): return self._target
    def Dereference(self):
        # Simulate real LLDB returning a synthetic-enabled view on Dereference()!
        if self._deref is None:
            return None
        return MockLLDBVal(synthetic_wrapper=True, deref=self._deref)
    def GetAddress(self): return MockAddr(self._load_addr != 0)
    def GetLoadAddress(self): return self._load_addr
    def GetChildMemberWithName(self, k):
        # Fail loudly if caller forgot _non_synth() after Dereference()!
        assert not self._synthetic_wrapper, "must call GetNonSyntheticValue() before GetChildMemberWithName"
        if k in self._children: return self._children[k]
        class Invalid:
            def IsValid(self): return False
        return Invalid()
    def GetChildAtIndex(self, idx):
        return self._children[idx]
    def CreateValueFromAddress(self, name, addr, typ):
        if (addr, typ.GetName()) in self._addr_map:
            return self._addr_map[(addr, typ.GetName())]
        if addr in self._addr_map:
            return self._addr_map[addr]
        return MockLLDBVal(name=name, val_str=str(addr))

# Test LLDB AionStr (valid + unreadable)
s_val = MockLLDBVal(
    tname="AionStr",
    children={"len": MockLLDBVal(sval=5), "data": MockLLDBVal(uval=0x1000)},
    mem={0x1000: b"aion!"},
)
assert aion_lldb.aion_str_summary(s_val, {}) == '"aion!"'
bad_str = MockLLDBVal(
    tname="AionStr",
    children={"len": MockLLDBVal(sval=5), "data": MockLLDBVal(uval=0xDEAD)},
    mem={},
)
assert "unreadable" in aion_lldb.aion_str_summary(bad_str, {})

# Test LLDB AionSliceI64 (verifies Dereference -> GetNonSyntheticValue fix!)
elem_t = MockType("int64_t", size=8)
data_addr = 0x2000
addr_map = {
    data_addr + 0: MockLLDBVal(tname="int64_t", val_str="10"),
    data_addr + 8: MockLLDBVal(tname="int64_t", val_str="20"),
    data_addr + 16: MockLLDBVal(tname="int64_t", val_str="30"),
}
slice_body = MockLLDBVal(
    tname="AionSliceI64Body",
    children={
        "len": MockLLDBVal(sval=3),
        "cap": MockLLDBVal(sval=4),
        "data": MockLLDBVal(uval=data_addr, typ=MockType("int64_t*", pointee=elem_t), addr_map=addr_map),
    },
)
slice_ptr = MockLLDBVal(tname="AionSliceI64", is_ptr=True, uval=0x5000, deref=slice_body)
assert aion_lldb.aion_slice_summary(slice_ptr, {}) == "len=3 (cap=4) [10, 20, 30]"
sp = aion_lldb.AionSliceSyntheticProvider(slice_ptr, {})
assert sp.num_children() == 3
assert sp.get_child_at_index(2).GetValue() == "30"
assert sp.get_child_index("[1]") == 1
assert sp.get_child_index("bad") == -1

# Test LLDB NULL slice & negative length slice
assert aion_lldb.aion_slice_summary(MockLLDBVal(tname="AionSliceI64", is_ptr=True, uval=0), {}) == "nil"
neg_slice = MockLLDBVal(is_ptr=True, uval=0x5001, deref=MockLLDBVal(children={"len": MockLLDBVal(sval=-2), "cap": MockLLDBVal(sval=4), "data": MockLLDBVal(uval=0)}))
assert "invalid" in aion_lldb.aion_slice_summary(neg_slice, {})

# Test LLDB 2-level B-Tree AionMapStrI64 + cycle protection + NULL/negative map + empty-entries summary
def make_str(addr, text):
    return MockLLDBVal(tname="AionStr", children={"len": MockLLDBVal(sval=len(text)), "data": MockLLDBVal(uval=addr)}, mem={addr: text.encode()})

node_t = MockType("AionMapStrI64Node")
int_t = MockType("AionMapStrI64Internal")
tgt = MockTarget({"AionMapStrI64Internal": int_t})

leaf_left = MockLLDBVal(children={
    "is_leaf": MockLLDBVal(sval=1), "count": MockLLDBVal(sval=1),
    "keys": MockLLDBVal(children={0: make_str(0x10, "a")}),
    "vals": MockLLDBVal(children={0: MockLLDBVal(tname="int64_t", val_str="1")}),
})
leaf_right = MockLLDBVal(children={
    "is_leaf": MockLLDBVal(sval=1), "count": MockLLDBVal(sval=1),
    "keys": MockLLDBVal(children={0: make_str(0x20, "c")}),
    "vals": MockLLDBVal(children={0: MockLLDBVal(tname="int64_t", val_str="3")}),
})
root_node = MockLLDBVal(children={
    "is_leaf": MockLLDBVal(sval=0), "count": MockLLDBVal(sval=1),
    "keys": MockLLDBVal(children={0: make_str(0x30, "b")}),
    "vals": MockLLDBVal(children={0: MockLLDBVal(tname="int64_t", val_str="2")}),
})
root_internal = MockLLDBVal(children={
    "children": MockLLDBVal(children={
        0: MockLLDBVal(is_ptr=True, uval=0x7001, deref=leaf_left),
        1: MockLLDBVal(is_ptr=True, uval=0x7002, deref=leaf_right),
    })
})
root_ptr = MockLLDBVal(
    is_ptr=True, uval=0x7000, deref=root_node,
    typ=MockType("AionMapStrI64Node*", pointee=node_t),
    addr_map={(0x7000, "AionMapStrI64Internal"): root_internal},
)
map_body = MockLLDBVal(target=tgt, children={"len": MockLLDBVal(sval=3), "root": root_ptr})
map_ptr = MockLLDBVal(tname="AionMapStrI64", is_ptr=True, uval=0x8000, deref=map_body)
assert aion_lldb.aion_map_summary(map_ptr, {}) == 'len=3 {"a": 1, "b": 2, "c": 3}'
mp = aion_lldb.AionMapSyntheticProvider(map_ptr, {})
assert mp.num_children() == 3

# Cycle guard: root points back to itself -> must terminate immediately
cyc_internal = MockLLDBVal(children={"children": MockLLDBVal(children={
    0: MockLLDBVal(is_ptr=True, uval=0x7777, deref=root_node),
    1: MockLLDBVal(is_ptr=True, uval=0x7777, deref=root_node),
})})
cyc_root = MockLLDBVal(
    is_ptr=True, uval=0x7777, deref=root_node,
    typ=MockType("AionMapStrI64Node*", pointee=node_t),
    addr_map={(0x7777, "AionMapStrI64Internal"): cyc_internal},
)
cyc_map = MockLLDBVal(is_ptr=True, uval=0x8001, deref=MockLLDBVal(target=tgt, children={"len": MockLLDBVal(sval=5), "root": cyc_root}))
assert '"b": 2' in aion_lldb.aion_map_summary(cyc_map, {})

# NULL map, negative len map, and len>0 with NULL root (must NOT print "{, ...}")
assert aion_lldb.aion_map_summary(MockLLDBVal(is_ptr=True, uval=0), {}) == "nil"
neg_map = MockLLDBVal(is_ptr=True, uval=0x8002, deref=MockLLDBVal(children={"len": MockLLDBVal(sval=-1), "root": MockLLDBVal(uval=0)}))
assert "invalid" in aion_lldb.aion_map_summary(neg_map, {})
empty_root_map = MockLLDBVal(is_ptr=True, uval=0x8003, deref=MockLLDBVal(children={"len": MockLLDBVal(sval=5), "root": MockLLDBVal(uval=0)}))
assert aion_lldb.aion_map_summary(empty_root_map, {}) == "len=5 {...}"

# --- Mock GDB objects ---
class MockGDBType:
    def __init__(self, name, tag=None, target=None):
        self.name = name
        self.tag = tag or name
        self._target = target
    def strip_typedefs(self): return self
    def target(self): return self._target

class MockGDBVal:
    def __init__(self, typ, fields=None, int_val=0, is_pointer=False, deref=None, raw_bytes=b"", items=None, cast_val=None, raise_on_deref=False):
        self.type = typ
        self._fields = fields or {}
        self._int = int_val
        self.is_pointer = is_pointer
        self._deref = deref
        self._bytes = raw_bytes
        self._items = items or []
        self._cast_val = cast_val
        self._raise_on_deref = raise_on_deref
    def __int__(self): return self._int
    def __getitem__(self, k):
        if isinstance(k, int): return self._items[k]
        return self._fields[k]
    def dereference(self):
        if self._raise_on_deref:
            raise RuntimeError("Cannot access memory at address 0xdeadbeef")
        return self._deref
    def read_bytes(self, n): return self._bytes[:n]
    def lookup_internal(self, name): return name
    def cast(self, _): return self._cast_val

g_str = MockGDBVal(MockGDBType("AionStr"), fields={
    "len": MockGDBVal(MockGDBType("int64_t"), int_val=4),
    "data": MockGDBVal(MockGDBType("const char*"), int_val=0x100, raw_bytes=b"rust"),
})
p_str = aion_gdb.lookup_aion_printer(g_str)
assert isinstance(p_str, aion_gdb.AionStrPrinter)
assert p_str.display_hint() == "string"
assert p_str.to_string() == "rust"

# Bad-memory GDB string must return display_hint() == None and <unreadable ...>
g_bad_str = MockGDBVal(MockGDBType("AionStr"), is_pointer=True, int_val=0xDEAD, raise_on_deref=True)
p_bad_str = aion_gdb.lookup_aion_printer(g_bad_str)
assert p_bad_str.display_hint() is None
assert "unreadable" in p_bad_str.to_string()

# Slice of a user struct ending in "Node" (AionSlice_TreeNode) MUST be matched!
g_node_slice_body = MockGDBVal(MockGDBType("AionSlice_TreeNodeBody"), fields={
    "len": MockGDBVal(MockGDBType("int64_t"), int_val=2),
    "cap": MockGDBVal(MockGDBType("int64_t"), int_val=-2),
    "data": MockGDBVal(MockGDBType("TreeNode*"), int_val=0x200, items=[11, 22]),
})
g_node_slice = MockGDBVal(MockGDBType("AionSlice_TreeNode"), int_val=0x300, is_pointer=True, deref=g_node_slice_body)
p_slice = aion_gdb.lookup_aion_printer(g_node_slice)
assert isinstance(p_slice, aion_gdb.AionSlicePrinter)
assert p_slice.to_string() == "AionSlice(len=2, mmap=2)"
assert list(p_slice.children()) == [("[0]", 11), ("[1]", 22)]

# GDB 2-level B-Tree AionMapStrI64
g_l0 = MockGDBVal(MockGDBType("AionMapStrI64Node"), fields={"is_leaf": 1, "count": 1, "keys": ["a"], "vals": [1]})
g_l1 = MockGDBVal(MockGDBType("AionMapStrI64Node"), fields={"is_leaf": 1, "count": 1, "keys": ["c"], "vals": [3]})
g_p0 = MockGDBVal(MockGDBType("AionMapStrI64Node*"), int_val=0x901, is_pointer=True, deref=g_l0)
g_p1 = MockGDBVal(MockGDBType("AionMapStrI64Node*"), int_val=0x902, is_pointer=True, deref=g_l1)
g_root_node = MockGDBVal(MockGDBType("AionMapStrI64Node"), fields={"is_leaf": 0, "count": 1, "keys": ["b"], "vals": [2]})
g_root_int = MockGDBVal(MockGDBType("AionMapStrI64Internal"), fields={"children": [g_p0, g_p1]})
g_root_int_ptr = MockGDBVal(MockGDBType("AionMapStrI64Internal*"), int_val=0x900, is_pointer=True, deref=g_root_int)
g_root_ptr = MockGDBVal(
    MockGDBType("AionMapStrI64Node*", target=MockGDBType("AionMapStrI64Node", tag="AionMapStrI64Node")),
    int_val=0x900, is_pointer=True, deref=g_root_node, cast_val=g_root_int_ptr,
)
g_map_body = MockGDBVal(MockGDBType("AionMapStrI64Body"), fields={"len": 3, "root": g_root_ptr})
g_map = MockGDBVal(MockGDBType("AionMapStrI64"), int_val=0x999, is_pointer=True, deref=g_map_body)
p_map = aion_gdb.lookup_aion_printer(g_map)
assert isinstance(p_map, aion_gdb.AionMapPrinter)
assert p_map.to_string() == "AionMap(len=3)"
assert list(p_map.children()) == [("key[0]", "a"), ("val[0]", 1), ("key[1]", "b"), ("val[1]", 2), ("key[2]", "c"), ("val[2]", 3)]

# Unreadable GDB map survives without exception
g_bad_map = MockGDBVal(MockGDBType("AionMapStrI64"), int_val=0xDEAD, is_pointer=True, raise_on_deref=True)
p_bad_map = aion_gdb.AionMapPrinter(g_bad_map)
assert "unreadable" in p_bad_map.to_string()
assert list(p_bad_map.children()) == []

# Node, Internal, and GetRes* helper structs MUST NOT be claimed by AionMapPrinter
assert aion_gdb.lookup_aion_printer(g_root_node) is None
g_getres = MockGDBVal(MockGDBType("AionMapStrI64_GetRes*"), is_pointer=True, int_val=0x950, deref=MockGDBVal(MockGDBType("AionMapStrI64_GetRes"), fields={"r0": 0, "r1": 0}))
assert aion_gdb.lookup_aion_printer(g_getres) is None
print("ALL_MOCK_PRINTER_TESTS_OK")
`
	pyTest = strings.ReplaceAll(pyTest, "`DEBUG_DIR`", `"`+filepath.ToSlash(debugDir)+`"`)
	out, err := exec.Command(py, "-B", "-c", pyTest).CombinedOutput()
	if err != nil {
		t.Fatalf("python printer unit tests failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_MOCK_PRINTER_TESTS_OK") {
		t.Fatalf("unexpected python test output:\n%s", string(out))
	}
}

func buildDebugInspectBinary(t *testing.T) (string, string) {
	t.Helper()
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	lldbScript := filepath.Join(repoRoot, "tools", "debug", "aion_lldb.py")

	tmp := t.TempDir()
	aioncBin := filepath.Join(tmp, "aionc")
	if runtime.GOOS == "windows" {
		aioncBin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", aioncBin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build aionc failed: %v\n%s", err, string(out))
	}
	prog := filepath.Join(tmp, "inspect.ao")
	src := `package main

func inspect_point(greeting str, nums []i64, small Map[str, i64], big Map[str, i64]) i64 {
    return len(greeting) + len(nums) + len(small) + len(big)
}

func main() i64 {
    g := "hello-aion"
    var xs []i64 = []i64{10, 20, 30}
    var sm = make(Map[str, i64])
    map_set(mut sm, "alpha", 1)
    map_set(mut sm, "beta", 2)

    var bg = make(Map[str, i64])
    var i i64 = 0
    for i < 40 {
        var k str = "k" + i64_to_str(i)
        map_set(mut bg, k, i * 10)
        i++
    }
    return inspect_point(g, xs, sm, bg)
}
`
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	appBin := filepath.Join(tmp, "inspect_bin")
	if out, err := exec.Command(aioncBin, "build", "-g", "-o", appBin, prog).CombinedOutput(); err != nil {
		t.Fatalf("aionc build -g failed: %v\n%s", err, string(out))
	}
	return appBin, lldbScript
}

func TestDebugPrintersLLDBScriptImportAndDWARF(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("LLDB test is POSIX-only")
	}
	lldbPath, err := exec.LookPath("lldb")
	if err != nil {
		t.Skip("lldb not installed")
	}
	appBin, lldbScript := buildDebugInspectBinary(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, lldbPath,
		"--no-lldbinit",
		"--batch",
		"-o", "command script import "+lldbScript,
		"-o", "type summary list -w aion",
		"-o", "type synthetic list -w aion",
		"-o", "breakpoint set --name aion_fn_inspect_point",
		"-o", "quit",
		appBin,
	)
	cmd.Stdin = strings.NewReader("")
	cmd.WaitDelay = 2 * time.Second
	loadOut, loadErr := cmd.CombinedOutput()
	loadStr := string(loadOut)
	if loadErr != nil {
		t.Fatalf("lldb script import / DWARF check failed: %v\n%s", loadErr, loadStr)
	}
	for _, want := range []string{
		"aion_lldb.aion_str_summary",
		"aion_lldb.aion_slice_summary",
		"aion_lldb.aion_map_summary",
		"aion_lldb.AionSliceSyntheticProvider",
		"aion_lldb.AionMapSyntheticProvider",
		"aion_fn_inspect_point",
		"inspect.ao:",
	} {
		if !strings.Contains(loadStr, want) {
			t.Fatalf("expected LLDB load/DWARF output to contain %q, got:\n%s", want, loadStr)
		}
	}
}

func TestDebugPrintersLiveLLDBRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("LLDB live test is POSIX-only")
	}
	lldbPath, err := exec.LookPath("lldb")
	if err != nil {
		t.Skip("lldb not installed")
	}
	appBin, lldbScript := buildDebugInspectBinary(t)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, lldbPath,
		"--no-lldbinit",
		"--batch",
		"-o", "command script import "+lldbScript,
		"-o", "breakpoint set --name aion_fn_inspect_point",
		"-o", "run",
		"-o", "frame variable v_greeting v_nums v_small v_big",
		"-o", "continue",
		"-o", "quit",
		appBin,
	)
	cmd.Stdin = strings.NewReader("")
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	outStr := string(out)
	if ctx.Err() == context.DeadlineExceeded {
		t.Skipf("lldb live run timed out (likely headless debugserver/ptrace restriction)")
	}
	for _, restricted := range []string{
		"Operation not permitted",
		"Not allowed to attach",
		"cannot get permission to debug",
		"process launch failed",
		"unable to attach",
	} {
		if strings.Contains(outStr, restricted) {
			t.Skipf("lldb live run restricted in this environment (%s)", restricted)
		}
	}
	if err != nil {
		t.Fatalf("lldb live batch failed: %v\n%s", err, outStr)
	}
	for _, want := range []string{
		`"hello-aion"`,
		`len=3 (cap=3) [10, 20, 30]`,
		`len=2 {"alpha": 1, "beta": 2}`,
		`len=40 {`,
		`"k0": 0`,
	} {
		if !strings.Contains(outStr, want) {
			t.Fatalf("expected live LLDB output to contain %q, got:\n%s", want, outStr)
		}
	}
}
