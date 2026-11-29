package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/instructions"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// cliVersion is a CLI's version as last asked, with the executable it
// was asked of and when.
type cliVersion struct {
	Bin     string `json:"bin"`
	Stamp   string `json:"stamp"`
	Version string `json:"version"`
	// Asked is when, in Unix seconds. An answer is kept for a day: a
	// version manager's shim stays the same file while the CLI behind it
	// moves on. No answer is kept for ten minutes, so a CLI that won't
	// say isn't asked on every run.
	Asked int64 `json:"asked,omitempty"`
}

const (
	cliVersionKept   = 24 * time.Hour
	cliVersionFailed = 10 * time.Minute
)

var cliVersionMu sync.Mutex

// askVersion asks a CLI for its version (tests replace it).
var askVersion = func(ctx context.Context, bin string) string {
	return harness.VersionOf(ctx, bin, 5*time.Second)
}

// cliVersionsPath is where the versions are kept between runs.
func (c *Core) cliVersionsPath() string {
	return filepath.Join(config.PathsFor(c.Home, c.getenv).State, "cli-versions.json")
}

// versionFor is the installed version of a CLI ("" when it wouldn't
// say). Asking takes a moment, so the answer is kept until the executable
// changes or a day has passed.
func (c *Core) versionFor(ctx context.Context, name, bin string) string {
	stamp := ""
	if fi, err := os.Stat(bin); err == nil {
		stamp = strconv.FormatInt(fi.ModTime().UnixNano(), 10) + ":" + strconv.FormatInt(fi.Size(), 10)
	}
	cliVersionMu.Lock()
	defer cliVersionMu.Unlock()
	path := c.cliVersionsPath()
	kept := map[string]cliVersion{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &kept)
	}
	if kept == nil {
		// The file held "null".
		kept = map[string]cliVersion{}
	}
	now := c.now()
	if k, ok := kept[name]; ok && k.Bin == bin && k.Stamp == stamp && stamp != "" {
		age := now.Sub(time.Unix(k.Asked, 0))
		if age >= 0 && ((k.Version != "" && age < cliVersionKept) || (k.Version == "" && age < cliVersionFailed)) {
			return k.Version
		}
	}
	v := askVersion(ctx, bin)
	if v == "" && ctx.Err() != nil {
		// The question was cut short (the panel closed, Ctrl+C): that is
		// not the CLI declining to say, and is not kept as that.
		return ""
	}
	if stamp != "" {
		kept[name] = cliVersion{Bin: bin, Stamp: stamp, Version: v, Asked: now.Unix()}
		if b, err := json.Marshal(kept); err == nil {
			_ = statefile.WriteJSON(path, b)
		}
	}
	return v
}

// InstructionReaders is every known CLI with what its manifest says it
// reads as a project's instructions, and which are installed here. A
// CLI's version is asked only when its manifest has a name that depends
// on the version.
func (c *Core) InstructionReaders(ctx context.Context) []instructions.Reader {
	var out []instructions.Reader
	for _, a := range harness.All() {
		in := a.Manifest.Instructions
		r := instructions.Reader{Harness: a.Name, Groups: in.Reads, Pick: in.Pick, Since: in.Since,
			Include: in.Include, Writes: in.Writes, Checked: in.Checked}
		if bin := harness.Locate(c.Harness, a); bin != "" {
			r.Installed = true
			if len(in.Since) > 0 {
				r.Version = c.versionFor(ctx, a.Name, bin)
			}
		}
		out = append(out, r)
	}
	return out
}

// InstructionsRoot is the folder a project's instruction files are looked
// for in: the git repository dir is in, or dir itself outside one.
func InstructionsRoot(dir string) string { return config.RuleRoot(dir) }

// Instructions is the state of the instruction files of the project dir
// is in, for the CLIs on this machine.
func (c *Core) Instructions(ctx context.Context, dir string) instructions.Status {
	if dir == "" {
		dir = c.cwd()
	}
	return instructions.Scan(InstructionsRoot(dir), c.InstructionReaders(ctx))
}

// instructionsNote is what to say before starting a CLI that would begin
// without the project's instructions ("" when it has them, when the
// project has none, or when instructions.warn is off).
func (c *Core) instructionsNote(ctx context.Context, harnessName string) string {
	s, err := c.LoadSettings(c.cwd())
	if err != nil || !s.InstructionsWarn {
		return ""
	}
	row, ok := c.Instructions(ctx, c.cwd()).Row(harnessName)
	if !ok || !row.Starts() {
		return ""
	}
	return InstructionsWarning(row)
}

// instructionsInfo is the explain document's part about instructions.
func (c *Core) instructionsInfo(ctx context.Context, dir string, warn bool) *engine.InstructionsInfo {
	st := c.Instructions(ctx, dir)
	info := &engine.InstructionsInfo{Source: st.Source, Warn: warn, Harnesses: []engine.InstructionRow{}}
	for _, r := range st.Rows {
		row := engine.InstructionRow{Harness: r.Harness, State: r.State, Reads: r.Reads, Note: r.Note, Fix: r.Fix, File: r.File, Adopt: r.Adopt}
		if r.Starts() {
			row.Warning = InstructionsWarning(r)
		}
		info.Harnesses = append(info.Harnesses, row)
	}
	return info
}

// InstructionsWarning is the one-line warning for a CLI that would start
// without the project's instructions.
func InstructionsWarning(row instructions.Row) string {
	fix := "afk instructions shows what to do"
	switch row.Fix {
	case instructions.FixSync:
		fix = "afk instructions sync fixes it"
	case instructions.FixLink:
		fix = "afk instructions link " + row.File + " fixes it"
	case instructions.FixAdopt:
		fix = "afk instructions adopt " + row.File + " shares them"
		if row.Adopt == instructions.AdoptReplace {
			fix = "afk instructions adopt " + row.File + " --replace shares them"
		}
	}
	return row.Harness + " would start without this project's instructions: it " + row.Note + " (" + fix + ")"
}
