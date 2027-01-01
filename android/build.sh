#!/bin/sh
# Builds the Android app. Needs the Android SDK and NDK, Rust, Go, Node and Java 17 or 21.
# Usage: ./build.sh [debug|release] [aarch64|armv7|x86_64 ...]   Default: release, all phones.
# APP_VERSION=1.1.0 sets the version of the app.
set -eu
cd "$(dirname "$0")"
: "${ANDROID_HOME:=$HOME/Android/Sdk}"
: "${NDK_HOME:=$(ls -d "$ANDROID_HOME"/ndk/* | sort -V | tail -1)}"
export ANDROID_HOME NDK_HOME
mode=release
case "${1:-}" in debug|release) mode=$1; shift ;; esac
[ $# -gt 0 ] || set -- aarch64 armv7 x86_64

(cd ../ui && [ -d node_modules ] || npm ci; cd ../ui && npm run build)
[ -d node_modules ] || npm ci

clang=$(echo "$NDK_HOME"/toolchains/llvm/prebuilt/*/bin)
libs=src-tauri/gen/android/app/src/main/jniLibs
pids=
for target in "$@"; do
	case $target in
		aarch64) abi=arm64-v8a arch=arm64 cc=aarch64-linux-android26-clang ;;
		armv7) abi=armeabi-v7a arch=arm cc=armv7a-linux-androideabi26-clang ;;
		x86_64) abi=x86_64 arch=amd64 cc=x86_64-linux-android26-clang ;;
		*) echo "Unknown target $target" >&2; exit 2 ;;
	esac
	mkdir -p "$libs/$abi"
	(cd .. && CGO_ENABLED=1 GOOS=android GOARCH=$arch GOARM=7 CC=$clang/$cc go build -buildvcs=false -trimpath \
		-buildmode=c-shared -ldflags='-s -w -extldflags=-Wl,-soname,libintercom.so' -o "android/$libs/$abi/libintercom.so" .) &
	pids="$pids $!"
done
for pid in $pids; do wait "$pid"; done

flags=
[ $mode = release ] || flags=--debug
[ -z "${APP_VERSION:-}" ] || flags="$flags --config {\"version\":\"$APP_VERSION\"}"
npx tauri android build --apk --ci $flags --target "$@"
