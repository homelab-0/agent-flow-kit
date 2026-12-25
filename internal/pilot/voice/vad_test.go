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
