#!/bin/bash
# The checks on a real Mac: mac.sh state | b2 | b4 | b3 | b5
cd "$(dirname "$0")/.." || exit 1
export RESULTS=$PWD/ket-qua.txt
. check/lib.sh
up || { echo "Hãy mở app m0 trước."; exit 1; }
note() { echo "== $cmd $(date '+%H:%M') macOS $(sw_vers -productVersion) $(uname -m), version=$(field version) path=$(field path)" | tee -a "$RESULTS"; }
# post_text NAME: the answer in words, also when it is an error.
post_text() { curl -s -m 30 -w ' (HTTP %{http_code})' -X POST "$url/do/$1" | tr '\n' ' '; }
finished() { is version 0.0.2 || { up && ! is lastError ""; }; }
cmd=${1:-}
serve() { serve_files update; trap stop_files EXIT; }
case $cmd in
state) curl -s $url/state | python3 -m json.tool ;;
b2)
	note
	result B2 INFO "atLogin=$(field atLogin) windowVisible=$(field windowVisible) autostart=$(field autostart) by $(field autostartStrategy) error='$(field autostartError)'" ;;
b3)
	note; echo "power before: $(pmset -g batt | head -1)" >> "$RESULTS"
	echo "Đo trong 10 phút, hãy dùng máy như bình thường ..."
	bash check/stream.sh B3 600
	echo "power after: $(pmset -g batt | head -1)" >> "$RESULTS" ;;
b4)
	note
	is version 0.0.1 || { echo "App không phải bản 0.0.1. Hãy chép lại m0 từ file .dmg vào Applications rồi chạy lại."; exit 1; }
	serve
	curl -s -o /dev/null -X POST --data-binary kept -H 'Content-Type: text/plain' "$url/do/keychain-set?name=b4"
	echo "Đang cập nhật ..."; post update
	check B4 "0.0.2 runs" "wait_for 90 is version 0.0.2"
	check B4 "the secret is still there" "is version 0.0.2 && [ \"$(curl -s -m 60 "$url/do/keychain-get?name=b4")\" = kept ]"
	post "keychain-delete?name=b4" ;;
b5)
	note; serve
	answer=$(post_text autostart-on)
	result B5 INFO "autostart-on answered: $answer"
	result B5 INFO "autostart=$(field autostart) by $(field autostartStrategy) error='$(field autostartError)'"
	post autostart-off
	post update; wait_for 40 finished
	result B5 INFO "update: version=$(field version) path=$(field path) error='$(field lastError)'" ;;
*) echo "Dùng: bash check/mac.sh state | b2 | b3 | b4 | b5"; exit 1 ;;
esac
