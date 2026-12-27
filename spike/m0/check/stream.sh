#!/bin/bash
# stream.sh CODE [SECONDS]: the app must run. Measures a stream with the window hidden.
. "$(dirname "$0")/lib.sh"
code=$1 seconds=${2:-600}
post hide
out=$(curl -sN -m "$seconds" $url/sse | python3 -c '
import sys, time
n, last, worst = 0, None, 0.0
for line in iter(sys.stdin.readline, ""):
    if not line.startswith("data:"): continue
    now = time.monotonic()
    if last is not None: worst = max(worst, now - last)
    n, last = n + 1, now
print(n, round(worst, 2))')
set -- $out
check "$code" "$1 events in $seconds s, longest gap $2 s" "[ $1 -ge $((seconds - 5)) ] && python3 -c 'import sys; sys.exit($2 > 2)'"
finish
