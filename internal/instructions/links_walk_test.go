package instructions

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// A wider walk than TestWalk: projects with links of every kind (to files
// in and out of the project, to nothing, absolute and relative, to
// folders, to AGENTS.md and from it), AFK's own files moved and linked
// back, and a root that is itself reached through a link. After every
// sync, link and adopt it checks what must always hold: nothing outside
// the project changes, no link is replaced, no file someone wrote is
// changed by sync, a plan writes only what it lists, sync is done after
// one run, a fix a row names runs, adopt keeps the text and never leaves
// the source including itself, and a CLI AFK calls ok gets the source from
// the folder its file is really in as well.

func treeSnapshot(dir string) map[string]string {
	out := map[string]string{}
	_ = filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if fi.Mode()&os.ModeSymlink != 0 {
			l, _ := os.Readlink(p)
			out[rel] = "-> " + l
			return nil
		}
		if fi.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		out[rel] = string(b)
		return nil
	})
	return out
}

// getsSource says how the source reaches a reader, by a model that doesn't
// trust the name's folder: "yes" when it holds from the link's folder and
// from the real file's folder, "fragile" when only from one, "no".
func getsSource(root string, r Reader, src string) string {
	t := tree{root: root}
	best := "no"
	for _, n := range r.reads(t) {
		if n == Source {
			return "yes"
		}
		p := filepath.Join(root, filepath.FromSlash(n))
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		k := classify(string(b), []byte(src))
		if k.same || k.current {
			return "yes"
		}
		if r.Include == "" {
			continue
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		realRoot, _ := filepath.EvalSymlinks(root)
		realRel, err := filepath.Rel(realRoot, real)
		if err != nil || strings.HasPrefix(realRel, "..") {
			// outside: only the name's folder can be judged
			if includes(k.body, r.Include, n) && best == "no" {
				best = "fragile"
			}
			continue
		}
		a, b2 := includes(k.body, r.Include, n), includes(k.body, r.Include, filepath.ToSlash(realRel))
		switch {
		case a && b2:
			return "yes"
		case a || b2:
			best = "fragile"
		}
	}
	return best
}

func TestWalkWithLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	// AFK_WALK=<seed> walks from another seed, AFK_WALK_N=<n> more projects.
	seed, projects := int64(1), 250
	fmt.Sscan(os.Getenv("AFK_WALK"), &seed)
	fmt.Sscan(os.Getenv("AFK_WALK_N"), &projects)
	for _, linkedRoot := range []bool{false, true} {
		walkWithLinks(t, seed, projects, linkedRoot)
	}
}

func walkWithLinks(t *testing.T, seed int64, projects int, linkedRoot bool) {
	rng := rand.New(rand.NewSource(seed))
	fails := map[string]int{}
	report := func(key, format string, args ...any) {
		fails[key]++
		if fails[key] > 2 {
			return
		}
		t.Errorf("["+key+"] "+format, args...)
	}
	extra := []string{"docs/rules.md", "notes/copy.md"}
	for it := 0; it < projects; it++ {
		ver := []string{"", "2.1.200", "2.1.332"}[rng.Intn(3)]
		mask := rng.Intn(1 << 13)
		i := 0
		rs := builtin(func(string) bool { i++; return mask&(1<<(i%13)) != 0 }, ver)
		names := append([]string{}, Names(rs)...)
		sort.Strings(names)
		base := t.TempDir()
		root := filepath.Join(base, "proj")
		outside := filepath.Join(base, "outside")
		_ = os.MkdirAll(root, 0o755)
		aroot := root // the root as AFK is given it
		if linkedRoot {
			aroot = filepath.Join(base, "alias")
			if err := os.Symlink("proj", aroot); err != nil {
				t.Skip(err)
			}
		}
		write(t, filepath.Join(outside, "AGENTS.md"), "# OUTSIDE AGENTS\n")
		write(t, filepath.Join(outside, "rules.md"), "# outside rules\n")
		write(t, filepath.Join(outside, "afkcopy.md"), copyOf([]byte("# older\n")))
		// a parent AGENTS.md, which "@../AGENTS.md" from the root would name
		write(t, filepath.Join(base, "AGENTS.md"), "# PARENT AGENTS\n")
		outBefore := treeSnapshot(outside)
		parentBefore, _ := os.ReadFile(filepath.Join(base, "AGENTS.md"))
		var log []string
		note := func(s string) { log = append(log, s) }
		ctx := func() string {
			return fmt.Sprintf("seed %d it %d claude %q\nsteps:\n  %s\nnow:\n%s", seed, it, ver, strings.Join(log, "\n  "), walkDump(root))
		}
		checkOutside := func(what string) {
			now := treeSnapshot(outside)
			for k, v := range outBefore {
				if now[k] != v {
					report("outside", "%s CHANGED A FILE OUTSIDE THE PROJECT: %s\n%s", what, k, ctx())
				}
			}
			if len(now) != len(outBefore) {
				report("outside", "%s CREATED A FILE OUTSIDE THE PROJECT\n%s", what, ctx())
			}
			if b, _ := os.ReadFile(filepath.Join(base, "AGENTS.md")); string(b) != string(parentBefore) {
				report("outside", "%s CHANGED THE PARENT'S AGENTS.md\n%s", what, ctx())
			}
		}
		// hand: every path whose content AFK doesn't call its own, and every link.
		hand := func() map[string]string {
			src, _ := readSource(aroot)
			out := map[string]string{}
			for rel, v := range treeSnapshot(root) {
				if strings.HasPrefix(v, "-> ") || classify(v, src).by != "afk" {
					out[rel] = v
				}
			}
			return out
		}
		for step := 0; step < 9; step++ {
			all := append(append([]string{}, names...), extra...)
			name := names[rng.Intn(len(names))]
			if rng.Intn(6) == 0 {
				name = Source
			}
			p := filepath.Join(root, filepath.FromSlash(name))
			_, lerr := os.Lstat(p)
			switch op := rng.Intn(14); op {
			case 0, 1:
				if lerr != nil {
					if _, err := inProject(aroot, name); err != nil {
						continue
					}
					text := "# rules by " + name + " " + fmt.Sprint(step) + "\n"
					switch rng.Intn(8) {
					case 0:
						if !strings.Contains(name, "/") {
							text = "@AGENTS.md\n" + text
						}
					case 1:
						text = "@" + sourcePath(name) + "\n\n" + text
					case 2:
						text = text + "@[AGENTS.md](" + sourcePath(name) + ")\n"
					}
					if os.MkdirAll(filepath.Dir(p), 0o755) != nil {
						continue
					}
					if os.WriteFile(p, []byte(text), 0o644) != nil {
						continue
					}
					note("user writes " + name + fmt.Sprintf(" %q", text))
				}
			case 2, 3: // links of many kinds
				if lerr == nil {
					continue
				}
				var target, how string
				switch rng.Intn(7) {
				case 0: // outside
					target, how = filepath.Join(outside, []string{"rules.md", "afkcopy.md", "AGENTS.md"}[rng.Intn(3)]), "abs-out"
				case 1: // dangling
					target, how = "nowhere.md", "dangling"
				default:
					var there []string
					for _, n := range all {
						if n == name {
							continue
						}
						if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(n))); err == nil {
							there = append(there, n)
						}
					}
					if len(there) == 0 {
						continue
					}
					tn := there[rng.Intn(len(there))]
					if rng.Intn(3) == 0 {
						target, how = filepath.Join(root, filepath.FromSlash(tn)), "abs"
					} else {
						target, _ = filepath.Rel(filepath.Dir(p), filepath.Join(root, filepath.FromSlash(tn)))
						how = "rel"
					}
				}
				if os.MkdirAll(filepath.Dir(p), 0o755) != nil {
					continue
				}
				if err := os.Symlink(target, p); err != nil {
					continue
				}
				note("user links " + name + " -> " + target + " (" + how + ")")
			case 4:
				if rng.Intn(4) == 0 {
					if os.Remove(filepath.Join(root, Source)) == nil {
						note("user removes AGENTS.md")
					}
					continue
				}
				sp := filepath.Join(root, Source)
				if fi, err := os.Lstat(sp); err != nil || !fi.Mode().IsRegular() {
					continue
				}
				write(t, sp, mustRead(t, sp)+"more "+fmt.Sprint(step)+"\n")
				note("user edits AGENTS.md")
			case 5, 6: // sync
				outBefore = treeSnapshot(outside)
				before := hand()
				stBefore := Scan(aroot, rs)
				plan, err := Plan(aroot, rs)
				if err != nil {
					continue
				}
				var says []string
				planned := map[string]bool{}
				for _, a := range plan {
					says = append(says, a.Says())
					planned[filepath.FromSlash(a.Path)] = true
				}
				note("afk instructions sync: " + strings.Join(says, "; "))
				snap := treeSnapshot(root)
				srcWas, _ := readSource(aroot)
				if _, err := Apply(aroot, plan); err != nil {
					report("syncfail", "SYNC'S OWN PLAN DOES NOT APPLY: %v\n%s", err, ctx())
					continue
				}
				checkOutside("SYNC")
				if srcNow, _ := readSource(aroot); string(srcNow) != string(srcWas) {
					report("syncsource", "SYNC CHANGED WHAT THE SOURCE SAYS\nwas: %q\nnow: %q\n%s", srcWas, srcNow, ctx())
				}
				now := treeSnapshot(root)
				for k, v := range before {
					if now[k] != v {
						report("syncchanged", "SYNC CHANGED A FILE SOMEONE WROTE (or a link): %s\n%s", k, ctx())
					}
				}
				for k, v := range now {
					if snap[k] != v && !planned[k] && !inPlan(root, planned, k) {
						report("syncunplanned", "SYNC WROTE A PATH NOT IN ITS PLAN: %s\n%s", k, ctx())
					}
				}
				if more, _ := Plan(aroot, rs); len(more) != 0 {
					report("syncmore", "SYNC HAS MORE TO DO RIGHT AFTER SYNC: %s\n%s", more[0].Says(), ctx())
				}
				st := Scan(aroot, rs)
				src, _ := readSource(aroot)
				for _, r := range rs {
					if !r.Installed {
						continue
					}
					b, _ := stBefore.Row(r.Harness)
					a, _ := st.Row(r.Harness)
					if b.Fix == FixSync && a.State != OK {
						report("syncnotok", "AFTER SYNC, %s (which sync was to fix) IS %s: %s\n%s", r.Harness, a.State, a.Note, ctx())
					}
					if b.State == OK && a.State != OK {
						report("syncregress", "SYNC TOOK INSTRUCTIONS FROM %s: now %s: %s\n%s", r.Harness, a.State, a.Note, ctx())
					}
					if b.Fix == FixSync && a.State == OK && src != nil {
						if g := getsSource(aroot, r, string(src)); g != "yes" {
							report("syncfragile:"+g, "AFTER SYNC %s IS ok BUT BY THE MODEL GETS THE SOURCE: %s (%s)\n%s", r.Harness, g, a.Note, ctx())
						}
					}
				}
			case 7, 8, 9, 10: // the fix a row names, or any adopt/link
				st := Scan(aroot, rs)
				var cands [][2]string
				for _, r := range st.Rows {
					if r.Fix == FixAdopt || r.Fix == FixLink {
						cands = append(cands, [2]string{r.Fix, r.File})
						// Status offers adopt beside a link only where the
						// source can be written.
						if r.Fix == FixLink && CanAdopt(aroot) {
							cands = append(cands, [2]string{FixAdopt, r.File})
						}
					}
				}
				named := len(cands) > 0
				if !named || rng.Intn(3) == 0 {
					// any listed file someone wrote
					for _, f := range st.Files {
						if f.Path != Source {
							cands = append(cands, [2]string{[]string{FixAdopt, FixLink}[rng.Intn(2)], f.Path})
						}
					}
					named = false
				}
				if len(cands) == 0 {
					continue
				}
				c := cands[rng.Intn(len(cands))]
				was := map[string]string{}
				gets := map[string]string{}
				srcB, _ := readSource(aroot)
				for _, r := range st.Rows {
					was[r.Harness] = r.State
				}
				for _, r := range rs {
					if r.Installed && srcB != nil {
						gets[r.Harness] = getsSource(aroot, r, string(srcB))
					}
				}
				before := ctx()
				outBefore = treeSnapshot(outside)
				snap := treeSnapshot(root)
				var plan []Action
				var err error
				if c[0] == FixLink {
					plan, err = PlanLink(aroot, c[1], rs)
				} else {
					plan, err = PlanAdopt(aroot, c[1], rs, true)
				}
				if err != nil {
					if named {
						msg := err.Error()
						if len(msg) > 60 {
							msg = msg[len(msg)-60:]
						}
						report("fixrefused:"+c[0]+":"+msg, "THE %s A ROW NAMES IS REFUSED: %v\n%s", c[0], err, ctx())
					}
					continue
				}
				var says []string
				planned := map[string]bool{}
				for _, a := range plan {
					says = append(says, a.Says())
					planned[filepath.FromSlash(a.Path)] = true
				}
				note("afk instructions " + c[0] + " " + c[1] + ": " + strings.Join(says, "; "))
				if _, err := Apply(aroot, plan); err != nil {
					report("fixapply", "%s'S OWN PLAN DOES NOT APPLY: %v\n%s", c[0], err, ctx())
					continue
				}
				checkOutside(strings.ToUpper(c[0]))
				now := treeSnapshot(root)
				for k, v := range now {
					if snap[k] != v && !planned[k] && !inPlan(root, planned, k) {
						report("unplanned", "%s WROTE A PATH NOT IN ITS PLAN: %s\n%s", c[0], k, ctx())
					}
				}
				for k, v := range snap {
					if _, ok := now[k]; !ok {
						report("deleted", "%s REMOVED %s (%q)\n%s", c[0], k, v, ctx())
					}
					if strings.HasPrefix(v, "-> ") && now[k] != v {
						report("linkgone", "%s REPLACED THE LINK %s\n%s", c[0], k, ctx())
					}
					if Personal(k) && now[k] != v {
						report("personal", "%s CHANGED A PERSONAL FILE %s\n%s", c[0], k, ctx())
					}
				}
				srcA, _ := readSource(aroot)
				if c[0] == FixAdopt && srcA != nil {
					for _, r := range rs {
						if r.Include != "" && includes(string(srcA), r.Include, Source) {
							report("selfinclude", "AFTER ADOPT AGENTS.md INCLUDES ITSELF (%s's form)\nbefore: %s\n\nafter: %s", r.Harness, before, ctx())
						}
					}
					// the text someone wrote in the adopted file is in the source
					old := snap[filepath.FromSlash(c[1])]
					for _, l := range strings.Split(old, "\n") {
						if strings.HasPrefix(l, "# rules by ") && !strings.Contains(string(srcA), l) {
							report("textlost", "ADOPT LOST THE LINE %q\nbefore: %s\n\nafter: %s", l, before, ctx())
						}
					}
				}
				if more, _ := Plan(aroot, rs); len(more) != 0 && c[0] == FixAdopt {
					report("adoptmore", "SYNC HAS WORK AFTER ADOPT THAT THE PLAN DID NOT SHOW: %s\nbefore: %s\n\nafter: %s", more[0].Says(), before, ctx())
				}
				stA := Scan(aroot, rs)
				for _, r := range rs {
					if !r.Installed {
						continue
					}
					a, _ := stA.Row(r.Harness)
					personal := false
					for _, n := range a.Reads {
						personal = personal || Personal(n)
					}
					if was[r.Harness] == OK && a.State != OK && a.State != None && !personal && (srcB != nil || a.State != Shadowed) {
						report("regress:"+c[0]+":"+a.State, "%s TOOK THE INSTRUCTIONS FROM A CLI THAT HAD THEM: %s is now %s (%s)\nbefore: %s\n\nafter: %s", c[0], r.Harness, a.State, a.Note, before, ctx())
					}
					if srcA != nil && a.State == OK {
						g := getsSource(aroot, r, string(srcA))
						if g != "yes" && (gets[r.Harness] == "yes" || gets[r.Harness] == "") {
							report("fragile:"+c[0]+":"+g, "AFTER %s, %s IS ok (%s) BUT BY THE MODEL GETS THE SOURCE: %s (before: %q)\nbefore: %s\n\nafter: %s", c[0], r.Harness, a.Note, g, gets[r.Harness], before, ctx())
						}
					}
				}
			case 11: // someone edits one of AFK's files
				if lerr != nil || name == Source {
					continue
				}
				if fi, _ := os.Lstat(p); !fi.Mode().IsRegular() || !WrittenByAFK(aroot, name) {
					continue
				}
				write(t, p, mustRead(t, p)+"\nand my own line\n")
				note("user edits AFK's " + name)
			case 12: // someone moves AFK's file away and links the name to it
				if lerr != nil || name == Source {
					continue
				}
				if fi, _ := os.Lstat(p); !fi.Mode().IsRegular() || !WrittenByAFK(aroot, name) {
					continue
				}
				to := extra[rng.Intn(len(extra))]
				tp := filepath.Join(root, filepath.FromSlash(to))
				if _, err := os.Lstat(tp); err == nil {
					continue
				}
				_ = os.MkdirAll(filepath.Dir(tp), 0o755)
				if os.Rename(p, tp) != nil {
					continue
				}
				rel, _ := filepath.Rel(filepath.Dir(p), tp)
				_ = os.Symlink(rel, p)
				note("user moves AFK's " + name + " to " + to + " and links it")
			case 13: // a folder link
				d := []string{".claude", ".github", ".agents", ".qwen"}[rng.Intn(4)]
				dp := filepath.Join(root, d)
				if _, err := os.Lstat(dp); err == nil {
					continue
				}
				target := []string{"cfg/deep/dir", "shared", outside}[rng.Intn(3)]
				if !filepath.IsAbs(target) {
					_ = os.MkdirAll(filepath.Join(root, target), 0o755)
				}
				if os.Symlink(target, dp) == nil {
					note("user links the folder " + d + " -> " + target)
				}
			}
		}
	}
	keys := make([]string, 0, len(fails))
	for k, n := range fails {
		keys = append(keys, fmt.Sprintf("%s=%d", k, n))
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		t.Logf("seed %d, linked root %v: %v", seed, linkedRoot, keys)
	}
}

// inPlan reports whether the path k is a file the plan names: the same
// name with other capitals on a file system that ignores case, where
// Claude.md on disk is the CLAUDE.md the plan wrote, or the same file
// through a linked folder. A plan never names a link, so the file a planned
// name leads to through a link is not planned: a write there went through
// the link.
func inPlan(root string, planned map[string]bool, k string) bool {
	fk, err := os.Lstat(filepath.Join(root, filepath.FromSlash(k)))
	if err != nil {
		return false
	}
	for p := range planned {
		at, err := inProject(root, filepath.ToSlash(p))
		if err != nil {
			continue
		}
		if fp, err := os.Lstat(at); err == nil && os.SameFile(fp, fk) {
			return true
		}
	}
	return false
}
