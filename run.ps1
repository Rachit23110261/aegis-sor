[CmdletBinding()]
param(
    [string]$WorkerDate = "",
    [switch]$SkipBuild,
    [switch]$Headless
)

$ErrorActionPreference = "Stop"
$RootDir = if ($PSScriptRoot) { $PSScriptRoot } else { (Get-Location).Path }
Set-Location $RootDir

# Ensure Docker CLI & common C++ toolchains are on PATH for this session
foreach ($extraDir in @(
    "$env:LOCALAPPDATA\Programs\DockerDesktop\resources\bin",
    "C:\Program Files\Docker\Docker\resources\bin",
    "C:\msys64\ucrt64\bin",
    "C:\msys64\mingw64\bin"
)) {
    if ((Test-Path $extraDir) -and ($env:Path -notlike "*$extraDir*")) {
        $env:Path += ";$extraDir"
    }
}

function Invoke-NativeQuiet {
    param([scriptblock]$Command)
    $prev = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $output = & $Command 2>&1
        return [pscustomobject]@{
            ExitCode = $LASTEXITCODE
            Output   = ($output -join "`n")
        }
    } catch {
        return [pscustomobject]@{
            ExitCode = 1
            Output   = $_.Exception.Message
        }
    } finally {
        $ErrorActionPreference = $prev
    }
}

function Test-DockerReady {
    return (Invoke-NativeQuiet { docker info }).ExitCode -eq 0
}

function Test-AegisPostgresReady {
    return (Invoke-NativeQuiet {
        docker exec aegis-postgres psql -U aegis -d aegis_sor -c "SELECT 1;"
    }).ExitCode -eq 0
}

function Import-DotEnvFile {
    param([string]$Path)
    if (-not (Test-Path $Path)) { return }
    foreach ($rawLine in Get-Content $Path) {
        $line = $rawLine.Trim()
        if (-not $line -or $line.StartsWith("#")) { continue }
        $eqIdx = $line.IndexOf("=")
        if ($eqIdx -lt 1) { continue }
        $key = $line.Substring(0, $eqIdx).Trim()
        $val = $line.Substring($eqIdx + 1).Trim().Trim('"').Trim("'")
        if (-not [Environment]::GetEnvironmentVariable($key, "Process")) {
            [Environment]::SetEnvironmentVariable($key, $val, "Process")
        }
    }
}

# Load environment overrides early (.env, then web/.env.local)
Import-DotEnvFile (Join-Path $RootDir ".env")
Import-DotEnvFile (Join-Path $RootDir "web\.env.local")
if (-not $env:GOOGLE_CLIENT_ID -and $env:VITE_GOOGLE_CLIENT_ID) {
    $env:GOOGLE_CLIENT_ID = $env:VITE_GOOGLE_CLIENT_ID
}

# ============================================================================
# [1/5] PostgreSQL Container & Idempotent Admin Migrations
# ============================================================================
Write-Host "[1/5] Checking aegis-postgres container (127.0.0.1:15432)..." -ForegroundColor Cyan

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
            if (Test-DockerReady) { $ready = $true; break }
            if ($i % 5 -eq 0) {
                Write-Host "  Waiting for Docker daemon ($($i * 2)s)..." -ForegroundColor DarkGray
            }
        }
        if (-not $ready) {
            throw "Timed out after 180s waiting for Docker Desktop engine."
        }
    }

    Write-Host "Starting aegis-postgres container..." -ForegroundColor Cyan
    $up = Invoke-NativeQuiet { docker compose up -d }
    if ($up.ExitCode -ne 0) {
        throw "docker compose up -d failed (exit $($up.ExitCode)):`n$($up.Output)"
    }

    $pgReady = $false
    for ($i = 0; $i -lt 40; $i++) {
        if (Test-AegisPostgresReady) { $pgReady = $true; break }
        Start-Sleep -Milliseconds 500
    }
    if (-not $pgReady) {
        throw "PostgreSQL container 'aegis-postgres' did not become ready in time."
    }
}

# Apply SQL migrations as table-owner 'aegis' before starting least-privilege services
$migrationDir = Join-Path $RootDir "internal\store\migrations"
if (Test-Path $migrationDir) {
    $sqlFiles = Get-ChildItem -Path $migrationDir -Filter "*.sql" | Sort-Object Name
    foreach ($file in $sqlFiles) {
        $sqlRaw = Get-Content $file.FullName -Raw
        $prev = $ErrorActionPreference
        $ErrorActionPreference = "Continue"
        $migOut = $sqlRaw | & docker exec -i aegis-postgres psql -v ON_ERROR_STOP=1 -U aegis -d aegis_sor 2>&1
        $migExit = $LASTEXITCODE
        $ErrorActionPreference = $prev
        if ($migExit -ne 0) {
            throw "Migration $($file.Name) failed:`n$($migOut -join "`n")"
        }
    }
}

# ============================================================================
# [2/5] Compile C++20 Matching Engine & Go Binaries (When Stale or Missing)
# ============================================================================
$cppDir    = Join-Path $RootDir "cpp-engine"
$engineExe = Join-Path $cppDir "matching_engine.exe"
$binDir    = Join-Path $RootDir "bin"
$simExe    = Join-Path $binDir "abms-sim.exe"
$workerExe = Join-Path $binDir "leaderboard-worker.exe"

if (-not $SkipBuild) {
    Write-Host "[2/5] Verifying C++20 venue engine & Go binaries..." -ForegroundColor Cyan

    $cppSources = Get-ChildItem -Path $cppDir -Include *.cpp,*.hpp -Recurse -ErrorAction SilentlyContinue
    $needsCppBuild = (-not (Test-Path $engineExe))
    if (-not $needsCppBuild -and $cppSources) {
        $exeTime = (Get-Item $engineExe).LastWriteTimeUtc
        $newestSrc = ($cppSources | Sort-Object LastWriteTimeUtc -Descending | Select-Object -First 1).LastWriteTimeUtc
        if ($newestSrc -gt $exeTime) {
            $needsCppBuild = $true
        }
    }

    if ($needsCppBuild) {
        $mainCpp = Join-Path $cppDir "main.cpp"
        if (-not (Test-Path $mainCpp)) {
            throw "C++ source not found at $mainCpp"
        }
        Write-Host "  Compiling C++20 matching_engine.exe..." -ForegroundColor DarkCyan
        if (Get-Command g++ -ErrorAction SilentlyContinue) {
            $cc = Invoke-NativeQuiet { g++ -O3 -std=c++20 -Wall -Wextra $mainCpp -o $engineExe -lws2_32 }
        } elseif (Get-Command cl.exe -ErrorAction SilentlyContinue) {
            $cc = Invoke-NativeQuiet { cl.exe /nologo /O2 /std:c++20 /EHsc $mainCpp /Fe:$engineExe ws2_32.lib }
        } else {
            throw "Neither g++ nor cl.exe found on PATH to compile $mainCpp"
        }
        if ($cc.ExitCode -ne 0) {
            throw "C++20 matching engine compilation failed:`n$($cc.Output)"
        }
    }

    New-Item -ItemType Directory -Path $binDir -Force | Out-Null
    Write-Host "  Building Go gateway & daily worker binaries..." -ForegroundColor DarkCyan
    $gb1 = Invoke-NativeQuiet { go build -o $simExe ./cmd/abms-sim }
    if ($gb1.ExitCode -ne 0) {
        throw "Failed to build cmd/abms-sim:`n$($gb1.Output)"
    }
    $gb2 = Invoke-NativeQuiet { go build -o $workerExe ./cmd/leaderboard-worker }
    if ($gb2.ExitCode -ne 0) {
        throw "Failed to build cmd/leaderboard-worker:`n$($gb2.Output)"
    }
} elseif (-not (Test-Path $engineExe) -or -not (Test-Path $simExe)) {
    throw "-SkipBuild was passed, but required binaries in cpp-engine/ or bin/ are missing."
}

# ============================================================================
# [3/5] Start Dual C++20 Venue Clusters (Live: 9101-9103 | Worker: 9201-9203)
# ============================================================================
Get-Process -Name "matching_engine" -ErrorAction SilentlyContinue | Stop-Process -Force

Write-Host "[3/5] Starting C++20 venues (Live: 9101-9103 | Worker Arena: 9201-9203)..." -ForegroundColor Cyan
$venueSpecs = @(
    @{ Id = "1"; Port = "9101" },
    @{ Id = "2"; Port = "9102" },
    @{ Id = "3"; Port = "9103" },
    @{ Id = "1"; Port = "9201" },
    @{ Id = "2"; Port = "9202" },
    @{ Id = "3"; Port = "9203" }
)

$venueProcs = @()
$feProc = $null

try {
    foreach ($v in $venueSpecs) {
        $venueProcs += Start-Process -FilePath $engineExe -ArgumentList $v.Id, $v.Port -PassThru -NoNewWindow
    }

    # ========================================================================
    # [4/5] Start Vite React Frontend (Unless -Headless)
    # ========================================================================
    if (-not $Headless) {
        $webPkg = Join-Path $RootDir "web\package.json"
        if (-not (Test-Path $webPkg)) {
            $foundPkg = Get-ChildItem -Path $RootDir -Directory |
                Where-Object { $_.Name -notin @("node_modules", ".git", "cpp-engine", "cmd", "internal", "bin") } |
                ForEach-Object { Get-ChildItem -Path $_.FullName -Filter "package.json" -ErrorAction SilentlyContinue } |
                Where-Object { (Get-Content $_.FullName -Raw) -match '"dev"' } |
                Select-Object -First 1
            if ($foundPkg) { $webPkg = $foundPkg.FullName }
        }

        if (Test-Path $webPkg) {
            $feDir = Split-Path -Parent $webPkg
            if (-not (Test-Path (Join-Path $feDir "node_modules"))) {
                Write-Host "  Installing frontend dependencies in $feDir..." -ForegroundColor DarkCyan
                $npmInst = Invoke-NativeQuiet { npm --prefix $feDir install }
                if ($npmInst.ExitCode -ne 0) {
                    throw "npm install failed:`n$($npmInst.Output)"
                }
            }
            Write-Host "[4/5] Starting React UI from $feDir (http://localhost:5173)..." -ForegroundColor Cyan
            $feProc = Start-Process -FilePath "cmd.exe" -ArgumentList "/c", "npm", "run", "dev" -WorkingDirectory $feDir -PassThru -NoNewWindow
        } else {
            Write-Warning "No Vite package.json found; running backend only."
        }
    } else {
        Write-Host "[4/5] Headless mode enabled; skipping Vite frontend." -ForegroundColor DarkGray
    }

    # Configure least-privilege PostgreSQL connection strings
    $env:DATABASE_URL        = "postgres://aegis_web:aegis_web_dev_password@127.0.0.1:15432/aegis_sor?sslmode=disable"
    $env:WORKER_DATABASE_URL = "postgres://aegis_worker:aegis_worker_dev_password@127.0.0.1:15432/aegis_sor?sslmode=disable"

    # Optional: execute an isolated deterministic daily batch before serving live traffic
    if ($WorkerDate -ne "") {
        Write-Host "[Worker] Running deterministic out-of-sample batch for $WorkerDate on ports 9201-9203..." -ForegroundColor Magenta
        & $workerExe --date $WorkerDate --v1 127.0.0.1:9201 --v2 127.0.0.1:9202 --v3 127.0.0.1:9203
        if ($LASTEXITCODE -ne 0) {
            throw "Leaderboard worker failed with exit code $LASTEXITCODE"
        }
    }

    # ========================================================================
    # [5/5] Start Go Sharded Execution Gateway & Telemetry Hub
    # ========================================================================
    Write-Host "[5/5] Starting Go Execution Gateway & Telemetry Hub (http://localhost:8080)..." -ForegroundColor Cyan
    & $simExe -v1 127.0.0.1:9101 -v2 127.0.0.1:9102 -v3 127.0.0.1:9103 -http :8080
}
finally {
    Write-Host "`nShutting down AegisSOR stack..." -ForegroundColor Yellow
    if ($feProc -and -not $feProc.HasExited) {
        & taskkill.exe /F /T /PID $($feProc.Id) *> $null
    }
    foreach ($proc in $venueProcs) {
        if ($proc -and -not $proc.HasExited) {
            Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
        }
    }
}