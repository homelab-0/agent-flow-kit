package instructions

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func walkDump(root string) string {
	var out []string
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if fi.Mode()&os.ModeSymlink != 0 {
			l, _ := os.Readlink(p)
			out = append(out, rel+" -> "+l)
			return nil
		}
		b, _ := os.ReadFile(p)
		s := string(b)
		if i := strings.Index(s, " sha256:"); i >= 0 && strings.HasPrefix(s, markPrefix) {
			j := strings.Index(s, "-->")
			s = s[:i] + " …" + s[j:]
		}
		out = append(out, rel+" = "+fmt.Sprintf("%q", s))
		return nil
	})
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// walkHand are the files in the project that are someone's own: every
// regular file AFK doesn't call its own, and every link.
func walkHand(root string, names []string) map[string]string {
	src, _ := readSource(root)
	out := map[string]string{}
	for _, n := range names {
		p := filepath.Join(root, filepath.FromSlash(n))
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			l, _ := os.Readlink(p)
			out[n] = "-> " + l
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if classify(string(b), src).by != "afk" {
			out[n] = string(b)
		}
	}
	return out
}

// walkRounds is how many projects TestWalk walks. Each is seven random
// steps; 15,000 of them take a quarter of a minute and were run on this
// code. The suite keeps enough to catch the classes found that way.
const walkRounds = 600

// The project is walked through what people do to it (write a file, link
// one to another, edit the source, edit one of AFK's files) and what AFK
// does (sync, link, adopt), with the built-in manifests. After each of
// AFK's steps the promises are checked.
func TestWalk(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	fails := map[string]bool{}
	report := func(key, format string, args ...any) {
		if fails[key] || len(fails) >= 10 {
			return
		}
		fails[key] = true
		t.Errorf(format, args...)
	}
	for it := 0; it < walkRounds; it++ {
		ver := []string{"", "2.1.200", "2.1.332"}[rng.Intn(3)]
		mask := rng.Intn(1 << 13)
		i := 0
		rs := builtin(func(string) bool { i++; return mask&(1<<(i%13)) != 0 }, ver)
		var inst []string
		for _, r := range rs {
			if r.Installed {
				inst = append(inst, r.Harness)
			}
		}
		names := append([]string(nil), Names(rs)...)
		sort.Strings(names)
		root := t.TempDir()
		if oneFile(root, ".", ".") && func() bool {
			write(t, filepath.Join(root, "x"), "")
			_, err := os.Stat(filepath.Join(root, "X"))
			return err == nil
		}() {
			t.Skip("case-insensitive")
		}
		_ = os.Remove(filepath.Join(root, "x"))
		var log []string
		note := func(s string) { log = append(log, s) }
		ctx := func() string {
			return fmt.Sprintf("claude %q, installed %v\nsteps:\n  %s\nnow:\n%s", ver, inst, strings.Join(log, "\n  "), walkDump(root))
		}
		for step := 0; step < 7; step++ {
			name := names[rng.Intn(len(names))]
			p := filepath.Join(root, filepath.FromSlash(name))
			_, lerr := os.Lstat(p)
			switch op := rng.Intn(9); op {
			case 0, 1: // someone writes a file
				if lerr == nil {
					continue
				}
				write(t, p, "# rules by "+name+" "+fmt.Sprint(step)+"\n")
				note("user writes " + name)
			case 2: // someone links a name to another file that is there
				if lerr == nil || name == Source {
					continue
				}
				var there []string
				for _, n := range names {
					if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(n))); err == nil && fi.Mode().IsRegular() && n != name {
						there = append(there, n)
					}
				}
				if len(there) == 0 {
					continue
				}
				target := there[rng.Intn(len(there))]
				rel, _ := filepath.Rel(filepath.Dir(p), filepath.Join(root, filepath.FromSlash(target)))
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				if err := os.Symlink(rel, p); err != nil {
					t.Skip(err)
				}
				note("user links " + name + " -> " + target)
			case 3: // the source is edited
				sp := filepath.Join(root, Source)
				if fi, err := os.Lstat(sp); err != nil || !fi.Mode().IsRegular() {
					continue
				}
				write(t, sp, mustRead(t, sp)+"more "+fmt.Sprint(step)+"\n")
				note("user edits AGENTS.md")
			case 4, 5: // afk instructions sync
				hand := walkHand(root, names)
				plan, err := Plan(root, rs)
				if err != nil {
					continue
				}
				var says []string
				for _, a := range plan {
					says = append(says, a.Says())
				}
				note("afk instructions sync: " + strings.Join(says, "; "))
				if _, err := Apply(root, plan); err != nil {
					report("syncfail", "SYNC'S OWN PLAN DOES NOT APPLY: %v\n%s", err, ctx())
					break
				}
				for n, was := range hand {
					if now := walkHand(root, names)[n]; now != was {
						report("syncchanged", "SYNC CHANGED A FILE SOMEONE WROTE: %s\n%s", n, ctx())
					}
				}
				if more, _ := Plan(root, rs); len(more) != 0 {
					report("syncmore", "SYNC HAS MORE TO DO RIGHT AFTER SYNC: %s\n%s", more[0].Says(), ctx())
				}
			case 6, 7: // the fix a row names
				st := Scan(root, rs)
				var rows []Row
				for _, r := range st.Rows {
					if r.Fix == FixAdopt || r.Fix == FixLink {
						rows = append(rows, r)
					}
				}
				if len(rows) == 0 {
					continue
				}
				row := rows[rng.Intn(len(rows))]
				was := map[string]string{}
				for _, r := range st.Rows {
					was[r.Harness] = r.State
				}
				if row.Fix == FixLink && rng.Intn(2) == 0 {
					plan, err := PlanLink(root, row.File, rs)
					if err != nil {
						report("linkerr", "THE LINK A ROW NAMES IS REFUSED: %v (%s: %s)\n%s", err, row.Harness, row.Note, ctx())
						continue
					}
					note("afk instructions link " + row.File + " (for " + row.Harness + ")")
					if _, err := Apply(root, plan); err != nil {
						report("linkapply", "LINK'S PLAN DOES NOT APPLY: %v\n%s", err, ctx())
						continue
					}
					if after, _ := Scan(root, rs).Row(row.Harness); after.State != OK {
						report("linknotok", "AFTER THE LINK ITS ROW NAMED, %s IS %s (%s)\n%s", row.Harness, after.State, after.Note, ctx())
					}
					continue
				}
				plan, err := PlanAdopt(root, row.File, rs, true)
				if err != nil {
					report("adopterr:"+row.Fix, "THE ADOPT A ROW NAMES IS REFUSED: %v (%s: %s)\n%s", err, row.Harness, row.Note, ctx())
					continue
				}
				var says []string
				for _, a := range plan {
					says = append(says, a.Says())
				}
				before := ctx()
				note("afk instructions adopt " + row.File + " --replace: " + strings.Join(says, "; "))
				if _, err := Apply(root, plan); err != nil {
					report("adoptapply", "ADOPT'S OWN PLAN DOES NOT APPLY: %v\n%s", err, ctx())
					continue
				}
				more, err := Plan(root, rs)
				if err != nil {
					report("adoptplan", "SYNC CAN'T PLAN AFTER ADOPT: %v\n%s", err, ctx())
					continue
				}
				if len(more) != 0 {
					report("adoptmore", "SYNC HAS WORK AFTER ADOPT THAT THE PLAN DID NOT SHOW: %s\nbefore: %s\n\nafter: %s", more[0].Says(), before, ctx())
					if _, err := Apply(root, more); err != nil {
						report("adoptthensyncfail", "...AND THAT SYNC FAILS: %v\n%s", err, ctx())
					}
				}
				for _, r := range Scan(root, rs).Rows {
					personal := false
					for _, n := range r.Reads {
						personal = personal || Personal(n)
					}
					if was[r.Harness] == OK && (r.State == Stale || r.State == Missing) && !personal {
						report("adoptregress", "ADOPT TOOK THE INSTRUCTIONS FROM A CLI THAT HAD THEM: %s is now %s (%s)\nbefore: %s\n\nafter: %s", r.Harness, r.State, r.Note, before, ctx())
					}
				}
			case 8: // someone edits one of AFK's files
				if lerr != nil || name == Source {
					continue
				}
				if fi, _ := os.Lstat(p); !fi.Mode().IsRegular() || !WrittenByAFK(root, name) {
					continue
				}
				write(t, p, mustRead(t, p)+"\nand my own line\n")
				note("user edits AFK's " + name)
			}
		}
	}
}
