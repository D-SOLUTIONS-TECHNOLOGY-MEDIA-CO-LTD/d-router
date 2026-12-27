#!/bin/bash
# package.sh VERSION: makes desktop/bin/D-Router.app and D-Router-VERSION.dmg for both Mac
# architectures. Needs macOS with the Xcode Command Line Tools, Go and Node. The app has
# only an ad-hoc signature, so macOS asks before it opens a downloaded copy.
set -euo pipefail
version=${1:?version, for example 0.1.0}
cd "$(dirname "$0")/.."
app=bin/D-Router.app dmg=bin/D-Router-$version.dmg
temp=$(mktemp -d)

(cd web && npm ci --no-audit --no-fund && npm run build)
export CGO_ENABLED=1 GOOS=darwin MACOSX_DEPLOYMENT_TARGET=13.0
export CGO_CFLAGS=-mmacosx-version-min=13.0 CGO_LDFLAGS=-mmacosx-version-min=13.0
for arch in arm64 amd64; do
	GOARCH=$arch go build -tags production -trimpath -ldflags "-s -w -X drouter/internal/version.Version=$version" -o "$temp/$arch" .
	# The tag "server" opens the interface to every program on the computer.
	info=$(go version -m "$temp/$arch")
	grep -q -- '-tags=production$' <<< "$info" || { echo "wrong build tags: $info" >&2; exit 1; }
done

rm -rf bin/D-Router.app
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources" "$temp/appicon.iconset" "$temp/dmg"
lipo -create -output "$app/Contents/MacOS/D-Router" "$temp/arm64" "$temp/amd64"
sed "s/VERSION/$version/" build/Info.plist > "$app/Contents/Info.plist"
plutil -lint "$app/Contents/Info.plist"
for size in 16 32 128 256 512; do
	sips -z $size $size build/appicon.png --out "$temp/appicon.iconset/icon_${size}x$size.png" > /dev/null
	sips -z $((size * 2)) $((size * 2)) build/appicon.png --out "$temp/appicon.iconset/icon_${size}x$size@2x.png" > /dev/null
done
iconutil -c icns -o "$app/Contents/Resources/appicon.icns" "$temp/appicon.iconset"
cp ../LICENSE "$app/Contents/Resources/"
xattr -cr "$app"
codesign --force --sign - "$app"
codesign --verify --deep --strict "$app"

ditto "$app" "$temp/dmg/D-Router.app"
ln -s /Applications "$temp/dmg/Applications"
hdiutil create -quiet -ov -volname D-Router -srcfolder "$temp/dmg" -fs HFS+ -format UDZO "$dmg"
hdiutil verify -quiet "$dmg"
ls -l "$dmg"
