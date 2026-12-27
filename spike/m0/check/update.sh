#!/bin/bash
# update.sh DIR: DIR is from release.sh. Uses /Applications/m0.app.
. "$(dirname "$0")/lib.sh"
dir=$1 app=/Applications/m0.app
install() { rm -rf $app; ditto "$dir/old.app" $app; start $app; }
noted() { ! is lastError ""; }

for bad in tampered unsigned otherkeyed; do
	case $bad in
	tampered) c=A10 why=digest ;;
	unsigned) c=A11 why=signature ;;
	*) c=A12 why=signature ;;
	esac
	serve_files "$dir/$bad"; install; pid=$(field pid)
	post update; wait_for 40 noted
	check $c "$bad is refused: $(field lastError)" "field lastError | grep -qi $why && ! field lastError | grep -q providers && is version 0.0.1 && is pid $pid"
	stop; stop_files
done

serve_files "$dir/good"; install; path=$(field path)
curl -s -o /dev/null -X POST --data-binary kept -H 'Content-Type: text/plain' "$url/do/keychain-set?name=update"
begin=$SECONDS; post update
check A8 "0.0.2 runs" "wait_for 60 is version 0.0.2"
echo "after $((SECONDS - begin)) s"
check A8 "same path $path" "is version 0.0.2 && is path '$path'"
check A8 "the signature is valid" "is version 0.0.2 && codesign --verify --deep --strict $app"
check A8 "the secret is still there" "is version 0.0.2 && [ \"$(curl -s -m 10 "$url/do/keychain-get?name=update")\" = kept ]"
post "keychain-delete?name=update"
stop; stop_files

serve_files "$dir/crash"; install; post update
wait_for 20 down; sleep 15
now=$(/usr/libexec/PlistBuddy -c 'Print CFBundleShortVersionString' $app/Contents/Info.plist)
if noted && up; then result A9 "NOT RUN" "$(field lastError)"
elif up; then result A9 INFO "a version that crashes: 0.0.1 is back and runs"
else result A9 INFO "a version that crashes: nothing runs, $now is installed, left in /Applications: $(ls -a /Applications | grep -i m0 | tr '\n' ' ')"; fi
cat "${TMPDIR:-/tmp}"/wails-update-*.log 2> /dev/null | tail -30
stop_files; rm -rf $app
finish
