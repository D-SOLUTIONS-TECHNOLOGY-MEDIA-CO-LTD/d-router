# Shared by the checks. Source it.
# Works with bash 3.2 and the python3 of the Xcode Command Line Tools.
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
url=http://127.0.0.1:20778
failed=0

# result CODE PASS|FAIL|INFO|"NOT RUN" TEXT
result() {
	echo "RESULT $*"
	echo "RESULT $*" >> "${RESULTS:-results.txt}"
	[ "$2" != FAIL ] || failed=1
}
# check CODE TEXT CONDITION: CONDITION is what the shell should run.
check() {
	if eval "$3"; then result "$1" PASS "$2"; else result "$1" FAIL "$2; state: $(curl -s -m 5 $url/state)"; fi
}
field() { curl -s -m 5 $url/state | python3 -c 'import json,sys
try: v = json.load(sys.stdin)[sys.argv[1]]
except ValueError: v = "?"
print(json.dumps(v) if not isinstance(v, str) else v)' "$1"; }
is() { [ "$(field "$1")" = "$2" ]; }
post() { curl -s -m 30 -o /dev/null -X POST "$url/do/$1"; }
# wait_for SECONDS COMMAND...
wait_for() {
	local end=$((SECONDS + $1)); shift
	until "$@"; do [ $SECONDS -lt $end ] || return 1; sleep 0.5; done
}
up() { curl -s -m 2 -o /dev/null $url/state; }
down() { ! up; }
start() { open --stdout "$PWD/app.log" --stderr "$PWD/app.log" "$1"; wait_for 30 up; }
stop() { post quit; wait_for 15 down; }
# serve_files DIR: the update server. Sets $server.
serve_files() {
	python3 "$here/files.py" "$1" 2>> files.log & server=$!
	wait_for 30 curl -sf -m 2 -o /dev/null http://127.0.0.1:8099/manifest.json || result SERVER FAIL "no manifest from $1"
}
stop_files() { kill $server; wait $server 2> /dev/null; }
# picture FILE: a screenshot. On CI it also goes into the log, as base64.
picture() {
	screencapture -x "$1" || { echo "no screenshot"; return; }
	[ -n "${CI:-}" ] || return 0
	sips -Z 900 -s format jpeg -s formatOptions 45 "$1" --out "$1.jpg" > /dev/null
	echo "PICTURE $1 $(base64 < "$1.jpg" | tr -d '\n')"
}
finish() { exit $failed; }
