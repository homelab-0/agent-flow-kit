package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/hotkey"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// pilotHotkey is a key of [pilot] as it is recorded, by the Config tab or
// tui.RecordKey. ok is false for any other setting.
func pilotHotkey(set config.Pilot, key string) (r tui.KeyRecord, ok bool) {
	r = tui.KeyRecord{Label: func(s string) string { k, _ := hotkey.Parse(s); return k.Label() },
		Note:  func(s string) string { k, _ := hotkey.Parse(s); return k.Note() },
		Parse: func(s string) (string, error) { k, err := hotkey.Parse(s); return k.String(), err },
		Taken: func(ctx context.Context, s string) (string, error) {
			k, err := hotkey.Parse(s)
			if err != nil {
				return "", err
			}
			return hotkey.Taken(ctx, k)
		}}
	stop, talk := pilotSuggestions(runtime.GOOS)
	switch key {
	case tui.PilotStopHotkey:
		r.Title, r.Key, r.Suggest = "Stop Pilot", set.StopKey, stop
		r.OtherTitle, r.Other = "Talk to Pilot", set.TalkKey
	case tui.PilotTalkHotkey:
		r.Title, r.Key, r.Suggest = "Talk to Pilot", set.TalkKey, talk
		r.OtherTitle, r.Other = "Stop Pilot", set.StopKey
	default:
		return r, false
	}
	if _, err := r.Parse(r.Key); err != nil {
		r.Key = "" // written by hand, and as good as none
	}
	// A file edited by hand may have it in another order.
	if k, err := r.Parse(r.Other); err == nil {
		r.Other = k
	}
	return r, true
}

// pilotHotkeyValue is a setting's value for config.toml. In [pilot] that is a
// key AFK can use or nothing, and elsewhere what was given.
func pilotHotkeyValue(paths config.Paths, key, value string) (string, error) {
	if _, ok := pilotHotkey(config.Pilot{}, key); !ok || value == "" {
		return value, nil
	}
	f, err := config.Load(paths.Config)
	if err != nil {
		return "", err
	}
	r, _ := pilotHotkey(f.Config.Pilot, key)
	k, err := r.Parse(value)
	if err == nil && k == r.Other {
		err = errors.New(r.OtherTitle + " already has this key. Choose another.")
	}
	return k, err
}

// pilotRows are Pilot's keys and its start, where afk pilot drive exists.
func pilotRows(system string, set config.Pilot, add func(k, val string), edit map[string]tui.ConfigEdit) {
	if system != "linux" {
		return
	}
	for _, key := range []string{tui.PilotStopHotkey, tui.PilotTalkHotkey} {
		r, _ := pilotHotkey(set, key)
		e, shown := tui.ConfigEdit{Value: r.Key, Record: &r}, "not set"
		if r.Key != "" {
			e.Remove, shown = key, r.Label(r.Key)
		} else if bad := map[string]string{tui.PilotStopHotkey: set.StopKey, tui.PilotTalkHotkey: set.TalkKey}[key]; bad != "" {
			e.Value, e.Remove, shown = bad, key, pilotBadKey(bad)
		}
		add(key, shown)
		edit[key] = e
	}
	if pilotVoiceRow(system) {
		add(tui.PilotVoiceSetupKey, "looking…") // until ConfigLate knows
		edit[tui.PilotVoiceSetupKey] = tui.ConfigEdit{Action: "set up"}
	}
	add(tui.PilotStartKey, "asks first")
	edit[tui.PilotStartKey] = tui.ConfigEdit{Action: "start"}
}

func pilotBadKey(s string) string { return fmt.Sprintf("%.40q is not a key AFK can use", s) }

// pilotFirstKey gives the keys of a session. Without a usable Stop key the person is asked for
// one first, if this desktop can have keys at all. They can go on without, and note says
// on the first screen what they should know.
func pilotFirstKey(ctx context.Context, paths config.Paths, taken func(context.Context, hotkey.Key) (string, error),
	record func(context.Context, tui.KeyRecord, tui.Theme, ...tea.ProgramOption) (string, string, error)) (set config.Pilot, note string, err error) {
	f, err := config.Load(paths.Config)
	if err != nil {
		return set, "", err
	}
	set = f.Config.Pilot
	r, _ := pilotHotkey(set, tui.PilotStopHotkey)
	if r.Key != "" { // so a desktop that doesn't answer costs no time here
		return set, "", nil
	}
	if _, err := taken(ctx, hotkey.Suggest()); errors.Is(err, hotkey.ErrUnknown) {
		return set, "", nil // the first screen says it if the key is bad
	}
	r.Intro = "Before AFK uses your computer, choose the key that stops it."
	if set.StopKey != "" {
		r.Intro = pilotBadKey(set.StopKey) + ". " + r.Intro
	}
	key, said, err := record(ctx, r, tui.NewTheme(lipgloss.HasDarkBackground(os.Stdin, os.Stdout)), tea.WithoutSignalHandler())
	if err != nil {
		return set, "", err
	} else if key == "" {
		if _, why, _ := strings.Cut(said, ". "); why != "" { // the keys may have come as Esc alone
			return set, why + ".", nil
		}
		return set, "To choose a key that stops AFK from any window, open afk, Config, Pilot.", nil
	}
	set.StopKey = key
	if _, err := config.SetKey(paths, tui.PilotStopHotkey, key, false); err != nil {
		note = pilotPlain(fmt.Sprintf("AFK couldn't save %s, so it will ask again next time: %s", r.Label(key), nativeSentence(err)))
	}
	return set, note, nil
}

// pilotSuggestions are keys that need no Fn on a laptop, but for the last. Super with Alt
// is under one thumb, next to the space bar, and few desktops use it with a letter. On
// Windows the Windows key is the system's, and Ctrl+Alt with a letter types on many keyboards.
func pilotSuggestions(system string) (stop, talk []string) {
	if system == "windows" {
		stop, talk = []string{"ctrl+alt+shift+backspace", "ctrl+alt+pause"}, []string{"ctrl+alt+space", "ctrl+alt+return", "ctrl+alt+shift+space"}
	} else {
		stop, talk = []string{"super+ctrl+escape", "super+shift+f12"}, []string{"super+alt+v", "super+alt+t", "super+ctrl+alt+v"}
	}
	return slices.Insert(stop, 0, hotkey.Suggest().String()), talk
}
