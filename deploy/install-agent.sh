#!/usr/bin/env bash
set -euo pipefail

REPO="ohneRE-L/vps-monitoring"
BIN_URL="https://github.com/${REPO}/releases/latest/download/server-agent-linux"
SERVER_URL=""
AGENT_UID=""
AGENT_TOKEN=""
LISTEN_IP=""
UNINSTALL=0
PURGE=0

ARGS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --uninstall) UNINSTALL=1; shift ;;
    --purge) PURGE=1; shift ;;
    *) ARGS+=("$1"); shift ;;
  esac
done
set -- ${ARGS[@]+"${ARGS[@]}"}

while getopts "s:u:t:l:b:" opt; do
  case "$opt" in
    s) SERVER_URL="$OPTARG" ;;
    u) AGENT_UID="$OPTARG" ;;
    t) AGENT_TOKEN="$OPTARG" ;;
    l) LISTEN_IP="$OPTARG" ;;
    b) BIN_URL="$OPTARG" ;;
    *) echo "Usage: $0 -s <ws_url> -u <agent_uid> -t <agent_token> [-l <listen_ip>] | --uninstall [--purge]"; exit 1 ;;
  esac
done

if [ "$(id -u)" -ne 0 ]; then
  echo "Please run as root (or via sudo)."
  exit 1
fi

if [ "$UNINSTALL" -eq 1 ]; then
  echo "Stopping and removing server-agent..."
  systemctl disable --now server-agent >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/server-agent.service /usr/local/bin/server-agent
  systemctl daemon-reload
  if [ "$PURGE" -eq 1 ]; then
    rm -rf /etc/server-agent /var/lib/server-agent
    if id -u server-agent >/dev/null 2>&1; then
      userdel server-agent >/dev/null 2>&1 || true
    fi
    echo "server-agent completely removed."
  else
    echo "server-agent removed. Data in /var/lib/server-agent and /etc/server-agent kept (use --purge to remove)."
  fi
  exit 0
fi

# Interactive fallback when run without required flags in a terminal
if { [ -z "$SERVER_URL" ] || [ -z "$AGENT_UID" ] || [ -z "$AGENT_TOKEN" ]; } && ( : </dev/tty ) 2>/dev/null; then
  if [ -z "$SERVER_URL" ]; then
    printf 'Server WebSocket URL (e.g. wss://monitor.example.com/ws/agent): ' > /dev/tty
    IFS= read -r SERVER_URL < /dev/tty || true
  fi
  if [ -z "$AGENT_UID" ]; then
    printf 'Agent UID: ' > /dev/tty
    IFS= read -r AGENT_UID < /dev/tty || true
  fi
  if [ -z "$AGENT_TOKEN" ]; then
    printf 'Agent Token: ' > /dev/tty
    IFS= read -rs AGENT_TOKEN < /dev/tty || true
    printf '\n' > /dev/tty
  fi
  if [ -z "$LISTEN_IP" ]; then
    DEF_IP="$(sed -nE 's/^[[:space:]]*AGENT_LISTEN_IP[[:space:]]*=(.*)$/\1/p' /etc/server-agent/agent.env 2>/dev/null | tail -n 1 || true)"
    if [ -z "$DEF_IP" ]; then DEF_IP="$(hostname -I 2>/dev/null | awk '{print $1}' || true)"; fi
    printf 'Listen IP for P2P [%s]: ' "$DEF_IP" > /dev/tty
    IFS= read -r LISTEN_IP < /dev/tty || true
    LISTEN_IP="${LISTEN_IP:-$DEF_IP}"
  fi
fi

if [ -z "$SERVER_URL" ] || [ -z "$AGENT_UID" ] || [ -z "$AGENT_TOKEN" ]; then
  echo "Error: -s (server URL), -u (agent UID), and -t (agent token) are required."
  exit 1
fi

if [[ "$SERVER_URL$AGENT_UID$AGENT_TOKEN$LISTEN_IP" == *$'\n'* || "$SERVER_URL$AGENT_UID$AGENT_TOKEN$LISTEN_IP" == *$'\r'* ]]; then
  echo "Agent settings must be single-line values." >&2
  exit 1
fi

ARCH="$(uname -m)"
if [ "$ARCH" != "x86_64" ] && [ "$ARCH" != "amd64" ]; then
  echo "Warning: prebuilt binary targets x86_64 (detected: $ARCH)"
fi

if ! id -u server-agent >/dev/null 2>&1; then
  useradd --system --user-group --home-dir /var/lib/server-agent --no-create-home --shell /usr/sbin/nologin server-agent
fi

echo "[1/4] Downloading server-agent..."
curl -fsSL "$BIN_URL" -o /usr/local/bin/server-agent.tmp
chmod 0755 /usr/local/bin/server-agent.tmp
mv /usr/local/bin/server-agent.tmp /usr/local/bin/server-agent

echo "[2/4] Writing /etc/server-agent/agent.env..."
install -d -m 0700 /etc/server-agent
umask 077
agent_env=/etc/server-agent/agent.env
tmp="$(mktemp /etc/server-agent/.agent.env.XXXXXX)"
if [ -f "$agent_env" ]; then
  sed -E '/^[[:space:]]*(SERVER_URL|AGENT_UID|AGENT_TOKEN|AGENT_LISTEN_IP)[[:space:]]*=/d' "$agent_env" > "$tmp"
  if [ -z "$LISTEN_IP" ]; then
    LISTEN_IP="$(sed -nE 's/^[[:space:]]*AGENT_LISTEN_IP[[:space:]]*=(.*)$/\1/p' "$agent_env" | tail -n 1)"
  fi
fi
printf '%s\n' "SERVER_URL=$SERVER_URL" "AGENT_UID=$AGENT_UID" "AGENT_TOKEN=$AGENT_TOKEN" "AGENT_LISTEN_IP=$LISTEN_IP" >> "$tmp"
mv -f "$tmp" "$agent_env"

echo "[3/4] Installing systemd unit /etc/systemd/system/server-agent.service..."
cat > /etc/systemd/system/server-agent.service <<'EOF'
[Unit]
Description=Server Infrastructure Monitoring Resident Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=server-agent
Group=server-agent
StateDirectory=server-agent
StateDirectoryMode=0700
Environment=AGENT_FILES_DIR=/var/lib/server-agent/files
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
UMask=0077
CapabilityBoundingSet=CAP_NET_RAW
AmbientCapabilities=CAP_NET_RAW
ExecStart=/usr/local/bin/server-agent
EnvironmentFile=-/etc/server-agent/agent.env
Environment=GOMAXPROCS=1
Environment=GOMEMLIMIT=45MiB
CPUQuota=20%
MemoryMax=64M
Restart=always
RestartSec=5s

[Install]
WantedBy=multi-user.target
EOF

echo "[4/4] Enabling and starting server-agent..."
systemctl daemon-reload
systemctl enable server-agent
systemctl restart server-agent
systemctl --no-pager --full status server-agent | head -n 12
