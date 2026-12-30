#!/bin/bash
# Builds DriveBridge.apk with the Android command line tools.
# Needs: ANDROID_NDK=path to the NDK, go, javac, aapt2, dx (dalvik-exchange), zipalign, apksigner, and ANDROID_JAR=path to android.jar (API 34).
set -euo pipefail
cd "$(dirname "$0")"
: "${KEYSTORE_PASS:?set KEYSTORE_PASS to the password of signing.jks}"
export KEYSTORE_PASS
: "${ANDROID_NDK:?set ANDROID_NDK to the NDK folder}"
: "${ANDROID_JAR:?set ANDROID_JAR to an API 34 android.jar}"
B=$(mktemp -d); trap 'rm -rf "$B"' EXIT
mkdir -p "$B/lib" "$B/classes" "$B/gen"
CC_DIR="$ANDROID_NDK/toolchains/llvm/prebuilt/linux-x86_64/bin"
core() { # Android ABI, Go architecture, compiler
  mkdir -p "$B/lib/$1"
  (cd ../core && GOOS=android GOARCH=$2 GOARM=7 CGO_ENABLED=1 CC="$CC_DIR/$3" \
    go build -trimpath -ldflags "-s -w -extldflags=-Wl,-z,max-page-size=16384" -o "$B/lib/$1/libcore.so" .)
}
core arm64-v8a arm64 aarch64-linux-android26-clang
core armeabi-v7a arm armv7a-linux-androideabi26-clang
core x86_64 amd64 x86_64-linux-android26-clang
aapt2 compile --dir res -o "$B/res.zip"
aapt2 link -o "$B/a.apk" -I "$ANDROID_JAR" --manifest AndroidManifest.xml --java "$B/gen" \
  --min-sdk-version 26 --target-sdk-version 34 --version-code 6 --version-name 1.5.0-beta "$B/res.zip"
javac -Xlint:-options --release 8 -cp "$ANDROID_JAR" -d "$B/classes" $(find src "$B/gen" -name '*.java')
dalvik-exchange --dex --min-sdk-version=26 --output="$B/classes.dex" "$B/classes"
(cd "$B" && zip -q -9 -r a.apk classes.dex lib)
zipalign -f -p 4 "$B/a.apk" "$B/b.apk"
[ -f signing.jks ] || keytool -genkeypair -keystore signing.jks -storepass:env KEYSTORE_PASS -alias app -keyalg RSA -keysize 3072 -validity 20000 -dname CN=DriveBridge
apksigner sign --ks signing.jks --ks-pass env:KEYSTORE_PASS --v4-signing-enabled false --min-sdk-version 26 --out ../DriveBridge.apk "$B/b.apk"
apksigner verify --verbose --min-sdk-version 26 ../DriveBridge.apk | grep -E 'Verifies|v[23] scheme'
