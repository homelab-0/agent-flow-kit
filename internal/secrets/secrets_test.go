package secrets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidName(t *testing.T) {
	for _, ok := range []string{"gateway.ai-api", "telemetry.langfuse", "x", "mcp.github_2"} {
		if err := ValidName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Gateway.x", "gateway..x", ".x", "x.", "a b", "sk-live/abc", strings.Repeat("a", 129)} {
		if ValidName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestClean(t *testing.T) {
	if v, err := Clean("  sk-1\n"); err != nil || v != "sk-1" {
		t.Errorf("%q %v", v, err)
	}
	for _, bad := range []string{"", " \n", "a\nb", strings.Repeat("k", MaxValue+1)} {
		if _, err := Clean(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The store keeps the value in the backend and only the name in the
// index, which is private to the user.
func TestStoreKeepsValuesOutOfTheIndex(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st := &Store{B: &Memory{}, Index: filepath.Join(dir, "state", IndexFile)}
	if err := st.Set(ctx, "gateway.ai-api", "sk-live-secret\n"); err != nil {
		t.Fatal(err)
	}
	if v, err := st.Get(ctx, "gateway.ai-api"); err != nil || v != "sk-live-secret" {
		t.Fatalf("%q %v", v, err)
	}
	b, err := os.ReadFile(st.Index)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "sk-live") || !strings.Contains(string(b), "gateway.ai-api") {
		t.Errorf("index: %s", b)
	}
	if fi, _ := os.Stat(st.Index); fi.Mode().Perm() != 0o600 {
		t.Errorf("index mode %v", fi.Mode().Perm())
	}
	list, err := st.List()
	if err != nil || len(list) != 1 || list[0].Name != "gateway.ai-api" || list[0].Backend != "memory" {
		t.Errorf("list %+v %v", list, err)
	}
	had, err := st.Delete(ctx, "gateway.ai-api")
	if err != nil || !had {
		t.Errorf("delete: %v %v", had, err)
	}
	if _, err := st.Get(ctx, "gateway.ai-api"); !errors.Is(err, ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
	if list, _ := st.List(); len(list) != 0 {
		t.Errorf("index after delete: %+v", list)
	}
	if had, err := st.Delete(ctx, "gateway.ai-api"); had || err != nil {
		t.Errorf("second delete: %v %v", had, err)
	}
}

// A backend that fails leaves the index alone.
func TestStoreBackendFailure(t *testing.T) {
	ctx := context.Background()
	st := &Store{B: &Memory{Err: errors.New("locked")}, Index: filepath.Join(t.TempDir(), IndexFile)}
	if err := st.Set(ctx, "gateway.x", "v"); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Stat(st.Index); !os.IsNotExist(err) {
		t.Error("the index was written for a value that wasn't stored")
	}
}

func TestUseForTest(t *testing.T) {
	m := &Memory{}
	restore := UseForTest(m)
	if Default() != Backend(m) {
		t.Error("override not used")
	}
	restore()
	if _, ok := Default().(keychain); !ok {
		t.Error("not restored")
	}
}

// A write that finishes after the caller was told it timed out is undone.
func TestCallUndoesALateWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	release := make(chan struct{})
	undone := make(chan struct{})
	err := call(ctx, func() error { <-release; return nil }, func() error { close(undone); return nil })
	if err == nil || !strings.Contains(err.Error(), "didn't answer") {
		t.Fatalf("err %v", err)
	}
	close(release)
	select {
	case <-undone:
	case <-time.After(2 * time.Second):
		t.Fatal("the late write wasn't undone")
	}
}

func TestDeleteReportsWhatWasThere(t *testing.T) {
	ctx := context.Background()
	st := &Store{B: &Memory{}, Index: filepath.Join(t.TempDir(), IndexFile)}
	_ = st.B.Set(ctx, "gateway.unlisted", "v")
	if had, err := st.Delete(ctx, "gateway.unlisted"); !had || err != nil {
		t.Errorf("a value not in the index: %v %v", had, err)
	}
}
