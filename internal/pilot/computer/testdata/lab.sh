#!/usr/bin/env bash
# Real checks in a private headless Sway, cut off from this machine's desktop,
# network and home. AFK_LAB_ROOT is a folder holding usr and etc with sway,
# swaymsg, foot and qml6. LAB_BIN may name an already built test program.
set -euo pipefail
root=$(realpath -e -- "${AFK_LAB_ROOT:?set it to a folder with usr and etc}")
here=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
if [[ -n ${LAB_BIN:-} ]]; then
    cp -- "$LAB_BIN" "$work/lab"
else
    (cd "$here/.." && CGO_ENABLED=0 go test -tags lab -c -o "$work/lab" .)
fi
cat >"$work/sway" <<'CONF'
xwayland disable
default_border none
output HEADLESS-1 resolution 1280x800 position 0 0
exec /usr/bin/bash /lab/run
CONF
cat >"$work/run" <<'RUN'
/lab/lab -test.run '^TestLab' -test.v -test.timeout 70s >/tmp/out 2>&1
echo $? >/tmp/code
swaymsg exit
RUN
# The test ends Sway itself, so its result is printed after Sway has gone.
timeout 90 bwrap --unshare-all --die-with-parent --new-session --clearenv \
    --ro-bind "$root/usr" /usr --ro-bind "$root/etc" /etc --ro-bind "$work" /lab \
    --symlink usr/lib /lib --symlink usr/lib /lib64 --symlink usr/bin /bin --symlink usr/sbin /sbin \
    --proc /proc --dev /dev --tmpfs /tmp --perms 0700 --dir /tmp/rt --perms 0700 --dir /tmp/home \
    --setenv PATH /usr/bin --setenv HOME /tmp/home --setenv LANG C.UTF-8 --setenv XDG_RUNTIME_DIR /tmp/rt \
    --setenv WLR_BACKENDS headless --setenv WLR_RENDERER pixman --setenv WLR_LIBINPUT_NO_DEVICES 1 \
    --setenv QT_QUICK_BACKEND software \
    --remount-ro / /usr/bin/bash -c '
        sway -c /lab/sway >/tmp/sway.log 2>&1 || true
        for _ in {1..100}; do [[ -s /tmp/code ]] && break; sleep .1; done
        cat /tmp/out
        [[ -s /tmp/code ]] || { tail -20 /tmp/sway.log; exit 1; }
        exit "$(</tmp/code)"
    ' </dev/null 2>&1 | cat
