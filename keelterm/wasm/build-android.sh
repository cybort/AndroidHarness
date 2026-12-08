#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
: "${ANDROID_NDK_HOME:?Install NDK 27.2.12479018 and set ANDROID_NDK_HOME}"
case "$(uname -s)" in Linux) host=linux-x86_64;; Darwin) host=darwin-x86_64;; *) echo "Use a Linux/macOS NDK build host" >&2; exit 1;; esac
toolchain="$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/$host/bin"
output="$PWD/../../app/build/generated/keelWazero/jniLibs"
for spec in arm64:aarch64-linux-android:arm64-v8a amd64:x86_64-linux-android:x86_64; do
 IFS=: read -r arch triple abi <<< "$spec"
 out="$output/$abi"; mkdir -p "$out"
 cc="$toolchain/${triple}26-clang"
 CGO_ENABLED=1 GOOS=android GOARCH="$arch" CC="$cc" go build -mod=mod -trimpath -buildmode=c-shared -ldflags='-s -w -extldflags=-Wl,-z,max-page-size=16384' -o "$out/libkeel_wazero.so" ./cmd/android
 "$cc" -fPIC -shared -I"$out" android/jni.c -L"$out" -lkeel_wazero -Wl,-soname,libkeel_wazero_jni.so -Wl,-z,max-page-size=16384 -o "$out/libkeel_wazero_jni.so"
 rm "$out/libkeel_wazero.h"
done
