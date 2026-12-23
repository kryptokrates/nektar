#!/usr/bin/env sh
# nektar zero-Docker native installer (macOS & Linux):
#   curl -fsSL https://nektar.run/install.sh | sh
#   curl -fsSL https://nektar.run/install.sh | sh -s -- --testnet
#   curl -fsSL https://nektar.run/install.sh | sh -s -- --with-memory
#   curl -fsSL https://nektar.run/install.sh | sh -s -- --no-up
set -eu

BIN_DIR="${NEKTAR_BIN_DIR:-$HOME/.local/bin}"
DO_UP=1
EXPLICIT_UP=0
WITH_MEMORY=1
WITH_TUI=1
DO_SETUP=1
TARGET_NET=""
WALLET_MODE="${NEKTAR_WALLET:-}"
INSTALL_SERVICE=1

while [ "$#" -gt 0 ]; do
  case "$1" in
    --up|--start) DO_UP=1; EXPLICIT_UP=1 ;;
    --no-up|--binary-only) DO_UP=0; INSTALL_SERVICE=0 ;;
    --with-memory) WITH_MEMORY=1 ;;
    --no-memory) WITH_MEMORY=0; DO_SETUP=0 ;;
    --no-tui) WITH_TUI=0 ;;
    --no-setup) DO_SETUP=0 ;;
    --native) ;;
    --mainnet|--main) TARGET_NET="main" ;;
    --testnet|--test) TARGET_NET="testnet" ;;
    --wallet)
      shift
      WALLET_MODE="${1:-}"
      ;;
    --wallet=*)
      WALLET_MODE="${1#--wallet=}"
      ;;
    --confirm)
      shift
      ;;
    --confirm=*)
      ;;
    --install-service) INSTALL_SERVICE=1 ;;
    --no-service) INSTALL_SERVICE=0 ;;
    -h|--help)
      printf 'Usage: install.sh [--no-up] [--no-service] [--no-memory] [--no-tui] [--no-setup] [--testnet] [--mainnet]\n'
      printf '  default:           downloads verified nektar + nektar-memory + nektar-tui binaries, connects detected coding editors, and starts background daemons\n'
      printf '  --no-service:      do not register login autostart service (launchd / systemd --user)\n'
      printf '  --no-memory:       skip installing the nektar-memory companion and git-remote-nektar helpers\n'
      printf '  --no-tui:          skip installing the nektar-tui interactive terminal workspace binary\n'
      printf '  --no-setup:        skip running `nektar-memory setup` to auto-wire detected editors\n'
      printf '  --no-up:           install the binary only without starting the daemon\n'
      printf '  --testnet:         boot on BSV Testnet (:18430, isolated ~/.nektar/test)\n'
      printf '  --mainnet:         explicitly boot on BSV Mainnet (:18420, isolated ~/.nektar/main)\n'
      exit 0
      ;;
  esac
  shift
done

# Detect Windows POSIX shells (Git Bash / MSYS2 / MINGW / Cygwin) and delegate cleanly to the native Windows installer.
case "$(uname -s)" in
  MINGW*|MSYS*|CYGWIN*)
    printf '\n== Windows environment (%s) detected — launching native PowerShell installer ==\n' "$(uname -s)"
    ps_tmp="$(mktemp "${TMPDIR:-/tmp}/nektar-install.XXXXXX.ps1")"
    trap 'rm -f "$ps_tmp"' EXIT
    curl -fsSL https://nektar.run/install.ps1 -o "$ps_tmp"
    if command -v cygpath >/dev/null 2>&1; then
      ps_win="$(cygpath -w "$ps_tmp")"
    else
      ps_win="$ps_tmp"
    fi
    set -- -NoProfile -ExecutionPolicy Bypass -File "$ps_win"
    if [ "$DO_UP" = "0" ]; then
      set -- "$@" -NoUp
    elif [ "$EXPLICIT_UP" = "1" ]; then
      set -- "$@" -Up
    fi
    if [ "$TARGET_NET" = "main" ]; then
      set -- "$@" -Mainnet
    elif [ "$TARGET_NET" = "testnet" ]; then
      set -- "$@" -Testnet
    fi
    [ -n "$WALLET_MODE" ] && set -- "$@" -Wallet "$WALLET_MODE"
    if [ "$INSTALL_SERVICE" = "0" ]; then
      set -- "$@" -NoService
    fi
    if [ "$DO_SETUP" = "0" ]; then
      set -- "$@" -NoSetup
    fi
    if [ "$WITH_TUI" = "0" ]; then
      set -- "$@" -NoTUI
    fi
    if command -v pwsh.exe >/dev/null 2>&1; then
      pwsh.exe "$@"
    elif command -v powershell.exe >/dev/null 2>&1; then
      powershell.exe "$@"
    else
      printf 'ERROR: neither powershell.exe nor pwsh.exe found in PATH.\n' >&2
      exit 1
    fi
    # Install a Git Bash shim in ~/.local/bin/nektar so `nektar` works smoothly from POSIX shells too.
    win_exe="${NEKTAR_BIN_DIR:-${LOCALAPPDATA:-$HOME/AppData/Local}/nektar}/nektar.exe"
    if command -v cygpath >/dev/null 2>&1; then
      win_exe_posix="$(cygpath -u "$win_exe")"
    else
      win_exe_posix="$win_exe"
    fi
    mkdir -p "$BIN_DIR"
    cat > "$BIN_DIR/nektar" <<EOF
#!/usr/bin/env sh
exec "$win_exe_posix" "\$@"
EOF
    chmod 755 "$BIN_DIR/nektar" 2>/dev/null || true
    case ":${PATH}:" in
      *":${BIN_DIR}:"*) ;;
      *)
        printf '\nNote: open a new Git Bash terminal or run:\n  export PATH="%s:$PATH"\n  (or invoke directly: "%s")\n' "$BIN_DIR" "$win_exe_posix"
        ;;
    esac
    exit 0
    ;;
esac

mkdir -p "$BIN_DIR"

printf '\n== nektar install (native single static Go binary — zero Docker, zero Node.js) ==\n'
os="$(uname -s | tr '[:upper:]' '[:lower:]')"
arch="$(uname -m)"
case "${os}-${arch}" in
  linux-x86_64|linux-amd64) asset="nektar-linux-amd64.tar.gz" ;;
  linux-aarch64|linux-arm64) asset="nektar-linux-arm64.tar.gz" ;;
  darwin-arm64|darwin-aarch64) asset="nektar-darwin-arm64.tar.gz" ;;
  darwin-x86_64|darwin-amd64) asset="nektar-darwin-amd64.tar.gz" ;;
  *)
    printf 'No prebuilt binary for %s-%s — build from source with `go build -o %s/nektar ./cmd/nektar`.\n' "$os" "$arch" "$BIN_DIR" >&2
    exit 1
    ;;
esac
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
release_tag="${NEKTAR_VERSION:-v1.3.0-rc.2}"
base_dl="${NEKTAR_RELEASE_BASE_URL:-https://github.com/kryptokrates/nektar/releases/download/$release_tag}"
printf -- '-- downloading %s and SHA256SUMS from release source\n' "$asset"
curl -fsSL "$base_dl/$asset" -o "$tmp/$asset"
if ! curl -fsSL "$base_dl/SHA256SUMS" -o "$tmp/SHA256SUMS"; then
  printf 'ERROR: failed to download SHA256SUMS — refusing unverified binary\n' >&2
  exit 1
fi
want_sum="$(awk -v f="$asset" '$2 == f || $2 == ("*" f) { print $1; exit }' "$tmp/SHA256SUMS")"
if [ -z "$want_sum" ]; then
  printf 'ERROR: %s missing from SHA256SUMS — refusing unverified binary\n' "$asset" >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  got_sum="$(sha256sum "$tmp/$asset" | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
  got_sum="$(shasum -a 256 "$tmp/$asset" | awk '{print $1}')"
else
  printf 'ERROR: neither sha256sum nor shasum is installed — cannot verify binary integrity\n' >&2
  exit 1
fi
if [ "$got_sum" != "$want_sum" ]; then
  printf 'ERROR: SHA-256 mismatch for %s (got %s, want %s)\n' "$asset" "$got_sum" "$want_sum" >&2
  exit 1
fi
printf '✓ verified SHA-256 checksum for %s\n' "$asset"
tar -xzf "$tmp/$asset" -C "$tmp"
chmod 755 "$tmp/nektar"
if curl -fsSL "$base_dl/SHA256SUMS.ed25519" -o "$tmp/SHA256SUMS.ed25519" 2>/dev/null; then
  "$tmp/nektar" version --verify-sums "$tmp/SHA256SUMS" "$tmp/SHA256SUMS.ed25519"
elif [ "${NEKTAR_REQUIRE_RELEASE_SIG:-1}" != "0" ]; then
  # Tagged releases always ship SHA256SUMS.ed25519 — a missing signature is treated as tampering.
  printf 'ERROR: SHA256SUMS.ed25519 missing from release — refusing unsigned binary (set NEKTAR_REQUIRE_RELEASE_SIG=0 to override)\n' >&2
  exit 1
fi
if [ -x "$BIN_DIR/nektar" ]; then
  # Stop any running background daemon so reinstalling never leaves an old binary/UI bound to :18420/:18430.
  "$BIN_DIR/nektar" down --network testnet >/dev/null 2>&1 || "$BIN_DIR/nektar" stop --network testnet >/dev/null 2>&1 || true
  "$BIN_DIR/nektar" down --network main >/dev/null 2>&1 || "$BIN_DIR/nektar" stop --network main >/dev/null 2>&1 || true
fi
install -m 755 "$tmp/nektar" "$BIN_DIR/nektar"
ver_line="$("$BIN_DIR/nektar" version 2>/dev/null | head -n 1 || true)"
if [ -n "$ver_line" ]; then
  printf '✓ installed native %s → %s/nektar\n' "$ver_line" "$BIN_DIR"
else
  printf '✓ installed native nektar → %s/nektar\n' "$BIN_DIR"
fi

persist_path() {
  rc_file="$1"
  [ -n "$rc_file" ] || return 0
  if [ -f "$rc_file" ] && grep -F "$BIN_DIR" "$rc_file" >/dev/null 2>&1; then
    return 0
  fi
  printf '\n# Added by nektar installer\nexport PATH="%s:$PATH"\n' "$BIN_DIR" >> "$rc_file" 2>/dev/null || return 0
  printf '✓ added %s to PATH in %s\n' "$BIN_DIR" "$rc_file"
}

PATH_UPDATED=0
case ":${PATH}:" in
  *":${BIN_DIR}:"*) ;;
  *)
    PATH="$BIN_DIR:$PATH"
    export PATH
    PATH_UPDATED=1
    user_shell="$(basename "${SHELL:-sh}")"
    case "$user_shell" in
      zsh) persist_path "$HOME/.zshrc" ;;
      bash)
        if [ -f "$HOME/.bashrc" ]; then
          persist_path "$HOME/.bashrc"
        else
          persist_path "$HOME/.profile"
        fi
        ;;
      *) persist_path "$HOME/.profile" ;;
    esac
    ;;
esac

if [ "$WITH_MEMORY" = "1" ]; then
  case "${os}-${arch}" in
    linux-x86_64|linux-amd64) mem_arc="nektar-memory-linux-amd64.tar.gz" ;;
    linux-aarch64|linux-arm64) mem_arc="nektar-memory-linux-arm64.tar.gz" ;;
    darwin-arm64|darwin-aarch64) mem_arc="nektar-memory-darwin-arm64.tar.gz" ;;
    darwin-x86_64|darwin-amd64) mem_arc="nektar-memory-darwin-amd64.tar.gz" ;;
    *) mem_arc="" ;;
  esac
  if [ -n "$mem_arc" ]; then
    mem_base_dl="${NEKTAR_MEMORY_RELEASE_BASE_URL:-https://github.com/kryptokrates/nektar-memory/releases/download/$release_tag}"
    mem_url="${mem_base_dl}/${mem_arc}"
    mem_sums_url="${mem_base_dl}/SHA256SUMS"
    if curl -fsSL "$mem_url" -o "$tmp/$mem_arc" 2>/dev/null; then
      if ! curl -fsSL "$mem_sums_url" -o "$tmp/nektar-memory-SHA256SUMS"; then
        printf 'ERROR: failed to download nektar-memory SHA256SUMS — refusing unverified companion binary\n' >&2
        exit 1
      fi
      mem_want="$(awk -v f="$mem_arc" '$2 == f || $2 == ("*" f) { print $1; exit }' "$tmp/nektar-memory-SHA256SUMS")"
      if [ -z "$mem_want" ]; then
        printf 'ERROR: %s missing from nektar-memory SHA256SUMS — refusing unverified companion binary\n' "$mem_arc" >&2
        exit 1
      fi
      if command -v sha256sum >/dev/null 2>&1; then
        mem_got="$(sha256sum "$tmp/$mem_arc" | awk '{print $1}')"
      else
        mem_got="$(shasum -a 256 "$tmp/$mem_arc" | awk '{print $1}')"
      fi
      if [ "$mem_got" != "$mem_want" ]; then
        printf 'ERROR: SHA-256 mismatch for %s (got %s, want %s)\n' "$mem_arc" "$mem_got" "$mem_want" >&2
        exit 1
      fi
      printf '✓ verified SHA-256 checksum for %s\n' "$mem_arc"
      if [ -x "$BIN_DIR/nektar-memory" ]; then
        "$BIN_DIR/nektar-memory" down >/dev/null 2>&1 || true
      fi
      tar -xzf "$tmp/$mem_arc" -C "$tmp" nektar-memory
      install -m 755 "$tmp/nektar-memory" "$BIN_DIR/nektar-memory"
      "$BIN_DIR/nektar-memory" remote-install >/dev/null 2>&1 || true
      printf '✓ installed companion nektar-memory + git-remote-nektar → %s\n' "$BIN_DIR"
    fi
  fi
fi

if [ "$WITH_TUI" = "1" ]; then
  case "${os}-${arch}" in
    linux-x86_64|linux-amd64) tui_arc="nektar-tui-linux-amd64.tar.gz" ;;
    linux-aarch64|linux-arm64) tui_arc="nektar-tui-linux-arm64.tar.gz" ;;
    darwin-arm64|darwin-aarch64) tui_arc="nektar-tui-darwin-arm64.tar.gz" ;;
    darwin-x86_64|darwin-amd64) tui_arc="nektar-tui-darwin-amd64.tar.gz" ;;
    *) tui_arc="" ;;
  esac
  if [ -n "$tui_arc" ]; then
    tui_base_dl="${NEKTAR_TUI_RELEASE_BASE_URL:-https://github.com/kryptokrates/nektar-tui/releases/latest/download}"
    tui_url="${tui_base_dl}/${tui_arc}"
    tui_sums_url="${tui_base_dl}/SHA256SUMS"
    if curl -fsSL "$tui_url" -o "$tmp/$tui_arc" 2>/dev/null; then
      if ! curl -fsSL "$tui_sums_url" -o "$tmp/nektar-tui-SHA256SUMS"; then
        printf 'ERROR: failed to download nektar-tui SHA256SUMS — refusing unverified companion binary\n' >&2
        exit 1
      fi
      tui_want="$(awk -v f="$tui_arc" '$2 == f || $2 == ("*" f) { print $1; exit }' "$tmp/nektar-tui-SHA256SUMS")"
      if [ -z "$tui_want" ]; then
        printf 'ERROR: %s missing from nektar-tui SHA256SUMS — refusing unverified companion binary\n' "$tui_arc" >&2
        exit 1
      fi
      if command -v sha256sum >/dev/null 2>&1; then
        tui_got="$(sha256sum "$tmp/$tui_arc" | awk '{print $1}')"
      else
        tui_got="$(shasum -a 256 "$tmp/$tui_arc" | awk '{print $1}')"
      fi
      if [ "$tui_got" != "$tui_want" ]; then
        printf 'ERROR: SHA-256 mismatch for %s (got %s, want %s)\n' "$tui_arc" "$tui_got" "$tui_want" >&2
        exit 1
      fi
      printf '✓ verified SHA-256 checksum for %s\n' "$tui_arc"
      tar -xzf "$tmp/$tui_arc" -C "$tmp" nektar-tui
      install -m 755 "$tmp/nektar-tui" "$BIN_DIR/nektar-tui"
      printf '✓ installed companion nektar-tui → %s/nektar-tui\n' "$BIN_DIR"
    fi
  fi
fi

if [ "$DO_UP" = "1" ]; then
  set -- up
  if [ -n "$TARGET_NET" ]; then
    set -- "$@" --network "$TARGET_NET"
  fi
  if [ -n "$WALLET_MODE" ]; then
    set -- "$@" --wallet "$WALLET_MODE"
  fi
  if [ "$INSTALL_SERVICE" = "1" ]; then
    set -- "$@" --install-service
  fi
  "$BIN_DIR/nektar" "$@"
  if [ "$DO_SETUP" = "1" ]; then
    "$BIN_DIR/nektar" setup || true
  fi
else
  printf '\nNext:\n'
  printf '  nektar               # open interactive terminal workspace (Brain · Rules · Receipts · History · Agents · Settings)\n'
  printf '  nektar setup         # connect Claude Code, Cursor, Codex, Gemini, OpenClaw & Hermes + arm baseline Rules\n'
  printf '  nektar demo -open    # run the 60-second Brain + Rules live showcase\n\n'
fi

if [ "$PATH_UPDATED" = "1" ]; then
  if [ -d /usr/local/bin ] && [ -w /usr/local/bin ] && [ "$BIN_DIR" != "/usr/local/bin" ]; then
    ln -sf "$BIN_DIR/nektar" /usr/local/bin/nektar 2>/dev/null && PATH_UPDATED=0 || true
    if [ -x "$BIN_DIR/nektar-tui" ]; then
      ln -sf "$BIN_DIR/nektar-tui" /usr/local/bin/nektar-tui 2>/dev/null || true
    fi
  fi
fi

if command -v hermes >/dev/null 2>&1; then
  printf '\nHermes Agent detected! Enable the Nektar plugin in one command:\n'
  printf '  hermes plugins install kryptokrates/nektar-hermes --enable\n\n'
fi

if [ "$PATH_UPDATED" = "1" ]; then
  printf 'Note: to run `nektar` in this terminal immediately, run:\n  export PATH="%s:$PATH"\n\n' "$BIN_DIR"
fi
