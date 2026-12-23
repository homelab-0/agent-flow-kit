# Invoked in the isolated namespace only.
set -eu
# Leave the launcher idle. Asking it for GetAddress would start a bus.
gdbus call --session --dest org.a11y.Bus --object-path /org/a11y/bus \
  --method org.freedesktop.DBus.Peer.Ping >/dev/null
test ! -S "$XDG_RUNTIME_DIR/at-spi/bus"
rc=0
/afk pilot inspect </dev/null >/tmp/output 2>&1 || rc=$?
test "$rc" -eq 1 && grep -q "no accessible desktop" /tmp/output || exit 1
if test -S "$XDG_RUNTIME_DIR/at-spi/bus"; then
  echo "Inspection activated an idle accessibility bus" >&2
  exit 1
fi
echo "PASS launcher stayed idle"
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
