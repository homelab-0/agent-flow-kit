package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/lease"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

func init() {
	core.GPUBusy = gpuBusy
}

// busyRead reads the GPUs for routing: four reads a second apart, so
// how busy a GPU is is a three-second average. Tests replace it.
var busyRead = func(ctx context.Context) gpuNowView {
	return gpuNowRead(ctx, 4, time.Second)
}

// busyAFKRuns reports whether AFK runs on a local model now: then a
// GPU's whole-card figure may be AFK's own work. Tests replace it.
var busyAFKRuns = func() bool {
	_, e := engineOps()
	return len(lease.Live(e.State, leaseAlive)) > 0
}

// busyKept is the last read, which routes within busyKeep of it share:
// the TUI and afk serve route many times a minute, and a read samples
// for three seconds.
var busyKept struct {
	turn chan struct{} // held by the one read under way
	at   time.Time
	b    *router.GPUBusy
}

func init() { busyKept.turn = make(chan struct{}, 1) }

const busyKeep = 10 * time.Second

// gpuBusy is what the GPUs are doing besides the local models, for
// routing (core.GPUBusy). Nil when no GPU was read.
func gpuBusy(ctx context.Context) *router.GPUBusy {
	// One read at a time; a caller that gives up stops waiting for it.
	select {
	case busyKept.turn <- struct{}{}:
	case <-ctx.Done():
		return nil
	}
	defer func() { <-busyKept.turn }()
	if !busyKept.at.IsZero() && time.Since(busyKept.at) < busyKeep {
		return busyKept.b
	}
	// Another AFK (each CLI run is a process of its own) may have read
	// the GPUs just now.
	if b, at, ok := busyFile(); ok {
		busyKept.at, busyKept.b = at, b
		return b
	}
	b := readBusy(ctx)
	// A read cut short lacks figures (who holds the GPU, read last): it
	// is no read at all.
	if ctx.Err() != nil {
		return nil
	}
	busyKept.at, busyKept.b = time.Now(), b
	busyKeepFile(b)
	return b
}

// busyPath is where the last read is kept for other AFK processes; ""
// keeps none. Tests replace it.
var busyPath = func() string {
	_, e := engineOps()
	if e.State == "" {
		return ""
	}
	return filepath.Join(e.State, "gpu-busy.json")
}

type busyKeptFile struct {
	At   time.Time       `json:"at"`
	Busy *router.GPUBusy `json:"busy"`
}

// busyFile is the read another AFK made within busyKeep.
func busyFile() (*router.GPUBusy, time.Time, bool) {
	p := busyPath()
	if p == "" {
		return nil, time.Time{}, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, time.Time{}, false
	}
	var f busyKeptFile
	if json.Unmarshal(b, &f) != nil {
		return nil, time.Time{}, false
	}
	if age := time.Since(f.At); age < 0 || age >= busyKeep {
		return nil, time.Time{}, false
	}
	return f.Busy, f.At, true
}

func busyKeepFile(b *router.GPUBusy) {
	p := busyPath()
	if p == "" {
		return
	}
	out, _ := json.Marshal(busyKeptFile{At: time.Now().UTC(), Busy: b})
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = statefile.WriteFile(p, out)
}

func readBusy(ctx context.Context) *router.GPUBusy {
	v := busyRead(ctx)
	if len(v.GPUs) == 0 {
		return nil
	}
	b := &router.GPUBusy{SpanMS: v.SpanMS, RoomKnown: true}
	afk := -1 // read once, when a GPU needs it
	// A GPU in the CPU (sharing system memory) beside one with memory of
	// its own isn't where models run: the desktop and the browser keep
	// it busy, and that says nothing about the other.
	discrete := false
	for _, g := range v.GPUs {
		discrete = discrete || !(g.Integrated || g.Unified)
	}
	for _, g := range v.GPUs {
		if discrete && (g.Integrated || g.Unified) {
			continue
		}
		util, known, why := othersUtil(g, func() bool {
			if afk < 0 {
				afk = 0
				if busyAFKRuns() {
					afk = 1
				}
			}
			return afk == 1
		})
		if known {
			if !b.UtilKnown || util > b.Util {
				b.Util, b.Why = util, why
			}
			b.UtilKnown = true
		}
		if room, ok := gpuRoom(g); ok {
			b.Room += room
			b.Total += g.VRAMTotal
		} else {
			b.RoomKnown = false
		}
	}
	if !b.RoomKnown {
		b.Room, b.Total = 0, 0
	}
	return b
}

// othersUtil is how busy programs other than AFK and the engines keep
// one GPU, with who they are. Each program's own figure (nvidia-smi
// pmon) counts, never above the GPU's three-second average; a full list
// with no other program on it is 0. Without those, the GPU's average counts as theirs when no engine is listed on
// it and no AFK run uses a local model now; otherwise it is unknown.
func othersUtil(g gpuNow, afkRuns func() bool) (util int, known bool, why string) {
	o := g.Others
	// A list that can't show every program (graphics ones left out,
	// other users' hidden) settles it only when what it shows is over
	// the line already.
	if o.UtilKnown && g.ProcsKnown && (!o.Partial || o.Util > router.BusyUtil) {
		util = o.Util
		if g.UtilReads > 0 {
			util = min(util, g.UtilAvg)
		}
		return util, true, otherNames(g, true)
	}
	if g.UtilReads == 0 {
		return 0, false, ""
	}
	for _, ow := range g.Owners {
		if ow.Kind != localengine.OwnerOther {
			return 0, false, "" // an engine is on it: whose share is whose is unknown
		}
	}
	if afkRuns() {
		return 0, false, ""
	}
	why = otherNames(g, false)
	if why == "" {
		why = "which programs isn't known"
	}
	return g.UtilAvg, true, why
}

// otherNames names the other programs on a GPU, busiest first where
// their figures are known: "game.exe 78%, obs 6%".
func otherNames(g gpuNow, withUtil bool) string {
	var names []string
	type p struct {
		name string
		util int
	}
	var ps []p
	for i, pr := range g.Procs {
		if i >= len(g.Owners) || g.Owners[i].Kind != localengine.OwnerOther {
			continue
		}
		ps = append(ps, p{pr.Name, pr.Util})
	}
	for i := 1; i < len(ps); i++ {
		for j := i; j > 0 && ps[j].util > ps[j-1].util; j-- {
			ps[j], ps[j-1] = ps[j-1], ps[j]
		}
	}
	for i, x := range ps {
		if i == 3 {
			names = append(names, fmt.Sprintf("%d more", len(ps)-3))
			break
		}
		if withUtil && x.util > 0 {
			names = append(names, fmt.Sprintf("%s %d%%", x.name, x.util))
		} else {
			names = append(names, x.name)
		}
	}
	return strings.Join(names, ", ")
}

// gpuRoom is the memory an Ollama model may load into on one GPU: its
// free memory and what Ollama holds itself, since Ollama lets its idle
// models go for a new one. Every other program's memory, other
// engines' included (vLLM keeps what it took), is taken. Known only for
// a GPU with memory of its own whose programs were all listed with
// their memory (another user's Ollama service would be hidden, and its
// memory counted as taken); a GPU that shares system memory isn't
// counted here.
func gpuRoom(g gpuNow) (int64, bool) {
	if g.Unified || g.Integrated || !g.VRAMKnown || !g.UsedKnown || !g.ProcsKnown || g.ProcsPartial {
		return 0, false
	}
	var ollama int64
	for i, pr := range g.Procs {
		if i >= len(g.Owners) || !strings.HasPrefix(g.Owners[i].Label, "Ollama") {
			continue
		}
		if !pr.MemKnown {
			return 0, false
		}
		ollama += pr.Mem
	}
	// The programs are read a moment before the card's use: Ollama's
	// memory larger than the card's use now, or room past the card's
	// size, means one moved in between, and the room isn't known.
	room := g.VRAMTotal - g.VRAMUsed + ollama
	if ollama > g.VRAMUsed || room > g.VRAMTotal {
		return 0, false
	}
	return max(room, 0), true
}
