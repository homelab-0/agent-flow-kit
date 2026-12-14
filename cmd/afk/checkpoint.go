package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/gitstat"
	"github.com/homelab-0/agent-flow-kit/internal/handoff"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// Checkpoints have their own private store. Run records and flight
// reports never contain the continuation text.
type checkpoint struct {
	Run, Task, Dir, CLI, Model string

	State      gitstat.Checkout
	Goal, Note string
	Turns      int
}

const checkpointLimit = 1 << 20

func checkpointPath(dir string, r runrec.Record) string {
	// Both fields can come from records loaded in bulk, not only Get.
	digest, err := hex.DecodeString(r.Checkpoint)
	if err != nil || len(digest) != sha256.Size || !strings.HasPrefix(r.ID, "r-") || strings.ContainsAny(r.ID, "/\\:") || strings.Contains(r.ID, "..") {
		return ""
	}
	return filepath.Join(filepath.Dir(dir), "checkpoints", r.ID+"-"+r.Checkpoint+".json")
}

func checkpointAvailable(r runrec.Record) bool {
	if r.Checkpoint == "" {
		return false
	}
	dir, err := runrec.Dir()
	if err != nil {
		return false
	}
	info, err := os.Lstat(checkpointPath(dir, r))
	return err == nil && info.Mode().IsRegular()
}

func checkpointDigest(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func checkpointSource(r runrec.Record) bool {
	return r.Where == "here" && r.Headless && r.Task != "" && r.Conversation != "" && r.Exit == 0 && r.Route.Model != "" && nativePlan(r.Route)
}

func (r *ranHere) saveCheckpoint(cv *conversation) error {
	if r == nil || cv == nil || r.dir == "" || r.rec.ID != cv.last || !checkpointSource(r.rec) || len(cv.log) == 0 {
		return errors.New("a checkpoint needs a completed native plan conversation")
	}
	if checkpointAvailable(r.rec) {
		return nil
	}
	state, err := gitstat.Inspect(r.rec.Dir)
	if err != nil {
		return err
	}
	goal := cv.goal
	if len(goal) > 4096 {
		goal = gitstat.TrimPartialRune(goal[:4096]) + " (cut short)"
	}
	note := handoff.Note{From: tui.RouteLabel(cv.route), Goal: goal, Turns: cv.log, Earlier: cv.earlier}
	note.Files, note.FilesKnown = cv.base.ChangedFiles()
	cp := checkpoint{Run: r.rec.ID, Task: r.rec.Task, Dir: r.rec.Dir, CLI: r.route.Harness, Model: r.route.Model, State: state,
		Goal: goal, Note: note.Text(), Turns: cv.offset + cv.turns}
	data, err := json.Marshal(cp)
	if err != nil || len(data) > checkpointLimit {
		return errors.New("cannot encode this checkpoint")
	}
	rec := r.rec
	rec.Checkpoint = checkpointDigest(data)
	path := checkpointPath(r.dir, rec)
	if path == "" {
		return errors.New("invalid checkpoint name")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(state.Root, parent); err == nil && (rel == "." || filepath.IsLocal(rel)) {
		return errors.New("keep AFK state outside the checkout to save private notes")
	}
	// The run's digest publishes a fully written, immutable file. An old
	// rating or another run cannot replace the checkpoint's bytes.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		rec, err = runrec.AttachCheckpoint(r.dir, rec.ID, rec.Checkpoint)
	}
	if err != nil {
		_ = os.Remove(path)
		return err
	}
	r.rec = rec
	return nil
}

func readCheckpoint(dir string, r runrec.Record) (checkpoint, error) {
	var cp checkpoint
	path := checkpointPath(dir, r)
	if path == "" || !checkpointSource(r) {
		return cp, errors.New("no checkpoint for this turn. Use /checkpoint after a successful native turn")
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || (runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0) {
		return cp, errors.New("checkpoint missing or not private")
	}
	f, err := os.Open(path)
	if err != nil {
		return cp, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, checkpointLimit+1))
	if err != nil || len(data) > checkpointLimit || checkpointDigest(data) != r.Checkpoint || json.Unmarshal(data, &cp) != nil ||
		cp.Run != r.ID || cp.Task != r.Task || cp.Dir != r.Dir || cp.CLI != r.Route.Harness || cp.Model != r.Route.Model || cp.Note == "" || cp.Turns < 1 {
		return checkpoint{}, errors.New("checkpoint does not match its run")
	}
	return cp, nil
}
