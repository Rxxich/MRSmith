# Runs the panel locally on Windows with settings from .env.local (data in .\.localdata).
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$envFile = Join-Path $root '.env.local'
if (Test-Path $envFile) {
  foreach ($line in Get-Content $envFile) {
    if ($line -match '^\s*([A-Z_][A-Z0-9_]*)\s*=\s*(.*)$') {
      [Environment]::SetEnvironmentVariable($Matches[1], $Matches[2].Trim(), 'Process')
    }
  }
}
if (-not $env:MRSMITH_DATA_DIR) { $env:MRSMITH_DATA_DIR = Join-Path $root '.localdata' }
$go = (Get-Command go -ErrorAction SilentlyContinue).Source
if (-not $go) { $go = 'C:\Program Files\Go\bin\go.exe' }
Set-Location (Join-Path $root 'backend')
# Node agent builds the panel hands out at /agent/bin/.
if (-not $env:MRSMITH_AGENT_DIR) { $env:MRSMITH_AGENT_DIR = Join-Path $env:MRSMITH_DATA_DIR 'agent' }
foreach ($arch in 'amd64', 'arm64') {
  $env:CGO_ENABLED = '0'; $env:GOOS = 'linux'; $env:GOARCH = $arch
  & $go build -trimpath -ldflags '-s -w' -o (Join-Path $env:MRSMITH_AGENT_DIR "mrsmith-agent-linux-$arch") ./cmd/mrsmith-agent
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}
Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED
& $go run ./cmd/mrsmith serve
exit $LASTEXITCODE
