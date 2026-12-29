#!/usr/bin/env bash
set -euo pipefail

REPO="ohneRE-L/vps-monitoring"
BIN_URL="https://github.com/${REPO}/releases/latest/download/server-agent-linux"
SERVER_URL=""
AGENT_UID=""
AGENT_TOKEN=""
LISTEN_IP=""

while getopts "s:u:t:l:b:" opt; do
  case "$opt" in
    s) SERVER_URL="$OPTARG" ;;
    u) AGENT_UID="$OPTARG" ;;
    t) AGENT_TOKEN="$OPTARG" ;;
    l) LISTEN_IP="$OPTARG" ;;
    b) BIN_URL="$OPTARG" ;;
    *) echo "Usage: $0 -s <ws_url> -u <agent_uid> -t <agent_token> [-l <listen_ip>]"; exit 1 ;;
  esac
done

if [ -z "$SERVER_URL" ] || [ -z "$AGENT_UID" ] || [ -z "$AGENT_TOKEN" ]; then
  echo "Error: -s (server URL), -u (agent UID), and -t (agent token) are required."
  exit 1
fi

if [ "$(id -u)" -ne 0 ]; then
  echo "Please run as root (or via sudo)."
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
cat > /etc/server-agent/agent.env <<EOF
SERVER_URL=${SERVER_URL}
AGENT_UID=${AGENT_UID}
AGENT_TOKEN=${AGENT_TOKEN}
AGENT_LISTEN_IP=${LISTEN_IP}
EOF
chmod 0600 /etc/server-agent/agent.env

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
