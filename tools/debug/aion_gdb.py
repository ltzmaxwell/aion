"""GDB pretty-printers for Aion runtime types (`AionStr`, `AionSlice*`, `AionMap*`).

Supports:
  - AionStr       (UTF-8 string display with safe escaping & length cap)
  - AionSlice*    (array display hint + length/capacity summary + elements)
  - AionMap*      (CoW B-Tree map display hint + in-order key/value traversal)

Usage inside GDB:
    (gdb) source tools/debug/aion_gdb.py
"""

from __future__ import annotations

import re

try:
    import gdb  # type: ignore
    import gdb.printing  # type: ignore
except ImportError:  # pragma: no cover - allows standalone unit testing outside GDB
    gdb = None

MAX_STR_PREVIEW = 256
MAX_SLICE_CHILDREN = 128
MAX_MAP_CHILDREN = 64
MAX_BTREE_DEPTH = 16
BTREE_MAX_KEYS = 31


def format_aion_str_bytes(raw: bytes, total_len: int | None = None, max_bytes: int = MAX_STR_PREVIEW) -> str:
    """Format raw AionStr bytes as a safely escaped UTF-8 string (without outer quotes for GDB)."""
    if total_len is None:
        total_len = len(raw)
    if total_len < 0:
        return f"<invalid AionStr len={total_len}>"
    truncated = total_len > len(raw) or len(raw) > max_bytes
    chunk = raw[:max_bytes]
    out = []
    i = 0
    n = len(chunk)
    while i < n:
        b = chunk[i]
        if b == 0x0A:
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
    text = "".join(out)
    if truncated:
        return f"{text}... (len={total_len})"
    return text


def _is_pointer(val) -> bool:
    if gdb is not None:
        return val.type.strip_typedefs().code == gdb.TYPE_CODE_PTR
    return getattr(val, "is_pointer", False)


def _deref_body(val):
    if _is_pointer(val):
        if int(val) == 0:
            return None, True
        return val.dereference(), False
    return val, False


class AionStrPrinter:
    """GDB pretty-printer for AionStr."""

    def __init__(self, val):
        self.val = val

    def display_hint(self):
        return "string"

    def to_string(self):
        body, is_null = _deref_body(self.val)
        if is_null or body is None:
            return "<null AionStr>"
        length = int(body["len"])
        if length < 0:
            return f"<invalid AionStr len={length}>"
        if length == 0:
            return ""
        data_ptr = body["data"]
        if int(data_ptr) == 0:
            return f"<null AionStr len={length}>"
        to_read = min(length, MAX_STR_PREVIEW)
        if gdb is not None:
            mem = gdb.selected_inferior().read_memory(int(data_ptr), to_read)
            raw = mem.tobytes()
        else:
            raw = bytes(data_ptr.read_bytes(to_read))
        return format_aion_str_bytes(raw, total_len=length)


class AionSlicePrinter:
    """GDB pretty-printer for AionSlice* types."""

    def __init__(self, val):
        self.val = val

    def display_hint(self):
        return "array"

    def to_string(self):
        body, is_null = _deref_body(self.val)
        if is_null or body is None:
            return "nil"
        length = int(body["len"])
        cap = int(body["cap"])
        if length < 0:
            return f"<invalid AionSlice len={length}>"
        cap_desc = f"mmap={-cap}" if cap < 0 else f"cap={cap}"
        return f"AionSlice(len={length}, {cap_desc})"

    def children(self):
        body, is_null = _deref_body(self.val)
        if is_null or body is None:
            return
        length = int(body["len"])
        if length <= 0:
            return
        data_ptr = body["data"]
        if int(data_ptr) == 0:
            return
        limit = min(length, MAX_SLICE_CHILDREN)
        for i in range(limit):
            yield f"[{i}]", data_ptr[i]


def _lookup_internal_type(node_ptr):
    target_t = node_ptr.type.strip_typedefs().target()
    tag = (getattr(target_t, "tag", None) or getattr(target_t, "name", None) or "").strip()
    if tag.endswith("Node"):
        internal_name = tag[:-4] + "Internal"
        if gdb is not None:
            try:
                return gdb.lookup_type(f"struct {internal_name}").pointer()
            except gdb.error:
                try:
                    return gdb.lookup_type(internal_name).pointer()
                except gdb.error:
                    return None
        elif hasattr(node_ptr, "lookup_internal"):
            return node_ptr.lookup_internal(internal_name)
    return None


def _walk_btree(root_ptr, max_items: int) -> list[tuple]:
    if int(root_ptr) == 0:
        return []
    internal_ptr_type = _lookup_internal_type(root_ptr)
    entries: list[tuple] = []
    visited: set[int] = set()

    def walk(ptr, depth: int):
        if len(entries) >= max_items or depth > MAX_BTREE_DEPTH:
            return
        addr = int(ptr)
        if addr == 0 or addr in visited:
            return
        visited.add(addr)
        node = ptr.dereference()
        is_leaf = int(node["is_leaf"])
        count = int(node["count"])
        if count < 0 or count > BTREE_MAX_KEYS:
            return
        keys = node["keys"]
        vals = node["vals"]
        children = None
        if is_leaf == 0 and internal_ptr_type is not None:
            internal_node = ptr.cast(internal_ptr_type).dereference()
            children = internal_node["children"]
        for i in range(count):
            if children is not None and len(entries) < max_items:
                walk(children[i], depth + 1)
            if len(entries) >= max_items:
                return
            entries.append((keys[i], vals[i]))
        if children is not None and len(entries) < max_items:
            walk(children[count], depth + 1)

    walk(root_ptr, 0)
    return entries


class AionMapPrinter:
    """GDB pretty-printer for AionMap* CoW B-Tree types."""

    def __init__(self, val):
        self.val = val

    def display_hint(self):
        return "map"

    def to_string(self):
        body, is_null = _deref_body(self.val)
        if is_null or body is None:
            return "nil"
        length = int(body["len"])
        if length < 0:
            return f"<invalid AionMap len={length}>"
        return f"AionMap(len={length})"

    def children(self):
        body, is_null = _deref_body(self.val)
        if is_null or body is None:
            return
        entries = _walk_btree(body["root"], MAX_MAP_CHILDREN)
        for i, (k, v) in enumerate(entries):
            yield f"key[{i}]", k
            yield f"val[{i}]", v


SLICE_TYPE_REGEX = r"^(struct\s+)?AionSlice([A-Z][A-Za-z0-9_]*|_[A-Za-z0-9_]+)(\s*\*)?$"
MAP_TYPE_REGEX = r"^(struct\s+)?AionMap([A-Z][A-Za-z0-9_]*|_[A-Za-z0-9_]+)(\s*\*)?$"


def _type_name(val) -> str:
    t = val.type
    name = getattr(t, "name", None)
    if name:
        return name
    st = t.strip_typedefs()
    if _is_pointer(val):
        target = st.target()
        tname = getattr(target, "tag", None) or getattr(target, "name", None) or str(target)
        return f"{tname}*"
    return getattr(st, "tag", None) or str(st)


def lookup_aion_printer(val):
    name = _type_name(val)
    if name == "AionStr":
        return AionStrPrinter(val)
    if re.match(SLICE_TYPE_REGEX, name):
        # Match Body structs and slice handle pointers, not Node/Internal helpers.
        if not name.endswith(("Node", "Node*", "Internal", "Internal*")):
            return AionSlicePrinter(val)
    if re.match(MAP_TYPE_REGEX, name):
        if not name.endswith(("Node", "Node*", "Internal", "Internal*", "GetRes")):
            return AionMapPrinter(val)
    return None


def register_printers(objfile=None):
    if gdb is None:
        return
    gdb.printing.register_pretty_printer(objfile, lookup_aion_printer, replace=True)


if gdb is not None:
    register_printers()
