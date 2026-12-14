package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/benchtrial"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

const evalUsage = `afk bench eval (--free opencode/MODEL | --local MODEL [--endpoint URL]) [--run] [--json]

Preview five fixed coding questions. --run sends one prompt per question.
Free uses a temporary OpenCode profile and sends the questions to its provider.
Local calls the loopback engine directly. No fallback. Scores stay on this device.
`

func benchEval(c *core.Core, args []string, out, errs io.Writer) int {
	f := flag.NewFlagSet("afk bench eval", flag.ContinueOnError)
	f.SetOutput(errs)
	f.Usage = func() { fmt.Fprint(errs, evalUsage) }
	free := f.String("free", "", "OpenCode model ID")
	local := f.String("local", "", "local model ID")
	endpoint := f.String("endpoint", "", "local URL")
	run := f.Bool("run", false, "send questions")
	machine := f.Bool("json", false, "JSON report")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if (*free == "") == (*local == "") || f.NArg() != 0 || (*endpoint != "" && *local == "") {
		f.Usage()
		return 2
	}
	model, cost := *local, "local"
	if *free != "" {
		model, cost = *free, "free"
	}
	fail := func(err error) int { fmt.Fprintln(errs, "afk bench eval:", tui.CleanOutput(err.Error())); return 1 }
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	probe, cancel := context.WithTimeout(ctx, 30*time.Second)
	r, err := c.EvaluationRoute(probe, model, cost, *endpoint)
	cancel()
	if err != nil {
		return fail(err)
	}
	target := "remote OpenCode · provider receives the questions · limits and data policies apply"
	if r.IsLocal() {
		target = "loopback · " + engine.Route{GatewayURL: r.EngineURL}.Redacted().GatewayURL
	}
	if !*machine {
		fmt.Fprintf(out, "%s · %s · %s\n%d fixed questions · %s each · no fallback\n", benchtrial.Suite, tui.CleanOutput(model), tui.CleanOutput(target), benchtrial.Count(), benchtrial.Timeout)
	}
	if !*run {
		if *machine {
			if err := json.NewEncoder(out).Encode(map[string]any{"preview": true, "suite": benchtrial.Suite, "model": model, "cost": cost, "target": target, "questions": benchtrial.Names(), "requests": benchtrial.Count()}); err != nil {
				return fail(err)
			}
		} else {
			fmt.Fprintf(out, "Preview · %s\nNo prompts sent. Add --run to start.\n", strings.Join(benchtrial.Names(), ", "))
		}
		return 0
	}
	release, err := c.LeaseLocal(ctx, r, nil)
	if err != nil {
		return fail(err)
	}
	defer release()
	ask := func(ctx context.Context, prompt string) (string, error) {
		current, err := c.EvaluationRoute(ctx, model, cost, r.EngineURL)
		if err != nil {
			return "", err
		}
		if !r.SameLaunch(current) || current.Model != model {
			return "", fmt.Errorf("target changed")
		}
		if r.IsLocal() {
			return localQuestion(ctx, r, prompt)
		}
		return freeQuestion(ctx, c, current, prompt)
	}
	report, err := benchtrial.Run(ctx, model, cost, ask, func(res benchtrial.Result) {
		if !*machine {
			verdict := "miss"
			if res.Passed {
				verdict = "pass"
			}
			fmt.Fprintf(out, "  %-12s %s  %d ms\n", res.Name, verdict, res.MS)
		}
	})
	if err != nil {
		return fail(err)
	}
	if err := benchtrial.Save(statedir.Dir(c.Home, c.Getenv), r.EngineURL, report); err != nil {
		return fail(err)
	}
	if *machine {
		if err := json.NewEncoder(out).Encode(report); err != nil {
			return fail(err)
		}
	} else {
		fmt.Fprintf(out, "Saved %d/%d · compare with afk bench models --tested\n", report.Passed, benchtrial.Count())
	}
	return 0
}

// The engine already speaks /v1/messages for AFK's local routes. Keep
// evaluation independent of any plan login, proxy or redirection.
func localQuestion(ctx context.Context, r engine.Route, prompt string) (string, error) {
	if !r.IsLocal() || !router.IsLoopbackURL(r.EngineURL) {
		return "", fmt.Errorf("expected a loopback engine")
	}
	b, err := json.Marshal(map[string]any{"model": r.Model, "max_tokens": 2048, "messages": []map[string]string{{"role": "user", "content": prompt}}})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(r.EngineURL, "/")+"/v1/messages", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Anthropic-Version", "2023-06-01")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", "local")
	cl := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("local engine returned HTTP %d", resp.StatusCode)
	}
	var body struct {
		Model   string
		Content []struct{ Type, Text string }
		Stop    string `json:"stop_reason"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || json.Unmarshal(data, &body) != nil || body.Stop == "max_tokens" || body.Stop == "tool_use" {
		return "", fmt.Errorf("incomplete engine reply")
	}
	if body.Model != "" && body.Model != r.Model {
		return "", fmt.Errorf("local engine answered with another model")
	}
	var text strings.Builder
	for _, part := range body.Content {
		if part.Type == "text" {
			text.WriteString(part.Text)
		}
	}
	if text.Len() == 0 {
		return "", fmt.Errorf("no local answer")
	}
	return text.String(), nil
}

// Use only OpenCode's own anonymous free catalog, with no repository,
// user profile, inherited API keys or shared background server.
func freeQuestion(ctx context.Context, c *core.Core, route engine.Route, prompt string) (string, error) {
	model := route.Model
	if !strings.HasPrefix(model, "opencode/") || strings.ContainsAny(model, "#\r\n") {
		return "", fmt.Errorf("invalid OpenCode route")
	}
	dir, err := os.MkdirTemp("", "afk-eval-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	a, ok := harness.Lookup("opencode")
	if !ok {
		return "", fmt.Errorf("OpenCode adapter unavailable")
	}
	path := harness.Locate(c.Harness, a)
	if path == "" {
		return "", fmt.Errorf("OpenCode unavailable")
	}
	bin, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, bin, append([]string{"--standalone"}, args...)...)
		cmd.Dir = dir
		cmd.WaitDelay = time.Second
		cmd.Env = []string{"HOME=" + dir, "USERPROFILE=" + dir, "PATH=" + os.Getenv("PATH"), "OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_DISABLE_PROJECT_CONFIG=true", `OPENCODE_CONFIG_CONTENT={"permissions":[{"action":"*","resource":"*","effect":"deny"}]}`}
		for _, k := range []string{"SystemRoot", "WINDIR", "PATHEXT", "TMP", "TEMP"} {
			if v := os.Getenv(k); v != "" {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
		}
		var buf bytes.Buffer
		cmd.Stdout = &limitedEvalOutput{&buf}
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("OpenCode standalone request failed: %w", err)
		}
		return buf.Bytes(), nil
	}
	listed, err := run("models")
	if err != nil {
		return "", err
	}
	for _, id := range harness.ParseModelList("lines", listed) {
		if id == model {
			// Check current policy, CLI membership and zero pricing after
			// the potentially slow standalone catalog request.
			plan, err := c.LaunchPlan(ctx, route, "print", "ask", nil, prompt)
			if err != nil {
				return "", err
			}
			if len(plan.Argv) < 2 {
				return "", fmt.Errorf("empty OpenCode launch plan")
			}
			if target, err := filepath.Abs(plan.Argv[0]); err != nil || target != bin {
				return "", fmt.Errorf("OpenCode executable changed")
			}
			data, err := run(plan.Argv[1:]...)
			if err != nil {
				return "", err
			}
			return evalText(data)
		}
	}
	return "", fmt.Errorf("OpenCode's isolated profile did not list the requested model")
}

type limitedEvalOutput struct{ buf *bytes.Buffer }

func (w *limitedEvalOutput) Write(b []byte) (int, error) {
	if w.buf.Len()+len(b) > 1<<20 {
		return 0, fmt.Errorf("answer too long")
	}
	return w.buf.Write(b)
}

func evalText(data []byte) (string, error) {
	var text strings.Builder
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var event struct {
			Type string
			Part struct{ Type, Text string }
		}
		err := dec.Decode(&event)
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("invalid OpenCode response")
		}
		if event.Type == "error" || event.Type == "tool_use" || event.Part.Type == "tool" {
			return "", fmt.Errorf("OpenCode reported an error or tool call")
		}
		if event.Type == "text" {
			text.WriteString(event.Part.Text)
		}
	}
	if text.Len() == 0 {
		return "", fmt.Errorf("no OpenCode answer")
	}
	return text.String(), nil
}
