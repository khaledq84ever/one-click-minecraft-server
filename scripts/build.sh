#!/usr/bin/env bash
# Builds the Windows programs and their checksums into dist/.
set -euo pipefail
cd "$(dirname "$0")/.."
export CGO_ENABLED=0 GOOS=windows
mkdir -p dist
GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/OneClickMinecraftServer.exe .
GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o dist/OneClickMinecraftServer-arm64.exe .
cd dist && sha256sum OneClickMinecraftServer.exe OneClickMinecraftServer-arm64.exe | tee SHA256SUMS.txt
