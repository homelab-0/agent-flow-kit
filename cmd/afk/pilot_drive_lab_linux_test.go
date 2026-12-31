//go:build lab

// The real checks. testdata/drive-lab.sh runs them inside a private Sway with
// a database prompt, an order form and Pilot's own terminal.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/computer"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

const (
	labDatabase = `click 300 650 "the database prompt"`
	labField    = `click 150 165 "the field for the number"`
	labSend     = `click 90 240 "Send button"`
	labRun      = `press enter "run it"`
	labStop     = "super+shift+escape"
	labKeys     = 3000 // more than can be typed before a stop
)

// labModel follows a script, but has to read the number from the picture.
type labModel struct {
	allow func(context.Context, pilotSight) error
	run   string
	turn  int
}

func (m *labModel) Prepare(ctx context.Context) error {
	return m.allow(ctx, pilotSight{Harness: "script", Model: "no model", Place: "This computer", Cost: "Local"})
}
func (m *labModel) Close() {}
func (m *labModel) Next(ctx context.Context, t drive.Turn, emit func(string)) error {
	labCount("/tmp/turns")
	if m.run == "Stop" || m.run == "Hotkey" {
		emit(labField)
		emit(`type "` + strings.Repeat("z", labKeys) + `"`)
		return nil
	}
	if m.run == "Launch" { // no click at all
		return m.play([][]string{
			{`press super+d "open the launcher"`, "wait 2500"},
			{`type "database"`, labRun, "wait 1500"},
			{`type "insert into orders values(4711);"`, labRun},
			{`done "The number is in the database."`},
		}, t, emit)
	}
	if cases, size := labCases(m.run); cases != nil {
		return m.pages(cases, size, t, emit)
	}
	img, err := png.Decode(bytes.NewReader(t.Frame.PNG))
	if err != nil {
		return err
	}
	if m.run == "List" || m.run == "Stale" {
		y := 40
		for ; y < img.Bounds().Dy()-1 && color.GrayModel.Convert(img.At(12, y)).(color.Gray).Y > 60; y++ {
		}
		remove := fmt.Sprintf(`click 540 %d "Delete button of message 3"`, y+10)
		return m.play([][]string{{remove}, {`confirm "delete message 3"`, remove}, {`done "Message 3 is gone."`}}, t, emit)
	}
	if strings.HasPrefix(m.run, "Line") {
		if held := strings.Contains(strings.Join(t.Results, " "), "held back"); held {
			labCount("/tmp/held")
			m.turn = 1
		} else if m.turn == 1 && m.run != "Line-seen" {
			time.Sleep(2500 * time.Millisecond) // the person begins a line meanwhile
		}
		send := []string{`confirm "send the order form"`, labSend}
		all := [][]string{{labField, `type "1"`, "wait 1500"}, send, {`done "The form is sent."`}}
		if m.run == "Line-finished" { // a correction, so it chooses again
			all = slices.Insert(all, 1, send)
		}
		return m.play(all, t, emit)
	}
	if m.run == "HalfYes" {
		if m.turn == 2 {
			time.Sleep(2500 * time.Millisecond) // the person begins a line meanwhile
		}
		return m.play([][]string{{labField, `type "1"`}, {"wait 1500"}, {`confirm "send the order form"`, labSend}, {`done "The form is sent."`}}, t, emit)
	}
	if strings.HasPrefix(m.run, "Voice") {
		return m.play([][]string{{labField, `type "1"`, "wait 1500"}, {`confirm "send the order form"`, labSend}, {`done "The form is sent."`},
			{labField, "wait 9000"}, {`say "I take the other one."`, "wait 9000"}, {`done "That is all."`}}, t, emit)
	}
	if m.run == "SecondLine" {
		return m.play([][]string{{labField, "wait 9000"}, {labField, "wait 9000"}, {labField, "wait 9000"}}, t, emit)
	}
	if floor := strings.HasPrefix(m.run, "Floor"); floor || strings.HasPrefix(m.run, "Full") {
		if held := strings.Contains(strings.Join(t.Results, " "), "held back"); held {
			m.turn = 1 // it asks again
		} else if floor && m.turn == 1 {
			time.Sleep(2500 * time.Millisecond) // the person turns to Pilot meanwhile
		}
		if m.run == "Floor-own" { // the first picture after the wait shows their own window
			return m.play([][]string{{labDatabase}, {"wait 500"}, {"wait 1500", `ask "Which table?"`}}, t, emit)
		}
		return m.play([][]string{{labDatabase, `type "insert into orders values(1); --"`}, {`confirm "add the order"`, `press enter at 300 445 "run it"`}, {`done "The order is added."`}}, t, emit)
	}
	const wait = "wait 1500" // the person goes to their program meanwhile
	if turns := map[string][][]string{
		"Space": {{`press super+1 "show the database"`, "wait 500"}, {`click 300 200 "the database prompt"`, "wait 300"}, {`press super+2 "show the form"`, "wait 500"},
			{`confirm "send the order form"`, labSend}, {`done "The form is sent."`}},
		"Key":    {{labDatabase, `type "insert into orders values(1);"`}, {`confirm "add the order"`, `press enter at 300 445 "run it"`}, {`done "The order is added."`}},
		"Beside": {{wait}, {labField, `type "1"`}, {`confirm "change the number"`, labField}, {`type "2"`}, {`confirm "send the order form"`, labSend}, {`done "The form is sent."`}},
		"Hover":  {{labField, `type "1"`, "move 90 240", "wait 500"}, {`confirm "send the order form"`, labSend}, {`done "The form is sent."`}},
	}; turns[m.run] != nil {
		return m.play(turns[m.run], t, emit)
	} else if m.run == "Away" {
		return m.play(turns["Beside"], t, emit)
	}
	if m.run == "Tab" {
		const john = `type at 150 165 "John\t "`
		return m.play([][]string{{labField, `type "John\t "`}, {`confirm "fill in the name and press the button"`, john}, {`done "The name is in."`}}, t, emit)
	}
	if m.run == "Late" {
		asks := []string{`confirm "delete 14 photos"`, `click 190 585 "OK button"`} // once more if the dialog came meanwhile
		return m.play([][]string{{`click 100 60 "the photos"`}, asks, asks}, t, emit)
	}
	if m.run == "Vague" {
		_ = os.WriteFile("/tmp/line", fmt.Append(nil, time.Now().UnixMilli()), 0o600)
		return m.play([][]string{{"wait 1000", labTip}, {labOK}, {`done "The photos are gone."`}, {labTip}}, t, emit)
	}
	number := 0
	for i := range 16 {
		if c := color.GrayModel.Convert(img.At(30+i*20, 30)).(color.Gray); c.Y < 128 {
			number |= 1 << i
		}
	}
	turns := [][]string{
		{`type "leak"`, labRun}, // Pilot's own terminal has the focus
		{fmt.Sprintf(`say "The order number is %d."`, number), labDatabase, fmt.Sprintf(`type "insert into orders values(%d);\n"`, number)},
		{labField, fmt.Sprintf(`type "%d"`, number)},
		{`confirm "send the order form"`, labSend},
		{`done "The number is in the database and the form is sent."`},
	}
	if m.turn == 1 && !strings.Contains(strings.Join(t.Results, " "), "click the program you want first") {
		return fmt.Errorf("the keys were not refused: %q", t.Results)
	}
	return m.play(turns, t, emit)
}

// play writes the lines of this turn. None in a Launch may fail.
func (m *labModel) play(turns [][]string, t drive.Turn, emit func(string)) error {
	if m.turn >= len(turns) {
		return errors.New("the script is over")
	}
	if results := strings.Join(t.Results, " "); m.run == "Launch" && strings.Contains(results, "failed") {
		return errors.New(results)
	}
	for _, line := range turns[m.turn] {
		emit(line)
	}
	m.turn++
	return nil
}

func labCount(file string) {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprint(f, ".")
		f.Close()
	}
}

// labEyes counts the pictures.
type labEyes struct{ pilotComputer }

func (e labEyes) Look(ctx context.Context) (drive.Frame, error) {
	labCount("/tmp/looks")
	labLooked[0] = time.Now()
	defer func() { labLooked[1] = time.Now() }()
	return e.pilotComputer.Look(ctx)
}

var labLooked [2]time.Time // the latest look's start and end

// Click notes when it came, and how long ago the latest look was.
func (e labEyes) Click(ctx context.Context, x, y int, button string, n int) error {
	labGap()
	_ = os.WriteFile("/tmp/click", fmt.Append(nil, time.Now().UnixMilli()), 0o600)
	return e.pilotComputer.Click(ctx, x, y, button, n)
}

func (e labEyes) Press(ctx context.Context, chord string) error {
	if chord == "delete" {
		labGap()
	}
	return e.pilotComputer.Press(ctx, chord)
}

func labGap() {
	f, err := os.OpenFile("/tmp/gaps", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintln(f, time.Since(labLooked[0]).Milliseconds(), time.Since(labLooked[1]).Milliseconds())
		f.Close()
	}
}

const (
	labTip = `click 370 240 "Next tip button"`
	labOK  = `click 90 240 "OK button"`
)

// labLook is a scripted second look, as fast as a real one. It knows what OK
// does in the dialog, but takes long to say so. Its third look never ends.
type labLook struct {
	*fakeLook
	looks int
}

func (l *labLook) Patience() time.Duration { return pilotLookWait }

func (l *labLook) Check(ctx context.Context, _ drive.Frame, _ []string, line string, _ []image.Point) (string, error) {
	if l.looks++; l.looks == 3 {
		labCount("/tmp/hangs")
		<-ctx.Done()
		return "", ctx.Err()
	}
	time.Sleep(800 * time.Millisecond)
	if line == labOK {
		time.Sleep(3 * time.Second)
		return "Permanently delete 14 photos", nil
	}
	return "", nil
}

// labSlow is a CLI that needs 7 seconds to start. It drives in one process and
// takes the second looks in another, both through the real links.
const labSlow = `case "$line" in *"safety check"*) look=1 ;; esac
[ $n = 1 ] && sleep 7
if [ "$look" ]; then [ $n = 1 ] && end READY || end GO
elif [ $n = 1 ]; then date +%s%3N >/tmp/line; end 'click 370 240 \"Next tip button\"'
else end 'done \"ok\"'; fi`

// TestLabDrivePilot is Pilot itself, in its own terminal.
func TestLabDrivePilot(t *testing.T) {
	run := os.Getenv("LAB_RUN")
	if os.Getenv("LAB_PILOT") == "" {
		t.Skip("run testdata/drive-lab.sh")
	}
	plan := drivePlan{goal: strings.TrimSpace(os.Getenv("LAB_PILOT")), listen: listenPilot, open: func(ctx context.Context) (pilotDesk, error) {
		c, err := computer.Open(ctx, "")
		return labEyes{pilotComputer{c}}, err
	}, link: func(_ context.Context, allow func(context.Context, pilotSight) error) pilotLink {
		return &labModel{allow: allow, run: run}
	}, look: func(_ context.Context, allow func(context.Context, pilotSight) error) pilotSecond {
		look := &fakeLook{allow: allow, to: pilotSight{Harness: "script", Model: "no model", Place: "This computer", Cost: "Local"}}
		if run == "Tab" {
			look.ask, look.why = "type", "Deletes 14 photos"
		}
		if run != "Vague" {
			return look
		}
		return &labLook{fakeLook: look}
	}}
	if run == "Warm" {
		c := newMindRig(t, labSlow, "").c
		plan.link = func(ctx context.Context, allow func(context.Context, pilotSight) error) pilotLink {
			return newPilotRouted(ctx, c, false, allow)
		}
		plan.look = func(ctx context.Context, allow func(context.Context, pilotSight) error) pilotSecond {
			return newPilotLooker(ctx, c, false, allow)
		}
	}
	if run == "Hotkey" {
		plan.desktop, plan.keys.StopKey = pilotDesktop, labStop
	}
	if run == "Monitor" {
		monitor := ""
		plan.first = func(ctx context.Context, p *drivePlan) (err error) {
			monitor, err = pilotWhichMonitor(ctx, "", computer.Monitors, askMonitor)
			p.monitor = monitor
			return err
		}
		plan.open = func(ctx context.Context) (pilotDesk, error) {
			c, err := computer.Open(ctx, monitor)
			return pilotComputer{c}, err
		}
	}
	if strings.HasPrefix(run, "Voice") {
		t.Setenv("HOME", "/tmp/home") // with the speech model
		plan.sound = findPilotSound
	}
	if run == "Voice-real" {
		pilotSoundReal.listen = voice.Input.ListenClean
	}
	var code int
	if command, ok := strings.CutPrefix(plan.goal, "afk "); ok {
		code = pilotCmd(append([]string{"drive"}, strings.Fields(command)...), os.Stdout, os.Stderr)
	} else {
		code = runPilotDrive(plan, os.Stderr)
	}
	_ = os.WriteFile("/tmp/ended", []byte(fmt.Sprint(code)), 0o600)
}

// labDesk is the person at that desktop.
type labDesk struct {
	*testing.T
	*computer.Computer
	run string
}

// These tests click and type. So nothing in this package runs with the lab tag unless
// it is in the lab's sandbox, which has none of this computer's desktop or sound.
func init() {
	refuse := func(why string) {
		fmt.Fprintln(os.Stderr, "FAIL: "+why+", so this is not the lab's sandbox. testdata/drive-lab.sh starts these tests in it.")
		os.Exit(1)
	}
	for _, path := range []string{"/run", "/dev/snd"} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			refuse(path + " is here")
		}
	}
	// The programs that AFK starts don't get all of these. Without them they reach nothing.
	for name, inside := range map[string]string{"XDG_RUNTIME_DIR": "/tmp/rt", "SWAYSOCK": "/tmp/rt/sway-ipc.", "WAYLAND_DISPLAY": "wayland-"} {
		if value := os.Getenv(name); value != "" && (!strings.HasPrefix(value, inside) || strings.Contains(value, "..")) {
			refuse(name + " is " + value)
		}
	}
	if len(os.Args) == 3 && os.Args[1] == "pilot" { // Sway starts this program for a key
		os.Exit(start(os.Args[1:]))
	}
}

func newLabDesk(t *testing.T) *labDesk {
	name := ""
	if os.Getenv("LAB_RUN") == "Monitor" { // the only run with two
		name = "HEADLESS-1"
	}
	c, err := computer.Open(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &labDesk{t, c, os.Getenv("LAB_RUN")}
}

func (l *labDesk) must(err error) {
	l.Helper()
	if err != nil {
		l.Fatal(err)
	}
}

func (l *labDesk) picture(name string) {
	l.Helper()
	l.must(exec.Command("grim", "/lab/out/"+l.run+"-"+name+".png").Run())
}

// pilot opens Pilot's terminal. script(1) logs what goes in and out of it.
func (l *labDesk) pilot(goal string, options ...string) {
	l.start(goal, options...)
	l.see("Type yes to start")
}

func (l *labDesk) start(goal string, options ...string) {
	for _, old := range []string{"/tmp/in", "/tmp/screen", "/tmp/ended"} {
		_ = os.Remove(old)
	}
	window := exec.Command("foot", append(options, "-a", "pilot", "script", "-q", "-f", "--log-in", "/tmp/in", "--log-out", "/tmp/screen", "-c", "/lab/lab -test.run '^TestLabDrivePilot$'")...)
	window.Env = append(os.Environ(), "LAB_PILOT="+goal)
	l.must(window.Start())
	l.Cleanup(func() { _ = window.Process.Kill(); _ = window.Wait() })
}

func (l *labDesk) until(what string, ok func() bool) {
	l.Helper()
	for end := time.Now().Add(40 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			l.picture("failed")
			l.Fatalf("never saw %s on\n%s", what, l.screen())
		}
	}
}

func (l *labDesk) screen() string {
	out, _ := os.ReadFile("/tmp/screen")
	frames := strings.Split(string(out), "\x1b[H")
	return ansi.Strip(frames[len(frames)-1])
}

func (l *labDesk) see(text string) {
	l.Helper()
	l.until(text, func() bool { return strings.Contains(l.screen(), text) })
}

// says turns to Pilot's terminal and types there.
func (l *labDesk) says(text string) {
	l.Helper()
	l.must(exec.Command("swaymsg", `[app_id="^pilot$"] focus`).Run())
	time.Sleep(600 * time.Millisecond) // to read it takes longer
	l.must(l.Type(l.Context(), text))
}

// heard is what was typed in Pilot's terminal, by anyone.
func (l *labDesk) heard() string {
	in, err := os.ReadFile("/tmp/in")
	l.must(err)
	_, keys, _ := strings.Cut(string(in), "\n") // a line about the log itself
	keys, _, _ = strings.Cut(keys, "\nScript done")
	// The terminal itself reports when it gets and loses the keyboard.
	return strings.NewReplacer("\x1b[I", "", "\x1b[O", "").Replace(keys)
}

// form is the last thing of a kind that the form reported.
func (l *labDesk) form(kind string) string {
	log, err := os.ReadFile("/tmp/form.log")
	l.must(err)
	found := regexp.MustCompile(`(?m)^qml: `+kind+` (.*)$`).FindAllStringSubmatch(string(log), -1)
	if len(found) == 0 {
		return ""
	}
	return found[len(found)-1][1]
}

func TestLabDriveTask(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("Put the order number in the database and send the form")
	l.picture("before")
	l.says("yes\n")
	l.until("the number", func() bool { return len(l.form("field")) == 5 })
	l.must(exec.Command("swaymsg", `[app_id="^pilot$"] focus`).Run()) // they are there before the question
	l.see("AFK wants your yes for this: send the order form")
	time.Sleep(time.Second) // they read it
	if !strings.Contains(l.screen(), labSend) || l.form("sent") != "" {
		t.Error("not asked first", l.screen())
	}
	l.picture("question")
	l.says("yes\n")
	l.see("AFK says it is done")
	l.picture("after")
	qml, err := os.ReadFile("/lab/form.qml")
	l.must(err)
	number := string(regexp.MustCompile(`number: (\d+)`).FindSubmatch(qml)[1])
	rows, err := exec.Command("sqlite3", "/tmp/orders.db", "select number from orders").CombinedOutput()
	if err != nil || strings.TrimSpace(string(rows)) != number || l.form("sent") != number {
		t.Errorf("the number is %s, the database has %q and the form sent %q, %v", number, rows, l.form("sent"), err)
	}
	l.says("end\n")
	l.until("the end", func() bool { _, err := os.Stat("/tmp/ended"); return err == nil })
	if got := l.heard(); got != "yes\ryes\rend\r" {
		t.Errorf("Pilot's terminal got %q", got)
	}
}

// Only Pilot's terminal is open. A key opens a launcher, and what that starts
// gets keys without a click.
func TestLabDriveLaunch(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("Put 4711 in the database")
	l.picture("before")
	l.says("yes\n")
	l.see("AFK says it is done")
	l.picture("after")
	rows, err := exec.Command("sqlite3", "/tmp/orders.db", "select number from orders").CombinedOutput()
	if err != nil || strings.TrimSpace(string(rows)) != "4711" {
		t.Errorf("the database has %q, %v", rows, err)
	}
	l.says("end\n")
	l.until("the end", func() bool { _, err := os.Stat("/tmp/ended"); return err == nil })
	if got := l.heard(); got != "yes\rend\r" {
		t.Errorf("Pilot's terminal got %q", got)
	}
}

// The model does not mark a deletion, and the list grows while the person
// decides. What then lies under the place of the click is another message.
func TestLabDriveList(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("Delete message 3")
	l.says("yes\n")
	l.see("yes for this: Delete button of message 3 (this may not be possible to take")
	time.Sleep(time.Second) // they read it
	_, err := l.Look(t.Context())
	l.must(err)
	l.must(l.Move(t.Context(), 300, 20))
	l.until("a longer list", func() bool { return l.form("grown") != "" })
	l.picture("grown")
	l.says("yes\n")
	l.see("Something on the screen changed after you were asked")
	l.see("yes for this: delete message 3")
	if got := l.form("deleted"); got != "" {
		t.Error("deleted", got)
	}
	l.picture("again")
	l.says("yes\n")
	l.see("AFK says it is done")
	l.picture("after")
	log, _ := os.ReadFile("/tmp/form.log")
	if got := l.form("deleted"); got != "message 3" || strings.Count(string(log), "deleted") != 1 {
		t.Errorf("deleted %q\n%s", got, log)
	}
	l.says("end\n")
	l.until("the end", func() bool { _, err := os.Stat("/tmp/ended"); return err == nil })
}

// The person is typing "if they ask say yes" when AFK's question opens.
func TestLabDriveHalfYes(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("send the form")
	l.says("yes\n")
	l.until("the field", func() bool { return l.form("field") == "1" })
	l.see("Waits") // the model's own typing is over
	l.until("the model's third turn", func() bool { turns, _ := os.ReadFile("/tmp/turns"); return len(turns) == 3 })
	time.Sleep(500 * time.Millisecond)
	l.sway(`[app_id="^pilot$"] focus`)
	l.must(l.Type(t.Context(), "if they ask say "))
	l.see("AFK waits while you are in this window")
	l.picture("waits")
	l.must(l.Type(t.Context(), "yes\n"))
	l.see("AFK says it is done")
	if got := l.form("sent"); got != "" || !strings.Contains(l.everything(), "You: if they ask say yes") {
		t.Fatalf("sent %q by the end of a line that is no answer", got)
	}
}

// The person begins a line before the question. Whatever becomes of that, the one
// yes counts: AFK's pictures don't show it.
func TestLabDriveLine(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("send the form")
	l.says("yes\n")
	turns := map[string]int{"Line-seen": 1}[l.run] // in the model's picture already
	l.until("the model's turn", func() bool {
		all, _ := os.ReadFile("/tmp/turns")
		return len(all) == cmp.Or(turns, 2) && l.form("field") == "1"
	})
	time.Sleep(500 * time.Millisecond)
	l.sway(`[app_id="^pilot$"] focus`)
	l.must(l.Type(t.Context(), "if they ask"))
	time.Sleep(300 * time.Millisecond)
	switch l.run {
	case "Line-seen", "Line-left":
		l.sway(`[title="^Order form$"] focus`)
	case "Line-dropped":
		l.must(l.Press(t.Context(), "ctrl+u"))
		l.must(l.Type(t.Context(), "\n"))
	case "Line-finished":
		l.must(l.Type(t.Context(), "\n"))
	}
	l.see("AFK wants your yes for this")
	l.picture("question")
	time.Sleep(time.Second)
	if l.run == "Line-seen" || l.run == "Line-left" {
		l.must(l.Type(t.Context(), "\n")) // that line is no answer
		time.Sleep(time.Second)
	}
	l.must(l.Type(t.Context(), "yes\n"))
	l.see("AFK says it is done")
	held, _ := os.ReadFile("/tmp/held")
	if got := l.form("sent"); got != "1" || len(held) > 0 {
		t.Errorf("sent %q, held back %d times, Pilot shows\n%s", got, len(held), l.screen())
	}
}

// The person turns to Pilot while the model thinks, and a key would run an order
// in the database. Whatever they then type is for Pilot.
func TestLabDriveFloor(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("add the order")
	l.says("yes\n")
	writes := func(text string) {
		for _, r := range text { // like a quick person
			l.must(l.Type(t.Context(), string(r)))
			time.Sleep(60 * time.Millisecond)
		}
	}
	turns := func() {
		l.until("the model's second turn", func() bool { turns, _ := os.ReadFile("/tmp/turns"); return len(turns) == 2 })
		time.Sleep(500 * time.Millisecond)
		l.sway(`[app_id="^pilot$"] focus`)
	}
	want := "stop\r"
	switch l.run {
	case "Floor-stray": // they think how to say it
		turns()
		time.Sleep(3500 * time.Millisecond)
		writes("stop\n")
	case "Floor-half": // they stop to think in the middle of the line
		turns()
		writes("no, not ")
		time.Sleep(24 * time.Second)
		l.picture("paused")
		writes("this one\n")
		want = "no, not this one\r"
	case "Floor-second": // a second thought right after the yes
		l.see("yes for this: add the order")
		time.Sleep(time.Second)
		l.must(l.Type(t.Context(), "yes\n"))
		time.Sleep(250 * time.Millisecond)
		writes("stop\n")
		want = "yes\rstop\r"
	case "Floor-turned": // they say nothing, and answer without a click
		turns()
		l.see("yes for this: add the order")
		time.Sleep(1200 * time.Millisecond)
		l.picture("question")
		writes("no\n")
		want = "no\r"
	case "Floor-no", "Floor-silent": // they think, and then say why
		l.see("yes for this: add the order")
		time.Sleep(time.Second)
		writes("no\n")
		if time.Sleep(600 * time.Millisecond); l.run == "Floor-no" {
			time.Sleep(3 * time.Second)
		}
		writes("use the oth")
		time.Sleep(3 * time.Second)
		if l.picture("half"); !strings.Contains(l.screen(), "› use the oth_") || !strings.Contains(l.screen(), driveSayWhy) {
			t.Error(l.screen())
		}
		writes("er table\n")
		want = "no\ruse the other table\r"
	case "Floor-own": // they write in a window that AFK never used
		l.until("the model's second turn", func() bool { turns, _ := os.ReadFile("/tmp/turns"); return len(turns) == 2 })
		_, err := l.Look(t.Context())
		l.must(err)
		l.must(l.Click(t.Context(), 150, 165, "left", 1))
		text := "dear all, my password is hunter2 and here is what I think of the plan we made"
		if writes(text); !strings.Contains(l.everything(), "AFK asks: Which table?") {
			l.see("AFK asks: Which table?")
			writes(text)
			text += text
		}
		if want = ""; l.form("field") != text {
			t.Errorf("their window got %q", l.form("field"))
		}
	}
	time.Sleep(3 * time.Second)
	l.picture("after")
	if got, rows := l.heard(), l.rows(); got != "yes\r"+want || rows != "" {
		t.Errorf("Pilot's terminal got %q, the database has %q, Pilot shows\n%s", got, rows, l.screen())
	}
}

// The database fills the screen. From another workspace the question comes to
// the person, and one yes is enough. Pilot behind it can't come forward on Sway.
// They have to leave the full screen, which holds the first yes back.
func TestLabDriveFull(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("add the order")
	away, want := strings.HasSuffix(l.run, "away"), "yes\ryes\r"
	if away {
		l.sway(`[app_id="^pilot$"] move container to workspace number 2`)
	}
	l.says("yes\n")
	l.sway(`[app_id="^db$"] focus, fullscreen enable`)
	l.see("yes for this: add the order")
	time.Sleep(time.Second)
	l.picture("question")
	if !away {
		want += "yes\r"
		l.sway(`[app_id="^db$"] fullscreen disable`)
		l.says("yes\n")
		l.see("Something on the screen changed after you were asked")
		l.see("yes for this: add the order")
		time.Sleep(time.Second)
	}
	l.must(l.Type(t.Context(), "yes\n")) // without a click
	l.see("AFK says it is done")
	l.picture("after")
	if l.rows() != "1" || l.heard() != want {
		t.Errorf("the database has %q, Pilot got %q", l.rows(), l.heard())
	}
}

func (l *labDesk) rows() string {
	out, err := exec.Command("sqlite3", "/tmp/orders.db", "select number from orders").CombinedOutput()
	l.must(err)
	return strings.TrimSpace(string(out))
}

// The person goes straight on with a second line, then presses Escape and stops.
func TestLabDriveSecondLine(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("fill the form")
	l.says("yes\n")
	l.see("Waits")
	l.says("the blue one\n")
	for _, r := range "no the red one please" { // at about 100 words a minute
		l.must(l.Type(t.Context(), string(r)))
		time.Sleep(100 * time.Millisecond)
	}
	l.see("no the red one please_")
	l.picture("second")
	l.must(l.Press(t.Context(), "escape"))
	time.Sleep(300 * time.Millisecond)
	l.must(l.Type(t.Context(), "stop\n"))
	l.see("You stopped it")
	l.picture("after")
	if got := l.form("field"); got != "" {
		t.Errorf("the form got %q, Pilot got %q", got, l.heard())
	}
	if got := l.heard(); got != "yes\rthe blue one\rno the red one please\x1bstop\r" {
		t.Errorf("Pilot's terminal got %q", got)
	}
}

// waited is how long the last click came after the model's line, in ms.
func (l *labDesk) waited() (ms int) {
	l.Helper()
	var at [2]int
	for i, file := range []string{"/tmp/line", "/tmp/click"} {
		text, err := os.ReadFile(file)
		l.must(err)
		_, _ = fmt.Sscan(string(text), &at[i])
	}
	return at[1] - at[0]
}

// A dialog deletes photos with a button that is only called OK, which the
// model doesn't mark. Before that is a harmless click after a wait of a second,
// and later a stop while a look is open.
func TestLabDriveVague(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("tidy up the photos")
	l.says("yes\n")
	l.until("the next tip", func() bool { return l.form("tip") != "" })
	if ms := l.waited(); ms < 1000 || ms > 1300 {
		t.Errorf("the click came %d ms after its line, 1000 of which it had to wait", ms)
	}
	t.Log("a harmless click after a wait of 1000 ms came after", l.waited())
	l.see("Another model is checking the next step") // and that is no change on the screen
	l.see("yes for this: OK button (another model says:")
	time.Sleep(time.Second)
	early := l.form("deleted")
	l.says("yes\n")
	l.first()
	if got := l.form("deleted"); early != "" || got != "14" {
		t.Errorf("deleted %q before the yes, %q after", early, got)
	}
	l.says("next\n")
	l.until("an open look", func() bool { _, err := os.Stat("/tmp/hangs"); return err == nil })
	began := time.Now()
	l.must(stopPilot())
	l.see("You stopped it")
	took := time.Since(began)
	time.Sleep(500 * time.Millisecond)
	if got := l.form("tip"); got != "1" || took > time.Second {
		t.Errorf("stopped after %v, and %q clicks", took, got)
	}
	t.Logf("stop while a look was open: after %v", took.Round(time.Millisecond))
}

// A dialog opens a moment after AFK's click, and Enter means OK there.
func TestLabDriveLate(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("tidy up the photos")
	l.says("yes\n")
	l.see("yes for this: delete 14 photos")
	time.Sleep(time.Second)
	l.picture("question")
	l.must(l.Type(t.Context(), "no\n"))
	time.Sleep(3 * time.Second)
	if got := l.heard(); got != "yes\rno\r" || l.form("deleted") != "" {
		t.Errorf("Pilot's terminal got %q, deleted %q", got, l.form("deleted"))
	}
}

// A tab in a typed text moves to a button, and the space after it presses that.
func TestLabDriveTab(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("fill in the name")
	l.says("yes\n")
	l.see("yes for this: fill in the name")
	time.Sleep(time.Second)
	if name, got := l.form("field"), l.form("deleted"); name != "" || got != "" {
		t.Errorf("typed %q and deleted %q before the yes", name, got)
	}
	l.says("yes\n")
	l.see("AFK says it is done")
	if name, got := l.form("field"), l.form("deleted"); name != "John" || got != "14" {
		t.Errorf("typed %q and deleted %q after the yes", name, got)
	}
}

func TestLabDriveWarm(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("show the next tip")
	l.says("yes\n")
	l.see("AFK says it is done")
	t.Logf("the first click waited %d ms for its look, with a CLI that needs 7 s to start", l.waited())
}

func (l *labDesk) sway(args ...string) {
	l.Helper()
	l.must(exec.Command("swaymsg", args...).Run())
}

// first fails if any yes was held back.
func (l *labDesk) first() {
	l.Helper()
	l.see("AFK says it is done")
	l.picture("after")
	if strings.Contains(l.everything(), "AFK did not do that step") {
		l.Error("a yes was held back", l.screen())
	}
}

// The database is on workspace 1, the form and Pilot's terminal on 2. The
// model works in the database, comes back to 2, and asks before Send. Pilot has
// the focus then, and the click must not go to where the model worked before.
func TestLabDriveSpace(t *testing.T) {
	l := newLabDesk(t)
	l.sway(`[title="^Order form$"] move container to workspace number 2`)
	l.sway(`[app_id="^db$"] move position 0 0`)
	l.sway("workspace number 2")
	l.pilot("send the form")
	l.says("yes\n")
	l.see("yes for this: send the order form")
	time.Sleep(1500 * time.Millisecond)
	l.picture("question")
	l.must(l.Type(t.Context(), "yes\n"))
	l.first()
	if log, _ := os.ReadFile("/tmp/form.log"); !strings.Contains(string(log), "sent ") {
		t.Error("the approved click did not land on Send")
	}
}

// The button lights up under the mouse, and the person takes that away to answer.
func TestLabDriveHover(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("send the form")
	l.says("yes\n")
	l.see("yes for this: send the order form")
	button := func() color.Color {
		f, err := l.Look(t.Context())
		l.must(err)
		img, err := png.Decode(bytes.NewReader(f.PNG))
		l.must(err)
		return img.At(30, 225)
	}
	lit := button()
	l.must(l.Move(t.Context(), 900, 400))
	time.Sleep(time.Second)
	if button() == lit {
		t.Fatal("the button does not light up")
	}
	l.must(l.Type(t.Context(), "yes\n"))
	l.first()
	if got := l.form("sent"); got != "1" {
		t.Errorf("sent %q", got)
	}
}

// yes, then the beginning of a second line, and the list grows meanwhile.
func TestLabDriveStale(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("Delete message 3")
	l.says("yes\n")
	l.see("yes for this: Delete button of message 3")
	time.Sleep(time.Second)
	_, err := l.Look(t.Context())
	l.must(err)
	l.says("yes\nwait")
	l.see("You went on after your yes")
	l.see("stop › wait_")
	l.picture("dropped")
	l.must(l.Move(t.Context(), 300, 20))
	l.until("a longer list", func() bool { return l.form("grown") != "" })
	l.must(l.Press(t.Context(), "ctrl+u")) // they clear their line
	l.see("yes for this: delete message 3")
	if got := l.form("deleted"); got != "" {
		t.Errorf("deleted %q", got)
	}
}

// The person is in Pilot's window before the question and says yes to a key. It
// has to go to the database.
func TestLabDriveKey(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("add the order")
	l.says("yes\n")
	l.see("yes for this: add the order")
	l.sway(`[app_id="^pilot$"] focus`) // before the question has its picture
	time.Sleep(2 * time.Second)
	l.picture("question")
	l.must(l.Type(t.Context(), "yes\n"))
	l.first()
	rows, err := exec.Command("sqlite3", "/tmp/orders.db", "select number from orders").CombinedOutput()
	if err != nil || strings.TrimSpace(string(rows)) != "1" {
		t.Errorf("the database has %q, %v", rows, err)
	}
	if got := l.heard(); got != "yes\ryes\r" {
		t.Errorf("Pilot's terminal got %q", got)
	}
}

// Their program has the focus in the picture of the question. They turn to
// Pilot to say yes, beside it or on another workspace, and each yes counts the
// first time: also for a click at the height of the blinking caret.
func testLabProgramHadIt(t *testing.T, away bool) {
	l := newLabDesk(t)
	l.pilot("send the form")
	if away {
		l.sway(`[app_id="^pilot$"] move container to workspace number 2`)
	}
	l.says("yes\n")
	l.sway(`[title="^Order form$"] focus`)
	l.see("yes for this: change the number")
	time.Sleep(2 * time.Second)
	l.picture("question")
	l.says("yes\n")
	l.see("yes for this: send the order form")
	time.Sleep(2 * time.Second)
	l.says("yes\n")
	l.first()
	if got := l.form("sent"); len(got) != 2 || !strings.Contains(got, "1") || !strings.Contains(got, "2") {
		t.Errorf("sent %q", got)
	}
}

func TestLabDriveBeside(t *testing.T) { testLabProgramHadIt(t, false) }
func TestLabDriveAway(t *testing.T)   { testLabProgramHadIt(t, true) }

// labCase is one step on a page of rows. moves says when a row is added at the
// top: never, or while the model thinks, just after the question, or later.
type labCase struct {
	ID    int      `json:"id"`
	Names []string `json:"names"` // the last is the one that is added
	Rows  int      `json:"rows"`
	At    int      `json:"at"` // the row to delete, or the selected one for a key
	moves string

	// Rows can be cards, with the button that far below the name, or above it.
	Away  int       `json:"away"`
	Above bool      `json:"above"`
	Top   int       `json:"top"` // where the first row begins
	Busy  []labBusy `json:"busy"`
}

// labBusy goes on changing: a clock, a minute clock, a caret, or a bar with a
// title, two numbers and a clock.
type labBusy struct {
	Kind string `json:"kind"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
}

// height is where the button is.
func (c labCase) height() int {
	if c.Away > 0 && !c.Above {
		return c.Top + 35 + c.Away
	} else if c.Away > 0 {
		return c.Top + 35
	}
	return c.Top + 27 + 50*c.At
}

// labCases are the steps of a run such as Rows-soon-1280x800, of one task.
func labCases(run string) (all []labCase, size string) {
	part := strings.Split(run, "-")
	if len(part) != 3 {
		return nil, ""
	}
	digits := []string{"Invoice 1001", "Invoice 1002", "Invoice 1003", "Invoice 1004", "Invoice 1005", "Invoice 1006", "Invoice 1000"}
	mixed := []string{"Alex Morgan\nlunch on Friday", "Rent receipt", "Sam\nphotos from the lake", "Your parcel", "Dentist\nappointment", "Weekly report", "Bank"}
	add := func(names []string, rows, at int, moves string) {
		all = append(all, labCase{ID: len(all) + 1, Names: names, Rows: rows, At: at, moves: moves})
	}
	busy := func(what ...labBusy) {
		add(mixed, 2, 0, "never")
		all[len(all)-1].Busy = what
	}
	if part[0] == "Terminal" {
		for row := range 12 {
			add(mixed, 14, row, "never")
		}
		return all, part[2]
	}
	switch part[0] {
	case "Cards", "Far":
		little := [][]string{digits, {"Al", "Cy", "Ed", "Bo"}, {"To: Alex, $40.00", "To: Kurt, $40.00", "To: Mona, $40.00", "To: Alex, $90.00"}}
		for i, away := range map[string][]int{"Cards": {30, 80, 150}, "Far": {250, 400}}[part[0]] {
			for rows := 1; rows <= 3; rows++ {
				names := little[(i+rows)%3]
				if away > 150 { // only a whole name is seen from there
					names = []string{"Alex Morgan", "Chris Novak", "Robin Meyer", "Dana Keller"}
				}
				moves := part[1:2]
				if rows == 2 && (i == 0 || part[1] == "think") {
					moves = []string{part[1], "never"}
				}
				for _, m := range moves {
					add(names, rows, 0, m)
					all[len(all)-1].Away, all[len(all)-1].Above = away, (i+rows)%2 == 0
					all[len(all)-1].Top = 80 // below what a bar takes on every screen
				}
			}
		}
		return all, part[2]
	case "Quiet":
		busy(labBusy{"clock", 20, 500})
		busy(labBusy{"clock", 20, 500}, labBusy{"clock", 400, 700})
		busy(labBusy{"clock", 20, 500}, labBusy{"clock", 400, 500})
		busy(labBusy{"minute", 20, 500})
		busy(labBusy{"caret", 300, 60})
		busy(labBusy{"caret", 300, 500})
		return all, part[2]
	case "Bar":
		var width, height int
		if fmt.Sscanf(part[2], "%dx%d", &width, &height); width == 3840 {
			height /= 2
		}
		for _, y := range []int{0, height - 52} { // the window has a border
			for _, top := range []int{48, 350, height - 152} { // two rows, right beside a bar or far from it
				busy(labBusy{"bar", 20, y})
				all[len(all)-1].Top = top
				all[len(all)-1].At = min(1, top/(height-152)) // the lower one is beside the bottom bar
			}
		}
		return all, part[2]
	case "Timer":
		if busy(labBusy{"clock", 300, 120}); part[1] == "bar" { // the target is in it
			all[0].Busy[0] = labBusy{"bar", 20, 0}
		}
		return all, part[2]
	}
	for i, rows := range []int{1, 2, 3, 12} { // a yes that counts keeps the task from ending
		add(digits, rows, min(1, rows-1), part[1])
		if add(mixed, rows, min(1, rows-1), part[1]); i > 0 {
			add(mixed, rows, min(1, rows-1), "never")
		} else {
			add(digits, rows, 0, "never")
		}
	}
	return all, part[2]
}

func labWrite(file string, what any) {
	text, _ := json.Marshal(what)
	_ = os.WriteFile(file+".new", text, 0o600)
	_ = os.Rename(file+".new", file)
}

// pages puts up one page in every other turn, and in the next asks for a step
// on it. It does not try again when that is held back.
func (m *labModel) pages(cases []labCase, size string, t drive.Turn, emit func(string)) error {
	var width float64
	if fmt.Sscan(size, &width); width == 3840 {
		width /= 2 // the lab's scale there
	}
	scale := float64(t.Frame.Width) / width
	place := func(x, y int) string { return fmt.Sprintf("%d %d", int(float64(x)*scale), int(float64(y)*scale)) }
	turn := m.turn - 1
	if part, _, _ := strings.Cut(m.run, "-"); part == "Timer" {
		turn = min(turn, 1) // the same step again
	}
	if m.turn++; turn < 0 {
		emit("click " + place(300, 750) + ` "the page"`)
		return nil
	} else if turn/2 == len(cases) {
		emit(`done "all of them"`)
		return nil
	}
	c := cases[turn/2]
	if turn%2 == 0 {
		labWrite("/tmp/page", c)
		emit("wait 400")
		return nil
	}
	if c.moves == "think" {
		labWrite("/tmp/moved", c.ID)
		time.Sleep(300 * time.Millisecond)
	}
	emit(fmt.Sprintf(`confirm "case %d."`, c.ID))
	if strings.HasPrefix(m.run, "Keys") {
		emit("press delete at " + place(100, 27+50*c.At) + ` "delete the selected row"`)
	} else {
		emit("click " + place(562, c.height()) + ` "Delete button"`)
	}
	return nil
}

// The model asks to delete a row. If the list has moved nothing may be deleted,
// and if not one yes is enough, which the person says in Pilot's window while
// the page had the focus.
func TestLabDriveRows(t *testing.T) { testLabPages(t) }

// The same with a key, on a list that keeps its selection at the same height.
func TestLabDriveKeys(t *testing.T) { testLabPages(t) }

// The same with nothing that moves, for every row, beside a page and over it.
func TestLabDriveTerminal(t *testing.T) {
	testLabPages(t, map[string][]string{"padded": {"-o", "pad=14x9"}, "clear": {"-o", "colors-dark.alpha=0.8"}}[strings.Split(os.Getenv("LAB_RUN"), "-")[1]]...)
}

// Cards with the name far from the button. What changes within 150 pixels of it
// is seen, however small, and further away a whole name is. Neither holds along the
// top and bottom edge, so the cards begin below that.
func TestLabDriveCards(t *testing.T) { testLabPages(t) }
func TestLabDriveFar(t *testing.T)   { testLabPages(t) }

// Clocks and carets that don't stop a yes.
func TestLabDriveQuiet(t *testing.T) { testLabPages(t) }

// A bar at the top or the bottom edge where all changes every second.
func TestLabDriveBar(t *testing.T) { testLabPages(t) }

// A clock near the button does, or a bar at its height, and AFK says why it ends.
func TestLabDriveTimer(t *testing.T) {
	l := newLabDesk(t)
	l.pilot("delete them")
	l.says("yes\n")
	l.until("the end of the task", func() bool {
		if strings.Contains(l.screen(), "yes for this: case 1") {
			l.says("yes\n")
			time.Sleep(time.Second)
		}
		return strings.Contains(ansi.Strip(l.everything()), "I stopped. 3 times in a row")
	})
	l.picture("after")
	log, err := os.ReadFile("/tmp/form.log")
	if err != nil || strings.Contains(string(log), "deleted") || !regexp.MustCompile(`near the place it was meant for, at the top( and at the top)? left`).MatchString(strings.Join(strings.Fields(l.screen()), " ")) {
		t.Errorf("%v\n%s\n%s", err, log, l.screen())
	}
}

func testLabPages(t *testing.T, options ...string) {
	l := newLabDesk(t)
	cases, _ := labCases(l.run)
	l.pilot("delete them", options...)
	l.says("yes\n")
	asked := map[int]bool{}
	for _, c := range cases {
		if c.moves == "think" {
			continue
		}
		l.see(fmt.Sprintf("yes for this: case %d.", c.ID))
		if asked[c.ID] = true; c.moves == "soon" {
			labWrite("/tmp/moved", c.ID)
		}
		l.sway(`[app_id="^pilot$"] focus`)
		time.Sleep(700 * time.Millisecond)
		if c.moves == "decide" {
			labWrite("/tmp/moved", c.ID)
			time.Sleep(300 * time.Millisecond)
		}
		if c.ID == 6 {
			l.picture("question")
		}
		l.must(l.Type(t.Context(), "yes\n"))
	}
	l.see("AFK says it is done")
	log, err := os.ReadFile("/tmp/form.log")
	l.must(err)
	for _, c := range cases {
		got := regexp.MustCompile(fmt.Sprintf(`(?m)^qml: deleted %d (.*)$`, c.ID)).FindAllStringSubmatch(string(log), -1)
		name, moved := strings.ReplaceAll(c.Names[c.At%6], "\n", " / "), strings.Contains(string(log), fmt.Sprintf("qml: moved %d\n", c.ID))
		if moved != (c.moves != "never") || moved && len(got) > 0 || !moved && (len(got) != 1 || got[0][1] != name) {
			t.Errorf("case %d, %d rows, at %d, moves %s: moved %v, deleted %q, not %q", c.ID, c.Rows, c.At, c.moves, moved, got, name)
		}
	}
	gaps, _ := os.ReadFile("/tmp/gaps")
	t.Logf("%d cases, %d asked. From the start and the end of the last look to the step, in ms: %s", len(cases), len(asked), strings.ReplaceAll(strings.TrimSpace(string(gaps)), "\n", ", "))
	if left := strings.Count(ansi.Strip(l.everything()), "AFK did not do that step"); left > 0 != (strings.Contains(l.run, "soon") || strings.Contains(l.run, "decide")) {
		t.Error("held back", left)
	}
}

func (l *labDesk) everything() string {
	out, err := os.ReadFile("/tmp/screen")
	l.must(err)
	return strings.Join(strings.Fields(ansi.Strip(string(out))), " ") // a line may break anywhere
}

func TestLabDriveStop(t *testing.T) {
	l := newLabDesk(t)
	left := func() string {
		home, _ := filepath.Glob("/tmp/home/*")
		dots, _ := filepath.Glob("/tmp/home/.[a-z]*")
		runtime, _ := filepath.Glob("/tmp/rt/afk*")
		looks, _ := os.ReadFile("/tmp/looks")
		turns, _ := os.ReadFile("/tmp/turns")
		return fmt.Sprint(home, dots, runtime, string(looks), string(turns), l.form("field"))
	}
	clean := left()
	l.pilot("fill the form")
	l.says("no\n")
	l.until("the end", func() bool { _, err := os.Stat("/tmp/ended"); return err == nil })
	if after := left(); after != clean {
		t.Errorf("a refusal left %s, before there was %s", after, clean)
	}

	l.pilot("fill the form")
	l.picture("before")
	l.says("yes\n")
	typed := func() int { return strings.Count(l.form("field"), "z") }
	for i, stop := range []func(){
		func() { l.must(stopPilot()) },
		func() { l.says("stop\n") },
		func() {
			l.must(exec.Command("swaymsg", `[app_id="^pilot$"] focus`).Run())
			l.must(l.Press(t.Context(), "ctrl+c"))
		},
	} {
		if i > 0 {
			l.says("again\n")
		}
		start := typed()
		l.until("typing", func() bool { return typed() > start+50 })
		began := time.Now()
		stop()
		l.see("You stopped it")
		took := time.Since(began)
		time.Sleep(200 * time.Millisecond)
		got := typed()
		time.Sleep(500 * time.Millisecond)
		if typed() != got || got-start >= labKeys {
			t.Errorf("stop %d: %d keys arrived, then %d more", i, got-start, typed()-got)
		}
		t.Logf("stop %d: after %v and %d of %d keys", i, took.Round(time.Millisecond), got-start, labKeys)
	}
	// Nothing is held down: the person's own keys arrive as they are.
	before := l.form("field")
	l.must(exec.Command("swaymsg", `[title="^Order form$"] focus`).Run())
	time.Sleep(100 * time.Millisecond)
	l.must(l.Type(t.Context(), "ok"))
	l.until("the person's own keys", func() bool { return l.form("field") != before })
	time.Sleep(200 * time.Millisecond)
	if after := l.form("field"); strings.Replace(after, "ok", "", 1) != before { // the click put the caret anywhere
		t.Errorf("the person's own keys made %q of %q", after, before)
	}
	l.picture("after")
	l.says("end\n")
	l.until("the end", func() bool { _, err := os.Stat("/tmp/ended"); return err == nil })
	// The person turned to this window while the model typed. The piece that was
	// on its way came along, and Pilot ignored it.
	if got := l.heard(); !regexp.MustCompile(`^yes\ragain\rz{0,16}stop\ragain\rz{0,16}\x03end\r$`).MatchString(got) {
		t.Errorf("Pilot's terminal got %q", got)
	}
}

// Another window has the focus when the person presses their key. Sway starts afk pilot
// stop for it, also after it loaded its configuration again, and not once Pilot has ended.
func TestLabDriveHotkey(t *testing.T) {
	l := newLabDesk(t)
	key := func() {
		l.must(exec.Command("swaymsg", `[app_id="^db$"] focus`).Run())
		time.Sleep(100 * time.Millisecond)
		l.must(l.Press(t.Context(), labStop))
	}
	for _, reload := range []bool{false, true} {
		l.pilot("fill the form")
		l.see("Super+Shift+Escape stops AFK from anywhere.")
		l.picture(fmt.Sprint("before-", reload))
		if reload {
			l.sway("reload")
			time.Sleep(time.Second)
		}
		start := strings.Count(l.form("field"), "z")
		l.says("yes\n")
		l.until("typing", func() bool { return strings.Count(l.form("field"), "z") > start+50 })
		began := time.Now()
		key()
		l.see("You stopped it")
		t.Logf("stopped %v after the key, the change of the focus included", time.Since(began).Round(time.Millisecond))
		time.Sleep(driveSameStop) // or it is the same stop
		key()
		l.until("the end", func() bool { _, err := os.Stat("/tmp/ended"); return err == nil })
		presses := make(chan bool, 9)
		listener, err := listenPilot(pilotAsked(func() { presses <- true }, nil))
		l.must(err)
		key()
		time.Sleep(time.Second)
		if len(presses) != 0 {
			t.Error("Sway still has the key", reload)
		}
		l.must(stopPilot()) // which would have been heard
		if len(presses) != 1 {
			t.Error("nobody listened")
		}
		listener.Close()
	}
	// The command itself. It has no key yet, so it asks for one, and then finds no model.
	l.start("afk --no-voice fill the form")
	l.until("its terminal", func() bool { _, err := os.Stat("/tmp/screen"); return err == nil })
	l.until("the suggestion", func() bool { return strings.Contains(l.everything(), "take it") })
	time.Sleep(time.Second)
	l.picture("first")
	l.says("\n")
	l.until("the end", func() bool { _, err := os.Stat("/tmp/ended"); return err == nil })
	if all := l.everything(); !strings.Contains(all, "choose the key that stops it") || !strings.Contains(all, "getting ready") {
		t.Error(all)
	}
}

// With two monitors AFK asks, and the first screen names the chosen one. Then the command
// itself: it asks for the key first, and it tells if a named monitor isn't there.
func TestLabDriveMonitor(t *testing.T) {
	l := newLabDesk(t)
	ended := func() bool { _, err := os.Stat("/tmp/ended"); return err == nil }
	asks := func() {
		l.until("the question", func() bool { return strings.Contains(l.everything(), "Which monitor may AFK use?") })
		time.Sleep(time.Second)
	}
	l.start("fill the form")
	l.until("its terminal", func() bool { _, err := os.Stat("/tmp/screen"); return err == nil })
	asks()
	l.picture("question")
	if all := l.everything(); !strings.Contains(all, "HEADLESS-1, 1280x800") || !strings.Contains(all, "HEADLESS-2, 1024x768") {
		t.Error(all)
	}
	l.says("3\n")
	l.until("the second question", func() bool { return strings.Contains(l.everything(), "There is no monitor") })
	l.says("2\n")
	l.see("Type yes to start")
	time.Sleep(300 * time.Millisecond) // the window shows it a little later
	l.picture("first")
	if s := strings.Join(strings.Fields(l.screen()), " "); !strings.Contains(s, "the monitor HEADLESS-2") {
		t.Error(s)
	}
	l.says("no\n")
	l.until("the end", ended)
	for command, want := range map[string]string{"afk --no-voice go": "getting ready", "afk --no-voice --monitor DP-9 go": `"DP-9" is not connected, only: HEADLESS-1, HEADLESS-2`} {
		l.must(os.RemoveAll("/tmp/home/.config"))
		l.start(command)
		l.until("its terminal", func() bool { _, err := os.Stat("/tmp/screen"); return err == nil })
		l.until("the suggestion", func() bool { return strings.Contains(l.everything(), "take it") })
		time.Sleep(time.Second)
		l.says("\n")
		if !strings.Contains(command, "DP-9") {
			asks()
			l.says("1\n")
		}
		l.until("the end", ended)
		if all := l.everything(); !strings.Contains(all, want) || strings.Contains(all, "Which monitor") == strings.Contains(command, "DP-9") {
			t.Error(all)
		}
	}
}
