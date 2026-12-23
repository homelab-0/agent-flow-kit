# Invoked in the isolated namespace only.
set -eu
echo "output * resolution 1200x720" >/tmp/test.conf
sway -c /tmp/test.conf >/tmp/sway.log 2>&1 &
export WAYLAND_DISPLAY=wayland-1
for n in {1..50}; do
  sockets=(/tmp/rt/sway-ipc.*.sock)
  if test -S "/tmp/rt/$WAYLAND_DISPLAY" && test -S "${sockets[0]}"; then
    export SWAYSOCK="${sockets[0]}"
    exec python3 -I /lab/native.py
  fi
  sleep .1
done
echo "Sway did not open both Wayland and IPC sockets" >&2
cat /tmp/sway.log >&2
exit 1
