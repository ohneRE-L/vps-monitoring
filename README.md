# InfraPulse — Система мониторинга и удалённого управления серверной инфраструктурой

Программный комплекс, реализованный в соответствии с первой главой бакалаврской работы («Разработка системы мониторинга и удалённого управления серверной инфраструктурой»).

## Архитектура

- **`shared/`** — единая кодовая база моделей данных и протоколов WebSocket (`TelemetryPayload`, `ExecCommand`, `FileOp`, `P2PListen`/`P2PSend`).
- **`agent/`** — резидентный Go-агент (`gopsutil/v3`, `sync.Pool`, неблокирующий `RingBuffer`, `time.Ticker`, прямая передача файлов Agent-to-Agent по TLS 1.3 с проверкой SHA-256).
- **`backend/`** — центральный сервер управления (Go API Backend, PostgreSQL `pgx/v5`, JWT + RBAC, WebSocket-хабы агентов и клиентов, фоновые воркеры проверок ICMP/TCP/HTTP и шлюз уведомлений Telegram/SMTP).
- **`frontend/`** — клиентский веб-интерфейс (React + TypeScript + Tailwind CSS).
- **`migrations/001_init.sql`** — схема БД PostgreSQL из 10 таблиц (`roles`, `permissions`, `users`, `servers`, `agents`, `metrics`, `checks`, `alerts`, `file_transfers`, `audit_logs`).
- **`deploy/server-agent.service`** — unit-файл `systemd` с квотами `CPUQuota=20%`, `MemoryMax=64M`, `GOMAXPROCS=1`, `GOMEMLIMIT=45MiB`.

## Быстрый старт

### Вариант 1: Через консольное меню (Windows)
Запустите [start.bat](start.bat) (или `pwsh -File start.ps1`) и выберите пункт **1** для запуска PostgreSQL, центрального сервера, локального агента и открытия веб-панели.

### Вариант 2: Развёртывание на Linux (Сервер + Агенты)
Подробная пошаговая инструкция по установке центрального сервера, PostgreSQL, Nginx (HTTPS/WSS) и агентов на Ubuntu/Debian находится в [deploy/LINUX_SETUP.md](deploy/LINUX_SETUP.md).

### Вариант 3: Вручную (для разработки)

1. **База данных PostgreSQL**:
   ```bash
   docker compose up -d postgres
   ```
2. **Сборка фронтенда**:
   ```bash
   cd frontend && npm install && npm run build
   ```
3. **Запуск центрального сервера**:
   ```bash
   go run ./backend
   ```
4. **Запуск резидентного агента (локально для демонстрации)**:
   ```bash
   go run ./agent -server ws://localhost:8080/ws/agent -uid vps-local-01 -token dev-agent-token
   ```
5. **Быстрая установка агента на Linux-сервер в одну команду (`systemd`)**:
   ```bash
   curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install-agent.sh | sudo bash -s -- \
     -s ws://<IP_ЦЕНТРАЛЬНОГО_СЕРВЕРА>:8090/ws/agent \
     -u <AGENT_UID> \
     -t <AGENT_TOKEN> \
     -l <IP_ЭТОГО_СЕРВЕРА>
   ```
   Скрипт скачает `server-agent-linux` из последнего релиза GitHub, создаст `/etc/server-agent/agent.env` (`chmod 600`) и запустит службу `server-agent.service` с квотами `CPUQuota=20%`, `MemoryMax=64M`, `GOMAXPROCS=1`, `GOMEMLIMIT=45MiB`.

6. **Ручная сборка автономного статического бинарника агента для Linux**:
   ```bash
   CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dist/server-agent ./agent
   ```

## Учётные записи по умолчанию (RBAC)
- **Administrator**: `admin` / `admin123`
- **Operator**: `operator` / `operator123`
- **Viewer**: `viewer` / `viewer123`
