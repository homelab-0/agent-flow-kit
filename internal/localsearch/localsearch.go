// Package localsearch finds GGUF models on Hugging Face and works out how
// each of a repo's quantizations fits this machine, from the model's own
// header (read from the first megabytes of a file, never the weights).
package localsearch

import (
	"context"
	"fmt"
	"net/http"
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
	Quants     []Quant    `json:"quants"`
	ReadAt     time.Time  `json:"read_at"`
	Notes      []string   `json:"notes,omitempty"`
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
		return Report{}, fmt.Errorf("%s has no GGUF model files; llama.cpp and Ollama run GGUF", repo)
	}
	// Every quantization shares the model's shape: read the smallest's
	// header (its first part, for a split file).
	h, err := localstore.Header(ctx, c, repo, commit, qs[0].Files[0], token)
	if err != nil {
		return Report{}, err
	}
	r.HeaderFrom = qs[0].Files[0]
	r.Shape = gguf.ShapeOf(h)
	if len(qs[0].Files) > 1 {
		r.Notes = append(r.Notes, "the experts' share is read from the first part of a split file")
	}
	for _, q := range qs {
		out := Quant{Quant: q, Fit: localmodels.FitGGUF(r.Shape, q.Bytes, m, target)}
		if localstore.QuantName(q.Files[0]) != "" {
			out.Pull = repo + ":" + q.Name
		}
		r.Quants = append(r.Quants, out)
	}
	return Report{Schema: Schema, Query: repo, Repo: r}, nil
}
