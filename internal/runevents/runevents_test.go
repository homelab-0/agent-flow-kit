package runevents

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWriteReadAndEnd(t *testing.T) {
	dir := t.TempDir()
	w, err := Open(dir, "r-7f3c")
	if err != nil {
		t.Fatal(err)
	}
	w.Add(Event{Kind: Started, Where: "bg"})
	w.Add(Event{Kind: Route, Harness: "claude", Model: "opus"})
	w.Add(Event{Kind: Step, Step: &StepInfo{Name: "Bash", Detail: "go test\n  ./...", Status: "done"}})
	w.End(Done, 0, "")
	// Nothing after the end.
	w.Add(Event{Kind: Step, Step: &StepInfo{Name: "late", Status: "done"}})

	evs, err := Read(dir, "r-7f3c", 0)
	if err != nil || len(evs) != 4 {
		t.Fatalf("%+v %v", evs, err)
	}
	for i, e := range evs {
		if e.Seq != i+1 || e.Run != "r-7f3c" || e.Schema != Schema || e.At == "" {
			t.Errorf("event %d: %+v", i, e)
		}
	}
	if evs[2].Step.Detail != "go test ./..." {
		t.Errorf("detail kept on one line: %q", evs[2].Step.Detail)
	}
	if !Over(evs) || evs[3].Status != Done {
		t.Errorf("end %+v", evs[3])
	}
	after, _ := Read(dir, "r-7f3c", 2)
	if len(after) != 2 || after[0].Seq != 3 {
		t.Errorf("after 2: %+v", after)
	}
	info, err := os.Stat(Path(dir, "r-7f3c"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v %v", info.Mode(), err)
	}
}

func TestNoFileIsNoEvents(t *testing.T) {
	evs, err := Read(t.TempDir(), "r-00", 0)
	if err != nil || evs != nil {
		t.Errorf("%+v %v", evs, err)
	}
}

func TestOnlyRunIDsNameAFile(t *testing.T) {
	for _, id := range []string{"", "r-", "../r-1", "r-1/2", "r-XYZ", "x-12", "r-" + strings.Repeat("a", 40)} {
		if ValidID(id) {
			t.Errorf("%q passed", id)
		}
		if _, err := Open(t.TempDir(), id); err == nil {
			t.Errorf("Open(%q) worked", id)
		}
		if _, err := Read(t.TempDir(), id, 0); err == nil {
			t.Errorf("Read(%q) worked", id)
		}
	}
	if !ValidID("r-7f3c") {
		t.Error("r-7f3c refused")
	}
}

func TestANilWriterDoesNothing(t *testing.T) {
	var w *Writer
	w.Add(Event{Kind: Started})
	w.End(Done, 0, "")
	w.Close()
}

func TestAFullFileKeepsItsEnd(t *testing.T) {
	dir := t.TempDir()
	w, err := Open(dir, "r-01")
	if err != nil {
		t.Fatal(err)
	}
	w.maxSize = 600
	for i := 0; i < 20; i++ {
		w.Add(Event{Kind: Step, Step: &StepInfo{Name: "Read", Detail: strings.Repeat("x", 100), Status: "done"}})
	}
	w.End(Failed, 1, "boom")
	evs, _ := Read(dir, "r-01", 0)
	var cut int
	for _, e := range evs {
		if e.Kind == Truncated {
			cut++
		}
	}
	if cut != 1 || !Over(evs) || evs[len(evs)-1].Error != "boom" || len(evs) > 10 {
		t.Errorf("%d events, %d cut marks: %+v", len(evs), cut, evs[len(evs)-1])
	}
}

func TestLongTextIsCut(t *testing.T) {
	dir := t.TempDir()
	w, _ := Open(dir, "r-02")
	w.Add(Event{Kind: Step, Step: &StepInfo{Name: "Bash", Detail: strings.Repeat("é", 1000), Status: "done"}})
	w.End(Failed, 2, strings.Repeat("e", 5000))
	evs, _ := Read(dir, "r-02", 0)
	if len(evs[0].Step.Detail) > maxDetail || !strings.HasSuffix(evs[0].Step.Detail, "…") {
		t.Errorf("detail %d bytes", len(evs[0].Step.Detail))
	}
	if !strings.HasSuffix(evs[0].Step.Detail, "é…") {
		t.Error("a cut split a character")
	}
	if len(evs[1].Error) > maxError {
		t.Errorf("error %d bytes", len(evs[1].Error))
	}
}

func TestARunCarriesOnItsNumbering(t *testing.T) {
	dir := t.TempDir()
	w, _ := Open(dir, "r-03")
	w.Add(Event{Kind: Started})
	w.Close()
	w, _ = Open(dir, "r-03")
	w.Add(Event{Kind: Route, Harness: "codex"})
	w.Close()
	evs, _ := Read(dir, "r-03", 0)
	if len(evs) != 2 || evs[1].Seq != 2 {
		t.Errorf("%+v", evs)
	}
}

func TestReopeningMendsAHalfLineAndKeepsAnEnd(t *testing.T) {
	dir := t.TempDir()
	w, _ := Open(dir, "r-0d")
	w.Add(Event{Kind: Started})
	w.Close()
	f, _ := os.OpenFile(Path(dir, "r-0d"), os.O_WRONLY|os.O_APPEND, 0o600)
	f.WriteString(`{"schema":"afk-event/1","seq":2,"ki`)
	f.Close()
	w, _ = Open(dir, "r-0d")
	w.End(Done, 0, "")
	evs, _ := Read(dir, "r-0d", 0)
	if len(evs) != 2 || evs[1].Kind != Ended || evs[1].Seq != 2 {
		t.Fatalf("%+v", evs)
	}
	w, _ = Open(dir, "r-0d")
	w.Add(Event{Kind: Step, Step: &StepInfo{Name: "late", Status: "done"}})
	w.Close()
	if evs, _ := Read(dir, "r-0d", 0); len(evs) != 2 {
		t.Errorf("written after its end: %+v", evs)
	}
}

func TestFollowSeesEventsAsTheyCome(t *testing.T) {
	dir := t.TempDir()
	w, _ := Open(dir, "r-04")
	w.Add(Event{Kind: Started, Where: "bg"})
	var mu sync.Mutex
	var got []string
	done := make(chan int)
	go func() {
		last, _ := Follow(context.Background(), dir, "r-04", 0, 5*time.Millisecond, nil, func(e Event) {
			mu.Lock()
			got = append(got, e.Kind)
			mu.Unlock()
		})
		done <- last
	}()
	time.Sleep(30 * time.Millisecond)
	w.Add(Event{Kind: Step, Step: &StepInfo{Name: "Edit", Status: "done"}})
	time.Sleep(30 * time.Millisecond)
	w.End(Done, 0, "")
	select {
	case last := <-done:
		if last != 3 {
			t.Errorf("last %d", last)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Follow didn't stop at the end")
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(got, ",") != "started,step,ended" {
		t.Errorf("%v", got)
	}
}

func TestFollowGivesUpOnAGoneRun(t *testing.T) {
	dir := t.TempDir()
	w, _ := Open(dir, "r-05")
	w.Add(Event{Kind: Started})
	w.Close()
	n := 0
	last, err := Follow(context.Background(), dir, "r-05", 0, time.Millisecond, func() bool { n++; return n > 3 }, func(Event) {})
	if err != ErrGone || last != 1 {
		t.Errorf("%d %v", last, err)
	}
}

func TestFollowStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := Follow(ctx, t.TempDir(), "r-06", 0, time.Millisecond, nil, func(Event) {})
	if err == nil {
		t.Error("no error")
	}
}

func TestPruneAndRuns(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"r-a1", "r-b2"} {
		w, _ := Open(dir, id)
		w.End(Done, 0, "")
	}
	old := time.Now().Add(-40 * 24 * time.Hour)
	if err := os.Chtimes(Path(dir, "r-a1"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/notes.ndjson", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ids := Runs(dir); len(ids) != 2 || ids[0] != "r-b2" {
		t.Errorf("runs %v", ids)
	}
	if n := Prune(dir, time.Now().Add(-30*24*time.Hour)); n != 1 {
		t.Errorf("pruned %d", n)
	}
	if ids := Runs(dir); len(ids) != 1 || ids[0] != "r-b2" {
		t.Errorf("after prune %v", ids)
	}
	if _, err := os.Stat(dir + "/notes.ndjson"); err != nil {
		t.Error("prune took a file that isn't a run's")
	}
}

func TestAWriterIsSeenOnlyWhileItWrites(t *testing.T) {
	dir := t.TempDir()
	if Writing(dir, "r-0e") {
		t.Error("writing before it opened")
	}
	w, err := Open(dir, "r-0e")
	if err != nil {
		t.Fatal(err)
	}
	if !Writing(dir, "r-0e") {
		t.Error("not writing while open")
	}
	if _, err := Open(dir, "r-0e"); err == nil {
		t.Error("two writers for one run")
	}
	w.End(Done, 0, "")
	if Writing(dir, "r-0e") {
		t.Error("writing after its end")
	}
	if _, err := os.Stat(lockPath(dir, "r-0e")); err == nil {
		t.Error("the lock file outlived the writer")
	}
}

func TestFollowEndsWhenTheFileGoes(t *testing.T) {
	dir := t.TempDir()
	w, _ := Open(dir, "r-10")
	w.Add(Event{Kind: Started})
	go func() {
		time.Sleep(30 * time.Millisecond)
		w.Close()
		os.Remove(Path(dir, "r-10"))
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Follow(ctx, dir, "r-10", 0, 5*time.Millisecond, nil, func(Event) {}); err != ErrGone {
		t.Errorf("%v", err)
	}
}

func TestAFullFileStaysCutWhenReopened(t *testing.T) {
	dir := t.TempDir()
	w, _ := Open(dir, "r-11")
	w.maxSize = 300
	for i := 0; i < 10; i++ {
		w.Add(Event{Kind: Step, Step: &StepInfo{Name: "Read", Detail: strings.Repeat("x", 100), Status: "done"}})
	}
	w.Close()
	w, _ = Open(dir, "r-11")
	w.Add(Event{Kind: Step, Step: &StepInfo{Name: "Read", Status: "done"}})
	w.End(Done, 0, "")
	evs, _ := Read(dir, "r-11", 0)
	cut := 0
	for _, e := range evs {
		if e.Kind == Truncated {
			cut++
		}
		if e.Kind == Step && e.Step.Detail == "" {
			t.Error("a step after the cut was kept")
		}
	}
	if cut != 1 || !Over(evs) {
		t.Errorf("%d marks: %+v", cut, evs)
	}
}

func TestInvalidUTF8StaysInItsLimit(t *testing.T) {
	if got := oneLine(strings.Repeat("\xff", 500), maxDetail); len(got) > maxDetail {
		t.Errorf("%d bytes", len(got))
	}
}

func TestTailerPassesOnOnlyWhatIsNew(t *testing.T) {
	dir := t.TempDir()
	old, _ := Open(dir, "r-0a")
	old.Add(Event{Kind: Started})
	tl := &Tailer{Dir: dir}
	if evs := tl.Poll(); len(evs) != 0 {
		t.Fatalf("the first look passed on %+v", evs)
	}
	old.Add(Event{Kind: Step, Step: &StepInfo{Name: "Read", Status: "done"}})
	w, _ := Open(dir, "r-0b")
	w.Add(Event{Kind: Started, Where: "bg"})
	evs := tl.Poll()
	got := map[string][]int{}
	for _, e := range evs {
		got[e.Run] = append(got[e.Run], e.Seq)
	}
	if len(evs) != 2 || len(got["r-0a"]) != 1 || got["r-0a"][0] != 2 || len(got["r-0b"]) != 1 {
		t.Fatalf("%+v", evs)
	}
	if evs := tl.Poll(); len(evs) != 0 {
		t.Errorf("passed on twice: %+v", evs)
	}
	// A file begun again is read from its start.
	w.Close()
	_ = os.Remove(Path(dir, "r-0b"))
	tl.Poll()
	w, _ = Open(dir, "r-0b")
	w.End(Done, 0, "")
	if evs := tl.Poll(); len(evs) != 1 || evs[0].Kind != Ended {
		t.Errorf("after a new file: %+v", evs)
	}
	old.Close()
}

func TestLastReadsTheNewestEvent(t *testing.T) {
	dir := t.TempDir()
	if _, ok := Last(dir, "r-0c"); ok {
		t.Error("no file, an event")
	}
	w, _ := Open(dir, "r-0c")
	for i := 0; i < 200; i++ {
		w.Add(Event{Kind: Step, Step: &StepInfo{Name: "Read", Detail: strings.Repeat("x", 300), Status: "done"}})
	}
	w.End(Stopped, 130, "")
	e, ok := Last(dir, "r-0c")
	if !ok || e.Kind != Ended || e.Status != Stopped || e.Seq != 201 {
		t.Errorf("%+v %v", e, ok)
	}
}
