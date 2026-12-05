package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/pack"
)

const packHelp = `Usage: afk pack [list] [--json]
       afk pack add <git url> [--ref <branch, tag or commit>] [-y]
       afk pack show <name>
       afk pack update [<name>] [-y]
       afk pack remove <name>

A pack is someone else's setup in a git repository: route rules that can
only narrow routing (rules.toml) and leaderboards fetched over https
without a key (bench.toml), with an afk-pack.toml that names it. A pack
holds data, never a program. Your own config.toml wins over it.

add fetches the pack and shows what it brings before installing it.
afk.lock pins it by commit and by a hash of its files. update fetches
the newest commit of the same branch or tag and shows what changed
before applying it; with no name it checks every pack. -y accepts without asking (needed when afk isn't
running in a terminal).
`

// isPackCommand says whether argv is afk pack: "pack" alone or with one
// of its own words after it, so "pack my bags for the trip" stays a
// prompt.
func isPackCommand(argv []string) bool {
	if len(argv) == 0 || (argv[0] != "pack" && argv[0] != "packs") {
		return false
	}
	if len(argv) == 1 {
		return true
	}
	rest := argv[2:]
	// A url or a flag after list, show, remove or update is a mistyped
	// command, never a prompt: taken for one, -y would start it unasked.
	// afk pack says what it takes.
	switch argv[1] {
	case "list", "show", "remove", "update":
		if slices.ContainsFunc(rest, isFlagOrURL) {
			return true
		}
	}
	switch argv[1] {
	case "-h", "--help", "help":
		return len(argv) == 2
	case "list", "--json":
		return len(rest) == 0 || (argv[1] == "list" && len(rest) == 1 && rest[0] == "--json")
	case "show":
		return len(rest) == 1 && config.PackNameRE.MatchString(rest[0])
	case "remove":
		// A quoted name is a line of afk.lock whose name isn't a pack's,
		// as afk pack list shows it.
		return len(rest) == 1 && (config.PackNameRE.MatchString(rest[0]) || strings.HasPrefix(rest[0], `"`))
	case "add":
		f, err := parsePackFlags(rest)
		if err == nil && len(f.names) == 1 && pack.CheckURL(f.names[0]) == nil {
			return true
		}
		// Words no prompt has (a url, a flag): a mistyped pack add, said
		// as one. Taken for a prompt, -y would even start it unasked.
		return slices.ContainsFunc(rest, looksLikeCommandArg)
	case "update":
		// One name at most, so "pack update the readme please" stays a
		// prompt.
		f, err := parsePackFlags(rest)
		if err != nil || len(f.names) > 1 || f.ref != "" {
			return false
		}
		for _, n := range f.names {
			if !config.PackNameRE.MatchString(n) {
				return false
			}
		}
		return true
	}
	return false
}

// isFlagOrURL says whether a word is a flag or a url, as a command is
// given one. A dash on its own ("the old tests - they're stale") is a word
// of a prompt.
func isFlagOrURL(a string) bool {
	return a != "-" && a != "--" && strings.HasPrefix(a, "-") || strings.Contains(a, "://")
}

// looksLikeCommandArg says whether a word is a url or a flag: something a
// command was given, not a word of a prompt.
func looksLikeCommandArg(a string) bool {
	return strings.Contains(a, "://") || strings.HasPrefix(a, "-") || strings.Contains(a, "::") ||
		pack.CheckURL(a) == nil || strings.HasPrefix(a, "./") || strings.HasPrefix(a, "~/")
}

type packFlags struct {
	ref   string
	yes   bool
	names []string
}

func parsePackFlags(argv []string) (packFlags, error) {
	var f packFlags
	for i := 0; i < len(argv); i++ {
		switch a := argv[i]; {
		case a == "-y" || a == "--yes":
			f.yes = true
		case a == "--ref" && i+1 < len(argv):
			f.ref = argv[i+1]
			i++
		case strings.HasPrefix(a, "--ref="):
			f.ref = strings.TrimPrefix(a, "--ref=")
		case strings.HasPrefix(a, "-"):
			return f, fmt.Errorf("%s is not a flag of afk pack", a)
		default:
			f.names = append(f.names, a)
		}
	}
	return f, pack.CheckRef(f.ref)
}

func packManager(c *core.Core) *pack.Manager {
	paths := config.PathsFor(c.Home, c.Getenv)
	return &pack.Manager{Dir: config.PacksDir(c.Home, c.Getenv), Lock: paths.Lock}
}

func packCmd(argv []string, stdout, stderr io.Writer) int {
	c := core.New()
	m := packManager(c)
	tty := term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
	in := bufio.NewReader(os.Stdin)
	ask := func(q string) bool {
		fmt.Fprint(stdout, q+" [y/N] ")
		ans, _ := in.ReadString('\n')
		ans = strings.ToLower(strings.TrimSpace(ans))
		return ans == "y" || ans == "yes"
	}
	return packRun(context.Background(), m, c, argv, stdout, stderr, tty, ask)
}

func packRun(ctx context.Context, m *pack.Manager, c *core.Core, argv []string, stdout, stderr io.Writer, tty bool, ask func(string) bool) int {
	sub := "list"
	if len(argv) > 0 {
		sub = argv[0]
	}
	switch sub {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, packHelp)
		return 0
	case "list", "--json":
		var opts []string
		if len(argv) > 1 {
			opts = argv[1:]
		}
		for _, a := range opts {
			if a != "--json" {
				fmt.Fprintf(stderr, "afk pack list: unknown option %s (afk pack --help; to send the line to a CLI as a prompt: afk -- pack ...)\n", a)
				return 2
			}
		}
		return packList(m, c, slices.Contains(argv, "--json"), stdout, stderr)
	case "show", "remove":
		if len(argv) != 2 || strings.HasPrefix(argv[1], "-") {
			fmt.Fprintf(stderr, "afk pack %s takes one pack name, nothing else (afk pack --help; to send the line to a CLI as a prompt: afk -- pack ...)\n", sub)
			return 2
		}
	}
	switch sub {
	case "show":
		return packShow(m, c, argv[1], stdout, stderr)
	case "remove":
		if err := m.Remove(argv[1]); err != nil {
			fmt.Fprintln(stderr, "afk pack:", err)
			return 1
		}
		fmt.Fprintf(stdout, "pack %s removed\n", argv[1])
		return 0
	case "add":
		f, err := parsePackFlags(argv[1:])
		if err != nil || len(f.names) != 1 {
			fmt.Fprintln(stderr, "afk pack add takes one git url, and --ref and -y (to send it to a CLI as a prompt: afk -- pack add ...)")
			return 2
		}
		if err := pack.CheckURL(f.names[0]); err != nil {
			fmt.Fprintln(stderr, "afk pack:", err, "(to send it to a CLI as a prompt: afk -- pack add ...)")
			return 2
		}
		fmt.Fprintf(stdout, "fetching %s…\n", f.names[0])
		p, err := m.PlanAdd(ctx, f.names[0], f.ref)
		if err != nil {
			fmt.Fprintln(stderr, "afk pack:", err)
			return 1
		}
		defer p.Discard()
		fmt.Fprint(stdout, packPlanText(p, packShadowed(c, p.Contents)))
		if !packAccept(f.yes, tty, ask, "Install the pack "+p.Manifest.Name+"?", stdout, stderr) {
			return 1
		}
		if err := m.Apply(p); err != nil {
			fmt.Fprintln(stderr, "afk pack:", err)
			return 1
		}
		fmt.Fprintf(stdout, "pack %s installed at commit %s\n", p.Manifest.Name, short(p.Commit))
		return 0
	case "update":
		f, err := parsePackFlags(argv[1:])
		if err != nil {
			fmt.Fprintln(stderr, "afk pack:", err)
			return 2
		}
		if len(f.names) > 1 || len(f.names) == 1 && !config.PackNameRE.MatchString(f.names[0]) {
			fmt.Fprintln(stderr, "afk pack update takes at most one pack name, and -y (afk pack --help; to send the line to a CLI as a prompt: afk -- pack ...)")
			return 2
		}
		if f.ref != "" {
			fmt.Fprintln(stderr, "afk pack update follows the branch or tag the pack was added with; to change it, remove the pack and add it again with --ref")
			return 2
		}
		names := f.names
		if len(names) == 0 {
			list, err := m.List()
			if err != nil {
				fmt.Fprintln(stderr, "afk pack:", err)
				return 1
			}
			for _, p := range list {
				names = append(names, p.Name)
			}
			if len(names) == 0 {
				fmt.Fprintln(stdout, "No packs installed.")
				return 0
			}
		}
		code := 0
		for _, name := range names {
			if packUpdateOne(ctx, m, c, name, f.yes, tty, ask, stdout, stderr) != 0 {
				code = 1
			}
		}
		return code
	}
	fmt.Fprint(stderr, packHelp)
	return 2
}

func packUpdateOne(ctx context.Context, m *pack.Manager, c *core.Core, name string, yes, tty bool, ask func(string) bool, stdout, stderr io.Writer) int {
	p, in, err := m.PlanUpdate(ctx, name)
	if err != nil {
		fmt.Fprintf(stderr, "afk pack: %s: %v\n", name, err)
		return 1
	}
	defer p.Discard()
	if intact, _ := m.Verify(in); intact && p.Commit == in.Commit && p.SameContent(in.Integrity) {
		fmt.Fprintf(stdout, "%s is up to date (commit %s)\n", name, short(p.Commit))
		return 0
	}
	fmt.Fprint(stdout, packUpdateText(p, in))
	if !packAccept(yes, tty, ask, "Update the pack "+name+"?", stdout, stderr) {
		return 1
	}
	if err := m.Apply(p); err != nil {
		fmt.Fprintf(stderr, "afk pack: %s: %v\n", name, err)
		return 1
	}
	fmt.Fprintf(stdout, "pack %s updated to commit %s\n", name, short(p.Commit))
	return 0
}

func packAccept(yes, tty bool, ask func(string) bool, q string, stdout, stderr io.Writer) bool {
	switch {
	case yes:
		return true
	case !tty:
		fmt.Fprintln(stderr, "afk pack: nothing changed; run it again with -y to accept")
		return false
	case ask(q):
		return true
	}
	fmt.Fprintln(stdout, "nothing changed")
	return false
}

// packRef is how a pack's ref is shown: the default branch when it was
// added without --ref.
func packRef(v string) string {
	if v == "" {
		return "default branch"
	}
	return v
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

// packBrings is "2 route rules, 1 leaderboard", or "nothing AFK reads".
func packBrings(c config.PackContents) string {
	var parts []string
	plural := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	if n := len(c.Rules); n > 0 {
		parts = append(parts, plural(n, "route rule", "route rules"))
	}
	if n := len(c.Bench); n > 0 {
		parts = append(parts, plural(n, "leaderboard", "leaderboards"))
	}
	if len(parts) == 0 {
		return "nothing AFK reads yet"
	}
	return strings.Join(parts, ", ")
}

// packContentsText lists a pack's rules and leaderboards, one a line.
func packContentsText(c config.PackContents, shadowed map[string]bool) string {
	var b strings.Builder
	for _, ru := range c.Rules {
		note := ""
		if shadowed["rule:"+ru.Name] {
			note = " (yours of the same name wins)"
		}
		fmt.Fprintf(&b, "  rule %q: %s%s\n", ru.Name, ruleSummary(ru), note)
	}
	for _, id := range sortedStrings(c.Bench) {
		s := c.Bench[id]
		note := ""
		if shadowed["bench:"+id] {
			note = " (yours of the same id wins)"
		}
		label := id
		if s.Name != "" {
			label += " (" + s.Name + ")"
		}
		fmt.Fprintf(&b, "  leaderboard %s: %s%s\n", label, benchSummary(s), note)
	}
	return b.String()
}

// benchSummary is a pack leaderboard and every setting that changes how
// AFK reads its scores, so a yes is a yes to all of them.
func benchSummary(s config.BenchCustom) string {
	parts := []string{s.URL}
	if len(s.Tasks) > 0 {
		parts = append(parts, "for "+strings.Join(s.Tasks, ", "))
	}
	if s.Weight != nil {
		parts = append(parts, "weight "+strconv.FormatFloat(*s.Weight, 'f', -1, 64))
	}
	if s.Lower != nil && *s.Lower {
		parts = append(parts, "lower scores are better")
	}
	for _, kv := range [][2]string{{"format", s.Format}, {"rows", s.Rows}, {"model", s.Model}, {"score", s.Score}} {
		if kv[1] != "" {
			parts = append(parts, kv[0]+" "+kv[1])
		}
	}
	if s.Enabled != nil && !*s.Enabled {
		parts = append(parts, "off")
	}
	return strings.Join(parts, " · ")
}

func sortedStrings[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// packShadowed names what a pack brings that your own config.toml
// already has under the same name: yours is the one used.
func packShadowed(c *core.Core, pc config.PackContents) map[string]bool {
	out := map[string]bool{}
	paths := config.PathsFor(c.Home, c.Getenv)
	f, err := config.Load(paths.Config)
	if err != nil || !f.Exists {
		return out
	}
	for _, ru := range f.Config.Route.Rules {
		out["rule:"+ru.Name] = true
	}
	for id := range f.Config.Bench.Custom {
		out["bench:"+id] = true
	}
	return out
}

const packSafety = "A pack brings data only: rules that can only narrow routing, and leaderboards fetched over https without a key. Your own config.toml wins over it.\n"

func packPlanText(p *pack.Plan, shadowed map[string]bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "pack     %s\n", p.Manifest.Name)
	if p.Manifest.Description != "" {
		fmt.Fprintf(&b, "         %s\n", p.Manifest.Description)
	}
	fmt.Fprintf(&b, "from     %s (%s), commit %s\n", p.URL, packRef(p.Ref), short(p.Commit))
	fmt.Fprintf(&b, "brings   %s\n", packBrings(p.Contents))
	b.WriteString(packContentsText(p.Contents, shadowed))
	// File names are plain text (config.PackHash refuses any other), so
	// none can move the cursor over what is printed above.
	fmt.Fprintf(&b, "files    %s\n", strings.Join(p.Files, ", "))
	b.WriteString(packSafety)
	return b.String()
}

// packUpdateText says what an update changes: the commits, git's diff
// stat, and the rules and leaderboards it adds, changes and takes out.
func packUpdateText(p *pack.Plan, in pack.Installed) string {
	var b strings.Builder
	fmt.Fprintf(&b, "pack     %s\n", p.Manifest.Name)
	fmt.Fprintf(&b, "commit   %s → %s\n", short(in.Commit), short(p.Commit))
	switch {
	case p.Stat != "":
		for _, l := range strings.Split(p.Stat, "\n") {
			b.WriteString("         " + strings.TrimSpace(l) + "\n")
		}
	case in.Commit != p.Commit:
		b.WriteString("         the installed commit isn't in the new history (was the branch rewritten?), so git can't say which files changed\n")
	default:
		b.WriteString("         same commit, but the files on disk no longer match afk.lock; updating puts them back\n")
	}
	changes := packChanges(p.Before, p.Contents)
	if len(changes) == 0 {
		b.WriteString("brings   the same rules and leaderboards as before\n")
	} else {
		b.WriteString("changes\n")
		for _, l := range changes {
			b.WriteString("  " + l + "\n")
		}
	}
	b.WriteString(packSafety)
	return b.String()
}

func packChanges(before, after config.PackContents) []string {
	var out []string
	old := map[string]config.RouteRule{}
	for _, ru := range before.Rules {
		old[ru.Name] = ru
	}
	now := map[string]bool{}
	for _, ru := range after.Rules {
		now[ru.Name] = true
		prev, had := old[ru.Name]
		switch {
		case !had:
			out = append(out, fmt.Sprintf("+ rule %q: %s", ru.Name, ruleSummary(ru)))
		case !reflect.DeepEqual(prev, ru):
			out = append(out, fmt.Sprintf("~ rule %q: %s (was: %s)", ru.Name, ruleSummary(ru), ruleSummary(prev)))
		}
	}
	for _, ru := range before.Rules {
		if !now[ru.Name] {
			out = append(out, fmt.Sprintf("- rule %q", ru.Name))
		}
	}
	for _, id := range sortedStrings(after.Bench) {
		prev, had := before.Bench[id]
		switch {
		case !had:
			out = append(out, "+ leaderboard "+id+": "+benchSummary(after.Bench[id]))
		case !reflect.DeepEqual(prev, after.Bench[id]):
			out = append(out, "~ leaderboard "+id+": "+benchSummary(after.Bench[id])+" (was: "+benchSummary(prev)+")")
		}
	}
	for _, id := range sortedStrings(before.Bench) {
		if _, ok := after.Bench[id]; !ok {
			out = append(out, "- leaderboard "+id)
		}
	}
	return out
}

// packState is how an installed pack stands: "ok", "changed on disk"
// when its files no longer hash to afk.lock's, or why it can't be read.
func packState(m *pack.Manager, in pack.Installed, loaded []config.Pack) (string, config.Pack) {
	var lp config.Pack
	if in.Problem != "" {
		return "can't be used: " + in.Problem, lp
	}
	for _, p := range loaded {
		if p.Name == in.Name {
			lp = p
		}
	}
	if lp.Err != "" {
		return "brings nothing: " + lp.Err, lp
	}
	ok, err := m.Verify(in)
	switch {
	case err != nil:
		return "can't be read: " + err.Error(), lp
	case !ok:
		return "changed on disk since it was installed (afk pack update " + in.Name + " installs it again)", lp
	}
	return "ok", lp
}

func packList(m *pack.Manager, c *core.Core, asJSON bool, stdout, stderr io.Writer) int {
	list, err := m.List()
	if err != nil {
		fmt.Fprintln(stderr, "afk pack:", err)
		return 1
	}
	loaded, _ := config.LoadPacks(config.PathsFor(c.Home, c.Getenv), m.Dir)
	if asJSON {
		type row struct {
			Name        string   `json:"name"`
			Description string   `json:"description,omitempty"`
			URL         string   `json:"url"`
			Ref         string   `json:"ref"`
			Commit      string   `json:"commit"`
			Integrity   string   `json:"integrity"`
			State       string   `json:"state"`
			Rules       []string `json:"rules"`
			Bench       []string `json:"leaderboards"`
		}
		out := struct {
			Schema string `json:"schema"`
			Dir    string `json:"dir"`
			Packs  []row  `json:"packs"`
		}{"afk-packs/1", m.Dir, []row{}}
		for _, in := range list {
			st, lp := packState(m, in, loaded)
			r := row{Name: in.Name, Description: lp.Description, URL: in.URL, Ref: in.Version, Commit: in.Commit, Integrity: in.Integrity, State: st, Rules: []string{}, Bench: []string{}}
			for _, ru := range lp.Contents.Rules {
				r.Rules = append(r.Rules, ru.Name)
			}
			r.Bench = append(r.Bench, sortedStrings(lp.Contents.Bench)...)
			out.Packs = append(out.Packs, r)
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if enc.Encode(out) != nil {
			return 1
		}
		return 0
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "No packs. afk pack add <git url> brings one in, and shows what it holds first.")
		return 0
	}
	for _, in := range list {
		st, lp := packState(m, in, loaded)
		fmt.Fprintf(stdout, "%s  %s @ %s (%s)\n", in.Name, in.URL, short(in.Commit), packRef(in.Version))
		if lp.Description != "" {
			fmt.Fprintf(stdout, "    %s\n", lp.Description)
		}
		fmt.Fprintf(stdout, "    brings %s · %s\n", packBrings(lp.Contents), st)
	}
	return 0
}

func packShow(m *pack.Manager, c *core.Core, name string, stdout, stderr io.Writer) int {
	in, ok, err := m.Find(name)
	if err != nil {
		fmt.Fprintln(stderr, "afk pack:", err)
		return 1
	}
	if !ok {
		fmt.Fprintf(stderr, "afk pack: no pack called %s is installed\n", name)
		return 1
	}
	loaded, _ := config.LoadPacks(config.PathsFor(c.Home, c.Getenv), m.Dir)
	st, lp := packState(m, in, loaded)
	fmt.Fprintf(stdout, "pack       %s\n", in.Name)
	if lp.Description != "" {
		fmt.Fprintf(stdout, "           %s\n", lp.Description)
	}
	fmt.Fprintf(stdout, "from       %s (%s)\n", in.URL, packRef(in.Version))
	fmt.Fprintf(stdout, "commit     %s\n", in.Commit)
	fmt.Fprintf(stdout, "integrity  %s\n", in.Integrity)
	fmt.Fprintf(stdout, "installed  %s\n", in.InstalledAt.Format("2006-01-02 15:04 MST"))
	fmt.Fprintf(stdout, "folder     %s\n", tildePath(lp.Dir))
	fmt.Fprintf(stdout, "state      %s\n", st)
	fmt.Fprintf(stdout, "brings     %s\n", packBrings(lp.Contents))
	fmt.Fprint(stdout, packContentsText(lp.Contents, packShadowed(c, lp.Contents)))
	return 0
}
