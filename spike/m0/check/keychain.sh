#!/bin/bash
# keychain.sh APP. With M0_TEMP_KEYCHAIN=1 it uses a keychain of its own, and also
# checks a locked one. Without it, the login keychain is used.
. "$(dirname "$0")/lib.sh"
app=$1
if [ -n "${M0_TEMP_KEYCHAIN:-}" ]; then
	k=$PWD/m0-check.keychain-db
	security create-keychain -p m0 "$k"
	security list-keychains -d user -s "$k"
	security default-keychain -d user -s "$k"
	security unlock-keychain -p m0 "$k"
fi
set_() { curl -s -m 10 -o set.out -w '%{http_code}' --data-binary "@$2" -H 'Content-Type: text/plain' "$url/do/keychain-set?name=$1"; }
get_() { curl -s -m 10 -o "$2" -w '%{http_code}' "$url/do/keychain-get?name=$1"; }

printf x > one.in
python3 -c 'print("k"*2900, end="")' > long.in
: > empty.in
printf 'khóa: "một \\ hai"\n  $HOME `x`\n' > text.in
python3 -c 'print("k"*4096, end="")' > big.in

start "$app"
for n in one long empty text; do
	code=$(set_ $n $n.in); [ "$code" = 204 ] || result A4 FAIL "write $n: $code $(cat set.out)"
done
stop; start "$app"
for n in one long empty text; do
	rm -f $n.out; code=$(get_ $n $n.out); touch $n.out
	check A4 "$n is the same after a restart ($code)" "cmp -s $n.in $n.out && [ $code != 404 ]"
	post "keychain-delete?name=$n"
	code=$(get_ $n gone.out)
	check A4 "$n is gone after delete ($code)" "[ $code = 404 ]"
done
code=$(set_ big big.in)
check A5 "4096 bytes are refused ($code $(cat set.out))" "[ $code = 500 ]"
code=$(get_ big gone.out)
check A5 "nothing was stored ($code)" "[ $code = 404 ]"

printf secret > one.in
set_ test one.in > /dev/null
( security find-generic-password -s "D-Router M0" -a test -w > other.out 2>&1 ) & pid=$!
( sleep 10; kill $pid 2> /dev/null ) &
wait $pid
# go-keyring stores base64.
if grep -q "$(printf secret | base64)" other.out; then
	result A6 INFO "another program READS the secret without a question"
else
	result A6 INFO "another program does not read the secret: $(cat other.out)"
fi
if [ -n "${M0_TEMP_KEYCHAIN:-}" ]; then
	security lock-keychain "$k"
	begin=$SECONDS
	( sleep 6; picture locked.png; ps -axo comm= | grep -i securityagent ) & watcher=$!
	code=$(get_ test locked.out)
	wait $watcher
	result A5 INFO "locked: answer '$code' after $((SECONDS - begin)) s"
	check A5 "locked: an error in 10 s, and not 404 ($code $(cat locked.out))" "[ $code = 500 ]"
	security unlock-keychain -p m0 "$k"
fi
post "keychain-delete?name=test"
stop
finish
