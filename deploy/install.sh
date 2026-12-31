#!/usr/bin/env bash
set -euo pipefail

REPO="ohneRE-L/vps-monitoring"
APP_DIR="/opt/server-monitor"
SERVER_ENV_DIR="/etc/server-monitor"
SERVER_ENV="${SERVER_ENV_DIR}/server.env"
DB_OWNER="${SERVER_ENV_DIR}/database.owner"
DB_CONTAINER="server-monitor-db"
DB_VOLUME="server-monitor_pgdata"
SERVER_UNIT="/etc/systemd/system/server-monitor.service"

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
  ( : </dev/tty ) 2>/dev/null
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

default_listen_ip() {
  local addr=""
  if [ -f "$AGENT_ENV" ]; then
    addr="$(sed -nE 's/^[[:space:]]*AGENT_LISTEN_IP[[:space:]]*=(.*)$/\1/p' "$AGENT_ENV" | tail -n 1)"
  fi
  if [ -z "$addr" ] && command -v ip >/dev/null 2>&1; then
    addr="$(ip -4 route get 192.0.2.1 2>/dev/null | awk '{for (i=1; i<NF; i++) if ($i=="src") print $(i+1)}' || true)"
  fi
  if [ -z "$addr" ]; then
    addr="$(hostname -I 2>/dev/null | awk '{for (i=1; i<=NF; i++) if ($i ~ /^[0-9.]+$/ && $i !~ /^127\./) {print $i; exit}}' || true)"
  fi
  printf '%s' "${addr:-127.0.0.1}"
}

install_agent() {
  local server_url="$1" uid="$2" token="$3" listen_ip="${4:-}" bin_url="${5:-$AGENT_BIN_URL}"
  if [ -z "$listen_ip" ]; then listen_ip="$(default_listen_ip)"; fi
  case "$listen_ip" in
    127.*|::1|localhost)
      echo "Предупреждение: $listen_ip доступен только на этом узле. Для P2P между серверами укажите --listen-ip с адресом, доступным отправителю." >&2 ;;
  esac
  if [ -z "$server_url" ] || [ -z "$uid" ] || [ -z "$token" ]; then
    echo "Ошибка: требуются SERVER_URL, AGENT_UID и AGENT_TOKEN." >&2
    exit 1
  fi
  if [[ "$server_url$uid$token$listen_ip" == *$'\n'* || "$server_url$uid$token$listen_ip" == *$'\r'* ]]; then
    echo "Ошибка: параметры агента должны быть однострочными." >&2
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
  local tmp
  tmp="$(mktemp "${AGENT_ENV_DIR}/.agent.env.XXXXXX")"
  if [ -f "$AGENT_ENV" ]; then
    # Keep local policy and custom options verbatim. Never source the env file.
    sed -E '/^[[:space:]]*(SERVER_URL|AGENT_UID|AGENT_TOKEN|AGENT_LISTEN_IP)[[:space:]]*=/d' "$AGENT_ENV" > "$tmp"
  fi
  printf '%s\n' "SERVER_URL=$server_url" "AGENT_UID=$uid" "AGENT_TOKEN=$token" "AGENT_LISTEN_IP=$listen_ip" >> "$tmp"
  mv -f "$tmp" "$AGENT_ENV"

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

# Debian/Ubuntu peer authentication uses the socket for the same port as
# DATABASE_URL. Ignore inherited libpq settings and the default cluster.
local_psql() {
  runuser -u postgres -- env -i PATH=/usr/bin:/bin psql -X -At -v ON_ERROR_STOP=1 \
    -h /var/run/postgresql -p 5432 -U postgres -d postgres "$@"
}

# The marker is written only on fresh provisioning. Existing installations
# may share the same database names, so their ownership cannot be inferred.
database_identity() {
  case "$1" in
    docker)
      local container_id volume_created
      container_id="$(docker container inspect --format '{{.Id}}' "$DB_CONTAINER")" || return 1
      volume_created="$(docker volume inspect --format '{{.CreatedAt}}' "$DB_VOLUME")" || return 1
      [[ "$container_id" =~ ^[0-9a-f]{64}$ && -n "$volume_created" ]] || return 1
      printf 'docker %s %s\n' "$container_id" "$volume_created"
      ;;
    local)
      local ids
      ids="$(local_psql -c "
        SELECT c.system_identifier || ' ' || d.oid || ' ' || r.oid
        FROM pg_control_system() c, pg_database d JOIN pg_roles r ON r.oid=d.datdba
        WHERE d.datname='server_monitor' AND r.rolname='monitor'")" || return 1
      [[ "$ids" =~ ^[0-9]+\ [0-9]+\ [0-9]+$ ]] || return 1
      printf 'local %s\n' "$ids"
      ;;
    *) return 1 ;;
  esac
}

install_server() {
  local mode="auto" port="8090" db_mode="" domain="" email="" admin_pass="" with_agent=1 listen_addr="" bin_url=""
  local release="" release_url=""
  local upgrading=0
  local agent_ip=""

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
      --listen-ip) agent_ip="$2"; shift 2 ;;
      --no-agent) with_agent=0; shift ;;
      --bin-url) bin_url="$2"; shift 2 ;;
      --release) release="$2"; shift 2 ;;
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
    --listen-ip <IP>       Адрес локального агента для входящих P2P-передач
    --no-agent             Не устанавливать локальный агент
    --bin-url <url>        Переопределить URL бинарника server-linux
    --release <тег>        Установить указанный релиз (по умолчанию последний)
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
      if [ -z "$agent_ip" ]; then
        agent_ip="$(ask 'IP-адрес локального агента для P2P' "$(default_listen_ip)")"
      fi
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
  if [ -z "$release" ]; then
    release_url="$(curl -fsSL -o /dev/null -w '%{url_effective}' "https://github.com/${REPO}/releases/latest")"
    release="${release_url##*/}"
  fi
  if ! [[ "$release" =~ ^v[0-9][a-zA-Z0-9._-]*$ ]]; then
    echo "Ошибка: не удалось определить тег релиза." >&2
    exit 1
  fi
  echo "Релиз: $release"
  release_url="https://github.com/${REPO}/releases/download/${release}"
  bin_url="${bin_url:-${release_url}/server-linux}"
  if [ -d "${APP_DIR}/.git" ]; then
    git -C "$APP_DIR" fetch --depth 1 origin "refs/tags/$release"
    git -C "$APP_DIR" checkout --detach FETCH_HEAD
  else
    install -d -m 0755 "$APP_DIR"
    git clone --depth 1 --branch "$release" "https://github.com/${REPO}.git" "$APP_DIR"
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

    install -d -m 0700 "$SERVER_ENV_DIR"
    umask 077
    if [ -e "$DB_OWNER" ]; then
      echo "Ошибка: обнаружена предыдущая установка без server.env. Восстановите конфигурацию." >&2
      exit 1
    fi
    case "$db_mode" in
      docker)
        if ! command -v docker >/dev/null 2>&1 || ! docker compose version >/dev/null 2>&1; then
          echo "Ошибка: Docker Compose не найден. Выберите --db local." >&2
          exit 1
        fi
        local containers volumes
        containers="$(docker container ls -a --filter "name=^/${DB_CONTAINER}$" --format '{{.ID}}')"
        volumes="$(docker volume ls --filter "name=^${DB_VOLUME}$" --format '{{.Name}}')"
        if [ -n "$containers$volumes" ] || [ -e "${APP_DIR}/.env" ]; then
          echo "Ошибка: контейнер, том PostgreSQL или .env уже существует. Проверьте конфигурацию установки." >&2
          exit 1
        fi
        printf 'POSTGRES_PASSWORD=%s\n' "$pg_pass" > "${APP_DIR}/.env"
        chmod 0600 "${APP_DIR}/.env"
        (cd "$APP_DIR" && docker compose -p server-monitor up -d --wait postgres)
        ;;
      local)
        if ! command -v psql >/dev/null 2>&1; then
          apt_install postgresql
        fi
        systemctl enable --now postgresql
        local existing
        existing="$(local_psql -c "
          SELECT EXISTS(SELECT FROM pg_roles WHERE rolname='monitor')
              OR EXISTS(SELECT FROM pg_database WHERE datname='server_monitor')")"
        if [ "$existing" != "f" ]; then
          echo "Ошибка: роль monitor или база server_monitor уже существует. Укажите существующую БД в server.env." >&2
          exit 1
        fi
        local_psql <<EOF
CREATE USER monitor WITH PASSWORD '${pg_pass}';
CREATE DATABASE server_monitor OWNER monitor;
EOF
        ;;
      *)
        echo "Ошибка: неизвестный режим БД '${db_mode}' (ожидается docker или local)." >&2
        exit 1
        ;;
    esac

    listen_addr=":${port}"
    [ -n "$domain" ] && listen_addr="127.0.0.1:${port}"

    local identity
    identity="$(database_identity "$db_mode")"
    printf '%s\n' "$identity" > "$DB_OWNER"
    chmod 0600 "$DB_OWNER"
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
    if [ -f "$DB_OWNER" ] && grep -q '^docker ' "$DB_OWNER"; then
      if [ "$(database_identity docker)" != "$(cat "$DB_OWNER")" ]; then
        echo "Ошибка: изменились идентификаторы контейнера или тома PostgreSQL." >&2
        exit 1
      fi
      docker update --restart unless-stopped "$DB_CONTAINER" >/dev/null
    fi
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
  if ! curl -fsS --retry 20 --retry-delay 1 --retry-connrefused --max-time 3 \
      "http://127.0.0.1:${port}/api/health" >/dev/null; then
    echo "Ошибка: API не ответил после запуска. Проверьте journalctl -u server-monitor." >&2
    exit 1
  fi

  if [ -n "$domain" ]; then
    setup_nginx "$domain" "$port" "$email"
  fi

  if [ "$with_agent" -eq 1 ] && [ -n "$local_agent_token" ]; then
    echo ""
    echo "Подключение локального агента vps-local-01..."
    install_agent "ws://127.0.0.1:${port}/ws/agent" "vps-local-01" "$local_agent_token" "$agent_ip" "${release_url}/server-agent-linux"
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
  local purge=0 keep_db=0 owner="" mode="" current=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --purge) purge=1; shift ;;
      --keep-db) keep_db=1; shift ;;
      *) echo "Неизвестный параметр uninstall-server: $1" >&2; exit 1 ;;
    esac
  done

  if [ "$purge" -eq 1 ] && [ "$keep_db" -eq 0 ]; then
    if [ -f "$DB_OWNER" ]; then
      owner="$(cat "$DB_OWNER")"
      mode="${owner%% *}"
      if [ "$mode" = local ]; then
        local dsn
        dsn="$(sed -n 's/^DATABASE_URL=//p' "$SERVER_ENV")"
        if [[ ! "$dsn" =~ ^postgres://monitor:[0-9a-f]+@127\.0\.0\.1:5432/server_monitor\?sslmode=disable$ ]]; then
          echo "Ошибка: параметры подключения к локальной БД изменились." >&2
          exit 1
        fi
      fi
      current="$(database_identity "$mode")" || current=""
    fi
    if [ -z "$current" ] || [ "$current" != "$owner" ]; then
      echo "Ошибка: принадлежность БД этой установке не подтверждена. Для удаления сервера с сохранением БД используйте --purge --keep-db." >&2
      exit 1
    fi
  fi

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
    case "$mode" in
      docker)
        local container_id="${owner#docker }"
        docker container rm -f "${container_id%% *}"
        docker volume rm "$DB_VOLUME"
        ;;
      local)
        # Recheck on the very connection used for DROP. With ON_ERROR_STOP,
        # a zero-row \gset aborts before either statement can run.
        local_psql -v "owner=$owner" <<'SQL'
SELECT 1 AS verified
FROM pg_control_system() c, pg_database d JOIN pg_roles r ON r.oid=d.datdba
WHERE d.datname='server_monitor' AND r.rolname='monitor'
  AND 'local ' || c.system_identifier || ' ' || d.oid || ' ' || r.oid = :'owner'
\gset
DROP DATABASE server_monitor;
DROP USER monitor;
SQL
        ;;
    esac
    rm -rf "$SERVER_ENV_DIR" "$APP_DIR"
    echo "Центральный сервер удалён."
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
    listen_ip="$(ask 'IP-адрес для P2P' "$(default_listen_ip)")"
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
  install.sh uninstall-server [--purge] [--keep-db]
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
  install.sh uninstall-server [--purge] [--keep-db]   Удаление сервера (--purge удалит только собственную БД установки)
  install.sh uninstall-agent [--purge]                Удаление агента (--purge удалит и файлы)
USAGE
    ;;
  *)
    echo "Неизвестная команда: $ACTION (ожидается server, agent, uninstall-server или uninstall-agent)." >&2
    exit 1
    ;;
esac
