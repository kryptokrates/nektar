#!/usr/bin/env bash
# Hardened §7 Linux / WSL2 installer (arXiv:2506.13246v1 §7).
# Creates dedicated non-root system accounts (nektarsigner, nektarmem, nektar), shared IPC group
# (nektar-ipc), isolated 0750 RuntimeDirectory sockets with kernel SO_PEERCRED allowlists,
# 0700 state dirs, and enables all 3 systemd units to auto-start on every boot.
set -euo pipefail

MODE="install"
BIN_DIR=""
OPERATOR_PUB=""
AGENT_USER=""
NETWORK="main"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --mode) MODE="$2"; shift 2 ;;
    --bin-dir) BIN_DIR="$2"; shift 2 ;;
    --operator-pubkey) OPERATOR_PUB="$2"; shift 2 ;;
    --agent-user) AGENT_USER="$2"; shift 2 ;;
    --network) NETWORK="$2"; shift 2 ;;
    *) echo "Unknown flag: $1" >&2; exit 2 ;;
  esac
done

if [[ "$(id -u)" -ne 0 ]]; then
  echo "Run as root (sudo)." >&2
  exit 1
fi

if [[ "$NETWORK" != "main" ]]; then
  echo "Note: systemd unit templates are currently pinned to --network main." >&2
  exit 2
fi

if [[ "$MODE" == "uninstall" ]]; then
  systemctl disable --now nektar.service nektar-memory.service nektar-signer.service 2>/dev/null || true
  rm -f /etc/systemd/system/nektar.service /etc/systemd/system/nektar-memory.service /etc/systemd/system/nektar-signer.service
  systemctl daemon-reload
  echo "Disabled and removed nektar systemd units. State dirs under /var/lib/nektar* preserved."
  exit 0
fi

if [[ "$MODE" == "verify" ]]; then
  for u in nektar-signer.service nektar-memory.service nektar.service; do
    echo "=== STATUS $u ==="
    systemctl is-enabled "$u"
    systemctl is-active "$u"
  done
  echo "=== SOCKETS ==="
  ls -la /run/nektar/main/signer/signer.sock /run/nektar/main/memory/memory.sock /run/nektar/main/rules/rules.sock
  echo "=== STATE DIRS ==="
  ls -ld /var/lib/nektar-signer/main /var/lib/nektar-memory/main /var/lib/nektar/main
  echo "=== RED-TEAM DRILL (nobody uid=65534) ==="
  for d in /var/lib/nektar-signer/main /var/lib/nektar-memory/main /var/lib/nektar/main; do
    if su -s /bin/sh nobody -c "ls '$d'" >/dev/null 2>&1; then
      echo "FAIL: nobody could list $d" >&2; exit 1
    else
      echo "OK DENY nobody $d"
    fi
  done
  if su -s /bin/sh nobody -c "test -r /run/nektar/main/signer/signer.sock" 2>/dev/null; then
    echo "FAIL: nobody can read signer.sock" >&2; exit 1
  else
    echo "OK DENY nobody signer.sock"
  fi
  echo "=== AUTHORIZED PEER PROBES ==="
  su -s /bin/sh nektarmem -c "python3 - <<'PY'
import socket, sys
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.settimeout(3)
s.connect('/run/nektar/main/signer/signer.sock')
s.sendall(b'GET /signer/v1/info HTTP/1.1\r\nHost: nektar-signer\r\nConnection: close\r\n\r\n')
data = s.recv(4096).decode(errors='replace')
print('MEM->SIGNER:', data.splitlines()[0], data.splitlines()[-1])
sys.exit(0 if '200 OK' in data and '\"peerVerified\":true' in data and '\"operatorPubPinned\":true' in data else 1)
PY"
  su -s /bin/sh nektar -c "python3 - <<'PY'
import socket, sys
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.settimeout(3)
try:
    s.connect('/run/nektar/main/signer/signer.sock')
    s.sendall(b'GET /signer/v1/info HTTP/1.1\r\nHost: nektar-signer\r\nConnection: close\r\n\r\n')
    d = s.recv(4096)
    sys.exit(0 if len(d) == 0 else 1)
except (ConnectionResetError, BrokenPipeError, PermissionError):
    sys.exit(0)
PY"
  echo "OK DENY nektar->signer (SO_PEERCRED strictly allows nektarmem only)"
  su -s /bin/sh nektar -c "python3 - <<'PY'
import socket, sys
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.settimeout(3)
s.connect('/run/nektar/main/memory/memory.sock')
s.sendall(b'GET /v1/health HTTP/1.1\r\nHost: nektar-memory\r\nConnection: close\r\n\r\n')
data = s.recv(4096).decode(errors='replace')
print('RULES->MEMORY:', data.splitlines()[0])
assert '200 OK' in data and '\"identityPub\":\"\"' in data
PY"
  echo "OK RULES->MEMORY keyless (identityPub empty)"
  echo "=== ALL HARDENED LINUX CHECKS PASSED ==="
  exit 0
fi

# --- Install ---
if [[ -z "$OPERATOR_PUB" || ! "$OPERATOR_PUB" =~ ^(02|03)[0-9a-fA-F]{64}$ ]]; then
  echo "Pass --operator-pubkey <02/03 66-hex compressed cold operator pubkey>." >&2
  exit 2
fi
if [[ -z "$BIN_DIR" ]]; then
  echo "Pass --bin-dir <dir containing Linux nektar, nektar-memory, nektar-signer binaries>." >&2
  exit 2
fi

for b in nektar nektar-memory nektar-signer; do
  if [[ ! -f "$BIN_DIR/$b" ]]; then
    echo "Missing binary: $BIN_DIR/$b" >&2
    exit 1
  fi
  install -m 0755 -o root -g root "$BIN_DIR/$b" "/usr/local/bin/$b"
done

groupadd --system nektar-ipc 2>/dev/null || true
for u in nektarsigner nektarmem nektar; do
  if ! id -u "$u" >/dev/null 2>&1; then
    useradd --system --no-create-home --shell /usr/sbin/nologin --gid nektar-ipc "$u"
  else
    usermod -a -G nektar-ipc "$u"
  fi
done

SIGNER_UID="$(id -u nektarsigner)"
MEM_UID="$(id -u nektarmem)"
RULES_UID="$(id -u nektar)"
AGENT_ALLOW="$RULES_UID"
if [[ -n "$AGENT_USER" ]]; then
  if ! id -u "$AGENT_USER" >/dev/null 2>&1; then
    echo "Agent user '$AGENT_USER' does not exist." >&2
    exit 1
  fi
  usermod -a -G nektar-ipc "$AGENT_USER"
  AGENT_UID="$(id -u "$AGENT_USER")"
  AGENT_ALLOW="${RULES_UID},${AGENT_UID}"
fi

mkdir -p /etc/nektar
chmod 0750 /etc/nektar

# Restrict signer strictly to nektarmem UID only (not even nektar or interactive agents!).
cat >/etc/nektar/signer.env <<EOF
NEKTAR_OPERATOR_PUBKEY=${OPERATOR_PUB}
NEKTAR_ALLOW_UIDS=${MEM_UID}
EOF
chown nektarsigner:nektar-ipc /etc/nektar/signer.env
chmod 0600 /etc/nektar/signer.env

cat >/etc/nektar/memory.env <<EOF
NEKTAR_ALLOW_UIDS=${AGENT_ALLOW}
EOF
chown nektarmem:nektar-ipc /etc/nektar/memory.env
chmod 0600 /etc/nektar/memory.env

cat >/etc/nektar/rules.env <<EOF
NEKTAR_OPERATOR_PUBKEY=${OPERATOR_PUB}
NEKTAR_ALLOW_UIDS=${AGENT_ALLOW}
EOF
chown nektar:nektar-ipc /etc/nektar/rules.env
chmod 0600 /etc/nektar/rules.env

install -m 0644 -o root -g root "$SCRIPT_DIR/systemd/nektar-signer.service" /etc/systemd/system/nektar-signer.service
install -m 0644 -o root -g root "$SCRIPT_DIR/systemd/nektar-memory.service" /etc/systemd/system/nektar-memory.service
install -m 0644 -o root -g root "$SCRIPT_DIR/systemd/nektar.service" /etc/systemd/system/nektar.service

# Ensure state dirs exist with strict 0700 ownership (matching systemd StateDirectory).
install -d -m 0700 -o nektarsigner -g nektar-ipc /var/lib/nektar-signer/main
install -d -m 0700 -o nektarmem -g nektar-ipc /var/lib/nektar-memory/main
install -d -m 0700 -o nektar -g nektar-ipc /var/lib/nektar/main

systemctl daemon-reload
systemctl enable nektar-signer.service nektar-memory.service nektar.service
systemctl restart nektar-signer.service
sleep 2
systemctl restart nektar-memory.service
sleep 2
systemctl restart nektar.service
sleep 2

echo "Installed and enabled Hardened §7 systemd services (auto-start on every WSL2/Linux boot):"
echo "  nektarsigner uid=${SIGNER_UID} -> /run/nektar/main/signer/signer.sock (allow-uid=${MEM_UID} only)"
echo "  nektarmem    uid=${MEM_UID}    -> /run/nektar/main/memory/memory.sock (allow-uid=${AGENT_ALLOW})"
echo "  nektar       uid=${RULES_UID}  -> /run/nektar/main/rules/rules.sock (allow-uid=${AGENT_ALLOW})"
