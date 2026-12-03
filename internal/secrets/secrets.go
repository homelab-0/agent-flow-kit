// Package secrets is AFK's own secret store: the place a key goes when
// you paste it into AFK, so it never has to live in config.toml, a .env
// file or a shell profile.
//
// A secret has a dotted name owned by what uses it (gateway.ai-api,
// mcp.github, bench.mine, telemetry.langfuse). Config holds only the
// reference afk:<name>; the value lives in a backend and is read back at
// the moment it is used.
//
// The backend is the operating system's keychain: the Secret Service on
// Linux (GNOME Keyring, KWallet, KeePassXC), the Keychain on macOS and the
// Credential Manager on Windows. A machine with no keychain (an SSH-only
// server, a container) uses AFK's encrypted vault file instead (Vault).
// AFK never falls back to a plain file.
//
// Beside the backend, an index in AFK's state folder (secrets.json, 0600)
// lists the names AFK stored and when, so they can be listed: keychains
// can't be asked for every item one program stored. It never holds a
// value.
package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Service is the name AFK's items are stored under in the keychain.
const Service = "afk"

// IndexFile is the index's file name in AFK's state folder.
const IndexFile = "secrets.json"

// MaxValue is the longest value AFK stores. Windows' Credential Manager
// takes 2560 bytes; an API key is far shorter.
const MaxValue = 2048

// Timeout bounds one keychain call, which can wait on an unlock prompt.
const Timeout = 60 * time.Second

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*(\.[a-z0-9][a-z0-9_-]*)*$`)

// ErrUnlisted is a value that was stored when the index couldn't record
// its name: it works, but afk secret ls doesn't show it.
var ErrUnlisted = errors.New("not listed")

// ErrNotFound is a name the backend has nothing under.
var ErrNotFound = errors.New("not in AFK's secret store")

// ValidName checks a secret's name: lower-case letters, digits, - and _,
// in parts joined by dots, at most 128 characters.
func ValidName(name string) error {
	if len(name) > 128 || !nameRE.MatchString(name) {
		return errors.New("a secret's name is lower-case letters, digits, - and _, in parts joined by dots (gateway.ai-api)")
	}
	return nil
}

// Backend keeps values by name. It never logs or returns a value in an
// error.
type Backend interface {
	// Name says where values live, for people: "the GNOME Keyring or
	// KWallet (Secret Service)".
	Name() string
	// Kind is the short word the index records: keychain.
	Kind() string
	Get(ctx context.Context, name string) (string, error)
	Set(ctx context.Context, name, value string) error
	// Delete removes the value and reports whether there was one; a name
	// with nothing under it is not an error.
	Delete(ctx context.Context, name string) (bool, error)
}

var override Backend

// Default is the backend AFK uses, in AFK's state folder: the OS keychain
// or AFK's encrypted vault (routed).
func Default() Backend {
	if override != nil {
		return override
	}
	return routed{stateDir: StateDir()}
}

// UseForTest makes b the default backend until the returned function is
// called. Tests in other packages use it with Memory.
func UseForTest(b Backend) (restore func()) {
	old := override
	override = b
	return func() { override = old }
}

// Entry is what the index records about one secret: never its value.
type Entry struct {
	Backend string    `json:"backend"`
	Updated time.Time `json:"updated"`
}

type indexDoc struct {
	Schema  string           `json:"schema"`
	Secrets map[string]Entry `json:"secrets"`
}

const indexSchema = "afk-secrets/1"

// Store is a backend and the index of what was stored in it.
type Store struct {
	B Backend
	// Index is the index file's path; empty keeps no index.
	Index string
}

// Open is the default backend with the index in the state folder dir.
func Open(stateDir string) *Store {
	s := &Store{B: Default()}
	if stateDir != "" {
		s.Index = filepath.Join(stateDir, IndexFile)
		if override == nil {
			s.B = routed{stateDir: stateDir}
		}
	}
	return s
}

// Clean trims the white space a paste or a terminal adds around a value
// and checks what is left: not empty, one line, not too long.
func Clean(value string) (string, error) {
	v := strings.TrimSpace(value)
	switch {
	case v == "":
		return "", errors.New("the value is empty")
	case strings.ContainsAny(v, "\r\n\x00"):
		return "", errors.New("the value has more than one line; paste just the key")
	case len(v) > MaxValue:
		return "", fmt.Errorf("the value is longer than %d bytes", MaxValue)
	}
	return v, nil
}

// Set stores value under name, replacing what was there, and records the
// name in the index.
func (s *Store) Set(ctx context.Context, name, value string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	v, err := Clean(value)
	if err != nil {
		return err
	}
	bg := context.Background()
	b := backendFor(s.B, name)
	_, err = s.mutate(ctx,
		func() (bool, error) { return true, b.Set(bg, name, v) },
		nil,
		func(m map[string]Entry) {
			m[name] = Entry{Backend: b.Kind(), Updated: time.Now().UTC().Truncate(time.Second)}
		})
	return err
}

// ErrExists is a name that already has a value, which Create won't
// replace.
var ErrExists = errors.New("already in AFK's secret store")

// Create stores value under name only when nothing is stored there yet,
// checking and writing under the store's lock so another afk can't slip
// a value in between.
func (s *Store) Create(ctx context.Context, name, value string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	v, err := Clean(value)
	if err != nil {
		return err
	}
	bg := context.Background()
	b := backendFor(s.B, name)
	_, err = s.mutate(ctx,
		func() (bool, error) {
			_, gerr := b.Get(bg, name)
			switch {
			case gerr == nil:
				return false, ErrExists
			case !errors.Is(gerr, ErrNotFound):
				return false, gerr
			}
			return true, b.Set(bg, name, v)
		},
		func() { _, _ = b.Delete(bg, name) },
		func(m map[string]Entry) {
			m[name] = Entry{Backend: b.Kind(), Updated: time.Now().UTC().Truncate(time.Second)}
		})
	return err
}

// DeleteIf removes name only while it still holds value, so undoing a
// write never deletes a value someone stored after it. It reports
// whether it deleted.
func (s *Store) DeleteIf(ctx context.Context, name, value string) (bool, error) {
	if err := ValidName(name); err != nil {
		return false, err
	}
	v, err := Clean(value)
	if err != nil {
		return false, err
	}
	bg := context.Background()
	deleted := false
	b := backendFor(s.B, name)
	_, err = s.mutate(ctx,
		func() (bool, error) {
			cur, gerr := b.Get(bg, name)
			if errors.Is(gerr, ErrNotFound) || (gerr == nil && cur != v) {
				return false, nil
			}
			if gerr != nil {
				return false, gerr
			}
			had, derr := b.Delete(bg, name)
			deleted = had && derr == nil
			return had, derr
		},
		nil,
		func(m map[string]Entry) {
			if deleted {
				delete(m, name)
			}
		})
	return deleted, err
}

// Get reads the value stored under name.
func (s *Store) Get(ctx context.Context, name string) (string, error) {
	if err := ValidName(name); err != nil {
		return "", err
	}
	return s.B.Get(ctx, name)
}

// Has reports whether the backend has a value under name.
func (s *Store) Has(ctx context.Context, name string) (bool, error) {
	_, err := s.Get(ctx, name)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Delete removes name from the backend and the index. It reports whether
// either had it.
func (s *Store) Delete(ctx context.Context, name string) (bool, error) {
	if err := ValidName(name); err != nil {
		return false, err
	}
	listed := false
	had, err := s.mutate(ctx,
		func() (bool, error) { return backendFor(s.B, name).Delete(context.Background(), name) },
		nil,
		func(m map[string]Entry) {
			_, listed = m[name]
			delete(m, name)
		})
	return had || listed, err
}

// Listed is one name in the index.
type Listed struct {
	Name string `json:"name"`
	Entry
}

// List is every name in the index, sorted.
func (s *Store) List() ([]Listed, error) {
	m, err := s.read()
	if err != nil {
		return nil, err
	}
	out := make([]Listed, 0, len(m))
	for n, e := range m {
		out = append(out, Listed{Name: n, Entry: e})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Store) read() (map[string]Entry, error) {
	m := map[string]Entry{}
	if s.Index == "" {
		return m, nil
	}
	b, err := os.ReadFile(s.Index)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	var d indexDoc
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("%s: %v", s.Index, err)
	}
	for n, e := range d.Secrets {
		if ValidName(n) == nil {
			m[n] = e
		}
	}
	return m, nil
}

// writing is held by the one change this process is making to the store.
var writing = make(chan struct{}, 1)

// lockStale is when a lock file left by a writer is taken over: longer
// than any keychain call is waited for.
var lockStale = 5 * time.Minute

// mutate makes one change: op on the backend, then idx on the index, with
// the store locked from before op starts until both are done, in this
// process and against other afk processes. The lock is dated afresh while
// op runs, so a write waiting on a keychain prompt is never taken over.
// A change that runs past ctx's deadline (or wait()) is reported as
// failed (ErrNoAnswer) and keeps the lock until op returns. If op then
// succeeds, undo takes it back when there is one (Create: nothing was
// there before); otherwise the change stands and the index records it, as
// the person asked for it and a value deleted in its place would lose the
// one stored before. A retry never races a write still pending.
func (s *Store) mutate(ctx context.Context, op func() (bool, error), undo func(), idx func(map[string]Entry)) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, wait())
	defer cancel()
	if ctx.Err() != nil {
		return false, fmt.Errorf("%w: no time was left to ask it", ErrNoAnswer)
	}
	select {
	case writing <- struct{}{}:
	case <-ctx.Done():
		return false, errors.New("another change to AFK's stored secrets hasn't finished; try again")
	}
	var lock *statefile.Lock
	if s.Index != "" {
		if err := os.MkdirAll(filepath.Dir(s.Index), 0o700); err != nil {
			<-writing
			return false, err
		}
		left := time.Until(deadline(ctx))
		var err error
		if lock, err = statefile.Acquire(s.Index+".lock", left, lockStale); err != nil {
			<-writing
			return false, fmt.Errorf("another afk is changing a stored secret; try again (%v)", err)
		}
	}
	beatEvery := lockStale / 5
	type result struct {
		had bool
		err error
	}
	done := make(chan result, 1)
	var state atomic.Int32 // 0 running, 1 committed, 2 abandoned
	go func() {
		beat := make(chan struct{})
		if lock != nil {
			go func() {
				t := time.NewTicker(beatEvery)
				defer t.Stop()
				for {
					select {
					case <-beat:
						return
					case <-t.C:
						lock.Touch()
					}
				}
			}()
		}
		// The lock stays fresh through op and whatever follows it (an
		// undo can wait on the keychain too). It is released before the
		// result is handed back: a CLI that exits as soon as it has the
		// result must not leave the lock file behind.
		finished := false
		finish := func() {
			if finished {
				return
			}
			finished = true
			close(beat)
			if lock != nil {
				lock.Release()
			}
			<-writing
		}
		defer finish() // a panic in op still lets go of the lock
		had, err := op()
		if !state.CompareAndSwap(0, 1) {
			switch {
			case err != nil:
			case undo != nil:
				undo()
			default:
				_ = s.editLocked(idx)
			}
			finish()
			return
		}
		if err == nil {
			if ierr := s.editLocked(idx); ierr != nil {
				err = fmt.Errorf("%w: the keychain was changed, but AFK's list of stored names wasn't (%v)", ErrUnlisted, ierr)
			}
		}
		finish()
		done <- result{had, err}
	}()
	select {
	case r := <-done:
		return r.had, r.err
	case <-ctx.Done():
		if state.CompareAndSwap(0, 2) {
			return false, fmt.Errorf("%w in %v (is it locked, with no screen to ask for its password on? If it is asking, the change is made once you answer; afk secret ls shows it)", ErrNoAnswer, wait())
		}
		r := <-done // committed just now: the index edit is quick
		return r.had, r.err
	}
}

// ErrNoAnswer is a keychain that didn't answer in time.
var ErrNoAnswer = errors.New("the keychain didn't answer")

func deadline(ctx context.Context) time.Time {
	d, _ := ctx.Deadline()
	return d
}

// editLocked changes the index; the caller holds its lock.
func (s *Store) editLocked(fn func(map[string]Entry)) error {
	if s.Index == "" {
		return nil
	}
	m, err := s.read()
	if err != nil {
		return err
	}
	fn(m)
	b, err := json.MarshalIndent(indexDoc{Schema: indexSchema, Secrets: m}, "", "  ")
	if err != nil {
		return err
	}
	return statefile.WriteFile(s.Index, append(b, '\n'))
}

// call runs a read with ctx's deadline, or wait() when that is sooner.
// The keychain libraries take no context, so a call past the deadline is
// left to finish on its own; a read changes nothing.
func call(ctx context.Context, fn func() error) error {
	ctx, cancel := context.WithTimeout(ctx, wait())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("%w in %v (is it locked, with no screen to ask for its password on?): %v", ErrNoAnswer, wait(), ctx.Err())
	}
}
