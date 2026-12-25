package voice

import (
	"encoding/binary"
	"math"
	"slices"
)

const frameBytes = bytesPerSec / 50 // the detector works on 20 ms at a time

// The detector compares each frame with the microphone's own noise floor.
// A pitch starts an utterance within three frames. Other loud sound needs
// twice as long, which a keyboard click or a knock does not reach. A hurried
// "stop" can lack a clear pitch, so pitch alone must not decide: a cough that
// gets through can still turn out to hold no words, but a missed stop has no
// remedy.
const (
	startMargin, startLevel       = 3.5, 0.003 // loud enough to begin, over the floor and at least
	continueMargin, continueLevel = 2.0, 0.002 // and to go on
	strictest                     = 0.018      // never demand more than this, however noisy
	belowPeak                     = 0.05       // 26 dB under the utterance's peak counts as a pause
	// The floor is the lowest smoothed level of the last three seconds. The
	// gaps between syllables hold it down through a long sentence, while a
	// fan that starts up is learned within that time.
	floorParts, floorPart   = 6, 25 // frames in each part
	pitched                 = 0.45  // normalized autocorrelation at the pitch lag
	onsetScore, onsetWindow = 6, 8  // a pitched frame scores 2, a merely loud one 1

	pitchRate = sampleRate / 2
	minLag    = pitchRate / 400
	maxLag    = pitchRate / 70
)

type verdict struct {
	rms          float64
	onset, sound bool
}

type detector struct {
	started bool
	smooth  float64
	lows    [floorParts]float64
	part    int
	peak    float64
	x, y    float64      // high-pass state
	recent  [320]float64 // 40 ms at half rate
	scores  [onsetWindow]int
	next    int
	run     int // frames with sound in a row
}

func (d *detector) frame(pcm []byte) verdict {
	const n = frameBytes / 2
	copy(d.recent[:], d.recent[n/2:])
	fresh := d.recent[len(d.recent)-n/2:]
	var sum, raw float64
	for i := range n {
		x := float64(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
		raw += x * x
		// Remove DC and rumble below roughly 80 Hz.
		d.y = x - d.x + 0.97*d.y
		d.x = x
		sum += d.y * d.y
		if i%2 == 0 {
			fresh[i/2] = d.y / 2
		} else {
			fresh[i/2] += d.y / 2
		}
	}
	rms := math.Sqrt(sum / n)

	if !d.started {
		// The first frames may already be speech. Begin with a quiet room,
		// or that speech would hide itself.
		d.started, d.smooth = true, rms
		for i := range d.lows {
			d.lows[i] = startLevel / startMargin
		}
	}
	d.smooth += (rms - d.smooth) * 0.5
	if d.part%floorPart == 0 {
		d.lows[d.part/floorPart%floorParts] = d.smooth
	}
	low := &d.lows[d.part/floorPart%floorParts]
	*low = min(*low, d.smooth)
	d.part++
	floor := slices.Min(d.lows[:])
	begin := min(strictest, max(startLevel, floor*startMargin))
	keep := min(strictest, max(continueLevel, floor*continueMargin, d.peak*belowPeak))
	d.peak = max(rms, d.peak*0.995) // halves in under three seconds

	score := 0
	if rms >= begin {
		score = 1
		if d.pitch() >= pitched {
			score = 2
		}
	}
	d.scores[d.next] = score
	d.next = (d.next + 1) % onsetWindow
	total := 0
	for _, v := range d.scores {
		total += v
	}
	if rms >= keep {
		d.run++
	} else {
		d.run = 0
	}
	return verdict{
		rms:   math.Sqrt(raw / n),
		onset: score > 0 && total >= onsetScore,
		sound: score == 2 || d.run >= 2, // one click does not extend a pause
	}
}

// pitch is the best normalized autocorrelation over human pitch lags.
func (d *detector) pitch() float64 {
	const n = len(d.recent) - maxLag
	a := d.recent[maxLag:]
	var ea float64
	for _, v := range a {
		ea += v * v
	}
	best := 0.0
	for lag := minLag; lag <= maxLag; lag++ {
		b := d.recent[maxLag-lag:][:n]
		var ab, eb float64
		for i, v := range a {
			ab += v * b[i]
			eb += b[i] * b[i]
		}
		if ab > 0 && eb > 0 {
			best = max(best, ab/math.Sqrt(ea*eb))
		}
	}
	return best
}
