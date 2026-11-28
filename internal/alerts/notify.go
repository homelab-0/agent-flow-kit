package alerts

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"time"
)

// ErrNoNotifier is a system with no desktop notifier AFK knows how to
// call.
var ErrNoNotifier = errors.New("this system has neither notify-send nor osascript, so AFK can't send desktop notifications")

// Notifier sends one alert as a desktop notification.
type Notifier func(ctx context.Context, a Alert) error

// lookPath and goos are replaced in tests.
var (
	lookPath = exec.LookPath
	goos     = runtime.GOOS
)

// notifyArgv is the command that shows an alert on this system's
// desktop, or nil when there is none. The alert's text is always an
// argument of its own, never part of a script.
func notifyArgv(a Alert) []string {
	switch goos {
	case "darwin":
		if p, err := lookPath("osascript"); err == nil {
			return []string{p,
				"-e", "on run argv",
				"-e", `display notification (item 1 of argv) with title "AFK"`,
				"-e", "end run",
				"--", a.Text}
		}
	case "windows":
		return nil
	default:
		if p, err := lookPath("notify-send"); err == nil {
			urgency := "normal"
			if a.Level == LevelCritical {
				urgency = "critical"
			}
			return []string{p, "--app-name=AFK", "--urgency=" + urgency, "--", "AFK", a.Text}
		}
	}
	return nil
}

// Desktop sends an alert with the system's own notifier: notify-send on
// Linux and the BSDs, osascript on macOS.
func Desktop(ctx context.Context, a Alert) error {
	argv := notifyArgv(a)
	if argv == nil {
		return ErrNoNotifier
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, argv[0], argv[1:]...).Run()
}
