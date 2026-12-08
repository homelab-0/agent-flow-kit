package tui

import (
	tea "charm.land/bubbletea/v2"
	"strings"
)

// The Local tab's Engines view: Ollama, llama.cpp and LM Studio on this machine,
// installed or not, how, the build for this GPU, and running or not. Its
// keys run afk local engine in the terminal, which shows what it will do
// and asks before it changes anything.

// LocalEngineRow is one engine on the Local tab, already in words.
type LocalEngineRow struct {
	Name, Display string
	Installed     bool
	Running       bool
	// InstalledText is version and method; Program the path.
	InstalledText string
	Program       string
	Build         string
	Service       string
	Server        string
	API           string
	Models        string
	Embedding     string
	Store         string
	Next          string
	Notes         []string
	// CanStop says AFK started it (its process or its user service), so
	// s stops it; SystemService says the system runs it.
	CanStop       bool
	SystemService bool
	// UserService says the engine takes AFK's user service switch; On
	// whether that service is there.
	UserService   bool
	UserServiceOn bool
	// Checks are AFK's loads of this engine's models, measured on this PC,
	// and Speeds its benches of them (afk local bench).
	Checks []string
	Speeds []string
	// Container is the recipe, for a container AFK started (afk local
	// run): s stops and removes it, and nothing else applies.
	Container string
	// Native says the recipe runs without a container (afk local run
	// --native).
	Native bool
}

func (p *Panel) enginesKey(k string) tea.Cmd {
	rows := p.data.engines
	// Adding an address needs no row: it works on a container's row and
	// with nothing listed too.
	if k == "a" {
		// An engine AFK doesn't know by name: where its server listens.
		p.ask = &panelAsk{tab: TabLocal, label: "Add an engine of your own", verb: "add",
			hint: "The address its server listens on, on this machine, such as http://127.0.0.1:8081. AFK looks there for models from then on.",
			done: func(text string) tea.Cmd {
				if f := strings.Fields(text); len(f) == 1 {
					return p.run("local", "engine", "url", "add", f[0])
				}
				p.notice = "Give one address, such as http://127.0.0.1:8081"
				return nil
			}}
		return nil
	}
	if len(rows) == 0 {
		return nil
	}
	e := rows[min(p.sel[TabLocal], len(rows)-1)]
	if e.Container != "" {
		switch k {
		case "s":
			return p.run("local", "stop", e.Container)
		case "b":
			return p.run("local", "bench", e.Container)
		case "i", "u", "S":
			if e.Native {
				p.notice = e.Container + " is a recipe AFK runs natively; s stops it"
			} else {
				p.notice = e.Container + " is a container AFK started; s stops and removes it"
			}
		}
		return nil
	}
	switch k {
	case "b":
		if !e.Running {
			p.notice = e.Display + " isn't running; s starts it"
			return nil
		}
		// afk local bench lists the engine's models and asks which.
		return p.run("local", "bench", "--engine", e.Name)
	case "i":
		if e.Installed {
			p.notice = e.Display + " is already installed; u updates it"
			return nil
		}
		return p.run("local", "engine", "add", e.Name)
	case "u":
		if !e.Installed {
			p.notice = e.Display + " isn't installed; i installs it"
			return nil
		}
		return p.run("local", "engine", "update", e.Name)
	case "x":
		if !e.Installed {
			p.notice = e.Display + " isn't installed"
			return nil
		}
		return p.run("local", "engine", "remove", e.Name)
	case "s":
		switch {
		case !e.Installed:
			p.notice = e.Display + " isn't installed; i installs it"
			return nil
		case e.Running && !e.CanStop && e.SystemService:
			p.notice = e.Display + " is run by a system service, which AFK leaves alone"
			return nil
		case e.Running && !e.CanStop:
			p.notice = e.Display + " wasn't started by AFK, so AFK leaves it running"
			return nil
		case e.Running:
			return p.run("local", "engine", "stop", e.Name)
		case e.SystemService:
			p.notice = e.Next
			return nil
		}
		return p.run("local", "engine", "start", e.Name)
	case "S":
		if !e.UserService {
			p.notice = e.Display + " brings its own service; AFK writes none for it"
			return nil
		}
		if e.UserServiceOn {
			return p.run("local", "engine", "service", e.Name, "off")
		}
		if !e.Installed {
			p.notice = e.Display + " isn't installed; i installs it"
			return nil
		}
		return p.run("local", "engine", "service", e.Name, "on")
	}
	return nil
}

func (p *Panel) enginesLines(w int) ([]line, line) {
	t := p.theme
	out := []line{t.subtabs(localViews, localEnginesView), nil}
	keys := line{sg(t.Key, "↑↓"), sg(t.Dim, " move  "), sg(t.Key, "i"), sg(t.Dim, " install  "), sg(t.Key, "u"), sg(t.Dim, " update  "),
		sg(t.Key, "s"), sg(t.Dim, " start/stop  "), sg(t.Key, "a"), sg(t.Dim, " add address  "), sg(t.Key, "b"), sg(t.Dim, " bench  "), sg(t.Key, "x"), sg(t.Dim, " remove  "), sg(t.Key, "S"), sg(t.Dim, " service  ")}
	rows := p.data.engines
	if rows == nil {
		return append(out, line{sg(t.Dim, " loading…")}), keys
	}
	sel := min(p.sel[TabLocal], len(rows)-1)
	nameW := 12
	for i, e := range rows {
		st := "bad"
		switch {
		case e.Running:
			st = "ok"
		case e.Installed:
			st = "partly"
		}
		state := "not installed"
		switch {
		case e.Container != "" && !e.Running:
			state = "not running"
		case e.Running:
			state = "running"
		case e.Installed:
			state = "stopped"
		}
		row := line{sg(t.Plain, " "), t.dot(st), sg(t.Plain, " "+col(e.Display, nameW-1)+" "), sg(t.Plain, col(state, 15)), sg(t.Dim, e.InstalledText)}
		if !e.Installed {
			row = line{sg(t.Plain, " "), t.dot(st), sg(t.Plain, " "+col(e.Display, nameW-1)+" "), sg(t.Plain, col(state, 15))}
		}
		if i != sel {
			out = append(out, p.selRow(row, i, w))
			continue
		}
		out = append(out, append(p.selRow(row, i, w), scrollAnchor()))
		d := p.engineDetail(e, w-4)
		for k, l := range d {
			l = append(line{sg(t.Plain, "    ")}, l...)
			if k == len(d)-1 {
				l = append(l, scrollAnchor())
			}
			out = append(out, l)
		}
	}
	out = append(out, nil)
	for _, l := range wrap("i, u, x and S show what they will run and ask first. a adds an engine of your own by its address. A step that needs root runs in this terminal, where sudo asks for your password. AFK starts servers on 127.0.0.1 only, and never starts or stops a system service. Recipes AFK started (afk local run <recipe>, in a container or natively) are listed after the engines; s stops one. b times a model (afk local bench): it generates tokens, so the GPU is busy for a minute or so.", max(w-4, 20)) {
		out = append(out, line{sg(t.Dim, " "+l)})
	}
	return out, keys
}

func (p *Panel) engineDetail(e LocalEngineRow, w int) []line {
	t := p.theme
	var out []line
	add := func(label, v string) {
		if v != "" {
			out = append(out, t.wrapField(label, v, w)...)
		}
	}
	if e.Native {
		add("runs", e.InstalledText)
		add("program", e.Program)
	} else if e.Container != "" {
		add("container", e.InstalledText)
		add("image", e.Program)
	} else {
		add("installed", e.InstalledText)
		add("program", e.Program)
	}
	add("build", e.Build)
	add("service", e.Service)
	add("server", e.Server)
	add("api", e.API)
	add("models", e.Models)
	add("embedding", e.Embedding)
	add("models in", e.Store)
	for _, c := range e.Checks {
		add("checked", c)
	}
	for _, c := range e.Speeds {
		add("speed", c)
	}
	for _, n := range e.Notes {
		add("note", n)
	}
	add("next", e.Next)
	return out
}
