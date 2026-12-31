# Sound for the Sound and Voice runs of drive-lab.sh, which sources this inside its sandbox.
# The sandbox has no network, no /run and no /dev/snd, so nothing here reaches this
# computer's sound. The test checks that again before it plays or records.
#
# "person" is where the person speaks. It always reaches the microphone, and what
# AFK says on "loudspeaker" only does so while the test has linked it.
# "other" is a second microphone, which AFK must never open.
#
# LAB_SOUND may name a folder with the speech models. Then the real whisper-cli
# and espeak-ng of AFK_LAB_ROOT are used, which SoundTry and Voice-real need. Without it
# the test program plays both.
mkdir -p /tmp/config/pipewire/pipewire.conf.d /tmp/home/.local/share/afk/voice /tmp/bin
export XDG_CONFIG_HOME=/tmp/config
device() { echo "{ factory = adapter args = { factory.name = support.null-audio-sink node.name = $1 node.description = \"Lab $1\" media.class = $2 audio.position = [ MONO ] monitor.channel-volumes = true priority.session = $3 } }"; }
{ echo 'context.objects = ['; device loudspeaker Audio/Sink 2000; device person Audio/Sink 1000
  device microphone Audio/Source/Virtual 2000; device other Audio/Source/Virtual 1000; echo ']'; } >/tmp/config/pipewire/pipewire.conf.d/lab.conf
if [[ -e /sound ]]; then
    ln -s /sound/ggml-*.bin /tmp/home/.local/share/afk/voice/
else
    ln -s /lab/lab /tmp/bin/whisper-cli; ln -s /lab/lab /tmp/bin/espeak-ng
    export PATH=/tmp/bin:$PATH
    # Empty, but AFK takes a model only if it is as large as the published one.
    truncate -s 32166155 /tmp/home/.local/share/afk/voice/ggml-tiny.en-q5_1.bin
fi
pipewire >/tmp/pipewire.log 2>&1 & echo $! >/tmp/pipewire.pid
until [[ -S $XDG_RUNTIME_DIR/pipewire-0 ]]; do sleep .1; done
wireplumber >/tmp/wireplumber.log 2>&1 &
until pw-metadata -n default 2>/dev/null | grep -q 'default.audio.source.*"microphone"' && pw-link person:monitor_MONO microphone:input_MONO 2>/dev/null; do sleep .1; done
