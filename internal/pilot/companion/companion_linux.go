package companion

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

//go:embed companion.qml
var qml []byte

// Run opens the panel once the first view arrives and shows the newest view
// until ctx ends, which returns nil. Any other return is an error and means
// the panel, with its Stop button, is gone: the caller must end the session.
//
// The panel is Quickshell in a process of its own. It needs a Wayland desktop
// with layer-shell, and quickshell in a folder that PATH gives in full. A match
// in a relative folder is refused, and nothing after it is tried. The process
// and its private folder are gone when Run returns. A child that it leaves
// behind is not looked for.
//
// Views are always drained and only the newest is drawn, so sending never
// waits for the panel. Closing views keeps the last one on screen.
//
// action gets "shown", "mute", "unmute", "stop", "end" or "quit", one call at a
// time from another goroutine, and never after Run returns. While a view asks
// for Approval it can also get "allow ID" or "decline ID", once, and while one
// offers a ConsentID "start ID", once. There is no "start" without an ID. It
// must return promptly, because a later Stop and the end of Run wait for it,
// and it must not wait for Run. It may cancel ctx and it may send views. A
// press can be stale: check it against the current session. One that was let
// through just before ctx ended can still arrive after that. "shown" does not
// say which view was drawn, so it never means that a question was seen.
//
// If the panel is lost after it was started, no other action follows and
// action gets one last "quit", at once or right after the call in progress.
// Cancel ctx then: Run still has to wait for the panel's process and log
// before it can return the reason. The panel may have sent a "quit" of its own
// before. There is no last "quit" if ctx ended first, nor if the panel could
// not be started, when Run returns the error directly.
//
// Give every question a higher ApprovalID than the one before, even if it is
// the same again. "allow ID" comes only for text that passes FitsApproval and
// was the only text under that ID. Any other question can still be declined,
// also one that reuses an ID, so a "decline ID" may be about the later text.
// No answer counts before the question is on its way to the panel.
//
// Only the ID comes back, and the question can change after its answer was
// accepted. So keep the original text with each ApprovalID. When acting on an
// answer, check under the caller's own lock that ctx is live and that this ID
// and text are still the ones being asked. If not, drop the answer.
//
// "start ID" says that Start, or Retry, was pressed for the State, Scope and
// Microphone that have been the only ones under that ID. It is a request and
// grants nothing: Run knows the name of the source, not the source, and the
// terms can change after the press was accepted. So the caller must:
//   - put everything that is agreed to in Scope, also where speech and text go.
//     Route, Detail and Transcript are no part of it
//   - keep with each ID the original terms and what identifies the actual
//     source, and guard them, the state of the session and the open question
//     with one lock
//   - when it acts on "start ID", and not when it puts it in a queue, check
//     under that lock that ctx is live, that ID is the one offered now, that its
//     terms and source are still current, that no session runs or starts and
//     that no question is open. In the same step, before it lets go of the lock,
//     mark the ID as used and the session as starting. If a check fails, drop
//     the press
//   - take the same lock for every change to any of that. A change that comes
//     after a start was accepted must end that start
//   - open only that very source. If another one is there by then, end the
//     start and offer the new one
//   - only look for a microphone if ID was offered without one. Finding one is
//     no consent, whatever its name: offer it, and wait for that ID
//   - offer every start under a new ID, higher than all before, also those of an
//     earlier Run, whose presses may still be in a queue. That is needed after
//     any change of State, Scope, Microphone or the actual source, even if its
//     name is the same or the old one comes back, after a question or a session,
//     and after each "start ID", whether it worked, failed or was dropped.
//     Until then the button stays off. Never raise it just to redraw, as with
//     each level: the panel then waits again until the terms can be read
//   - leave Active and Working false and ask nothing in a view that offers one
func Run(ctx context.Context, views <-chan View, action func(string)) error {
	return run(ctx, views, action, quickshell)
}

// quickshell builds the panel process. It inherits only what helperEnv lets
// through, which leaves out credentials.
func quickshell(dir, socket string) (*exec.Cmd, error) {
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		return nil, errors.New("the Pilot companion needs a Wayland desktop")
	}
	bin, err := exec.LookPath("quickshell")
	// GODEBUG=execerrdot=0 turns ErrDot off, so look at the path as well.
	if errors.Is(err, exec.ErrDot) || err == nil && !filepath.IsAbs(bin) {
		return nil, errors.New("the Pilot companion found Quickshell in a relative folder in PATH, which it does not run. Use the full path of that folder")
	}
	if err != nil {
		return nil, errors.New("the Pilot companion needs Quickshell, which was not found on PATH")
	}
	config := filepath.Join(dir, "shell.qml")
	if err := os.WriteFile(config, qml, 0o600); err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, "--no-color", "--path", config)
	cmd.Env = append(helperEnv(os.Environ()),
		"AFK_COMPANION_SOCKET="+socket,
		"QT_QPA_PLATFORM=wayland",
		"QML_DISABLE_DISK_CACHE=1",
		"QS_DISABLE_FILE_WATCHER=1",
		"QS_NO_RELOAD_POPUP=1",
		"QS_DISABLE_CRASH_HANDLER=1",
	)
	return cmd, nil
}

// helperEnv keeps the variables that a Wayland client may need. Those that
// make Qt, QML or the linker load other code are left out. The ones for
// graphics drivers stay, because some systems need them, and a few of them
// (LIBGL_, __EGL_, __GLX_, MESA_, GBM_BACKEND) choose which driver library is
// loaded. They come from the user's own session, as PATH does.
func helperEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "HOME", "USER", "PATH", "LANG", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS",
			"XDG_RUNTIME_DIR", "XDG_DATA_DIRS", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_CURRENT_DESKTOP",
			"XDG_SESSION_TYPE", "QT_SCALE_FACTOR", "QT_QUICK_BACKEND", "GBM_BACKEND", "DRI_PRIME":
			out = append(out, kv)
			continue
		}
		for _, p := range []string{"LC_", "LIBGL_", "__EGL_", "__GLX_", "MESA_", "FONTCONFIG_"} {
			if strings.HasPrefix(name, p) {
				out = append(out, kv)
				break
			}
		}
	}
	return out
}
