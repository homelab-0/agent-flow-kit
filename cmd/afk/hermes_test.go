package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeHermes answers hermes commands the way the real one does, and
// records what was run.
type fakeHermes struct {
	installed bool
	mcpList   string
	adopt     string // hermes config get --json output
	ran       [][]string
	cwd       string
	addFails  bool // hermes mcp add exits 0 but saves nothing
	addsOff   bool // hermes mcp add saves the server switched off
	testFails bool // hermes mcp test can't reach the server
	listFails bool // hermes mcp list exits 1
	stdin     []string
}

func (f *fakeHermes) ops(tty bool, in string) hermesOps {
	return hermesOps{
		cwd: f.cwd,
		lookPath: func(name string) (string, error) {
			if !f.installed || name != "hermes" {
				return "", errors.New("not found")
			}
			return "/usr/bin/hermes", nil
		},
		run: func(_ context.Context, argv []string, stdin string) (hermesOut, int, error) {
			f.ran = append(f.ran, argv)
			f.stdin = append(f.stdin, stdin)
			switch strings.Join(argv[1:3], " ") {
			case "mcp list":
				if f.listFails {
					return hermesOut{stderr: "config.yaml: bad YAML"}, 1, nil
				}
				return hermesOut{stdout: f.mcpList}, 0, nil
			case "config get":
				return hermesOut{stdout: f.adopt}, 0, nil
			case "mcp add":
				if f.addsOff {
					f.mcpList = `[{"name": "afk", "transport": "stdio", "enabled": false}]`
				} else if !f.addFails {
					f.mcpList = `[{"name": "afk", "transport": "stdio", "enabled": true}]`
				}
			case "mcp enable":
				f.mcpList = strings.Replace(f.mcpList, "false", "true", 1)
			case "mcp test":
				if f.testFails {
					return hermesOut{stdout: "  ✗ Connection failed: afk exited"}, 1, nil
				}
			}
			return hermesOut{stdout: "ok"}, 0, nil
		},
		self:  func() (string, error) { return "/opt/afk/bin/afk", nil },
		isTTY: tty,
		in:    strings.NewReader(in),
	}
}

func (f *fakeHermes) changes() []string {
	var out []string
	for _, a := range f.ran {
		if a[1] == "mcp" && (a[2] == "add" || a[2] == "enable") || a[1] == "config" && a[2] == "set" {
			out = append(out, strings.Join(a[1:], " "))
		}
	}
	return out
}

func TestIsHermesCommand(t *testing.T) {
	for argv, want := range map[string]bool{"hermes": true, "hermes status": true, "hermes connect -y": true, "hermes --json": true, "hermes is a messenger god": false, "fix hermes": false} {
		if got := isHermesCommand(strings.Fields(argv)); got != want {
			t.Errorf("%q: %v", argv, got)
		}
	}
}

func TestHermesStatus(t *testing.T) {
	f := &fakeHermes{installed: true, mcpList: "MCP servers:\n  afk   stdio  /opt/afk/bin/afk mcp serve\n", adopt: "null\n"}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"status"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "MCP server: yes") || !strings.Contains(out.String(), "logins: yes") {
		t.Errorf("status:\n%s", out.String())
	}
	g := &fakeHermes{}
	out.Reset()
	hermesRun(g.ops(false, ""), nil, &out, &errb)
	if !strings.Contains(out.String(), "not found") {
		t.Errorf("not installed: %s", out.String())
	}
}

func TestHermesAdopts(t *testing.T) {
	for in, want := range map[string]string{"null": "true", "true": "true", "false": "false", `{"key":"auth.adopt_external_logins","value":false}`: "false", `"false"`: "false", "nonsense": "unknown", "a notice from Hermes\nfalse\n": "false"} {
		got := "unknown"
		if b := hermesAdopts(in); b != nil {
			got = map[bool]string{true: "true", false: "false"}[*b]
		}
		if got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestHermesConnectAsksThenUsesHermesOwnCommands(t *testing.T) {
	f := &fakeHermes{installed: true, mcpList: "No MCP servers configured.\n", adopt: "true", cwd: t.TempDir()}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(true, "n\n"), []string{"connect"}, &out, &errb); code != 1 || len(f.changes()) != 0 {
		t.Fatalf("a no changed things: %d %v", code, f.changes())
	}
	out.Reset()
	if code := hermesRun(f.ops(true, "y\n"), []string{"connect", "--mode", "edits"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	got := f.changes()
	want := []string{"mcp add afk --command /opt/afk/bin/afk --args mcp serve --dir " + f.cwd + " --mode edits", "config set auth.adopt_external_logins false"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("ran %q", got)
	}
}

func TestHermesConnectNeedsYesOutsideATerminal(t *testing.T) {
	f := &fakeHermes{installed: true, mcpList: "", adopt: "true"}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"connect"}, &out, &errb); code != 2 || len(f.changes()) != 0 {
		t.Fatalf("%d %v", code, f.changes())
	}
	if code := hermesRun(f.ops(false, ""), []string{"connect", "-y", "--keep-logins", "--mode", "answer"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	if got := f.changes(); len(got) != 1 || got[0] != "mcp add afk --command /opt/afk/bin/afk --args mcp serve --mode answer" {
		t.Errorf("ran %q", got)
	}
}

func TestHermesConnectSaysWhenHermesSavedNothing(t *testing.T) {
	f := &fakeHermes{installed: true, adopt: "false", addFails: true, cwd: t.TempDir()}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"connect", "-y"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "didn't save") {
		t.Errorf("%d %s", code, errb.String())
	}
}

func TestHermesConnectAnswersTheToolPromptAndChecksHermesReachesAFK(t *testing.T) {
	f := &fakeHermes{installed: true, adopt: "false", cwd: t.TempDir()}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"connect", "-y"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	var add, test bool
	for i, a := range f.ran {
		switch strings.Join(a[1:3], " ") {
		case "mcp add":
			add = f.stdin[i] == "y\n"
		case "mcp test":
			test = true
		}
	}
	if !add || !test {
		t.Errorf("add answered y: %v, tested: %v (%v)", add, test, f.ran)
	}
	g := &fakeHermes{installed: true, adopt: "false", testFails: true, cwd: t.TempDir()}
	errb.Reset()
	if code := hermesRun(g.ops(false, ""), []string{"connect", "-y"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "can't reach it") || !strings.Contains(errb.String(), "Connection failed") {
		t.Errorf("%d %s", code, errb.String())
	}
}

func TestHermesConnectWithNothingToDo(t *testing.T) {
	f := &fakeHermes{installed: true, mcpList: "afk: stdio\n", adopt: "false", cwd: t.TempDir()}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"connect"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Nothing to do") {
		t.Errorf("%d %s", code, out.String())
	}
	if code := hermesRun(f.ops(false, ""), []string{"connect", "--mode", "sideways"}, &out, &errb); code != 2 {
		t.Errorf("a bad mode: %d", code)
	}
}

func TestHermesListsAFK(t *testing.T) {
	for in, want := range map[string][2]bool{
		`[{"name": "afk", "enabled": true}]`:                                  {true, false},
		`[{"name": "afk", "enabled": false}]`:                                 {true, true},
		`[{"name": "afk2", "enabled": true}, {"name": "x", "target": "afk"}]`: {false, false},
		`[]`:                        {false, false},
		"  afk   stdio  /bin/afk\n": {true, false},
		"  afk2  stdio  /bin/afk\n": {false, false},
	} {
		if found, off := hermesListsAFK(in); found != want[0] || off != want[1] {
			t.Errorf("%q: %v %v", in, found, off)
		}
	}
}

func TestHermesConnectSwitchesOnADisabledServerAndTestsIt(t *testing.T) {
	f := &fakeHermes{installed: true, mcpList: `[{"name": "afk", "enabled": false}]`, adopt: "false", cwd: t.TempDir()}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"status"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "switched off") {
		t.Errorf("status: %d %s", code, out.String())
	}
	out.Reset()
	if code := hermesRun(f.ops(false, ""), []string{"connect", "-y", "--mode", "edits"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	if got := strings.Join(f.changes(), "|"); got != "mcp enable afk" {
		t.Errorf("changes: %s", got)
	}
	if !strings.Contains(out.String(), "apply only to a new one") {
		t.Errorf("didn't say --mode was not applied:\n%s", out.String())
	}
}

func TestHermesConnectStopsWhenTheListFails(t *testing.T) {
	f := &fakeHermes{installed: true, listFails: true, adopt: "false", cwd: t.TempDir()}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"connect", "-y"}, &out, &errb); code != 1 || len(f.changes()) != 0 || !strings.Contains(errb.String(), "bad YAML") {
		t.Errorf("%d %v %s", code, f.changes(), errb.String())
	}
}

func TestHermesConnectWithNothingToDoStillTestsTheServer(t *testing.T) {
	f := &fakeHermes{installed: true, mcpList: `[{"name": "afk", "enabled": true}]`, adopt: "false", testFails: true, cwd: t.TempDir()}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"connect"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "can't reach it") {
		t.Errorf("%d %s", code, errb.String())
	}
}

func TestHermesConnectRefusesTheRootUnasked(t *testing.T) {
	root := string(filepath.Separator)
	if v := filepath.VolumeName(os.TempDir()); v != "" {
		root = v + root
	}
	f := &fakeHermes{installed: true, adopt: "false", cwd: root}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"connect", "-y"}, &out, &errb); code != 2 || len(f.ran) != 0 || !strings.Contains(errb.String(), "root of the disk") {
		t.Errorf("%d %v %s", code, f.ran, errb.String())
	}
	errb.Reset()
	if code := hermesRun(f.ops(false, ""), []string{"connect", "-y", "--mode", "answer"}, &out, &errb); code != 0 {
		t.Errorf("--mode answer at the root: %d %s", code, errb.String())
	}
}

func TestHermesConnectKeptLoginsAreNotCalledOff(t *testing.T) {
	f := &fakeHermes{installed: true, mcpList: `[{"name": "afk", "enabled": true}]`, adopt: "true", cwd: t.TempDir()}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"connect", "--keep-logins"}, &out, &errb); code != 0 || strings.Contains(out.String(), "leaves your CLIs' logins alone") {
		t.Errorf("%d %s", code, out.String())
	}
}

func TestHermesConnectSaysWhenItCantCheckTheSave(t *testing.T) {
	f := &fakeHermes{installed: true, mcpList: "[]", adopt: "false", cwd: t.TempDir()}
	ops := f.ops(false, "")
	run := ops.run
	ops.run = func(ctx context.Context, argv []string, stdin string) (hermesOut, int, error) {
		if argv[2] == "add" {
			f.listFails = true
		}
		return run(ctx, argv, stdin)
	}
	var out, errb bytes.Buffer
	if code := hermesRun(ops, []string{"connect", "-y"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "can't check") || strings.Contains(errb.String(), "didn't save") {
		t.Errorf("%d %s", code, errb.String())
	}
}

func TestHermesConnectSwitchesOnAServerSavedOff(t *testing.T) {
	f := &fakeHermes{installed: true, adopt: "false", addsOff: true, cwd: t.TempDir()}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"connect", "-y"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	got := f.changes()
	if len(got) != 2 || got[1] != "mcp enable afk" || !strings.Contains(f.mcpList, "true") {
		t.Errorf("changes %v, list %s", got, f.mcpList)
	}
}

func TestHermesConnectRefusesAFolderWithAnswerMode(t *testing.T) {
	f := &fakeHermes{installed: true, adopt: "false", cwd: t.TempDir()}
	var out, errb bytes.Buffer
	if code := hermesRun(f.ops(false, ""), []string{"connect", "-y", "--dir", t.TempDir(), "--mode", "answer"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "leave out --dir") || len(f.changes()) != 0 {
		t.Errorf("%d %s %v", code, errb.String(), f.changes())
	}
}
