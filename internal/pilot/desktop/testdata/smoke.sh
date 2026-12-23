#!/usr/bin/env bash
# No inherited desktop sockets, home, input devices or network. No fallback.
set -euo pipefail
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mode=offline
runner=(timeout 70s bwrap)
if [[ $# == 2 && $1 == --practice ]]; then
  mode=practice
  CGO_ENABLED=0 go build -o "$work/practice" practice_linux.go
  runner=("$work/practice" "$2")
elif [[ $# != 0 ]]; then
  echo "Usage: bash smoke.sh [--practice MODEL:TAG]" >&2
  exit 2
fi
CGO_ENABLED=0 go build -o "$work/controller" controller_linux.go
CGO_ENABLED=0 go build -o "$work/afk" ../../../../cmd/afk
"${runner[@]}" --unshare-all --die-with-parent --new-session \
  --ro-bind /usr /usr --symlink usr/lib /lib --symlink usr/lib /lib64 --symlink usr/bin /bin \
  --proc /proc --dev /dev --tmpfs /tmp --dir /tmp/home \
  --ro-bind /etc/fonts /etc/fonts --ro-bind /etc/passwd /etc/passwd --ro-bind /etc/group /etc/group \
  --ro-bind /etc/dbus-1 /etc/dbus-1 --ro-bind "$PWD" /lab --ro-bind "$work/controller" /controller \
  --ro-bind "$work/afk" /afk --chdir /lab --clearenv --setenv PATH /usr/bin --setenv HOME /tmp/home --setenv LANG C.UTF-8 \
  --setenv XDG_RUNTIME_DIR /tmp/rt --setenv XDG_SESSION_TYPE wayland --setenv WLR_BACKENDS headless \
  --setenv WLR_RENDERER pixman --setenv WLR_LIBINPUT_NO_DEVICES 1 --setenv GDK_BACKEND wayland \
  --setenv AFK_LAB_MODE "$mode" --setenv GTK_A11Y atspi --setenv GIO_USE_VFS local /bin/bash -c '
    mkdir -m 700 /tmp/rt
    exec dbus-run-session -- /bin/bash -e /lab/session.sh'
