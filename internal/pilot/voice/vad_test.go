package voice

import (
	"bytes"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

const word = 300 * time.Millisecond

// hiss is very quiet steady noise, like a headset in a silent room.
func hiss(d time.Duration) []byte {
	rng := rand.New(rand.NewPCG(1, 2))
	return samples(d, func(int) float64 { return float64(rng.IntN(21) - 10) })
}

// buzz is a loud 150 Hz pulse with harmonics, which passes for a vowel.
func buzz(d time.Duration) []byte {
	return samples(d, func(i int) float64 {
		x := 2 * math.Pi * 150 * float64(i) / sampleRate
		return 3000 * (math.Sin(x) + math.Sin(2*x)/2 + math.Sin(3*x)/3)
	})
}

func samples(d time.Duration, f func(int) float64) []byte {
	pcm := make([]byte, int(d.Seconds()*sampleRate)*2)
	for i := 0; i < len(pcm); i += 2 {
		v := uint16(int16(f(i / 2)))
		pcm[i], pcm[i+1] = byte(v), byte(v>>8)
	}
	return pcm
}

func samplesScaled(pcm []byte, by float64) []byte {
	return samples(Audio{pcm: pcm}.Duration(), func(i int) float64 {
		return by * float64(int16(uint16(pcm[2*i])|uint16(pcm[2*i+1])<<8))
	})
}

// The end of a long sentence in a noisy room must still count as speech.
func TestDetectorLongSentence(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	noisy := func(pcm []byte) []byte {
		for i := 0; i < len(pcm); i += 2 {
			v := int16(uint16(pcm[i])|uint16(pcm[i+1])<<8)/6 + int16(rng.IntN(241)-120)
			pcm[i], pcm[i+1] = byte(v), byte(uint16(v)>>8)
		}
		return pcm
	}
	quiet := func(pcm []byte) []byte { return samplesScaled(pcm, 0.4) }
	var d detector
	run := func(pcm []byte) (sound, onset int) {
		for ; len(pcm) >= frameBytes; pcm = pcm[frameBytes:] {
			v := d.frame(pcm[:frameBytes])
			if v.sound {
				sound++
			}
			if v.onset {
				onset++
			}
		}
		return
	}
	run(noisy(hiss(6 * time.Second)))
	if s, o := run(noisy(hiss(4 * time.Second))); s > 0 || o > 0 {
		t.Error("noise alone", s, o)
	}
	syllable := append(buzz(180*time.Millisecond), hiss(100*time.Millisecond)...)
	run(noisy(bytes.Repeat(syllable, 30)))
	if s, _ := run(noisy(quiet(buzz(word)))); s < 14 {
		t.Errorf("only %d of 15 frames of the last word", s)
	}
}

// static is noise without any pitch, up to the given sample value.
func static(d time.Duration, loud float64) []byte {
	rng := rand.New(rand.NewPCG(3, 4))
	return samples(d, func(int) float64 { return loud * (2*rng.Float64() - 1) })
}

// verdicts runs whole frames and also returns the index of the first onset,
// or -1 without one.
func verdicts(d *detector, pcm []byte) (all []verdict, onset int) {
	onset = -1
	for ; len(pcm) >= frameBytes; pcm = pcm[frameBytes:] {
		v := d.frame(pcm[:frameBytes])
		if v.onset && onset < 0 {
			onset = len(all)
		}
		all = append(all, v)
	}
	return all, onset
}

func TestDetectorOnset(t *testing.T) {
	const frame = 20 * time.Millisecond
	for _, tc := range []struct {
		name  string
		pcm   []byte
		onset int
	}{
		{"pitched sound starts within three frames", buzz(word), 2},
		{"unpitched sound needs twice as long", static(word, 1000), 5},
		{"click", static(frame, 8000), -1},
		{"knock", static(4*frame, 8000), -1},
		{"quiet hiss", hiss(word), -1},
	} {
		var d detector
		if _, at := verdicts(&d, hiss(time.Second)); at >= 0 {
			t.Error(tc.name, "began in a quiet room at frame", at)
		}
		// The quiet afterwards must not complete an onset either.
		if _, at := verdicts(&d, append(tc.pcm, hiss(time.Second)...)); at != tc.onset {
			t.Errorf("%s: first onset at frame %d, want %d", tc.name, at, tc.onset)
		}
	}
	// Soft speech from the very first frame must not be taken for the floor.
	var d detector
	if _, at := verdicts(&d, samplesScaled(buzz(word), 0.15)); at < 0 || at > 2 {
		t.Error("speech without any quiet before it: first onset at frame", at)
	}
}

// A single click must not extend the pause that ends an utterance.
func TestDetectorClickIsNotSound(t *testing.T) {
	var d detector
	verdicts(&d, hiss(time.Second))
	all, _ := verdicts(&d, append(static(20*time.Millisecond, 1000), hiss(time.Second)...))
	for i, v := range all {
		if v.sound {
			t.Error("sound in frame", i)
		}
	}
}

// A fan is loud enough to pass for speech until the floor has caught up.
// Speech under the usual margin over that floor must then still be heard.
func TestDetectorLearnsSteadyNoise(t *testing.T) {
	var d detector
	verdicts(&d, hiss(time.Second))
	fan := static(6*time.Second, 400)
	learned := 4 * bytesPerSec
	if _, at := verdicts(&d, fan[:learned]); at < 0 {
		t.Error("the fan was never loud enough to matter")
	}
	all, at := verdicts(&d, fan[learned:])
	for i, v := range all {
		if v.sound {
			t.Error("still sound in frame", i)
		}
	}
	if at >= 0 {
		t.Error("still an onset at frame", at)
	}
	if _, at := verdicts(&d, samplesScaled(buzz(word), 0.28)); at < 0 || at > 2 {
		t.Error("speech over the fan: first onset at frame", at)
	}
}

// Digital silence has no energy to divide by, and a source at its limits must
// not push the result out of range or leave the detector deaf.
func TestDetectorExtremes(t *testing.T) {
	var d detector
	all, _ := verdicts(&d, make([]byte, 2*bytesPerSec))
	for i, v := range all {
		if v != (verdict{}) {
			t.Fatalf("silent frame %d: %+v", i, v)
		}
	}
	clipped := samples(word, func(i int) float64 {
		if i*300/sampleRate%2 == 0 { // 150 Hz
			return math.MaxInt16
		}
		return math.MinInt16
	})
	all, at := verdicts(&d, clipped)
	for i, v := range all {
		if !v.sound || !(v.rms > 0.99 && v.rms <= 1) { // also catches NaN
			t.Errorf("clipped frame %d: %+v", i, v)
		}
	}
	if at < 0 || at > 2 {
		t.Error("clipped speech: first onset at frame", at)
	}
	verdicts(&d, make([]byte, 2*bytesPerSec))
	if _, at := verdicts(&d, buzz(word)); at < 0 || at > 2 {
		t.Error("speech after clipping: first onset at frame", at)
	}
	// A source stuck at full scale carries no sound, however high its level.
	stuck := samples(time.Second, func(int) float64 { return math.MaxInt16 })
	d = detector{}
	if _, at := verdicts(&d, stuck); at >= 0 {
		t.Error("constant level: onset at frame", at)
	}
}

// vowel is buzz at another pitch and at the given level (rms, full scale 1).
func vowel(d time.Duration, hz, level float64) []byte {
	return samples(d, func(i int) float64 {
		x := 2 * math.Pi * hz * float64(i) / sampleRate
		return level * 32768 / 0.825 * (math.Sin(x) + math.Sin(2*x)/2 + math.Sin(3*x)/3)
	})
}

// ring is a struck object: a tone that fades by a factor e in every tau.
func ring(hz, level float64, tau time.Duration) []byte {
	return samples(200*time.Millisecond, func(i int) float64 {
		s := float64(i) / sampleRate
		return level * 32768 * math.Exp(-s/tau.Seconds()) * math.Sin(2*math.Pi*hz*s)
	})
}

// heard counts the frames with sound.
func heard(d *detector, pcm []byte) (n int) {
	all, _ := verdicts(d, pcm)
	for _, v := range all {
		if v.sound {
			n++
		}
	}
	return n
}

// Speech with only short closures must not become its own noise floor, or a
// quieter last word is lost.
func TestDetectorShortGaps(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name          string
		syllable, gap time.Duration
		hz, level     float64
	}{
		{"40 ms gaps", 180 * ms, 40 * ms, 150, 0.03},
		{"40 ms gaps off the frame grid", 187 * ms, 40 * ms, 150, 0.03},
		{"soft speech", 187 * ms, 40 * ms, 150, 0.0126},
		{"low voice", 193 * ms, 40 * ms, 85, 0.03},
		{"high voice", 193 * ms, 40 * ms, 280, 0.03},
		{"one gap in two seconds", 1960 * ms, 40 * ms, 150, 0.03},
	} {
		var d detector
		verdicts(&d, hiss(time.Second))
		syllable := append(vowel(tc.syllable, tc.hz, tc.level), hiss(tc.gap)...)
		sentence := bytes.Repeat(syllable, int(8*time.Second/(tc.syllable+tc.gap)))
		// Whole frames, so that the word starts where the count does.
		verdicts(&d, sentence[:len(sentence)/frameBytes*frameBytes])
		verdicts(&d, vowel(1500*ms, tc.hz, tc.level))
		if n := heard(&d, vowel(word, tc.hz, 0.4*tc.level)); n < 14 {
			t.Errorf("%s: only %d of 15 frames of the last word", tc.name, n)
		}
	}
}

// A struck key or cup rings with a clear pitch. Within one frame that is
// still a click. The same tone counts once it lasts.
func TestDetectorRingingClick(t *testing.T) {
	for _, hz := range []float64{300, 1000, 2500} {
		var d detector
		verdicts(&d, hiss(time.Second))
		for range 5 {
			if n := heard(&d, append(ring(hz, 0.3, 4*time.Millisecond), hiss(word)...)); n > 0 {
				t.Errorf("%v Hz click: sound in %d frames", hz, n)
			}
		}
		if n := heard(&d, append(ring(hz, 0.3, 40*time.Millisecond), hiss(word)...)); n < 5 {
			t.Errorf("%v Hz tone: sound in only %d frames", hz, n)
		}
	}
	// A very short or a quiet word is no click.
	var d detector
	verdicts(&d, hiss(time.Second))
	all, at := verdicts(&d, vowel(60*time.Millisecond, 150, 0.004))
	if at != 2 || !all[1].sound || !all[2].sound {
		t.Error("60 ms of soft speech:", at, all)
	}
	verdicts(&d, vowel(word, 85, 0.35))
	if n := heard(&d, vowel(word, 85, 0.01)); n < 14 {
		t.Errorf("only %d of 15 frames of a quiet word after a loud one", n)
	}
}

// What a loud word leaves behind is a pause, but only for a few seconds.
func TestDetectorPauseAfterLoudWord(t *testing.T) {
	var d detector
	verdicts(&d, hiss(time.Second))
	verdicts(&d, vowel(word, 150, 0.35))
	breath := static(word, 280) // rms 0.005
	// The word itself still rings through the first frame.
	if n := heard(&d, breath); n > 1 {
		t.Errorf("sound in %d frames of the tail", n)
	}
	verdicts(&d, hiss(6*time.Second))
	if n := heard(&d, breath); n < 14 {
		t.Errorf("sound in only %d of 15 frames once the loud word is long past", n)
	}
	// Frames of a word that has ended must not start another.
	verdicts(&d, vowel(word, 150, 0.35))
	verdicts(&d, hiss(20*time.Millisecond))
	if _, at := verdicts(&d, hiss(word)); at >= 0 {
		t.Error("onset after the word, at frame", at)
	}
}

// Steady noise must end up as silence whatever its color, also after the
// source drops a frame. Only what stands well above it starts an utterance.
func TestDetectorSteadyNoiseColors(t *testing.T) {
	var low float64
	white := rand.New(rand.NewPCG(7, 8))
	const d10 = 10 * time.Second
	for _, tc := range []struct {
		name string
		pcm  []byte
	}{
		{"white", static(d10, 200)},
		{"rumble", samples(d10, func(int) float64 { // mostly below 300 Hz
			low += (2*white.Float64() - 1 - low) * 0.11
			return 1000 * low
		})},
		{"hum", samples(d10, func(i int) float64 {
			return 200 * math.Sin(2*math.Pi*120*float64(i)/sampleRate)
		})},
	} {
		var d detector
		verdicts(&d, tc.pcm[:4*bytesPerSec])
		if n := heard(&d, tc.pcm[4*bytesPerSec:]); n > 0 {
			t.Errorf("%s: sound in %d frames after four seconds", tc.name, n)
		}
	}
	for _, tc := range []struct {
		name  string
		pcm   []byte
		onset int
	}{
		{"three times the noise", static(word, 560), -1},
		{"four times the noise", static(word, 850), 5},
		{"a dropped frame", append(make([]byte, frameBytes), static(time.Second, 200)...), -1},
	} {
		var d detector
		verdicts(&d, static(4*time.Second, 200))
		if _, at := verdicts(&d, tc.pcm); at != tc.onset {
			t.Errorf("%s: first onset at frame %d, want %d", tc.name, at, tc.onset)
		}
	}
}

// Separate clicks must not add up to an utterance.
func TestDetectorSparseClicks(t *testing.T) {
	var d detector
	verdicts(&d, hiss(time.Second))
	click := append(static(20*time.Millisecond, 8000), hiss(100*time.Millisecond)...)
	if _, at := verdicts(&d, bytes.Repeat(click, 40)); at >= 0 {
		t.Error("onset at frame", at)
	}
}

func TestDetectorFrameContract(t *testing.T) {
	pcm := buzz(word)
	var exact, long detector
	for at := 0; at+2*frameBytes <= len(pcm); at += frameBytes {
		a, b := exact.frame(pcm[at:at+frameBytes]), long.frame(pcm[at:])
		if a != b {
			t.Fatalf("bytes after the frame changed %+v to %+v", a, b)
		}
	}
	// The reported level includes an offset that the decisions ignore.
	stuck := samples(time.Second, func(int) float64 { return 16384 })
	var d detector
	all, _ := verdicts(&d, stuck)
	if v := all[len(all)-1]; v.rms != 0.5 || v.sound || v.onset {
		t.Errorf("constant input: %+v", v)
	}
	defer func() {
		if recover() == nil {
			t.Error("a short frame must panic")
		}
	}()
	d.frame(make([]byte, frameBytes-2))
}

// These are shortcomings, pinned so that a change to them is noticed. The
// caller must bound an utterance and must not read an onset as speech.
func TestDetectorKnownLimits(t *testing.T) {
	quiet := func() *detector {
		var d detector
		verdicts(&d, hiss(time.Second))
		return &d
	}
	// The cap on the thresholds keeps speech audible in a loud place. Steady
	// noise above it never counts as silence.
	d := quiet()
	fan := static(20*time.Second, 1300) // -33 dBFS
	verdicts(d, fan[:10*bytesPerSec])
	if n := heard(d, fan[10*bytesPerSec:]); n != 500 {
		t.Errorf("loud fan: sound in %d of 500 frames", n)
	}
	// A knock that rings on is like a short syllable, and starts an utterance.
	if _, at := verdicts(quiet(), ring(120, 0.3, 20*time.Millisecond)); at != 2 {
		t.Error("ringing knock: first onset at frame", at)
	}
	// A click that reaches into a second frame counts as sound.
	late := append(hiss(15*time.Millisecond), ring(1000, 0.3, 5*time.Millisecond)...)
	if n := heard(quiet(), late); n != 1 {
		t.Errorf("click across two frames: sound in %d frames", n)
	}
	// Over learned noise of rms 0.005 a word needs some 11 dB, even with a
	// clear pitch.
	for level, want := range map[float64]int{0.0155: -1, 0.022: 2} {
		d = quiet()
		verdicts(d, static(4*time.Second, 285))
		if _, at := verdicts(d, vowel(word, 150, level)); at != want {
			t.Errorf("word of %v over noise: first onset at frame %d, want %d", level, at, want)
		}
	}
	// Two lost frames in a row look like a quiet room, so the noise after
	// them starts an utterance.
	d = quiet()
	verdicts(d, static(4*time.Second, 285))
	if _, at := verdicts(d, append(make([]byte, 2*frameBytes), static(word, 285)...)); at != 7 {
		t.Error("noise after two lost frames: first onset at frame", at)
	}
	// Gaps of 20 ms do not show the noise floor.
	d = quiet()
	syllable := append(vowel(180*time.Millisecond, 150, 0.03), hiss(20*time.Millisecond)...)
	verdicts(d, bytes.Repeat(syllable, 40))
	if n := heard(d, vowel(word, 150, 0.012)); n != 0 {
		t.Errorf("last word after 20 ms gaps: %d of 15 frames", n)
	}
}
