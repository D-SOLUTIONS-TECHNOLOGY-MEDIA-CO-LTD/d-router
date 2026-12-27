#!/bin/bash
# release.sh DIR: makes DIR/old.app (0.0.1) and what an update server has in DIR/good
# and the bad variants. Needs wails3 in PATH.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$1"; dir=$(cd "$1" && pwd); app=$here/../bin/m0.app
cd "$dir"
wails3 updater genkey -out key > /dev/null
wails3 updater genkey -out otherkey > /dev/null
pub=$(grep -v -- ----- key.pub | tr -d '\n')
zip=m0-0.0.2-darwin-universal.zip
publish() { # publish NAME [KEY]
	(cd "$1" && wails3 updater manifest -version 0.0.2 ${2:+-key "$2"} $zip > /dev/null)
}
"$here/build.sh" 0.0.1 "$pub"; mv "$app" old.app
"$here/build.sh" 0.0.2 "$pub"
mkdir good crash tampered unsigned otherkeyed
ditto -c -k --keepParent "$app" good/$zip
M0_BROKEN=1 "$here/build.sh" 0.0.2 "$pub"
ditto -c -k --keepParent "$app" crash/$zip
for d in tampered unsigned otherkeyed; do cp good/$zip $d/; done
publish good "$dir/key"; publish crash "$dir/key"; publish tampered "$dir/key"
publish unsigned; publish otherkeyed "$dir/otherkey"
python3 - tampered/$zip <<'PY'
import sys
with open(sys.argv[1], "r+b") as f:
    f.seek(5000); b = f.read(1); f.seek(5000); f.write(bytes([b[0] ^ 1]))
PY
rm key otherkey # private keys
