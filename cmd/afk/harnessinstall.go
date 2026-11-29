package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// maxScript is the largest install script AFK will take. The vendors'
// scripts are a few thousand lines at most.
const maxScript = 4 << 20

// scriptInfo is a vendor's install script as AFK downloaded it.
type scriptInfo struct {
	URL string `json:"url"`
	// Final is where the download ended after redirects, when that is
	// another address.
	Final  string `json:"final_url,omitempty"`
	Path   string `json:"path"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// fetchScript downloads a script over https. It follows a few redirects,
// to https addresses only, sends nothing about you, and reads no more
// than maxScript (and one byte, so that a larger answer is seen as one).
func fetchScript(ctx context.Context, url string) ([]byte, string, error) {
	return fetchWith(&http.Client{Timeout: 60 * time.Second})(ctx, url)
}

// fetchWith is fetchScript on the given client, whose redirect rule it
// sets.
func fetchWith(client *http.Client) func(ctx context.Context, url string) ([]byte, string, error) {
	c := *client
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "https" {
			return errors.New("it redirects to an address that isn't https")
		}
		return nil
	}
	return func(ctx context.Context, url string) ([]byte, string, error) {
		if !strings.HasPrefix(url, "https://") {
			return nil, "", errors.New("not an https address")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, "", err
		}
		req.Header.Set("User-Agent", "afk-harness-install")
		resp, err := c.Do(req)
		if err != nil {
			return nil, "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, "", fmt.Errorf("the server answered %s", resp.Status)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxScript+1))
		if err != nil {
			return nil, "", err
		}
		return body, resp.Request.URL.String(), nil
	}
}

// wayText is a way to install as a person would type it.
func wayText(w harness.Install) string {
	switch w.Method {
	case "script":
		if w.Shell == "powershell" {
			return "irm " + w.URL + " | iex"
		}
		return "the vendor's install script (" + w.URL + ")"
	case "brew":
		return strings.Join(wayCommand(w), " ")
	case "winget":
		return strings.Join(wayCommand(w), " ")
	}
	return "npm install -g " + w.Package
}

// wayCommand is the command of a way that is a package manager's.
func wayCommand(w harness.Install) []string {
	switch w.Method {
	case "brew":
		if w.Cask {
			return []string{"brew", "install", "--cask", w.Package}
		}
		return []string{"brew", "install", w.Package}
	case "winget":
		return []string{"winget", "install", w.Package}
	}
	return nil
}

// wayBlocked says why a way can't be used on this machine, "" when it can.
func wayBlocked(o hops, w harness.Install) string {
	switch {
	case !w.On(o.env.OS):
		return "it is for " + strings.Join(w.OS, " and ")
	case w.Method == "script" && w.Shell == "powershell":
		return "AFK doesn't run PowerShell install scripts yet; run it yourself: " + wayText(w)
	}
	if _, err := o.look(w.Tool()); err != nil {
		return w.Tool() + " isn't on this machine"
	}
	return ""
}

// chooseInstall picks how to install a CLI: the first of the vendor's
// ways that this machine can run, or the first usable way of the method
// asked for. others are the methods of the usable ways not picked.
func chooseInstall(o hops, a harness.Adapter, method string) (pick harness.Install, others []string, err error) {
	ways := a.Manifest.Installs()
	if len(ways) == 0 {
		return pick, nil, fmt.Errorf("AFK knows no install command for %s; install it the way its vendor describes, and AFK will find it", a.Name)
	}
	found := false
	var why []string
	listed := map[string]bool{}
	for _, w := range ways {
		listed[w.Method] = true
		if method != "" && w.Method != method {
			if wayBlocked(o, w) == "" && !slices.Contains(others, w.Method) {
				others = append(others, w.Method)
			}
			continue
		}
		if b := wayBlocked(o, w); b != "" {
			why = append(why, wayText(w)+": "+b)
			continue
		}
		if !found {
			pick, found = w, true
		} else if w.Method != pick.Method && !slices.Contains(others, w.Method) {
			others = append(others, w.Method)
		}
	}
	switch {
	case found:
		return pick, others, nil
	case method != "" && !listed[method]:
		var names []string
		for _, m := range harness.InstallMethods {
			if listed[m] {
				names = append(names, m)
			}
		}
		return pick, nil, fmt.Errorf("%s isn't one of the ways %s's vendor gives to install it (%s)", method, a.Name, strings.Join(names, ", "))
	}
	if method != "" {
		// The way asked for can't be used; the others may.
		hint := ""
		if len(others) > 0 {
			hint = "\n  ways that work here: --method " + strings.Join(others, ", --method ")
		}
		return pick, nil, fmt.Errorf("%s can't be installed with %s here:\n  %s%s", a.Name, method, strings.Join(why, "\n  "), hint)
	}
	return pick, nil, fmt.Errorf("none of the ways to install %s works here:\n  %s", a.Name, strings.Join(why, "\n  "))
}

// scriptPlan downloads a vendor's install script, keeps it where it can
// be read, and plans running that file. Nothing is piped into a shell:
// what is run is the file that was shown.
func scriptPlan(ctx context.Context, o hops, a harness.Adapter, w harness.Install) (*plan, error) {
	if o.fetch == nil {
		return nil, errors.New("AFK can't download here")
	}
	body, final, err := o.fetch(ctx, w.URL)
	if err != nil {
		return nil, fmt.Errorf("couldn't download %s: %v", w.URL, err)
	}
	head := strings.TrimSpace(string(body[:min(len(body), 512)]))
	switch {
	case len(body) == 0:
		return nil, fmt.Errorf("%s answered with nothing", w.URL)
	case len(body) > maxScript:
		return nil, fmt.Errorf("%s is larger than %d MB, which is no install script AFK will run", w.URL, maxScript>>20)
	case strings.HasPrefix(head, "<"):
		return nil, fmt.Errorf("%s answered with a web page, not a script; install %s the way its vendor describes", w.URL, a.Name)
	}
	sum := sha256.Sum256(body)
	hexsum := hex.EncodeToString(sum[:])
	if err := os.MkdirAll(o.scripts, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(o.scripts, a.Name+"-"+hexsum[:12]+".sh")
	// Written to a file of its own and renamed into place, so another
	// run writing the same script never leaves this one an empty or
	// half-written file between the check and the run.
	if err := writeScript(path, body); err != nil {
		return nil, err
	}
	si := &scriptInfo{URL: w.URL, Path: path, Bytes: len(body), SHA256: hexsum}
	if final != "" && final != w.URL {
		si.Final = final
	}
	p := &plan{Verb: "add", Harness: a.Name, Method: "script", Script: si, attached: true,
		Command: append([]string{w.Shell, path}, w.Args...),
		Source:  "script:" + w.URL, Integrity: "sha256-" + base64.StdEncoding.EncodeToString(sum[:])}
	from := w.URL
	if si.Final != "" {
		from += ", which redirects to " + si.Final
	}
	p.Notes = append(p.Notes,
		fmt.Sprintf("this is %s's own install script, downloaded from %s (%d bytes, sha256 %s)", a.Display, from, len(body), hexsum),
		"read it before you go ahead: "+path,
		"it installs whatever the vendor serves when it runs; AFK can't pin a version or check a hash of that")
	p.record = &lockRecord{Source: p.Source, Integrity: p.Integrity}
	return p, nil
}

// sameScript checks that the kept script is still the one downloaded.
func sameScript(si *scriptInfo) error {
	b, err := os.ReadFile(si.Path)
	if err != nil {
		return fmt.Errorf("the install script can't be read again: %v", err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != si.SHA256 {
		return fmt.Errorf("%s changed after it was shown", si.Path)
	}
	return nil
}

// lockRecord is what afk.lock gets after an install; the version is read
// from the CLI once it is there when the plan didn't know it.
type lockRecord struct {
	Version, Source, Integrity string
}

// lockSource splits an afk.lock source into its kind and the rest:
// "npm", "@scope/pkg@1.2.3".
func lockSource(src string) (kind, rest string) {
	kind, rest, _ = strings.Cut(src, ":")
	return kind, rest
}

// npmPackageOf is the package of an "npm:pkg@version" source.
func npmPackageOf(src string) string {
	kind, rest := lockSource(src)
	if kind != "npm" {
		return ""
	}
	if i := strings.LastIndex(rest, "@"); i > 0 {
		return rest[:i]
	}
	return rest
}

// installHint is how a CLI that isn't installed would be installed here,
// for the Harnesses tab: "" when AFK has no way on this machine.
func installHint(o hops, a harness.Adapter) string {
	w, _, err := chooseInstall(o, a, "")
	if err != nil {
		return ""
	}
	return wayText(w)
}

// lookOn finds a program on the PATH of the given environment, as
// exec.LookPath does for this process's own.
func lookOn(e harness.Env) func(string) (string, error) {
	return func(name string) (string, error) {
		exts := []string{""}
		if e.OS == "windows" {
			exts = []string{".exe", ".cmd", ".bat", ""}
		}
		for _, dir := range filepath.SplitList(e.Path) {
			if dir == "" {
				continue
			}
			for _, x := range exts {
				p := filepath.Join(dir, name+x)
				if st, err := os.Stat(p); err == nil && !st.IsDir() && (e.OS == "windows" || st.Mode()&0o111 != 0) {
					return p, nil
				}
			}
		}
		return "", os.ErrNotExist
	}
}

// writeScript writes body to path through a temporary file in the same
// folder and a rename, with mode 0600.
func writeScript(path string, body []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".script-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(body)
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp, 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		_ = os.Remove(tmp)
	}
	return werr
}
