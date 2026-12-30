"""LLDB pretty-printers and synthetic children providers for Aion runtime types.

Supports:
  - AionStr       (UTF-8 string summary with safe escaping & length cap)
  - AionSlice*    (summary + indexed synthetic children [0]..[N-1])
  - AionMap*      (CoW B-Tree summary + in-order key/value entries)

Usage inside LLDB:
    (lldb) command script import tools/debug/aion_lldb.py
"""

from __future__ import annotations

import re

try:
    import lldb  # type: ignore
except ImportError:  # pragma: no cover - allows standalone unit testing outside LLDB
    lldb = None

MAX_STR_PREVIEW = 256
MAX_SLICE_CHILDREN = 128
MAX_SLICE_PREVIEW = 8
MAX_MAP_CHILDREN = 64
MAX_MAP_PREVIEW = 6
MAX_BTREE_DEPTH = 16
BTREE_MAX_KEYS = 31


def format_aion_str_bytes(raw: bytes, total_len: int | None = None, max_bytes: int = MAX_STR_PREVIEW) -> str:
    """Format raw AionStr bytes as a quoted, safely escaped UTF-8 string."""
    if total_len is None:
        total_len = len(raw)
    if total_len < 0:
        return f"<invalid AionStr len={total_len}>"
    truncated = total_len > len(raw) or len(raw) > max_bytes
    chunk = raw[:max_bytes]
    out = ['"']
    i = 0
    n = len(chunk)
    while i < n:
        b = chunk[i]
        if b == 0x22:  # "
            out.append('\\"')
            i += 1
        elif b == 0x5C:  # \
            out.append("\\\\")
            i += 1
        elif b == 0x0A:
            out.append("\\n")
            i += 1
        elif b == 0x0D:
            out.append("\\r")
            i += 1
        elif b == 0x09:
            out.append("\\t")
            i += 1
        elif b == 0x00:
            out.append("\\x00")
            i += 1
        elif 0x20 <= b <= 0x7E:
            out.append(chr(b))
            i += 1
        else:
            # Try decoding a valid UTF-8 sequence starting at i.
            decoded = None
            for seq_len in (2, 3, 4):
                if i + seq_len <= n:
                    try:
                        ch = chunk[i : i + seq_len].decode("utf-8")
                        if len(ch) == 1:
                            decoded = (ch, seq_len)
                            break
                    except UnicodeDecodeError:
                        pass
            if decoded is not None:
                out.append(decoded[0])
                i += decoded[1]
            else:
                out.append(f"\\x{b:02x}")
                i += 1
    out.append('"')
    if truncated:
        out.append(f"... (len={total_len})")
    return "".join(out)


def _non_synth(valobj):
    return valobj.GetNonSyntheticValue() if hasattr(valobj, "GetNonSyntheticValue") else valobj


def _deref_body(valobj):
    """If valobj is a pointer to an Aion*Body struct, dereference it; return (body, is_null)."""
    raw = _non_synth(valobj)
    if raw is None or not raw.IsValid():
        return None, True
    if raw.TypeIsPointerType():
        addr = raw.GetValueAsUnsigned(0)
        if addr == 0:
            return None, True
        return _non_synth(raw.Dereference()), False
    return raw, False


def _short_value_repr(valobj) -> str:
    """Compact human-readable representation for a single element/key/value."""
    if valobj is None or not valobj.IsValid():
        return "<invalid>"
    tname = valobj.GetTypeName() or ""
    if tname == "AionStr":
        return aion_str_summary(valobj, {})
    summ = valobj.GetSummary()
    if summ:
        return summ
    val = valobj.GetValue()
    if val is not None:
        return str(val)
    return f"<{tname or 'value'}>"


def aion_str_summary(valobj, internal_dict) -> str:
    raw = _non_synth(valobj)
    if raw is None or not raw.IsValid():
        return "<invalid AionStr>"
    if raw.TypeIsPointerType():
        if raw.GetValueAsUnsigned(0) == 0:
            return "nil"
        raw = raw.Dereference()
    len_child = raw.GetChildMemberWithName("len")
    data_child = raw.GetChildMemberWithName("data")
    if not len_child.IsValid() or not data_child.IsValid():
        return "<AionStr>"
    length = len_child.GetValueAsSigned(-1)
    if length < 0:
        return f"<invalid AionStr len={length}>"
    if length == 0:
        return '""'
    ptr = data_child.GetValueAsUnsigned(0)
    if ptr == 0:
        return f"<null AionStr len={length}>"
    to_read = min(length, MAX_STR_PREVIEW)
    err = lldb.SBError() if lldb is not None else None
    proc = raw.GetProcess()
    if err is not None:
        data = proc.ReadMemory(ptr, to_read, err)
        if not err.Success() or data is None:
            return f"<unreadable AionStr len={length} @ {ptr:#x}>"
    else:
        data = proc.ReadMemory(ptr, to_read)
        if data is None:
            return f"<unreadable AionStr len={length} @ {ptr:#x}>"
    return format_aion_str_bytes(bytes(data), total_len=length)


def aion_slice_summary(valobj, internal_dict) -> str:
    body, is_null = _deref_body(valobj)
    if is_null or body is None:
        return "nil"
    len_child = body.GetChildMemberWithName("len")
    cap_child = body.GetChildMemberWithName("cap")
    data_child = body.GetChildMemberWithName("data")
    if not len_child.IsValid() or not cap_child.IsValid():
        return "<AionSlice>"
    length = len_child.GetValueAsSigned(-1)
    cap = cap_child.GetValueAsSigned(0)
    if length < 0:
        return f"<invalid AionSlice len={length}>"
    cap_desc = f"mmap={-cap}" if cap < 0 else f"cap={cap}"
    if length == 0:
        return f"len=0 ({cap_desc}) []"
    if not data_child.IsValid() or data_child.GetValueAsUnsigned(0) == 0:
        return f"len={length} ({cap_desc}) <null data>"
    elem_type = data_child.GetType().GetPointeeType()
    elem_size = elem_type.GetByteSize()
    base_addr = data_child.GetValueAsUnsigned(0)
    shown = min(length, MAX_SLICE_PREVIEW)
    parts = []
    if elem_size > 0:
        for i in range(shown):
            elem = data_child.CreateValueFromAddress(f"[{i}]", base_addr + i * elem_size, elem_type)
            parts.append(_short_value_repr(elem))
    suffix = ", ..." if length > shown else ""
    return f"len={length} ({cap_desc}) [{', '.join(parts)}{suffix}]"


class AionSliceSyntheticProvider:
    """LLDB synthetic children provider for AionSlice* types."""

    def __init__(self, valobj, internal_dict):
        self.valobj = valobj
        self.length = 0
        self.data_ptr = 0
        self.data_child = None
        self.elem_type = None
        self.elem_size = 0
        self.update()

    def update(self):
        self.length = 0
        self.data_ptr = 0
        self.data_child = None
        self.elem_type = None
        self.elem_size = 0
        body, is_null = _deref_body(self.valobj)
        if is_null or body is None:
            return False
        len_child = body.GetChildMemberWithName("len")
        data_child = body.GetChildMemberWithName("data")
        if not len_child.IsValid() or not data_child.IsValid():
            return False
        length = len_child.GetValueAsSigned(-1)
        if length <= 0:
            return False
        ptr = data_child.GetValueAsUnsigned(0)
        if ptr == 0:
            return False
        elem_type = data_child.GetType().GetPointeeType()
        elem_size = elem_type.GetByteSize()
        if elem_size <= 0:
            return False
        self.length = min(length, MAX_SLICE_CHILDREN)
        self.data_ptr = ptr
        self.data_child = data_child
        self.elem_type = elem_type
        self.elem_size = elem_size
        return False

    def num_children(self):
        return self.length

    def get_child_index(self, name: str):
        m = re.fullmatch(r"\[(\d+)\]", name)
        if not m:
            return -1
        idx = int(m.group(1))
        return idx if 0 <= idx < self.length else -1

    def get_child_at_index(self, index: int):
        if index < 0 or index >= self.length or self.data_child is None:
            return None
        addr = self.data_ptr + index * self.elem_size
        return self.data_child.CreateValueFromAddress(f"[{index}]", addr, self.elem_type)

    def has_children(self):
        return self.length > 0


def _collect_btree_entries(body, max_items: int) -> list[tuple]:
    """Traverse an AionMap* CoW B-Tree in-order, returning up to max_items (key_val, val_val) pairs."""
    root_ptr = body.GetChildMemberWithName("root")
    if not root_ptr.IsValid() or root_ptr.GetValueAsUnsigned(0) == 0:
        return []
    node_type = root_ptr.GetType().GetPointeeType()
    node_name = (node_type.GetName() or "").replace("struct ", "").strip()
    internal_type = None
    if node_name.endswith("Node"):
        internal_name = node_name[:-4] + "Internal"
        target = body.GetTarget()
        if target is not None and target.IsValid():
            cand = target.FindFirstType(internal_name)
            if cand is not None and cand.IsValid():
                internal_type = cand

    entries: list[tuple] = []
    visited: set[int] = set()

    def walk(ptr_val, depth: int):
        if len(entries) >= max_items or depth > MAX_BTREE_DEPTH:
            return
        if ptr_val is None or not ptr_val.IsValid():
            return
        addr = ptr_val.GetValueAsUnsigned(0)
        if addr == 0 or addr in visited:
            return
        visited.add(addr)
        node = _non_synth(ptr_val.Dereference())
        if not node.IsValid():
            return
        is_leaf_c = node.GetChildMemberWithName("is_leaf")
        count_c = node.GetChildMemberWithName("count")
        keys_c = node.GetChildMemberWithName("keys")
        vals_c = node.GetChildMemberWithName("vals")
        if not (is_leaf_c.IsValid() and count_c.IsValid() and keys_c.IsValid() and vals_c.IsValid()):
            return
        is_leaf = is_leaf_c.GetValueAsSigned(1)
        count = count_c.GetValueAsSigned(0)
        if count < 0 or count > BTREE_MAX_KEYS:
            return

        children_c = None
        if is_leaf == 0 and internal_type is not None:
            internal_val = ptr_val.CreateValueFromAddress("internal", addr, internal_type)
            if internal_val.IsValid():
                cc = internal_val.GetChildMemberWithName("children")
                if cc.IsValid():
                    children_c = cc

        for i in range(count):
            if children_c is not None and len(entries) < max_items:
                walk(children_c.GetChildAtIndex(i), depth + 1)
            if len(entries) >= max_items:
                return
            k = keys_c.GetChildAtIndex(i)
            v = vals_c.GetChildAtIndex(i)
            entries.append((k, v))
        if children_c is not None and len(entries) < max_items:
            walk(children_c.GetChildAtIndex(count), depth + 1)

    walk(root_ptr, 0)
    return entries


def aion_map_summary(valobj, internal_dict) -> str:
    body, is_null = _deref_body(valobj)
    if is_null or body is None:
        return "nil"
    len_child = body.GetChildMemberWithName("len")
    root_child = body.GetChildMemberWithName("root")
    if not len_child.IsValid() or not root_child.IsValid():
        return "<AionMap>"
    length = len_child.GetValueAsSigned(-1)
    if length < 0:
        return f"<invalid AionMap len={length}>"
    if length == 0:
        return "len=0 {}"
    entries = _collect_btree_entries(body, MAX_MAP_PREVIEW)
    parts = [f"{_short_value_repr(k)}: {_short_value_repr(v)}" for k, v in entries]
    if length > len(entries):
        suffix = ", ..." if parts else "..."
    else:
        suffix = ""
    return f"len={length} {{{', '.join(parts)}{suffix}}}"


class AionMapSyntheticProvider:
    """LLDB synthetic children provider for AionMap* B-Tree types."""

    def __init__(self, valobj, internal_dict):
        self.valobj = valobj
        self.entries: list[tuple] = []
        self.update()

    def update(self):
        self.entries = []
        body, is_null = _deref_body(self.valobj)
        if is_null or body is None:
            return False
        self.entries = _collect_btree_entries(body, MAX_MAP_CHILDREN)
        return False

    def num_children(self):
        return len(self.entries)

    def get_child_index(self, name: str):
        for i, (k, _) in enumerate(self.entries):
            if name == f"[{i}]" or name == _short_value_repr(k):
                return i
        return -1

    def get_child_at_index(self, index: int):
        if index < 0 or index >= len(self.entries):
            return None
        k, v = self.entries[index]
        k_str = _short_value_repr(k)
        # Expose value under a child named after the key for readable `frame variable` output.
        if v.GetAddress().IsValid():
            return v.CreateValueFromAddress(f"[{k_str}]", v.GetLoadAddress(), v.GetType())
        return v

    def has_children(self):
        return len(self.entries) > 0


# Match canonical AionSlice*Body / AionMap*Body (and pointers to them); LLDB strips
# typedefs like `AionSliceI64` / `AionMapStrI64` automatically, while excluding
# helper structs such as `AionMap*Node`, `AionMap*Internal`, and `AionMap*_GetRes`.
SLICE_TYPE_REGEX = r"^(struct\s+)?AionSlice[A-Za-z0-9_]+Body(\s*\*)?$"
MAP_TYPE_REGEX = r"^(struct\s+)?AionMap[A-Za-z0-9_]+Body(\s*\*)?$"


def __lldb_init_module(debugger, internal_dict):
    mod = __name__
    debugger.HandleCommand(
        f'type summary add -w aion -F {mod}.aion_str_summary "AionStr"'
    )
    debugger.HandleCommand(
        f'type summary add -w aion -x -F {mod}.aion_slice_summary "{SLICE_TYPE_REGEX}"'
    )
    debugger.HandleCommand(
        f'type synthetic add -w aion -x -l {mod}.AionSliceSyntheticProvider "{SLICE_TYPE_REGEX}"'
    )
    debugger.HandleCommand(
        f'type summary add -w aion -x -F {mod}.aion_map_summary "{MAP_TYPE_REGEX}"'
    )
    debugger.HandleCommand(
        f'type synthetic add -w aion -x -l {mod}.AionMapSyntheticProvider "{MAP_TYPE_REGEX}"'
    )
    debugger.HandleCommand("type category enable aion")
