#!/bin/bash
# Runs the edge-go test suite inside Docker (Linux + cgo + -race).
# Usage: ./docker-test.sh [package]   (default ./...)
set -e
REPO="$(cd "$(dirname "$0")/.." && pwd)"
PKG="${1:-./...}"
docker run --rm \
  -v "$REPO:/app" \
  -v kiosk-gomod-cache:/go/pkg/mod \
  -w /app/edge-go \
  golang:1.24-alpine \
  sh -c "apk add --no-cache gcc musl-dev >/dev/null 2>&1 && go test -race $PKG"
