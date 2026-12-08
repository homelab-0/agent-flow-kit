// Package localsearch finds GGUF models on Hugging Face and works out how
// each of a repo's quantizations fits this machine, from the model's own
// header (read from the first megabytes of a file, never the weights).
package localsearch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/gguf"
	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

// Schema names the JSON of a search.
const Schema = "afk-local-search/1"

// Report is a search's answer: repos for words, or one repo's
// quantizations, each checked against this machine.
type Report struct {
	Schema string `json:"schema"`
	Query  string `json:"query"`
	// Repos are what a search for words found, most downloaded first.
	Repos []localstore.HFRepo `json:"repos,omitempty"`
	// Repo is set when the query named one.
	Repo *RepoReport `json:"repo,omitempty"`
}

// RepoReport is one repo's GGUF models and how each fits.
type RepoReport struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Commit   string `json:"commit"`
	// HeaderFrom is the file whose header AFK read for the model's
	// shape: one quantization's, as they all share it.
	HeaderFrom string     `json:"header_from,omitempty"`
	Shape      gguf.Shape `json:"shape"`
	TargetCtx  int        `json:"target_ctx"`
	// CheckCtx is the context the fits are checked at: TargetCtx, or
	// the model's trained context when that is shorter.
	CheckCtx int       `json:"check_ctx"`
	Quants   []Quant   `json:"quants"`
	ReadAt   time.Time `json:"read_at"`
	Notes    []string  `json:"notes,omitempty"`
}

// Quant is one quantization and its fit.
type Quant struct {
	localstore.Quant
	Fit localmodels.GGUFFit `json:"fit"`
	// Pull is the afk local pull argument for it ("" when its file name
	// names no quantization llama.cpp could pick it by).
	Pull string `json:"pull,omitempty"`
}

// LooksLikeRepo says the query names a repo (owner/name) rather than
// words to search for.
func LooksLikeRepo(q string) bool {
	q = strings.TrimSpace(q)
	return !strings.ContainsAny(q, " \t") && localstore.ValidRepo(q)
}

// Words searches Hugging Face for GGUF repos.
func Words(ctx context.Context, c *http.Client, q string, limit int, token string) (Report, error) {
	rs, err := localstore.SearchGGUF(ctx, c, q, limit, token)
	if err != nil {
		return Report{}, err
	}
	return Report{Schema: Schema, Query: q, Repos: rs}, nil
}

// Repo lists repo's GGUF models at rev and checks each against m at
// target tokens of context.
func Repo(ctx context.Context, c *http.Client, repo, rev, token string, m hw.Machine, target int, now time.Time) (Report, error) {
	if rev == "" {
		rev = "main"
	}
	if !localstore.ValidRepo(repo) || !localstore.ValidRevision(rev) {
		return Report{}, fmt.Errorf("%s@%s isn't a Hugging Face repo and revision", repo, rev)
	}
	commit, err := localstore.ResolveRevision(ctx, c, repo, rev, token)
	if err != nil {
		return Report{}, err
	}
	files, err := localstore.Tree(ctx, c, repo, commit, token)
	if err != nil {
		return Report{}, err
	}
	r := &RepoReport{ID: repo, Revision: rev, Commit: commit, TargetCtx: target, ReadAt: now}
	qs := localstore.Quants(files)
	if len(qs) == 0 {
		return Report{}, fmt.Errorf("%s has no GGUF model files; llama.cpp and Ollama run GGUF%w", repo, errNoGGUF)
	}
	// Every quantization shares the model's shape: read the header of
	// the smallest that names its quantization (the first part, for a
	// split file), and of the next when that one isn't a model; files
	// that name none come after, as a fallback.
	order := make([]localstore.Quant, 0, len(qs))
	for _, q := range qs {
		if localstore.QuantName(q.Files[0]) != "" {
			order = append(order, q)
		}
	}
	for _, q := range qs {
		if localstore.QuantName(q.Files[0]) == "" {
			order = append(order, q)
		}
	}
	var lastErr error
	notModel := map[string]bool{}
	tries := 0
	for _, q := range order {
		if tries++; tries > 3 {
			break
		}
		h, err := localstore.Header(ctx, c, repo, commit, q.Files[0], token)
		if err != nil {
			lastErr = err
			continue
		}
		if t := h.String("general.type"); h.Arch() == "" || t != "" && t != "model" {
			lastErr = fmt.Errorf("%s isn't a model (its header names no architecture, or its type is %q)", q.Files[0], gguf.Clean(t, 32))
			notModel[q.Files[0]] = true
			continue
		}
		r.HeaderFrom, r.Shape = q.Files[0], gguf.ShapeOf(h)
		if len(q.Files) > 1 {
			// Split by its file names even if the header doesn't say so.
			// Its tensor table is then one part's, so no parameter count.
			r.Shape.SplitCount = max(r.Shape.SplitCount, len(q.Files))
			r.Shape.Params = 0
			r.Notes = append(r.Notes, "the header was read from the first part of a split file, which holds only some of the tensors, so AFK doesn't estimate placing its experts in system memory")
		}
		break
	}
	if r.HeaderFrom == "" {
		if lastErr == nil {
			lastErr = fmt.Errorf("%s has no GGUF file AFK could read a model's header from", repo)
		}
		return Report{}, lastErr
	}
	r.CheckCtx = target
	if t := r.Shape.TrainCtx; t > 0 && t < target {
		r.CheckCtx = t
		r.Notes = append(r.Notes, fmt.Sprintf("trained for %s of context, less than the %s asked for, so the fits are checked at %s and no quantization is marked for agents", localmodels.CtxLabel(t), localmodels.CtxLabel(target), localmodels.CtxLabel(t)))
	} else if !r.Shape.HasTemplate {
		r.Notes = append(r.Notes, "its header has no chat template, so no quantization is marked for agents")
	} else if !r.Shape.Tools {
		r.Notes = append(r.Notes, "its chat template names no tools, so no quantization is marked for agents")
	}
	seen := map[string]int{}
	for _, q := range qs {
		seen[strings.ToUpper(q.Name)]++
	}
	dup, other := false, false
	headStem := modelStem(r.HeaderFrom, localstore.QuantName(r.HeaderFrom))
	// llama.cpp's repo:QUANT pulls the default branch, so a report on
	// another revision gives no pull argument.
	pullable := rev == "main"
	for _, q := range qs {
		if notModel[q.Files[0]] {
			continue // its header says it's no model (a draft or adapter)
		}
		out := Quant{Quant: q, Fit: localmodels.FitGGUF(r.Shape, q.Bytes, m, target)}
		if r.CheckCtx < target {
			// The report's note says it once for all.
			out.Fit.Notes = slices.DeleteFunc(out.Fit.Notes, func(n string) bool { return strings.HasPrefix(n, "trained for ") })
		}
		if !r.Shape.Tools {
			// The report's note says it once for all.
			out.Fit.Notes = slices.DeleteFunc(out.Fit.Notes, func(n string) bool { return strings.HasSuffix(n, "can't drive an agent CLI") })
		}
		if out.Fit.Agent && modelStem(q.Files[0], q.Name) != headStem {
			// Another model in the same repo: its own template and
			// context weren't read.
			out.Fit.Agent = false
			other = true
		}
		switch {
		// llama.cpp finds repo:QUANT by the file's own name, not its folder.
		case !pullable, localstore.QuantName(path.Base(q.Files[0])) == "":
		case seen[strings.ToUpper(q.Name)] > 1:
			dup = true
		default:
			out.Pull = repo + ":" + q.Name
		}
		r.Quants = append(r.Quants, out)
	}
	if len(notModel) > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%d file(s) whose header says they aren't a model (a draft or adapter) are left out", len(notModel)))
	}
	if !pullable {
		r.Notes = append(r.Notes, "afk local pull takes the default branch, so this report on "+rev+" gives no pull names")
	}
	if other {
		r.Notes = append(r.Notes, "some files name another model than the one whose header AFK read, so they aren't marked for agents")
	}
	if dup {
		r.Notes = append(r.Notes, "some quantizations share a name (several models or folders in one repo), so repo:QUANT can't say which; their sizes are each file's, their shape the one read")
	}
	return Report{Schema: Schema, Query: repo, Repo: r}, nil
}

// modelStem is a GGUF file's name without its quantization, split part
// and extension, with its folders, except a folder that names only a
// quantization or the same model: what names the model in it.
func modelStem(file, quant string) string {
	b := nameStem(path.Base(file), quant)
	var keep []string
	for dir := path.Dir(file); dir != "." && dir != "/"; dir = path.Dir(dir) {
		d := path.Base(dir)
		if ds := nameStem(d, localstore.QuantName(d)); ds != "" && ds != b {
			keep = append([]string{ds}, keep...)
		}
	}
	return strings.Join(append(keep, b), "/")
}

// nameStem is a file or folder name, lower case, without its split part,
// extension and quantization.
func nameStem(name, quant string) string {
	b := strings.ToLower(name)
	b = splitPartRE.ReplaceAllString(b, "")
	b = strings.TrimSuffix(b, ".gguf")
	if quant != "" {
		b = strings.Replace(b, strings.ToLower(quant), "", 1)
	}
	return strings.Trim(b, "-_. ")
}

var splitPartRE = regexp.MustCompile(`-\d{5}-of-\d{5}`)

// ErrNoGGUF marks a repo that is there but holds nothing to check.
var ErrNoGGUF = errors.New("no GGUF files")

// errNoGGUF is ErrNoGGUF without its text, so the message reads as before.
var errNoGGUF error = quiet{ErrNoGGUF}

type quiet struct{ error }

func (quiet) Error() string   { return "" }
func (q quiet) Unwrap() error { return q.error }
