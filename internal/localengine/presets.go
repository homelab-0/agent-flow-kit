package localengine

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Preset is one model llama.cpp's router runs AFK's way: the model from
// the cache, loaded at Ctx tokens of context.
type Preset struct {
	ID  string // the router's id, owner/repo:quant
	Ctx int
}

// Presets reads AFK's preset file.
func Presets(e Env) ([]Preset, error) {
	f, err := os.Open(PresetFile(e))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Preset
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			out = append(out, Preset{ID: strings.TrimSuffix(strings.TrimPrefix(line, "["), "]")})
		case len(out) > 0 && strings.HasPrefix(line, "ctx-size"):
			if _, v, ok := strings.Cut(line, "="); ok {
				out[len(out)-1].Ctx, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
	}
	return out, sc.Err()
}

// ValidPresetID keeps an id to what a section header and hf-repo value
// can hold: owner/repo, with an optional :quant.
func ValidPresetID(id string) bool {
	if id == "" || len(id) > 200 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:", r)) {
			return false
		}
	}
	return strings.Count(id, "/") == 1
}

// SetPreset adds or changes id's preset (ctx 0 removes it) and reports
// whether the file changed.
func SetPreset(e Env, id string, ctx int) (bool, error) {
	if !ValidPresetID(id) {
		return false, fmt.Errorf("%q isn't a llama.cpp model id (owner/repo:quant)", id)
	}
	// One lock for the preset file and its marks, so two AFK processes
	// never drop each other's sections.
	unlock, err := lockPending(e)
	if err != nil {
		return false, err
	}
	defer unlock()
	ps, err := Presets(e)
	if err != nil {
		return false, err
	}
	changed := false
	kept := ps[:0]
	found := false
	was := 0
	for _, p := range ps {
		if p.ID == id {
			found, was = true, p.Ctx
			if ctx == 0 {
				changed = true
				continue
			}
			if p.Ctx != ctx {
				p.Ctx, changed = ctx, true
			}
		}
		kept = append(kept, p)
	}
	if !found && ctx > 0 {
		kept, changed = append(kept, Preset{ID: id, Ctx: ctx}), true
	}
	if !changed {
		return false, nil
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].ID < kept[j].ID })
	var b strings.Builder
	b.WriteString("# Written by AFK: the models it set up for llama.cpp's router,\n# each loaded at the context it checked. afk local rm removes one.\n")
	for _, p := range kept {
		fmt.Fprintf(&b, "\n[%s]\nhf-repo = %s\nctx-size = %d\nload-on-startup = false\n", p.ID, p.ID, p.Ctx)
	}
	if err := os.MkdirAll(filepath.Dir(PresetFile(e)), 0o700); err != nil {
		return false, err
	}
	// The running router read the file when it started: until it starts
	// again, this model's live context may still be the old one.
	if err := setPendingLocked(e, id, true, was); err != nil {
		return false, err
	}
	return true, statefile.WriteFile(PresetFile(e), []byte(b.String()))
}

func pendingFile(e Env) string { return PresetFile(e) + ".pending.json" }

// readPending reads the unread presets, each with the context the
// running router last had for it (0: none). Older AFK wrote a plain
// list of ids, which reads as "context unknown".
func readPending(e Env) map[string]int {
	m := map[string]int{}
	b, err := os.ReadFile(pendingFile(e))
	if err != nil {
		return m
	}
	if json.Unmarshal(b, &m) == nil {
		return m
	}
	var ids []string
	if json.Unmarshal(b, &ids) == nil {
		for _, id := range ids {
			m[id] = 0
		}
	}
	return m
}

// PendingKnown says whether AFK can read its marks: false when the file
// is there but can't be read or parsed, so any preset may have changed.
func PendingKnown(e Env) bool {
	b, err := os.ReadFile(pendingFile(e))
	if os.IsNotExist(err) {
		return true
	}
	if err != nil {
		return false
	}
	var m map[string]int
	if json.Unmarshal(b, &m) == nil {
		return true
	}
	var ids []string
	return json.Unmarshal(b, &ids) == nil
}

// PresetPending is whether id's preset changed since llama.cpp last
// started, so the running router may not hold it yet.
func PresetPending(e Env, id string) bool {
	_, ok := readPending(e)[id]
	return ok
}

// PresetPendingFrom is PresetPending plus the context id's preset had
// before AFK changed it (0 when it had none or AFK doesn't know): a
// router that hasn't read the file still loads at that one.
func PresetPendingFrom(e Env, id string) (int, bool) {
	was, ok := readPending(e)[id]
	return was, ok
}

// lockPending serializes changes to the pending file, so two AFK
// processes never drop each other's marks.
func lockPending(e Env) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(pendingFile(e)), 0o700); err != nil {
		return nil, err
	}
	l, err := statefile.Acquire(pendingFile(e)+".lock", 10*time.Second, time.Minute)
	if err != nil {
		return nil, err
	}
	return l.Release, nil
}

func setPending(e Env, id string, on bool, was int) error {
	unlock, err := lockPending(e)
	if err != nil {
		return err
	}
	defer unlock()
	return setPendingLocked(e, id, on, was)
}

// setPendingLocked is setPending for a caller that holds lockPending.
func setPendingLocked(e Env, id string, on bool, was int) error {
	m := readPending(e)
	_, have := m[id]
	if on == have {
		// Already unread: the router still has the context from before
		// the first change, so that's the one kept.
		return nil
	}
	if on {
		m[id] = was
	} else {
		delete(m, id)
	}
	b, _ := json.Marshal(m)
	return statefile.WriteFile(pendingFile(e), b)
}

// PresetApplied marks id's preset as read: llama.cpp was seen running
// it at a context other than its old one.
func PresetApplied(e Env, id string) { _ = setPending(e, id, false, 0) }

// PresetsRead marks every preset as read: llama.cpp (re)started with the
// file as it is now.
func PresetsRead(e Env) {
	if unlock, err := lockPending(e); err == nil {
		defer unlock()
	}
	_ = os.Remove(pendingFile(e))
}
