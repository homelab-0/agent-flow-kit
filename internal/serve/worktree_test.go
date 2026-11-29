package serve

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}} {
		if args[0] == "add" {
			if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func TestAnEditingCallWorksInAWorktree(t *testing.T) {
	r := newRig(t, true)
	root := t.TempDir()
	r.backend.Worktrees = root
	work := gitRepo(t)
	r.answer = func([]string) ([]byte, []byte, int) {
		r.mu.Lock()
		dir := r.dirs[len(r.dirs)-1]
		r.mu.Unlock()
		_ = os.WriteFile(filepath.Join(dir, "fix.go"), []byte("package main\n"), 0o644)
		return []byte(`{"type":"result","is_error":false,"result":"fixed"}` + "\n"), nil, 0
	}
	token := r.key(apikey.New{Name: "agent", Kind: apikey.KindHarness, Harness: "claude", Models: []string{"sonnet"}, Dir: work, Mode: "edits"})
	resp, body := r.post("/v1/chat/completions", token, `{"model":"claude/sonnet","messages":[{"role":"user","content":"fix it"}]}`)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	_, dir := r.lastRun()
	if dir == work || !strings.HasPrefix(dir, root) {
		t.Fatalf("ran in %s, want a worktree under %s", dir, root)
	}
	if _, err := os.Stat(filepath.Join(work, "fix.go")); err == nil {
		t.Fatal("the change reached the key's folder")
	}
	var out struct {
		AFK struct{ Run, Worktree string } `json:"afk"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.AFK.Run == "" || out.AFK.Worktree != "afk/"+out.AFK.Run || resp.Header.Get("X-AFK-Worktree") != out.AFK.Worktree {
		t.Fatalf("afk = %+v, header %q", out.AFK, resp.Header.Get("X-AFK-Worktree"))
	}
	tr, err := worktree.Load(root, out.AFK.Run)
	if err != nil {
		t.Fatal(err)
	}
	recs := runrec.Load(r.runs, time.Time{})
	if len(recs) != 1 || recs[0].Worktree != tr.Branch {
		t.Fatalf("records = %+v", recs)
	}
	if _, err := worktree.Apply(t.Context(), tr); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(work, "fix.go")); err != nil {
		t.Fatal("apply didn't bring the change in")
	}
}

func TestACallThatChangesNothingLeavesNoWorktree(t *testing.T) {
	r := newRig(t, true)
	root := t.TempDir()
	r.backend.Worktrees = root
	work := gitRepo(t)
	token := r.key(apikey.New{Name: "agent", Kind: apikey.KindHarness, Harness: "claude", Models: []string{"sonnet"}, Dir: work, Mode: "auto"})
	resp, body := r.post("/v1/chat/completions", token, `{"model":"claude/sonnet","messages":[{"role":"user","content":"look"}]}`)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if strings.Contains(body, `"worktree"`) || resp.Header.Get("X-AFK-Worktree") != "" {
		t.Fatalf("worktree reported for a run that changed nothing: %s", body)
	}
	if list, _ := worktree.List(root); len(list) != 0 {
		t.Fatalf("worktrees left: %v", list)
	}
}

func TestReadOnlyAndPlainFoldersRunInPlace(t *testing.T) {
	r := newRig(t, true)
	r.backend.Worktrees = t.TempDir()
	work := gitRepo(t)
	ro := r.key(apikey.New{Name: "ro", Kind: apikey.KindHarness, Harness: "claude", Models: []string{"sonnet"}, Dir: work})
	if resp, body := r.post("/v1/chat/completions", ro, `{"model":"claude/sonnet","messages":[{"role":"user","content":"look"}]}`); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if _, dir := r.lastRun(); dir != work {
		t.Fatalf("read-only call ran in %s", dir)
	}
	plain := t.TempDir()
	ed := r.key(apikey.New{Name: "ed", Kind: apikey.KindHarness, Harness: "claude", Models: []string{"sonnet"}, Dir: plain, Mode: "edits"})
	if resp, body := r.post("/v1/chat/completions", ed, `{"model":"claude/sonnet","messages":[{"role":"user","content":"look"}]}`); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if _, dir := r.lastRun(); dir != plain {
		t.Fatalf("a folder outside git ran in %s", dir)
	}
}

func TestWorktreesCanBeSwitchedOff(t *testing.T) {
	r := newRig(t, true)
	cfg := filepath.Join(r.home, ".config", "afk", "config.toml")
	if err := os.WriteFile(cfg, []byte("version = 1\n\n[serve]\nplan_runs = true\nworktrees = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.backend.Worktrees = t.TempDir()
	work := gitRepo(t)
	token := r.key(apikey.New{Name: "agent", Kind: apikey.KindHarness, Harness: "claude", Models: []string{"sonnet"}, Dir: work, Mode: "edits"})
	if resp, body := r.post("/v1/chat/completions", token, `{"model":"claude/sonnet","messages":[{"role":"user","content":"fix"}]}`); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if _, dir := r.lastRun(); dir != work {
		t.Fatalf("with serve.worktrees off the call ran in %s", dir)
	}
}

func TestYoloInAWorktreeFollowsTheCheckoutsTrust(t *testing.T) {
	r := newRig(t, true)
	work := gitRepo(t)
	cfg := filepath.Join(r.home, ".config", "afk", "config.toml")
	doc := "version = 1\n\n[serve]\nplan_runs = true\n\n[trust]\nrepos = [" + strings.ReplaceAll(jsonString(work), `\`, `\\`) + "]\n"
	if err := os.WriteFile(cfg, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	r.backend.Worktrees = root
	token := r.key(apikey.New{Name: "agent", Kind: apikey.KindHarness, Harness: "claude", Models: []string{"sonnet"}, Dir: work, Mode: "yolo"})
	resp, body := r.post("/v1/chat/completions", token, `{"model":"claude/sonnet","messages":[{"role":"user","content":"fix"}]}`)
	if resp.StatusCode != 200 {
		t.Fatalf("yolo in a worktree of a trusted checkout: %d %s", resp.StatusCode, body)
	}
	if _, dir := r.lastRun(); !strings.HasPrefix(dir, root) {
		t.Fatalf("ran in %s", dir)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// A call that fails after changing files says where they wait, in the
// error and the headers.
func TestAFailedCallSaysWhereItsChangesWait(t *testing.T) {
	r := newRig(t, true)
	root := t.TempDir()
	r.backend.Worktrees = root
	work := gitRepo(t)
	r.answer = func([]string) ([]byte, []byte, int) {
		r.mu.Lock()
		dir := r.dirs[len(r.dirs)-1]
		r.mu.Unlock()
		_ = os.WriteFile(filepath.Join(dir, "half.go"), []byte("package main\n"), 0o644)
		return []byte("boom\n"), []byte("boom\n"), 1
	}
	token := r.key(apikey.New{Name: "agent", Kind: apikey.KindHarness, Harness: "claude", Models: []string{"sonnet"}, Dir: work, Mode: "edits"})
	resp, body := r.post("/v1/chat/completions", token, `{"model":"claude/sonnet","messages":[{"role":"user","content":"fix it"}]}`)
	if resp.StatusCode == 200 {
		t.Fatalf("200 %s", body)
	}
	br := resp.Header.Get("X-AFK-Worktree")
	if !strings.HasPrefix(br, "afk/") || !strings.Contains(body, br) {
		t.Fatalf("header %q, body %s", br, body)
	}
	if _, err := worktree.Load(root, strings.TrimPrefix(br, "afk/")); err != nil {
		t.Fatal(err)
	}
}

func TestAKeyFolderThatIsntCommittedIsRefused(t *testing.T) {
	r := newRig(t, true)
	r.backend.Worktrees = t.TempDir()
	work := gitRepo(t)
	sub := filepath.Join(work, "newpkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	token := r.key(apikey.New{Name: "agent", Kind: apikey.KindHarness, Harness: "claude", Models: []string{"sonnet"}, Dir: sub, Mode: "edits"})
	resp, body := r.post("/v1/chat/completions", token, `{"model":"claude/sonnet","messages":[{"role":"user","content":"fix"}]}`)
	if resp.StatusCode != 409 || !strings.Contains(body, "last commit") || r.runCount() != 0 {
		t.Fatalf("%d %s, runs %d", resp.StatusCode, body, r.runCount())
	}
}

// A worktree of a trusted checkout keeps the checkout's project settings
// (hooks and permission rules), as the checkout itself would.
func TestAWorktreeKeepsTheCheckoutsProjectSettings(t *testing.T) {
	r := newRig(t, true)
	work := gitRepo(t)
	cfg := filepath.Join(r.home, ".config", "afk", "config.toml")
	doc := "version = 1\n\n[serve]\nplan_runs = true\n\n[trust]\nrepos = [" + strings.ReplaceAll(jsonString(work), `\`, `\\`) + "]\n"
	if err := os.WriteFile(cfg, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	r.backend.Worktrees = t.TempDir()
	token := r.key(apikey.New{Name: "agent", Kind: apikey.KindHarness, Harness: "claude", Models: []string{"sonnet"}, Dir: work, Mode: "edits"})
	if resp, body := r.post("/v1/chat/completions", token, `{"model":"claude/sonnet","messages":[{"role":"user","content":"fix"}]}`); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	argv, _ := r.lastRun()
	if strings.Contains(strings.Join(argv, " "), "--setting-sources user") {
		t.Fatalf("trusted checkout's worktree ran without its project settings: %v", argv)
	}
}
