package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

const mindPNG = "\x89PNG\r\n\x1a\nrest"

// mindRig is a link to fake CLIs, with whom it said gets the pictures.
type mindRig struct {
	*pilotMind
	t      *testing.T
	c      *core.Core
	log    *alertHookLog
	shown  []pilotSight
	refuse bool
}

// claude is the fake's loop body, run for each message it is sent. It has
// $n, the message's number, and say, piece and fail to answer with.
func newMindRig(t *testing.T, claude, codex string) *mindRig {
	t.Helper()
	_, c := newStubCore(t)
	t.Setenv("TMPDIR", t.TempDir())
	c.NoTerminal, c.Headless = true, nil
	c.CodexLogin = func(context.Context) string { return "chatgpt" }
	c.Installed = func(h string) bool { return h == "claude" && claude != "" || h == "codex" && codex != "" }
	g := &mindRig{t: t, c: c, log: &alertHookLog{}}
	c.Hooks = g.log
	for name, body := range map[string]string{"codex": codex, "claude": `case "$*" in *stream-json*) echo $$ >>"$0.starts"; echo "$*" >"$0.args" ;; esac; n=0
piece() { printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"'"$1"'"}}}'; }
end() { printf '%s\n' '{"type":"result","is_error":false,"result":"'"$1"'"}'; }
fail() { printf '%s\n' '{"type":"result","is_error":true,"result":"'"$1"'"}'; }
while read -r line; do n=$((n+1)); printf '%s\n' "$line" >>"$0.in"
` + claude + "\ndone\n"} {
		path := filepath.Join(c.Home, "bin", name)
		version, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\nif [ \"$1\" = --version ]; then\n" + string(version) + "\nexit 0\nfi\n" + body
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	g.pilotMind = newPilotMind(ctx, c, "THE RULES", false, func(_ context.Context, s pilotSight) error {
		if g.shown = append(g.shown, s); g.refuse {
			return errors.New("refused")
		}
		return nil
	})
	t.Cleanup(g.Close)
	return g
}

// lines are those of a file a fake CLI wrote beside itself.
func (g *mindRig) lines(name string) []string {
	b, _ := os.ReadFile(filepath.Join(g.c.Home, "bin", name))
	return pilotLines(string(b))
}

func (g *mindRig) next(goal string, results ...string) (got []string, err error) {
	err = g.Next(g.t.Context(), pilotTurn{goal, pilotFrame{[]byte(mindPNG), 640, 480}, results}, func(s string) { got = append(got, s) })
	return got, err
}

func (g *mindRig) want(goal string, want ...string) {
	g.t.Helper()
	if got, err := g.next(goal); err != nil || !slices.Equal(got, want) {
		g.t.Fatalf("%q %v, want %q", got, err, want)
	}
}

func TestPilotMindStaysOpen(t *testing.T) {
	// The first turn can't end until its first line has been acted on.
	g := newMindRig(t, `case $n in
1) piece 'click 1'; piece ' 2\nsay \"o'; while [ ! -f "$0.go" ]; do sleep 0.01; done; piece 'k\"'; end 'click 1 2\nsay \"ok\"' ;;
*) end 'wait 5\n\ndone \"all\"' ;; esac`, "")
	// Guessed from its words, this goal would be a security review.
	const goal = "Review the private security settings"
	var got []string
	err := g.Next(t.Context(), pilotTurn{Goal: goal, Frame: pilotFrame{[]byte(mindPNG), 640, 480}}, func(s string) {
		if got = append(got, s); s == "click 1 2" {
			os.WriteFile(filepath.Join(g.c.Home, "bin", "claude.go"), nil, 0o600)
		}
	})
	if err != nil || !slices.Equal(got, []string{"click 1 2", `say "ok"`}) {
		t.Fatal(got, err)
	}
	if got, err := g.next(goal, "clicked\nfine"); err != nil || !slices.Equal(got, []string{"wait 5", `done "all"`}) {
		t.Fatal(got, err)
	}
	// Claude Code is given its pictures on stdin, so none is on disk.
	filepath.WalkDir(os.Getenv("TMPDIR"), func(p string, d os.DirEntry, _ error) error {
		if b, _ := os.ReadFile(p); strings.Contains(string(b), "PNG") {
			t.Error("a picture was written to", p)
		}
		return nil
	})
	g.Close()
	if _, err := g.next(goal); !errors.Is(err, context.Canceled) {
		t.Error("a closed link took a turn", err)
	}
	in := g.lines("claude.in")
	if len(g.lines("claude.starts")) != 1 || len(in) != 2 || !strings.Contains(in[0], "THE RULES") || strings.Contains(in[1], "THE RULES") ||
		!strings.Contains(in[0], goal) || !strings.Contains(in[0], "640 by 480") || !strings.Contains(in[1], "clicked fine") || strings.Count(strings.Join(in, ""), `"image/png"`) != 2 {
		t.Error(g.lines("claude.starts"), in)
	}
	if args := strings.Join(g.lines("claude.args"), " "); !strings.Contains(args, "--effort low") || strings.Contains(args, goal) {
		t.Error(args)
	}
	if len(g.shown) != 1 || g.shown[0].Harness != "claude" || g.shown[0].Model == "" || g.shown[0].Place != "Anthropic" || g.shown[0].Cost != "Plan" || g.shown[0].Why != "" {
		t.Error(g.shown)
	}
	records := runrec.Load(runrec.DirFor(g.c.Home, g.c.Getenv), time.Time{})
	if len(records) != 1 || records[0].Where != "pilot" || records[0].Exit != 0 || records[0].Route.TaskClass != "coding_standard" {
		t.Error(records)
	}
	data, _ := json.Marshal([]any{records, g.log.evs})
	for _, private := range []string{"private", "RULES", "click", "clicked"} {
		if strings.Contains(string(data), private) {
			t.Error("a hook or record holds", private)
		}
	}
	if left, _ := os.ReadDir(os.Getenv("TMPDIR")); len(left) != 0 {
		t.Error("left behind", left)
	}
}

func TestPilotMindCancel(t *testing.T) {
	g := newMindRig(t, `[ -f "$0.calm" ] && { end 'done \"b\"'; continue; }
[ $n = 1 ] && { end 'click 1 1'; continue; }
piece 'click 2 2\nclick 3 3\n'; sleep 30; end late`, "")
	g.want("go", "click 1 1")
	ctx, cancel := context.WithCancel(t.Context())
	var got []string
	var at time.Time
	err := g.Next(ctx, pilotTurn{Goal: "go", Frame: pilotFrame{PNG: []byte(mindPNG)}, Results: []string{"hit"}}, func(s string) {
		got = append(got, s)
		at = time.Now()
		cancel()
	})
	if took := time.Since(at); !errors.Is(err, context.Canceled) || took > time.Second || !slices.Equal(got, []string{"click 2 2"}) {
		t.Fatal(got, err, took)
	}
	os.WriteFile(filepath.Join(g.c.Home, "bin", "claude.calm"), nil, 0o600)
	g.want("go", `done "b"`)
	in, starts := g.lines("claude.in"), g.lines("claude.starts")
	if len(got) != 1 || len(starts) != 2 || len(in) != 3 || !strings.Contains(in[2], `THE RULES\n\nEarlier in this task, oldest first:\nyou: click 1 1\nresult: hit\nyou: click 2 2\n`) {
		t.Error(got, starts, in)
	}
	if len(g.shown) != 1 {
		t.Error("the same place was shown again", g.shown)
	}
}

const mindCodex = `echo $$ >>"$0.starts"
for a; do case "$a" in -i=*) pic=${a#-i=} ;; esac; [ "$last" = -i ] && pic=$a; last=$a; done
cat "$pic" >>"$0.pics"; echo "$pic" >>"$0.path"; echo "$last" >>"$0.in"
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"say \"hi\"\ndone \"c\""}}'; echo '{"type":"turn.completed"}'`

func TestPilotMindChangesRoute(t *testing.T) {
	g := newMindRig(t, `fail '429 rate limit exceeded'; read -r line; exit 1`, mindCodex)
	approve := g.approve
	g.approve = func(ctx context.Context, s pilotSight) error {
		if s.Harness == "codex" && len(g.lines("codex.starts")) != 0 {
			t.Error("shown after a picture was sent")
		}
		g.refuse = s.Harness == "codex" && len(g.shown) < 2
		return approve(ctx, s)
	}
	if got, err := g.next("go"); err == nil || !strings.Contains(err.Error(), "refused") || len(got) != 0 || len(g.lines("codex.starts")) != 0 {
		t.Fatal("refused", got, err, g.shown)
	}
	g.want("go", `say "hi"`, `done "c"`)
	g.want("go", `say "hi"`, `done "c"`)
	if len(g.shown) != 3 || g.shown[0].Place != "Anthropic" || g.shown[2].Place != "OpenAI" || !strings.Contains(g.shown[2].Why, "429") {
		t.Error(g.shown)
	}
	if len(g.lines("claude.starts")) != 1 || len(g.lines("codex.starts")) != 2 || strings.Count(strings.Join(g.lines("codex.in"), "\n"), "THE RULES") != 2 || strings.Count(strings.Join(g.lines("codex.pics"), "\n"), "PNG") != 2 {
		t.Error(g.lines("claude.starts"), g.lines("codex.in"), g.lines("codex.pics"))
	}
	for _, p := range g.lines("codex.path") {
		if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
			t.Error("the picture's folder stayed", p, err)
		}
	}
}

func TestPilotMindFailures(t *testing.T) {
	t.Run("after a line", func(t *testing.T) {
		g := newMindRig(t, `[ -f "$0.failed" ] && { end 'done \"d\"'; continue; }
touch "$0.failed"; piece 'click 9 9\nhalf'; fail broken`, "")
		if got, err := g.next("go"); err == nil || !slices.Equal(got, []string{"click 9 9"}) || len(g.lines("claude.in")) != 1 {
			t.Fatal("replayed", got, err)
		}
		g.want("go", `done "d"`)
	})
	t.Run("before any", func(t *testing.T) {
		g := newMindRig(t, `[ -f "$0.failed" ] && { end 'done \"d\"'; continue; }
touch "$0.failed"; exit 3`, "")
		g.want("go", `done "d"`)
		if len(g.lines("claude.starts")) != 2 || len(g.shown) != 1 {
			t.Error(g.lines("claude.starts"), g.shown)
		}
	})
	// The core reports the answer before as this run's.
	t.Run("quits quietly", func(t *testing.T) {
		g := newMindRig(t, `[ $n = 2 ] && exit 0; end "wait $n$(wc -l <"$0.starts")"`, "")
		g.want("go", "wait 11")
		g.want("go", "wait 12")
	})
	// A plan that runs out in an open run is an error, and is left out.
	t.Run("limit", func(t *testing.T) {
		g := newMindRig(t, `[ $n = 1 ] && { end 'wait 1'; continue; }; fail '429 rate limit exceeded'; read -r line; exit 1`, "")
		g.want("go", "wait 1")
		if got, err := g.next("go"); err == nil || len(got) != 0 || !strings.Contains(err.Error(), "429") || len(g.lines("claude.starts")) != 1 {
			t.Fatal(got, err)
		}
	})
	t.Run("always", func(t *testing.T) {
		g := newMindRig(t, `fail broken`, "")
		if got, err := g.next("go"); err == nil || len(got) != 0 || len(g.lines("claude.starts")) != 2 {
			t.Fatal(got, err, g.lines("claude.starts"))
		}
	})
	t.Run("metered", func(t *testing.T) {
		g := newMindRig(t, `end x`, "")
		env := g.c.Getenv
		g.c.Getenv = func(k string) string {
			if k == "ANTHROPIC_API_KEY" || k == "AFK_ROUTER_ALLOW_METERED_API" {
				return "1"
			}
			return env(k)
		}
		if _, err := g.next("go"); err == nil || len(g.shown) != 0 || len(g.lines("claude.starts")) != 0 {
			t.Fatal(err, g.shown)
		}
	})
	t.Run("no picture", func(t *testing.T) {
		g := newMindRig(t, `end x`, "")
		if err := g.Next(t.Context(), pilotTurn{Goal: "go"}, nil); err == nil || len(g.lines("claude.starts")) != 0 {
			t.Fatal(err)
		}
	})
}

// A local model that takes pictures serves a task whose words alone would
// have left it out, and a long task moves to a new process.
func TestPilotMindLocal(t *testing.T) {
	engine := stubLocalEndpoint()
	defer engine.Close()
	plain := engine.Config.Handler
	engine.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/show" {
			io.WriteString(w, `{"capabilities":["completion","tools","vision"]}`)
			return
		}
		plain.ServeHTTP(w, r)
	})
	g := newMindRig(t, `end 'wait 1'`, "")
	os.MkdirAll(filepath.Join(g.c.Home, ".config", "afk"), 0o700)
	setConfig(t, g.c.Home, "[local]\nengines=\"off\"\nurls=[\""+engine.URL+"\"]\n")
	g.c.Live, g.local = true, true
	for range pilotOpenTurns + 1 {
		g.want("Review my calendar", "wait 1")
	}
	if len(g.shown) != 1 || g.shown[0].Place != "This computer" || g.shown[0].Model != "local-test" || g.shown[0].Cost != "Local" {
		t.Error(g.shown)
	}
	if in := g.lines("claude.in"); len(g.lines("claude.starts")) != 2 || !strings.Contains(in[len(in)-1], "THE RULES") {
		t.Error(g.lines("claude.starts"))
	}
}

// Files in testdata are what Claude Code 2.1.358 and Codex 0.180.0 printed
// when a local stand-in server gave these answers, with the ids, folders
// and usage taken out. Every answer that was cut meant "click 640 480".
func TestPilotMindRealOutput(t *testing.T) {
	for _, tc := range []struct {
		name  string
		want  []string
		wrong error
	}{
		{"drop", []string{"click 1 1"}, errPilotRestarted},
		{"overload", []string{"click 1 1"}, errPilotRestarted},
		{"ended_early", []string{"click 1 1"}, errPilotCut},
		// Two blocks can meet inside a line. Together they are the answer.
		{"blocks", []string{"click 1 1", "click 2 2click 3 3", `done "x"`}, nil},
		{"split", []string{`say "a"`, "click 640 480"}, nil},
		{"thinking_drop", []string{"click 1 1", "click 640 480"}, nil},
		{"thinking_between", []string{"click 1 1", "click 640 480"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newMindRig(t, mindPrints(t, tc.name), "")
			got, err := g.next("go")
			if !errors.Is(err, tc.wrong) || !slices.Equal(got, tc.want) {
				t.Fatalf("%q %v, want %q %v", got, err, tc.want, tc.wrong)
			}
			if tc.wrong == nil {
				g.want("go", tc.want...)
			}
			if n := len(g.lines("claude.starts")); n != 1 {
				t.Error("started", n)
			}
		})
	}
	// The same answer, changed by sed.
	between := mindPrints(t, "thinking_between")
	for _, tc := range []struct {
		name, change string
		want         []string
		wrong        error
	}{
		{"ended early", `s/640 480/640 48/; s/"end_turn"/null/`, []string{"click 1 1"}, errPilotCut},
		{"cut, unlike the result", `/stream_event/s/640 480/640 48/`, []string{"click 1 1"}, errPilotCut},
		{"spaced unlike the result", `/stream_event/s/640 480/64 0480/`, []string{"click 1 1"}, errPilotCut},
		{"thinking inside a line", `s/k 1 1.n"/k 1 1"/; s/1 1.n.n/1 1\\n/`, nil, errPilotCut},
		{"null abandoned", `s/"event":/"abandoned_blocks":null,&/`, []string{"click 1 1", "click 640 480"}, nil},
	} {
		g := newMindRig(t, strings.Replace(between, "cat", "sed '"+tc.change+"'", 1), "")
		if got, err := g.next("go"); !errors.Is(err, tc.wrong) || !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q %v, want %q %v", tc.name, got, err, tc.want, tc.wrong)
		}
	}
	// A cut message and a new one, and an answer in two messages.
	for _, name := range []string{"codex_drop", "codex_two"} {
		g := newMindRig(t, "", mindPrints(t, name))
		if got, err := g.next("go"); err == nil || len(got) != 0 || name == "codex_two" && !strings.Contains(err.Error(), "more than one") {
			t.Error(name, got, err)
		}
	}
	// With no line given out, a broken answer is asked for again.
	g := newMindRig(t, `[ -f "$0.failed" ] && { end 'click 640 480'; continue; }
touch "$0.failed"; start='{"type":"stream_event","event":{"type":"message_start"}}'
echo "$start"; piece 'click 640 48'; echo "$start"; piece 'click 640 480\n'; end 'click 640 480\n'`, "")
	g.want("go", "click 640 480")
	if len(g.lines("claude.starts")) != 2 {
		t.Error(g.lines("claude.starts"))
	}
}

func mindPrints(t *testing.T, name string) string {
	file, err := filepath.Abs("testdata/pilot_mind/" + name + ".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	return "cat '" + file + "'"
}

func TestPilotMindIgnoresLateOutput(t *testing.T) {
	g := newMindRig(t, `echo '{"type":"system","subtype":"init"}'
end "click $n $n"; sleep 0.1; [ $n = 1 ] && { piece 'click 66 66\n'; sleep 0.1; }`, "")
	g.want("go", "click 1 1") // the next is sent before the late line comes
	g.want("go", "click 2 2")
}
