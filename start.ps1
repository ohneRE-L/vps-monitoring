# InfraPulse — Консольное меню запуска
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8
$RootDir = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $RootDir

$EnvFile = Join-Path $RootDir ".env"

function Load-DotEnv {
    if (Test-Path $EnvFile) {
        Get-Content $EnvFile | ForEach-Object {
            $line = $_.Trim()
            if ($line -and -not $line.StartsWith("#") -and $line.Contains("=")) {
                $idx = $line.IndexOf("=")
                $k = $line.Substring(0, $idx).Trim()
                $v = $line.Substring($idx + 1).Trim().Trim('"').Trim("'")
                [Environment]::SetEnvironmentVariable($k, $v, "Process")
            }
        }
    }
}

function Save-DotEnvVar($Key, $Value) {
    $lines = @()
    if (Test-Path $EnvFile) {
        $lines = Get-Content $EnvFile | Where-Object { $_ -notmatch "^\s*$Key\s*=" }
    }
    $lines += "$Key=$Value"
    Set-Content -Path $EnvFile -Value $lines -Encoding UTF8
    [Environment]::SetEnvironmentVariable($Key, $Value, "Process")
}

Load-DotEnv

if (-not $env:LISTEN_ADDR) {
    $env:LISTEN_ADDR = ":8090"
}
if (-not $env:DATABASE_URL) {
    $env:DATABASE_URL = "postgres://monitor:monitor_secret_password@127.0.0.1:5432/server_monitor?sslmode=disable"
}

function Configure-Database {
    Write-Host "`nТекущий DATABASE_URL: $($env:DATABASE_URL)" -ForegroundColor Gray
    Write-Host "Пример для локального postgres: postgres://postgres:ВАШ_ПАРОЛЬ@127.0.0.1:5432/server_monitor?sslmode=disable" -ForegroundColor DarkGray
    $newUrl = Read-Host "Введите новый DATABASE_URL (Enter — оставить без изменений)"
    if ($newUrl) {
        Save-DotEnvVar "DATABASE_URL" $newUrl
        Write-Host "[OK] DATABASE_URL сохранён в .env" -ForegroundColor Green
    }
}

function Ensure-Postgres {
    $dockerAvailable = $false
    $dockerCheck = docker info --format "{{.ServerVersion}}" 2>$null
    if ($LASTEXITCODE -eq 0 -and $dockerCheck) {
        $dockerAvailable = $true
    }

    $svc = Get-Service -Name "postgresql*" -ErrorAction SilentlyContinue | Select-Object -First 1

    if ($dockerAvailable) {
        if ($svc -and $svc.Status -eq "Running") {
            Write-Host "[DB] Остановка локальной службы $($svc.Name), чтобы освободить порт 5432 для Docker..." -ForegroundColor Yellow
            Stop-Service $svc.Name -ErrorAction SilentlyContinue
        }
        $runningContainer = docker ps --filter "name=server-monitor-db" --format "{{.Names}}" 2>$null
        if (-not $runningContainer) {
            Write-Host "[DB] Запуск PostgreSQL в Docker (docker compose up -d postgres)..." -ForegroundColor Yellow
            docker compose up -d postgres
        }
        for ($i = 0; $i -lt 15; $i++) {
            docker exec server-monitor-db pg_isready -U monitor -d server_monitor >$null 2>&1
            if ($LASTEXITCODE -eq 0) {
                Write-Host "[DB] Docker PostgreSQL (server-monitor-db): Ready" -ForegroundColor Green
                return
            }
            Start-Sleep -Seconds 1
        }
        Write-Host "[DB] Docker PostgreSQL запущен, но ещё не ответил на pg_isready." -ForegroundColor Yellow
        return
    }

    if ($svc) {
        if ($svc.Status -ne "Running") {
            Write-Host "[DB] Запуск локальной службы $($svc.Name)..." -ForegroundColor Yellow
            Start-Service $svc.Name -ErrorAction SilentlyContinue
        }
        Write-Host "[DB] PostgreSQL ($($svc.Name)): $((Get-Service $svc.Name).Status)" -ForegroundColor Green
    } else {
        Write-Host "[DB] Ни Docker, ни служба PostgreSQL не найдены." -ForegroundColor Red
    }
}

function Ensure-Binaries {
    if (-not (Test-Path "$RootDir\bin\server.exe") -or -not (Test-Path "$RootDir\bin\agent.exe")) {
        Write-Host "[Build] Бинарники не найдены, выполняется сборка..." -ForegroundColor Yellow
        Build-All
    }
}

function Build-All {
    Write-Host "`n--- Сборка Go и Frontend ---" -ForegroundColor Cyan
    New-Item -ItemType Directory -Force -Path "$RootDir\bin" | Out-Null
    go build -o "$RootDir\bin\server.exe" ./backend
    if ($LASTEXITCODE -ne 0) { Write-Host "Ошибка сборки server.exe" -ForegroundColor Red; return }
    go build -o "$RootDir\bin\agent.exe" ./agent
    if ($LASTEXITCODE -ne 0) { Write-Host "Ошибка сборки agent.exe" -ForegroundColor Red; return }

    $prevCgo = $env:CGO_ENABLED; $prevOs = $env:GOOS; $prevArch = $env:GOARCH
    $env:CGO_ENABLED = "0"; $env:GOOS = "linux"; $env:GOARCH = "amd64"
    go build -ldflags="-s -w" -o "$RootDir\bin\server-agent-linux" ./agent
    $env:CGO_ENABLED = $prevCgo; $env:GOOS = $prevOs; $env:GOARCH = $prevArch

    Push-Location "$RootDir\frontend"
    npm run build
    Pop-Location
    Write-Host "[OK] Сборка завершена!" -ForegroundColor Green
}

function Start-Backend {
    Ensure-Postgres
    Ensure-Binaries
    $port = $env:LISTEN_ADDR.TrimStart(":")
    $existing = Get-Process -Name "server" -ErrorAction SilentlyContinue
    if ($existing) {
        Write-Host "[Server] Процесс server.exe уже запущен (PID: $($existing.Id -join ', '))" -ForegroundColor Yellow
        return $true
    }

    $logErr = Join-Path $RootDir "server_err.log"
    Remove-Item $logErr -ErrorAction SilentlyContinue
    Write-Host "[Server] Запуск центрального сервера на http://127.0.0.1:$port ..." -ForegroundColor Green
    $proc = Start-Process -FilePath "$RootDir\bin\server.exe" -WorkingDirectory $RootDir -PassThru -RedirectStandardError $logErr
    Start-Sleep -Seconds 2
    if ($proc.HasExited) {
        Write-Host "[ERROR] server.exe завершился с кодом $($proc.ExitCode)!" -ForegroundColor Red
        if (Test-Path $logErr) {
            Get-Content $logErr | ForEach-Object { Write-Host "  $_" -ForegroundColor Red }
        }
        Write-Host "Подсказка: если ошибка авторизации БД, выберите пункт 'c' и укажите верный DATABASE_URL." -ForegroundColor Yellow
        return $false
    }
    return $true
}

function Start-LocalAgent {
    Ensure-Binaries
    $port = $env:LISTEN_ADDR.TrimStart(":")
    $wsUrl = "ws://127.0.0.1:$port/ws/agent"
    Write-Host "[Agent] Запуск локального агента ($wsUrl)..." -ForegroundColor Green
    Start-Process -FilePath "$RootDir\bin\agent.exe" -ArgumentList "-server", $wsUrl, "-uid", "vps-local-01", "-token", "dev-agent-token" -WorkingDirectory $RootDir
}

function Stop-All {
    Get-Process -Name "server", "agent" -ErrorAction SilentlyContinue | Stop-Process -Force
    Write-Host "[OK] Процессы server.exe и agent.exe остановлены." -ForegroundColor Yellow
}

function Show-Status {
    Write-Host "`n--- Статус системы ---" -ForegroundColor Cyan
    $dockerStatus = docker ps -a --filter "name=server-monitor-db" --format "{{.Names}}: {{.Status}}" 2>$null
    if ($dockerStatus) {
        Write-Host "Docker DB: $dockerStatus"
    }
    $svc = Get-Service -Name "postgresql*" -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($svc) {
        Write-Host "Локальный PostgreSQL ($($svc.Name)): $($svc.Status)"
    }
    $procs = Get-Process -Name "server", "agent" -ErrorAction SilentlyContinue
    if ($procs) {
        $procs | Format-Table ProcessName, Id, @{Label="RAM (MB)";Expression={[math]::Round($_.WorkingSet64/1MB,1)}} -AutoSize
    } else {
        Write-Host "Процессы server.exe / agent.exe не запущены." -ForegroundColor DarkGray
    }
    $port = $env:LISTEN_ADDR.TrimStart(":")
    Write-Host "Адрес панели: http://127.0.0.1:$port"
    Write-Host "DATABASE_URL: $($env:DATABASE_URL)" -ForegroundColor DarkGray
}

while ($true) {
    $port = $env:LISTEN_ADDR.TrimStart(":")
    Write-Host "`n==============================================" -ForegroundColor DarkCyan
    Write-Host "  InfraPulse — Меню управления (порт :$port)" -ForegroundColor Cyan
    Write-Host "==============================================" -ForegroundColor DarkCyan
    Write-Host "  1. Запустить всё (PostgreSQL + Сервер + Локальный агент)"
    Write-Host "  2. Запустить только Центральный сервер"
    Write-Host "  3. Запустить только Локальный агент"
    Write-Host "  4. Запустить Frontend Dev (Vite :5173)"
    Write-Host "  5. Пересобрать проект (Windows + Linux + Frontend)"
    Write-Host "  6. Запустить тесты (go test)"
    Write-Host "  7. Статус сервисов и процессов"
    Write-Host "  8. Остановить сервер и агент"
    Write-Host "  9. Изменить порт сервера (текущий: $port)"
    Write-Host "  c. Настроить DATABASE_URL (PostgreSQL / .env)"
    Write-Host "  0. Выход"
    Write-Host "==============================================" -ForegroundColor DarkCyan

    $choice = Read-Host "Выберите действие"
    switch ($choice.ToLower()) {
        "1" {
            if (Start-Backend) {
                Start-LocalAgent
                Start-Process "http://127.0.0.1:$port"
            }
        }
        "2" { [void](Start-Backend) }
        "3" { Start-LocalAgent }
        "4" {
            Start-Process -FilePath "npm" -ArgumentList "run", "dev" -WorkingDirectory "$RootDir\frontend"
        }
        "5" { Build-All }
        "6" { go test -count=1 -v ./... }
        "7" { Show-Status }
        "8" { Stop-All }
        "9" {
            $newPort = Read-Host "Введите новый порт (например 8080 или 8090)"
            if ($newPort -match '^\d+$') {
                Save-DotEnvVar "LISTEN_ADDR" ":$newPort"
                Write-Host "[OK] Порт сохранён: $env:LISTEN_ADDR" -ForegroundColor Green
            } else {
                Write-Host "Некорректный порт." -ForegroundColor Red
            }
        }
        "c" { Configure-Database }
        "0" { exit 0 }
        default { Write-Host "Неизвестная команда: $choice" -ForegroundColor Red }
    }
}
