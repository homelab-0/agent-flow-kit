# Invoked in the isolated namespace only.
set -eu
echo "output * resolution 1200x720" >/tmp/test.conf
sway -c /tmp/test.conf >/tmp/sway.log 2>&1 &
for n in {1..50}; do
  if test -S /tmp/rt/wayland-1; then break; fi
  sleep .1
done
test -S /tmp/rt/wayland-1 || { cat /tmp/sway.log; exit 1; }
export WAYLAND_DISPLAY=wayland-1
sockets=(/tmp/rt/sway-ipc.*.sock)
export SWAYSOCK="${sockets[0]}"
python3 -I /lab/native.py
