$ErrorActionPreference = "Stop"
$RootDir = if ($PSScriptRoot) { $PSScriptRoot } else { (Get-Location).Path }
Set-Location $RootDir

# Ensure Docker CLI is in PATH for the current session
foreach ($dockerDir in @(
    "$env:LOCALAPPDATA\Programs\DockerDesktop\resources\bin",
    "C:\Program Files\Docker\Docker\resources\bin"
)) {
    if ((Test-Path $dockerDir) -and ($env:Path -notlike "*$dockerDir*")) {
        $env:Path += ";$dockerDir"
    }
}

function Test-DockerReady {
    $prev = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $null = & docker info 2>&1
        return ($LASTEXITCODE -eq 0)
    } catch {
        return $false
    } finally {
        $ErrorActionPreference = $prev
    }
}

function Test-AegisPostgresReady {
    $prev = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $null = & docker exec aegis-postgres psql -U aegis -d aegis_sor -c "SELECT 1;" 2>&1
        return ($LASTEXITCODE -eq 0)
    } catch {
        return $false
    } finally {
        $ErrorActionPreference = $prev
    }
}

# 1. Start Docker Desktop (if needed) & bring up aegis-postgres on 127.0.0.1:15432
Write-Host "[1/4] Checking aegis-postgres container (127.0.0.1:15432)..." -ForegroundColor Cyan

if (-not (Test-AegisPostgresReady)) {
    if (-not (Test-DockerReady)) {
        $desktopExe = @(
            "$env:LOCALAPPDATA\Programs\DockerDesktop\Docker Desktop.exe",
            "C:\Program Files\Docker\Docker\Docker Desktop.exe"
        ) | Where-Object { Test-Path $_ } | Select-Object -First 1

        if (-not $desktopExe) {
            throw "Docker Desktop executable not found. Start Docker Desktop manually."
        }

        Write-Host "Launching Docker Desktop engine (cold WSL2 boot can take 30-90s)..." -ForegroundColor Yellow
        Start-Process -FilePath $desktopExe

        $ready = $false
        for ($i = 1; $i -le 90; $i++) {
            Start-Sleep -Seconds 2
            if (Test-DockerReady) {
                $ready = $true
                break
            }
            if ($i % 5 -eq 0) {
                Write-Host "  Still waiting for Docker daemon ($($i * 2)s)..." -ForegroundColor DarkGray
            }
        }
        if (-not $ready) {
            throw "Timed out after 180s waiting for Docker Desktop engine to start."
        }
    }

    Write-Host "Starting aegis-postgres container..." -ForegroundColor Cyan
    $prev = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    & docker compose up -d
    $composeExit = $LASTEXITCODE
    $ErrorActionPreference = $prev
    if ($composeExit -ne 0) {
        throw "docker compose up -d failed with exit code $composeExit"
    }

    $pgReady = $false
    for ($i = 0; $i -lt 40; $i++) {
        if (Test-AegisPostgresReady) {
            $pgReady = $true
            break
        }
        Start-Sleep -Milliseconds 500
    }
    if (-not $pgReady) {
        throw "PostgreSQL container 'aegis-postgres' did not become ready in time."
    }
}

# Clean up any leftover matching engine processes from an interrupted run
Get-Process -Name "matching_engine" -ErrorAction SilentlyContinue | Stop-Process -Force

$engineExe = Join-Path $RootDir "cpp-engine\matching_engine.exe"
if (-not (Test-Path $engineExe)) {
    throw "Matching engine binary not found at $engineExe"
}

# 2. Start the 3 persistent C++20 matching engine servers
Write-Host "[2/4] Starting 3 C++20 matching engines on ports 9101, 9102, 9103..." -ForegroundColor Cyan
$v1 = Start-Process -FilePath $engineExe -ArgumentList "1","9101" -PassThru -NoNewWindow
$v2 = Start-Process -FilePath $engineExe -ArgumentList "2","9102" -PassThru -NoNewWindow
$v3 = Start-Process -FilePath $engineExe -ArgumentList "3","9103" -PassThru -NoNewWindow
$fe = $null

try {
    # 3. Locate and start the Vite React UI
    $pkg = Get-ChildItem -Path $RootDir -Directory |
        Where-Object { $_.Name -notin @("node_modules", ".git", "cpp-engine", "cmd", "internal") } |
        ForEach-Object { Get-ChildItem -Path $_.FullName -Filter "package.json" -ErrorAction SilentlyContinue } |
        Where-Object { (Get-Content $_.FullName -Raw) -match '"dev"' } |
        Select-Object -First 1

    if ($pkg) {
        $feDir = $pkg.Directory.FullName
        Write-Host "[3/4] Starting React UI from $feDir (http://localhost:5173)..." -ForegroundColor Cyan
        $fe = Start-Process -FilePath "cmd.exe" -ArgumentList "/c","npm","run","dev" -WorkingDirectory $feDir -PassThru -NoNewWindow
    } else {
        Write-Warning "No Vite package.json with a 'dev' script found in subfolders."
    }

    # Load VITE_GOOGLE_CLIENT_ID from web/.env.local into Go's GOOGLE_CLIENT_ID
    if (-not $env:GOOGLE_CLIENT_ID) {
        foreach ($envFile in @(
            (Join-Path $RootDir ".env"),
            (Join-Path $RootDir "web\.env.local")
        )) {
            if (Test-Path $envFile) {
                $line = Get-Content $envFile |
                    Where-Object { $_ -match '^\s*(?:VITE_)?GOOGLE_CLIENT_ID\s*=\s*(.+)$' } |
                    Select-Object -First 1
                if ($line -and $Matches[1]) {
                    $env:GOOGLE_CLIENT_ID = $Matches[1].Trim().Trim('"').Trim("'")
                    break
                }
            }
        }
    }

    # Point Go explicitly to the Docker container on port 15432
    $env:DATABASE_URL = "postgres://aegis:aegis_dev_password@127.0.0.1:15432/aegis_sor?sslmode=disable"

    # 4. Start the Go Sharded Execution Gateway & Telemetry Hub
    Write-Host "[4/4] Starting Go Execution Gateway & Telemetry Hub (http://localhost:8080)..." -ForegroundColor Cyan
    go run ./cmd/abms-sim -v1 127.0.0.1:9101 -v2 127.0.0.1:9102 -v3 127.0.0.1:9103 -http :8080
}
finally {
    Write-Host "`nShutting down AegisSOR stack..." -ForegroundColor Yellow
    if ($fe) {
        & taskkill.exe /F /T /PID $($fe.Id) *> $null
    }
    foreach ($proc in @($v1, $v2, $v3)) {
        if ($proc -and -not $proc.HasExited) {
            Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
        }
    }
}