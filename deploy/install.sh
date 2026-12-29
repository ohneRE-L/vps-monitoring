#!/usr/bin/env bash
set -euo pipefail

REPO="ohneRE-L/vps-monitoring"
APP_DIR="/opt/server-monitor"
SERVER_ENV_DIR="/etc/server-monitor"
SERVER_ENV="${SERVER_ENV_DIR}/server.env"
SERVER_UNIT="/etc/systemd/system/server-monitor.service"
SERVER_BIN_URL="https://github.com/${REPO}/releases/latest/download/server-linux"

AGENT_BIN="/usr/local/bin/server-agent"
AGENT_ENV_DIR="/etc/server-agent"
AGENT_ENV="${AGENT_ENV_DIR}/agent.env"
AGENT_UNIT="/etc/systemd/system/server-agent.service"
AGENT_DATA_DIR="/var/lib/server-agent"
AGENT_USER="server-agent"
AGENT_BIN_URL="https://github.com/${REPO}/releases/latest/download/server-agent-linux"

NGINX_AVAIL="/etc/nginx/sites-available/infrapulse"
NGINX_ENABLED="/etc/nginx/sites-enabled/infrapulse"

require_root() {
  if [ "$(id -u)" -ne 0 ]; then
    echo "Ошибка: запустите скрипт от root (через sudo)." >&2
    exit 1
  fi
}

has_tty() {
  [ -r /dev/tty ] && [ -w /dev/tty ]
}

ask() {
  local prompt="$1" def="${2:-}" ans=""
  if ! has_tty; then
    printf '%s' "$def"
    return
  fi
  if [ -n "$def" ]; then
    printf '%s [%s]: ' "$prompt" "$def" > /dev/tty
  else
    printf '%s: ' "$prompt" > /dev/tty
  fi
  IFS= read -r ans < /dev/tty || true
  printf '%s' "${ans:-$def}"
}

ask_secret() {
  local prompt="$1" ans=""
  if ! has_tty; then
    return
  fi
  printf '%s: ' "$prompt" > /dev/tty
  IFS= read -rs ans < /dev/tty || true
  printf '\n' > /dev/tty
  printf '%s' "$ans"
}

ask_yn() {
  local prompt="$1" def="${2:-n}" ans="" hint="[y/N]"
  [ "$def" = "y" ] && hint="[Y/n]"
  if ! has_tty; then
    [ "$def" = "y" ]
    return
  fi
  printf '%s %s: ' "$prompt" "$hint" > /dev/tty
  IFS= read -r ans < /dev/tty || true
  ans="${ans:-$def}"
  case "$ans" in
    y|Y|yes|YES|д|Д|да|ДА) return 0 ;;
    *) return 1 ;;
  esac
}

urlencode() {
  local val="$1"
  if command -v python3 >/dev/null 2>&1; then
    python3 -c 'import urllib.parse,sys; print(urllib.parse.quote(sys.argv[1], safe=""))' "$val"
  else
    printf '%s' "$val"
  fi
}

check_arch() {
  local arch
  arch="$(uname -m)"
  if [ "$arch" != "x86_64" ] && [ "$arch" != "amd64" ]; then
    echo "Предупреждение: готовый бинарник собран для x86_64 (обнаружено: $arch)." >&2
  fi
}

apt_install() {
  if command -v apt-get >/dev/null 2>&1; then
    DEBIAN_FRONTEND=noninteractive apt-get update -qq
    DEBIAN_FRONTEND=noninteractive apt-get install -y "$@"
  else
    echo "Установите пакеты вручную (apt-get не найден): $*" >&2
    exit 1
  fi
}

write_agent_unit() {
  cat > "$AGENT_UNIT" <<'EOF'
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
}

install_agent() {
  local server_url="$1" uid="$2" token="$3" listen_ip="${4:-}" bin_url="${5:-$AGENT_BIN_URL}"
  if [ -z "$server_url" ] || [ -z "$uid" ] || [ -z "$token" ]; then
    echo "Ошибка: требуются SERVER_URL, AGENT_UID и AGENT_TOKEN." >&2
    exit 1
  fi
  check_arch
  if ! id -u "$AGENT_USER" >/dev/null 2>&1; then
    useradd --system --user-group --home-dir "$AGENT_DATA_DIR" --no-create-home --shell /usr/sbin/nologin "$AGENT_USER"
  fi
  echo "[1/4] Скачивание server-agent..."
  curl -fsSL "$bin_url" -o "${AGENT_BIN}.tmp"
  chmod 0755 "${AGENT_BIN}.tmp"
  mv "${AGENT_BIN}.tmp" "$AGENT_BIN"

  echo "[2/4] Запись ${AGENT_ENV}..."
  install -d -m 0700 "$AGENT_ENV_DIR"
  umask 077
  cat > "$AGENT_ENV" <<EOF
SERVER_URL=${server_url}
AGENT_UID=${uid}
AGENT_TOKEN=${token}
AGENT_LISTEN_IP=${listen_ip}
EOF
  chmod 0600 "$AGENT_ENV"

  echo "[3/4] Установка systemd-службы ${AGENT_UNIT}..."
  write_agent_unit

  echo "[4/4] Запуск server-agent..."
  systemctl daemon-reload
  systemctl enable server-agent
  systemctl restart server-agent
  systemctl --no-pager --full status server-agent | head -n 12 || true
  echo ""
  echo "Агент установлен. Логи: sudo journalctl -u server-agent -f"
}

uninstall_agent() {
  local purge="${1:-0}"
  echo "Остановка и удаление службы server-agent..."
  systemctl disable --now server-agent >/dev/null 2>&1 || true
  rm -f "$AGENT_UNIT" "$AGENT_BIN"
  systemctl daemon-reload
  if [ "$purge" -eq 1 ]; then
    echo "Полная очистка конфигурации и данных агента..."
    rm -rf "$AGENT_ENV_DIR" "$AGENT_DATA_DIR"
    if id -u "$AGENT_USER" >/dev/null 2>&1; then
      userdel "$AGENT_USER" >/dev/null 2>&1 || true
    fi
    echo "Агент полностью удалён."
  else
    echo "Бинарник и служба удалены. Конфиг (${AGENT_ENV_DIR}) и файлы (${AGENT_DATA_DIR}) сохранены."
    echo "Для полной очистки запустите с флагом --purge."
  fi
}

setup_nginx() {
  local domain="$1" port="$2" email="${3:-}"
  echo "Настройка Nginx для ${domain}..."
  local pkgs=(nginx)
  [ -n "$email" ] && pkgs+=(certbot python3-certbot-nginx)
  apt_install "${pkgs[@]}"
  install -d -m 0755 /etc/nginx/sites-available /etc/nginx/sites-enabled
  cat > "$NGINX_AVAIL" <<EOF
server {
    listen 80;
    server_name ${domain};

    location / {
        proxy_pass http://127.0.0.1:${port};
        proxy_http_version 1.1;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "upgrade";
    }
}
EOF
  ln -sf "$NGINX_AVAIL" "$NGINX_ENABLED"
  nginx -t
  systemctl reload nginx
  if [ -n "$email" ]; then
    certbot --nginx -d "$domain" --non-interactive --agree-tos -m "$email" --redirect
  else
    echo "Для выпуска HTTPS/WSS выполните: sudo certbot --nginx -d ${domain}"
  fi
}

install_server() {
  local mode="auto" port="8090" db_mode="" domain="" email="" admin_pass="" with_agent=1 listen_addr="" bin_url="$SERVER_BIN_URL"
  local upgrading=0

  while [ $# -gt 0 ]; do
    case "$1" in
      --auto) mode="auto"; shift ;;
      --manual) mode="manual"; shift ;;
      --port) port="$2"; shift 2 ;;
      --db) db_mode="$2"; shift 2 ;;
      --domain) domain="$2"; shift 2 ;;
      --email) email="$2"; shift 2 ;;
      --admin-pass) admin_pass="$2"; shift 2 ;;
      --with-agent) with_agent=1; shift ;;
      --no-agent) with_agent=0; shift ;;
      --bin-url) bin_url="$2"; shift 2 ;;
      -h|--help)
        cat <<'HELP'
Использование:
  install.sh server [--auto | --manual] [параметры]
    --port <порт>          Порт веб-панели (по умолчанию: 8090)
    --db <docker|local>    PostgreSQL через Docker или локальный пакет apt
    --domain <домен>       Настроить reverse-proxy Nginx для домена
    --email <email>        Выпустить TLS-сертификат через certbot (вместе с --domain)
    --admin-pass <пароль>  Пароль администратора admin (12..72 байт, только для новой БД)
    --with-agent           Установить и подключить локальный агент (по умолчанию)
    --no-agent             Не устанавливать локальный агент
    --bin-url <url>        Переопределить URL бинарника server-linux
HELP
        return 0
        ;;
      *) echo "Неизвестный параметр server: $1" >&2; exit 1 ;;
    esac
  done

  if [ -f "$SERVER_ENV" ]; then
    upgrading=1
  fi

  if [ "$mode" = "manual" ]; then
    port="$(ask 'Порт центрального сервера' "$port")"
    if [ "$upgrading" -eq 0 ]; then
      if [ -z "$db_mode" ]; then
        if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
          db_mode="$(ask 'Способ PostgreSQL (docker/local)' 'docker')"
        else
          db_mode="$(ask 'Способ PostgreSQL (docker/local)' 'local')"
        fi
      fi
      if [ -z "$admin_pass" ]; then
        while true; do
          admin_pass="$(ask_secret 'Пароль admin (12..72 символа, Enter — сгенерировать автоматически)')"
          if [ -z "$admin_pass" ]; then
            break
          fi
          local len
          len="$(LC_ALL=C printf '%s' "$admin_pass" | wc -c)"
          if [ "$len" -ge 12 ] && [ "$len" -le 72 ]; then
            break
          fi
          echo "Пароль должен быть от 12 до 72 байт (сейчас: $len)." > /dev/tty
        done
      fi
    fi
    if [ -z "$domain" ] && ask_yn 'Настроить Nginx reverse-proxy для домена?' 'n'; then
      domain="$(ask 'Домен (например monitor.example.com)' '')"
      if [ -n "$domain" ]; then
        email="$(ask 'Email для Let'\''s Encrypt (пусто — без certbot)' '')"
      fi
    fi
    if ask_yn 'Установить и подключить локальный агент на этом сервере?' 'y'; then
      with_agent=1
    else
      with_agent=0
    fi
  fi

  if ! [[ "$port" =~ ^[0-9]+$ ]] || [ "$port" -lt 1 ] || [ "$port" -gt 65535 ]; then
    echo "Ошибка: некорректный порт: $port" >&2
    exit 1
  fi
  if [ -n "$admin_pass" ]; then
    local len
    len="$(LC_ALL=C printf '%s' "$admin_pass" | wc -c)"
    if [ "$len" -lt 12 ] || [ "$len" -gt 72 ]; then
      echo "Ошибка: пароль admin должен быть от 12 до 72 байт." >&2
      exit 1
    fi
  fi

  check_arch
  echo "[1/5] Проверка зависимостей..."
  local need_pkgs=()
  for cmd in curl git openssl; do
    command -v "$cmd" >/dev/null 2>&1 || need_pkgs+=("$cmd")
  done
  if ! command -v node >/dev/null 2>&1 || ! command -v npm >/dev/null 2>&1; then
    need_pkgs+=(nodejs npm)
  fi
  if [ "${#need_pkgs[@]}" -gt 0 ]; then
    apt_install "${need_pkgs[@]}"
  fi

  echo "[2/5] Подготовка репозитория и бинарника в ${APP_DIR}..."
  if [ -d "${APP_DIR}/.git" ]; then
    git -C "$APP_DIR" pull --ff-only origin main || echo "Предупреждение: git pull не выполнен, оставлена текущая версия."
  else
    install -d -m 0755 "$APP_DIR"
    git clone --depth 1 "https://github.com/${REPO}.git" "$APP_DIR"
  fi
  install -d -m 0755 "${APP_DIR}/bin"
  curl -fsSL "$bin_url" -o "${APP_DIR}/bin/server.tmp"
  chmod 0755 "${APP_DIR}/bin/server.tmp"
  mv "${APP_DIR}/bin/server.tmp" "${APP_DIR}/bin/server"

  echo "[3/5] Сборка веб-интерфейса (frontend/dist)..."
  (cd "${APP_DIR}/frontend" && npm ci --no-audit --no-fund && npm run build)

  local generated_pass="" local_agent_token=""
  if [ "$upgrading" -eq 0 ]; then
    echo "[4/5] Настройка PostgreSQL и ${SERVER_ENV}..."
    if [ -z "$db_mode" ]; then
      if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
        db_mode="docker"
      else
        db_mode="local"
      fi
    fi

    local pg_pass pg_pass_url jwt_secret
    pg_pass="$(openssl rand -hex 32)"
    pg_pass_url="$(urlencode "$pg_pass")"
    jwt_secret="$(openssl rand -hex 32)"
    if [ -z "$admin_pass" ]; then
      admin_pass="$(openssl rand -hex 16)"
      generated_pass="$admin_pass"
    fi
    if [ "$with_agent" -eq 1 ]; then
      local_agent_token="$(openssl rand -hex 32)"
    fi

    case "$db_mode" in
      docker)
        if ! command -v docker >/dev/null 2>&1 || ! docker compose version >/dev/null 2>&1; then
          echo "Ошибка: Docker Compose не найден. Выберите --db local." >&2
          exit 1
        fi
        umask 077
        printf 'POSTGRES_PASSWORD=%s\n' "$pg_pass" > "${APP_DIR}/.env"
        chmod 0600 "${APP_DIR}/.env"
        (cd "$APP_DIR" && docker compose up -d --wait postgres)
        ;;
      local)
        if ! command -v psql >/dev/null 2>&1; then
          apt_install postgresql
        fi
        systemctl enable --now postgresql
        local pg_esc="${pg_pass//\'/\'\'}"
        if [ "$(su - postgres -c "psql -tAc \"SELECT 1 FROM pg_roles WHERE rolname='monitor'\"" 2>/dev/null | tr -d '[:space:]')" != "1" ]; then
          su - postgres -c "psql -v ON_ERROR_STOP=1 -c \"CREATE USER monitor WITH PASSWORD '${pg_esc}';\""
        fi
        if [ "$(su - postgres -c "psql -tAc \"SELECT 1 FROM pg_database WHERE datname='server_monitor'\"" 2>/dev/null | tr -d '[:space:]')" != "1" ]; then
          su - postgres -c "psql -v ON_ERROR_STOP=1 -c \"CREATE DATABASE server_monitor OWNER monitor;\""
        fi
        ;;
      *)
        echo "Ошибка: неизвестный режим БД '${db_mode}' (ожидается docker или local)." >&2
        exit 1
        ;;
    esac

    listen_addr=":${port}"
    [ -n "$domain" ] && listen_addr="127.0.0.1:${port}"

    install -d -m 0700 "$SERVER_ENV_DIR"
    umask 077
    cat > "$SERVER_ENV" <<EOF
LISTEN_ADDR=${listen_addr}
DATABASE_URL=postgres://monitor:${pg_pass_url}@127.0.0.1:5432/server_monitor?sslmode=disable
JWT_SECRET=${jwt_secret}
INITIAL_ADMIN_PASSWORD=${admin_pass}
LOCAL_AGENT_TOKEN=${local_agent_token}
MIGRATION_PATH=${APP_DIR}/migrations/001_init.sql
STATIC_DIR=${APP_DIR}/frontend/dist
EOF
    chmod 0600 "$SERVER_ENV"
  else
    echo "[4/5] Обновление существующей установки (секреты и БД сохранены)..."
    local_agent_token="$(grep -E '^LOCAL_AGENT_TOKEN=' "$SERVER_ENV" | cut -d= -f2- || true)"
    port="$(grep -E '^LISTEN_ADDR=' "$SERVER_ENV" | sed 's/.*://' || echo "$port")"
  fi

  echo "[5/5] Установка и запуск systemd-службы ${SERVER_UNIT}..."
  cat > "$SERVER_UNIT" <<EOF
[Unit]
Description=InfraPulse Central Monitoring Server
After=network-online.target postgresql.service docker.service
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=${APP_DIR}
ExecStart=${APP_DIR}/bin/server
EnvironmentFile=${SERVER_ENV}
Restart=always
RestartSec=5s

[Install]
WantedBy=multi-user.target
EOF
  systemctl daemon-reload
  systemctl enable server-monitor
  systemctl restart server-monitor

  if [ -n "$domain" ]; then
    setup_nginx "$domain" "$port" "$email"
  fi

  if [ "$with_agent" -eq 1 ] && [ -n "$local_agent_token" ]; then
    echo ""
    echo "Подключение локального агента vps-local-01..."
    install_agent "ws://127.0.0.1:${port}/ws/agent" "vps-local-01" "$local_agent_token" "127.0.0.1"
  fi

  echo ""
  echo "=============================================="
  if [ "$upgrading" -eq 1 ]; then
    echo "  InfraPulse успешно обновлён!"
  else
    echo "  InfraPulse успешно установлен!"
  fi
  if [ -n "$domain" ]; then
    echo "  Адрес: https://${domain} (или http://${domain})"
  else
    echo "  Адрес: http://<IP_СЕРВЕРА>:${port}"
  fi
  echo "  Логин: admin"
  if [ -n "$generated_pass" ]; then
    echo "  Пароль: ${generated_pass}"
    echo "  (сохраните пароль и удалите INITIAL_ADMIN_PASSWORD из ${SERVER_ENV} после входа)"
  fi
  echo "  Логи: sudo journalctl -u server-monitor -f"
  echo "=============================================="
}

uninstall_server() {
  local purge=0 drop_db=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --purge) purge=1; drop_db=1; shift ;;
      --keep-db) drop_db=0; shift ;;
      *) echo "Неизвестный параметр uninstall-server: $1" >&2; exit 1 ;;
    esac
  done

  echo "Остановка и удаление службы server-monitor..."
  systemctl disable --now server-monitor >/dev/null 2>&1 || true
  rm -f "$SERVER_UNIT"

  if [ -L "$NGINX_ENABLED" ] || [ -f "$NGINX_AVAIL" ]; then
    rm -f "$NGINX_ENABLED" "$NGINX_AVAIL"
    if command -v nginx >/dev/null 2>&1; then
      nginx -t >/dev/null 2>&1 && systemctl reload nginx || true
    fi
  fi
  systemctl daemon-reload

  if [ "$purge" -eq 1 ]; then
    if [ "$drop_db" -eq 1 ]; then
      if [ -f "${APP_DIR}/docker-compose.yml" ] && command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
        echo "Удаление Docker-контейнера и тома PostgreSQL..."
        (cd "$APP_DIR" && docker compose down -v) >/dev/null 2>&1 || true
      fi
      if command -v psql >/dev/null 2>&1 && systemctl is-active --quiet postgresql 2>/dev/null; then
        echo "Удаление локальной БД server_monitor и пользователя monitor..."
        su - postgres -c "psql -c \"DROP DATABASE IF EXISTS server_monitor;\"" >/dev/null 2>&1 || true
        su - postgres -c "psql -c \"DROP USER IF EXISTS monitor;\"" >/dev/null 2>&1 || true
      fi
    fi
    rm -rf "$SERVER_ENV_DIR" "$APP_DIR"
    echo "Центральный сервер полностью удалён."
  else
    rm -f "${APP_DIR}/bin/server"
    echo "Служба и бинарник удалены. Конфиг (${SERVER_ENV_DIR}) и данные БД сохранены."
    echo "Для полного удаления с данными запустите с флагом --purge."
  fi
}

cmd_agent() {
  local server_url="" uid="" token="" listen_ip="" bin_url="$AGENT_BIN_URL"
  while [ $# -gt 0 ]; do
    case "$1" in
      -s|--server) server_url="$2"; shift 2 ;;
      -u|--uid) uid="$2"; shift 2 ;;
      -t|--token) token="$2"; shift 2 ;;
      -l|--listen-ip) listen_ip="$2"; shift 2 ;;
      -b|--bin-url) bin_url="$2"; shift 2 ;;
      -h|--help)
        echo "Использование: install.sh agent -s <ws_url> -u <agent_uid> -t <agent_token> [-l <listen_ip>]"
        return 0
        ;;
      *) echo "Неизвестный параметр agent: $1" >&2; exit 1 ;;
    esac
  done
  if [ -z "$server_url" ] && has_tty; then
    server_url="$(ask 'Адрес сервера (например wss://monitor.example.com/ws/agent)' '')"
  fi
  if [ -z "$uid" ] && has_tty; then
    uid="$(ask 'AGENT_UID' '')"
  fi
  if [ -z "$token" ] && has_tty; then
    token="$(ask_secret 'AGENT_TOKEN')"
  fi
  if [ -z "$listen_ip" ] && has_tty; then
    local def_ip
    def_ip="$(hostname -I 2>/dev/null | awk '{print $1}' || true)"
    listen_ip="$(ask 'IP-адрес для P2P (Enter — пропустить)' "$def_ip")"
  fi
  install_agent "$server_url" "$uid" "$token" "$listen_ip" "$bin_url"
}

show_menu() {
  if ! has_tty; then
    cat <<'USAGE'
Использование (неинтерактивный режим):
  install.sh server --auto [параметры]
  install.sh server --manual [параметры]
  install.sh agent -s <ws_url> -u <uid> -t <token> [-l <ip>]
  install.sh uninstall-server [--purge]
  install.sh uninstall-agent [--purge]
USAGE
    exit 1
  fi
  printf '\n==============================================\n' > /dev/tty
  printf '  InfraPulse — Установщик (Linux / systemd)\n' > /dev/tty
  printf '==============================================\n' > /dev/tty
  printf '  1. Установить / обновить сервер (автоматически)\n' > /dev/tty
  printf '  2. Установить / обновить сервер (вручную)\n' > /dev/tty
  printf '  3. Установить / обновить агент\n' > /dev/tty
  printf '  4. Удалить сервер\n' > /dev/tty
  printf '  5. Удалить агент\n' > /dev/tty
  printf '  0. Выход\n' > /dev/tty
  printf '==============================================\n' > /dev/tty
  local choice
  choice="$(ask 'Выберите действие' '1')"
  case "$choice" in
    1) install_server --auto ;;
    2) install_server --manual ;;
    3) cmd_agent ;;
    4)
      if ask_yn 'Удалить также конфиги, репозиторий и базу данных PostgreSQL?' 'n'; then
        uninstall_server --purge
      else
        uninstall_server
      fi
      ;;
    5)
      if ask_yn 'Удалить также конфиг, файлы (/var/lib/server-agent) и пользователя server-agent?' 'n'; then
        uninstall_agent 1
      else
        uninstall_agent 0
      fi
      ;;
    0) exit 0 ;;
    *) echo "Неизвестный пункт: $choice" >&2; exit 1 ;;
  esac
}

require_root

if [ $# -eq 0 ]; then
  show_menu
  exit 0
fi

ACTION="$1"
shift
case "$ACTION" in
  server) install_server "$@" ;;
  agent) cmd_agent "$@" ;;
  uninstall-server) uninstall_server "$@" ;;
  uninstall-agent)
    purge=0
    while [ $# -gt 0 ]; do
      case "$1" in
        --purge) purge=1; shift ;;
        *) echo "Неизвестный параметр uninstall-agent: $1" >&2; exit 1 ;;
      esac
    done
    uninstall_agent "$purge"
    ;;
  -h|--help)
    cat <<'USAGE'
Использование:
  install.sh                                          Интерактивное меню
  install.sh server --auto [параметры]                Автоматическая установка/обновление сервера
  install.sh server --manual [параметры]              Ручная (интерактивная) настройка сервера
  install.sh agent -s <url> -u <uid> -t <tok> [-l ip] Установка/обновление агента
  install.sh uninstall-server [--purge]               Удаление сервера (--purge удалит и БД)
  install.sh uninstall-agent [--purge]                Удаление агента (--purge удалит и файлы)
USAGE
    ;;
  *)
    echo "Неизвестная команда: $ACTION (ожидается server, agent, uninstall-server или uninstall-agent)." >&2
    exit 1
    ;;
esac
