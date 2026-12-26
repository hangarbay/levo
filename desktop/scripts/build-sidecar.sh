#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
goos="$(go env GOOS)"
goarch="$(go env GOARCH)"
case "${goos}-${goarch}" in
  darwin-arm64) triple="aarch64-apple-darwin" ;;
  darwin-amd64) triple="x86_64-apple-darwin" ;;
  linux-amd64) triple="x86_64-unknown-linux-gnu" ;;
  linux-arm64) triple="aarch64-unknown-linux-gnu" ;;
  windows-amd64) triple="x86_64-pc-windows-msvc" ;;
  *) echo "unsupported platform ${goos}-${goarch}" >&2; exit 1 ;;
esac
ext=""
if [ "$goos" = "windows" ]; then ext=".exe"; fi
mkdir -p desktop/src-tauri/binaries
GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0 go build -o "desktop/src-tauri/binaries/levo-${triple}${ext}" ./cmd/levo
echo "built desktop/src-tauri/binaries/levo-${triple}${ext}"
