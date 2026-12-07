package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

// A pack is someone else's setup, brought in with afk pack add: a git
// repository with an afk-pack.toml and files of the kinds AFK already
// reads. A pack holds data, never a program. This version reads two
// kinds from a pack:
//
//   - rules.toml: [[route.rule]] blocks, which can only narrow routing,
//     like every rule;
//   - bench.toml: [bench.custom.<id>] leaderboards fetched over https,
//     without a key (a pack never gets one of your secrets) and without a
//     local file.
//
// Your own config.toml always wins: a rule or a source of yours with the
// same name is the one used.

// PackFile is the file at the root of a pack.
const PackFile = "afk-pack.toml"

// PackManifest is afk-pack.toml.
type PackManifest struct {
	// Name is the pack's name, as AFK lists it and keeps it.
	Name        string `toml:"name"`
	Description string `toml:"description,omitempty"`
}

// PackContents is what a pack brings.
type PackContents struct {
	Rules []RouteRule
	Bench map[string]BenchCustom
}

// Pack is one installed pack as Resolve read it.
type Pack struct {
	PackManifest
	Dir      string
	Contents PackContents
	// Err is why the pack couldn't be read; it then brings nothing.
	Err string
}

// PackNameRE is what a pack's name may be.
var PackNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// MaxPackFile is the largest file AFK reads from a pack.
const MaxPackFile = 1 << 20

// PacksDir is where packs are kept: $XDG_DATA_HOME/afk/packs, or
// ~/.local/share/afk/packs.
func PacksDir(home string, getenv func(string) string) string {
	return filepath.Join(DataDir(home, getenv), "packs")
}

// DataDir is AFK's data folder: $XDG_DATA_HOME/afk, or
// ~/.local/share/afk.
func DataDir(home string, getenv func(string) string) string {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	data := getenv("XDG_DATA_HOME")
	if data == "" || !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "afk")
}

// readPackFile reads a regular file in a pack: never through a symbolic
// link, never past MaxPackFile. A missing file is nil.
func readPackFile(dir, name string) ([]byte, error) {
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	if info.Size() > MaxPackFile {
		return nil, fmt.Errorf("%s is larger than %d bytes", name, MaxPackFile)
	}
	return os.ReadFile(path)
}

// ReadPack reads the pack in dir and checks everything in it, as strictly
// as config.toml is checked.
func ReadPack(dir string) (PackManifest, PackContents, error) {
	var m PackManifest
	var c PackContents
	b, err := readPackFile(dir, PackFile)
	if err != nil {
		return m, c, err
	}
	if b == nil {
		return m, c, fmt.Errorf("no %s at the top of the pack", PackFile)
	}
	if err := toml.NewDecoder(bytes.NewReader(b)).DisallowUnknownFields().Decode(&m); err != nil {
		return m, c, fmt.Errorf("%s: %v", PackFile, err)
	}
	if !PackNameRE.MatchString(m.Name) {
		return m, c, fmt.Errorf("%s: name is lower-case letters, digits and dashes, at most 32", PackFile)
	}
	if len(m.Description) > 300 || !packText(m.Description) {
		return m, c, fmt.Errorf("%s: description is one line of at most 300 bytes", PackFile)
	}
	if b, err = readPackFile(dir, "rules.toml"); err != nil {
		return m, c, err
	} else if b != nil {
		var doc struct {
			Route struct {
				Rules []RouteRule `toml:"rule"`
			} `toml:"route"`
		}
		if err := toml.NewDecoder(bytes.NewReader(b)).DisallowUnknownFields().Decode(&doc); err != nil {
			return m, c, fmt.Errorf("rules.toml: %v", err)
		}
		if len(doc.Route.Rules) > MaxRules {
			return m, c, fmt.Errorf("rules.toml: at most %d rules", MaxRules)
		}
		seen := map[string]bool{}
		for _, ru := range doc.Route.Rules {
			if field, msg := ru.problem(false); msg != "" {
				return m, c, fmt.Errorf("rules.toml: the rule %q: %s: %s", plain(ru.Name), field, msg)
			}
			// What you couldn't write in a rule of your own, a pack can't
			// bring either: a name that reorders the text around it could
			// read as another rule.
			if !packText(ru.Repo) {
				return m, c, fmt.Errorf("rules.toml: the rule %q: repo is one line of plain text", plain(ru.Name))
			}
			for _, a := range ru.advice() {
				return m, c, fmt.Errorf("rules.toml: the rule %q: %s: %s", plain(ru.Name), a.field, a.msg)
			}
			if seen[ru.Name] {
				return m, c, fmt.Errorf("rules.toml: two rules are called %q", ru.Name)
			}
			seen[ru.Name] = true
		}
		c.Rules = doc.Route.Rules
	}
	if b, err = readPackFile(dir, "bench.toml"); err != nil {
		return m, c, err
	} else if b != nil {
		var doc struct {
			Bench struct {
				Custom map[string]BenchCustom `toml:"custom"`
			} `toml:"bench"`
		}
		if err := toml.NewDecoder(bytes.NewReader(b)).DisallowUnknownFields().Decode(&doc); err != nil {
			return m, c, fmt.Errorf("bench.toml: %v", err)
		}
		for _, id := range sortedKeys(doc.Bench.Custom) {
			s := doc.Bench.Custom[id]
			for field, v := range map[string]string{"url": s.URL, "name": s.Name, "measures": s.Measures, "rows": s.Rows, "model": s.Model, "score": s.Score, "format": s.Format} {
				if !packText(v) {
					return m, c, fmt.Errorf("bench.toml: %s: %s is one line of plain text", id, field)
				}
			}
			switch {
			case s.Key != "" || s.KeyHeader != "":
				return m, c, fmt.Errorf("bench.toml: %s: a pack's source can't send a key", id)
			case s.File != "":
				return m, c, fmt.Errorf("bench.toml: %s: a pack's source is a url, not a file on this machine", id)
			case !strings.HasPrefix(s.URL, "https://"):
				return m, c, fmt.Errorf("bench.toml: %s: a pack's source is an https:// url", id)
			}
		}
		check := Config{Version: Version, Bench: Bench{Custom: doc.Bench.Custom}}
		if probs := check.validate("bench.toml", nil); len(probs) > 0 {
			return m, c, fmt.Errorf("bench.toml: %s: %s", probs[0].Key, probs[0].Msg)
		}
		c.Bench = doc.Bench.Custom
	}
	return m, c, nil
}

// packText says whether s may be shown as it is: no control characters
// and no text-direction marks, which could move the cursor or reorder
// what AFK shows you about the pack.
func packText(s string) bool { return plainLine(s) && len(s) <= 300 }

func plainLine(s string) bool { return plain(s) == s && !strings.ContainsAny(s, bidiControls) }

// A pack is data: at most MaxPackFiles files and MaxPackBytes in all,
// outside .git. That keeps the hash AFK checks on every load quick.
const (
	MaxPackFiles = 1000
	MaxPackBytes = 10 << 20
)

// PackHash is the content hash of a pack: every file outside .git, by
// path and content, and every symbolic link by where it points (AFK never
// follows one in a pack). It returns the files too. A file whose name
// holds a control character or a text-direction mark is an error, so a
// name can't change what is printed around it.
func PackHash(dir string) (string, []string, error) {
	h := sha256.New()
	var files []string
	var size int64
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if rel == ".git" {
			return filepath.SkipDir
		}
		if !plainLine(rel) || len(rel) > 4096 {
			return fmt.Errorf("the pack has a file whose name isn't plain text: %q", rel)
		}
		switch t := d.Type(); {
		case t.IsDir():
			return nil
		case t&fs.ModeSymlink != 0:
			to, err := os.Readlink(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "L %q %q\n", rel, filepath.ToSlash(to))
		case t.IsRegular():
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			fh := sha256.New()
			n, err := io.CopyN(fh, f, MaxPackBytes-size+1)
			if errors.Is(err, io.EOF) {
				err = nil
			}
			f.Close()
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "F %q %x\n", rel, fh.Sum(nil))
			if size += n; size > MaxPackBytes {
				return fmt.Errorf("the pack is larger than %d MB outside .git; a pack holds data AFK reads, not assets", MaxPackBytes>>20)
			}
		default:
			return nil
		}
		files = append(files, rel)
		if len(files) > MaxPackFiles {
			return fmt.Errorf("the pack has more than %d files outside .git", MaxPackFiles)
		}
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	sort.Strings(files)
	return "sha256-" + base64.StdEncoding.EncodeToString(h.Sum(nil)), files, nil
}

// LoadPacks reads the packs afk.lock lists, by name. A pack that can't be
// read, or whose files no longer hash to what afk.lock pinned, is listed
// with its Err and brings nothing.
func LoadPacks(paths Paths, packsDir string) ([]Pack, error) {
	l, err := ReadLock(paths.Lock)
	if err != nil {
		return nil, err
	}
	var out []Pack
	for _, in := range l.Installs {
		if in.Kind != "pack" {
			continue
		}
		if !PackNameRE.MatchString(in.Name) {
			out = append(out, Pack{PackManifest: PackManifest{Name: plain(in.Name)}, Err: "afk.lock gives it a name that isn't a pack's"})
			continue
		}
		p := Pack{PackManifest: PackManifest{Name: in.Name}, Dir: filepath.Join(packsDir, in.Name)}
		m, c, err := ReadPack(p.Dir)
		var sum string
		if err == nil {
			sum, _, err = PackHash(p.Dir)
		}
		switch {
		case err != nil:
			p.Err = err.Error()
		case sum != in.Integrity:
			p.Err = "its files changed since it was installed (afk pack update " + in.Name + " installs it again)"
		case m.Name != in.Name:
			p.Err = fmt.Sprintf("its %s now says name = %q", PackFile, m.Name)
		default:
			p.PackManifest, p.Contents = m, c
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
