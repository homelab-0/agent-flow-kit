//go:build lab

// Voice with real sound, in the private PipeWire of testdata/sound-lab.sh.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// The stand-ins speak a language with a tone for each letter. So a word that is cut
// off is heard as its beginning, and two voices at once as neither.
const (
	labLetters  = "abcdefghijklmnopqrstuvwxyz'"
	labTone     = 45 * time.Millisecond // and then a gap of a third of that
	labLoad     = 300 * time.Millisecond
	labMishears = "/tmp/bin/mishears"    // if it exists, one word in five is wrong
	labThink    = 500 * time.Millisecond // whisper-cli with the base model on a fast computer
)

func init() {
	pilotSoundReal.listen = voice.Input.Listen // cancelling blurs the stand-in's letters
	switch filepath.Base(os.Args[0]) {
	case "espeak-ng":
		text, _ := io.ReadAll(os.Stdin)
		if slices.Contains(os.Args, "--stdout") {
			_, _ = os.Stdout.Write(labSpeech(string(text)))
			os.Exit(0)
		}
		play := exec.Command("pw-cat", "--playback", "--raw", "--rate", "16000", "--channels", "1", "--format", "s16", "-")
		play.Stdin = bytes.NewReader(labSpeech(string(text))[44:])
		if play.Run() != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "whisper-cli":
		time.Sleep(labLoad)
		file := os.Args[slices.Index(os.Args, "--file")+1]
		sound, err := io.ReadAll(os.Stdin)
		if file != "-" {
			sound, err = os.ReadFile(file)
		}
		if err != nil || len(sound) < 44 {
			os.Exit(1)
		}
		time.Sleep(labThink)
		words := strings.Fields(labWords(sound[44:]))
		if _, err := os.Stat(labMishears); err == nil {
			for i := 3; i < len(words); i += 5 {
				words[i] = "zebra"
			}
		}
		fmt.Println(strings.Join(words, " "))
		os.Exit(0)
	}
}

// labSounds has a burst of noise for each letter, always the same. It is as wide as
// speech, because echo cancelling is made for that and not for tones.
var labSounds = sync.OnceValue(func() (sounds [len(labLetters)][]float64) {
	for k := range sounds {
		r, n := rand.New(rand.NewPCG(uint64(k), 1)), int(labTone*16000/time.Second)
		a, b := 0.0, 0.0
		for i := range n {
			white := 2*r.Float64() - 1
			a += (white - a) * 0.7 // less of what is very high or very low
			b += (a - b) * 0.05
			sounds[k] = append(sounds[k], (a-b)*min(1, float64(min(i, n-i))/80))
		}
	}
	return sounds
})

// labSpeech is text as a WAV file with 16000 samples of 16 bits a second.
func labSpeech(text string) []byte {
	var pcm []byte
	silent := func(d time.Duration) { pcm = append(pcm, make([]byte, 2*int(d*16000/time.Second))...) }
	for _, r := range strings.ToLower(text) {
		switch k := strings.IndexRune(labLetters, r); {
		case k >= 0:
			for _, v := range labSounds()[k] {
				pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(12000*v)))
			}
			silent(labTone / 3)
		case r == ' ':
			silent(80 * time.Millisecond)
		case strings.ContainsRune(".,?!:", r):
			silent(220 * time.Millisecond)
		}
	}
	le, head := binary.LittleEndian, []byte("RIFF....WAVEfmt ")
	le.PutUint32(head[4:], uint32(36+len(pcm)))
	for _, v := range []uint32{16, 1<<16 | 1, 16000, 32000, 16<<16 | 2} {
		head = le.AppendUint32(head, v)
	}
	return append(le.AppendUint32(append(head, "data"...), uint32(len(pcm))), pcm...)
}

// labWords is the way back.
func labWords(pcm []byte) string {
	const step = 80 // 5 ms
	at := func(i int) float64 { return float64(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768 }
	letter := func(from int) string {
		best, which := 0.0, 0
		for k, sound := range labSounds() {
			for start := max(0, from-2*step); start < from+step && start+len(sound) <= len(pcm)/2; start++ {
				sum := 0.0
				for i, v := range sound {
					sum += at(start+i) * v
				}
				if sum = math.Abs(sum); sum > best {
					best, which = sum, k
				}
			}
		}
		return labLetters[which : which+1]
	}
	text, began, quiet := "", -1, 0
	for i := 0; i+step <= len(pcm)/2; i += step {
		loud := 0.0
		for j := i; j < i+step; j++ {
			loud = max(loud, math.Abs(at(j)))
		}
		switch {
		case loud >= 0.03 && began < 0:
			if quiet > 200*16 && text != "" {
				text += ","
			}
			if quiet > 50*16 && text != "" {
				text += " "
			}
			began, quiet = i, 0
		case began >= 0 && (loud < 0.03 || i-began >= 60*16):
			if i-began >= 20*16 {
				text += letter(began)
			}
			began = -1
		}
		if loud < 0.03 {
			quiet += step
		}
	}
	if text == "" {
		return "[BLANK_AUDIO]"
	}
	return text + "."
}

// labSound is a drive session with a scripted model on a desktop that is not real,
// and a voice with real sound. Its log says when what happened.
type labSound struct {
	*driveVoice
	t     *testing.T
	sound *pilotSound
	desk  *fakeDesk
	link  *fakeLink
	began time.Time
	end   context.CancelFunc

	speaker []string // options for the person's voice

	mu  sync.Mutex
	log []string
}

func (l *labSound) note(what string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.log = append(l.log, fmt.Sprintf("%5d ms  %s", time.Since(l.began).Milliseconds(), what))
}

// labTold notes what the session is told. Those below 0 are made up.
type labTold struct {
	voiceDrive
	l *labSound
}

func (d labTold) Approve(id int, yes bool) bool {
	d.l.note(fmt.Sprint("approve ", id, " ", yes))
	return id < 0 || d.voiceDrive.Approve(id, yes)
}
func (d labTold) Say(text string) bool {
	d.l.note("correction " + text)
	return d.l.speaker != nil || d.voiceDrive.Say(text) // the scripted model has no answer to a wrong one
}

// labCall is for programs that change the sound, so it makes sure of whose that is.
func labCall(t *testing.T, name string, args ...string) string {
	t.Helper()
	labPrivate(t)
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Fatal(name, args, err, string(out))
	}
	return string(out)
}

// labPrivate fails unless all sound here is the lab's own.
func labPrivate(t *testing.T) {
	t.Helper()
	for _, path := range []string{"/dev/snd", "/run"} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal(path, "is here, so this is not the private lab", err)
		}
	}
	for _, name := range []string{"PIPEWIRE_REMOTE", "PIPEWIRE_RUNTIME_DIR", "PULSE_SERVER", "DBUS_SESSION_BUS_ADDRESS"} {
		if os.Getenv(name) != "" {
			t.Fatal(name, "is set")
		}
	}
	pid, _ := os.ReadFile("/tmp/pipewire.pid")
	name, err := os.ReadFile("/proc/" + strings.TrimSpace(string(pid)) + "/comm")
	if err != nil || string(name) != "pipewire\n" || os.Getenv("XDG_RUNTIME_DIR") != "/tmp/rt" {
		t.Fatal("the private PipeWire is not running", err)
	}
	inputs, err := voice.Inputs(t.Context())
	if err != nil || len(inputs) != 2 || inputs[0].ID != "microphone" || inputs[1].ID != "other" {
		t.Fatal("other microphones than the lab's", inputs, err)
	}
}

func newLabSound(t *testing.T, script ...string) *labSound {
	t.Helper()
	labPrivate(t)
	t.Setenv("HOME", "/tmp/home") // with the model
	l := &labSound{t: t, began: time.Now()}
	var d *pilotDrive
	d, l.desk, l.link = newFakeDrive(t, func(_ *pilotDrive, e drive.Event) {
		if l.Event(e); e.Kind != drive.Looking && e.Kind != drive.Thinking && e.Kind != drive.Waiting {
			l.note("event " + e.Kind + " " + e.Text)
		}
	}, script...)
	l.sound = findPilotSound(t.Context())
	if !l.sound.Hears() || l.sound.mic.ID != "microphone" {
		t.Fatal(l.sound.Lines())
	}
	t.Log(l.sound.Lines())
	speak := l.sound.Speak()
	l.driveVoice = newDriveVoice(labTold{d, l}, func(ctx context.Context, text string) error {
		l.note("reads " + text)
		err := speak(ctx, text)
		l.note(fmt.Sprintf("read, %v", err))
		return err
	})
	listen := l.sound.parts.listen
	l.sound.parts.listen = func(in voice.Input, ctx context.Context, tr voice.Transcriber, emit func(voice.Event)) error {
		return listen(in, ctx, tr, func(e voice.Event) {
			if e.Level == 0 && e != (voice.Event{}) {
				l.note(fmt.Sprintf("hears %+v", e))
			}
			emit(e)
		})
	}
	ctx, end := context.WithCancel(t.Context())
	l.end = end
	go l.Run(ctx)
	go func() {
		for {
			select {
			case goal := <-l.Goals():
				l.note("goal " + goal)
				l.note(fmt.Sprintf("over, %v", l.Do(ctx, goal)))
			case <-ctx.Done():
				return
			}
		}
	}()
	if err := l.sound.Open(ctx, l.driveVoice, func() {}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		end()
		l.sound.Close()
		l.left()
		l.mu.Lock()
		defer l.mu.Unlock()
		t.Log("\n" + strings.Join(l.log, "\n"))
	})
	l.until("the microphone", func() bool { return l.sound.State().State == pilotMicListening })
	return l
}

// left fails if a program that AFK started is still there.
func (l *labSound) left() {
	if found := labPrograms("whisper-cli", "espeak-ng", "pw-record", labCleaner); len(found) > 0 {
		l.t.Error("left behind", found)
	}
}

// labPrograms finds processes by the name they were started with.
func labPrograms(names ...string) (pids []int) {
	files, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, file := range files {
		line, _ := os.ReadFile(file)
		first, _, _ := strings.Cut(string(line), "\x00")
		if slices.Contains(names, filepath.Base(first)) || slices.Contains(names, first) {
			pid, _ := strconv.Atoi(strings.Split(file, "/")[2])
			pids = append(pids, pid)
		}
	}
	return pids
}

func (l *labSound) until(what string, ok func() bool) {
	l.t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			l.t.Fatal("waited in vain for", what)
		}
	}
}

// has counts the lines of the log with all these texts.
func (l *labSound) has(texts ...string) (n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.log {
		if !slices.ContainsFunc(texts, func(s string) bool { return !strings.Contains(line, s) }) {
			n++
		}
	}
	return n
}

func (l *labSound) see(texts ...string) {
	l.t.Helper()
	l.until(strings.Join(texts, " + "), func() bool { return l.has(texts...) > 0 })
}

// say speaks to the microphone and returns when the words are over.
func (l *labSound) say(text string) {
	l.t.Helper()
	speak := exec.Command("espeak-ng", append([]string{"--stdin", "--stdout"}, l.speaker...)...)
	speak.Stdin = strings.NewReader(text)
	sound, err := speak.Output()
	if err != nil {
		l.t.Fatal(err)
	}
	play := exec.Command("pw-cat", "--playback", "--target", "person", "-")
	play.Stdin = bytes.NewReader(sound)
	l.note("person: " + text)
	if out, err := play.CombinedOutput(); err != nil {
		l.t.Fatal(err, string(out))
	}
	if text == labHeadsetGoal || text == "Open my calendar." { // with a typed yes
		l.until("a goal to start", func() bool { return l.driveVoice.State().Offer != "" })
		l.Typed(true, time.Now().Add(driveRead))
	}
}

func (l *labSound) quiet() {
	l.t.Helper()
	l.until("silence", func() bool { s := l.driveVoice.State(); return !s.Hearing && !s.Speaking })
}

// labEcho links the loudspeaker to the microphone.
func labEcho(t *testing.T) {
	labCall(t, "pw-link", "loudspeaker:monitor_MONO", "microphone:input_MONO")
}

// labFar is the same with a delay, as wireless loudspeakers have.
func labFar(t *testing.T, seconds string) {
	labPrivate(t)
	far := exec.Command("pw-loopback", "--delay", seconds, "--capture-props", "{ target.object = loudspeaker, stream.capture.sink = true }",
		"--playback-props", "{ target.object = person }")
	if err := far.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = far.Process.Kill(); _ = far.Wait() })
	time.Sleep(time.Second)
}

const labHeadsetGoal = "Write a letter to Anna."

// A goal, a correction, and a stop while AFK talks.
func TestLabDriveSoundTalk(t *testing.T) {
	l := newLabSound(t, `say "I read the first letter now and then I look at the second one and at all the others."`+"\nwait 9000", "wait 9000", "wait 9000")
	l.say(labHeadsetGoal)
	l.see("goal write a letter to anna.")
	l.see("reads I read the first")
	time.Sleep(voiceEcho)
	l.say("Use the blue one.")
	l.until("the correction", func() bool {
		turns := l.link.seen()
		return len(turns) > 1 && strings.Contains(turns[len(turns)-1].Goal, "use the ")
	})
	l.quiet()
	l.Event(drive.Event{Kind: drive.Say, Text: "This is a long text that I read aloud and that nobody needs to know by heart."})
	l.see("reads This is a long")
	time.Sleep(time.Second)
	l.say("Stop.")
	said := time.Now()
	l.see("over, " + drive.ErrStopped.Error())
	t.Log("stopped", time.Since(said).Round(10*time.Millisecond), "after the word")
	l.see("reads " + sayStopped)
	l.quiet()
}

// ask has the model ask for a yes, and returns once the question was read.
func (l *labSound) ask() {
	l.t.Helper()
	l.say(labHeadsetGoal)
	l.see("reads " + sayPermit)
	l.until("the end of the question", func() bool {
		return l.has("read, <nil>") > 0 && !l.driveVoice.State().Speaking && l.has("reads "+sayPermit) > 0
	})
}

var labQuestion = []string{clickApp, "confirm \"send the letter\"\npress enter at 5 5 \"sends it\"", "HOLD"}

// A yes after the reading, and one that comes too soon after it.
func TestLabDriveSoundYes(t *testing.T) {
	l := newLabSound(t, labQuestion...)
	l.say(labHeadsetGoal)
	l.see("reads " + sayPermit)
	l.mu.Lock()
	_, question, _ := strings.Cut(l.log[len(l.log)-1], "reads ")
	l.mu.Unlock()
	early := exec.Command("pw-cat", "--playback", "--target", "person", "--raw", "--rate", "16000", "--channels", "1", "--format", "s16", "-")
	early.Stdin = bytes.NewReader(append(make([]byte, len(labSpeech(question))+1600), labSpeech("Yes.")[44:]...)) // started now, or a slow computer is late for that
	if err := early.Run(); err != nil {
		t.Fatal(err)
	}
	l.see("reads " + sayOnceMore)
	l.quiet()
	time.Sleep(time.Second)
	l.say("Yes.")
	l.until("the step", func() bool { _, _, app, _ := l.desk.state(); return app == "<enter>" })
}

// The same on loudspeakers.
func TestLabDriveSoundEcho(t *testing.T) {
	switch _, how, _ := strings.Cut(os.Getenv("LAB_RUN"), "-"); how {
	case "", "mishears":
		if labEcho(t); how != "" && os.WriteFile(labMishears, nil, 0o600) != nil {
			t.Fatal("no stand-in")
		}
	default:
		labFar(t, how)
	}
	l := newLabSound(t, labQuestion...)
	l.ask()
	time.Sleep(3 * time.Second)
	l.quiet()
	l.say("Yes.")
	l.until("the step", func() bool { _, _, app, _ := l.desk.state(); return app == "<enter>" })
}

// A mute in the middle of a word ends the task, as the word may have been "stop".
func TestLabDriveSoundMute(t *testing.T) {
	l := newLabSound(t, "HOLD", "HOLD")
	l.say(labHeadsetGoal)
	l.see("goal")
	l.quiet()
	go l.say("Use the blue one.")
	l.until("a sound", func() bool { return l.driveVoice.State().Hearing })
	l.sound.SetMuted(true)
	began := time.Now()
	l.until("the mute", func() bool { return l.sound.State().State == pilotMicMuted })
	t.Log("closed after", time.Since(began))
	if found := labPrograms("pw-record", "whisper-cli", labCleaner); len(found) > 0 {
		t.Error("still runs", found)
	}
	l.see("over, stopped")
	l.see("reads " + sayMissed)
	l.say("Nobody hears this.")
	l.sound.SetMuted(false)
	l.until("the microphone", func() bool { return l.sound.State().State == pilotMicListening })
	l.quiet()
	l.say("Open my calendar.")
	l.see("goal open my calendar.")
	if l.has("nobody") > 0 {
		t.Error("heard while muted")
	}
}

// off waits until the microphone is off for good. The task goes on.
func (l *labSound) off(why string) {
	l.t.Helper()
	l.until("the end", func() bool { return l.sound.State().State == pilotMicOff })
	time.Sleep(3 * time.Second)
	if s := l.sound.State(); !strings.Contains(s.Why, why) || s.State != pilotMicOff || len(labPrograms("pw-record", "whisper-cli", labCleaner)) > 0 {
		l.t.Error(s, labPrograms("pw-record", "whisper-cli", labCleaner))
	}
	l.see("reads " + strings.TrimSpace(sayDeaf))
	if l.has("over") > 0 {
		l.t.Error("the task is over")
	}
}

// The microphone goes away while another one is there.
func TestLabDriveSoundGone(t *testing.T) {
	pilotSoundReal.listen = voice.Input.ListenClean
	l := newLabSound(t, "HOLD")
	l.say(labHeadsetGoal)
	l.see("goal")
	l.quiet()
	labCall(t, "pw-cli", "destroy", "microphone")
	l.off("microphone")
	if in, err := voice.DefaultInput(t.Context()); err != nil || in.ID != "other" {
		t.Error("nothing to fall back to", in, err)
	}
}

func (l *labSound) kill(name string) {
	l.t.Helper()
	l.until(name, func() bool { return len(labPrograms(name)) > 0 })
	for _, pid := range labPrograms(name) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	l.note("killed " + name)
}

func TestLabDriveSoundCrash(t *testing.T) {
	l := newLabSound(t, "HOLD", "HOLD")
	l.kill("whisper-cli") // the one that waits for words
	l.say(labHeadsetGoal)
	l.see("goal write a letter to anna.")
	l.see("reads ")
	l.kill("espeak-ng")
	l.until("the notice", func() bool { return l.driveVoice.State().Notice == sayMute })
	l.quiet()
	l.kill("pw-record")
	l.off("microphone")
}

// How long a reading is heard after it is reported as over. Each word is shorter
// than the time it takes to notice a sound, as the end of an echo can be.
func TestLabDriveSoundTail(t *testing.T) {
	labPrivate(t)
	labEcho(t)
	t.Setenv("HOME", "/tmp/home")
	s := findPilotSound(t.Context())
	defer s.Close()
	type span struct{ from, to time.Time }
	var mu sync.Mutex
	var spans []span
	var onsets []time.Time
	record := exec.CommandContext(t.Context(), "pw-record", "--raw", "--rate", "16000", "--channels", "1", "--format", "f32", "--latency", "20ms",
		"--target", "loudspeaker", "--properties", "{ stream.capture.sink = true }", "-")
	out, err := record.StdoutPipe()
	if err == nil {
		err = record.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		var zero time.Time // of the first sample, going by the block that was the least late
		block, n := make([]byte, 320*4), 0
		for {
			if _, err := io.ReadFull(out, block); err != nil {
				return
			}
			n += 320
			if at := time.Now().Add(-time.Duration(n) * time.Second / 16000); zero.IsZero() || at.Before(zero) {
				zero = at
			}
			for i := range 320 {
				if v := math.Float32frombits(binary.LittleEndian.Uint32(block[4*i:])); v > 0.01 || v < -0.01 {
					at := zero.Add(time.Duration(n-320+i) * time.Second / 16000)
					mu.Lock()
					if len(spans) == 0 || at.Sub(spans[len(spans)-1].to) > 300*time.Millisecond {
						spans = append(spans, span{from: at})
					}
					spans[len(spans)-1].to = at
					mu.Unlock()
				}
			}
		}
	}()
	go func() {
		_ = s.mic.Listen(t.Context(), labNothing{}, func(e voice.Event) {
			if e.Onset {
				mu.Lock()
				onsets = append(onsets, time.Now())
				mu.Unlock()
			}
		})
	}()
	time.Sleep(2 * time.Second)
	var first, tail, notice, late []time.Duration
	for range 20 {
		mu.Lock()
		spans, onsets = nil, nil
		mu.Unlock()
		began := time.Now()
		if err := s.Speak()(t.Context(), "no"); err != nil {
			t.Fatal(err)
		}
		over := time.Now()
		time.Sleep(1200 * time.Millisecond)
		mu.Lock()
		if len(spans) != 1 || len(onsets) != 1 {
			t.Error("heard", len(spans), len(onsets), "times")
		} else {
			first, tail = append(first, spans[0].from.Sub(began)), append(tail, spans[0].to.Sub(over))
			notice, late = append(notice, onsets[0].Sub(spans[0].from)), append(late, onsets[0].Sub(over))
		}
		mu.Unlock()
	}
	for _, m := range []struct {
		what string
		all  []time.Duration
	}{{"first sound after the start of a reading", first}, {"last sound after its end", tail}, {"onset after the sound began", notice}, {"onset after the end of the reading", late}} {
		slices.Sort(m.all)
		t.Logf("%-42s %4d to %4d ms, median %d", m.what, m.all[0].Milliseconds(), m.all[len(m.all)-1].Milliseconds(), m.all[len(m.all)/2].Milliseconds())
	}
	if late[len(late)-1] >= voiceGap || first[len(first)-1]+notice[len(notice)-1] >= voiceEcho {
		t.Error("voiceGap or voiceEcho is too short")
	}
}

type labNothing struct{}

func (labNothing) Transcribe(context.Context, voice.Audio) (string, error) {
	return "", voice.ErrNoSpeech
}

// asks opens a made-up question, in a task.
func (l *labSound) asks(id int) {
	l.t.Helper()
	idle := func() bool {
		l.driveVoice.mu.Lock()
		defer l.driveVoice.mu.Unlock()
		return l.running() == 0 || l.starting
	}
	if idle() && l.speaker != nil { // typed
		go func() { l.note(fmt.Sprintf("over, %v", l.Do(l.t.Context(), "Open my calendar."))) }()
		l.until("a task", func() bool { return !idle() })
	} else if idle() {
		l.rest()
		time.Sleep(1500 * time.Millisecond) // or it may be an echo
		l.say("Open my calendar.")
		l.until("a task", func() bool { return !idle() })
		l.until("its name", func() bool { return l.driveVoice.State().Speaking })
	}
	l.rest()
	l.Event(drive.Event{Kind: drive.Confirm, ID: id, Text: "send the letter"})
	l.until("the reading", func() bool { return l.driveVoice.State().Speaking })
}

// rest waits until AFK has been silent and heard nothing for a second.
func (l *labSound) rest() {
	l.t.Helper()
	last := time.Now()
	l.until("silence", func() bool {
		if s := l.driveVoice.State(); s.Hearing || s.Speaking {
			last = time.Now()
		}
		return time.Since(last) > time.Second
	})
}

// Questions on loudspeakers that nobody answers, and a yes right after one.
func TestLabDriveSoundCut(t *testing.T) {
	labEcho(t)
	l := newLabSound(t, "HOLD")
	for id := range 4 {
		l.asks(-1 - id)
		l.rest()
	}
	if n := l.has("approve"); n > 0 {
		t.Error("an echo answered", n, "times")
	}
	l.asks(-9)
	l.until("its end", func() bool { return !l.driveVoice.State().Speaking })
	l.say("Yes.")
	if l.rest(); l.driveVoice.State().Notice != sayAgain+showLoud || l.has("approve", "true") > 0 {
		t.Error("a yes that was too soon")
	}
}

// Somebody says "stop" on loudspeakers while AFK talks, until it does. The echo is as
// loud as they are, or less.
func TestLabDriveSoundOver(t *testing.T) {
	labEcho(t)
	if _, volume, quieter := strings.Cut(os.Getenv("LAB_RUN"), "-"); quieter { // 0.63 is 12 dB less
		labCall(t, "wpctl", "set-volume", "@DEFAULT_AUDIO_SINK@", volume)
	}
	l := newLabSound(t, "HOLD", "HOLD", "HOLD")
	for _, after := range []time.Duration{800, 1900, 3100} {
		l.asks(-1)
		time.Sleep(after * time.Millisecond)
		began, before, words := time.Now(), l.has("over, stopped"), 0
		for ; l.has("over, stopped") == before && words < 4; words++ {
			l.say("Stop.")
			for end := time.Now().Add(1200 * time.Millisecond); l.has("over, stopped") == before && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			}
		}
		if t.Log("stopped after", words, "words and", time.Since(began).Round(100*time.Millisecond)); l.has("over, stopped") == before {
			t.Error("AFK went on")
		}
	}
}
