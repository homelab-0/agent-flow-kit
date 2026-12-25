package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/term"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/pilot"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
	"golang.org/x/sys/unix"
)

type talkReview func(ctx context.Context, current, prompt string, local bool, emit func(string)) (pilot.Offer, error)

type talkSession struct {
	tty     *writerTerminal
	voice   voiceOptions
	review  talkReview
	speaker *voice.Speaker
	history []string
	remote  bool
}

func runPilotTalk(o voiceOptions, errs io.Writer) int {
	c := core.New()
	c.NoTerminal = true
	return talkTerminal(o, errs, func(ctx context.Context, current, prompt string, local bool, emit func(string)) (pilot.Offer, error) {
		return pilotConversationReview(ctx, c, current, prompt, local, emit)
	})
}

func talkTerminal(o voiceOptions, errs io.Writer, review talkReview) int {
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		fmt.Fprintln(errs, "Pilot talk needs an interactive terminal.")
		return 1
	}
	fd, err := unix.Open("/dev/tty", unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		fmt.Fprintln(errs, "Pilot talk needs a controlling terminal.")
		return 1
	}
	tty := &writerTerminal{fd: fd}
	defer tty.close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGTSTP, syscall.SIGQUIT)
	defer stop()
	var original unix.Rlimit
	if unix.Getrlimit(unix.RLIMIT_CORE, &original) != nil || unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{Max: original.Max}) != nil {
		fmt.Fprintln(errs, "Could not disable core files for Pilot talk.")
		return 1
	}
	defer unix.Setrlimit(unix.RLIMIT_CORE, &original)
	s := talkSession{tty: tty, voice: o, review: review}
	return s.run(ctx)
}

const talkIntro = "Pilot · Talk   /voice to speak   /speak for readback   /help   /quit\n" +
	"Type a question. Mic and readback are off. Ctrl+C ends the session.\n" +
	"Review every send. Prior turns can be included. Terminal scrollback may remain."

func (s *talkSession) run(ctx context.Context) int {
	defer func() {
		if s.speaker != nil {
			s.speaker.Close()
		}
	}()
	if !s.tty.message(ctx, talkIntro) {
		return 1
	}
	for ctx.Err() == nil {
		scope := "Local only"
		if s.remote {
			scope = "Auto · may send remotely"
		}
		if s.speaker != nil {
			scope += " · readback on"
		}
		idle, cancel := context.WithTimeout(ctx, 30*time.Minute)
		line, ok := s.tty.readLine(idle, fmt.Sprintf("\n%s · History %d/4 · You", scope, len(s.history)))
		timedOut := errors.Is(idle.Err(), context.DeadlineExceeded)
		cancel()
		if !ok {
			if timedOut {
				s.tty.message(ctx, "Session closed after 30 minutes of inactivity.")
				break
			}
			if len(line) == terminalLineBytes {
				s.tty.message(ctx, "Message too long. Try one line up to 1023 bytes.")
				continue
			}
			if ctx.Err() != nil {
				break
			}
			s.tty.message(ctx, "Input closed.")
			return 1
		}
		current := strings.TrimSpace(line)
		switch current {
		case "":
			continue
		case "/quit":
			return 0
		case "/help":
			s.tty.message(ctx, pilotTalkHelp)
			continue
		case "/clear":
			s.history = nil
			s.tty.message(ctx, "AFK forgot the previous turns. Scrollback and provider logs may remain.")
			continue
		case "/local", "/auto":
			if remote := current == "/auto"; remote != s.remote {
				s.remote = remote
				s.history = nil
				s.tty.message(ctx, "Route scope changed. Prior turns cleared.")
				if remote {
					s.tty.message(ctx, "Auto can check availability online and use plan quota. Prior turns can go to different providers.")
				}
			}
			continue
		case "/speak":
			s.toggleSpeaker(ctx)
			continue
		case "/voice":
			var err error
			current, err = s.listen(ctx)
			if err != nil {
				s.tty.message(ctx, fmt.Sprintf("No message sent. %q", err.Error()))
				continue
			}
			// Speech never enters the command switch or the approval reader.
		default:
			if strings.HasPrefix(current, "/") {
				s.tty.message(ctx, "Unknown command. Use /help for options.")
				continue
			}
		}
		if current == "" || len(current) > 8192 || !utf8.ValidString(current) {
			s.tty.message(ctx, "Use a message of up to 8 KiB.")
			continue
		}
		if !s.turn(ctx, current) {
			return 1
		}
	}
	return 0
}

func (s *talkSession) listen(ctx context.Context) (string, error) {
	recorder, err := voice.FindRecorder()
	if err != nil {
		return "", err
	}
	defer recorder.Close()
	var scores bytes.Buffer
	whisper, err := s.voice.recognizer(&scores)
	if err != nil {
		return "", err
	}
	defer whisper.Close()
	prompt, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if !s.tty.confirm(prompt, fmt.Sprintf("%sOne CPU recording · up to 30 seconds · check the transcript before sending\nMic finder %q\nRecorder %q\nTranscriber %q\nModel %q\nRecognition may start during a pause. Audio stays with these local helpers.", scores.String(), recorder.ListerPath(), recorder.Path, whisper.Path, whisper.Model), "record", "") {
		return "", errors.New("microphone stayed off")
	}
	early := voice.NewEarly(ctx, whisper)
	defer early.Cancel()
	audio, err := recordVoice(ctx, s.tty, recorder, early)
	if err != nil {
		return "", err
	}
	text, err := early.Finish(ctx, audio)
	if err != nil {
		return "", err
	}
	if !s.tty.message(ctx, fmt.Sprintf("Transcript · check for mistakes\n%q", text)) {
		return "", errors.New("could not display transcript")
	}
	return text, nil
}

// Keep only complete successful exchanges. Use quoted lines so embedded
// line breaks in an answer cannot add another speaker to the transcript.
func (s *talkSession) remember(question, answer string) {
	pair := fmt.Sprintf("User %q\nAssistant %q\n", question, answer)
	// Keep a previous reply from introducing a CLI file mention into
	// the next prompt. The exact escaped text is shown before sending.
	pair = strings.ReplaceAll(pair, "@", `\u0040`)
	s.history = append(s.history, pair)
	total := 0
	for i := len(s.history) - 1; i >= 0; i-- {
		total += len(s.history[i])
		if total > 8192 || len(s.history)-i > 4 {
			clear(s.history[:i+1])
			s.history = s.history[i+1:]
			break
		}
	}
}

func (s *talkSession) turn(parent context.Context, current string) bool {
	prompt := core.PromptArgument(current)
	if len(s.history) > 0 {
		prompt = "Previous conversation (quoted for context)\n" + strings.Join(s.history, "") + "\nCurrent question\n" + current
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var streamed strings.Builder
	write := func(text string) bool {
		s.tty.mu.Lock()
		defer s.tty.mu.Unlock()
		return s.tty.write(ctx, talkDisplay(text))
	}
	emit := func(part string) {
		if ctx.Err() != nil {
			return
		}
		if streamed.Len()+len(part) > 64<<10 || !write(part) {
			cancel()
			return
		}
		streamed.WriteString(part)
	}
	review, stop := context.WithTimeout(ctx, 45*time.Second)
	offer, err := s.review(review, current, prompt, !s.remote, emit)
	stop()
	if err != nil {
		msg := "No eligible route. Check your CLI sign-ins and plan headroom."
		if !s.remote {
			msg = "No local route. Check afk local engines or type /auto to review other routes."
		}
		return s.tty.message(parent, msg)
	}
	summary := fmt.Sprintf("Text to send (quoted, including any history)\n%q\nRoute %q · %q · effort %q\nDestination %q · %q", prompt, offer.Harness, offer.Model, offer.Effort, offer.Destination, offer.Cost)
	if s.speaker != nil {
		summary += fmt.Sprintf("\nReadback via %q", s.speaker.Path)
	}
	approval, expire := context.WithTimeout(ctx, 5*time.Minute)
	ok := s.tty.confirm(approval, summary, "send once", "")
	expire()
	if !ok {
		return s.tty.message(parent, "Nothing sent.")
	}
	if !s.tty.message(ctx, "Pilot · answering") {
		return false
	}
	run, finish := context.WithTimeout(ctx, 5*time.Minute)
	answer, err := offer.Run(run)
	complete := err == nil && run.Err() == nil && strings.TrimSpace(answer) != "" && len(answer) <= 64<<10
	finish()
	if !complete {
		return s.tty.message(parent, "\nAnswer interrupted, unavailable or too long. Any partial reply was left out of history. Review again to retry.")
	}
	// The final parser trims trailing newlines while the live stream
	// preserves them. Keep an exact prefix when more text follows it.
	suffix, match := strings.CutPrefix(answer, streamed.String())
	if !match && strings.TrimRight(streamed.String(), "\n") == answer {
		suffix, match = "", true
	}
	if !match {
		suffix = "\nFinal answer\n" + answer
	}
	if !write(suffix + "\n") {
		return false
	}
	s.remember(current, answer)
	if len(s.history) == 0 {
		s.tty.message(ctx, "This exchange exceeded the history limit. Next question starts fresh.")
	}
	if s.speaker != nil {
		s.readBack(ctx, answer)
	}
	return true
}

// Provider text never controls the terminal. Indent subsequent lines so
// they remain visually separate from local prompts.
func talkDisplay(s string) string {
	clean := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\u200c' || r == '\u200d' || unicode.IsPrint(r) && !unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
			return r
		}
		return ' '
	}, s)
	return strings.NewReplacer("\n", "\n  ", "\t", "    ").Replace(clean)
}

func (s *talkSession) toggleSpeaker(ctx context.Context) {
	if s.speaker != nil {
		s.speaker.Close()
		s.speaker = nil
		s.tty.message(ctx, "Readback off.")
		return
	}
	reader, err := voice.FindSpeaker()
	if err != nil {
		s.tty.message(ctx, err.Error())
		return
	}
	prompt, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if !s.tty.confirm(prompt, fmt.Sprintf("Future completed answers go to %q on this computer and may be heard by others. Enter stops readback. /speak turns it off.", reader.Path), "enable readback", "") {
		reader.Close()
		return
	}
	s.speaker = reader
}

func (s *talkSession) readBack(parent context.Context, answer string) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer cancel()
		done <- s.speaker.Read(ctx, answer)
	}()
	s.tty.line(ctx, "Reading aloud · type at the next prompt · Enter stops")
	cancel()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		s.tty.message(parent, err.Error())
	}
}
