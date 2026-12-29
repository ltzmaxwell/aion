"""GDB pretty-printers for Aion runtime types (`AionStr`, `AionSlice*`, `AionMap*`).

Supports:
  - AionStr       (UTF-8 string display with safe error handling & length cap)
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
    """Decode raw AionStr bytes cleanly without double-escaping printable characters."""
    if total_len is None:
        total_len = len(raw)
    if total_len < 0:
        return f"<invalid AionStr len={total_len}>"
    truncated = total_len > len(raw) or len(raw) > max_bytes
    chunk = raw[:max_bytes]
    text = chunk.decode("utf-8", errors="replace")
    if truncated:
        return f"{text}... (len={total_len})"
    return text


def _is_pointer(val) -> bool:
    if gdb is not None:
        return val.type.strip_typedefs().code == gdb.TYPE_CODE_PTR
    return getattr(val, "is_pointer", False)


def _deref_body(val):
    try:
        if _is_pointer(val):
            if int(val) == 0:
                return None, True, None
            return val.dereference(), False, None
        return val, False, None
    except Exception as exc:
        return None, False, f"<unreadable: {exc}>"


def _has_struct_fields(val, names: tuple[str, ...]) -> bool:
    try:
        t = val.type.strip_typedefs()
        if _is_pointer(val):
            t = t.target().strip_typedefs()
        if hasattr(t, "fields"):
            fnames = {getattr(f, "name", None) for f in t.fields()}
            return all(n in fnames for n in names)
    except Exception:
        pass
    # Fallback for mock objects without `.fields()`
    if _is_pointer(val):
        deref = getattr(val, "_deref", None)
        if deref is not None and hasattr(deref, "_fields"):
            return all(n in deref._fields for n in names)
    elif hasattr(val, "_fields"):
        return all(n in val._fields for n in names)
    return True


class AionStrPrinter:
    """GDB pretty-printer for AionStr."""

    def __init__(self, val):
        self.val = val
        self._is_valid_str = False

    def _inspect(self):
        body, is_null, err = _deref_body(self.val)
        if err is not None:
            return False, err
        if is_null or body is None:
            return False, "<null AionStr>"
        try:
            length = int(body["len"])
            if length < 0:
                return False, f"<invalid AionStr len={length}>"
            if length == 0:
                return True, ""
            data_ptr = body["data"]
            ptr_addr = int(data_ptr)
            if ptr_addr == 0:
                return False, f"<null AionStr len={length}>"
            to_read = min(length, MAX_STR_PREVIEW)
            if gdb is not None:
                if length <= MAX_STR_PREVIEW and hasattr(data_ptr, "lazy_string"):
                    return True, data_ptr.lazy_string(encoding="utf-8", length=length)
                mem = gdb.selected_inferior().read_memory(ptr_addr, to_read)
                raw = mem.tobytes()
            else:
                raw = bytes(data_ptr.read_bytes(to_read))
            return True, format_aion_str_bytes(raw, total_len=length)
        except Exception as exc:
            return False, f"<unreadable AionStr: {exc}>"

    def display_hint(self):
        ok, _ = self._inspect()
        return "string" if ok else None

    def to_string(self):
        _, res = self._inspect()
        return res


class AionSlicePrinter:
    """GDB pretty-printer for AionSlice* types."""

    def __init__(self, val):
        self.val = val

    def display_hint(self):
        return "array"

    def to_string(self):
        body, is_null, err = _deref_body(self.val)
        if err is not None:
            return f"<unreadable AionSlice: {err}>"
        if is_null or body is None:
            return "nil"
        try:
            length = int(body["len"])
            cap = int(body["cap"])
        except Exception as exc:
            return f"<unreadable AionSlice: {exc}>"
        if length < 0:
            return f"<invalid AionSlice len={length}>"
        cap_desc = f"mmap={-cap}" if cap < 0 else f"cap={cap}"
        return f"AionSlice(len={length}, {cap_desc})"

    def children(self):
        body, is_null, err = _deref_body(self.val)
        if err is not None or is_null or body is None:
            return
        try:
            length = int(body["len"])
            if length <= 0:
                return
            data_ptr = body["data"]
            if int(data_ptr) == 0:
                return
        except Exception:
            return
        limit = min(length, MAX_SLICE_CHILDREN)
        for i in range(limit):
            try:
                yield f"[{i}]", data_ptr[i]
            except Exception:
                return


def _lookup_internal_type(node_ptr):
    try:
        target_t = node_ptr.type.strip_typedefs().target()
    except Exception:
        return None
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
    try:
        if int(root_ptr) == 0:
            return []
    except Exception:
        return []
    internal_ptr_type = _lookup_internal_type(root_ptr)
    entries: list[tuple] = []
    visited: set[int] = set()

    def walk(ptr, depth: int):
        if len(entries) >= max_items or depth > MAX_BTREE_DEPTH:
            return
        try:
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
        except Exception:
            return
        for i in range(count):
            if children is not None and len(entries) < max_items:
                try:
                    walk(children[i], depth + 1)
                except Exception:
                    return
            if len(entries) >= max_items:
                return
            try:
                entries.append((keys[i], vals[i]))
            except Exception:
                return
        if children is not None and len(entries) < max_items:
            try:
                walk(children[count], depth + 1)
            except Exception:
                return

    walk(root_ptr, 0)
    return entries


class AionMapPrinter:
    """GDB pretty-printer for AionMap* CoW B-Tree types."""

    def __init__(self, val):
        self.val = val

    def display_hint(self):
        return "map"

    def to_string(self):
        body, is_null, err = _deref_body(self.val)
        if err is not None:
            return f"<unreadable AionMap: {err}>"
        if is_null or body is None:
            return "nil"
        try:
            length = int(body["len"])
        except Exception as exc:
            return f"<unreadable AionMap: {exc}>"
        if length < 0:
            return f"<invalid AionMap len={length}>"
        return f"AionMap(len={length})"

    def children(self):
        body, is_null, err = _deref_body(self.val)
        if err is not None or is_null or body is None:
            return
        try:
            root = body["root"]
        except Exception:
            return
        entries = _walk_btree(root, MAX_MAP_CHILDREN)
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
        if _has_struct_fields(val, ("len", "cap", "data")):
            return AionSlicePrinter(val)
    if re.match(MAP_TYPE_REGEX, name):
        if _has_struct_fields(val, ("len", "root")):
            return AionMapPrinter(val)
    return None


def register_printers(objfile=None):
    if gdb is None:
        return
    gdb.printing.register_pretty_printer(objfile, lookup_aion_printer, replace=True)


if gdb is not None:
    register_printers()
