#!/bin/sh
# Build the app: resources.rcc with Qt's rcc, backend/entry with Go.
#   ./build.sh          -> PC build (amd64) for appload-run: dist-pc/irilon
#   ./build.sh arm64    -> tablet build (aarch64):           dist-arm64/irilon
#   ./build.sh armv7    -> tablet build (armv7, rM1/rM2):    dist-armv7/irilon
set -e
cd "$(dirname "$0")"
export PATH="$HOME/go-toolchain/bin:$PATH"
GOARCH_TARGET=${1:-amd64}
GOARM=""
case "$GOARCH_TARGET" in
amd64) OUT=dist-pc/irilon ;;
arm64) OUT=dist-arm64/irilon ;;
armv7|arm) OUT=dist-armv7/irilon; GOARCH_TARGET=arm; GOARM=7 ;;
*) echo "usage: $0 [amd64|arm64|armv7]" >&2; exit 1 ;;
esac
RCC=${RCC_EXECUTABLE:-$HOME/qt6root/usr/lib/qt6/libexec/rcc}
# rcc needs Qt's own libraries on the PC (not on a machine where Qt is installed system-wide)
export LD_LIBRARY_PATH="$HOME/qt6root/usr/lib/x86_64-linux-gnu${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"

rm -rf "$OUT"
mkdir -p "$OUT/backend"
cp manifest.json icon.png "$OUT/"
"$RCC" --binary -o "$OUT/resources.rcc" application.qrc
(
    cd backend
    CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH_TARGET" GOARM="$GOARM" go build -trimpath -ldflags='-s -w' -o "../$OUT/backend/entry" .
)
echo "built $OUT"
