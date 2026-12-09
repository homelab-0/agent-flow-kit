package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localsearch"
	"github.com/homelab-0/agent-flow-kit/internal/localsources"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

const localSearchUsage = `afk local search: GGUF models on Hugging Face, and how each fits here

  afk local search <words> [--limit N] [--json]
                            GGUF repos on Hugging Face matching the words,
                            most downloaded first
  afk local search <owner/repo> [--rev R] [--ctx N] [--json]
                            each quantization in the repo and how it fits
                            this machine at --ctx tokens of context
                            (default 64K, or less where the model has less)

For a repo, AFK reads the model's header from the first megabytes of one
of its files (never the weights): its layers and KV heads size the KV
cache, its tensor table the experts of a mixture of experts, and its chat
template says whether it handles tools. Each quantization's size is the
file's size on Hugging Face. The fit is AFK's estimate: weights, KV cache
at the context (f16, as llama.cpp keeps it) and about 600 MB for the
engine, against the GPUs' free memory less 512 MiB each (on a GPU that
uses the machine's memory: the machine's available memory less 1 GiB,
2 GiB on a Mac). A load
(afk local pull, afk local load) measures the real figure.

  fits on GPU      all of it on the GPU at the context
  experts on CPU   a mixture of experts' experts in system memory, the
                   rest on the GPU: runs, more slowly
  CPU offload      some layers in system memory: runs, slowly
  memory in use    the machine has room for it, but not with what is
                   free now; closing other programs can make room
  too big          more than the machine's GPU and system memory together

Only a model that fits on the GPU (or with its experts on the CPU) at the
target context, and whose chat template handles tools, is marked for
agents. Your Hugging Face token (afk local sources token, or HF_TOKEN) is sent
when there is one, for gated repos.
`

// searchHTTP is the client for searches; tests replace it.
var searchHTTP = &http.Client{Timeout: 3 * time.Minute}

func localSearchCmd(argv []string, stdout, stderr io.Writer) int {
	var words []string
	asJSON, rev, ctxN, limit := false, "", localmodels.TargetCtx, 20
	usage := func(err error) int {
		fmt.Fprintf(stderr, "afk local search: %v\n\n%s", err, localSearchUsage)
		return 2
	}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		name, v, hasV := strings.Cut(a, "=")
		val := func() (string, error) {
			if hasV {
				return v, nil
			}
			if i+1 >= len(argv) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			i++
			return argv[i], nil
		}
		switch {
		case a == "-h" || a == "--help":
			fmt.Fprint(stdout, localSearchUsage)
			return 0
		case a == "--json":
			asJSON = true
		case name == "--rev":
			s, err := val()
			if err != nil {
				return usage(err)
			}
			rev = s
		case name == "--ctx":
			s, err := val()
			if err != nil {
				return usage(err)
			}
			n, err := parseCtx(s)
			if err != nil {
				return usage(err)
			}
			ctxN = n
		case name == "--limit":
			s, err := val()
			if err != nil {
				return usage(err)
			}
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > 100 {
				return usage(fmt.Errorf("--limit %q isn't a number from 1 to 100", s))
			}
			limit = n
		case strings.HasPrefix(a, "-") && a != "-":
			return usage(fmt.Errorf("unknown option %q", a))
		default:
			words = append(words, a)
		}
	}
	q := strings.TrimSpace(strings.Join(words, " "))
	if q == "" {
		return usage(fmt.Errorf("name words to search for, or a repo (owner/name)"))
	}
	isRepo := localsearch.LooksLikeRepo(q)
	if !isRepo && rev != "" {
		return usage(fmt.Errorf("--rev goes with a repo (owner/name)"))
	}
	if rev != "" && !localstore.ValidRevision(rev) {
		return usage(fmt.Errorf("--rev %q isn't a Hugging Face revision", rev))
	}
	if !isRepo && len(q) > 200 {
		return usage(fmt.Errorf("search for one to 200 characters"))
	}
	r, err := runLocalSearch(context.Background(), q, rev, ctxN, limit)
	if err != nil {
		fmt.Fprintln(stderr, "afk local search:", err)
		return 1
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(r); err != nil {
			fmt.Fprintln(stderr, "afk:", err)
			return 1
		}
		return 0
	}
	w := &errWriter{w: stdout}
	if r.Repo != nil {
		printSearchRepo(w, *r.Repo)
	} else {
		printSearchWords(w, r)
	}
	if w.err != nil {
		fmt.Fprintln(stderr, "afk:", w.err)
		return 1
	}
	return 0
}

// errHFOff is a search asked for while the Hugging Face source is off:
// nothing was sent anywhere.
var errHFOff = errors.New("the Hugging Face source is off, so AFK doesn't search it; afk local sources on huggingface turns it on")

// runLocalSearch is a search for words, or one repo's quantizations
// checked against this machine: the CLI's, the Local tab's and the web's.
func runLocalSearch(ctx context.Context, q, rev string, ctxN, limit int) (localsearch.Report, error) {
	// A search reads Hugging Face, which a source that is off never is.
	if on, err := sourceOn(localsources.HuggingFace); err != nil {
		return localsearch.Report{}, err
	} else if !on {
		return localsearch.Report{}, errHFOff
	}
	q = strings.TrimSpace(q)
	if localsearch.LooksLikeRepo(q) {
		return localsearch.Repo(ctx, searchHTTP, q, rev, hfToken(), probeMachine(ctx), ctxN, time.Now())
	}
	return localsearch.Words(ctx, searchHTTP, q, limit, hfToken())
}

func printSearchWords(w io.Writer, r localsearch.Report) {
	if len(r.Repos) == 0 {
		fmt.Fprintf(w, "No GGUF repos on Hugging Face match %q.\n", r.Query)
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "REPO\tDOWNLOADS\tLIKES\tUPDATED\t")
	for _, x := range r.Repos {
		up := "-"
		if !x.Updated.IsZero() {
			up = x.Updated.Format("2006-01-02")
		}
		note := ""
		if x.Gated {
			note = "gated: accept its terms on huggingface.co, then store your token (afk local sources token)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n", x.ID, countText(x.Downloads), x.Likes, up, note)
	}
	tw.Flush()
	fmt.Fprintf(w, "\nafk local search <repo> shows how each of its quantizations fits here.\n")
}

func countText(n int64) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + "M"
	case n >= 10_000:
		return strconv.FormatInt(n/1000, 10) + "K"
	}
	return strconv.FormatInt(n, 10)
}

func printSearchRepo(w io.Writer, r localsearch.RepoReport) {
	s := r.Shape
	if s.Name != "" {
		fmt.Fprintf(w, "%s (%s@%s)\n", s.Name, r.ID, shortCommit(r.Commit))
	} else {
		fmt.Fprintf(w, "%s@%s\n", r.ID, shortCommit(r.Commit))
	}
	var shape []string
	if s.Arch != "" {
		shape = append(shape, s.Arch)
	}
	if s.Params > 0 {
		shape = append(shape, paramsText(s.Params)+" parameters")
	}
	if s.Experts > 0 {
		shape = append(shape, fmt.Sprintf("%d experts, %d per token", s.Experts, s.ExpertsUsed))
	}
	if s.Layers > 0 {
		shape = append(shape, fmt.Sprintf("%d layers", s.Layers))
	}
	if s.TrainCtx > 0 {
		shape = append(shape, "trained for "+localmodels.CtxLabel(s.TrainCtx))
	}
	if s.KVKnown {
		shape = append(shape, hw.Bytes(s.KVPerToken*1024)+" of KV cache per 1K tokens")
	}
	switch {
	case s.Tools:
		shape = append(shape, "chat template handles tools")
	case s.HasTemplate:
		shape = append(shape, "chat template doesn't handle tools")
	default:
		shape = append(shape, "no chat template")
	}
	fmt.Fprintln(w, "  "+strings.Join(shape, " · "))
	fmt.Fprintf(w, "  read from %s's header; fit is AFK's estimate at %s of context\n\n", r.HeaderFrom, localmodels.CtxLabel(r.CheckCtx))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "QUANT\tSIZE\tNEEDS\tFIT\tAGENTS\tPULL")
	for _, q := range r.Quants {
		agent := "no"
		if q.Fit.Agent {
			agent = "yes"
		}
		need := "-"
		if q.Fit.Need > 0 {
			need = hw.Bytes(q.Fit.Need)
		}
		fit := localmodels.LevelText(q.Fit.Level)
		switch {
		case q.Fit.Level == localmodels.Busy:
			if q.Fit.NowCtx > 0 {
				fit += ", fits now up to " + localmodels.CtxLabel(q.Fit.NowCtx)
			}
		case q.Fit.Level != localmodels.OnGPU && q.Fit.MaxCtx >= 4096 && q.Fit.MaxCtx < q.Fit.Ctx:
			fit += ", GPU up to " + localmodels.CtxLabel(q.Fit.MaxCtx)
		}
		pull := q.Pull
		if pull == "" {
			pull = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", q.Name, hw.Bytes(q.Bytes), need, fit, agent, pull)
	}
	tw.Flush()
	if len(r.Quants) > 0 {
		f := r.Quants[0].Fit
		unread := ""
		if f.GPUUnread {
			unread = ", counting a GPU whose use AFK can't read as idle"
		}
		fmt.Fprintln(w, "\n"+localmodels.FreeText(f)+unread+")")
		for _, n := range f.Notes {
			fmt.Fprintln(w, "note:", n)
		}
	}
	for _, n := range r.Notes {
		fmt.Fprintln(w, "note:", n)
	}
	fmt.Fprintln(w, "\nafk local pull <repo>:<QUANT> downloads one into llama.cpp and loads it once to measure the fit.")
}

func shortCommit(c string) string {
	if len(c) > 7 {
		return c[:7]
	}
	return c
}

func paramsText(n int64) string {
	switch {
	case n >= 1e9:
		return strconv.FormatFloat(float64(n)/1e9, 'f', 1, 64) + "B"
	case n >= 1e6:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 0, 64) + "M"
	}
	return strconv.FormatInt(n, 10)
}
