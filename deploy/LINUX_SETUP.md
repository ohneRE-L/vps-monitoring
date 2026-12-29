# Установка InfraPulse на Linux (Ubuntu / Debian)

Руководство по развёртыванию **центрального сервера управления** и **резидентных агентов** на Linux VPS.

---

## Часть 1. Установка центрального сервера (Backend + Web-панель + PostgreSQL)

### 1. Подготовка директории и файлов
Клонируйте репозиторий (для получения `migrations/001_init.sql` и исходников фронтенда) и скачайте готовый бинарник сервера из последнего релиза:

```bash
sudo apt update && sudo apt install -y curl git nodejs npm openssl
sudo install -d -o "$(id -un)" -g "$(id -gn)" /opt/server-monitor
cd /opt/server-monitor

git clone https://github.com/ohneRE-L/vps-monitoring.git .
mkdir -p bin
curl -fsSL https://github.com/ohneRE-L/vps-monitoring/releases/latest/download/server-linux -o /opt/server-monitor/bin/server
chmod +x /opt/server-monitor/bin/server
```

Соберите фронтенд (SPA):
```bash
cd /opt/server-monitor/frontend
npm ci && npm run build
```

### 2. Настройка PostgreSQL

Для истории метрик требуется PostgreSQL версии 14 или новее.

Выполните следующие команды в одном сеансе Bash. Для новой базы сгенерируйте пароль. При обновлении используйте существующий пароль и сохраните действующий ключ JWT.

```bash
export POSTGRES_PASSWORD="$(openssl rand -hex 32)"
```
**Вариант А — через Docker (рекомендуется):**
```bash
cd /opt/server-monitor
docker compose up -d --wait postgres
```

**Вариант Б — локальный PostgreSQL:**
```bash
sudo apt install -y postgresql
sudo -u postgres psql -c "CREATE USER monitor WITH PASSWORD '$POSTGRES_PASSWORD';"
sudo -u postgres psql -c "CREATE DATABASE server_monitor OWNER monitor;"
```

### 3. Конфигурация и systemd-служба сервера
Создайте файл окружения `/etc/server-monitor/server.env`:
```bash
sudo mkdir -p /etc/server-monitor
sudo install -m 600 /dev/null /etc/server-monitor/server.env
sudo tee /etc/server-monitor/server.env > /dev/null <<EOF
LISTEN_ADDR=:8090
DATABASE_URL=postgres://monitor:${POSTGRES_PASSWORD}@127.0.0.1:5432/server_monitor?sslmode=disable
JWT_SECRET=$(openssl rand -hex 32)
INITIAL_ADMIN_PASSWORD=$(openssl rand -hex 20)
MIGRATION_PATH=/opt/server-monitor/migrations/001_init.sql
STATIC_DIR=/opt/server-monitor/frontend/dist
EOF
```

Эти команды предназначены для новой установки. При обновлении отредактируйте существующий файл вместо его перезаписи. Если база пустая или в ней остался демонстрационный пароль администратора, при первом запуске используйте `INITIAL_ADMIN_PASSWORD` из защищённого файла для учётной записи `admin`. Сохраните пароль в менеджере паролей и удалите строку `INITIAL_ADMIN_PASSWORD` из файла после успешного входа. Прежний пользовательский пароль не меняется. Для локального узла задайте `LOCAL_AGENT_TOKEN` случайной строкой от 24 байт и передайте её локальному агенту в `AGENT_TOKEN`.

Создайте unit-файл `/etc/systemd/system/server-monitor.service`:
```bash
sudo tee /etc/systemd/system/server-monitor.service > /dev/null <<'EOF'
[Unit]
Description=InfraPulse Central Monitoring Server
After=network-online.target postgresql.service docker.service
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=/opt/server-monitor
ExecStart=/opt/server-monitor/bin/server
EnvironmentFile=/etc/server-monitor/server.env
Restart=always
RestartSec=5s

[Install]
WantedBy=multi-user.target
EOF

sudo systemctl daemon-reload
sudo systemctl enable --now server-monitor
sudo systemctl status server-monitor --no-pager
```

### 4. (Опционально) Reverse-proxy Nginx с HTTPS/WSS
Если панель выводится на домен (например, `monitor.example.com`), настройте Nginx с поддержкой WebSocket (`/ws/`):

```nginx
server {
    listen 80;
    server_name monitor.example.com;

    location / {
        proxy_pass http://127.0.0.1:8090;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
    }
}
```
После настройки домена выпустите TLS-сертификат через `certbot --nginx -d monitor.example.com`, после чего агенты смогут подключаться по `wss://monitor.example.com/ws/agent`.

*(Либо используйте встроенный TLS в Go-сервере, добавив в `server.env` переменные `TLS_CERT_FILE` и `TLS_KEY_FILE`.)*

---

## Часть 2. Установка агента на контролируемые Linux-серверы

1. Зайдите в веб-панель (`https://monitor.example.com`), авторизуйтесь под пользователем `admin` с заданным при установке паролем и нажмите **«Добавить сервер»**.
2. Скопируйте сгенерированную команду установки и выполните её на целевом VPS:

```bash
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install-agent.sh | sudo bash -s -- \
  -s wss://monitor.example.com/ws/agent \
  -u <AGENT_UID> \
  -t <AGENT_TOKEN> \
  -l <IP_ЦЕЛЕВОГО_СЕРВЕРА>
```

### Что делает установщик
- Скачивает автономный статический бинарник `server-agent-linux` в `/usr/local/bin/server-agent`.
- Записывает параметры подключения в `/etc/server-agent/agent.env` с правами `0600`.
- Запускает службу от пользователя `server-agent` с правом `CAP_NET_RAW` для учёта трафика. Файловый менеджер и P2P используют относительные пути внутри `/var/lib/server-agent/files`.

### Полезные команды обслуживания
```bash
# Статус и логи агента
sudo systemctl status server-agent --no-pager
sudo journalctl -u server-agent -f

# Перезапуск после изменения /etc/server-agent/agent.env
sudo systemctl restart server-agent

# Полное удаление агента с сервера
sudo systemctl disable --now server-agent
sudo rm -f /etc/systemd/system/server-agent.service /usr/local/bin/server-agent
sudo rm -rf /etc/server-agent
sudo systemctl daemon-reload
```
