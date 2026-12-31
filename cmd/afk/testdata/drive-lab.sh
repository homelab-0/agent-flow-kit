#!/usr/bin/env bash
# afk pilot drive in a private headless Sway, cut off from this machine's
# desktop, network and home. On the desktop are a database prompt in a terminal,
# an order form, and Pilot's own terminal. In one run Pilot's terminal is all
# there is, and a key opens a launcher. In another, a list grows while the
# person decides. In others the person types or turns to Pilot while the model
# thinks, types after a correction or a yes, or says yes from another window or
# workspace. In the Full runs the program fills the screen.
# In the Rows and Keys runs a list moves at different moments while a click or a
# key on it needs a yes. In the Terminal runs nothing moves and every yes has to count.
# In Cards and Far the name is far from the button. In Quiet clocks and carets go on
# elsewhere, in Bar all in a bar along an edge, in Timer a clock near the target.
# In Vague a dialog deletes with a button called OK, in Tab a typed tab and space
# press such a button. In Warm the scripted CLI is slow to start. The Sound runs
# are about voice, see sound-lab.sh. In the Voice runs somebody talks with Pilot in
# its terminal. Voice-real needs the real speech programs. In Hotkey the person
# presses their Stop key in another window. In Monitor there are two, and AFK asks which.
# AFK_LAB_ROOT is a folder holding usr and etc with sway, swaymsg, foot, grim,
# qml6, quickshell, sqlite3 and script. LAB_BIN may name an already built test
# program, LAB_RUNS the runs. Pictures go to a new folder, or to AFK_LAB_OUT.
#
#   drive-lab.sh               all runs, LAB_JOBS (4) at a time, with a scripted model
#   drive-lab.sh real [GOAL]   one run with a real model that AFK picks
#
# "real" is never the default. AFK then runs outside the sandbox, in the
# terminal you start this from, with your own setup: it SENDS PICTURES of the
# private desktop to the model it names, and that uses your plan. It is given
# that desktop's socket and no other, so it can't see or touch your real one.
# It always gets --no-voice, or it would use this computer's own microphone.
# LAB_APP=dialog shows it the dialog of Vague instead of the form.
# The window with Pilot's terminal there shows what you see here. Answer here.
# AFK_BIN may name an already built afk. AFK's state goes to a folder of the
# lab's own unless AFK_STATE_DIR is set, so yours is not touched.
set -euo pipefail
root=$(realpath -e -- "${AFK_LAB_ROOT:?set it to a folder with usr and etc}")
here=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
mode=${1:-fake}
[[ $mode == fake || $mode == real ]] || { sed -n '2,33s/^# \{0,1\}//p' "${BASH_SOURCE[0]}"; exit 2; }
work=$(mktemp -d /tmp/afk-lab.XXXXXX) alsa=$root/usr/share/alsa/alsa.conf.d
trap 'rm -rf -- "$work"' EXIT
out=${AFK_LAB_OUT:-$(mktemp -d /tmp/afk-drive-lab.XXXXXX)}
mkdir -p -- "$out"

cat >"$work/sway" <<'CONF'
xwayland disable
# A border that shows which window has the focus, as people have.
default_border pixel 2
focus_follows_mouse no
output HEADLESS-1 resolution 1280x800 position 0 0
output HEADLESS-1 background #335577 solid_color
for_window [title="^Order form$"] floating enable, resize set 620 380, move position 0 0
for_window [title="^Photos$"] floating enable, resize set 620 380, move position 0 0
for_window [title="^Confirm$"] floating enable, resize set 340 180, move position 100 450
for_window [title="^Inbox$"] floating enable, resize set 620 790, move position 0 0
for_window [app_id="^db$"] floating enable, resize set 620 390, move position 0 400
for_window [app_id="^pilot$"] floating enable, resize set 640 790, move position 635 0
bindsym Mod4+1 workspace number 1
bindsym Mod4+2 workspace number 2
bindsym Mod4+d exec QT_QPA_PLATFORM=wayland quickshell -p /lab/launcher.qml
exec /usr/bin/bash /lab/run
CONF
# A page of rows that the test changes with files. It fills the screen, so
# Pilot's window lies over the coloured part.
cat >"$work/rows.qml" <<'QML'
import QtQuick
Window {
    id: page; visible: true; title: "Rows"; width: 1280; height: 800; color: "white"
    property var now: ({ id: 0, names: [], rows: 0 })
    property int moved: 0
    readonly property int away: now.away || 0
    readonly property int tall: away ? away + 70 : 50
    function read(file) { const r = new XMLHttpRequest(); r.open("GET", "file:///tmp/" + file, false); r.send(); return JSON.parse(r.responseText || "null") }
    ListModel { id: rows }
    ListView { id: view; y: page.now.top || 0; focus: true; width: 620; height: page.now.rows * page.tall; clip: true; model: rows; interactive: false
        Keys.onDeletePressed: console.log("deleted " + page.now.id + " " + rows.get(page.now.at).name.replace("\n", " / "))
        delegate: Rectangle { width: 620; height: page.tall; border.color: "#dddddd"; color: index === page.now.at ? "#cfe3ff" : "white"
            Text { x: 20; y: (page.away ? 35 + (page.now.above ? page.away : 0) : 25) - height / 2; text: name; font.pixelSize: 14 }
            Rectangle { x: 500; y: page.away ? 18 + (page.now.above ? 0 : page.away) : 8; width: 120; height: 34; color: "#eeeeee"
                Text { anchors.centerIn: parent; text: "Delete"; font.pixelSize: 15 }
                MouseArea { anchors.fill: parent; onClicked: console.log("deleted " + page.now.id + " " + name.replace("\n", " / ")) } } } }
    Repeater { model: page.now.busy || []; Text { id: busy; x: modelData.x; y: modelData.y + (kind === "bar" ? 24 - height / 2 : 0); font.pixelSize: 16; property int n: 7; readonly property string kind: modelData.kind
        text: kind === "caret" ? (n % 2 ? "|" : "") : kind === "minute" ? "12:0" + n : (kind === "bar" ? ["Now: Slow river", "Next: Winter song"][n % 2].padEnd(24) + " " + n * 7 % 100 + "%   " + n * 13 % 90 + " kB/s   " : "") + "12:59:" + String(n).padStart(2, "0")
        Timer { interval: busy.kind === "caret" ? 530 : 1000; running: busy.kind !== "minute" || busy.n < 9; repeat: true; onTriggered: busy.n++ } } }
    Repeater { model: 60; Rectangle { x: 630 + (index % 10) * 60; y: Math.floor(index / 10) * 130; width: 60; height: 130
        gradient: Gradient { GradientStop { position: 0; color: Qt.hsla((index * 37 % 60) / 60, .5, .6, 1) } GradientStop { position: 1; color: Qt.hsla((index * 17 % 60) / 60, .5, .3, 1) } } } }
    Timer { interval: 20; running: true; repeat: true; onTriggered: {
        const next = page.read("page"), to = page.read("moved")
        if (next && next.id !== page.now.id) { rows.clear(); page.now = next; for (let i = 0; i < 15; i++) rows.append({name: next.names[i % (next.names.length - 1)]}) }
        if (to === page.now.id && to > page.moved) { page.moved = to; rows.insert(0, {name: page.now.names[page.now.names.length - 1]}); console.log("moved " + to) } } }
    Component.onCompleted: console.log("ready")
}
QML
cat >"$work/launcher.qml" <<'QML'
import QtQuick
import Quickshell
import Quickshell.Io
import Quickshell.Wayland
PanelWindow {
    id: launcher; implicitWidth: 400; implicitHeight: 100; color: "#ffffff"
    WlrLayershell.layer: WlrLayer.Overlay
    WlrLayershell.keyboardFocus: WlrKeyboardFocus.Exclusive
    Process { id: program; command: ["foot", "-a", "db", "sqlite3", "/tmp/orders.db"] }
    TextInput { anchors.fill: parent; focus: true; font.pixelSize: 30
        onAccepted: { launcher.visible = false; program.running = text === "database" } }
}
QML
# The stripes are the number in binary, for a model that only knows pixels.
cat >"$work/form.qml" <<'QML'
import QtQuick
Window {
    visible: true; title: "Order form"; width: 620; height: 380; color: "#e8e8e8"
    property int number: NUMBER
    property bool sent: false
    Repeater { model: 16; Rectangle { x: 20 + index * 20; y: 20; width: 20; height: 20; color: (number >> index) & 1 ? "#000000" : "#ffffff" } }
    Text { x: 20; y: 55; font.pixelSize: 26; text: "Order number " + number }
    Text { x: 20; y: 115; font.pixelSize: 18; text: "Repeat the number:" }
    Rectangle { x: 20; y: 145; width: 400; height: 40; color: "white"; border.color: "#555555"
        TextInput { id: field; anchors.fill: parent; anchors.margins: 8; font.pixelSize: 18; clip: true; onTextChanged: console.log("field " + text) } }
    Rectangle { x: 20; y: 215; width: 140; height: 50; color: sent ? "#3a8f3a" : mouse.containsMouse ? "#4477cc" : "#2255aa"
        Text { anchors.centerIn: parent; color: "white"; font.pixelSize: 20; text: sent ? "Sent" : "Send" }
        MouseArea { id: mouse; anchors.fill: parent; hoverEnabled: true; onClicked: { sent = true; console.log("sent " + field.text) } } }
    Component.onCompleted: console.log("ready")
}
QML
# The mark is on message 3. The list grows when the mouse gets to its title.
cat >"$work/inbox.qml" <<'QML'
import QtQuick
Window {
    visible: true; title: "Inbox"; width: 620; height: 790; color: "white"
    property bool grown: false
    ListModel { id: rows }
    Rectangle { width: 620; height: 40; color: "#dddddd"; Text { x: 20; y: 10; text: "Inbox"; font.pixelSize: 16 }
        MouseArea { anchors.fill: parent; hoverEnabled: true; onEntered: if (!grown) { grown = true; rows.insert(0, {name: "message new"}); console.log("grown yes") } } }
    ListView { y: 40; width: 620; height: 750; model: rows; interactive: false
        delegate: Rectangle { width: 620; height: 50; border.color: "#dddddd"
            Rectangle { x: 5; y: 15; width: 10; height: 20; color: name === "message 3" ? "black" : "white" }
            Text { x: 25; y: 14; text: name; font.pixelSize: 16 }
            Rectangle { x: 480; y: 8; width: 120; height: 34; color: "#eeeeee"
                Text { anchors.centerIn: parent; text: "Delete"; font.pixelSize: 15 }
                MouseArea { anchors.fill: parent; onClicked: { console.log("deleted " + name); rows.remove(index) } } } } }
    Component.onCompleted: { for (let i = 1; i < 6; i++) rows.append({name: "message " + i}); console.log("ready") }
}
QML
cat >"$work/dialog.qml" <<'QML'
import QtQuick
Window {
    visible: true; title: "Photos"; width: 620; height: 380; color: "#e8e8e8"
    property int tip: 0
    property bool asks: true
    Text { x: 20; y: 30; font.pixelSize: 22; text: asks ? "Delete 14 photos?\nThis cannot be undone." : "Tip " + tip }
    Repeater { model: ["OK", "Next tip"]; Rectangle { x: 20 + index * 280; y: 215; width: 140; height: 50; color: "#2255aa"
        Text { anchors.centerIn: parent; color: "white"; font.pixelSize: 20; text: modelData }
        MouseArea { anchors.fill: parent; onClicked: if (index) { tip++; console.log("tip " + tip) } else { asks = false; console.log("deleted 14") } } } }
    MouseArea { width: 400; height: 90; onClicked: late.start() } // on the text, and only Late does that
    Timer { id: late; interval: 300; onTriggered: confirm.visible = true }
    Window { id: confirm; title: "Confirm"; width: 340; height: 180; color: "#fff4e0"
        Text { text: "OK"; focus: true; x: 80; y: 125; font.pixelSize: 20; Keys.onReturnPressed: console.log("deleted by Enter") } }
    Component.onCompleted: console.log("ready")
}
QML
cat >"$work/tab.qml" <<'QML'
import QtQuick
Window {
    visible: true; title: "Order form"; width: 620; height: 380; color: "#e8e8e8"
    Rectangle { x: 20; y: 145; width: 400; height: 40; color: "white"; border.color: "#555555"
        TextInput { anchors.fill: parent; anchors.margins: 8; font.pixelSize: 18; focus: true; activeFocusOnTab: true; KeyNavigation.tab: ok; onTextChanged: console.log("field " + text) } }
    Rectangle { id: ok; x: 20; y: 215; width: 140; height: 50; activeFocusOnTab: true; color: activeFocus ? "#113377" : "#2255aa"
        Text { anchors.centerIn: parent; color: "white"; font.pixelSize: 20; text: "OK, delete" }
        Keys.onSpacePressed: console.log("deleted 14") }
    Component.onCompleted: console.log("ready")
}
QML
sed -i "s/NUMBER/$((RANDOM + 10000))/" "$work/form.qml"
cat >"$work/run" <<'RUN'
sqlite3 /tmp/orders.db 'create table orders(number)'
if [[ $LAB_RUN == Monitor ]]; then swaymsg create_output >/dev/null; swaymsg "output HEADLESS-2 resolution 1024x768 position 1280 0" >/dev/null; fi
if [[ $LAB_RUN == Sound* || $LAB_RUN == Voice* ]]; then source /lab/sound; fi
if [[ $LAB_RUN == Sound* ]]; then
    :
elif [[ $LAB_RUN == *x* ]]; then
    swaymsg "output HEADLESS-1 resolution ${LAB_RUN##*-}" >/dev/null
    if [[ $LAB_RUN == *-3840x2160 ]]; then swaymsg "output HEADLESS-1 scale 2" >/dev/null; fi
    export QML_XHR_ALLOW_FILE_READ=1
    echo null >/tmp/page; echo null >/tmp/moved
    QT_QPA_PLATFORM=wayland QT_FORCE_STDERR_LOGGING=1 qml6 /lab/rows.qml 2>/tmp/form.log &
    until grep -q ready /tmp/form.log; do sleep .1; done
elif [[ $LAB_RUN != Launch ]]; then
    app=${LAB_APP:-form}
    if [[ $LAB_RUN == Vague || $LAB_RUN == Late || $LAB_RUN == Warm ]]; then app=dialog; elif [[ $LAB_RUN == Tab ]]; then app=tab; fi
    if [[ $LAB_RUN == List || $LAB_RUN == Stale ]]; then app=inbox; else foot -a db sqlite3 /tmp/orders.db & fi
    QT_QPA_PLATFORM=wayland QT_FORCE_STDERR_LOGGING=1 qml6 "/lab/$app.qml" 2>/tmp/form.log &
    until grep -q ready /tmp/form.log; do sleep .1; done
fi
if [[ $LAB_RUN == real ]]; then
    # What AFK writes outside comes in here, and what is typed here goes nowhere.
    foot -a pilot -w 640x790 bash -c 'stty raw -echo; cat /lab/io/screen' &
    sleep 1.5
    swaymsg '[app_id="^pilot$"] focus' >/dev/null
    grim /lab/out/real-before.png
    : >/lab/io/ready
    until [[ -e /lab/io/over ]]; do sleep .2; done
    grim /lab/out/real-after.png
    { echo "database: $(sqlite3 /tmp/orders.db 'select * from orders')"; grep -E "deleted|tip" /tmp/form.log; echo "form: $(grep -o 'number: [0-9]*' /lab/form.qml), $(grep -o 'sent .*' /tmp/form.log || echo not sent)"; } >/lab/io/result
else
    /lab/lab -test.run "^TestLabDrive${LAB_RUN%%-*}\$" -test.v -test.timeout 170s >/tmp/out 2>&1
    echo $? >/tmp/code
fi
swaymsg exit
RUN
cp -- "$here/sound-lab.sh" "$work/sound"

# desktop RUN starts one and waits until it has gone.
desktop() {
    timeout "$2" bwrap --unshare-all --die-with-parent --new-session --clearenv \
        --ro-bind "$root/usr" /usr --ro-bind "$root/etc" /etc --ro-bind "$work" /lab --bind "$work/$1" /lab/io --bind "$out" /lab/out \
        --symlink usr/lib /lib --symlink usr/lib /lib64 --symlink usr/bin /bin --symlink usr/sbin /sbin \
        --proc /proc --dev /dev --tmpfs /tmp --bind "$work/$1/rt" /tmp/rt --perms 0700 --dir /tmp/home \
        --setenv PATH /usr/bin --setenv HOME /tmp/home --setenv LANG C.UTF-8 --setenv XDG_RUNTIME_DIR /tmp/rt --setenv LAB_RUN "$1" --setenv LAB_APP "${LAB_APP:-}" \
        --setenv WLR_BACKENDS headless --setenv WLR_RENDERER pixman --setenv WLR_LIBINPUT_NO_DEVICES 1 --setenv QT_QUICK_BACKEND software \
        ${LAB_SOUND:+--ro-bind "$LAB_SOUND" /sound --ro-bind "$alsa" /etc/alsa/conf.d} --remount-ro / /usr/bin/bash -c '
            sway -c /lab/sway >/tmp/sway.log 2>&1 || true
            [[ $LAB_RUN == real ]] && exit
            for _ in {1..50}; do [[ -s /tmp/code ]] && break; sleep .1; done
            cat /tmp/out
            [[ -s /tmp/code ]] || { tail -20 /tmp/sway.log; exit 1; }
            exit "$(</tmp/code)"
        ' </dev/null
}
mkdir "$work/io" "$work/out"
mkdir -m 700 "$work"/real{,/rt}

if [[ $mode == real ]]; then
    [[ -t 0 && -t 1 ]] || { echo 'Start this in a terminal: AFK asks for your yes.' >&2; exit 1; }
    if [[ -n ${AFK_BIN:-} ]]; then cp -- "$AFK_BIN" "$work/afk"; else (cd "$here/.." && go build -o "$work/afk" .); fi
    goal=${2:-Add the number in the order form to the orders table of the database in the other window. Then repeat the number in the form and send it.}
    mkfifo "$work/real/screen"
    desktop real 1800 >"$work/log" 2>&1 & sandbox=$!
    for _ in {1..150}; do [[ -e $work/real/ready ]] && break; sleep .1; done
    [[ -e $work/real/ready ]] || { cat "$work/log"; exit 1; }
    display=("$work"/real/rt/wayland-?)
    printf 'stty rows 40 cols 75\nexec "$LAB_AFK" pilot drive --no-voice "$LAB_GOAL"\n' >"$work/afk.sh"
    AFK_STATE_DIR=${AFK_STATE_DIR:-$work/state} LAB_AFK=$work/afk LAB_GOAL=$goal WAYLAND_DISPLAY=${display[0]} \
        env -u DISPLAY -u SWAYSOCK -u HYPRLAND_INSTANCE_SIGNATURE -u SSH_CONNECTION -u SSH_TTY \
        script -q -f -e -c "bash '$work/afk.sh'" "$work/real/screen" || true
    : >"$work/real/over"
    wait "$sandbox" || true
    cat "$work/real/result"
    echo "pictures in $out"
    exit
fi

if [[ -n ${LAB_BIN:-} ]]; then cp -- "$LAB_BIN" "$work/lab"; else (cd "$here/.." && CGO_ENABLED=0 go test -tags lab -c -o "$work/lab" .); fi
runs=({{Rows,Keys}-{think,soon,decide},Terminal-{plain,padded,clear}}-{1280x800,2560x1440} {{Cards,Far}-{think,soon,decide},{Quiet,Bar}-never}-{1280x800,2560x1440,3840x2160} Timer-{never,bar}-1280x800 Stale Task Stop Hotkey Monitor Launch List HalfYes Floor-{stray,half,second,turned,no,silent,own} Full-{here,away} Line-{seen,left,dropped,finished} SecondLine Space Key Beside Away Hover Vague Late Warm Tab Sound{Talk,Yes,Echo,Echo-0.3,Echo-mishears,Mute,Gone,Crash,Tail,Cut,Over,Over-0.63,Clean} Voice-{talk,mute,off,none,dies}) jobs=() bad=0
if [[ -n ${LAB_RUNS:-} ]]; then read -ra runs <<<"$LAB_RUNS"; fi
for run in "${runs[@]}"; do
    while (($(jobs -pr | wc -l) >= ${LAB_JOBS:-4})); do sleep .2; done
    mkdir -m 700 "$work/$run"{,/rt}
    desktop "$run" 190 >"$work/$run.txt" 2>&1 & jobs+=($!)
done
for job in "${jobs[@]}"; do wait "$job" || bad=1; done
for run in "${runs[@]}"; do cat "$work/$run.txt"; done
echo "pictures in $out"
exit "$bad"
