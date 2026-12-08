// Package localrun starts a catalog recipe's container: the image pinned
// by digest, the weights AFK pulled mounted read-only, the server's port
// on loopback only, and the GPU passed through. A recipe's launch is the
// publisher's; AFK runs it only when every part of it is one AFK knows to
// be safe on a desktop, and says which part it won't run otherwise.
package localrun

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

// Mount is a host path made visible in the container.
type Mount struct {
	Host string `json:"host"`
	At   string `json:"at"`
	RO   bool   `json:"ro"`
}

// File is a file the recipe puts in the container, checked against its
// sha256 before it is written.
type File struct {
	At     string `json:"at"`
	Text   string `json:"-"`
	SHA256 string `json:"sha256"`
}

// Spec is a recipe's launch as AFK runs it.
type Spec struct {
	Recipe string `json:"recipe"`
	// Print is the recipe's fingerprint (localmodels.Recipe.Fingerprint):
	// which recipe this was, whatever its key names later.
	Print string `json:"-"`
	// Name is the container's name: afk-<recipe>.
	Name       string            `json:"name"`
	Image      string            `json:"image"`
	Entrypoint []string          `json:"entrypoint,omitempty"`
	Args       []string          `json:"args,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	// Flags are the recipe's own container flags AFK keeps, as given.
	Flags []string `json:"flags,omitempty"`
	// Dropped are flags AFK leaves out, each with why.
	Dropped []string `json:"dropped,omitempty"`
	Shm     string   `json:"shm,omitempty"`
	GPU     bool     `json:"gpu"`
	Port    int      `json:"port"` // inside the container
	Mounts  []Mount  `json:"mounts,omitempty"`
	Files   []File   `json:"files,omitempty"`
	// Weights are the sets the launch runs from, to be pulled first.
	Weights []localstore.WeightSet `json:"weights,omitempty"`
	Ctx     int                    `json:"ctx,omitempty"`
	Served  string                 `json:"served,omitempty"`
	// TokenEnv are variables the launch fills with a Hugging Face token
	// (for gated weights). AFK passes its own token, when it has one,
	// through its environment, never on the command line.
	TokenEnv []string `json:"token_env,omitempty"`
}

var tokenRefRE = regexp.MustCompile(`^\$\{(HF_TOKEN|HUGGING_FACE_HUB_TOKEN)(:-.*)?\}$`)

var (
	// A registry (host[:port]/) or none, a path, an optional tag, and the
	// digest; no transport prefix (podman's dir:, oci-archive: ...).
	digestRE = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9.-]*(?::[0-9]+)?/)?[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*)*(?::[A-Za-z0-9_][A-Za-z0-9._-]*)?@sha256:[a-f0-9]{64}$`)
	envKeyRE = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	absRE    = regexp.MustCompile(`^/[A-Za-z0-9._/-]*$`)
	sizeRE   = regexp.MustCompile(`^[0-9]+[kmgKMG]?[bB]?$`)
	nameRE   = regexp.MustCompile(`[^a-z0-9_.-]+`)
)

// ContainerName is the name AFK gives a recipe's container: readable,
// with a short hash of the exact key so two keys never share one.
func ContainerName(recipe string) string {
	n := nameRE.ReplaceAllString(strings.ToLower(recipe), "-")
	n = strings.Trim(n, "-.")
	if len(n) > 50 {
		n = strings.Trim(n[len(n)-50:], "-.")
	}
	h := sha256.Sum256([]byte(recipe))
	return "afk-" + n + "-" + hex.EncodeToString(h[:])[:6]
}

// Plan reads recipe id's launch into a Spec, or says why AFK won't run
// it. hub is the Hugging Face hub folder AFK pulls weights into.
func Plan(id string, r localmodels.Recipe, hub string) (Spec, error) {
	l := r.Launch
	s := Spec{Recipe: id, Name: ContainerName(id), Ctx: l.Ctx, Port: l.Port, Env: map[string]string{}}
	switch {
	case l.Kind == "host":
		return s, errors.New("it runs on the machine itself, not in a container; AFK runs container recipes")
	case l.Built():
		return s, errors.New("it builds its image from source, which AFK doesn't do yet")
	case l.Machines > 1:
		return s, fmt.Errorf("it spans %d machines", l.Machines)
	case l.Image == nil || *l.Image == "":
		return s, errors.New("it names no image")
	case !digestRE.MatchString(*l.Image):
		return s, fmt.Errorf("its image %s isn't pinned by digest (name@sha256:...)", *l.Image)
	case localRegistry(*l.Image):
		return s, fmt.Errorf("its image %s comes from a registry on this machine or its network, which a catalog recipe has no reason to use", *l.Image)
	case l.Backend != "nvidia":
		return s, fmt.Errorf("it's for %s; AFK runs NVIDIA container recipes for now", l.Backend)
	case l.Port < 1 || l.Port > 65535:
		return s, errors.New("it names no port for its server")
	}
	if p := strings.TrimSpace(string(l.Prepare)); p != "" && p != "null" && p != "[]" {
		return s, errors.New("it needs preparation steps before the launch, which AFK doesn't run")
	}
	s.Image, s.Shm, s.GPU = *l.Image, l.Shm, l.Cards > 0 || l.Backend == "nvidia"
	if s.Shm != "" && !sizeRE.MatchString(s.Shm) {
		return s, fmt.Errorf("its shm size %q isn't a size", s.Shm)
	}
	ep, err := entrypoint(l.Entrypoint)
	if err != nil {
		return s, err
	}
	s.Entrypoint = ep
	s.Args = append(s.Args, l.Command...)
	s.Args = append(s.Args, l.Args...)
	for k, v := range l.Env {
		if !envKeyRE.MatchString(k) {
			return s, fmt.Errorf("its environment has an odd name %q", k)
		}
		if (k == "HF_TOKEN" || k == "HUGGING_FACE_HUB_TOKEN") && tokenRefRE.MatchString(v) {
			s.TokenEnv = append(s.TokenEnv, k)
			continue
		}
		if strings.ContainsAny(v, "\n\x00") || strings.Contains(v, "${") {
			return s, fmt.Errorf("its environment value for %s isn't a plain value", k)
		}
		s.Env[k] = v
	}
	if err := s.flags(l.Flags); err != nil {
		return s, err
	}
	sets, err := localstore.ParseWeights(l.Weights)
	if err != nil {
		return s, err
	}
	for _, w := range sets {
		if w.Repo == "" || w.Revision == "" {
			return s, errors.New("its weights aren't pinned to a revision")
		}
		m, err := mountFor(w, hub)
		if err != nil {
			return s, err
		}
		s.Weights = append(s.Weights, w)
		if m.At != "" && !hasMount(s.Mounts, m.At) {
			s.Mounts = append(s.Mounts, m)
		}
	}
	if c := strings.TrimSpace(string(l.Config)); c != "" && c != "null" {
		var f struct {
			At     string `json:"at"`
			SHA256 string `json:"sha256"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal(l.Config, &f); err != nil {
			return s, fmt.Errorf("its config file is unreadable: %v", err)
		}
		if !absRE.MatchString(f.At) || strings.Contains(f.At, "..") {
			return s, fmt.Errorf("its config file goes to an odd place %q", f.At)
		}
		h := sha256.Sum256([]byte(f.Text))
		if got := hex.EncodeToString(h[:]); f.SHA256 == "" || got != f.SHA256 {
			return s, fmt.Errorf("its config file doesn't match its sha256 (%s, not %s)", got, f.SHA256)
		}
		s.Files = append(s.Files, File{At: f.At, Text: f.Text, SHA256: f.SHA256})
	}
	s.Served = servedName(s.Args)
	return s, nil
}

func entrypoint(raw json.RawMessage) ([]string, error) {
	t := strings.TrimSpace(string(raw))
	if t == "" || t == "null" {
		return nil, nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		if one == "" {
			return nil, nil
		}
		return []string{one}, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("its entrypoint is unreadable: %s", t)
	}
	return list, nil
}

// flags keeps the flags AFK knows to be safe and drops the ones it
// replaces; any other flag stops the run, since AFK can't tell what it
// does to the machine.
func (s *Spec) flags(in []string) error {
	ipcHost := false
	defer func() {
		if ipcHost && s.Shm == "" {
			s.Shm = "16g"
		}
	}()
	for _, f := range in {
		f = strings.TrimSpace(f)
		sep := " "
		if i, j := strings.Index(f, " "), strings.Index(f, "="); i < 0 || (j >= 0 && j < i) {
			sep = "="
		}
		name, val, _ := strings.Cut(f, sep)
		val = strings.TrimSpace(val)
		switch name {
		case "--gpus":
			if val != "all" {
				return fmt.Errorf("it asks for %q; AFK passes the GPU itself", f)
			}
			s.GPU = true
		case "--ipc":
			if val != "host" {
				return fmt.Errorf("it asks for %q, which AFK doesn't run", f)
			}
			// The host's IPC and /dev/shm stay the host's; a large
			// /dev/shm of the container's own does the same job.
			s.Dropped = append(s.Dropped, f+" (the container gets its own /dev/shm instead)")
			ipcHost = true
		case "--network", "--net":
			// AFK publishes the port on loopback instead, so the server
			// isn't reachable from the network. Any other mode (none, a
			// network or another container's) is one AFK can't keep.
			if val != "host" && val != "bridge" {
				return fmt.Errorf("it asks for %q, which AFK doesn't run", f)
			}
			s.Dropped = append(s.Dropped, f+" (AFK publishes the port on 127.0.0.1 instead)")
		case "--shm-size":
			if !sizeRE.MatchString(val) {
				return fmt.Errorf("it asks for %q, which isn't a size", f)
			}
			s.Shm = val
		case "--ulimit":
			if !regexp.MustCompile(`^(memlock|stack|nofile)=-?[0-9]+(:-?[0-9]+)?$`).MatchString(val) {
				return fmt.Errorf("it asks for %q, which AFK doesn't run", f)
			}
			s.Flags = append(s.Flags, "--ulimit="+val)
		case "--cap-add":
			if val != "IPC_LOCK" && val != "SYS_NICE" {
				return fmt.Errorf("it asks for %q, a privilege AFK doesn't give", f)
			}
			s.Flags = append(s.Flags, "--cap-add="+val)
		case "--cap-drop":
			if !regexp.MustCompile(`^[A-Z_]+$`).MatchString(val) {
				return fmt.Errorf("it asks for %q, which AFK doesn't run", f)
			}
			s.Flags = append(s.Flags, "--cap-drop="+val)
		case "--security-opt":
			if val != "no-new-privileges" && val != "no-new-privileges:true" {
				return fmt.Errorf("it asks for %q, which AFK doesn't run", f)
			}
			s.Flags = append(s.Flags, "--security-opt=no-new-privileges")
		case "--workdir", "-w":
			if !absRE.MatchString(val) {
				return fmt.Errorf("it asks for %q, an odd folder", f)
			}
			s.Flags = append(s.Flags, "--workdir="+val)
		case "--entrypoint":
			ep := strings.Trim(val, `"'`)
			if ep == "" {
				s.Entrypoint = []string{""}
			} else if absRE.MatchString(ep) || regexp.MustCompile(`^[a-z0-9._-]+$`).MatchString(ep) {
				s.Entrypoint = []string{ep}
			} else {
				return fmt.Errorf("it asks for %q, which AFK doesn't run", f)
			}
		case "--user":
			if val != "root" && val != "0" && val != "0:0" {
				return fmt.Errorf("it asks for %q, which AFK doesn't run", f)
			}
			s.Flags = append(s.Flags, "--user="+val)
		case "--memory", "--memory-swap":
			if !sizeRE.MatchString(val) {
				return fmt.Errorf("it asks for %q, which isn't a size", f)
			}
			s.Flags = append(s.Flags, name+"="+val)
		case "--cpuset-cpus":
			if !regexp.MustCompile(`^[0-9,-]+$`).MatchString(val) {
				return fmt.Errorf("it asks for %q, which AFK doesn't run", f)
			}
			s.Flags = append(s.Flags, "--cpuset-cpus="+val)
		case "--oom-score-adj":
			if !regexp.MustCompile(`^-?[0-9]+$`).MatchString(val) {
				return fmt.Errorf("it asks for %q, which AFK doesn't run", f)
			}
			s.Flags = append(s.Flags, "--oom-score-adj="+val)
		case "--restart":
			if val != "no" {
				return fmt.Errorf("it asks for %q; AFK starts and stops the container itself", f)
			}
		case "-v", "--volume":
			// The Hugging Face cache is the only folder a recipe names
			// this way that AFK knows; it mounts its own from the weights.
			if strings.HasPrefix(val, "${HF_HOME}:") {
				s.Dropped = append(s.Dropped, f+" (AFK mounts the weights it pulled)")
				continue
			}
			return fmt.Errorf("it mounts %q, a folder AFK doesn't know", val)
		default:
			return fmt.Errorf("it asks for %q, which AFK doesn't run", f)
		}
	}
	return nil
}

// mountFor is where w's files are seen in the container. The hub
// layout is a Hugging Face cache (AFK's hub folder, read-only); the
// dir layout is the repo's files in one folder, which AFK mounts file by
// file from its snapshot (the snapshot's files link into blobs a plain
// folder mount wouldn't carry).
func mountFor(w localstore.WeightSet, hub string) (Mount, error) {
	at := path.Clean(w.At)
	if w.At == "" {
		return Mount{}, nil
	}
	if !absRE.MatchString(at) || strings.Contains(w.At, "..") {
		return Mount{}, fmt.Errorf("its weights go to an odd place %q", w.At)
	}
	switch layout := layoutOf(w); layout {
	case "hub":
		// A HF_HOME folder holds hub/; the hub folder itself doesn't.
		if path.Base(at) != "hub" {
			at = path.Join(at, "hub")
		}
		// Only this repo's folder: the image is the recipe's, and the
		// rest of the cache (gated or private models among it) is none of
		// its business.
		dir := "models--" + strings.ReplaceAll(w.Repo, "/", "--")
		if strings.Contains(w.Repo, "..") || strings.Count(w.Repo, "/") != 1 {
			return Mount{}, fmt.Errorf("its weights name an odd repository %q", w.Repo)
		}
		return Mount{Host: filepath.Join(hub, dir), At: path.Join(at, dir), RO: true}, nil
	case "dir":
		return Mount{At: at, Host: "", RO: true}, nil // filled per file at run time
	}
	return Mount{}, fmt.Errorf("its weights use a layout AFK doesn't know (%s)", w.Layout)
}

// layoutOf is w's layout: hub for a Hugging Face cache, dir for a
// folder of the repo's files. A set that names none is a hub when its
// place looks like one.
func layoutOf(w localstore.WeightSet) string {
	if w.Layout != "" {
		return w.Layout
	}
	if strings.Contains(w.At, "huggingface") {
		return "hub"
	}
	return "dir"
}

func hasMount(ms []Mount, at string) bool {
	for _, m := range ms {
		if m.At == at {
			return true
		}
	}
	return false
}

// servedName is the model name the server answers to, when the args set
// one (vLLM and SGLang: --served-model-name).
func servedName(args []string) string {
	for i, a := range args {
		if v, ok := strings.CutPrefix(a, "--served-model-name="); ok {
			return v
		}
		if a == "--served-model-name" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// SortedEnv is the environment as KEY=value, in order.
func (s Spec) SortedEnv() []string {
	out := make([]string, 0, len(s.Env))
	for k, v := range s.Env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// localRegistry says image's registry is this machine or a private or
// link-local address: pulling from there would have the container
// daemon send requests to services the recipe shouldn't reach.
func localRegistry(image string) bool {
	first, _, ok := strings.Cut(image, "/")
	if !ok || !strings.ContainsAny(first, ".:") && first != "localhost" {
		return false // no registry part: Docker Hub
	}
	host := first
	if h, _, err := net.SplitHostPort(first); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
	}
	return false
}
