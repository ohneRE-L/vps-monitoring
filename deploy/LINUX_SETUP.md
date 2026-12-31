# Установка InfraPulse на Linux (Ubuntu / Debian)

Руководство по развёртыванию **центрального сервера управления** и **резидентных агентов** на Linux VPS.

---

## Быстрая установка одной командой (`deploy/install.sh`)

### Интерактивное меню (выбор режима, установки или удаления)
```bash
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install.sh | sudo bash
```

### Автоматическая установка (центральный сервер + PostgreSQL + локальный агент)
```bash
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install.sh | sudo bash -s -- server --auto
```
Скрипт сам установит зависимости, скачает `server-linux`, соберёт фронтенд, поднимет PostgreSQL (`docker`, если доступен Docker Compose, иначе локальный пакет `postgresql`), сгенерирует секреты в `/etc/server-monitor/server.env` (`chmod 600`), создаст systemd-службу, подключит локального агента `vps-local-01` и выведет сгенерированный пароль `admin`.

### Ручная установка сервера (интерактивный ввод параметров)
```bash
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install.sh | sudo bash -s -- server --manual
```
Или сразу флагами:
```bash
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install.sh | sudo bash -s -- server \
  --port 8090 \
  --db docker \
  --domain monitor.example.com \
  --email admin@example.com \
  --admin-pass 'ВашНадёжныйПароль12+' \
  --with-agent
```
Доступные флаги: `--port`, `--db docker|local`, `--domain`, `--email`, `--admin-pass` (`12..72` байт, только для новой БД), `--with-agent` / `--no-agent`, `--listen-ip`, `--bin-url`.

Для входящих P2P-передач локальный агент сообщает отправителю адрес из `AGENT_LISTEN_IP`. При первой установке скрипт выбирает IPv4 основного маршрута. При обновлении он сохраняет заданный адрес. Для сервера с несколькими интерфейсами, за NAT или с прежним адресом `127.0.0.1` укажите доступный отправителю IP через `server --auto --listen-ip 192.0.2.10`. Подставьте адрес своего сервера. Управляющий WebSocket локального агента подключается к `127.0.0.1`.

Установщик выбирает один тег релиза для сервера, локального агента, миграций и фронтенда. По умолчанию используется последний опубликованный релиз. Для установки конкретной версии укажите `server --auto --release v1.3.1`. При использовании `--bin-url` укажите соответствующий тег через `--release`.

Повторный запуск `server --auto` или `server --manual` **обновляет** бинарник и фронтенд, сохраняя существующие секреты, пароль администратора и базу данных. При обновлении агента сохраняются дополнительные параметры `agent.env`, включая `AGENT_MANAGED_SERVICES`, `AGENT_P2P_DISABLE_ANY_PATH` и `AGENT_TRAFFIC`.

### Установка агента одной командой
Через единый установщик:
```bash
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install.sh | sudo bash -s -- agent \
  -s wss://monitor.example.com/ws/agent \
  -u <AGENT_UID> \
  -t <AGENT_TOKEN> \
  -l <IP_ЦЕЛЕВОГО_СЕРВЕРА>
```
Либо напрямую через `deploy/install-agent.sh` (без аргументов откроется интерактивный ввод):
```bash
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install-agent.sh | sudo bash -s -- \
  -s wss://monitor.example.com/ws/agent \
  -u <AGENT_UID> \
  -t <AGENT_TOKEN> \
  -l <IP_ЦЕЛЕВОГО_СЕРВЕРА>
```

### Удаление одной командой
```bash
# Удалить центральный сервер (оставив конфиг и БД)
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install.sh | sudo bash -s -- uninstall-server

# Удалить центральный сервер вместе с БД, созданной этим установщиком
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install.sh | sudo bash -s -- uninstall-server --purge

# Удалить агент (оставив /etc/server-agent и /var/lib/server-agent)
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install.sh | sudo bash -s -- uninstall-agent

# Удалить агент полностью вместе с файлами и пользователем server-agent
curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install.sh | sudo bash -s -- uninstall-agent --purge
```
Установщик сохраняет тип и идентификаторы созданной БД в `/etc/server-monitor/database.owner`. Для локального PostgreSQL он проверяет `system_identifier` кластера, OID базы и роли, а также адрес подключения из `server.env`. При несовпадении, ошибке чтения, отсутствии файла или старом формате метки `--purge` прерывается до остановки служб. Для старых установок используйте `uninstall-server` с сохранением конфигурации и базы. Команда `uninstall-server --purge --keep-db` оставляет БД, но удаляет конфигурацию и каталог приложения. Сохраните параметры подключения перед её запуском.

Для `install-agent.sh` также доступны флаги `--uninstall` и `--uninstall --purge`.

---

## Пошаговая ручная установка (без скрипта)

### 1. Подготовка директории и файлов
Клонируйте репозиторий (для `migrations/001_init.sql` и исходников фронтенда) и скачайте бинарник сервера из последнего релиза:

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
Создайте `/etc/server-monitor/server.env`:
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

При первом запуске используйте `INITIAL_ADMIN_PASSWORD` для учётной записи `admin`, затем удалите эту строку из файла. Прежний пользовательский пароль при обновлении не меняется.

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
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
    }
}
```
Выпустите TLS-сертификат: `sudo certbot --nginx -d monitor.example.com`. Либо задайте `TLS_CERT_FILE` и `TLS_KEY_FILE` в `server.env`.

---

## Обслуживание
```bash
# Статус и логи
sudo systemctl status server-monitor server-agent --no-pager
sudo journalctl -u server-monitor -f
sudo journalctl -u server-agent -f

# Перезапуск после изменения env
sudo systemctl restart server-monitor
sudo systemctl restart server-agent
```
