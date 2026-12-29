# Windows x64, isolated local demo. Does not use the system PostgreSQL service.
param(
    [switch]$DownloadPostgres,
    [ValidateRange(1,65535)][int]$Port = 8081,
    [ValidateRange(1,65535)][int]$DatabasePort = 55432
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$local = Join-Path $root '.local'
$bin = Join-Path $local 'pg/bin'
$exe = Join-Path $root 'IGoGo.exe'
if (-not (Test-Path -LiteralPath $exe)) {throw 'Build first: go build -o IGoGo.exe ./cmd/api'}
if ($Port -eq $DatabasePort) {throw 'Choose two different ports'}
if (-not (Test-Path -LiteralPath "$bin/pg_ctl.exe")) {
    if (-not $DownloadPostgres) {throw 'First run needs -DownloadPostgres to fetch the portable PostgreSQL 15.20 archive (22 MB).'}
    New-Item -ItemType Directory -Force "$local/pg" | Out-Null
    $url = 'https://repo.maven.apache.org/maven2/io/zonky/test/postgres/embedded-postgres-binaries-windows-amd64/15.20.0/embedded-postgres-binaries-windows-amd64-15.20.0.jar'
    $file = "$local/postgres.jar"
    $expected = '30F1F9CBA838DF729A4A1E20786473E7CDA8573CAA16A7D3636168F70743800B'
    for ($i=0; $i -lt 8; $i++) {
        if ((Test-Path -LiteralPath $file) -and (Get-Item -LiteralPath $file).Length -ge 22772936) {break}
        curl.exe -fsSL --connect-timeout 15 --max-time 120 -C - -o $file $url
    }
    if ((Get-FileHash -Algorithm SHA256 -LiteralPath $file).Hash -ne $expected) {throw 'PostgreSQL download failed verification'}
    tar.exe -xf $file -C $local postgres-windows-x86_64.txz
    if ($LASTEXITCODE -ne 0) {throw 'Invalid PostgreSQL archive'}
    tar.exe -xf "$local/postgres-windows-x86_64.txz" -C "$local/pg"
    if ($LASTEXITCODE -ne 0) {throw 'PostgreSQL extraction failed'}
}
$data = "$local/data"
$secret = "$local/pgpass"
if (-not (Test-Path -LiteralPath "$data/PG_VERSION")) {
    $bytes = New-Object byte[] 32
    $rng = [Security.Cryptography.RandomNumberGenerator]::Create()
    try { $rng.GetBytes($bytes) } finally { $rng.Dispose() }
    [IO.File]::WriteAllText($secret,[Convert]::ToBase64String($bytes))
    & "$bin/initdb.exe" -D $data -U igogo -A scram-sha-256 "--pwfile=$secret" --locale=C --encoding=UTF8
    if ($LASTEXITCODE -ne 0) {throw 'initdb failed'}
}
$settings = @{
    HTTP_HOST = '127.0.0.1'; HTTP_PORT = "$Port"; DB_ENABLED = 'true'
    DB_USER = 'igogo'; DB_PASSWORD = [IO.File]::ReadAllText($secret); DB_NAME = 'postgres'
    DB_HOST = '127.0.0.1'; DB_PORT = "$DatabasePort"; DB_SSLMODE = 'disable'
    TRANSPORT_PROVIDER = 'mock'; WALKING_PROVIDER = 'mock'; WEATHER_PROVIDER = 'mock'; LLM_ENABLED = 'false'
}
$previous = @{}
foreach ($key in $settings.Keys) { $previous[$key] = [Environment]::GetEnvironmentVariable($key) }
& "$bin/pg_ctl.exe" -D $data -l "$local/postgres.log" -o "-h 127.0.0.1 -p $DatabasePort" -w start
if ($LASTEXITCODE -ne 0) {throw "Could not start PostgreSQL. Check $local/postgres.log"}
try {
    foreach ($key in $settings.Keys) { [Environment]::SetEnvironmentVariable($key, $settings[$key]) }
    Write-Host "Demo API on http://127.0.0.1:$Port/health. Press Ctrl+C to stop."
    Push-Location $root
    try {
        & $exe
        if ($LASTEXITCODE -ne 0) {throw 'IGoGo exited with an error'}
    } finally { Pop-Location }
} finally {
    foreach ($key in $settings.Keys) { [Environment]::SetEnvironmentVariable($key, $previous[$key]) }
    & "$bin/pg_ctl.exe" -D $data -m fast -w stop
}
