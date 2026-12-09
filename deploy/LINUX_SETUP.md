# Установка InfraPulse на Linux (Ubuntu / Debian)

Руководство по развёртыванию **центрального сервера управления** и **резидентных агентов** на Linux VPS.

---

## Часть 1. Установка центрального сервера (Backend + Web-панель + PostgreSQL)

### 1. Подготовка директории и файлов
Клонируйте репозиторий (для получения `migrations/001_init.sql` и исходников фронтенда) и скачайте готовый бинарник сервера из последнего релиза:

```bash
sudo apt update && sudo apt install -y curl git nodejs npm
sudo mkdir -p /opt/server-monitor/bin
cd /opt/server-monitor

git clone https://github.com/ohneRE-L/vps-monitoring.git .
curl -fsSL https://github.com/ohneRE-L/vps-monitoring/releases/latest/download/server-linux -o /opt/server-monitor/bin/server
chmod +x /opt/server-monitor/bin/server
```

Соберите фронтенд (SPA):
```bash
cd /opt/server-monitor/frontend
npm ci && npm run build
```

### 2. Настройка PostgreSQL
**Вариант А — через Docker (рекомендуется):**
```bash
cd /opt/server-monitor
docker compose up -d postgres
```

**Вариант Б — локальный PostgreSQL:**
```bash
sudo apt install -y postgresql
sudo -u postgres psql -c "CREATE USER monitor WITH PASSWORD 'monitor_secret_password';"
sudo -u postgres psql -c "CREATE DATABASE server_monitor OWNER monitor;"
```

### 3. Конфигурация и systemd-служба сервера
Создайте файл окружения `/etc/server-monitor/server.env`:
```bash
sudo mkdir -p /etc/server-monitor
sudo tee /etc/server-monitor/server.env > /dev/null <<'EOF'
LISTEN_ADDR=:8090
DATABASE_URL=postgres://monitor:monitor_secret_password@127.0.0.1:5432/server_monitor?sslmode=disable
JWT_SECRET=замените-на-длинный-случайный-секрет
MIGRATION_PATH=/opt/server-monitor/migrations/001_init.sql
STATIC_DIR=/opt/server-monitor/frontend/dist
EOF
sudo chmod 600 /etc/server-monitor/server.env
```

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

1. Зайдите в веб-панель (`http://<IP_СЕРВЕРА>:8090`), авторизуйтесь (по умолчанию `admin` / `admin123`) и нажмите **«Добавить сервер»**.
2. Скопируйте сгенерированную команду установки и выполните её на целевом VPS:

```bash
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install-agent.sh | sudo bash -s -- \
  -s ws://<IP_ЦЕНТРАЛЬНОГО_СЕРВЕРА>:8090/ws/agent \
  -u <AGENT_UID> \
  -t <AGENT_TOKEN> \
  -l <IP_ЦЕЛЕВОГО_СЕРВЕРА>
```

### Что делает установщик
- Скачивает автономный статический бинарник `server-agent-linux` в `/usr/local/bin/server-agent`.
- Записывает параметры подключения в `/etc/server-agent/agent.env` с правами `0600`.
- Регистрирует и запускает службу `server-agent.service` с квотами `CPUQuota=20%`, `MemoryMax=64M`, `GOMAXPROCS=1`, `GOMEMLIMIT=45MiB`.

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
