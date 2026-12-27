#!/bin/bash
# The checks on a real Mac: mac.sh state | b2 | b4 | b3 | b5
cd "$(dirname "$0")/.." || exit 1
export RESULTS=$PWD/ket-qua.txt
. check/lib.sh
up || { echo "Hãy mở app m0 trước."; exit 1; }
note() { echo "$(date '+%H:%M') $(sw_vers -productVersion) $(uname -m)" >> "$RESULTS"; }
serve() { python3 -m http.server 8099 --bind 127.0.0.1 --directory update 2> /dev/null & server=$!; trap 'kill $server' EXIT; sleep 1; }
case ${1:-} in
state) curl -s $url/state | python3 -m json.tool ;;
b2)
	note
	result B2 INFO "atLogin=$(field atLogin) windowVisible=$(field windowVisible) autostart=$(field autostart) by $(field autostartStrategy) error='$(field autostartError)'" ;;
b3)
	note; echo "Đo trong 10 phút, hãy dùng máy như bình thường ..."
	bash check/stream.sh B3 600 ;;
b4)
	note; serve
	curl -s -o /dev/null -X POST --data-binary kept -H 'Content-Type: text/plain' "$url/do/keychain-set?name=b4"
	echo "Đang cập nhật ..."; post update
	check B4 "0.0.2 runs" "wait_for 90 is version 0.0.2"
	check B4 "the secret is still there" "[ \"$(curl -s -m 60 "$url/do/keychain-get?name=b4")\" = kept ]"
	post "keychain-delete?name=b4" ;;
b5)
	note; serve
	result B5 INFO "path=$(field path)"
	post autostart-on
	result B5 INFO "autostart=$(field autostart) by $(field autostartStrategy) error='$(field autostartError)'"
	post autostart-off
	post update; wait_for 40 eval '! is lastError "" || is version 0.0.2'
	result B5 INFO "update: version=$(field version) path=$(field path) error='$(field lastError)'" ;;
*) echo "Dùng: bash check/mac.sh state | b2 | b3 | b4 | b5"; exit 1 ;;
esac
