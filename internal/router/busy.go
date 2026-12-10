package router

import (
	"fmt"
	"strings"
)

// BusyUtil is the share of a GPU's cores, averaged over a few seconds,
// that programs other than AFK and the model engines may use before
// AFK sends work elsewhere.
const BusyUtil = 30

// GPUBusy is what this machine's GPUs are doing besides the local
// models: a game, a render, another user's job.
type GPUBusy struct {
	// Util is the most any GPU was kept busy by those programs, averaged
	// over the read (UtilKnown), and Why names them ("game.exe 78%").
	Util      int    `json:"util"`
	UtilKnown bool   `json:"util_known"`
	Why       string `json:"why,omitempty"`
	// Room is the memory a model may load into (RoomKnown): the GPUs'
	// memory less what other programs hold. Memory the engines hold
	// counts as room, since an engine lets its idle models go for a new
	// one.
	Room      int64 `json:"room,omitempty"`
	RoomKnown bool  `json:"room_known"`
	// Total is the memory of the GPUs Room is on.
	Total int64 `json:"total,omitempty"`
	// SpanMS is how long the read sampled.
	SpanMS int64 `json:"span_ms,omitempty"`
}

// Busy reports whether other programs keep the GPU too busy for a local
// model now.
func (b *GPUBusy) Busy() bool {
	return b != nil && b.UtilKnown && b.Util > BusyUtil
}

// BusyText says why local models were passed over, "" when they
// weren't.
func (b *GPUBusy) BusyText() string {
	if !b.Busy() {
		return ""
	}
	t := fmt.Sprintf("the GPU is %d%% busy with other programs", b.Util)
	if b.Why != "" {
		t += " (" + b.Why + ")"
	}
	return t
}

// tooBig says why a cold model can't load now: its weights alone take
// more memory than other programs leave, though the GPUs would hold it
// without them ("" when it may fit, when a model bigger than the GPUs
// would be split with system memory anyway, or when a figure is
// unknown).
func (b *GPUBusy) tooBig(size int64) string {
	if b == nil || !b.RoomKnown || size <= 0 {
		return ""
	}
	// The weights and a tenth more for the engine's buffers: a floor,
	// the context cache comes on top.
	return b.short(size+size/10, "it needs at least")
}

// tooBigToWake says why a sleeping vLLM server can't wake now: waking
// takes back the GPU memory sleeping freed, and other programs leave
// less ("" when it may fit or a figure is unknown).
func (b *GPUBusy) tooBigToWake(need int64) string {
	if b == nil || !b.RoomKnown || need <= 0 {
		return ""
	}
	return b.short(need, "waking it takes back")
}

func (b *GPUBusy) short(need int64, what string) string {
	if need <= b.Room || need > b.Total {
		return ""
	}
	return fmt.Sprintf("%s %s and other programs leave %s of GPU memory", what, gib(need), gib(b.Room))
}

func gib(n int64) string {
	s := fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	return strings.Replace(s, ".0 GB", " GB", 1)
}

// sizeOf is the bytes of a model's weights as its engine reported them.
func (le LocalEngine) sizeOf(model string) int64 {
	for k, v := range le.Sizes {
		if strings.EqualFold(k, model) {
			return v
		}
	}
	return 0
}
