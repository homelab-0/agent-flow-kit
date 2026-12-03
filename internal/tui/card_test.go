package tui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// fixtureData is the explain and pools fixtures the golden frames use.
func fixtureData(t *testing.T) (*engine.Explain, *engine.Pools) {
	t.Helper()
	b, err := os.ReadFile("testdata/explain.json")
	if err != nil {
		t.Fatal(err)
	}
	ex, err := engine.ParseExplain(b)
	if err != nil {
		t.Fatal(err)
	}
	pb, err := os.ReadFile("testdata/pools.json")
	if err != nil {
		t.Fatal(err)
	}
	p, err := engine.ParsePools(pb)
	if err != nil {
		t.Fatal(err)
	}
	return ex, p
}

var frameNow = time.Date(2026, 11, 25, 22, 0, 0, 0, time.UTC)

const framePrompt = "fix the flaky renovate test in factory-router-tests"

// cardFor is the settled card on the fixtures with row sel selected (-1:
// the router's choice).
func cardFor(t *testing.T, ex *engine.Explain, pools *engine.Pools, sel int) Card {
	t.Helper()
	rows, choice := ex.Rows()
	if sel < 0 {
		sel = choice
	}
	return Card{Prompt: framePrompt, Task: ex.Task, Guessed: ex.TaskGuessed, Prefer: ex.Prefer, Rows: rows, Sel: sel,
		Efforts: map[int]string{}, Prog: 1, Pools: pools, Now: frameNow, Loc: time.UTC}
}

// renderCard draws the card as the program does at that width.
func renderCard(c Card, width int) string {
	t := NewTheme(true)
	if width > 0 && width < compactBelow {
		return join(t.CompactLines(c, width, true))
	}
	return join(t.CardLines(c, width, true))
}

func fixtureCard(t *testing.T, sel int) Card {
	ex, p := fixtureData(t)
	return cardFor(t, ex, p, sel)
}

func plainLines(s string) []string {
	ls := strings.Split(ansi.Strip(s), "\n")
	for i := range ls {
		ls[i] = strings.TrimRight(ls[i], " ")
	}
	return ls
}

// --- design frames ------------------------------------------------------
//
// With AFK_DESIGN_FRAMES set to the design's frames/ folder, the card is
// compared with the golden frames line by line. What is normalised:
//   - the header card above the "›" line (mascot and composer: a later step);
//   - the two reason lines in the box: the frames hold hand-written prose,
//     the card writes the reason from the router's fields;
//   - gateway rows and the gateway box: the frames show a gateway name and
//     the engine behind it (agentgateway, vLLM), which today's engine does
//     not report, so the card shows "gateway" and the gateway host;
//   - the ollama row: today's engine has no local-engine route.

var gwRow = regexp.MustCompile(`^(.)  GW .*$`)

func normalise(ls []string, boxMask map[int]bool) []string {
	var out []string
	for _, l := range ls {
		if strings.HasPrefix(l, "   OL ") || strings.HasPrefix(l, "▌  OL ") {
			continue
		}
		out = append(out, l)
	}
	for i, l := range out {
		if boxMask[i] && strings.HasPrefix(l, "│") {
			out[i] = "│<masked>│"
		}
		out[i] = gwRow.ReplaceAllString(out[i], "$1  GW <gateway row>")
	}
	return out
}

func frame(t *testing.T, name string) []string {
	t.Helper()
	dir := os.Getenv("AFK_DESIGN_FRAMES")
	if dir == "" {
		t.Skip("AFK_DESIGN_FRAMES is not set; the design frames are not in the repository")
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	ls := plainLines(string(b))
	for i, l := range ls {
		if strings.HasPrefix(l, "› ") {
			ls = ls[i:]
			break
		}
	}
	for len(ls) > 0 && ls[len(ls)-1] == "" {
		ls = ls[:len(ls)-1]
	}
	return ls
}

func compareFrame(t *testing.T, name, got string, boxMask map[int]bool) {
	t.Helper()
	want := normalise(frame(t, name), boxMask)
	have := normalise(plainLines(got), boxMask)
	if strings.Join(want, "\n") != strings.Join(have, "\n") {
		t.Errorf("%s differs\n--- frame\n%s\n--- card\n%s", name, strings.Join(want, "\n"), strings.Join(have, "\n"))
	}
}

var reasonLines = map[int]bool{5: true, 6: true}

func gatewayBox() map[int]bool { return map[int]bool{2: true, 3: true, 5: true, 6: true, 8: true} }

func TestFrameCardSettled(t *testing.T) {
	compareFrame(t, "04-card-2-t1600ms.txt", renderCard(fixtureCard(t, -1), 80), reasonLines)
}

func TestFramePick(t *testing.T) {
	compareFrame(t, "05-pick-1-t350ms.txt", renderCard(fixtureCard(t, 2), 80), reasonLines)
	compareFrame(t, "05-pick-2-t650ms.txt", renderCard(fixtureCard(t, 3), 80), gatewayBox())
	// 05-pick-3 selects the ollama row, which has no counterpart yet.
	compareFrame(t, "05-pick-4-t1300ms.txt", renderCard(fixtureCard(t, 0), 80), reasonLines)
}

// --- snapshots kept in the repository -----------------------------------

func TestGoldenCard(t *testing.T) {
	golden.RequireEqual(t, []byte(strings.Join(plainLines(renderCard(fixtureCard(t, -1), 80)), "\n")))
}

func TestGoldenCardPickedGateway(t *testing.T) {
	golden.RequireEqual(t, []byte(strings.Join(plainLines(renderCard(fixtureCard(t, 3), 80)), "\n")))
}

func TestGoldenCompact(t *testing.T) {
	golden.RequireEqual(t, []byte(strings.Join(plainLines(renderCard(fixtureCard(t, -1), 60)), "\n")))
}

func TestGoldenWhy(t *testing.T) {
	golden.RequireEqual(t, []byte(strings.Join(plainLines(join(NewTheme(true).WhyLines(fixtureCard(t, -1), 80))), "\n")))
}

func TestUnknownValuesAreNotZero(t *testing.T) {
	ex, p := fixtureData(t)
	r := ex.ByHarness[1]
	r.PoolHeadroomPct, r.EffectiveScore = nil, nil
	ex.ByHarness[1] = r
	out := ansi.Strip(renderCard(cardFor(t, ex, p, 1), 80))
	if !strings.Contains(out, "[??????????] n/e") || !strings.Contains(out, "codex        gpt-6.1-sol      high   n/e") {
		t.Errorf("unknown headroom and score render as unknown:\n%s", out)
	}
	if strings.Contains(out, " 0%") {
		t.Errorf("no fake zero:\n%s", out)
	}
}

func TestGatewayHostHidesUserInfo(t *testing.T) {
	out := ansi.Strip(renderCard(fixtureCard(t, 3), 80))
	if strings.Contains(out, "user") || strings.Contains(out, "pw@") || !strings.Contains(out, "the gateway at factory") {
		t.Errorf("only the gateway host is shown:\n%s", out)
	}
}

func TestErrorDialogs(t *testing.T) {
	th := NewTheme(true)
	out := ansi.Strip(join(th.ErrorLines(fixtureCard(t, 1), 80, "Codex is not signed in on this machine.", 0)))
	for _, want := range []string{"Can't launch codex / gpt-6.1-sol", "Codex is not signed in on this machine.", "use next best (claude / claude-fable-5-2)", "never copies or forwards a plan login"} {
		if !strings.Contains(out, want) {
			t.Errorf("launch error lacks %q:\n%s", want, out)
		}
	}
}

func TestWidths(t *testing.T) {
	th := NewTheme(true)
	for _, w := range []int{80, 76, 72, 70, 69, 50, 40} {
		c := fixtureCard(t, -1)
		for _, out := range []string{renderCard(c, w), join(th.WhyLines(c, w)), join(th.ErrorLines(c, w, "a long reason that has to wrap inside the box at every width we draw", 1))} {
			for _, l := range plainLines(out) {
				if n := ansi.StringWidth(l); n > w {
					t.Errorf("width %d: line of %d cells: %q", w, n, l)
				}
			}
		}
	}
}

// A plan whose CLI reported no usage shows "usage unknown" on the card
// and in the Why panel: no figure, window or reset time stands in for it.
func TestUnknownPoolShowsNoFigure(t *testing.T) {
	c := fixtureCard(t, -1)
	r := c.Rows[c.Sel]
	r.PoolHeadroomPct, r.PoolQuotaSource = nil, "unknown"
	r.Raw = nil
	c.Rows[c.Sel] = r
	c.Pools = nil
	th := NewTheme(true)
	why := strings.Join(plainLines(join(th.WhyLines(c, 120))), "\n")
	if !strings.Contains(why, "usage unknown") || strings.Contains(why, "window left") {
		t.Fatalf("the Why panel of an unknown pool:\n%s", why)
	}
	card := strings.Join(plainLines(renderCard(c, 120)), "\n")
	found := false
	for _, l := range strings.Split(card, "\n") {
		if !strings.Contains(l, "pool  ") {
			continue
		}
		found = true
		if !strings.Contains(l, "usage unknown") || strings.Contains(l, "window") || strings.Contains(l, "resets") || strings.Contains(l, "%") {
			t.Fatalf("the pool line of an unknown pool: %q", l)
		}
	}
	if !found {
		t.Fatalf("no pool line:\n%s", card)
	}
	// A measured pool still says how it was measured.
	r.PoolHeadroomPct, r.PoolQuotaSource = c.Rows[1].PoolHeadroomPct, "codex_rate_limits"
	c.Rows[c.Sel] = r
	if out := strings.Join(plainLines(join(th.WhyLines(c, 120))), "\n"); !strings.Contains(out, "pool figure    measured") {
		t.Fatalf("no basis for a measured pool:\n%s", out)
	}
}

// A newer pools reading moves the figure, its window and its reset
// together, never one without the others.
func TestPoolFigureComesFromOneReading(t *testing.T) {
	c := fixtureCard(t, -1)
	r := c.Rows[c.Sel]
	ninety, sixty, forty := 90.0, 60.0, 40.0
	r.PoolHeadroomPct = &ninety
	c.Pools = &engine.Pools{Pools: map[string]engine.Pool{
		r.EntitlementPool: {HeadroomPct: &sixty, WeeklyUsedPct: &forty, UsageWindow: "weekly"},
	}}
	head, win, _ := c.poolFigure(r)
	if head == nil || *head != 60 || win != "weekly window" {
		t.Fatalf("got %v %q, want the snapshot's 60%% of the weekly window", head, win)
	}
	c.Pools = nil
	// With no snapshot the row doesn't say which window, so none is named.
	if head, win, resets := c.poolFigure(r); head == nil || *head != 90 || win != "" || resets != "" {
		t.Fatalf("no snapshot: %v %q %q", head, win, resets)
	}
}

// The Why panel says where the route's plan window is heading and what
// pacing did to the score, or that it was off.
func TestWhyPanelShowsPacing(t *testing.T) {
	c := fixtureCard(t, -1)
	c.Now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	c.Loc = time.UTC
	r := c.Rows[c.Sel]
	unused := 58.0
	r.Pacing = &engine.Pacing{Window: "weekly", ResetsAt: "2026-11-26T21:00:00Z", ElapsedPct: 95, UnusedAtResetPct: &unused, Adjustment: 3.8}
	c.Rows[c.Sel] = r
	why := func() string { return strings.Join(plainLines(join(NewTheme(true).WhyLines(c, 80))), "\n") }
	if out := why(); !strings.Contains(out, "not applied (route.pacing is off)") || !strings.Contains(out, "weekly window resets in 9h with ~58% unused") {
		t.Fatalf("pacing off:\n%s", out)
	}
	adj := 3.8
	r.PacingAdjustment = &adj
	c.Rows[c.Sel] = r
	if out := why(); !strings.Contains(out, "pacing         +3.8 to the score") {
		t.Fatalf("pacing on:\n%s", out)
	}
	short := "2026-11-26T19:00:00Z"
	r.Pacing = &engine.Pacing{Window: "weekly", ResetsAt: "2026-12-01T16:00:00Z", ElapsedPct: 30, RunsOutAt: &short, Adjustment: -4}
	c.Rows[c.Sel] = r
	if out := why(); !strings.Contains(out, "weekly window runs out 19:00, resets in 5d 4h") {
		t.Fatalf("running out:\n%s", out)
	}
	r.Pacing, r.PacingAdjustment = nil, nil
	c.Rows[c.Sel] = r
	if out := why(); strings.Contains(out, "pacing") {
		t.Fatalf("pacing row with no projection:\n%s", out)
	}
}

// namedGateway is the fixture card with the gateway named in config, with
// the engine and host behind it (as in the design frames).
func namedGateway(t *testing.T, sel int) Card {
	c := fixtureCard(t, sel)
	for i := range c.Rows {
		if c.Rows[i].IsGateway() {
			c.Rows[i].GatewayName, c.Rows[i].GatewayKind = "agentgateway", "agentgateway"
			c.Rows[i].Engine, c.Rows[i].EngineHost = "vllm", "factory"
		}
	}
	return c
}

func TestFrameGatewayRow(t *testing.T) {
	got := plainLines(renderCard(namedGateway(t, -1), 80))
	want := frameLine(t, "04-card-2-t1600ms.txt", 23)
	for _, l := range got {
		if strings.HasPrefix(l, "   GW ") {
			if l != want {
				t.Errorf("gateway row\n got %q\nwant %q", l, want)
			}
			return
		}
	}
	t.Fatalf("no gateway row in\n%s", strings.Join(got, "\n"))
}

func TestNamedGatewayBox(t *testing.T) {
	c := namedGateway(t, 3)
	c.Rows[3].BenchmarkBasis = "measured"
	s := strings.Join(plainLines(renderCard(c, 80)), "\n")
	for _, want := range []string{
		"│ GW agentgateway · qwen36-27b · effort —",
		"agentgateway · gateway key, no plan login",
		"runs on  VL vLLM on factory · through agentgateway",
		"served by vLLM on factory",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
}

func TestGatewayLogoByKind(t *testing.T) {
	c := namedGateway(t, -1)
	th := NewTheme(true).WithLogos(Logos{"agentgateway": logoBase, "vllm": logoBase + 1})
	s := join(th.CardLines(c, 80, true))
	if !strings.Contains(s, "38;2;175;75;0m"+placeholderCells) || !strings.Contains(s, "38;2;175;75;1m"+placeholderCells) {
		t.Error("an agentgateway route should show the agentgateway logo, and vLLM behind it")
	}
}

// withLocal adds the frame's Ollama row to the gateway fixture.
func withLocal(t *testing.T, sel int) Card {
	c := namedGateway(t, sel)
	score := 51.0
	c.Rows = append(c.Rows, engine.Route{
		Harness: "claude", LaunchClass: "claude-local", Model: "qwen36-14b", CostClass: "local",
		EntitlementPool: "local", EffectiveScore: &score, BenchmarkScore: &score, BenchmarkBasis: "estimate",
		Engine: "ollama", EngineHost: "this PC", EngineGPU: "RTX 5090", EngineState: "idle",
		EngineURL: "http://127.0.0.1:11434", SupportedEfforts: []string{},
	})
	if sel < 0 {
		c.Sel = 0
	}
	return c
}

func TestFrameLocalRow(t *testing.T) {
	got := plainLines(renderCard(withLocal(t, -1), 80))
	want := frameLine(t, "04-card-2-t1600ms.txt", 24)
	for _, l := range got {
		if strings.HasPrefix(l, "   OL ") {
			if l != want {
				t.Errorf("local row\n got %q\nwant %q", l, want)
			}
			return
		}
	}
	t.Fatalf("no local row in\n%s", strings.Join(got, "\n"))
}

func TestLocalBox(t *testing.T) {
	c := withLocal(t, -1)
	c.Sel = len(c.Rows) - 1
	s := strings.Join(plainLines(renderCard(c, 80)), "\n")
	for _, want := range []string{
		"│ OL ollama · qwen36-14b · effort —",
		"Ollama on localhost · nothing leaves this PC",
		"runs on  OL Ollama on this PC (RTX 5090) · idle",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	// No GPU known: just this PC, and an engine with no logo has a tag.
	c.Rows[c.Sel].EngineGPU, c.Rows[c.Sel].Engine = "", "sglang"
	s = strings.Join(plainLines(renderCard(c, 80)), "\n")
	for _, want := range []string{"SG sglang", "SG this PC ", "runs on  SG SGLang on this PC · idle"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
}

// A figure the CLI reported hours ago says so on the pool line.
func TestOldReadingShowsItsAge(t *testing.T) {
	c := fixtureCard(t, -1)
	if c.Pools == nil {
		t.Skip("fixture has no pools")
	}
	id := c.Rows[c.Sel].EntitlementPool
	p := c.Pools.Pools[id]
	if p.HeadroomPct == nil {
		t.Fatalf("fixture pool %s has no figure", id)
	}
	poolLine := func() string {
		for _, l := range plainLines(renderCard(c, 120)) {
			if strings.Contains(l, "pool  ") {
				return l
			}
		}
		return ""
	}
	p.ObservedAt = c.now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	c.Pools.Pools[id] = p
	if l := poolLine(); !strings.Contains(l, "read 3h ago") {
		t.Errorf("an old reading: %q", l)
	}
	p.ObservedAt = c.now().Add(-time.Minute).UTC().Format(time.RFC3339)
	c.Pools.Pools[id] = p
	if l := poolLine(); strings.Contains(l, "read ") {
		t.Errorf("a fresh reading: %q", l)
	}
}

func TestTheCardSaysWhichCLIsHaveTheMCPServer(t *testing.T) {
	c := fixtureCard(t, -1)
	c.MCPNote = "the prompt names the MCP server open-connector: only claude, codex have it"
	for _, w := range []int{80, 60} {
		out := ansi.Strip(renderCard(c, w))
		if !strings.Contains(out, "mcp: the prompt names the MCP server") || !strings.Contains(out, "have it") {
			t.Errorf("width %d lacks the MCP note:\n%s", w, out)
		}
	}
}
