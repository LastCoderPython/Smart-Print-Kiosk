# Runs the edge-go test suite inside Docker (Linux + cgo + -race), so it works
# on hosts without a 64-bit gcc (e.g. Windows with 32-bit MinGW).
# Usage: .\docker-test.ps1                     (full suite)
#        .\docker-test.ps1 ./internal/ledger   (one package)
param([string]$Pkg = "./...")

$repo = Split-Path $PSScriptRoot -Parent
docker run --rm `
  -v "${repo}:/app" `
  -v kiosk-gomod-cache:/go/pkg/mod `
  -w /app/edge-go `
  golang:1.24-alpine `
  sh -c "apk add --no-cache gcc musl-dev >/dev/null 2>&1 && go test -race $Pkg"
exit $LASTEXITCODE
