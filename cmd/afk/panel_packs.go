package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/pack"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// The Config tab's keys for packs: pack.<name> for each installed pack
// (↵ checks for an update, x x removes it), a row for a fetched pack or
// update waiting on your yes, and the row that adds one.
const (
	packKey     = "pack."
	packNew     = "pack (add)"
	packInstall = "pack (install "
	packUpdate  = "pack (update "
)

// pendingPacks are the packs fetched from the Config tab and not yet
// installed, by name: the row that installs one shows what it brings,
// and its yes names the commit and hash it showed.
var pendingPacks = struct {
	sync.Mutex
	plans map[string]*pack.Plan
}{plans: map[string]*pack.Plan{}}

func keepPending(name string, p *pack.Plan) {
	pendingPacks.Lock()
	defer pendingPacks.Unlock()
	if old := pendingPacks.plans[name]; old != nil && old != p {
		old.Discard()
	}
	pendingPacks.plans[name] = p
}

func takePending(name, token string) (*pack.Plan, error) {
	pendingPacks.Lock()
	defer pendingPacks.Unlock()
	p := pendingPacks.plans[name]
	if p == nil {
		return nil, errors.New("that fetch is gone; fetch the pack again")
	}
	if token != packToken(p) {
		return nil, errors.New("the pack on screen isn't the one fetched; nothing was changed. Open the Config tab again")
	}
	delete(pendingPacks.plans, name)
	return p, nil
}

// packToken names everything a yes is to: where the pack comes from, the
// branch or tag it will follow, the commit and the files.
func packToken(p *pack.Plan) string {
	return strings.Join([]string{p.URL, p.Ref, p.Commit, p.Integrity}, "\n")
}

func (s panelSource) packManager() *pack.Manager {
	return &pack.Manager{Dir: config.PacksDir(s.c.Home, s.getenv), Lock: config.PathsFor(s.c.Home, s.getenv).Lock}
}

// packRows adds the Packs group: each installed pack, what is waiting on
// a yes, and the add row.
func (s panelSource) packRows(st config.Settings, v *tui.ConfigView, add func(k, val string)) {
	m := s.packManager()
	list, _ := m.List()
	for _, in := range list {
		state, lp := packState(m, in, st.Packs)
		val := packBrings(lp.Contents) + " · " + packRef(in.Version) + " @ " + short(in.Commit)
		if state != "ok" {
			val += " · " + state
		}
		k := packKey + in.Name
		add(k, val)
		v.Edit[k] = tui.ConfigEdit{Action: "check", Remove: k,
			Confirm: "Fetch the newest commit of " + packRef(in.Version) + " from " + in.URL + " and show what changed? Nothing changes until you say yes to the update."}
	}
	pendingPacks.Lock()
	names := sortedStrings(pendingPacks.plans)
	plans := map[string]*pack.Plan{}
	for _, n := range names {
		plans[n] = pendingPacks.plans[n]
	}
	pendingPacks.Unlock()
	for _, n := range names {
		p := plans[n]
		if p.Old == "" {
			k := packInstall + n + ")"
			add(k, "fetched, not installed · ↵ shows what it brings")
			v.Edit[k] = tui.ConfigEdit{Action: "install it", Token: packToken(p), Confirm: packAskText(p, packShadowed(s.c, p.Contents))}
		} else {
			k := packUpdate + n + ")"
			add(k, short(p.Old)+" → "+short(p.Commit)+" · ↵ shows what changes")
			v.Edit[k] = tui.ConfigEdit{Action: "update it", Token: packToken(p), Confirm: packUpdateAsk(p)}
		}
	}
	add(packNew, "↵ to add one")
	v.Edit[packNew] = tui.ConfigEdit{Hint: "the pack's git url, and a branch, tag or commit if you want one: https://github.com/acme/afk-pack v1.2. AFK fetches it and shows what it brings before it is installed"}
}

// packAskText is an add's question, in one paragraph: what the pack is,
// where it comes from and everything it brings.
func packAskText(p *pack.Plan, shadowed map[string]bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Install the pack %s", p.Manifest.Name)
	if p.Manifest.Description != "" {
		fmt.Fprintf(&b, " (%s)", p.Manifest.Description)
	}
	fmt.Fprintf(&b, " from %s, %s, commit %s? It brings %s.", p.URL, packRef(p.Ref), short(p.Commit), packBrings(p.Contents))
	for _, l := range strings.Split(strings.TrimRight(packContentsText(p.Contents, shadowed), "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			b.WriteString(" " + strings.ToUpper(l[:1]) + l[1:] + ".")
		}
	}
	b.WriteString(" " + strings.TrimSpace(packSafety))
	return b.String()
}

func packUpdateAsk(p *pack.Plan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Update the pack %s from commit %s to %s?", p.Manifest.Name, short(p.Old), short(p.Commit))
	if p.Stat != "" {
		lines := strings.Split(p.Stat, "\n")
		fmt.Fprintf(&b, " git: %s.", strings.TrimSpace(lines[len(lines)-1]))
	}
	changes := packChanges(p.Before, p.Contents)
	if len(changes) == 0 {
		b.WriteString(" It brings the same rules and leaderboards as before.")
	}
	for _, c := range changes {
		b.WriteString(" " + c + ".")
	}
	b.WriteString(" " + strings.TrimSpace(packSafety))
	return b.String()
}

// packSet handles the Config tab's pack rows; ok is false for any other
// key.
func (s panelSource) packSet(ctx context.Context, key, value string) (string, bool, error) {
	m := s.packManager()
	switch {
	case key == packNew:
		u, ref := splitPackAdd(value)
		if u == "" {
			return "", true, errors.New("type the pack's git url, and a branch, tag or commit if you want one")
		}
		p, err := m.PlanAdd(ctx, u, ref)
		if err != nil {
			return "", true, err
		}
		keepPending(p.Manifest.Name, p)
		return "fetched " + p.Manifest.Name + " · ↵ on its install row shows what it brings", true, nil
	case strings.HasPrefix(key, packInstall), strings.HasPrefix(key, packUpdate):
		name := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(key, packInstall), packUpdate), ")")
		p, err := takePending(name, value)
		if err != nil {
			return "", true, err
		}
		if err := m.Apply(p); err != nil {
			p.Discard()
			return "", true, err
		}
		return "pack " + name + " is at commit " + short(p.Commit), true, nil
	case strings.HasPrefix(key, packKey):
		name := strings.TrimPrefix(key, packKey)
		p, in, err := m.PlanUpdate(ctx, name)
		if err != nil {
			return "", true, err
		}
		if intact, _ := m.Verify(in); intact && p.Commit == in.Commit && p.SameContent(in.Integrity) {
			p.Discard()
			return name + " is up to date", true, nil
		}
		keepPending(name, p)
		return "fetched " + name + " " + short(p.Commit) + " · ↵ on its update row shows what changes", true, nil
	}
	return "", false, nil
}

// packRemove takes a pack out from the Config tab (x x on its row).
func (s panelSource) packRemove(section string) (string, bool, error) {
	name, ok := strings.CutPrefix(section, packKey)
	if !ok {
		return "", false, nil
	}
	if err := s.packManager().Remove(name); err != nil {
		return "", true, err
	}
	return "pack " + name + " removed", true, nil
}

// splitPackAdd reads the add row: a url, then perhaps a branch, tag or
// commit. A folder path may hold spaces, so a folder that exists is taken
// whole; otherwise the last word is the ref when the rest is a url AFK
// takes.
func splitPackAdd(value string) (url, ref string) {
	v := strings.TrimSpace(value)
	if info, err := os.Stat(v); err == nil && info.IsDir() {
		return v, ""
	}
	if i := strings.LastIndexAny(v, " \t"); i > 0 {
		head, last := strings.TrimSpace(v[:i]), v[i+1:]
		if pack.CheckRef(last) == nil && pack.CheckURL(head) == nil {
			return head, last
		}
	}
	return v, ""
}
