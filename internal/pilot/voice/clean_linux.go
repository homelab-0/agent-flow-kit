package voice

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/procgroup"
)

// cleanLimit is how long PipeWire may take to start cancelling. It takes 0.1 s.
const cleanLimit = 3 * time.Second

// cleanConfig is for a PipeWire client of our own. It hears the microphone %[2]s and
// no other, and what the loudspeakers play, whichever those are. The node %[1]s has
// the first without the second. As an internal one it isn't offered as a microphone.
// Nothing is remembered about any of them.
const cleanConfig = `context.properties = { log.level = 0 application.name = "AFK Pilot" }
context.spa-libs = { audio.convert.* = audioconvert/libspa-audioconvert support.* = support/libspa-support }
context.modules = [
  { name = libpipewire-module-rt args = {} flags = [ ifexists nofail ] }
  { name = libpipewire-module-protocol-native } { name = libpipewire-module-client-node } { name = libpipewire-module-adapter }
  { name = libpipewire-module-echo-cancel args = {
    library.name = aec/libspa-aec-webrtc aec.args = { webrtc.gain_control = false }
    monitor.mode = true audio.channels = 1 audio.position = [ MONO ]
    capture.props = { node.name = "%[1]s-in" node.description = "AFK Pilot" target.object = %[2]s
      node.dont-fallback = true node.dont-reconnect = true node.dont-move = true stream.capture.sink = false
      state.restore-props = false state.restore-target = false }
    sink.props = { node.name = "%[1]s-played" node.description = "AFK Pilot" state.restore-props = false state.restore-target = false }
    source.props = { node.name = "%[1]s" node.description = "AFK Pilot" media.class = "Audio/Source/Internal"
      priority.session = 0 state.restore-props = false }
  } } ]
`

// ListenClean is Listen without what this computer's own loudspeakers play, if
// PipeWire's echo cancelling is there. If that doesn't start, it is Listen. Once
// anything was heard, no failure makes it open the microphone again. It delays the
// sound by about 40 ms and needs up to a second of sound to learn the echo.
func (i Input) ListenClean(ctx context.Context, t Transcriber, emit func(Event)) error {
	var heard atomic.Bool
	err := i.listenClean(ctx, t, func(e Event) { heard.Store(true); emit(e) })
	if heard.Load() || ctx.Err() != nil {
		return err
	}
	return i.Listen(ctx, t, emit)
}

func (i Input) listenClean(ctx context.Context, t Transcriber, emit func(Event)) error {
	path, binary, err := pinCommand("pipewire")
	if err != nil {
		return err
	}
	defer binary.Close()
	recorder, err := i.recorder(ctx, t)
	if err != nil {
		return err
	}
	defer recorder.Close()
	runtime := os.Getenv("XDG_RUNTIME_DIR")
	// A killed AFK leaves its folder, with the microphone's name in it.
	old, _ := filepath.Glob(filepath.Join(runtime, "afk-voice-*-*"))
	for _, dir := range old {
		pid, _ := strconv.Atoi(strings.Split(filepath.Base(dir), "-")[2])
		if pid > 0 && syscall.Kill(pid, 0) == syscall.ESRCH {
			os.RemoveAll(dir)
		}
	}
	dir, err := os.MkdirTemp(runtime, fmt.Sprintf("afk-voice-%d-", os.Getpid()))
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	// PipeWire takes no config whose name ends otherwise.
	node, config := "afk-"+rand.Text(), dir+"/clean.conf"
	if err := os.WriteFile(config, fmt.Appendf(nil, cleanConfig, node, strconv.Quote(i.ID)), 0o600); err != nil {
		return err
	}
	cmd := exec.Command("/proc/self/fd/3", "-c", config)
	cmd.Args[0] = path
	cmd.ExtraFiles = []*os.File{binary}
	cmd.Env = environment(pipewireEnv...)
	cmd.Dir = "/"
	helper, stop := context.WithCancel(ctx)
	over := make(chan struct{})
	defer func() { stop(); <-over }()
	go func() {
		defer close(over)
		_, _ = procgroup.Run(helper, cmd, nil, 0) // this opens the microphone
		stop()
	}()
	for limit := time.Now().Add(cleanLimit); ; time.Sleep(20 * time.Millisecond) {
		if found, err := recorder.lister.inputs(helper); err != nil {
			return err
		} else if found.names[node] == 1 {
			break
		} else if time.Now().After(limit) {
			return errors.New("echo cancelling did not start")
		}
	}
	os.RemoveAll(dir)
	// If either program ends, or the microphone goes, the recorder ends too.
	return i.listen(ctx, recorder, Input{node, i.Name}, stop, t, emit)
}
