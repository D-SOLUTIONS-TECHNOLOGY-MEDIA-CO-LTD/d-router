#!/bin/bash
# build.sh VERSION PUBLIC_KEY: makes bin/m0.app for both Mac architectures.
# M0_BROKEN=1 makes an app that exits at once.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$1 key=${2:-} app=bin/m0.app
export CGO_ENABLED=1 GOOS=darwin MACOSX_DEPLOYMENT_TARGET=13.0
export CGO_CFLAGS=-mmacosx-version-min=13.0 CGO_LDFLAGS=-mmacosx-version-min=13.0
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
for arch in arm64 amd64; do
	GOARCH=$arch go build -tags production -trimpath \
		-ldflags "-s -w -X main.version=$version -X main.publicKey=$key -X main.broken=${M0_BROKEN:-}" -o "bin/m0-$arch" .
done
lipo -create -output "$app/Contents/MacOS/m0" bin/m0-arm64 bin/m0-amd64
rm bin/m0-arm64 bin/m0-amd64
sed "s/VERSION/$version/" build/Info.plist > "$app/Contents/Info.plist"
cp build/icons.icns build/Assets.car "$app/Contents/Resources/"
xattr -cr "$app"
codesign --force --deep --sign - "$app"
codesign --verify --deep --strict "$app"
