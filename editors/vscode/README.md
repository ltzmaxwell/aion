# Aion Language Support for VS Code

Full Go-like IDE experience for **Aion (`.ao`)**, powered directly by `aionc lsp`.

## Features

- **Syntax Highlighting** for `.ao` and `aion.mod` (keywords, `mut`/`move`/`borrow`, `requires`/`ensures`/`invariant` contracts, capabilities `OS`/`Dir`/`Net`/`Clock`/`Rand`/`Spawn`/`IO`, types, builtins).
- **Jump In & Back** (aligned with Go + VSCodeVim navigation bindings):
  - **Go to Definition** (`gd` / `F12` / `Cmd+Click`) — functions, methods, structs, fields, enums, variants, interfaces, constants, locals, and cross-package imports (`std/*`, `packages/*`).
  - **Jump Back / Forward** (`Option+-` / `Option+Shift+-` via Vim `<C-o>` / `<C-i>`, or `Ctrl+-`) — standard jumplist navigation across files & packages.
  - **Find All References** (`gr` / `Shift+F12`) — workspace-wide references across packages.
  - **Go to Implementations** (`Cmd+Shift+I`) — jump between interfaces and implementing structs/methods.
  - **Call Hierarchy** (`Option+Shift+H` / `Shift+Alt+H`) — Incoming & Outgoing call trees.
  - **Go to Type Definition** — jump straight from any variable/field to its struct/enum/interface.
- **Hover** — full signatures, pass modes, `requires`/`ensures` contracts, evaluated `const`/`iota` values, struct fields + method list, and doc comments.
- **Outline & Breadcrumbs** (`Cmd+Shift+O`) and **Workspace Symbols** (`Cmd+T`).
- **Dot-Completion & Signature Help** — struct fields, methods, imported packages, enum variants, capability methods.
- **Inlay Hints** — inferred types on `:=` bindings (toggle via `aion.inlayHints.enabled`).
- **Rename** (`F2`), **Document Highlights**, **Folding Ranges**, and **Live Diagnostics**.

## Install

From the Aion repo root:

```bash
# Build ./bin/aionc and install the extension into ~/.vscode/extensions
make vscode-install

# Or build a standalone .vsix package (bin/aion-0.1.0.vsix) to install via "Install from VSIX..."
make vscode-vsix
```

Then reload VS Code (`Cmd+Shift+P` -> `Developer: Reload Window`).
