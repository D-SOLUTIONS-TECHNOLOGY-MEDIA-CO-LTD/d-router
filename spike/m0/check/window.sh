#!/bin/bash
# window.sh APP
. "$(dirname "$0")/lib.sh"
app=$1
start "$app"; check A0 "the app answers" up
post show; sleep 2
check A0 "the window is shown" "is windowVisible true"
screencapture -x window.png || echo "no screenshot"
pid=$(field pid)
check A1 "Dock icon with the window" "is dockVisible true"
post close; sleep 1
check A1 "closing hides the window and the Dock icon" "is windowVisible false && is dockVisible false"
post show; sleep 1
check A1 "shown again" "is windowVisible true && is dockVisible true"
post hide; sleep 1
check A1 "hidden, same process" "is windowVisible false && is pid $pid"
open -n "$app"
check A2 "a second launch shows the window" "wait_for 10 is windowVisible true && is launches 1 && is pid $pid"
check A2 "one process" "[ $(pgrep -f 'MacOS/m0$' | wc -l) -eq 1 ]"
post hide
result A14 INFO "launched by open: atLogin=$(field atLogin)"
post autostart-on
result A14 INFO "autostart on: $(field autostart) by $(field autostartStrategy) $(field autostartError)"
post autostart-off
check A14 "autostart off" "is autostart false"
sleep 60
result A3 INFO "MB in memory, window hidden: app $(ps -o rss= -p "$pid" | awk '{print int($1/1024)}'), WebKit processes $(ps -axo rss=,comm= | awk '/com.apple.WebKit/ {s+=$1} END {print int(s/1024)}')"
stop
finish
