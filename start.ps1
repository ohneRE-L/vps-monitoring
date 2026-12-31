# InfraPulse — Консольное меню запуска
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8
$RootDir = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $RootDir

$EnvFile = Join-Path $RootDir ".env"

function Load-DotEnv {
    if (Test-Path $EnvFile) {
        Get-Content -LiteralPath $EnvFile -Encoding UTF8 | ForEach-Object {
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
        $lines = @(Get-Content -LiteralPath $EnvFile -Encoding UTF8 | Where-Object { $_ -notmatch "^\s*$Key\s*=" })
    }
    $lines += "$Key=$Value"
    Set-Content -LiteralPath $EnvFile -Value $lines -Encoding UTF8 -ErrorAction Stop
    [Environment]::SetEnvironmentVariable($Key, $Value, "Process")
}

Load-DotEnv

if (-not $env:LISTEN_ADDR) {
    $env:LISTEN_ADDR = "127.0.0.1:8090"
}
function New-ProjectSecret {
    $bytes = New-Object byte[] 32
    $generator = [Security.Cryptography.RandomNumberGenerator]::Create()
    try { $generator.GetBytes($bytes) } finally { $generator.Dispose() }
    return [BitConverter]::ToString($bytes).Replace('-', '').ToLowerInvariant()
}

function Initialize-DatabaseSettings {
    if ($env:DATABASE_URL) { return }
    if (!$env:POSTGRES_PASSWORD) {
        $dockerReady = $false
        if (Get-Command docker -ErrorAction SilentlyContinue) {
            $existing = docker ps -aq --filter "name=^/server-monitor-db$" 2>$null
            $dockerReady = $LASTEXITCODE -eq 0
        }
        if ((Test-LocalListener 5432) -or !$dockerReady) {
            Write-Host '[DB] Для существующей базы укажите DATABASE_URL. Для новой базы Docker запустите Docker и освободите порт 5432.'
            Configure-Database
            if (!$env:DATABASE_URL) { throw 'Требуется DATABASE_URL' }
            return
        }
        if ($existing) {
            $password = Read-Host 'Пароль существующей базы проекта в Docker' -AsSecureString
            if (!$password.Length) { throw 'Укажите POSTGRES_PASSWORD в .env' }
            Save-DotEnvVar POSTGRES_PASSWORD ([Net.NetworkCredential]::new('', $password).Password)
        } else {
            Save-DotEnvVar POSTGRES_PASSWORD (New-ProjectSecret)
        }
    }
    $password = [uri]::EscapeDataString($env:POSTGRES_PASSWORD)
    $env:DATABASE_URL = "postgres://monitor:${password}@127.0.0.1:5432/server_monitor?sslmode=disable"
}

function Configure-Database {
    Write-Host "Пример для локального postgres: postgres://postgres:ВАШ_ПАРОЛЬ@127.0.0.1:5432/server_monitor?sslmode=disable" -ForegroundColor DarkGray
    $newUrl = Read-Host "Введите новый DATABASE_URL (Enter — оставить без изменений)" -AsSecureString
    if ($newUrl.Length) {
        Save-DotEnvVar "DATABASE_URL" ([Net.NetworkCredential]::new('', $newUrl).Password)
        Write-Host "[OK] DATABASE_URL сохранён в .env" -ForegroundColor Green
    }
}

function Get-ApiPort {
    if ($env:LISTEN_ADDR -notmatch ':(\d{1,5})$' -or [int]$Matches[1] -lt 1 -or [int]$Matches[1] -gt 65535) {
        throw 'Некорректный LISTEN_ADDR'
    }
    return [int]$Matches[1]
}

function Get-LocalApiAddress {
    $hostName = $env:LISTEN_ADDR -replace ':\d+$', ''
    if ($hostName -in @('', '0.0.0.0')) { $hostName = '127.0.0.1' }
    if ($hostName -eq '[::]') { $hostName = '[::1]' }
    $scheme = if ($env:TLS_CERT_FILE) { 'https' } else { 'http' }
    return "${scheme}://${hostName}:$(Get-ApiPort)"
}

function Initialize-LocalSettings {
    if ($env:DEMO_MODE -eq '1') { return }
    foreach ($key in @('JWT_SECRET','LOCAL_AGENT_TOKEN')) {
        if (![Environment]::GetEnvironmentVariable($key,'Process')) {
            Save-DotEnvVar $key (New-ProjectSecret)
            Write-Host "[Config] Создан $key в .env"
        }
    }
}

function Get-ProjectProcess([ValidateSet('server','agent')] [string]$Name) {
    $file = "$RootDir\bin\$Name.pid.json"
    if (!(Test-Path -LiteralPath $file)) { return }
    try {
        $info = Get-Content -LiteralPath $file -Raw | ConvertFrom-Json
        $proc = Get-Process -Id $info.Id -ErrorAction Stop
        if ($proc.Path -eq "$RootDir\bin\$Name.exe" -and $proc.StartTime.ToUniversalTime().Ticks.ToString() -eq $info.StartTicks) {
            return $proc
        }
    } catch { return }
}

function Save-ProjectProcess($Process, [string]$Name) {
    @{ Id = $Process.Id; StartTicks = $Process.StartTime.ToUniversalTime().Ticks.ToString() } |
        ConvertTo-Json | Set-Content -LiteralPath "$RootDir\bin\$Name.pid.json" -Encoding UTF8
}

function Test-LocalListener([int]$Port) {
    return $Port -in [Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners().Port
}

function Ensure-Postgres {
    $database = [uri]$env:DATABASE_URL
    if (!$database.IsLoopback -or $database.Port -notin @(-1,5432)) { return }
    if (Test-LocalListener 5432) {
        Write-Host '[DB] Порт 5432 занят. Проверку подключения выполнит сервер.'
        return
    }
    if (Get-Command docker -ErrorAction SilentlyContinue) {
        $dockerCheck = docker info --format "{{.ServerVersion}}" 2>$null
        if ($LASTEXITCODE -eq 0 -and $dockerCheck) {
            if (!$env:POSTGRES_PASSWORD) {
                Write-Host '[DB] Используется свой DATABASE_URL. Для запуска контейнера задайте POSTGRES_PASSWORD.'
                return
            }
            docker compose up -d postgres | Out-Host
            if ($LASTEXITCODE -ne 0) { throw 'Не удалось запустить PostgreSQL' }
            for ($i=0; $i -lt 20; $i++) {
                docker exec server-monitor-db pg_isready -U monitor -d server_monitor *>$null
                if ($LASTEXITCODE -eq 0) { return }
                Start-Sleep -Seconds 1
            }
            throw 'PostgreSQL не ответил за 20 секунд'
        }
    }
    $svc = @(Get-Service -Name 'postgresql*' -ErrorAction SilentlyContinue)
    if ($svc.Count -eq 1 -and $svc[0].Status -ne 'Running') {
        Start-Service -Name $svc[0].Name -ErrorAction Stop
    }
}

function Ensure-Binaries {
    $sources = @{
        'bin/server.exe' = @('backend', 'shared', 'go.mod', 'go.sum')
        'bin/agent.exe' = @('agent', 'shared', 'go.mod', 'go.sum')
        'frontend/dist/index.html' = @('frontend/src', 'frontend/index.html', 'frontend/vite.config.ts', 'frontend/tsconfig.json', 'frontend/package.json', 'frontend/package-lock.json')
    }
    foreach ($target in $sources.Keys) {
        $binary = Get-Item -LiteralPath (Join-Path $RootDir $target) -ErrorAction SilentlyContinue
        $latest = Get-ChildItem -LiteralPath $sources[$target] -Recurse -File -ErrorAction SilentlyContinue |
            Sort-Object LastWriteTimeUtc -Descending | Select-Object -First 1
        if (!$binary -or $latest.LastWriteTimeUtc -gt $binary.LastWriteTimeUtc) {
            Build-All | Out-Host
            return
        }
    }
}

function Build-All {
    Write-Host "`n--- Сборка Go и Frontend ---" -ForegroundColor Cyan
    New-Item -ItemType Directory -Force -Path "$RootDir\bin" | Out-Null
    go build -o "$RootDir\bin\server.exe" ./backend
    if ($LASTEXITCODE -ne 0) { throw "Ошибка сборки server.exe" }
    go build -o "$RootDir\bin\agent.exe" ./agent
    if ($LASTEXITCODE -ne 0) { throw "Ошибка сборки agent.exe" }

    $prevCgo = $env:CGO_ENABLED; $prevOs = $env:GOOS; $prevArch = $env:GOARCH
    $env:CGO_ENABLED = "0"; $env:GOOS = "linux"; $env:GOARCH = "amd64"
    go build -ldflags="-s -w" -o "$RootDir\bin\server-agent-linux" ./agent
    $env:CGO_ENABLED = $prevCgo; $env:GOOS = $prevOs; $env:GOARCH = $prevArch

    if ($LASTEXITCODE -ne 0) { throw "Ошибка сборки агента Linux" }
    Push-Location "$RootDir\frontend"
    try {
        $lockHash = (Get-FileHash -LiteralPath 'package-lock.json' -Algorithm SHA256).Hash
        $installedHash = Get-Content -LiteralPath 'node_modules/.infrapulse-lock' -ErrorAction SilentlyContinue
        if ($installedHash -ne $lockHash) {
            npm ci
            if ($LASTEXITCODE -ne 0) { throw 'Ошибка установки зависимостей' }
            Set-Content -LiteralPath 'node_modules/.infrapulse-lock' -Value $lockHash
        }
        npm run build
        if ($LASTEXITCODE -ne 0) { throw 'Ошибка сборки панели' }
    } finally { Pop-Location }
    Write-Host "[OK] Сборка завершена!" -ForegroundColor Green
}

function Start-Backend {
    if (Get-ProjectProcess server) { return $true }
    if (Test-LocalListener (Get-ApiPort)) { throw 'Порт сервера занят. Выберите другой порт в пункте 9.' }
    Initialize-DatabaseSettings
    Ensure-Postgres
    Ensure-Binaries
    Initialize-LocalSettings
    $logErr = Join-Path $RootDir "server_err.log"
    foreach ($attempt in 1,2) {
        $proc = Start-Process -FilePath "$RootDir\bin\server.exe" -WorkingDirectory $RootDir -PassThru -RedirectStandardError $logErr -RedirectStandardOutput "$RootDir\server_out.log" -WindowStyle Hidden
        $env:INITIAL_ADMIN_PASSWORD = $null
        if (!$proc.HasExited) { Save-ProjectProcess $proc server }
        for ($i=0; $i -lt 80 -and !$proc.HasExited; $i++) {
            Start-Sleep -Milliseconds 200
            if ((Test-LocalListener (Get-ApiPort)) -and !$proc.HasExited) {
                try {
                    $health = Invoke-RestMethod -Uri "$(Get-LocalApiAddress)/api/health" -TimeoutSec 2 -ErrorAction Stop
                    if ($health.status -eq 'ok') { return $true }
                } catch { continue }
            }
        }
        if (!$proc.HasExited) { throw 'Нет ответа от API. Проверьте server_err.log.' }
        $reason = Get-Content -Raw -LiteralPath $logErr
        if ($attempt -eq 1 -and $reason -match 'INITIAL_ADMIN_PASSWORD') {
            $password = Read-Host 'Задайте новый пароль admin (12–72 байта)' -AsSecureString
            $env:INITIAL_ADMIN_PASSWORD = [Net.NetworkCredential]::new('', $password).Password
            continue
        }
        throw $reason
    }
}

function Start-LocalAgent {
    if (Get-ProjectProcess agent) { return }
    Ensure-Binaries
    Initialize-LocalSettings
    $env:SERVER_URL = ((Get-LocalApiAddress) -replace '^http', 'ws') + '/ws/agent'
    $env:AGENT_UID = 'vps-local-01'
    $env:AGENT_TOKEN = $env:LOCAL_AGENT_TOKEN
    if (!$env:AGENT_FILES_DIR) { $env:AGENT_FILES_DIR = Join-Path $env:LOCALAPPDATA 'InfraPulse\files' }
    if ($env:DEMO_MODE -eq '1' -and !$env:AGENT_TOKEN) { $env:AGENT_TOKEN = 'dev-agent-token' }
    $proc = Start-Process -FilePath "$RootDir\bin\agent.exe" -WorkingDirectory $RootDir -WindowStyle Hidden -PassThru -RedirectStandardError "$RootDir\agent_err.log" -RedirectStandardOutput "$RootDir\agent_out.log"
    $env:AGENT_TOKEN = $null
    Save-ProjectProcess $proc agent
}

function Stop-All {
    foreach ($name in @('agent','server')) {
        $proc = Get-ProjectProcess $name
        if ($proc) {
            if ($name -eq 'agent') {
                $stopEvent = $null
                try {
                    if ([Threading.EventWaitHandle]::TryOpenExisting("Local\InfraPulse-Stop-$($proc.Id)", [ref]$stopEvent)) {
                        [void]$stopEvent.Set()
                        [void]$proc.WaitForExit(4000)
                    }
                } finally { if ($stopEvent) { $stopEvent.Dispose() } }
            }
            if (!$proc.HasExited) { Stop-Process -InputObject $proc -ErrorAction Stop }
            Remove-Item -LiteralPath "$RootDir\bin\$name.pid.json" -ErrorAction SilentlyContinue
        }
    }
    Write-Host "[OK] Процессы проекта остановлены." -ForegroundColor Yellow
}

function Show-Status {
    Write-Host "`n--- Статус системы ---" -ForegroundColor Cyan
    $dockerStatus = if (Get-Command docker -ErrorAction SilentlyContinue) { docker ps -a --filter "name=server-monitor-db" --format "{{.Names}}: {{.Status}}" 2>$null }
    if ($dockerStatus) {
        Write-Host "Docker DB: $dockerStatus"
    }
    $svc = Get-Service -Name "postgresql*" -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($svc) {
        Write-Host "Локальный PostgreSQL ($($svc.Name)): $($svc.Status)"
    }
    $procs = @(Get-ProjectProcess server; Get-ProjectProcess agent)
    if ($procs) {
        $procs | Format-Table ProcessName, Id, @{Label="RAM (MB)";Expression={[math]::Round($_.WorkingSet64/1MB,1)}} -AutoSize
    } else {
        Write-Host "Процессы server.exe / agent.exe не запущены." -ForegroundColor DarkGray
    }
    Write-Host "Адрес панели: $(Get-LocalApiAddress)"
}

while ($true) {
    $port = Get-ApiPort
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
    try {
    switch ($choice.ToLower()) {
        "1" {
            if (Start-Backend) {
                Start-LocalAgent
                Start-Process (Get-LocalApiAddress)
            }
        }
        "2" { [void](Start-Backend) }
        "3" { Start-LocalAgent }
        "4" {
            Start-Process -FilePath "npm.cmd" -ArgumentList "run", "dev" -WorkingDirectory "$RootDir\frontend" -WindowStyle Hidden
        }
        "5" { Build-All }
        "6" { go test -count=1 -v ./... }
        "7" { Show-Status }
        "8" { Stop-All }
        "9" {
            $newPort = Read-Host "Введите новый порт (например 8080 или 8090)"
            if ($newPort -match '^\d{1,5}$' -and [int]$newPort -ge 1 -and [int]$newPort -le 65535) {
                if ((Get-ProjectProcess server) -or (Get-ProjectProcess agent)) { throw 'Сначала остановите процессы через пункт 8' }
                Save-DotEnvVar "LISTEN_ADDR" ($env:LISTEN_ADDR -replace ':\d+$', ":$newPort")
                Write-Host "[OK] Порт сохранён: $env:LISTEN_ADDR" -ForegroundColor Green
            } else {
                Write-Host "Некорректный порт." -ForegroundColor Red
            }
        }
        "c" { Configure-Database }
        "0" { exit 0 }
        default { Write-Host "Неизвестная команда: $choice" -ForegroundColor Red }
    }
    } catch { Write-Host $_.Exception.Message -ForegroundColor Red }
}
