// Package localmodels decides which local models can run on this machine.
//
// Its source is the Local AI registry's catalog (MIT, by Sybil
// Solutions): one recipe per GPU card and model, each the output of a run
// that passed the registry's checks on that card, with the exact engine
// image, weights and settings it ran with. AFK matches this machine's
// GPUs to the catalog's cards and checks each recipe against what was
// read from the machine (memory, disk, CUDA driver, containers). A GPU
// the catalog has no card for gets recipes from the nearest cards of its
// kind, labelled as AFK's estimate.
package localmodels

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// CatalogSchema is the catalog version this package reads.
const CatalogSchema = "local-ai-registry/catalog/4"

// Sources are where the catalog is downloaded from, tried in order: the
// file in the registry's GitHub repository (what its CI checks), then
// the registry's own API.
var Sources = []string{
	"https://raw.githubusercontent.com/sybil-solutions/local-ai-registry/main/dist/catalog.json",
	"https://local.sybilsolutions.ai/api/v2/catalog.json",
}

// maxCatalog caps a download (the catalog is about 1.5 MB).
const maxCatalog = 64 << 20

// Catalog is the part of the registry's catalog AFK reads.
type Catalog struct {
	Schema  string            `json:"schema"`
	SHA256  string            `json:"sha256"`
	Models  map[string]Model  `json:"models"`
	Builds  map[string]Build  `json:"builds"`
	Cards   map[string]Card   `json:"cards"`
	Recipes map[string]Recipe `json:"recipes"`
}

// Model is one model family member: what it is and what it is good for.
type Model struct {
	Name      string `json:"name"`
	Family    string `json:"family"`
	About     string `json:"about,omitempty"`
	GoodFor   string `json:"good_for,omitempty"`
	HF        string `json:"hf,omitempty"`
	Released  string `json:"released,omitempty"`
	Reasoning bool   `json:"reasoning"`
	Vision    bool   `json:"vision"`
	AA        *AA    `json:"aa,omitempty"`
}

// AA is a model's Artificial Analysis intelligence index, as the
// registry copied it.
type AA struct {
	Index     float64 `json:"index"`
	Name      string  `json:"name,omitempty"`
	At        string  `json:"at,omitempty"`
	Estimated bool    `json:"estimated"`
}

// Build is one set of weights at a pinned revision.
type Build struct {
	Format string  `json:"format"`
	SizeGB float64 `json:"size_gb"`
}

// Card is one GPU model, and the recipes tested on it.
type Card struct {
	Name      string  `json:"name"`
	Vendor    string  `json:"vendor"`
	Backend   string  `json:"backend"`
	VRAMGB    float64 `json:"vram_gb"`
	Bandwidth float64 `json:"bandwidth_gb_s"`
	Match     struct {
		Names         []string `json:"names"`
		UnifiedMemory bool     `json:"unifiedMemory,omitempty"`
	} `json:"match"`
	Picks  []string `json:"picks"`
	More   []string `json:"more"`
	Setups []Setup  `json:"setups"`
}

// Setup is one way to run the card: alone, several in one machine, or
// across machines. Picks come first, best first.
type Setup struct {
	Cards    int      `json:"cards"`
	Machines int      `json:"machines"`
	Label    string   `json:"label"`
	VRAMGB   float64  `json:"vram_gb"`
	Picks    []string `json:"picks"`
	More     []string `json:"more"`
}

// Recipe is one model on one card, exactly as it ran.
type Recipe struct {
	Card    string  `json:"card"`
	Engine  string  `json:"engine"`
	Model   string  `json:"model"`
	Weights string  `json:"weights"`
	Proof   []Proof `json:"proof"`
	Launch  Launch  `json:"launch"`
}

// PrintV starts every fingerprint: the version of the list of fields it
// is made from. A record with another version's print can't be compared.
const PrintV = "1:"

// Fingerprint names what a recipe runs: its card, engine, model, weights
// and the parts of its launch that decide what is started, not the runs
// behind it or its notes. Two recipes under one key in different
// catalogs, or one whose launch changed, differ in it. The fields are
// listed here rather than taken from Launch whole, so a field Launch
// gains later doesn't change every print, and the catalog's raw parts
// are re-encoded so their spacing and key order don't count.
func (r Recipe) Fingerprint() string {
	l := r.Launch
	b, _ := json.Marshal(struct {
		Card, Engine, Model, Weights, Backend, Kind string
		Cards, Machines, Ctx, Seqs                  int
		Image                                       *string
		Build, LaunchWeights, Entrypoint, Config    any
		Args, Command, Flags                        []string
		Env                                         map[string]string
		Shm                                         string
		Port                                        int
	}{r.Card, r.Engine, r.Model, r.Weights, l.Backend, l.Kind, l.Cards, l.Machines, l.Ctx, l.Seqs, l.Image,
		canon(l.Build), canon(l.Weights), canon(l.Entrypoint), canon(l.Config), l.Args, l.Command, l.Flags, l.Env, l.Shm, l.Port})
	sum := sha256.Sum256(b)
	return PrintV + hex.EncodeToString(sum[:8])
}

// canon is raw JSON as a value, which marshals with sorted keys.
func canon(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	return v
}

// Proof is one run behind a recipe.
type Proof struct {
	At       *string  `json:"at"`
	On       string   `json:"on"`
	Gates    string   `json:"gates"`
	TPS      *float64 `json:"tps"`
	GPU      string   `json:"gpu,omitempty"`
	Legacy   bool     `json:"legacy,omitempty"`
	Reported bool     `json:"reported,omitempty"`
	Proxy    string   `json:"proxy,omitempty"`
	// Failed names a check the run failed (the registry keeps some
	// such runs, marked).
	Failed string `json:"failed,omitempty"`
	// Claims are what a publisher says its launch does, for a reported
	// run; the registry checked none of them.
	Claims string `json:"claims,omitempty"`
	Src    string `json:"src,omitempty"`
}

// Launch is the rendered launch: how the recipe is started.
type Launch struct {
	Backend  string  `json:"backend"`
	Kind     string  `json:"kind,omitempty"` // "host" runs on the machine; otherwise a container
	Cards    int     `json:"cards,omitempty"`
	Machines int     `json:"machines,omitempty"`
	Ctx      int     `json:"ctx"`
	Seqs     int     `json:"seqs"`
	Image    *string `json:"image"`
	// Build is an image built from source at a pinned commit, for a
	// recipe with no image to pull.
	Build   json.RawMessage `json:"build,omitempty"`
	Args    []string        `json:"args,omitempty"`
	Command []string        `json:"command,omitempty"`
	Install string          `json:"install,omitempty"`
	MinCUDA *float64        `json:"min_cuda,omitempty"`
	Needs   *Needs          `json:"needs,omitempty"`
	Vision  bool            `json:"vision"`
	// Weights is what the recipe downloads: a list of sets (or one
	// set), each a Hugging Face repo at a pinned revision, read by
	// localstore.ParseWeights.
	Weights json.RawMessage `json:"weights,omitempty"`
	Source  string          `json:"source,omitempty"`
	Setup   string          `json:"setup,omitempty"`
	// A container launch: the entrypoint (a string or a list), its
	// environment, extra container flags, /dev/shm's size, the port the
	// server listens on inside, and a file to put in the container.
	Entrypoint json.RawMessage   `json:"entrypoint,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Flags      []string          `json:"flags,omitempty"`
	Shm        string            `json:"shm,omitempty"`
	Port       int               `json:"port,omitempty"`
	Config     json.RawMessage   `json:"config,omitempty"`
	// Prepare are steps the publisher runs before the launch; AFK
	// doesn't run them.
	Prepare json.RawMessage `json:"prepare,omitempty"`
}

// Built says the recipe builds its image from source.
func (l Launch) Built() bool { return l.built() }

func (l Launch) built() bool {
	b := bytes.TrimSpace(l.Build)
	return len(b) > 0 && !bytes.Equal(b, []byte("null"))
}

// Needs is what a recipe needs of the machine besides the card.
type Needs struct {
	HostRAMGB   float64 `json:"host_ram_gb,omitempty"`
	DiskGB      float64 `json:"disk_gb,omitempty"`
	FastStorage string  `json:"fast_storage,omitempty"`
	CPUs        int     `json:"cpus,omitempty"`
}

// Meta is what AFK keeps about the catalog it downloaded.
type Meta struct {
	URL       string    `json:"url"`
	FetchedAt time.Time `json:"fetched_at"`
	SHA256    string    `json:"sha256"`
	Bytes     int       `json:"bytes"`
}

// CachePath is where the downloaded catalog is kept, in the folder AFK
// keeps its caches in (statedir.CacheDir, beside config.toml); its Meta
// sits beside it.
func CachePath(cacheDir string) string { return filepath.Join(cacheDir, "local-ai-catalog.json") }

func metaPath(p string) string { return p + ".meta" }

// trailer is the catalog's own sha256: the last key of the compact,
// key-sorted document.
var trailer = regexp.MustCompile(`,"sha256":"([0-9a-f]{64})"\}\n?$`)

// Parse reads a catalog and checks it: its schema, and its sha256 over
// the document without that key (as the registry writes it).
func Parse(raw []byte) (*Catalog, error) {
	m := trailer.FindSubmatchIndex(raw)
	if m == nil {
		return nil, errors.New("not a Local AI registry catalog: no sha256 at its end")
	}
	body := append(append([]byte{}, raw[:m[0]]...), '}')
	sum := sha256.Sum256(body)
	want := string(raw[m[2]:m[3]])
	if hex.EncodeToString(sum[:]) != want {
		return nil, errors.New("the catalog's sha256 doesn't match its content")
	}
	var c Catalog
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("reading the catalog: %w", err)
	}
	if c.Schema != CatalogSchema {
		return nil, fmt.Errorf("catalog schema %q: AFK reads %s", clean(c.Schema), CatalogSchema)
	}
	// The sha256 shows the file is whole, not who wrote it: nothing from
	// it reaches a terminal or page with control characters in it.
	sanitize(reflect.ValueOf(&c).Elem())
	return &c, nil
}

// Load reads the catalog kept at path. A missing one is os.ErrNotExist.
func Load(path string) (*Catalog, Meta, error) {
	// A catalog can be a file the user named: only a regular file of a
	// catalog's size is read.
	st, err := os.Stat(path)
	if err != nil {
		return nil, Meta{}, err
	}
	if !st.Mode().IsRegular() {
		return nil, Meta{}, fmt.Errorf("%s isn't a file", path)
	}
	if st.Size() > maxCatalog {
		return nil, Meta{}, fmt.Errorf("%s is %d MB, more than a catalog can be (%d MB)", path, st.Size()>>20, maxCatalog>>20)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, Meta{}, err
	}
	c, err := Parse(raw)
	if err != nil {
		return nil, Meta{}, fmt.Errorf("%s: %w", path, err)
	}
	var meta Meta
	if b, err := os.ReadFile(metaPath(path)); err == nil {
		_ = json.Unmarshal(b, &meta)
	}
	if meta.SHA256 != c.SHA256 {
		// The file was put there some other way: say only what it is.
		meta = Meta{SHA256: c.SHA256, Bytes: len(raw)}
		if fi, err := os.Stat(path); err == nil {
			meta.FetchedAt = fi.ModTime().UTC()
		}
	}
	return c, meta, nil
}

// Fetch downloads the catalog from the first source that gives a valid
// one and keeps it at path. A catalog that fails its checks never
// replaces the one kept.
func Fetch(ctx context.Context, client *http.Client, sources []string, path string, now time.Time) (*Catalog, Meta, error) {
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second, CheckRedirect: httpsRedirects}
	}
	var errs []error
	for _, url := range sources {
		raw, err := get(ctx, client, url)
		if err == nil {
			var c *Catalog
			if c, err = Parse(raw); err == nil {
				meta := Meta{URL: url, FetchedAt: now.UTC(), SHA256: c.SHA256, Bytes: len(raw)}
				if err := statefile.WriteFile(path, raw); err != nil {
					return nil, Meta{}, err
				}
				mb, _ := json.MarshalIndent(meta, "", "  ")
				if err := statefile.WriteJSON(metaPath(path), mb); err != nil {
					return nil, Meta{}, err
				}
				return c, meta, nil
			}
		}
		errs = append(errs, fmt.Errorf("%s: %w", url, err))
		if ctx.Err() != nil {
			break
		}
	}
	return nil, Meta{}, errors.Join(errs...)
}

func get(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalog+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxCatalog {
		return nil, fmt.Errorf("larger than %d MiB", maxCatalog>>20)
	}
	return raw, nil
}

// clean drops control characters (C0, C1, DEL) and Unicode format
// characters (bidi overrides) from a string.
func clean(s string) string {
	if strings.IndexFunc(s, unsafeRune) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if unsafeRune(r) {
			return -1
		}
		return r
	}, s)
}

func unsafeRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

// sanitize cleans every string in v, map keys included.
func sanitize(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		if v.CanSet() {
			v.SetString(clean(v.String()))
		}
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			sanitize(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				sanitize(v.Field(i))
			}
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return // raw JSON, never shown
		}
		for i := range v.Len() {
			sanitize(v.Index(i))
		}
	case reflect.Map:
		if v.IsNil() {
			return
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			k := reflect.New(v.Type().Key()).Elem()
			k.Set(iter.Key())
			sanitize(k)
			e := reflect.New(v.Type().Elem()).Elem()
			e.Set(iter.Value())
			sanitize(e)
			out.SetMapIndex(k, e)
		}
		v.Set(out)
	}
}

// httpsRedirects follows a redirect only to an https address, five at
// most: a catalog asked for over https isn't then read over http.
func httpsRedirects(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("redirected to %s, which isn't https", req.URL.Redacted())
	}
	return nil
}
