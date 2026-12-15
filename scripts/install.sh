#!/usr/bin/env sh
# Aion 10-Second Zero-Friction Installer (macOS & Linux)
# Verifies SHA-256 checksums fail-closed before extracting a single byte.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/ltzmaxwell/aion/main/scripts/install.sh | sh
#
# Environment overrides:
#   AION_VERSION=nightly          Release tag to install (default: nightly)
#   AION_REPO=ltzmaxwell/aion     GitHub repository
#   AION_INSTALL_DIR=$HOME/.aion  Root directory for bin/aionc + stdlib/
#   AION_BIN_DIR=$HOME/.local/bin Directory for the `aionc` symlink
#   AION_LOCAL_DIR=<dir>          Offline install from a local directory containing
#                                 aion-<os>-<arch>.tar.gz + SHA256SUMS.txt (used by CI tests)
set -eu

REPO="${AION_REPO:-ltzmaxwell/aion}"
VERSION="${AION_VERSION:-nightly}"
INSTALL_DIR="${AION_INSTALL_DIR:-$HOME/.aion}"
BIN_DIR="${AION_BIN_DIR:-$HOME/.local/bin}"
LOCAL_DIR="${AION_LOCAL_DIR:-}"

say() { printf '[aion-install] %s\n' "$*"; }
die() { printf '[aion-install] ERROR: %s\n' "$*" >&2; exit 1; }

detect_os() {
    case "$(uname -s)" in
        Darwin) echo "darwin" ;;
        Linux)  echo "linux" ;;
        *)      die "unsupported OS: $(uname -s) (use Windows release zip or 'make build' from source)" ;;
    esac
}

detect_arch() {
    case "$(uname -m)" in
        arm64|aarch64) echo "arm64" ;;
        x86_64|amd64)  echo "amd64" ;;
        *)             die "unsupported architecture: $(uname -m)" ;;
    esac
}

sha256_file() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    else
        die "neither sha256sum nor shasum found — refusing to install without SHA-256 verification"
    fi
}

download_file() {
    url="$1"
    dest="$2"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --retry 3 --retry-delay 2 "$url" -o "$dest"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO "$dest" "$url"
    else
        die "neither curl nor wget found"
    fi
}

OS="$(detect_os)"
ARCH="$(detect_arch)"
ASSET="aion-${OS}-${ARCH}.tar.gz"

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/aion_install.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT

TARBALL="$TMP_DIR/$ASSET"
SUMS="$TMP_DIR/SHA256SUMS.txt"

if [ -n "$LOCAL_DIR" ]; then
    say "Installing from local bundle directory: $LOCAL_DIR ($ASSET)"
    [ -f "$LOCAL_DIR/$ASSET" ] || die "missing $LOCAL_DIR/$ASSET"
    [ -f "$LOCAL_DIR/SHA256SUMS.txt" ] || die "missing $LOCAL_DIR/SHA256SUMS.txt"
    cp "$LOCAL_DIR/$ASSET" "$TARBALL"
    cp "$LOCAL_DIR/SHA256SUMS.txt" "$SUMS"
else
    BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
    say "Downloading ${ASSET} + SHA256SUMS.txt (${REPO}@${VERSION})..."
    download_file "${BASE_URL}/${ASSET}" "$TARBALL" || die "failed to download ${BASE_URL}/${ASSET} (try building from source: git clone https://github.com/${REPO}.git && make build)"
    download_file "${BASE_URL}/SHA256SUMS.txt" "$SUMS" || die "failed to download ${BASE_URL}/SHA256SUMS.txt"
fi

EXPECTED_SHA="$(awk -v asset="$ASSET" '$2 == asset || $2 == ("*" asset) { print $1; exit }' "$SUMS")"
[ -n "$EXPECTED_SHA" ] || die "SHA256SUMS.txt does not contain an entry for ${ASSET}"

ACTUAL_SHA="$(sha256_file "$TARBALL")"
if [ "$ACTUAL_SHA" != "$EXPECTED_SHA" ]; then
    die "SHA-256 checksum mismatch for ${ASSET}! expected=${EXPECTED_SHA} got=${ACTUAL_SHA}"
fi
say "SHA-256 verified: ${ACTUAL_SHA}"

STAGE="$TMP_DIR/stage"
mkdir -p "$STAGE"
tar -xzf "$TARBALL" -C "$STAGE"
[ -x "$STAGE/bin/aionc" ] || die "archive missing executable bin/aionc"
[ -d "$STAGE/stdlib" ] || die "archive missing stdlib/ directory"

mkdir -p "$INSTALL_DIR/bin" "$BIN_DIR"
CANON_INSTALL_BIN="$(cd "$INSTALL_DIR/bin" && pwd -P)"
CANON_BIN_DIR="$(cd "$BIN_DIR" && pwd -P)"
rm -rf "$INSTALL_DIR/stdlib.new" "$INSTALL_DIR/bin/aionc.new"
cp "$STAGE/bin/aionc" "$INSTALL_DIR/bin/aionc.new"
chmod 755 "$INSTALL_DIR/bin/aionc.new"
cp -R "$STAGE/stdlib" "$INSTALL_DIR/stdlib.new"
mv "$INSTALL_DIR/bin/aionc.new" "$INSTALL_DIR/bin/aionc"
rm -rf "$INSTALL_DIR/stdlib"
mv "$INSTALL_DIR/stdlib.new" "$INSTALL_DIR/stdlib"
if [ "$CANON_BIN_DIR" != "$CANON_INSTALL_BIN" ]; then
    ln -sf "$INSTALL_DIR/bin/aionc" "$BIN_DIR/aionc"
fi

INSTALLED_VER="$("$BIN_DIR/aionc" version)" || die "installed binary $BIN_DIR/aionc failed to run"
say "Installed: $(printf '%s\n' "$INSTALLED_VER" | head -n 1)"
if [ "$CANON_BIN_DIR" != "$CANON_INSTALL_BIN" ]; then
    say "Binary:    $BIN_DIR/aionc -> $INSTALL_DIR/bin/aionc"
else
    say "Binary:    $INSTALL_DIR/bin/aionc"
fi
say "Stdlib:    $INSTALL_DIR/stdlib"

case ":${PATH}:" in
    *":${BIN_DIR}:"*) ;;
    *)
        say "Add to your shell profile to use \`aionc\` directly:"
        printf '  export PATH="%s:$PATH"\n' "$BIN_DIR"
        ;;
esac

printf '\nNext steps:\n'
printf '  aionc init my-verified-app && cd my-verified-app\n'
printf '  aionc check --strict-caps --report ./core && aionc test --strict-caps ./core\n'
printf '  aionc mcp-sandbox --dir-ro . --dev --print-config   # Claude Code / Cursor MCP\n'
