package assist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
)

// engine is a fake OpenAI-format engine that answers with reply, and
// reports usage unless noUsage.
type engine struct {
	models  []string
	reply   string
	noUsage bool
	auth    string
	calls   int
}

func (e *engine) server(t *testing.T) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			var data []map[string]string
			for _, m := range e.models {
				data = append(data, map[string]string{"id": m})
			}
			json.NewEncoder(w).Encode(map[string]any{"data": data})
		case "/v1/chat/completions":
			e.calls++
			e.auth = r.Header.Get("Authorization")
			var body struct {
				Model    string `json:"model"`
				Messages []struct{ Role, Content string }
			}
			json.NewDecoder(r.Body).Decode(&body)
			out := map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": e.reply}}}}
			if !e.noUsage {
				out["usage"] = map[string]int{"prompt_tokens": 100, "completion_tokens": 50}
			}
			json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func deps(t *testing.T, a config.AssistSettings) Deps {
	return Deps{Settings: a, State: t.TempDir(), Getenv: func(string) string { return "" },
		Now: func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }}
}

func TestSourcesAndOff(t *testing.T) {
	d := deps(t, config.AssistSettings{Fast: "off", Reasoning: "off"})
	if _, err := Ask(context.Background(), d, Request{Slot: Fast, Prompt: "x"}); !errors.Is(err, ErrOff) {
		t.Errorf("%v", err)
	}
	if _, err := SourceFor(config.AssistSettings{Fast: "plan:claude"}, Fast); err == nil || !strings.Contains(err.Error(), "reasoning slot") {
		t.Errorf("a plan in the fast slot: %v", err)
	}
	s, err := SourceFor(config.AssistSettings{Reasoning: "gateway:home", ReasoningModel: "m"}, Reasoning)
	if err != nil || s.Kind != "gateway" || s.Name != "home" || s.Model != "m" || s.String() != "gateway:home" {
		t.Errorf("%+v %v", s, err)
	}
	if w := (Source{Kind: "local"}).Where(nil); !strings.Contains(w, "stays here") {
		t.Error(w)
	}
	if w := (Source{Kind: "gateway", Name: "home"}).Where(map[string]config.Gateway{"home": {URL: "https://gw.example/v1"}}); !strings.Contains(w, "gw.example") || strings.Contains(w, "/v1") {
		t.Error(w)
	}
}

func TestLocalEngine(t *testing.T) {
	e := &engine{models: []string{"qwen3"}, reply: "short"}
	other := &engine{models: []string{"llama"}}
	d := deps(t, config.AssistSettings{Fast: "local", FastModel: "qwen3", Reasoning: "off"})
	d.LocalURLs = []string{other.server(t).URL, e.server(t).URL}
	a, err := Ask(context.Background(), d, Request{Slot: Fast, Prompt: "hi"})
	if err != nil || a.Text != "short" || !strings.Contains(a.By, "qwen3 on this machine") || a.Tokens == nil || a.Tokens.Output != 50 {
		t.Fatalf("%+v %v", a, err)
	}
	if other.calls != 0 {
		t.Error("asked an engine without the model")
	}
	d.Settings.FastModel = "missing"
	if _, err := Ask(context.Background(), d, Request{Slot: Fast, Prompt: "hi"}); err == nil || !strings.Contains(err.Error(), "no engine on this machine lists") {
		t.Errorf("%v", err)
	}
	d.Settings.FastModel = ""
	if _, err := Ask(context.Background(), d, Request{Slot: Fast, Prompt: "hi"}); err == nil || !strings.Contains(err.Error(), "fast_model") {
		t.Errorf("%v", err)
	}
	d.Settings.FastModel, d.LocalURLs = "qwen3", nil
	if _, err := Ask(context.Background(), d, Request{Slot: Fast, Prompt: "hi"}); err == nil || !strings.Contains(err.Error(), "local engines are off") {
		t.Errorf("%v", err)
	}
}

func TestFreeGatewaySendsItsKey(t *testing.T) {
	e := &engine{reply: "ok"}
	d := deps(t, config.AssistSettings{Fast: "off", Reasoning: "gateway:home", ReasoningModel: "big"})
	d.Gateways = map[string]config.Gateway{"home": {URL: e.server(t).URL, Cost: "free", Key: "env:HOME_GW"}}
	if _, err := Ask(context.Background(), d, Request{Slot: Reasoning, Prompt: "hi"}); err == nil || !strings.Contains(err.Error(), "$HOME_GW") {
		t.Errorf("no key: %v", err)
	}
	d.Getenv = func(k string) string {
		if k == "HOME_GW" {
			return "s3cret"
		}
		return ""
	}
	a, err := Ask(context.Background(), d, Request{Slot: Reasoning, Prompt: "hi"})
	if err != nil || a.Text != "ok" || e.auth != "Bearer s3cret" || !strings.Contains(a.By, "through gateway home") {
		t.Fatalf("%+v %v %q", a, err, e.auth)
	}
	if _, err := os.Stat(MeterFile(d.State)); err == nil {
		t.Error("a free gateway was counted")
	}
	d.Gateways["home"] = config.Gateway{URL: d.Gateways["home"].URL, Cost: "free", Formats: []string{"anthropic-messages"}}
	if _, err := Ask(context.Background(), d, Request{Slot: Reasoning, Prompt: "hi"}); err == nil || !strings.Contains(err.Error(), "openai-chat") {
		t.Errorf("%v", err)
	}
}

// A gateway key can come from any secret reference, not only env:. The
// file and the command are read before the call, and a lookup that waits
// doesn't eat the slot's few seconds.
func TestGatewayKeyFromFileAndCommand(t *testing.T) {
	e := &engine{reply: "ok"}
	d := deps(t, config.AssistSettings{Fast: "gateway:home", FastModel: "small", Reasoning: "off"})
	home := t.TempDir()
	d.Home = home
	if err := os.WriteFile(filepath.Join(home, "gw.key"), []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	url := e.server(t).URL
	d.Gateways = map[string]config.Gateway{"home": {URL: url, Cost: "free", Key: "file:~/gw.key"}}
	if a, err := Ask(context.Background(), d, Request{Slot: Fast, Prompt: "hi"}); err != nil || a.Text != "ok" || e.auth != "Bearer from-file" {
		t.Fatalf("file: %+v %v %q", a, err, e.auth)
	}
	var ran []string
	d.RunSecret = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		ran = append([]string{name}, args...)
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < 10*FastTimeout {
			t.Errorf("the lookup got only %v, the slot's own time", time.Until(dl))
		}
		return []byte("from-op\n"), nil
	}
	d.Gateways["home"] = config.Gateway{URL: url, Cost: "free", Key: "op://vault/item/credential"}
	if a, err := Ask(context.Background(), d, Request{Slot: Fast, Prompt: "hi"}); err != nil || a.Text != "ok" || e.auth != "Bearer from-op" {
		t.Fatalf("op: %+v %v %q", a, err, e.auth)
	}
	if strings.Join(ran, " ") != "op read --no-newline op://vault/item/credential" {
		t.Errorf("ran %q", ran)
	}
	d.RunSecret = func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("op exited with status 1")
	}
	_, err := Ask(context.Background(), d, Request{Slot: Fast, Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "couldn't read its key") || !strings.Contains(err.Error(), "op://vault/item/credential") {
		t.Errorf("failed lookup: %v", err)
	}
	// A metered gateway that assist may not use is refused before its
	// key is looked up.
	d.RunSecret = func(context.Context, string, ...string) ([]byte, error) {
		t.Error("looked up the key of a call that was going to be refused")
		return nil, errors.New("no")
	}
	d.Gateways["home"] = config.Gateway{URL: url, Key: "op://vault/item/credential"}
	if _, err := Ask(context.Background(), d, Request{Slot: Fast, Prompt: "hi"}); err == nil || !strings.Contains(err.Error(), "allow_metered is off") {
		t.Errorf("metered: %v", err)
	}
}

func TestMeteredGatewayKeepsItsCap(t *testing.T) {
	e := &engine{reply: "ok"}
	d := deps(t, config.AssistSettings{Fast: "off", Reasoning: "gateway:paid", ReasoningModel: "big"})
	d.Gateways = map[string]config.Gateway{"paid": {URL: e.server(t).URL}} // cost not said: metered
	ask := func() error {
		_, err := Ask(context.Background(), d, Request{Slot: Reasoning, Prompt: "hi"})
		return err
	}
	if err := ask(); err == nil || !strings.Contains(err.Error(), "allow_metered is off") {
		t.Errorf("%v", err)
	}
	d.Settings.AllowMetered = true
	if err := ask(); err == nil || !strings.Contains(err.Error(), "monthly_tokens is 0") {
		t.Errorf("%v", err)
	}
	if e.calls != 0 {
		t.Fatal("asked before the switch and the cap")
	}
	d.Settings.MonthlyTokens = 200
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	if m := ReadMeter(d.State, d.Now()); m.Tokens != 150 {
		t.Errorf("%+v", m)
	}
	if err := ask(); err != nil { // 150 < 200: one more
		t.Fatal(err)
	}
	if err := ask(); err == nil || !strings.Contains(err.Error(), "used its 200") || !strings.Contains(err.Error(), "January 2027") {
		t.Errorf("%v", err)
	}
	// A new month starts again.
	d.Now = func() time.Time { return time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC) }
	e.noUsage = true
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	if err := ask(); err == nil || !strings.Contains(err.Error(), "without its usage") {
		t.Errorf("%v", err)
	}
}

func TestPlanIsReasoningOnlyAndLabelled(t *testing.T) {
	d := deps(t, config.AssistSettings{Fast: "off", Reasoning: "plan:claude"})
	var got string
	d.Plan = func(_ context.Context, cli, model, job, prompt string) (string, string, string, error) {
		got = cli + "|" + model + "|" + job + "|" + prompt
		return "done", "sonnet", "r-1", nil
	}
	a, err := Ask(context.Background(), d, Request{Slot: Reasoning, Job: "shorten", System: "sys", Prompt: "p"})
	if err != nil || a.Text != "done" || a.Run != "r-1" || a.By != "claude sonnet on your plan (run r-1)" {
		t.Fatalf("%+v %v", a, err)
	}
	if got != "claude||shorten|sys\n\np" {
		t.Error(got)
	}
}

func TestShortenChecksAndApplies(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "CLAUDE.md")
	old := "# Rules\n\nAlways run the tests before you commit, every single time, no exceptions.\nUse gofmt.\nUse gofmt.\n"
	os.WriteFile(p, []byte(old), 0o644)
	e := &engine{models: []string{"m"}}
	d := deps(t, config.AssistSettings{Fast: "off", Reasoning: "local", ReasoningModel: "m"})
	d.LocalURLs = []string{e.server(t).URL}

	e.reply = old + "more\n"
	if _, err := Shorten(context.Background(), d, p); err == nil || !strings.Contains(err.Error(), "no shorter") {
		t.Errorf("%v", err)
	}
	e.reply = "x"
	if _, err := Shorten(context.Background(), d, p); err == nil || !strings.Contains(err.Error(), "fifth") {
		t.Errorf("%v", err)
	}
	e.reply = "```markdown\n# Rules\n\nRun the tests before every commit.\nUse gofmt.\n```"
	pr, err := Shorten(context.Background(), d, p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pr.Text(), "```") || pr.After.Bytes >= pr.Before.Bytes || pr.Before.Lines != 5 || !strings.Contains(pr.Diff, "+ Run the tests before every commit.") || !strings.Contains(pr.Diff, "- Use gofmt.") {
		t.Fatalf("%+v\n%s", pr, pr.Diff)
	}
	state := t.TempDir()
	// Changed since: nothing is written.
	os.WriteFile(p, []byte(old+"\n"), 0o644)
	if _, err := Apply(pr, state, d.Now()); err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Errorf("%v", err)
	}
	os.WriteFile(p, []byte(old), 0o644)
	backup, err := Apply(pr, state, d.Now())
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(backup); string(b) != old {
		t.Error("backup")
	}
	if b, _ := os.ReadFile(p); string(b) != pr.Text() {
		t.Errorf("%q", b)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", fi.Mode())
	}
}

func TestUnfenceLeavesInnerBlocks(t *testing.T) {
	in := "```\na\n```\ntext\n```\nb\n```"
	if unfence(in) != in {
		t.Error("took a fence off a file with its own blocks")
	}
	if unfence("plain") != "plain" {
		t.Error("plain")
	}
}

func TestDiffShowsContext(t *testing.T) {
	a := "1\n2\n3\n4\n5\n6\n7\n8\n9\n"
	b := "1\n2\n3\n4\nfive\n6\n7\n8\n9\n"
	d := Diff(a, b)
	want := "  ...\n  3\n  4\n- 5\n+ five\n  6\n  7\n"
	if d != want {
		t.Errorf("%q", d)
	}
	if d := Diff("a\nb\nc\nd\ne\nf\ng\nh\n", "X\nb\nc\nd\ne\nf\ng\nY\n"); !strings.Contains(d, "  ...\n") {
		t.Errorf("%q", d)
	}
}

func TestDiffOfTheLastLine(t *testing.T) {
	if d := Diff("a\nb\n", "a\nc\n"); d != "  a\n- b\n+ c\n" {
		t.Errorf("%q", d)
	}
}

func TestAMeteredAnswerWithoutUsageIsCounted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"choices":[]}`))
	}))
	t.Cleanup(srv.Close)
	d := deps(t, config.AssistSettings{Fast: "off", Reasoning: "gateway:paid", ReasoningModel: "m", AllowMetered: true, MonthlyTokens: 1000})
	d.Gateways = map[string]config.Gateway{"paid": {URL: srv.URL}}
	if _, err := Ask(context.Background(), d, Request{Slot: Reasoning, Prompt: "hi"}); err == nil {
		t.Fatal("a bad answer was taken")
	}
	if m := ReadMeter(d.State, d.Now()); m.Unreported != 1 {
		t.Errorf("%+v", m)
	}
	// A gateway that can't be reached sent nothing and charged nothing.
	d2 := deps(t, d.Settings)
	d2.Gateways = map[string]config.Gateway{"paid": {URL: "http://127.0.0.1:1"}}
	Ask(context.Background(), d2, Request{Slot: Reasoning, Prompt: "hi"})
	if m := ReadMeter(d2.State, d2.Now()); m.Unreported != 0 || m.Tokens != 0 {
		t.Errorf("counted a call that never went out: %+v", m)
	}
}

func TestAMeterAFKCantReadStopsMeteredAssist(t *testing.T) {
	state := t.TempDir()
	os.MkdirAll(filepath.Dir(MeterFile(state)), 0o700)
	os.WriteFile(MeterFile(state), []byte("{garbage"), 0o600)
	if m := ReadMeter(state, time.Now()); m.Unreported == 0 {
		t.Errorf("%+v", m)
	}
}

func TestShortenKeepsWindowsLineEnds(t *testing.T) {
	p := filepath.Join(t.TempDir(), "AGENTS.md")
	old := "# Rules\r\n\r\nAlways run every one of the tests before you commit anything.\r\nUse gofmt.\r\n"
	os.WriteFile(p, []byte(old), 0o644)
	e := &engine{models: []string{"m"}, reply: "# Rules\n\nRun the tests before committing.\nUse gofmt.\n"}
	d := deps(t, config.AssistSettings{Fast: "off", Reasoning: "local", ReasoningModel: "m"})
	d.LocalURLs = []string{e.server(t).URL}
	pr, err := Shorten(context.Background(), d, p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pr.Text(), "commit\r\n") && !strings.Contains(pr.Text(), "committing.\r\n") {
		t.Errorf("%q", pr.Text())
	}
	if strings.Contains(pr.Diff, "- Use gofmt.") {
		t.Errorf("an unchanged line shows as changed:\n%s", pr.Diff)
	}
}

func TestApplyWritesThroughALink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.md")
	link := filepath.Join(dir, "CLAUDE.md")
	old := "# Rules\n\nAlways run every one of the tests before you commit anything.\n"
	os.WriteFile(real, []byte(old), 0o644)
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	e := &engine{models: []string{"m"}, reply: "# Rules\n\nRun the tests before committing.\n"}
	d := deps(t, config.AssistSettings{Fast: "off", Reasoning: "local", ReasoningModel: "m"})
	d.LocalURLs = []string{e.server(t).URL}
	pr, err := Shorten(context.Background(), d, link)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(pr, t.TempDir(), d.Now()); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced by a file")
	}
	if b, _ := os.ReadFile(real); string(b) != pr.Text() {
		t.Errorf("%q", b)
	}
}

func TestAMeteredCallIsMarkedBeforeItGoesOut(t *testing.T) {
	var during meterState
	var d Deps
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		during = ReadMeter(d.State, d.Now())
		w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":4}}`))
	}))
	t.Cleanup(srv.Close)
	d = deps(t, config.AssistSettings{Fast: "off", Reasoning: "gateway:paid", ReasoningModel: "m", AllowMetered: true, MonthlyTokens: 1000})
	d.Gateways = map[string]config.Gateway{"paid": {URL: srv.URL}}
	if _, err := Ask(context.Background(), d, Request{Slot: Reasoning, Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	if during.Unreported != 1 {
		t.Errorf("not marked while out: %+v", during)
	}
	if m := ReadMeter(d.State, d.Now()); m.Unreported != 0 || m.Tokens != 7 {
		t.Errorf("after: %+v", m)
	}
}

func TestAMeterAFKCantOpenStopsMeteredAssist(t *testing.T) {
	state := t.TempDir()
	// A folder where the file goes: reading it fails, but not as missing.
	os.MkdirAll(MeterFile(state), 0o700)
	if m := ReadMeter(state, time.Now()); m.Unreported == 0 || !m.Unreadable {
		t.Errorf("%+v", m)
	}
}

func TestALongDiffStillShowsEverything(t *testing.T) {
	var a, b strings.Builder
	for i := range 2001 {
		fmt.Fprintf(&a, "old %d\n", i)
	}
	for i := range 2000 {
		fmt.Fprintf(&b, "new %d\n", i)
	}
	d := Diff(a.String(), b.String())
	if !strings.Contains(d, "- old 2000\n") || !strings.Contains(d, "+ new 1999\n") {
		t.Errorf("%.200s", d)
	}
}

func TestARedirectedMeteredCallStaysCounted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// On to an address nothing listens on: following it would fail
		// to dial, after this request already went out.
		http.Redirect(w, r, "http://127.0.0.1:1/v1/chat/completions", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	d := deps(t, config.AssistSettings{Fast: "off", Reasoning: "gateway:paid", ReasoningModel: "m", AllowMetered: true, MonthlyTokens: 1000})
	d.Gateways = map[string]config.Gateway{"paid": {URL: srv.URL}}
	if _, err := Ask(context.Background(), d, Request{Slot: Reasoning, Prompt: "hi"}); err == nil {
		t.Fatal("a redirect was taken as an answer")
	}
	if m := ReadMeter(d.State, d.Now()); m.Unreported != 1 {
		t.Errorf("the call that went out isn't counted: %+v", m)
	}
}
