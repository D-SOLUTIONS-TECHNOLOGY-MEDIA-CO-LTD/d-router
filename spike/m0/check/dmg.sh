#!/bin/bash
# dmg.sh APP OUT_DIR: needs wails3 in PATH.
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
set -e
mkdir -p "$2"; out=$(cd "$2" && pwd)
rm -rf "$out/m0.app"; ditto "$1" "$out/m0.app"
wails3 tool package --format dmg --name m0 --out "$out" --background "$here/../build/dmg-background.png" \
	--volume-icon "$here/../build/icons.icns" --file-icon "$here/../build/dmg-file-icon.icns" --window-width 540 --window-height 380
set +e
bin=$out/m0.app/Contents/MacOS/m0
archs=$(lipo -archs "$bin")
check A13 "architectures: $archs" "[[ '$archs' == *x86_64* && '$archs' == *arm64* ]]"
mins=$(vtool -show-build "$bin" | awk '/minos/ {print $2}' | sort -u | tr '\n' ' ')
check A13 "lowest macOS: $mins" "[ '$mins' = '13.0 ' ]"
dmg=$(ls "$out"/*.dmg)
check A13 "$(basename "$dmg"): $(du -k "$dmg" | cut -f1) KB" "hdiutil verify -quiet '$dmg'"
rm -rf "$out/m0.app"
finish
