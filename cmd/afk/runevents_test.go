package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/runevents"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

func TestEventLines(t *testing.T) {
	at := "2026-12-04T10:00:00Z"
	step := func(name, op, status, detail string) runevents.Event {
		return runevents.Event{At: at, Kind: runevents.Step, Step: &runevents.StepInfo{Name: name, Op: op, Status: status, Detail: detail}}
	}
	for _, c := range []struct {
		e    runevents.Event
		want string
	}{
		{step("Bash", "", session.StepStarted, "go test"), ""},
		{step("Bash", "", session.StepDone, "go test"), "✓ Bash  go test"},
		{step("Bash", "", session.StepFailed, "go vet"), "✗ Bash  go vet"},
		{step("Edit", "edit", session.StepDone, "main.go"), "✓ edit  main.go"},
		{runevents.Event{At: at, Kind: runevents.Route, Harness: "codex", Model: "gpt-5.5"}, "on codex / gpt-5.5"},
		{runevents.Event{At: at, Kind: runevents.Ended, Status: runevents.Failed, Exit: 5, Error: "429"}, "failed (exit 5): 429"},
		{runevents.Event{At: at, Kind: runevents.Context, Used: 10, Window: 200}, "context: 10 of 200"},
		{runevents.Event{At: at, Kind: "something new"}, ""},
	} {
		got := eventLine(c.e)
		if (c.want == "") != (got == "") || !strings.HasSuffix(got, c.want) {
			t.Errorf("%+v: %q, want …%q", c.e, got, c.want)
		}
	}
}

func TestOnlyWhatTheCLIDidIsRecorded(t *testing.T) {
	dir := t.TempDir()
	w, err := runevents.Open(dir, "r-0a")
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []session.Event{
		{Kind: session.Started, Session: "abc-123"},
		{Kind: session.Text, Text: "the answer, which is never kept"},
		{Kind: session.Tool, Step: &session.Step{Name: "Bash", Detail: "ls", Status: session.StepDone}},
		{Kind: session.Used, Usage: &session.Usage{Input: 10, Output: 2}},
		{Kind: session.Done},
	} {
		addSessionEvent(w, ev)
	}
	w.Close()
	evs, _ := runevents.Read(dir, "r-0a", 0)
	var kinds []string
	for _, e := range evs {
		kinds = append(kinds, e.Kind)
		if strings.Contains(e.Error+e.SessionID, "answer") {
			t.Errorf("text kept: %+v", e)
		}
	}
	if strings.Join(kinds, ",") != "session,step,usage" {
		t.Errorf("%v", kinds)
	}
}

type settingsErr struct{}

func (settingsErr) LoadSettings(string) (config.Settings, error) {
	return config.Settings{}, errors.New("config.toml: bad")
}

func TestNoTitleWhenSettingsCantBeRead(t *testing.T) {
	if got := runTitle(settingsErr{}, "", "fix the parser"); got != "" {
		t.Errorf("kept %q", got)
	}
}

func TestAFailureKeepsOnlyItsKind(t *testing.T) {
	secret := "Here is the refactor you asked for: rename foo to bar"
	for _, c := range []struct{ text, want string }{
		{secret, "the CLI failed"},
		{"Error: 429 usage limit reached. " + secret, "the plan's usage limit was reached"},
		{"", "the CLI failed"},
	} {
		got := failureKind(c.text)
		if got != c.want || strings.Contains(got, "refactor") {
			t.Errorf("%q: %q", c.text, got)
		}
	}
	dir := t.TempDir()
	w, _ := runevents.Open(dir, "r-12")
	endRunEvents(w, false, false, 1, secret)
	evs, _ := runevents.Read(dir, "r-12", 0)
	if len(evs) != 1 || strings.Contains(evs[0].Error, "refactor") || evs[0].Error == "" {
		t.Errorf("%+v", evs)
	}
}
