#!/usr/bin/env bash
# Cria a chave de assinatura do APK FORA do repositório.
# Guarde backup de ~/.secrets/muse-wpp/ (os dois arquivos): sem ela não dá para
# publicar atualizações que instalem por cima da versão anterior.
set -euo pipefail
[ -f ~/.local/toolchains/env.sh ] && source ~/.local/toolchains/env.sh
DIR="$HOME/.secrets/muse-wpp"
JKS="$DIR/muse-wpp-release.jks"
PROPS="$DIR/keystore.properties"
if [ -f "$JKS" ]; then echo "Já existe: $JKS (não sobrescrevo)"; exit 0; fi
mkdir -p "$DIR" && chmod 700 "$DIR"
PASS=$(head -c 32 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 32)
keytool -genkeypair -v -keystore "$JKS" -storetype PKCS12 -alias musewpp \
  -keyalg RSA -keysize 4096 -validity 10000 \
  -storepass "$PASS" -keypass "$PASS" \
  -dname "CN=Muse WPP, O=Lecodaro, C=BR" >/dev/null 2>&1
cat > "$PROPS" <<EOF
storeFile=$JKS
storePassword=$PASS
keyAlias=musewpp
keyPassword=$PASS
EOF
chmod 600 "$JKS" "$PROPS"
echo "Criada: $JKS"
keytool -list -v -keystore "$JKS" -storepass "$PASS" | grep -E "SHA256:|Valid"
