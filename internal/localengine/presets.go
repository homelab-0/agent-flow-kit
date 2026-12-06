package localengine

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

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

// validPresetID keeps an id to what a section header and hf-repo value
// can hold.
func validPresetID(id string) bool {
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
	if !validPresetID(id) {
		return false, fmt.Errorf("%q isn't a llama.cpp model id (owner/repo:quant)", id)
	}
	ps, err := Presets(e)
	if err != nil {
		return false, err
	}
	changed := false
	kept := ps[:0]
	found := false
	for _, p := range ps {
		if p.ID == id {
			found = true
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
	if err := setPending(e, id, true); err != nil {
		return false, err
	}
	return true, statefile.WriteFile(PresetFile(e), []byte(b.String()))
}

func pendingFile(e Env) string { return PresetFile(e) + ".pending.json" }

// PresetPending is whether id's preset changed since llama.cpp last
// started, so the running router may not hold it yet.
func PresetPending(e Env, id string) bool {
	var ids []string
	if b, err := os.ReadFile(pendingFile(e)); err == nil {
		_ = json.Unmarshal(b, &ids)
	}
	return slices.Contains(ids, id)
}

func setPending(e Env, id string, on bool) error {
	var ids []string
	if b, err := os.ReadFile(pendingFile(e)); err == nil {
		_ = json.Unmarshal(b, &ids)
	}
	if on == slices.Contains(ids, id) {
		return nil
	}
	if on {
		ids = append(ids, id)
	} else {
		ids = slices.DeleteFunc(ids, func(x string) bool { return x == id })
	}
	b, _ := json.Marshal(ids)
	return statefile.WriteFile(pendingFile(e), b)
}

// PresetApplied marks id's preset as read: llama.cpp was seen running
// it at the preset's context.
func PresetApplied(e Env, id string) { _ = setPending(e, id, false) }

// PresetsRead marks every preset as read: llama.cpp (re)started with the
// file as it is now.
func PresetsRead(e Env) {
	_ = os.Remove(pendingFile(e))
}
