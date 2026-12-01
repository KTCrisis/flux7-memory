#!/bin/sh
# Install mem7 from the latest GitHub release, and optionally run it as a
# shared daemon.
#
#   curl -fsSL https://raw.githubusercontent.com/KTCrisis/flux7-memory/main/install.sh | sh
#   curl -fsSL .../install.sh | sh -s -- --service        # + systemd user service
#   curl -fsSL .../install.sh | sh -s -- --system         # + system service (sudo)
#
# Options:
#   --prefix DIR     where the binary goes (default ~/.local/bin, /usr/local/bin as root)
#   --listen ADDR    address the service listens on (default 127.0.0.1:9070)
#   --service        install and start a systemd user service
#   --system         install and start a systemd system service (uses sudo)
#   --version vX.Y.Z install that release instead of the latest (v0.9.1 or later)
set -eu

REPO="KTCrisis/flux7-memory"

usage() {
  cat <<'USAGE'
install.sh [--prefix DIR] [--listen ADDR] [--service | --system] [--version vX.Y.Z]
  --prefix DIR     where mem7 goes (default ~/.local/bin, /usr/local/bin as root)
  --listen ADDR    address the service listens on (default 127.0.0.1:9070)
  --service        install and start a systemd user service
  --system         install and start a systemd system service (uses sudo)
  --version vX.Y.Z install that release instead of the latest (v0.9.1 or later)
USAGE
}
PREFIX=""
LISTEN="127.0.0.1:9070"
SERVICE=""
VERSION="${MEM7_VERSION:-}"

while [ $# -gt 0 ]; do
  case "$1" in
    --prefix)  PREFIX="$2"; shift 2 ;;
    --listen)  LISTEN="$2"; shift 2 ;;
    --service) SERVICE="user"; shift ;;
    --system)  SERVICE="system"; shift ;;
    --version) VERSION="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "install.sh: unknown option $1" >&2; exit 2 ;;
  esac
done

say() { printf '%s\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }

case "$(uname -s)" in
  Linux)  OS=linux ;;
  Darwin) OS=darwin ;;
  *) die "unsupported OS $(uname -s); on Windows download mem7_windows_amd64.zip from the releases page" ;;
esac
case "$(uname -m)" in
  x86_64|amd64)  ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "unsupported architecture $(uname -m)" ;;
esac

if [ -z "$PREFIX" ]; then
  if [ "$(id -u)" = 0 ]; then PREFIX=/usr/local/bin; else PREFIX="${HOME}/.local/bin"; fi
fi

ASSET="mem7_${OS}_${ARCH}.tar.gz"
if [ -n "$VERSION" ]; then
  URL="https://github.com/${REPO}/releases/download/${VERSION}/${ASSET}"
else
  URL="https://github.com/${REPO}/releases/latest/download/${ASSET}"
fi

command -v curl >/dev/null 2>&1 || die "curl is required"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

say "Downloading ${URL}"
curl -fsSL "$URL" -o "$TMP/mem7.tar.gz" || die "download failed: ${URL}"

# The release publishes checksums.txt next to the archives: the archive must
# match its line before anything is unpacked or installed.
SUMS_URL="${URL%/*}/checksums.txt"
curl -fsSL "$SUMS_URL" -o "$TMP/checksums.txt" || die "download failed: ${SUMS_URL}"
WANT="$(awk -v f="$ASSET" '$2 == f { print $1 }' "$TMP/checksums.txt")"
[ -n "$WANT" ] || die "${ASSET} is not listed in ${SUMS_URL}"
if command -v sha256sum >/dev/null 2>&1; then
  GOT="$(sha256sum "$TMP/mem7.tar.gz" | awk '{ print $1 }')"
elif command -v shasum >/dev/null 2>&1; then
  GOT="$(shasum -a 256 "$TMP/mem7.tar.gz" | awk '{ print $1 }')"
else
  die "sha256sum or shasum is required to verify the download"
fi
[ "$GOT" = "$WANT" ] || die "checksum mismatch for ${ASSET}: expected ${WANT}, got ${GOT}"
say "Checksum verified (sha256 ${WANT})"
tar -xzf "$TMP/mem7.tar.gz" -C "$TMP"
[ -f "$TMP/mem7" ] || die "mem7 missing from the archive"

mkdir -p "$PREFIX"
install -m 0755 "$TMP/mem7" "$PREFIX/mem7"
say "Installed $("$PREFIX/mem7" version) to ${PREFIX}"

case ":${PATH}:" in
  *":${PREFIX}:"*) ;;
  *) say "Note: ${PREFIX} is not on your PATH. Add it, for instance:"
     say "  echo 'export PATH=\"${PREFIX}:\$PATH\"' >> ~/.profile" ;;
esac

[ -n "$SERVICE" ] || {
  say ""
  say "Next: point Claude Code at it"
  say "  claude mcp add mem7 -- ${PREFIX}/mem7"
  say "Memories live in ~/.mem7 (MEM7_DIR to change). Docs: https://docs.flux7.art"
  exit 0
}

[ "$OS" = linux ] || die "--service and --system use systemd (Linux). On macOS run: mem7 serve --listen ${LISTEN}"
command -v systemctl >/dev/null 2>&1 || die "systemctl not found; run: mem7 serve --listen ${LISTEN}"

UNIT_EXEC="${PREFIX}/mem7 serve --listen ${LISTEN}"

if [ "$SERVICE" = user ]; then
  UNIT_DIR="${XDG_CONFIG_HOME:-${HOME}/.config}/systemd/user"
  mkdir -p "$UNIT_DIR"
  cat > "$UNIT_DIR/mem7.service" <<UNIT
[Unit]
Description=flux7-memory daemon (mem7)
Documentation=https://docs.flux7.art
After=network.target

[Service]
ExecStart=${UNIT_EXEC}
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
UNIT
  if systemctl --user daemon-reload 2>/dev/null && systemctl --user enable --now mem7; then
    say "Started the user service: systemctl --user status mem7"
    say "To keep it running after logout: loginctl enable-linger ${USER:-\$USER}"
  else
    die "the systemd user manager is not available here (common on WSL). Re-run with --system."
  fi
else
  command -v sudo >/dev/null 2>&1 || [ "$(id -u)" = 0 ] || die "--system needs root or sudo"
  SUDO=""; [ "$(id -u)" = 0 ] || SUDO=sudo
  RUN_AS="$(id -un)"
  $SUDO tee /etc/systemd/system/mem7.service >/dev/null <<UNIT
[Unit]
Description=flux7-memory daemon (mem7)
Documentation=https://docs.flux7.art
After=network.target

[Service]
User=${RUN_AS}
ExecStart=${UNIT_EXEC}
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
UNIT
  $SUDO systemctl daemon-reload
  $SUDO systemctl enable --now mem7
  say "Started the system service: systemctl status mem7"
fi

say ""
say "The daemon listens on ${LISTEN} without a token: keep it on loopback,"
say "or set MEM7_TOKEN in the unit before opening it to other hosts."
say "Claude Code finds the daemon by itself:"
say "  claude mcp add mem7 -- ${PREFIX}/mem7"
