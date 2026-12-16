#!/usr/bin/env bash
# Gera o APK assinado e a pasta site/dist pronta para publicar.
#
#   ./scripts/release.sh <versao> <codigo> ["notas da versão"]
#   ex.: ./scripts/release.sh 1.0.1 2 "Correções de reconexão"
#
# A assinatura vem de ~/.secrets/muse-wpp/keystore.properties (ou $MUSEWPP_SIGNING).
set -euo pipefail
cd "$(dirname "$0")/.."
ROOT=$PWD
[ -f ~/.local/toolchains/env.sh ] && source ~/.local/toolchains/env.sh

VERSION="${1:?informe a versão, ex.: 1.0.0}"
CODE="${2:?informe o versionCode (número inteiro que sempre sobe)}"
NOTES="${3:-}"
SITE_BASE="${SITE_BASE:-https://lecodaro.com/muse-wpp/}"
SIGNING="${MUSEWPP_SIGNING:-$HOME/.secrets/muse-wpp/keystore.properties}"
[ -f "$SIGNING" ] || { echo "ERRO: falta $SIGNING (rode scripts/create-keystore.sh)"; exit 1; }

echo "==> testes Go"
go test -count=1 ./...

echo "==> biblioteca do núcleo (.aar)"
./scripts/build-aar.sh

echo "==> APK release $VERSION ($CODE)"
(cd app-android && ./gradlew --no-daemon --console=plain --warning-mode=none clean assembleRelease \
   -PversionName="$VERSION" -PversionCode="$CODE" 2>&1 | grep -vE '^(> Task|$)' ; exit "${PIPESTATUS[0]}")
APK_IN=app-android/app/build/outputs/apk/release/app-release.apk
[ -f "$APK_IN" ] || { echo "ERRO: APK não gerado (assinatura configurada?)"; ls -la app-android/app/build/outputs/apk/release/ || true; exit 1; }

BT="$ANDROID_HOME/build-tools/35.0.0"
[ -x "$BT/apksigner" ] || BT=$(ls -d "$ANDROID_HOME"/build-tools/* | sort -V | tail -1)
echo "==> assinatura"
"$BT/apksigner" verify --print-certs "$APK_IN" 2>&1 | grep -E "certificate (DN|SHA-256)" || { echo "ERRO: APK sem assinatura válida"; "$BT/apksigner" verify -v "$APK_IN"; exit 1; }

DIST=site/dist
rm -rf "$DIST" && mkdir -p "$DIST"
APK_NAME="muse-wpp-$VERSION.apk"
cp "$APK_IN" "$DIST/$APK_NAME"
SHA=$(sha256sum "$DIST/$APK_NAME" | cut -d' ' -f1)
BYTES=$(stat -c %s "$DIST/$APK_NAME")
SIZE=$(awk -v b="$BYTES" 'BEGIN{printf "%.1f MB", b/1048576}' | sed 's/\./,/')
DATE=$(date +%d/%m/%Y)
APK_URL="${SITE_BASE}${APK_NAME}"

python3 - "$DIST/version.json" <<EOF
import json, sys
json.dump({
  "versionName": "$VERSION", "versionCode": int("$CODE"),
  "apkUrl": "$APK_URL", "sha256": "$SHA", "size": $BYTES,
  "minSdk": 26, "notes": """$NOTES""", "date": "$(date -I)"
}, open(sys.argv[1], "w"), ensure_ascii=False, indent=1)
EOF

sed -e "s#{{VERSION}}#$VERSION#g" -e "s#{{SIZE}}#$SIZE#g" -e "s#{{SHA256}}#$SHA#g" \
    -e "s#{{DATE}}#$DATE#g" -e "s#{{APK_URL}}#$APK_NAME#g" site/index.template.html > "$DIST/index.html"
grep -q "{{" "$DIST/index.html" && { echo "ERRO: marcador não substituído"; exit 1; }

echo
echo "Pronto: $DIST"
ls -lh "$DIST"
echo "SHA-256: $SHA"
