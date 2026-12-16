// Package runrec writes the afk-run/1 record of each session to
// ~/.local/state/afk/runs/<id>.json.
package runrec

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Schema is the run record version.
const Schema = "afk-run/1"

// Outcomes a rating may record.
const (
	Solved    = "solved"
	Partly    = "partly"
	WrongPick = "wrong-pick"
)

// Record is one session. Pointer fields are null when not known.
type Record struct {
	Schema       string       `json:"schema"`
	ID           string       `json:"id"`
	StartedAt    string       `json:"started_at"`
	EndedAt      string       `json:"ended_at"`
	Where        string       `json:"where"`
	Route        engine.Route `json:"route"`
	Exit         int          `json:"exit"`
	DurationS    int64        `json:"duration_s"`
	PoolBefore   *int         `json:"pool_before"`
	PoolAfter    *int         `json:"pool_after"`
	FilesChanged *int         `json:"files_changed"`
	Commits      *int         `json:"commits"`
	Outcome      *string      `json:"outcome"`
	// Session is the CLI's own id for the session, when it reported one:
	// what `afk` hands back to the CLI to reopen it.
	Session string `json:"session,omitempty"`
	// Conversation is the id of the run that began the conversation this
	// run is a turn of, and Turn its number in it (1 for that first run).
	// Both are absent for a run that is no part of one.
	Conversation string `json:"conversation,omitempty"`
	Turn         int    `json:"turn,omitempty"`
	// Task is the first saved run across switches, rollovers or patch
	// recovery. Previous is its immediate saved predecessor, if any.
	Task     string `json:"task_id,omitempty"`
	Previous string `json:"previous_run,omitempty"`
	// Checkpoint is a digest only. The private note lives outside runs.
	Checkpoint     string `json:"checkpoint_sha256,omitempty"`
	ResumedFrom    string `json:"resumed_from,omitempty"`
	RecoveryDigest string `json:"recovery_patch_sha256,omitempty"`
	// Evidence records agent activity and optional chat checks. It
	// never enters the verifier, routing scores or ratings.
	Evidence *evidence.Report `json:"evidence,omitempty"`
	// Patch and Base bind verification to the work the run left behind.
	Patch string `json:"patch_sha256,omitempty"`
	Base  string `json:"base_commit,omitempty"`
	Proof *Proof `json:"verification,omitempty"`
	// Handoff is the path of the /switch note this run was sent after,
	// for the first turn of a conversation moved from another CLI.
	Handoff string `json:"handoff,omitempty"`
	// Worktree is the branch (afk/<run>) a run that edited files in a
	// worktree of its own left its changes on, until they are applied or
	// discarded with afk runs.
	Worktree string `json:"worktree,omitempty"`
	// Key is the name of the AFK API key a served run was made with
	// (Where is "serve").
	Key string `json:"key,omitempty"`
	// Race is set on each side of an afk race: which race, which side,
	// the check command's result and, once you chose, whether this side
	// was the one kept.
	Race *Race `json:"race,omitempty"`
	// Adaptive is present only once a single run has finished without
	// becoming a pair. Pending challengers never set it.
	Adaptive *Adaptive `json:"adaptive,omitempty"`
	// Reviews is set on a /second run: the id of the run whose answer it
	// reviewed.
	Reviews string `json:"reviews,omitempty"`
	// PromptHash is a hash of the task as it was sent (see HashPrompt),
	// so the same task sent again can be told apart from a new one. The
	// task itself is not kept.
	PromptHash string `json:"prompt_hash,omitempty"`
	// Title is the task's first line, cut to TitleMax characters, when
	// runs.titles is on (see TitleOf): what the lists of runs show the
	// run as. Absent when the setting is off, and for served calls.
	Title string `json:"title,omitempty"`
	// Pick is set for a run you launched from the route card: "afk" when
	// it was AFK's own pick, "yours" when you picked another row; then
	// PassedOver is the route AFK had picked.
	Pick       string    `json:"pick,omitempty"`
	PassedOver *RouteRef `json:"passed_over,omitempty"`
	// Headless is set for a run in AFK (where "here") that AFK ran itself
	// and read the answer of, so its exit status says how the CLI did. A
	// session AFK handed the terminal to has none: it ends however you
	// quit the CLI.
	Headless bool `json:"headless,omitempty"`
	// Tokens are the tokens the CLI reported for the run, when it reported
	// them; absent when it didn't.
	Tokens *Tokens `json:"tokens,omitempty"`
	// Dir is the folder the run ran in: the one its CLI keeps the session
	// under, so the session can be opened again from there.
	Dir string `json:"dir,omitempty"`
	// Link is the conversation's place in a chain of sessions AFK rolled
	// over one into the next (2 for the first fresh one); absent for a
	// conversation that began on its own. RolledFrom is set on the first
	// turn of a fresh one: the last run of the session it carries on.
	Link       int    `json:"link,omitempty"`
	RolledFrom string `json:"rolled_from,omitempty"`
	// Context is how full the session's context window was when the run
	// ended, as the CLI reported it; absent when it reported nothing.
	Context *Context `json:"context,omitempty"`
}

// Context is a session's context window at the end of a run, as its CLI
// reported it. Window is null when the CLI reported no window size.
type Context struct {
	Used   int  `json:"used"`
	Window *int `json:"window"`
	// Source is where the figures came from ("claude stream", "codex
	// session file").
	Source string `json:"source"`
	// Compactions is how many times the CLI has said it compacted the
	// session so far, this run included.
	Compactions int `json:"compactions"`
}

// Tokens is a run's token counts, as its CLI reported them.
type Tokens struct {
	Input  int `json:"input"`
	Output int `json:"output"`
}

// Picks a run launched from the route card records.
const (
	PickAFK   = "afk"
	PickYours = "yours"
)

// RouteRef names a route: its CLI and model (the canonical model id when
// there is one).
type RouteRef struct {
	Harness string `json:"harness"`
	Model   string `json:"model"`
}

// MinHashed is the shortest task, in characters, HashPrompt hashes: a
// short reply ("yes", "continue") is no task to tell apart, and its hash
// would be easy to guess.
const MinHashed = 16

// HashPrompt is the record's hash of a task: sha256 of the task with the
// white space at either end trimmed, as "sha256:" and 32 hex digits. ""
// for a task shorter than MinHashed characters.
func HashPrompt(prompt string) string {
	p := strings.TrimSpace(prompt)
	if utf8.RuneCountInString(p) < MinHashed {
		return ""
	}
	sum := sha256.Sum256([]byte(p))
	return "sha256:" + hex.EncodeToString(sum[:16])
}

// TitleMax is the most characters a record's title keeps.
const TitleMax = 80

// TitleOf is the title a record keeps for a task: its first line that
// isn't blank, with its white space squeezed, cut to TitleMax characters
// (an ellipsis marks a cut). "" for an empty task.
func TitleOf(prompt string) string {
	for _, line := range strings.Split(prompt, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		if utf8.RuneCountInString(line) <= TitleMax {
			return line
		}
		r := []rune(line)
		return strings.TrimRight(string(r[:TitleMax-1]), " ") + "…"
	}
	return ""
}

// Proof holds a repeated comparison without its shell command or output.
type Proof struct {
	Checkout string `json:"checkout_sha256"`
	Check    string `json:"check_sha256"`
	Patch    string `json:"patch_sha256"`
	Base     string `json:"base"`
	Pairs    int    `json:"pairs"`
	Verdict  string `json:"verdict"`
}

// Adaptive records why the race stopped after one attempt.
type Adaptive struct {
	Verdict   string     `json:"verdict"`
	Reason    string     `json:"reason"`
	Consensus *Consensus `json:"consensus,omitempty"`
	Autopilot *PilotStep `json:"autopilot,omitempty"`
}

// PilotStep describes one bounded attempt on the task's original base.
type PilotStep struct {
	Action    string `json:"action"`
	MaxStarts int    `json:"max_starts"`
	Launched  bool   `json:"launched"`
	// Only numeric results, never the command or output. Omitted for
	// older receipts and checks that were not run.
	Before []int `json:"base_exits,omitempty"`
	After  []int `json:"patch_exits,omitempty"`
}

// Consensus is a decision before a possible second launch. Both records
// get the same anonymous counts, never the order of the blind sides.
type Consensus struct {
	Basis    string `json:"basis"`
	Trials   int    `json:"trials"`
	Rescues  int    `json:"rescues"`
	Excluded int    `json:"excluded"`
}

func (r Record) AdaptiveSolo() bool {
	return r.Where == "race" && r.Race == nil && r.Adaptive != nil && r.Adaptive.Reason != ""
}

// Race is one side of a race between two routes on the same task.
type Race struct {
	ID      string `json:"id"`
	Blind   bool   `json:"blind,omitempty"`
	Verdict string `json:"verdict,omitempty"`
	// Trial captures stable blind checks with --learn, including unchanged
	// outcomes. Only Record.Proof contributes to individual route scores.
	Trial     *Proof     `json:"trial,omitempty"`
	Consensus *Consensus `json:"consensus,omitempty"`
	// Side is "a" or "b"; Other is the other side's run id.
	Side  string `json:"side"`
	Other string `json:"other,omitempty"`
	// Check is the exit status of the race's check command in this side's
	// worktree; absent when no check was given, or it could not start,
	// timed out or was stopped.
	Check *int `json:"check,omitempty"`
	// Kept is absent until you choose, then says whether this side's
	// changes were the ones you kept. Keeping neither sets it false on
	// both sides.
	Kept *bool `json:"kept,omitempty"`
}

// Dir is where run records live: runs in the state folder (AFK_STATE_DIR,
// else $XDG_STATE_HOME/afk, else ~/.local/state/afk).
func Dir() (string, error) {
	home, err := os.UserHomeDir()
	d := DirFor(home, os.Getenv)
	if !filepath.IsAbs(d) {
		// Never a folder relative to here: runs would land in the
		// repository.
		if err == nil {
			err = errors.New("runrec: no state folder (set AFK_STATE_DIR or XDG_STATE_HOME to an absolute path)")
		}
		return "", err
	}
	return d, nil
}

// DirFor is Dir for a given home directory and environment.
func DirFor(home string, getenv func(string) string) string {
	return filepath.Join(statedir.Dir(home, getenv), "runs")
}

// MaxLoad is how many of the newest run records Load reads at most.
const MaxLoad = 5000

// Load reads the run records in dir that ended at or after since, newest
// first (by when the session ended). Placeholders, records of another schema and files
// that don't decode are skipped. A missing dir is no records.
func Load(dir string, since time.Time) []Record {
	recs, _, _ := load(dir, since, MaxLoad)
	return recs
}

// LoadAll is Load without the MaxLoad cap, for a look back over a period
// that newer records must not crowd out.
func LoadAll(dir string, since time.Time) []Record {
	recs, _, _ := load(dir, since, 0)
	return recs
}

// LoadAllCounted is LoadAll for a count that must not come out short
// without saying so. skipped is how many record files touched at or
// after since it had to leave out: ones it couldn't read or decode, or
// of another schema. err is why dir couldn't be listed at all; a
// missing dir is no records and no error.
func LoadAllCounted(dir string, since time.Time) (recs []Record, skipped int, err error) {
	return load(dir, since, 0)
}

func load(dir string, since time.Time, max int) (recs []Record, skipped int, err error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	type file struct {
		name string
		mod  time.Time
	}
	var files []file
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, "r-") || !strings.HasSuffix(n, ".json") {
			continue
		}
		info, err := e.Info()
		if err == nil && info.Mode().IsRegular() && info.Size() == 0 && time.Since(info.ModTime()) > StalePlaceholder {
			// The id a run reserved and never wrote: AFK was killed
			// before it could (a closed pipe, say). Nothing to keep.
			_ = os.Remove(filepath.Join(dir, n))
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.ModTime().Before(since) {
			continue
		}
		files = append(files, file{n, info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	if max > 0 && len(files) > max {
		files = files[:max]
	}
	type rec struct {
		r   Record
		end time.Time
	}
	var got []rec
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f.name))
		if err != nil {
			// One removed since the listing is no longer a record.
			if !errors.Is(err, fs.ErrNotExist) {
				skipped++
			}
			continue
		}
		var r Record
		if json.Unmarshal(b, &r) != nil || r.Schema != Schema {
			skipped++
			continue
		}
		end := f.mod
		if t, err := time.Parse(time.RFC3339, r.EndedAt); err == nil {
			if t.Before(since) {
				continue
			}
			end = t
		}
		got = append(got, rec{r, end})
	}
	// Newest session first, by when it ended: a rating saved later
	// touches the file, so its time isn't the session's.
	sort.SliceStable(got, func(i, j int) bool { return got[i].end.After(got[j].end) })
	out := make([]Record, 0, len(got))
	for _, g := range got {
		out = append(out, g.r)
	}
	if len(out) == 0 {
		return nil, skipped, nil
	}
	return out, skipped, nil
}

// StalePlaceholder is how old an empty reserved record must be before
// load clears it: older than any run or open session, so a live run's
// id is never handed out twice.
const StalePlaceholder = 7 * 24 * time.Hour

// Reserve picks a run id like r-7f3c and claims it in dir at once (an
// empty <id>.json created with O_EXCL), so two sessions starting together
// never share one. The record written later replaces the placeholder.
func Reserve(dir string) (string, error) {
	id, _, err := ReserveTracked(dir)
	return id, err
}

// ReserveTracked also captures the empty file's identity so the
// composer can retry a failed initial write when rating the run.
func ReserveTracked(dir string) (string, os.FileInfo, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	for n := 2; n <= 8; n++ {
		for try := 0; try < 8; try++ {
			b := make([]byte, n)
			if _, err := rand.Read(b); err != nil {
				return "", nil, err
			}
			id := "r-" + hex.EncodeToString(b)
			f, err := os.OpenFile(filepath.Join(dir, id+".json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if errors.Is(err, os.ErrExist) {
				continue
			}
			if err != nil {
				return "", nil, err
			}
			info, err := f.Stat()
			f.Close()
			if err != nil {
				return "", nil, err
			}
			return id, info, nil
		}
	}
	return "", nil, errors.New("no free run id")
}

// Fallback is an id for a session whose record cannot be saved.
func Fallback() string { return fmt.Sprintf("r-%x", time.Now().UnixNano()&0xffffff) }

// Write saves the record atomically, readable only by the user.
func Write(dir string, r Record) (string, error) {
	if r.Schema == "" {
		r.Schema = Schema
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	b = append(b, '\n')
	path := filepath.Join(dir, r.ID+".json")
	tmp, err := os.CreateTemp(dir, "."+r.ID+".*.tmp")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return path, nil
}

// update serializes post-run edits across the composer, web host and
// other AFK processes. A stale in-memory receipt must never replace a
// newer rating or lose the pointer to a private file.
func update(dir, id string, original os.FileInfo, retry *Record, change func(*Record)) (Record, error) {
	if !validID(id) {
		return Record{}, fmt.Errorf("%q is not a run id", id)
	}
	lock, err := statefile.FileLock(dir, filepath.Join(dir, id+".json"))
	if err != nil {
		return Record{}, err
	}
	defer lock.Release()
	r, err := Get(dir, id)
	if err != nil {
		if original == nil || retry == nil || retry.ID != id {
			return Record{}, err
		}
		info, statErr := os.Lstat(filepath.Join(dir, id+".json"))
		if statErr != nil || !info.Mode().IsRegular() || info.Size() != 0 || !os.SameFile(info, original) {
			return Record{}, err
		}
		r = *retry
	}
	change(&r)
	_, err = Write(dir, r)
	return r, err
}

// Rate sets or clears a recorded outcome.
func Rate(dir, id, outcome string) (Record, error) {
	return RateReserved(dir, Record{ID: id}, nil, outcome)
}

// RateReserved can recover only a still-empty placeholder belonging
// to this turn. A published record always takes precedence.
func RateReserved(dir string, rec Record, original os.FileInfo, outcome string) (Record, error) {
	return update(dir, rec.ID, original, &rec, func(r *Record) {
		r.Outcome = nil
		if outcome != "" {
			r.Outcome = &outcome
		}
	})
}

// AttachCheckpoint records where a private note can be found.
func AttachCheckpoint(dir, id, digest string) (Record, error) {
	return update(dir, id, nil, nil, func(r *Record) { r.Checkpoint = digest })
}

func validID(id string) bool {
	return strings.HasPrefix(id, "r-") && !strings.ContainsAny(id, `/\:`) && !strings.Contains(id, "..")
}

// Get reads one record by its id.
func Get(dir, id string) (Record, error) {
	if !validID(id) {
		return Record{}, fmt.Errorf("%q is not a run id", id)
	}
	b, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, fmt.Errorf("run %s: %v", id, err)
	}
	if r.Schema != Schema {
		return Record{}, fmt.Errorf("run %s has schema %q", id, r.Schema)
	}
	if r.ID != id {
		return Record{}, fmt.Errorf("run %s's record names run %q", id, r.ID)
	}
	return r, nil
}

// Stamp formats a time for the record.
func Stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// StatusOf is how a recorded run ended, as the lists of runs say it:
// done when it exited 0, stopped when it was interrupted (exit 130, or
// a turn stopped in AFK), failed otherwise. A session AFK handed the
// terminal to ends however you quit its CLI, so its exit says less.
func StatusOf(r Record) string {
	switch r.Exit {
	case 0:
		return "done"
	case 130:
		return "stopped"
	}
	return "failed"
}
