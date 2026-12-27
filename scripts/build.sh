#!/usr/bin/env bash
# Builds the programs and their checksums into dist/.
# VERSION=1.2.3 sets the version; without it, main.go decides.
set -euo pipefail
cd "$(dirname "$0")/.."
export CGO_ENABLED=0
rm -rf dist
mkdir dist
FLAGS="-s -w${VERSION:+ -X main.version=$VERSION}"
build() { GOOS=$1 GOARCH=$2 go build -trimpath -ldflags "$FLAGS" -o "dist/$3" .; }
build windows amd64 OneClickMinecraftServer.exe
build windows arm64 OneClickMinecraftServer-arm64.exe
build linux amd64 OneClickMinecraftServer-linux-x64
build linux arm64 OneClickMinecraftServer-linux-arm64
build darwin arm64 OneClickMinecraftServer-macos-arm64
build darwin amd64 OneClickMinecraftServer-macos-x64
cd dist && sha256sum OneClick* | tee SHA256SUMS.txt
