#!/usr/bin/env bash
set -euo pipefail

APP_NAME="lanstream"
OUT_DIR="${1:-dist}"
mkdir -p "$OUT_DIR"

echo "Building $APP_NAME for all platforms into $OUT_DIR/ ..."

targets=(
  "linux amd64 ${APP_NAME}-linux-amd64"
  "linux arm64 ${APP_NAME}-linux-arm64"
  "linux 386 ${APP_NAME}-ios-ish-linux-386"
  "darwin amd64 ${APP_NAME}-macos-intel"
  "darwin arm64 ${APP_NAME}-macos-apple-silicon"
  "windows amd64 ${APP_NAME}-windows-amd64.exe"
  "windows arm64 ${APP_NAME}-windows-arm64.exe"
  "android arm64 ${APP_NAME}-android-arm64"
)

for target in "${targets[@]}"; do
  read -r goos goarch outname <<< "$target"
  echo "  -> $goos/$goarch => $OUT_DIR/$outname"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build -trimpath -ldflags="-s -w" -o "$OUT_DIR/$outname" ./cmd/lanstream
done

echo "Done! Binaries:"
ls -lh "$OUT_DIR"
