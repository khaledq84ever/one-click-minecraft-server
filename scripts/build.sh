#!/usr/bin/env bash
# Builds the Windows programs and their checksums into dist/.
# VERSION=1.2.3 sets the version; without it, main.go decides.
set -euo pipefail
cd "$(dirname "$0")/.."
export CGO_ENABLED=0 GOOS=windows
mkdir -p dist
FLAGS="-s -w${VERSION:+ -X main.version=$VERSION}"
GOARCH=amd64 go build -trimpath -ldflags "$FLAGS" -o dist/OneClickMinecraftServer.exe .
GOARCH=arm64 go build -trimpath -ldflags "$FLAGS" -o dist/OneClickMinecraftServer-arm64.exe .
cd dist && sha256sum OneClickMinecraftServer.exe OneClickMinecraftServer-arm64.exe | tee SHA256SUMS.txt
