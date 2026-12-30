# Aion Debugger Pretty-Printers (LLDB & GDB)

Pretty-printers and synthetic children providers for Aion's zero-GC C11 runtime types:

- `AionStr` — UTF-8 string preview with safe escaping and length caps
- `AionSlice*` (`[]u8`, `[]i64`, `[]str`, custom struct/enum slices) — `len`, `cap` / `mmap`, preview, and `[0]..[N-1]` children
- `AionMap*` (`Map[str, i64]`, `Map[str, str]`, custom CoW B-Tree maps) — `len` and deterministic in-order key/value traversal across leaf and multi-level internal B-Tree nodes

## Build with Debug Info

```bash
aionc build -g -o app main.ao
```

## LLDB (macOS & Linux)

Load per session:

```lldb
command script import tools/debug/aion_lldb.py
```

Or add that line to `~/.lldbinit` to enable automatically for all Aion binaries.

## GDB (Linux)

Load per session:

```gdb
source tools/debug/aion_gdb.py
```

Or add that line to `~/.gdbinit`.
