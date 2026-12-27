#!/bin/bash
# smoke.sh DMG: installs the app on a test computer, uses it and quits it. It changes the
# default keychain and the settings of Claude Code, so it runs on CI only. The pictures
# and the output of the app are in bin/smoke.
set -uo pipefail
[ -n "${CI:-}" ] || { echo "CI only" >&2; exit 2; }
dmg=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
cd "$(dirname "$0")/.."
out=$PWD/bin/smoke temp=$(mktemp -d) mnt=$(mktemp -d); mkdir -p "$out"
url=http://127.0.0.1:20777 app=/Applications/D-Router.app settings=$HOME/.claude/settings.json failed=0

check() { if eval "$2"; then echo "PASS $1"; else echo "FAIL $1"; failed=1; fi; }
wait_for() { local end=$((SECONDS + $1)); shift; until "$@"; do [ $SECONDS -lt $end ] || return 1; sleep 0.3; done; }
status() { curl -s -m 5 -o "$temp/answer" -w '%{http_code}' "$@"; }
refuses() { [ "$(status $url/v1/models)" = 401 ]; }
processes() { pgrep -f "^$app/Contents/MacOS/D-Router$" | wc -l | tr -d ' '; }
stopped() { [ "$(processes)" = 0 ]; }
# The menu bar icon has a layer of its own, windows and dialogs have not.
windows() { "$temp/windows" | awk '$1 < 20 && $2 > 200' | wc -l | tr -d ' '; }
shown() { [ "$(windows)" -ge "$1" ]; }
# A picture goes into the log as well, for those who cannot download the artifact.
picture() {
	screencapture -x "$out/$1.png"
	sips -Z 1400 -s format jpeg -s formatOptions 50 "$out/$1.png" --out "$temp/$1.jpg" > /dev/null
	echo "PICTURE $1 $(base64 < "$temp/$1.jpg" | tr -d '\n')"
}
launch() { open --stdout "$out/app.log" --stderr "$out/app.log" "$app"; }
quit() { osascript -e 'with timeout of 5 seconds' -e 'tell application "D-Router" to quit' -e 'end timeout' 2>&1; }

swiftc -o "$temp/windows" build/windows.swift & (cd .. && go build -o "$temp/drouter" ./cmd/drouter); wait
k=$temp/smoke.keychain-db
security create-keychain -p x "$k"; security list-keychains -d user -s "$k"
security default-keychain -d user -s "$k"; security unlock-keychain -p x "$k"
security set-keychain-settings "$k" # do not lock it again
python3 build/fake_provider.py 8099 & provider=$!
wait_for 20 curl -s -o /dev/null http://127.0.0.1:8099/models
printf fake-key | "$temp/drouter" provider add test --base-url http://127.0.0.1:8099 || failed=1
"$temp/drouter" route set main test/big || failed=1
"$temp/drouter" tool connect claude-code || failed=1
key=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["env"]["ANTHROPIC_AUTH_TOKEN"])' "$settings")
"$temp/drouter" tool disconnect claude-code || failed=1

hdiutil attach -quiet -nobrowse -readonly -mountpoint "$mnt" "$dmg"
check "the disk image has a link to Applications" "[ -L '$mnt/Applications' ]"
ditto "$mnt/D-Router.app" "$app"
hdiutil detach -quiet "$mnt"
check "two architectures" "lipo '$app/Contents/MacOS/D-Router' -verify_arch arm64 x86_64"

begin=$(python3 -c 'import time; print(time.time())')
launch
check "the server refuses a request without the key" "wait_for 30 refuses"
python3 -c "import time; print('INFO seconds until the server answers: %.1f' % (time.time() - $begin))"
check "the window is shown" "wait_for 10 shown 1"
sleep 2; picture window
kind=$(lsappinfo info -only ApplicationType "D-Router") front=$(lsappinfo info -only name "$(lsappinfo front)")
check "it has a Dock icon ($kind) and is in front ($front)" "[[ '$kind' == *Foreground* && '$front' == *D-Router* ]]"
body='{"model":"main","max_tokens":9,"messages":[{"role":"user","content":"hi"}]}'
answer=$(status -H "Authorization: Bearer $key" -H 'Content-Type: application/json' -d "$body" $url/v1/messages)
check "a request of a tool is answered: $answer" "[ $answer = 200 ] && grep -q 'hello from the provider' '$temp/answer'"
open -n "$app"; sleep 3
check "a second start does not make a second process" "[ $(processes) = 1 ]"
quit
check "quitting without connected tools" "wait_for 15 stopped"

"$temp/drouter" tool connect claude-code || failed=1
launch
check "opened again" "wait_for 30 refuses && wait_for 10 shown 1"
quit
check "with a connected tool there is a question" "wait_for 10 shown 2"
sleep 1; picture question
check "the app still runs and serves" "! stopped && refuses"
# The dialog is still open. A signal ends the app without an answer.
pkill -TERM -f "^$app/Contents/MacOS/D-Router$"
check "a signal ends the app" "wait_for 10 stopped"
kill $provider

echo "--- output of the app"; cat "$out/app.log"
echo "--- log"; cat "$HOME/Library/Application Support/D-Router/drouter.log" 2> /dev/null
check "no key in the logs" "! grep -r -e fake-key -e '$key' '$out/app.log' '$HOME/Library/Application Support/D-Router'"
exit $failed
