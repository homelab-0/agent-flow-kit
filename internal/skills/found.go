package skills

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Copy is one CLI's copy of a skill AFK doesn't manage yet.
type Copy struct {
	Harness string `json:"harness"`
	Path    string `json:"path"`
	Hash    string `json:"hash,omitempty"`
	// Why says why this copy can't be imported ("" when it can).
	Why string `json:"why,omitempty"`
}

// FoundSkill is a skill some CLIs hold that isn't one of AFK's central
// skills, with each CLI's copy.
type FoundSkill struct {
	Name   string `json:"name"`
	Copies []Copy `json:"copies"`
	// Differs says the copies aren't all the same; one has to be picked.
	Differs bool `json:"differs"`
	// Why says why none of it can be imported ("" when it can).
	Why string `json:"why,omitempty"`
}

// Found lists the skills in the CLIs' folders that AFK doesn't manage
// and that aren't central skills. It changes nothing.
func (e Env) Found(targets []Target) ([]FoundSkill, error) {
	st, err := e.load()
	if err != nil {
		return nil, err
	}
	central, err := e.CentralSkills()
	if err != nil {
		return nil, err
	}
	isCentral := map[string]bool{}
	for _, n := range central {
		isCentral[n] = true
	}
	by := map[string]*FoundSkill{}
	for _, t := range targets {
		ents, err := os.ReadDir(t.Dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, d := range ents {
			n := d.Name()
			if isCentral[n] || strings.HasPrefix(n, ".") {
				continue
			}
			if _, ok := st.Managed[key(t.Harness, n)]; ok {
				continue
			}
			p := filepath.Join(t.Dir, n)
			c := Copy{Harness: t.Harness, Path: p}
			switch {
			case d.Type()&fs.ModeSymlink != 0:
				// A skill linked in from elsewhere (dotfiles): shown, not followed.
				if fi, err := os.Stat(filepath.Join(p, "SKILL.md")); err != nil || !fi.Mode().IsRegular() {
					continue
				}
				c.Why = "it is a symlink; AFK copies only plain folders"
			case !d.IsDir():
				continue
			default:
				if fi, err := os.Lstat(filepath.Join(p, "SKILL.md")); err != nil {
					continue
				} else if !fi.Mode().IsRegular() {
					c.Why = "its SKILL.md is a symlink"
				}
			}
			if c.Why == "" && !ValidName(n) {
				c.Why = "AFK takes skill names of lowercase letters, digits, . _ and -"
			}
			if c.Why == "" {
				if h, err := Hash(p); err != nil {
					c.Why = err.Error()
				} else {
					c.Hash = h
				}
			}
			f := by[n]
			if f == nil {
				f = &FoundSkill{Name: n}
				by[n] = f
			}
			f.Copies = append(f.Copies, c)
		}
	}
	out := make([]FoundSkill, 0, len(by))
	for _, f := range by {
		hashes := map[string]bool{}
		for _, c := range f.Copies {
			if c.Why == "" {
				hashes[c.Hash] = true
			}
		}
		f.Differs = len(hashes) > 1
		if exists(filepath.Join(e.Central, f.Name)) {
			f.Why = e.Central + " already has a folder called " + f.Name
		}
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Import copies one CLI's copy of a found skill into the central skills,
// and notes every CLI copy identical to it as AFK's. Nothing in any CLI's
// folder changes; a CLI with a different copy keeps it, and skills sync
// shows that copy as a conflict until you decide. from is the CLI whose
// copy wins ("" when every copy is the same).
func (e Env) Import(targets []Target, name, from string) error {
	if !ValidName(name) {
		return fmt.Errorf("%q is not a skill name", name)
	}
	found, err := e.Found(targets)
	if err != nil {
		return err
	}
	var f *FoundSkill
	for i := range found {
		if found[i].Name == name {
			f = &found[i]
		}
	}
	if f == nil {
		return fmt.Errorf("no CLI has a skill called %s that AFK doesn't already manage", name)
	}
	var src *Copy
	for i, c := range f.Copies {
		if from == "" && c.Why == "" || c.Harness == from {
			src = &f.Copies[i]
			break
		}
	}
	switch {
	case f.Why != "":
		return fmt.Errorf("%s can't be imported: %s", name, f.Why)
	case src == nil && from != "":
		return fmt.Errorf("%s has no copy of %s", from, name)
	case src == nil:
		return fmt.Errorf("%s can't be imported: %s", name, f.Copies[0].Why)
	case src.Why != "":
		return fmt.Errorf("%s's copy of %s can't be imported: %s", src.Harness, name, src.Why)
	case f.Differs && from == "":
		return fmt.Errorf("the CLIs' copies of %s differ; pick the one to keep", name)
	}
	lock, err := e.lock()
	if err != nil {
		return err
	}
	defer lock.Release()
	st, err := e.load()
	if err != nil {
		return err
	}
	dst := filepath.Join(e.Central, name)
	if exists(dst) {
		return fmt.Errorf("%s already has a skill called %s", e.Central, name)
	}
	if err := os.MkdirAll(e.Central, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(e.Central, "."+name+".afk-")
	if err != nil {
		return err
	}
	if err := copyDir(src.Path, tmp); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	if h, err := Hash(tmp); err != nil || h != src.Hash {
		os.RemoveAll(tmp)
		return fmt.Errorf("%s changed while it was copied; try again", src.Path)
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	now := e.now().UTC().Format(time.RFC3339)
	for _, c := range f.Copies {
		if c.Why != "" || c.Hash != src.Hash {
			continue
		}
		// Hashed again under the lock: a copy edited since it was listed
		// stays yours.
		if h, err := Hash(c.Path); err == nil && h == src.Hash {
			st.Managed[key(c.Harness, name)] = managed{Hash: h, SyncedAt: now}
		}
	}
	if err := e.save(st); err != nil {
		os.RemoveAll(dst)
		return err
	}
	return nil
}
