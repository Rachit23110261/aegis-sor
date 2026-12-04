$ErrorActionPreference = "Stop"

# 1. Start the 3 persistent C++20 matching engine servers
$v1 = Start-Process -FilePath ".\cpp-engine\matching_engine.exe" -ArgumentList "1","9101" -PassThru -NoNewWindow
$v2 = Start-Process -FilePath ".\cpp-engine\matching_engine.exe" -ArgumentList "2","9102" -PassThru -NoNewWindow
$v3 = Start-Process -FilePath ".\cpp-engine\matching_engine.exe" -ArgumentList "3","9103" -PassThru -NoNewWindow
$fe = $null

try {
    # 2. Locate the Vite React subdirectory (ignore root package.json and node_modules)
    $pkg = Get-ChildItem -Path $PSScriptRoot -Directory |
        Where-Object { $_.Name -notin @("node_modules", ".git", "cpp-engine", "cmd", "internal") } |
        ForEach-Object { Get-ChildItem -Path $_.FullName -Filter "package.json" -ErrorAction SilentlyContinue } |
        Where-Object { (Get-Content $_.FullName -Raw) -match '"dev"' } |
        Select-Object -First 1

    if ($pkg) {
        $feDir = $pkg.Directory.FullName
        Write-Host "Starting React UI from $feDir ..." -ForegroundColor Cyan
        $fe = Start-Process -FilePath "cmd.exe" -ArgumentList "/c","npm","run","dev" -WorkingDirectory $feDir -PassThru -NoNewWindow
    } else {
        Write-Warning "No Vite package.json with a 'dev' script found in subfolders."
    }

    # 3. Start the Go Sharded Execution Gateway & Telemetry Hub
    go run ./cmd/abms-sim -v1 127.0.0.1:9101 -v2 127.0.0.1:9102 -v3 127.0.0.1:9103 -http :8080
}
finally {
    if ($fe) { Stop-Process -Id $fe.Id -ErrorAction SilentlyContinue }
    Stop-Process -Id $v1.Id, $v2.Id, $v3.Id -ErrorAction SilentlyContinue
}