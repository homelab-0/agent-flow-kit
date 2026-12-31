package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

const archRelease, pilotTestData = "NAME=\"Some Arch\"\nID=somearch\nID_LIKE=arch\n", "a speech model of a few bytes"

// setupRig is a computer with nothing for voice but a microphone, and a server for the model.
type setupRig struct {
	voiceSetup
	t        *testing.T
	bin      string
	text     bytes.Buffer // all that is shown
	answers  []bool
	requests []*http.Request
	commands [][]string
	serve    http.HandlerFunc
}

func newSetupRig(t *testing.T, release string, answers ...bool) *setupRig {
	root := t.TempDir()
	r := &setupRig{t: t, bin: filepath.Join(root, "bin"), answers: answers}
	for name, dir := range map[string]string{"PATH": "bin", "HOME": "", "XDG_DATA_HOME": "data", "XDG_STATE_HOME": "state", "AFK_STATE_DIR": "state"} {
		t.Setenv(name, filepath.Join(root, dir))
	}
	useModelSizes(t, 4, int64(len(pilotTestData)))
	r.serve = func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, pilotTestData) }
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.requests = append(r.requests, q)
		if q.URL.Path == "/model" {
			http.Redirect(w, q, "/elsewhere", http.StatusFound)
		} else {
			r.serve(w, q)
		}
	}))
	t.Cleanup(srv.Close)
	os.Mkdir(r.bin, 0o700)
	os.WriteFile(filepath.Join(root, "os-release"), []byte(release), 0o600)
	// It "installs" each package as an empty program.
	r.script("sudo", `for p; do case $p in
whisper*) p=whisper-cli ;; espeak-ng) ;; *) continue ;; esac
echo "installing $p"; echo '#!/bin/sh' >"$0.new"; /bin/chmod 700 "$0.new"; /bin/mv "$0.new" "${0%/*}/$p"; done`)
	for _, name := range []string{"pacman", "apt", "dnf"} {
		r.script(name, "exit 9")
	}
	parts := pilotSoundReal
	parts.recorder = func() error { return nil }
	parts.lookup = func(context.Context) (voice.Input, error) { return nativeHeadset, nil }
	parts.output = func(context.Context) (string, error) { return "speakers", nil }
	r.voiceSetup = voiceSetup{out: &r.text, errs: &r.text, find: parts.find,
		release: filepath.Join(root, "os-release"), dir: filepath.Join(root, "data", "afk", "voice"),
		client: srv.Client(), url: srv.URL + "/model", size: int64(len(pilotTestData)), sum: fmt.Sprintf("%x", sha256.Sum256([]byte(pilotTestData))), idle: time.Minute,
		hops: hops{isTTY: true, look: exec.LookPath,
			confirm: func(q string) bool {
				yes := r.answers[0] // or it asked too much
				r.answers = r.answers[1:]
				fmt.Fprintf(&r.text, "%s [y/N] %s\n", q, map[bool]string{true: "y", false: "n"}[yes])
				return yes
			},
			tty: func(argv []string) (int, error) {
				r.commands = append(r.commands, argv)
				cmd := exec.Command(argv[0], argv[1:]...)
				cmd.Stdout, cmd.Stderr = &r.text, &r.text
				err := cmd.Run()
				return cmd.ProcessState.ExitCode(), err
			}}}
	return r
}

func (r *setupRig) script(name, text string) {
	os.WriteFile(filepath.Join(r.bin, name), []byte("#!/bin/sh\n"+text+"\n"), 0o700)
}

// want runs the setup. saved is what is then in the model's folder, or nothing if that isn't there.
func (r *setupRig) want(code int, saved string, words ...string) {
	r.t.Helper()
	got := r.run()
	there := ""
	files, _ := os.ReadDir(r.dir)
	for _, f := range files {
		b, _ := os.ReadFile(filepath.Join(r.dir, f.Name()))
		there += f.Name() + "=" + string(b)
	}
	if saved != "" {
		saved = driveModels[0] + "=" + saved
	} else if _, err := os.Stat(filepath.Dir(filepath.Dir(r.dir))); err == nil {
		r.t.Error("an empty folder was left")
	}
	if got != code || there != saved || len(r.answers) != 0 {
		r.t.Errorf("exit %d, saved %q, answers left %v", got, there, r.answers)
	}
	for _, word := range words {
		if !strings.Contains(r.text.String(), word) {
			r.t.Errorf("no %q", word)
		}
	}
	r.t.Logf("\n%s", r.text.String())
}

func TestPilotVoiceSetup(t *testing.T) {
	t.Run("all", func(t *testing.T) {
		r := newSetupRig(t, archRelease, true, true)
		r.want(0, pilotTestData, "✗ the speech program", "✗ the speech model", "✗ the reading voice", "huggingface.co", "MIT", r.dir, "100%", "Voice is ready: start Pilot and say what you want.")
		if len(r.commands) != 1 || strings.Join(r.commands[0], " ") != "sudo pacman -S --needed whisper-cpp espeak-ng" || !strings.Contains(r.text.String(), strings.Join(r.commands[0], " ")+"\n") {
			t.Error(r.commands)
		}
		if st, err := os.Stat(filepath.Join(r.dir, driveModels[0])); err != nil || st.Mode() != 0o600 {
			t.Error(st, err)
		}
		for _, q := range r.requests {
			if q.Header.Del("Referer"); fmt.Sprint(q.Header) != "map[Accept-Encoding:[identity] User-Agent:[afk]]" {
				t.Error("sent", q.Header)
			}
		}
		r.text.Reset()
		if r.want(0, pilotTestData, "Voice is ready: "); strings.Contains(r.text.String(), "✗") || len(r.commands)+len(r.requests) != 3 || pilotVoiceState(r.find(t.Context())) != "ready" {
			t.Error("not done", r.commands, r.requests)
		}
		os.Remove(filepath.Join(r.bin, "espeak-ng"))
		r.answers = []bool{false}
		r.want(0, pilotTestData, "Voice is ready, but Pilot doesn't read aloud")
		if s := r.find(t.Context()); !strings.Contains(s.Lines(), "To hear AFK, go to Config, Pilot, Voice.") || pilotVoiceState(s) != "ready, doesn't read aloud" {
			t.Error(s.Lines())
		}
	})
	t.Run("no", func(t *testing.T) {
		r := newSetupRig(t, archRelease, false, false)
		r.want(0, "", "Still missing: the speech program (whisper-cli), the speech model, the reading voice (espeak-ng).")
		if len(r.requests)+len(r.commands) > 0 {
			t.Error("without a yes", r.requests, r.commands)
		}
		s := r.find(t.Context())
		if got := s.Lines(); !strings.HasPrefix(got, "Hears: nothing, so type instead. The speech program or its model is missing or broken. Set it up in AFK: Config, Pilot, Voice.\n") || pilotVoiceState(s) != "needs setup" {
			t.Error(got)
		}
	})
	t.Run("no package", func(t *testing.T) {
		r := newSetupRig(t, "ID=ubuntu\nVERSION_ID=\"24.04\"", true, true)
		r.want(0, pilotTestData, "no ready-made package for the speech program (whisper-cli).", voiceGuide, "sudo apt install espeak-ng\n", "Still missing: the speech program (whisper-cli).")
	})
	t.Run("fails", func(t *testing.T) {
		r := newSetupRig(t, archRelease, false, true)
		r.script("sudo", "echo sorry; exit 1")
		if r.want(1, "", "sorry", "updates first, then"); strings.Contains(r.text.String(), "Omarchy") {
			t.Error("the wrong system")
		}
		r.release, r.answers = filepath.Join(r.bin, "omarchy"), []bool{false, true}
		os.WriteFile(r.release, []byte("ID=arch\nNAME=\"Omarchy\""), 0o600)
		r.want(1, "", "updates first (Update in Omarchy's menu), then")
		r.isTTY = false
		r.want(1, "", "Nothing was changed")
	})
}

func TestPilotVoiceSetupDownload(t *testing.T) {
	serve := func(h http.HandlerFunc) func(*setupRig) { return func(r *setupRig) { r.serve = h } }
	send := func(text string) func(*setupRig) {
		return serve(func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush() // so that it doesn't say how much will come
			fmt.Fprint(w, text)
		})
	}
	stopped := func(sig syscall.Signal) func(*setupRig) {
		return serve(func(w http.ResponseWriter, q *http.Request) {
			fmt.Fprint(w, "a speech")
			w.(http.Flusher).Flush()
			syscall.Kill(os.Getpid(), sig)
			<-q.Context().Done()
		})
	}
	for name, c := range map[string]struct {
		change func(r *setupRig)
		why    string
	}{
		"short":    {send("a speech"), "ended too early"},
		"long":     {send(pilotTestData + " and more"), "isn't the speech model"},
		"other":    {send(strings.ToUpper(pilotTestData)), "isn't the speech model"},
		"gone":     {serve(http.NotFound), "error 404"},
		"insecure": {serve(http.RedirectHandler("http://127.0.0.1:1/", 302).ServeHTTP), "secure connection"},
		"offline":  {func(r *setupRig) { r.url = "https://127.0.0.1:1/" }, "internet connection"},
		"silent": {func(r *setupRig) {
			r.idle = 50 * time.Millisecond
			r.serve = func(_ http.ResponseWriter, q *http.Request) { <-q.Context().Done() }
		}, "internet connection"},
		"broken off": {serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "30")
			fmt.Fprint(w, "a")
		}), "ended too early"},
		"Ctrl+C":  {stopped(syscall.SIGINT), "Stopped. Nothing was saved."},
		"Ctrl+\\": {stopped(syscall.SIGQUIT), "Stopped. Nothing was saved."},
	} {
		t.Run(name, func(t *testing.T) {
			r := newSetupRig(t, archRelease, true)
			c.change(r)
			r.want(1, "", c.why)
		})
	}
	t.Run("another file", func(t *testing.T) {
		r := newSetupRig(t, archRelease, true)
		path := filepath.Join(r.dir, driveModels[0])
		os.MkdirAll(r.dir, 0o700)
		os.WriteFile(path, []byte("mine"), 0o600)
		if err := r.download(t.Context(), path, false); err == nil {
			t.Error("replaced without a question")
		}
		r.script("whisper-cli", "")
		r.answers = []bool{false, false}
		r.want(0, "mine", "the speech model is broken", "replace that file?", "Still missing: the speech model")
		for _, yes := range []bool{false, true} {
			r.answers = []bool{yes}
			if err := r.offerModel(); err != nil || !strings.Contains(r.text.String(), "replace that file?") {
				t.Error(err)
			}
			if b, _ := os.ReadFile(path); (string(b) == "mine") == yes {
				t.Errorf("%v left %q", yes, b)
			}
		}
	})
	t.Run("a folder", func(t *testing.T) {
		r := newSetupRig(t, archRelease) // it asks nothing
		os.MkdirAll(filepath.Join(r.dir, driveModels[0]), 0o700)
		if err := r.offerModel(); err == nil || !strings.Contains(err.Error(), "Rename it") {
			t.Error(err)
		}
	})
	t.Run("nowhere to write", func(t *testing.T) {
		r := newSetupRig(t, archRelease, true)
		full, _ := os.OpenFile("/dev/full", os.O_WRONLY, 0)
		defer full.Close()
		if err := r.why(t.Context(), r.fetch(t.Context(), full)); !strings.Contains(err.Error(), "enough free space") {
			t.Error(err)
		}
		os.WriteFile(filepath.Dir(filepath.Dir(r.dir)), nil, 0o600) // a file where the folder goes
		if err := r.offerModel(); err == nil || !strings.Contains(err.Error(), "can't write to the folder") || len(r.requests) != 2 {
			t.Error(err, len(r.requests))
		}
	})
}

func TestPilotVoiceSetupPackages(t *testing.T) {
	for release, want := range map[string]string{
		"ID=arch": "sudo pacman -S --needed whisper-cpp espeak-ng",
		"ID=ubuntu\nID_LIKE=debian\nVERSION_ID=\"26.04\"": "sudo apt install whisper.cpp espeak-ng",
		"ID=ubuntu\nVERSION_ID=\"26.10\"":                 "sudo apt install whisper.cpp-tools espeak-ng",
		"ID=debian\nVERSION_ID=\"14\"":                    "sudo apt install whisper.cpp-tools espeak-ng",
		"ID=debian\nVERSION_ID=\"13\"":                    "sudo apt install espeak-ng",
		"ID=linuxmint\nID_LIKE=\"ubuntu debian\"":         "sudo apt install espeak-ng",
		"ID=fedora\nVERSION_ID=45":                        "sudo dnf install espeak-ng",
		"ID=fedora\nVARIANT_ID=silverblue":                "", "ID=fedora\nVARIANT_ID=sway-atomic": "", "ID=fedora\nOSTREE_VERSION='45.1'": "", "ID=steamos\nID_LIKE=arch": "",
		"ID=nixos": "", "": "",
	} {
		r := newSetupRig(t, release)
		all := make([]voicePart, voiceMic+1)
		command, gets, unknown := r.packages(all)
		if got := strings.Join(command, " "); len(gets)+len(unknown) != 2 || got != want && len(gets)+len(want) > 0 {
			t.Errorf("%q: %q", release, got)
		}
		os.Remove(filepath.Join(r.bin, "sudo"))
		if _, gets, _ := r.packages(all); gets != nil {
			t.Error("without sudo", gets)
		}
	}
}
