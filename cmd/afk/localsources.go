package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localsources"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
	"github.com/homelab-0/agent-flow-kit/internal/secrets"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

// Where the lists of local models come from: `afk local sources`, and
// the one view of them that `afk local models`, the Local tab and the
// web UI show.

// sourcesConfig reads [local.sources]; tests replace it.
var sourcesConfig = func() (config.LocalSources, error) {
	home, _ := os.UserHomeDir()
	s, err := config.Resolve(config.Env{Home: home, Getenv: os.Getenv})
	return s.LocalSources, err
}

// hfListNow is the clock of the Hugging Face list; tests replace it.
var hfListNow = time.Now

// lmsPicksURL is where LM Studio's list is read; tests replace it.
var lmsPicksURL = localsources.LMStudioPicksURL

func afkCacheDir() string {
	home, _ := os.UserHomeDir()
	return statedir.CacheDir(home, os.Getenv)
}

// localSources is every source with whether it is on.
func localSources() ([]localsources.Source, error) {
	cfg, err := sourcesConfig()
	if err != nil {
		return nil, fmt.Errorf("AFK's config can't be read, so it can't tell which model sources are on; fix it first (afk config edit): %w", err)
	}
	home, _ := os.UserHomeDir()
	list := localsources.List(cfg, afkCacheDir(), home)
	for i := range list {
		switch list[i].ID {
		case localsources.Registry:
			list[i].URLs = catalogSources
		case localsources.LMStudio:
			list[i].URLs = []string{lmsPicksURL}
		}
	}
	return list, nil
}

// sourceOn reports whether the source id is on; a config that can't be
// read turns nothing on.
func sourceOn(id string) (bool, error) {
	list, err := localSources()
	if err != nil {
		return false, err
	}
	s, _ := localsources.Find(list, id)
	return s.On, nil
}

// loadedCatalog is one catalog source that is on, as read.
type loadedCatalog struct {
	src  localsources.Source
	cat  *localmodels.Catalog
	meta localmodels.Meta
	err  error
}

// errNoCatalog is a machine whose catalogs aren't downloaded yet, and
// errNoCatalogSource one with no catalog of recipes turned on.
var (
	errNoCatalog       = errors.New("no model catalog downloaded yet")
	errNoCatalogSource = errors.New("no catalog of recipes is on")
)

// noRecipesHint says how to get recipes on a machine without them.
const noRecipesHint = "recipes come from a catalog, and none is on here: afk local sources on registry turns the Local AI registry's on"

// loadCatalogs reads every catalog that is on. With fetch, one not
// downloaded yet is downloaded first.
func loadCatalogs(ctx context.Context, list []localsources.Source, fetch bool) []loadedCatalog {
	var out []loadedCatalog
	for _, s := range list {
		if !s.On || !s.IsCatalog() {
			continue
		}
		l := loadedCatalog{src: s}
		l.cat, l.meta, l.err = localsources.LoadCatalog(s)
		if errors.Is(l.err, localsources.ErrNotDownloaded) && fetch {
			l.cat, l.meta, l.err = fetchCatalog(ctx, s)
		}
		out = append(out, l)
	}
	return out
}

func fetchCatalog(ctx context.Context, s localsources.Source) (*localmodels.Catalog, localmodels.Meta, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c, meta, err := localsources.FetchCatalog(ctx, catalogClient, s, catalogNow())
	if err != nil {
		if s.File != "" {
			return nil, meta, fmt.Errorf("couldn't read %s's catalog: %w", s.Name, err)
		}
		return nil, meta, fmt.Errorf("couldn't download %s's catalog from any address (a copy kept before stays as it was):\n%w", s.Name, err)
	}
	return c, meta, nil
}

// loadCatalog is the recipes of every catalog that is on, as one
// catalog, for looking a recipe up by its key: where two catalogs have
// one key, the built-in registry's wins, then the others by id.
func loadCatalog(ctx context.Context, fetch bool) (*localmodels.Catalog, localmodels.Meta, error) {
	list, err := localSources()
	if err != nil {
		return nil, localmodels.Meta{}, err
	}
	ls := loadCatalogs(ctx, list, fetch)
	if len(ls) == 0 {
		return nil, localmodels.Meta{}, errNoCatalogSource
	}
	var (
		merged   *localmodels.Catalog
		meta     localmodels.Meta
		firstErr error
	)
	for _, l := range ls {
		if l.err != nil {
			if firstErr == nil && !errors.Is(l.err, localsources.ErrNotDownloaded) {
				firstErr = l.err
			}
			continue
		}
		if merged == nil {
			if len(ls) == 1 {
				return l.cat, l.meta, nil
			}
			merged = &localmodels.Catalog{Schema: l.cat.Schema, SHA256: l.cat.SHA256,
				Models: map[string]localmodels.Model{}, Builds: map[string]localmodels.Build{}, Cards: map[string]localmodels.Card{}, Recipes: map[string]localmodels.Recipe{}}
			meta = l.meta
		}
		mergeCatalog(merged, l.cat)
	}
	switch {
	case merged != nil:
		return merged, meta, nil
	case firstErr != nil:
		return nil, localmodels.Meta{}, firstErr
	}
	return nil, localmodels.Meta{}, errNoCatalog
}

// mergeCatalog adds src's recipes to dst, each with the model, weights
// and card it names. A recipe is left out when dst has its key already,
// or when dst has another catalog's model, weights or card under a name
// the recipe uses: it would be read with the other catalog's figures.
func mergeCatalog(dst, src *localmodels.Catalog) {
	for k, r := range src.Recipes {
		if _, ok := dst.Recipes[k]; ok {
			continue
		}
		if !sameOrNew(dst.Models, src.Models, r.Model) || !sameOrNew(dst.Builds, src.Builds, r.Weights) || !sameOrNew(dst.Cards, src.Cards, r.Card) {
			continue
		}
		dst.Recipes[k] = r
		copyKey(dst.Models, src.Models, r.Model)
		copyKey(dst.Builds, src.Builds, r.Weights)
		copyKey(dst.Cards, src.Cards, r.Card)
	}
}

// sameOrNew reports whether dst can hold src's entry for k: it has none
// yet, or the same one.
func sameOrNew[V any](dst, src map[string]V, k string) bool {
	have, ok := dst[k]
	if !ok {
		return true
	}
	want, ok := src[k]
	return !ok || reflect.DeepEqual(have, want)
}

func copyKey[V any](dst, src map[string]V, k string) {
	if v, ok := src[k]; ok {
		dst[k] = v
	}
}

// shadowedRecipe names the catalog that has the recipe when the lookup
// catalog left it out (see mergeCatalog), "" when none has it.
func shadowedRecipe(ctx context.Context, key string) string {
	list, err := localSources()
	if err != nil {
		return ""
	}
	for _, l := range loadCatalogs(ctx, list, false) {
		if l.err == nil {
			if _, ok := l.cat.Recipes[key]; ok {
				return l.src.Name
			}
		}
	}
	return ""
}

// modelsOpts is how the view is made: fetch downloads what a source that
// is on hasn't got yet (and a Hugging Face list older than a day).
type modelsOpts struct {
	fetch bool
	// catalogsOnly leaves out what the engines hold and Hugging Face's
	// list, for a question about one recipe.
	catalogsOnly bool
	fit          localmodels.Options
	// machine and infos are the machine and its engines as already
	// read, so a caller that has them doesn't read everything twice; nil
	// reads them.
	machine *hw.Machine
	infos   []localengine.Info
}

// modelsView reads the machine and asks every source that is on.
func modelsView(ctx context.Context, o modelsOpts) (*localsources.View, error) {
	list, err := localSources()
	if err != nil {
		return nil, err
	}
	var m hw.Machine
	if o.machine != nil {
		m = *o.machine
	} else {
		m = probeMachine(ctx)
	}
	v := &localsources.View{Schema: localsources.ViewSchema, ReadAt: m.ReadAt, Sources: list, Catalogs: []localsources.CatalogView{}}
	_, e := engineOps()
	benches := readBenches(e)
	if s, _ := localsources.Find(list, localsources.Installed); s.On && !o.catalogsOnly {
		infos := o.infos
		if infos == nil {
			infos = probeEngines(ctx, e, &m)
		}
		v.Installed = installedView(pulledEngines(ctx, e, infos, benches))
	}
	if s, _ := localsources.Find(list, localsources.HuggingFace); s.On && !o.catalogsOnly {
		v.HuggingFace = hfView(ctx, o.fetch)
	}
	if s, _ := localsources.Find(list, localsources.LMStudio); s.On && !o.catalogsOnly {
		v.LMStudio = lmsView(ctx, o.fetch, m)
	}
	// first is the catalog a recipe key belongs to: the first that has it.
	first := map[string]string{}
	for _, l := range loadCatalogs(ctx, list, o.fetch) {
		cv := localsources.CatalogView{Source: l.src.ID, Name: l.src.Name}
		switch {
		case errors.Is(l.err, localsources.ErrNotDownloaded):
			cv.NotDownloaded = true
		case l.err != nil:
			cv.Error = l.err.Error()
		default:
			r := localmodels.CheckMachine(l.cat, l.meta, m, o.fit)
			r.Source, r.SourceName = l.src.ID, l.src.Name
			for gi := range r.Groups {
				for fi := range r.Groups[gi].Fits {
					if by, ok := first[r.Groups[gi].Fits[fi].Key]; ok {
						r.Groups[gi].Fits[fi].ShadowedBy = by
					}
				}
			}
			for k := range l.cat.Recipes {
				if _, ok := first[k]; !ok {
					first[k] = l.src.Name
				}
			}
			applyBenches(&r, benches, l.cat)
			cv.Report = &r
		}
		v.Catalogs = append(v.Catalogs, cv)
	}
	return v, nil
}

// hfView is the kept Hugging Face list; with fetch, one that is missing
// or older than a day is read again first. A read that fails keeps the
// list AFK had and says why.
func hfView(ctx context.Context, fetch bool) *localsources.HFView {
	dir, now := afkCacheDir(), hfListNow()
	l, err := localsources.LoadHFList(dir)
	hv := &localsources.HFView{}
	if err != nil && !errors.Is(err, localsources.ErrNotDownloaded) {
		hv.Error = err.Error()
	}
	if fetch && l.Stale(now) {
		fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		got, ferr := localsources.FetchHFList(fctx, searchHTTP, dir, hfToken(), now)
		cancel()
		if ferr != nil {
			hv.Error = "couldn't read Hugging Face: " + ferr.Error()
		} else {
			l, hv.Error = got, ""
		}
	}
	hv.Sort, hv.FetchedAt, hv.Repos = l.Sort, l.FetchedAt, l.Repos
	if hv.Repos == nil {
		hv.Repos = []localstore.HFRepo{}
	}
	hv.NotRead = l.FetchedAt.IsZero()
	hv.Stale = !hv.NotRead && l.Stale(now)
	return hv
}

// lmsView is the kept list of LM Studio's picks; with fetch, one that is
// missing or older than a day is read again first. A read that fails
// keeps the list AFK had and says why.
func lmsView(ctx context.Context, fetch bool, m hw.Machine) *localsources.LMSView {
	dir, now := afkCacheDir(), hfListNow()
	home, _ := os.UserHomeDir()
	l, err := localsources.LoadLMSList(dir)
	lv := &localsources.LMSView{Installed: localsources.LMStudioInstalled(home), MemoryBytes: machineMemory(m)}
	if err != nil && !errors.Is(err, localsources.ErrNotDownloaded) {
		lv.Error = err.Error()
	}
	switch {
	case !fetch || !l.Stale(now):
	case localsources.LMSTriedLately(dir, now):
		lv.Error = "LM Studio's list couldn't be read less than an hour ago, so AFK didn't ask again; afk local sources refresh reads it now"
	default:
		fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		got, ferr := localsources.FetchLMSList(fctx, searchHTTP, lmsPicksURL, dir, now)
		cancel()
		if ferr != nil {
			lv.Error = "couldn't read LM Studio's list: " + ferr.Error()
		} else {
			l, lv.Error = got, ""
		}
	}
	lv.FetchedAt, lv.Models = l.FetchedAt, l.Models
	if lv.Models == nil {
		lv.Models = []localsources.LMSModel{}
	}
	lv.NotRead = l.FetchedAt.IsZero()
	lv.Stale = !lv.NotRead && l.Stale(now)
	return lv
}

// machineMemory is the most memory this machine could give one model:
// its RAM and the memory of its GPUs' own, unified memory counted once.
// 0 when the RAM wasn't read.
func machineMemory(m hw.Machine) int64 {
	if m.Memory.Total <= 0 {
		return 0
	}
	total := m.Memory.Total
	if m.Memory.Limit > 0 && m.Memory.Limit < total {
		// A container gets no more than its limit.
		total = m.Memory.Limit
	}
	for _, g := range m.GPUs {
		// Only a GPU that counts for models (afk local hw), as the fit
		// checks have it.
		if g.Counts && g.VRAMKnown && !g.Unified {
			total += g.VRAMTotal
		}
	}
	return total
}

func installedView(engines []pulledEngine) *localsources.InstalledView {
	iv := &localsources.InstalledView{Engines: []localsources.InstalledEngine{}}
	for _, pe := range engines {
		if pe.Note == "not installed" {
			continue
		}
		man, _ := localengine.Lookup(pe.Name)
		ie := localsources.InstalledEngine{Name: pe.Name, Display: man.Display, Running: pe.Running, Note: pe.Note, Models: []localsources.InstalledModel{}}
		if ie.Display == "" {
			ie.Display = pe.Name
		}
		for _, pm := range pe.Models {
			im := localsources.InstalledModel{Name: pm.Name, Status: pm.Status}
			if pm.Check != nil {
				im.Check, im.CheckedAt = pm.Check.text(), pm.Check.At
			}
			if pm.Bench != nil {
				im.Speed = pm.Bench.text()
			}
			if pm.Load != nil {
				im.LoadTime = loadText(*pm.Load)
			}
			ie.Models = append(ie.Models, im)
		}
		iv.Engines = append(iv.Engines, ie)
	}
	return iv
}

// The Hugging Face token: HF_TOKEN in the environment, else what
// local.sources.huggingface_token points at (afk:hf.token in AFK's
// secret store, or a reference to another one). A token that was read
// is kept for a minute, under the reference it came from, so a long
// run (the control panel, afk host) takes up a token stored, replaced
// or forgotten meanwhile, and a store that was locked is asked again.
var hfTokenKept struct {
	// flight is a read of the store under way, and gen counts the times
	// the token was stored or forgotten here.
	flight *hfTokenFlight
	gen    int
	sync.Mutex
	ref string
	val string
	at  time.Time
}

// hfTokenAge is how long a token that was read is used without
// reading it again.
const hfTokenAge = time.Minute

// hfTokenName is the name the token is stored under in AFK's own store.
const hfTokenName = "hf.token"

// hfTokenKey is the setting that says where the token is.
const hfTokenKey = "local.sources.huggingface_token"

func hfToken() string {
	t, _ := hfTokenFrom()
	return t
}

// hfTokenForget drops the kept token, after it was stored or forgotten.
func hfTokenForget() {
	hfTokenKept.Lock()
	hfTokenKept.ref, hfTokenKept.val, hfTokenKept.at = "", "", time.Time{}
	// A read under way began before the change: it isn't kept or joined.
	hfTokenKept.flight = nil
	hfTokenKept.gen++
	hfTokenKept.Unlock()
}

// hfTokenFrom is the token and, when a stored one couldn't be read, why.
func hfTokenFrom() (string, error) {
	if t := os.Getenv("HF_TOKEN"); t != "" {
		return t, nil
	}
	if t := os.Getenv("HUGGING_FACE_HUB_TOKEN"); t != "" {
		return t, nil
	}
	ref := hfTokenRef()
	if ref == "" {
		return "", nil
	}
	hfTokenKept.Lock()
	if hfTokenKept.ref == ref && time.Since(hfTokenKept.at) < hfTokenAge {
		defer hfTokenKept.Unlock()
		return hfTokenKept.val, nil
	}
	// One read of the store at a time for a reference, shared by everyone
	// who asks meanwhile: a token command that hangs is waited for once,
	// not once per caller in turn.
	if f := hfTokenKept.flight; f != nil && f.ref == ref {
		hfTokenKept.Unlock()
		<-f.done
		return f.val, f.err
	}
	f := &hfTokenFlight{ref: ref, done: make(chan struct{})}
	hfTokenKept.flight = f
	gen := hfTokenKept.gen
	hfTokenKept.Unlock()
	f.val, f.err = storedHFToken(ref)
	hfTokenKept.Lock()
	if hfTokenKept.flight == f {
		hfTokenKept.flight = nil
	}
	// A failed read isn't kept: the next call asks the store again. Nor
	// is one the token was changed under.
	if f.err == nil && hfTokenKept.gen == gen {
		hfTokenKept.ref, hfTokenKept.val, hfTokenKept.at = ref, f.val, time.Now()
	}
	hfTokenKept.Unlock()
	close(f.done)
	return f.val, f.err
}

// hfTokenFlight is a read of the token store under way.
type hfTokenFlight struct {
	ref  string
	done chan struct{}
	val  string
	err  error
}

// hfTokenRef is the reference the setting holds, "" when none.
func hfTokenRef() string {
	cfg, err := sourcesConfig()
	if err != nil {
		return ""
	}
	return cfg.HuggingFaceToken
}

// storedHFToken reads the token a reference points at; tests replace it.
var storedHFToken = func(raw string) (string, error) {
	ref, err := config.ParseSecretRef(raw)
	if err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	ctx, cancel := context.WithTimeout(context.Background(), config.SecretTimeout)
	defer cancel()
	return config.ResolveSecret(ctx, ref, config.SecretEnv{Home: home, Getenv: os.Getenv})
}

// hfTokenState says in words where the token comes from, never the
// token. It doesn't read the token: listing the sources must not run a
// command or open a keychain. A reference that is a command or a file
// is named by its kind only, as the web UI's settings do.
func hfTokenState() string {
	switch {
	case os.Getenv("HF_TOKEN") != "":
		return "from HF_TOKEN in the environment"
	case os.Getenv("HUGGING_FACE_HUB_TOKEN") != "":
		return "from HUGGING_FACE_HUB_TOKEN in the environment"
	}
	ref := hfTokenRef()
	switch {
	case ref == "":
		return "none (public repos only; afk local sources token stores one)"
	case strings.HasPrefix(ref, "cmd:"):
		return "set (a command prints it)"
	case strings.HasPrefix(ref, "file:"):
		return "set (read from a file)"
	}
	return "set (" + ref + ")"
}

const sourcesUsage = `afk local sources [--json]        where the lists of models come from
afk local sources on <source>     turn one on
afk local sources off <source>    turn one off; nothing is downloaded from it
afk local sources add <id> <https address or file> [name]
                                  a catalog of your own, in the Local AI
                                  registry's format
afk local sources rm <id>         forget one of your own
afk local sources refresh         read every source that is on again now
afk local sources token           store your Hugging Face token (typed or
                                  piped in, never as an argument)
afk local sources token --clear   forget it

Sources: huggingface (on unless turned off), installed (the models your
engines hold; on unless turned off), lmstudio (LM Studio's staff picks;
on once LM Studio is installed), registry (the Local AI registry's
tested recipes; off unless turned on, or its catalog was downloaded here
before), and catalogs of your own. They are [local.sources] in
config.toml, and the Local tab's Sources view and the web UI change them
too.

The token is optional: it is for gated repos and higher rate limits.
AFK keeps it in its secret store and config.toml holds only where it is
(` + hfTokenKey + ` = "afk:` + hfTokenName + `"; a reference to
1Password or Vault works there too). HF_TOKEN in the environment wins.
`

type sourcesDoc struct {
	Schema  string                `json:"schema"`
	Sources []localsources.Source `json:"sources"`
	// Token says where the Hugging Face token comes from, in words.
	Token string `json:"huggingface_token"`
}

func localSourcesCmd(argv []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "afk:", err)
		return 1
	}
	asJSON := false
	var words []string
	for _, a := range argv {
		switch {
		case a == "--json":
			asJSON = true
		case a == "-h" || a == "--help":
			fmt.Fprint(stdout, sourcesUsage)
			return 0
		case strings.HasPrefix(a, "-") && a != "--clear":
			fmt.Fprintf(stderr, "afk local sources: unknown option %q\n", a)
			return 2
		default:
			words = append(words, a)
		}
	}
	home, _ := os.UserHomeDir()
	paths := config.PathsFor(home, os.Getenv)
	if len(words) > 0 {
		switch words[0] {
		case "on", "off":
			if len(words) != 2 {
				fmt.Fprintf(stderr, "afk local sources %s takes one source\n", words[0])
				return 2
			}
			msg, err := setSource(paths, words[1], words[0] == "on")
			if err != nil {
				return fail(err)
			}
			fmt.Fprintln(stdout, msg)
			return 0
		case "add":
			if len(words) < 3 || len(words) > 4 {
				fmt.Fprintln(stderr, "afk local sources add takes an id and an https address or a file, and maybe a name")
				return 2
			}
			name := ""
			if len(words) == 4 {
				name = words[3]
			}
			msg, err := addCatalogSource(paths, words[1], words[2], name)
			if err != nil {
				return fail(err)
			}
			fmt.Fprintln(stdout, msg)
			return 0
		case "rm", "remove":
			if len(words) != 2 {
				fmt.Fprintln(stderr, "afk local sources rm takes one id")
				return 2
			}
			msg, err := removeCatalogSource(paths, words[1])
			if err != nil {
				return fail(err)
			}
			fmt.Fprintln(stdout, msg)
			return 0
		case "refresh":
			if len(words) != 1 {
				fmt.Fprintln(stderr, "afk local sources refresh takes nothing else")
				return 2
			}
			// What u does in the Local tab: every source that is on is
			// read again now.
			said, err := refreshSources(context.Background())
			if said != "" {
				fmt.Fprintln(stdout, said)
			}
			if err != nil {
				return fail(err)
			}
			return 0
		case "token":
			return hfTokenCmd(words[1:], paths, home, stdout, stderr)
		default:
			fmt.Fprintf(stderr, "afk local sources: unknown command %q\n", words[0])
			return 2
		}
	}
	list, err := localSources()
	if err != nil {
		return fail(err)
	}
	if asJSON {
		return writeJSON(stdout, stderr, sourcesDoc{Schema: "afk-local-sources/1", Sources: list, Token: hfTokenState()})
	}
	w := &errWriter{w: stdout}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tID\tSTATE\tFROM\tLAST READ")
	for _, s := range list {
		state := "off"
		if s.On {
			state = "on"
		}
		read := "-"
		if !s.FetchedAt.IsZero() {
			read = s.FetchedAt.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.Name, s.ID, state, sourceFrom(s), read)
	}
	tw.Flush()
	for _, s := range list {
		if s.Why != "" {
			fmt.Fprintf(w, "%s: %s\n", s.Name, s.Why)
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Hugging Face token:", hfTokenState())
	fmt.Fprintln(w, "afk local sources on|off <id> changes one · afk local sources --help says more")
	if w.err != nil {
		return fail(w.err)
	}
	return 0
}

// sourceFrom is where a source reads from, short.
func sourceFrom(s localsources.Source) string {
	switch {
	case s.File != "":
		return s.File
	case s.ID == localsources.Installed:
		return "this machine's engines"
	case len(s.URLs) > 0:
		return strings.TrimPrefix(strings.TrimPrefix(s.URLs[0], "https://"), "http://")
	}
	return "-"
}

// setSource turns a source on or off in config.toml. Turning a catalog
// on doesn't download it: the next list (or afk local catalog update)
// does.
func setSource(paths config.Paths, id string, on bool) (string, error) {
	list, err := localSources()
	if err != nil {
		return "", err
	}
	s, ok := localsources.Find(list, id)
	if !ok {
		ids := make([]string, 0, len(list))
		for _, x := range list {
			ids = append(ids, x.ID)
		}
		return "", fmt.Errorf("no source %q; there are: %s", id, strings.Join(ids, ", "))
	}
	val := s.SetOff
	if on {
		val = s.SetOn
	}
	if _, err := config.SetKey(paths, s.Setting, val, false); err != nil {
		return "", err
	}
	switch {
	case on && s.IsCatalog() && s.File == "" && s.FetchedAt.IsZero():
		return s.Name + " is on. Its catalog is downloaded the next time models are listed (afk local models), or now with afk local catalog update.", nil
	case on:
		return s.Name + " is on.", nil
	case s.Cache != "" && !s.FetchedAt.IsZero():
		return s.Name + " is off: nothing more is downloaded from it. The copy from before stays in " + s.Cache + " and isn't read.", nil
	}
	if s.Kind == localsources.KindInstalled {
		return s.Name + " is off: the models your engines hold aren't listed. The engines and their models stay as they are.", nil
	}
	if s.File != "" {
		return s.Name + " is off: its file isn't read.", nil
	}
	return s.Name + " is off: nothing is downloaded from it.", nil
}

func addCatalogSource(paths config.Paths, id, where, name string) (string, error) {
	list, err := localSources()
	if err != nil {
		return "", err
	}
	if _, ok := localsources.Find(list, id); ok {
		return "", fmt.Errorf("there is a source %q already", id)
	}
	field := "url"
	if !strings.Contains(where, "://") {
		field = "file"
	}
	if field == "file" {
		// Said now, not at the next list: the file has to be there.
		path := where
		if strings.HasPrefix(path, "~/") {
			home, _ := os.UserHomeDir()
			path = filepath.Join(home, path[2:])
		}
		if filepath.IsAbs(path) {
			st, err := os.Stat(path)
			switch {
			case err != nil:
				return "", fmt.Errorf("%s: no such file", where)
			case !st.Mode().IsRegular():
				return "", fmt.Errorf("%s isn't a file", where)
			}
		}
	}
	key := "local.sources.catalogs." + id
	if _, err := config.SetKey(paths, key+"."+field, where, false); err != nil {
		return "", err
	}
	if name != "" {
		if _, err := config.SetKey(paths, key+".name", name, false); err != nil {
			// Not left half added: the same command works again.
			_, _ = config.RemoveSection(paths, key)
			return "", fmt.Errorf("the catalog wasn't added, as its name can't be saved: %w", err)
		}
	}
	return "Added the catalog " + id + ". afk local models lists its recipes for this machine.", nil
}

func removeCatalogSource(paths config.Paths, id string) (string, error) {
	list, err := localSources()
	if err != nil {
		return "", err
	}
	s, ok := localsources.Find(list, id)
	switch {
	case !ok:
		return "", fmt.Errorf("no source %q", id)
	case s.Builtin:
		return "", fmt.Errorf("%s is built in: afk local sources off %s turns it off", s.Name, id)
	}
	if _, err := config.RemoveSection(paths, "local.sources.catalogs."+id); err != nil {
		return "", err
	}
	if s.Cache != "" {
		_ = os.Remove(s.Cache)
		_ = os.Remove(s.Cache + ".meta")
	}
	return "Forgot the catalog " + id + ".", nil
}

// hfTokenCmd stores the Hugging Face token in AFK's secret store and
// points config.toml at it, or forgets both.
func hfTokenCmd(args []string, paths config.Paths, home string, stdout, stderr io.Writer) int {
	st := secrets.Open(statedir.Dir(home, os.Getenv))
	switch {
	case len(args) == 0:
		defer hfTokenForget()
		return secretRun([]string{"set", hfTokenName, "--for", hfTokenKey}, st, home, paths, stdSecretIO(), stdout, stderr)
	case len(args) == 1 && args[0] == "--clear":
		defer hfTokenForget()
		if _, err := config.SetKey(paths, hfTokenKey, "", false); err != nil {
			fmt.Fprintln(stderr, "afk:", err)
			return 1
		}
		ctx, cancel := context.WithTimeout(context.Background(), secrets.Timeout)
		defer cancel()
		if _, err := st.Delete(ctx, hfTokenName); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			fmt.Fprintf(stderr, "afk: %s no longer names a token, but the stored one couldn't be deleted: %v (afk secret rm %s)\n", hfTokenKey, err, hfTokenName)
			return 1
		}
		fmt.Fprintln(stdout, "The Hugging Face token is forgotten: AFK reads public repos only (HF_TOKEN in the environment still counts).")
		return 0
	}
	fmt.Fprintln(stderr, "afk local sources token takes no value: it is typed or piped in (afk local sources --help)")
	return 2
}
