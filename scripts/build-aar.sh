#!/usr/bin/env bash
# Gera app-android/app/libs/musewpp.aar a partir do núcleo em Go.
set -euo pipefail
cd "$(dirname "$0")/.."
[ -f ~/.local/toolchains/env.sh ] && source ~/.local/toolchains/env.sh
export ANDROID_NDK_HOME="${ANDROID_NDK_HOME:-$(ls -d "$ANDROID_HOME"/ndk/* | sort -V | tail -1)}"
mkdir -p app-android/app/libs
gomobile bind -target=android/arm64,android/arm,android/amd64 -androidapi 26 -javapkg=com.lecodaro.musewpp.core \
  -ldflags="-s -w" -trimpath -o app-android/app/libs/musewpp.aar ./server/mobile
ls -lh app-android/app/libs/musewpp.aar
