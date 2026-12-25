#!/usr/bin/env bash
# Baut die Handy-App ohne Gradle, nur mit dem Android-SDK.
# Aufruf: bash handy/bauen.sh <GitHub-Konto> <Repository> <Ausgabe.apk> [test]
# „test“ baut für das simulierte Handy (x86_64) mit nachgestellten Diensten. Die Ausgabe ist unsigniert.
set -euo pipefail
cd "$(dirname "$0")/.."
KONTO=$1 REPO=$2 AUS=$(realpath -m "$3") TEST=${4:-}
V="$(tr -d '[:space:]' < handy/VERSION)"
IFS=. read -r A B C <<< "$V"
CODE=$((A * 10000 + B * 100 + C))
BT=$(ls -d "$ANDROID_HOME"/build-tools/3[4-6]* | sort -V | tail -1)
PLATTFORM=$(ls -d "$ANDROID_HOME"/platforms/android-3[5-6] | sort -V | head -1)/android.jar
T=$(mktemp -d)
LD="-s -w -X main.Version=$V -X main.RepoOwner=$KONTO -X main.RepoName=$REPO"
if [ -n "$TEST" ]; then
  NDK=${ANDROID_NDK_LATEST_HOME:-$ANDROID_NDK_HOME}
  mkdir -p "$T/lib/x86_64"
  CGO_ENABLED=1 CC="$NDK/toolchains/llvm/prebuilt/linux-x86_64/bin/x86_64-linux-android30-clang" GOOS=android GOARCH=amd64 \
    go build -tags dev -trimpath -ldflags "$LD" -o "$T/lib/x86_64/libhausblick.so" .
  EXTRA="--debug-mode"
else
  mkdir -p "$T/lib/arm64-v8a"
  CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -trimpath -ldflags "$LD" -o "$T/lib/arm64-v8a/libhausblick.so" .
  EXTRA=""
fi
"$BT/aapt2" compile --dir handy/res -o "$T/res.zip"
"$BT/aapt2" link $EXTRA -I "$PLATTFORM" --manifest handy/AndroidManifest.xml --min-sdk-version 30 --target-sdk-version 35 \
  --version-code "$CODE" --version-name "$V" --java "$T/gen" -o "$T/app.apk" "$T/res.zip"
mkdir -p "$T/klassen"
javac -Xlint:deprecation --release 11 -encoding UTF-8 -classpath "$PLATTFORM" -d "$T/klassen" $(find handy/java "$T/gen" -name '*.java')
"$BT/d8" --release --min-api 30 --lib "$PLATTFORM" --output "$T" $(find "$T/klassen" -name '*.class')
(cd "$T" && zip -q app.apk classes.dex && zip -q -r app.apk lib)
"$BT/zipalign" -f -P 16 4 "$T/app.apk" "$AUS"
rm -rf "$T"
echo "$AUS ($V, Code $CODE)"
