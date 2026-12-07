#!/usr/bin/env bash
# NDK r27+; this bridge build intentionally uses JSON fallback until an Android SQLite driver is integrated.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${ANDROID_NDK_HOME:?Set ANDROID_NDK_HOME to an installed NDK}"
case "$(uname -s)" in Linux) default_host=linux-x86_64;; Darwin) default_host=darwin-x86_64;; *) echo 'Use Linux or macOS NDK host' >&2; exit 1;; esac
HOST_TAG=${NDK_HOST_TAG:-$default_host}
TOOLCHAIN="$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/$HOST_TAG/bin"
OUTPUT=${KEEL_ANDROID_OUT:-$PWD/android-bridge/jniLibs}
args=(-modfile=wazero.mod -tags=androidbridge,wazero)
if [[ -f vendor/modules.txt ]]; then args+=(-mod=vendor); else args+=(-mod=readonly); fi
if [[ ${KEEL_WAZERO:-1} == 0 ]]; then args=(-mod=mod -tags=androidbridge); fi
for spec in arm64:aarch64-linux-android:arm64-v8a amd64:x86_64-linux-android:x86_64; do
  IFS=: read -r arch triple abi <<< "$spec"
  out="$OUTPUT/$abi"; mkdir -p "$out"
  export CC="$TOOLCHAIN/${triple}26-clang" CGO_ENABLED=1 GOOS=android GOARCH="$arch"
  go build "${args[@]}" -buildmode=c-shared -trimpath -ldflags='-s -w -extldflags=-Wl,-z,max-page-size=16384' -o "$out/libkeelterm.so" .
  "$CC" -fPIC -shared -I"$out" android-bridge/keel_jni.c -L"$out" -lkeelterm -Wl,-soname,libkeel_jni.so -Wl,-z,max-page-size=16384 -o "$out/libkeel_jni.so"
  rm "$out/libkeelterm.h"
done
