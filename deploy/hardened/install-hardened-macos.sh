#!/usr/bin/env bash
# Hardened §7 macOS LaunchDaemons installer (arXiv:2506.13246v1 §7).
# Creates dedicated non-interactive users (_nektarsigner, _nektarmem, _nektar), shared IPC group
# (_nektaripc), isolated 0750 socket dirs with kernel LOCAL_PEERCRED allowlists, 0700 state dirs,
# and installs RunAtLoad+KeepAlive LaunchDaemons under /Library/LaunchDaemons.
#
# Note on key sealing on macOS: daemon users have no interactive login Keychain session, so set
# NEKTAR_SIGNER_PASSPHRASE (or plug a Secure Enclave / YubiKey KeySealProvider) for passphrase-hkdf;
# otherwise nektar-signer uses owner-only file-key-0600 inside /var/db/nektar-signer/main.
set -euo pipefail

MODE="install"
BIN_DIR=""
OPERATOR_PUB=""
AGENT_USER=""
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --mode) MODE="$2"; shift 2 ;;
    --bin-dir) BIN_DIR="$2"; shift 2 ;;
    --operator-pubkey) OPERATOR_PUB="$2"; shift 2 ;;
    --agent-user) AGENT_USER="$2"; shift 2 ;;
    *) echo "Unknown flag: $1" >&2; exit 2 ;;
  esac
done

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "This installer is for macOS only (use install-hardened.sh on Linux/WSL2, install-hardened.ps1 on Windows)." >&2
  exit 2
fi
if [[ "$(id -u)" -ne 0 ]]; then
  echo "Run as root (sudo)." >&2
  exit 1
fi

if [[ "$MODE" == "uninstall" ]]; then
  for lbl in run.nektar.daemon run.nektar.memory run.nektar.signer; do
    launchctl bootout "system/$lbl" 2>/dev/null || true
    rm -f "/Library/LaunchDaemons/${lbl}.plist"
  done
  echo "Unloaded and removed Nektar LaunchDaemons. State dirs under /var/db/nektar* preserved."
  exit 0
fi

if [[ "$MODE" == "verify" ]]; then
  for lbl in run.nektar.signer run.nektar.memory run.nektar.daemon; do
    echo "=== STATUS $lbl ==="
    launchctl print "system/$lbl" | grep -E "state =|pid =" || true
  done
  ls -la /var/run/nektar/main/signer/signer.sock /var/run/nektar/main/memory/memory.sock /var/run/nektar/main/rules/rules.sock
  ls -ld /var/db/nektar-signer/main /var/db/nektar-memory/main /var/db/nektar/main
  echo "=== RED-TEAM DRILL (nobody) ==="
  for d in /var/db/nektar-signer/main /var/db/nektar-memory/main /var/db/nektar/main; do
    if su -m nobody -c "ls '$d'" >/dev/null 2>&1; then
      echo "FAIL: nobody could list $d" >&2; exit 1
    else
      echo "OK DENY nobody $d"
    fi
  done
  echo "=== AUTHORIZED PEER PROBES ==="
  su -m _nektarmem -c "python3 - <<'PY'
import socket, sys
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.settimeout(3)
s.connect('/var/run/nektar/main/signer/signer.sock')
s.sendall(b'GET /signer/v1/info HTTP/1.1\r\nHost: nektar-signer\r\nConnection: close\r\n\r\n')
data = s.recv(4096).decode(errors='replace')
print('MEM->SIGNER:', data.splitlines()[0])
sys.exit(0 if '200 OK' in data and '\"peerVerified\":true' in data and '\"operatorPubPinned\":true' in data else 1)
PY"
  su -m _nektar -c "python3 - <<'PY'
import socket, sys
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.settimeout(3)
try:
    s.connect('/var/run/nektar/main/signer/signer.sock')
    s.sendall(b'GET /signer/v1/info HTTP/1.1\r\nHost: nektar-signer\r\nConnection: close\r\n\r\n')
    d = s.recv(4096)
    sys.exit(0 if len(d) == 0 else 1)
except (ConnectionResetError, BrokenPipeError, PermissionError):
    sys.exit(0)
PY"
  echo "OK DENY _nektar->signer (LOCAL_PEERCRED allows _nektarmem only)"
  su -m _nektar -c "python3 - <<'PY'
import socket, sys
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.settimeout(3)
s.connect('/var/run/nektar/main/memory/memory.sock')
s.sendall(b'GET /v1/health HTTP/1.1\r\nHost: nektar-memory\r\nConnection: close\r\n\r\n')
data = s.recv(4096).decode(errors='replace')
print('RULES->MEMORY:', data.splitlines()[0])
assert '200 OK' in data and '\"identityPub\":\"\"' in data
PY"
  echo "=== ALL HARDENED MACOS CHECKS PASSED ==="
  exit 0
fi

# --- Install ---
if [[ -z "$OPERATOR_PUB" || ! "$OPERATOR_PUB" =~ ^(02|03)[0-9a-fA-F]{64}$ ]]; then
  echo "Pass --operator-pubkey <02/03 66-hex compressed cold operator pubkey>." >&2
  exit 2
fi
if [[ -z "$BIN_DIR" ]]; then
  echo "Pass --bin-dir <dir containing macOS nektar, nektar-memory, nektar-signer binaries>." >&2
  exit 2
fi

for b in nektar nektar-memory nektar-signer; do
  if [[ ! -f "$BIN_DIR/$b" ]]; then
    echo "Missing binary: $BIN_DIR/$b" >&2
    exit 1
  fi
  install -m 0755 -o root -g wheel "$BIN_DIR/$b" "/usr/local/bin/$b"
done

next_free_id() {
  local kind="$1"
  local id=470
  while dscl . -list "/${kind}" UniqueID 2>/dev/null | awk '{print $2}' | grep -qx "$id" || \
        dscl . -list "/${kind}" PrimaryGroupID 2>/dev/null | awk '{print $2}' | grep -qx "$id"; do
    id=$((id + 1))
  done
  echo "$id"
}

ensure_group() {
  local grp="$1"
  if ! dscl . -read "/Groups/$grp" >/dev/null 2>&1; then
    local gid
    gid="$(next_free_id Groups)"
    dscl . -create "/Groups/$grp"
    dscl . -create "/Groups/$grp" PrimaryGroupID "$gid"
    dscl . -create "/Groups/$grp" RealName "Nektar IPC Group"
  fi
}

ensure_user() {
  local usr="$1"
  local grp="$2"
  local gid
  gid="$(dscl . -read "/Groups/$grp" PrimaryGroupID | awk '{print $2}')"
  if ! dscl . -read "/Users/$usr" >/dev/null 2>&1; then
    local uid
    uid="$(next_free_id Users)"
    dscl . -create "/Users/$usr"
    dscl . -create "/Users/$usr" UniqueID "$uid"
    dscl . -create "/Users/$usr" PrimaryGroupID "$gid"
    dscl . -create "/Users/$usr" UserShell /usr/bin/false
    dscl . -create "/Users/$usr" NFSHomeDirectory /var/empty
    dscl . -create "/Users/$usr" RealName "Nektar Hardened Daemon ($usr)"
  fi
  dseditgroup -o edit -a "$usr" -t user "$grp"
}

ensure_group _nektaripc
ensure_user _nektarsigner _nektaripc
ensure_user _nektarmem _nektaripc
ensure_user _nektar _nektaripc

MEM_UID="$(id -u _nektarmem)"
RULES_UID="$(id -u _nektar)"
AGENT_ALLOW="$RULES_UID"
if [[ -n "$AGENT_USER" ]]; then
  if ! id -u "$AGENT_USER" >/dev/null 2>&1; then
    echo "Agent user '$AGENT_USER' does not exist." >&2
    exit 1
  fi
  dseditgroup -o edit -a "$AGENT_USER" -t user _nektaripc
  AGENT_UID="$(id -u "$AGENT_USER")"
  AGENT_ALLOW="${RULES_UID},${AGENT_UID}"
fi

install -d -m 0755 -o root -g _nektaripc /var/run/nektar /var/run/nektar/main
install -d -m 0750 -o _nektarsigner -g _nektaripc /var/run/nektar/main/signer
install -d -m 0750 -o _nektarmem -g _nektaripc /var/run/nektar/main/memory
install -d -m 0750 -o _nektar -g _nektaripc /var/run/nektar/main/rules

install -d -m 0700 -o _nektarsigner -g _nektaripc /var/db/nektar-signer/main
install -d -m 0700 -o _nektarmem -g _nektaripc /var/db/nektar-memory/main
install -d -m 0700 -o _nektar -g _nektaripc /var/db/nektar/main

render_plist() {
  local src="$1" dst="$2" allow="$3"
  sed \
    -e "s|__NEKTAR_OPERATOR_PUBKEY__|${OPERATOR_PUB}|g" \
    -e "s|__NEKTAR_ALLOW_UIDS__|${allow}|g" \
    "$src" > "$dst"
  chown root:wheel "$dst"
  chmod 0644 "$dst"
}

render_plist "$SCRIPT_DIR/launchd/run.nektar.signer.plist" /Library/LaunchDaemons/run.nektar.signer.plist "$MEM_UID"
render_plist "$SCRIPT_DIR/launchd/run.nektar.memory.plist" /Library/LaunchDaemons/run.nektar.memory.plist "$AGENT_ALLOW"
render_plist "$SCRIPT_DIR/launchd/run.nektar.daemon.plist" /Library/LaunchDaemons/run.nektar.daemon.plist "$AGENT_ALLOW"

for lbl in run.nektar.signer run.nektar.memory run.nektar.daemon; do
  launchctl bootout "system/$lbl" 2>/dev/null || true
  launchctl bootstrap system "/Library/LaunchDaemons/${lbl}.plist"
  sleep 2
done

echo "Installed and enabled Hardened §7 LaunchDaemons (RunAtLoad + KeepAlive on every macOS boot):"
echo "  _nektarsigner -> /var/run/nektar/main/signer/signer.sock (allow-uid=${MEM_UID} only)"
echo "  _nektarmem    -> /var/run/nektar/main/memory/memory.sock (allow-uid=${AGENT_ALLOW})"
echo "  _nektar       -> /var/run/nektar/main/rules/rules.sock (allow-uid=${AGENT_ALLOW})"
