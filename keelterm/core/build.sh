#!/usr/bin/env bash
# Portable GUI/ACP/MCP builds, full WASI by default. GO 1.25+ required.
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p bin
args=(-modfile=wazero.mod -tags=wazero)
if [[ -f vendor/modules.txt ]]; then args+=(-mod=vendor); else args+=(-mod=readonly); fi
if [[ ${KEEL_WAZERO:-1} == 0 ]]; then args=(-mod=mod); fi
for target in linux/amd64 linux/arm64 windows/amd64 windows/arm64 darwin/amd64 darwin/arm64 android/arm64; do
  os=${target%/*}; arch=${target#*/}; ext=''; [[ $os == windows ]] && ext=.exe
  echo "Building $target"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build "${args[@]}" -trimpath -ldflags='-s -w' -o "bin/keelterm-$os-$arch$ext" .
done
