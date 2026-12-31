package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
	"github.com/homelab-0/agent-flow-kit/internal/selfupdate"
	"golang.org/x/sys/unix"
)

const voiceGuide = selfupdate.Repo + "/blob/master/docs/guides/pilot-voice.md#get-the-programs"

// voiceSetup shows what Pilot needs to hear and speak, and gets what is missing
// after a yes to each thing. Tests replace the fields.
type voiceSetup struct {
	hops
	out, errs io.Writer
	find      func(context.Context) *pilotSound

	release, dir string // os-release, and where the model goes
	client       *http.Client
	url, sum     string // of driveModels[0], the second is its SHA-256
	size         int64
	idle         time.Duration // the longest wait for the next bytes
}

func runPilotVoiceSetup(out, errs io.Writer) int {
	home, _ := os.UserHomeDir()
	return voiceSetup{
		hops: hostOps(), out: out, errs: errs, find: findPilotSound,
		release: "/etc/os-release", dir: filepath.Join(config.DataDir(home, os.Getenv), "voice"),
		client: pullHTTP, idle: time.Minute,
		url:  "https://huggingface.co/ggerganov/whisper.cpp/resolve/5359861c739e955e79d9a303bcbc70fb988958b1/ggml-base.en-q5_1.bin",
		size: 59721011, sum: "4baf70dd0d7c4247ba2b81fafd9c01005ac77c2f9ef064e00dcf195d0e2fdd2f",
	}.run()
}

// hasSpeechProgram asks what the finder asks, with a file that is there for the model.
func hasSpeechProgram() bool {
	self, _ := os.Executable()
	w, err := voice.NewWhisper("", self, "en")
	if err == nil {
		w.Close()
	}
	return err == nil
}

// voicePart is one thing that voice needs.
type voicePart struct {
	there      bool
	name, lack string // lack says what is wrong, and what that means
}

const (
	voiceProgram = iota
	voiceModel
	voiceReader
	voiceMic
)

func (v voiceSetup) look() []voicePart {
	s := v.find(context.Background())
	defer s.Close()
	p := []voicePart{
		{true, "the speech program (whisper-cli)", "is missing. It turns what you say into words."},
		{true, "the speech model", "is missing. The speech program needs it to know English."},
		{s.reads != nil, "the reading voice (espeak-ng)", "is missing. It reads Pilot's answers aloud."},
		{true, "a microphone", ""},
	}
	why := s.missing
	if s.mic.ID == "" && len(why) > 0 {
		p[voiceMic].there, p[voiceMic].lack, why = false, "is missing. "+why[0], why[1:]
	}
	if len(why) > 0 {
		p[voiceProgram].there = hasSpeechProgram()
		// Until there is a program, the finder can't say whether a model will do.
		right := false
		for _, name := range driveModels {
			if st, err := os.Stat(filepath.Join(v.dir, name)); err == nil && st.Mode().IsRegular() {
				if st.Size() == modelSizes[name] {
					right = true
				} else {
					p[voiceModel].lack = "is broken, as its file has the wrong size."
				}
			}
		}
		p[voiceModel].there = right && !p[voiceProgram].there
	}
	return p
}

// lacking names the parts that aren't there.
func lacking(parts []voicePart) string {
	var names []string
	for _, p := range parts {
		if !p.there {
			names = append(names, p.name)
		}
	}
	return strings.Join(names, ", ")
}

func (v voiceSetup) run() int {
	fail := func(err error) int {
		fmt.Fprintln(v.errs, err)
		return 1
	}
	if !v.isTTY {
		return fail(errors.New("Nothing was changed, as nobody can answer AFK's questions here. Run afk pilot voice setup in a terminal."))
	} else if !filepath.IsAbs(v.dir) {
		return fail(errors.New("AFK can't find your home folder, so nothing was changed."))
	}
	parts := v.look()
	fmt.Fprint(v.out, "What Pilot needs to hear you and to speak:\n\n")
	for _, p := range parts {
		line := "  ✓ " + p.name
		if !p.there {
			line = "  ✗ " + p.name + " " + p.lack
		}
		fmt.Fprintln(v.out, line)
	}
	command, gets, unknown := v.packages(parts)
	if len(unknown) > 0 {
		text := "\nAFK can't install %s on your system. This page says how to get it. Until then you can type to Pilot.\n  %s\n"
		if command != nil { // only the speech program is left out there
			text = "\nYour system has no ready-made package for %s. This page explains how to build it, which takes some experience. Until then you can type to Pilot.\n  %s\n"
		}
		fmt.Fprintf(v.out, text, lacking(unknown), voiceGuide)
	}
	if !parts[voiceModel].there {
		if err := v.offerModel(); err != nil {
			return fail(err)
		}
	}
	if len(gets) > 0 {
		fmt.Fprintf(v.out, "\nThis command gets %s from your system's own packages:\n\n  %s\n\nIt may ask for your password. AFK doesn't see that.\n", lacking(gets), strings.Join(command, " "))
		if v.ask("Run it?") {
			if code, err := v.tty(command); err != nil || code != 0 {
				update := ""
				if info := v.system(); info["ID"] == "omarchy" || info["NAME"] == "Omarchy" {
					update = " (Update in Omarchy's menu)"
				}
				return fail(fmt.Errorf("That command didn't finish. What it said is above. If it says that a file wasn't found, install your system's updates first%s, then open Voice again.", update))
			}
		}
	}
	parts = v.look()
	switch missing := lacking(parts); missing {
	case "":
		fmt.Fprintln(v.out, "\nVoice is ready: start Pilot and say what you want.")
	case parts[voiceReader].name:
		fmt.Fprintf(v.out, "\nVoice is ready, but Pilot doesn't read aloud without %s.\n", missing)
	default:
		fmt.Fprintf(v.out, "\nVoice isn't ready yet. Still missing: %s.\n", missing)
	}
	return 0
}

// ask waits for an answer to q. What was typed before, such as during the
// download, is none.
func (v voiceSetup) ask(q string) bool {
	_ = unix.IoctlSetInt(int(os.Stdin.Fd()), unix.TCFLSH, unix.TCIFLUSH)
	return v.confirm(q)
}

// system is what os-release says.
func (v voiceSetup) system() map[string]string {
	text, _ := os.ReadFile(v.release)
	info := map[string]string{}
	for line := range strings.Lines(string(text)) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		info[key] = strings.Trim(value, `"'`)
	}
	return info
}

// packages is the command that gets missing programs, which ones, and those it can't
// get. Each package was looked up in the file lists of its system.
func (v voiceSetup) packages(parts []voicePart) (command []string, gets, unknown []voicePart) {
	info := v.system()
	id, version := info["ID"], info["VERSION_ID"]
	is := func(names ...string) bool {
		return slices.ContainsFunc(append(strings.Fields(info["ID_LIKE"]), id), func(s string) bool { return slices.Contains(names, s) })
	}
	whisper := ""
	variant := info["VARIANT_ID"]
	switch {
	case id == "steamos", info["OSTREE_VERSION"] != "", strings.HasSuffix(variant, "-atomic"),
		slices.Contains([]string{"silverblue", "kinoite", "sericea", "onyx"}, variant):
		// These can't install packages like this, as their system files are read-only.
	case is("arch"):
		command, whisper = []string{"sudo", "pacman", "-S", "--needed"}, "whisper-cpp"
	case id == "fedora": // its whisper-cpp has only the libraries
		command = []string{"sudo", "dnf", "install"}
	case is("debian", "ubuntu"):
		command = []string{"sudo", "apt", "install"}
		if id == "ubuntu" && version == "26.04" {
			whisper = "whisper.cpp"
		} else if id == "ubuntu" && version > "26.04" || id == "debian" && version == "14" {
			whisper = "whisper.cpp-tools"
		}
	}
	for _, name := range command[:min(len(command), 2)] {
		if _, err := v.hops.look(name); err != nil {
			command = nil
		}
	}
	for i, name := range []string{voiceProgram: whisper, voiceReader: "espeak-ng"} {
		switch {
		case parts[i].there, i == voiceModel:
		case command == nil || name == "":
			unknown = append(unknown, parts[i])
		default:
			command, gets = append(command, name), append(gets, parts[i])
		}
	}
	return command, gets, unknown
}

// offerModel gets the model after a yes. An error is a sentence for the person.
func (v voiceSetup) offerModel() error {
	path := filepath.Join(v.dir, driveModels[0])
	if v.isModel(path) {
		fmt.Fprintln(v.out, "\nThe speech model is there, but it did badly in your last speech test, so AFK doesn't use it. Run the test again with another model: afk pilot voice bench")
		return nil
	}
	st, err := os.Lstat(path)
	if err == nil && st.IsDir() {
		return fmt.Errorf("A folder has the name that the speech model needs: %s. Rename it, then open Voice again.", path)
	}
	fmt.Fprintf(v.out, `
AFK can download the speech model:

  What     a file that lets this computer understand spoken English
           (whisper.cpp, base model), 57 MB
  From     huggingface.co
  Licence  MIT
  Saved    %s

AFK checks that it is the right file before it is used. What you say is then
turned into words on this computer.
`, path)
	question := "Download it?"
	if err == nil {
		question = "There is already another file with that name. Download the model and replace that file?"
	}
	if !v.ask(question) {
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer stop()
	if err := v.download(ctx, path, err == nil); err != nil {
		return v.why(ctx, err)
	}
	fmt.Fprintln(v.out, "The speech model is saved.")
	return nil
}

// why makes a sentence for the person of what stopped a download.
func (v voiceSetup) why(ctx context.Context, err error) error {
	var known voiceError
	switch {
	case ctx.Err() != nil:
		return errors.New("Stopped. Nothing was saved.")
	case errors.As(err, &known):
		return known
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return errors.New("There isn't enough free space for the speech model, so nothing was saved.")
	case errors.As(err, new(*fs.PathError)), errors.As(err, new(*os.LinkError)):
		return fmt.Errorf("AFK can't write to the folder %s, so nothing was saved.", v.dir)
	}
	return errors.New("The download didn't work, so nothing was saved. Check your internet connection and try again.")
}

// voiceError is a sentence for the person.
type voiceError string

func (e voiceError) Error() string { return string(e) }

func (v voiceSetup) isModel(path string) bool {
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() || st.Size() != v.size {
		return false
	}
	b, _ := os.ReadFile(path)
	return fmt.Sprintf("%x", sha256.Sum256(b)) == v.sum
}

// download puts the model at path once all of it is there and is the right one.
// After an error nothing is left of it. Only with replace may path exist.
func (v voiceSetup) download(ctx context.Context, path string, replace bool) (err error) {
	var made []string
	for dir := v.dir; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		made = append(made, dir)
	}
	if err = os.MkdirAll(v.dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(v.dir, ".speech-model-*") // 0600
	if err != nil {
		return err
	}
	defer func() {
		tmp.Close()
		if err != nil {
			for _, name := range append([]string{tmp.Name()}, made...) {
				os.Remove(name) // a folder only if it is empty
			}
		}
	}()
	if err := v.fetch(ctx, tmp); err != nil {
		return err
	}
	if err := errors.Join(tmp.Sync(), tmp.Close(), ctx.Err()); err != nil {
		return err
	}
	if _, err := os.Lstat(path); !replace && !errors.Is(err, fs.ErrNotExist) {
		return voiceError("Another file with that name has just appeared, so nothing was saved.")
	}
	return os.Rename(tmp.Name(), path)
}

func (v voiceSetup) fetch(ctx context.Context, to io.Writer) error {
	client := *v.client
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" {
			return voiceError("The download didn't stay on a secure connection, so AFK stopped it. Nothing was saved.")
		} else if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	late := time.AfterFunc(v.idle, cancel)
	defer late.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.url, nil)
	if err != nil {
		return err
	}
	req.Header = http.Header{"User-Agent": {"afk"}, "Accept-Encoding": {"identity"}}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return voiceError(fmt.Sprintf("huggingface.co didn't send the speech model (error %d), so nothing was saved. Try again later.", resp.StatusCode))
	}
	h, done, shown := sha256.New(), int64(0), time.Time{}
	progress := voiceProgress(func(n int) {
		late.Reset(v.idle)
		if done += int64(n); done >= v.size || time.Since(shown) > 200*time.Millisecond {
			shown = time.Now()
			fmt.Fprintf(v.out, "\r  Downloading: %3d%% of 57 MB", min(done*100/v.size, 100))
		}
	})
	_, err = io.Copy(io.MultiWriter(to, h, progress), io.LimitReader(resp.Body, v.size+1))
	if done > 0 {
		fmt.Fprintln(v.out)
	}
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF), err == nil && done < v.size:
		return voiceError("The download ended too early, so nothing was saved. Try again.")
	case err == nil && fmt.Sprintf("%x", h.Sum(nil)) != v.sum:
		return voiceError("What arrived isn't the speech model that AFK expects, so nothing was saved.")
	}
	return err
}

// voiceProgress is told how much has come.
type voiceProgress func(n int)

func (p voiceProgress) Write(b []byte) (int, error) { p(len(b)); return len(b), nil }
