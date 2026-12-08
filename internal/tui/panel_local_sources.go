package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/homelab-0/agent-flow-kit/internal/localsources"
)

// The Local tab's Sources view: where the Models view's list comes from,
// each source turned on or off here, and the Hugging Face token.

func (p *Panel) sources() []localsources.Source {
	if m := p.data.models; m != nil && m.View != nil {
		return m.View.Sources
	}
	return nil
}

func (p *Panel) sourcesKey(k string) tea.Cmd {
	rows := p.sources()
	switch k {
	case "a":
		p.ask = &panelAsk{tab: TabLocal, label: "Add a catalog", verb: "add",
			hint: "An id and where it is, such as: mine https://example.org/catalog.json  (or a file's path). It has to be in the Local AI registry's catalog format.",
			done: func(text string) tea.Cmd {
				// The id, then where it is: a file's path may have spaces.
				id, where, _ := strings.Cut(strings.TrimSpace(text), " ")
				if where = strings.TrimSpace(where); id == "" || where == "" {
					p.notice = "Give an id and an https address or a file, with a space between"
					return nil
				}
				return p.run("local", "sources", "add", id, where)
			}}
		return nil
	case "t":
		// The token is typed into the terminal without echo, and kept in
		// AFK's secret store.
		return p.run("local", "sources", "token")
	case "T":
		return p.run("local", "sources", "token", "--clear")
	case "u":
		return p.catalogUpdate()
	}
	if len(rows) == 0 {
		return nil
	}
	s := rows[min(p.sel[TabLocal], len(rows)-1)]
	switch k {
	case "enter", "space":
		val := s.SetOn
		if s.On {
			val = s.SetOff
		}
		return p.configSave(s.Setting, val)
	case "x":
		if s.Builtin {
			p.notice = s.Name + " is built in; ↵ turns it off"
			return nil
		}
		if p.xArmed != "source:"+s.ID {
			p.xArmed = "source:" + s.ID
			p.notice = "press x again to remove " + s.Name + " and the copy AFK keeps of it"
			if s.File != "" {
				p.notice = "press x again to remove " + s.Name + " from the sources; its file stays"
			}
			return nil
		}
		p.xArmed = ""
		return p.run("local", "sources", "rm", s.ID)
	}
	return nil
}

func (p *Panel) sourcesLines(w int) ([]line, line) {
	t := p.theme
	out := []line{t.subtabs(localViews, localSourcesView), nil}
	keys := line{sg(t.Key, "↑↓"), sg(t.Dim, " move  "), sg(t.Key, "↵"), sg(t.Dim, " on/off  "), sg(t.Key, "a"), sg(t.Dim, " add  "), sg(t.Key, "x"), sg(t.Dim, " remove  "), sg(t.Key, "t"), sg(t.Dim, " token  "), sg(t.Key, "u"), sg(t.Dim, " read again  ")}
	m := p.data.models
	switch {
	case m == nil:
		return append(out, line{sg(t.Dim, " loading…")}), keys
	case m.Err != "":
		for _, l := range wrap(m.Err, max(w-4, 20)) {
			out = append(out, line{sg(t.Warn, " "+l)})
		}
		return out, keys
	}
	for _, l := range wrap("Where the Models view's list comes from. Nothing is downloaded from a source that is off.", max(w-4, 20)) {
		out = append(out, line{sg(t.Dim, " "+l)})
	}
	out = append(out, nil)
	rows := p.sources()
	sel := min(p.sel[TabLocal], len(rows)-1)
	nameW := 12
	for _, s := range rows {
		nameW = max(nameW, min(ansiWidth(s.Name)+2, 28))
	}
	for i, s := range rows {
		dot, state := t.dot(""), "off"
		if s.On {
			dot, state = t.dot("ok"), "on"
		}
		read := ""
		switch {
		case !s.FetchedAt.IsZero():
			read = "read " + s.FetchedAt.Local().Format("2006-01-02 15:04")
		case s.On && s.Cache != "":
			read = "not read yet"
		}
		row := line{sg(t.Plain, " "), dot, sg(t.Plain, " "+col(s.Name, nameW)), sg(t.Plain, col(state, 5)), sg(t.Dim, read)}
		if i != sel {
			out = append(out, p.selRow(row, i, w))
			continue
		}
		out = append(out, append(p.selRow(row, i, w), scrollAnchor()))
		var d []line
		d = append(d, t.wrapField("what", s.About, w-4)...)
		switch {
		case s.File != "":
			d = append(d, t.wrapField("file", s.File, w-4)...)
		case len(s.URLs) > 0:
			d = append(d, t.wrapField("from", strings.Join(s.URLs, ", "), w-4)...)
		}
		if s.Why != "" {
			d = append(d, t.wrapField("why", s.Why, w-4)...)
		}
		if s.ID == localsources.HuggingFace {
			d = append(d, t.wrapField("token", m.Token, w-4)...)
		}
		d = append(d, t.wrapField("setting", s.Setting, w-4)...)
		for k, l := range d {
			l = append(line{sg(t.Plain, "    ")}, l...)
			if k == len(d)-1 {
				l = append(l, scrollAnchor())
			}
			out = append(out, l)
		}
	}
	out = append(out, nil)
	for _, l := range wrap("The Hugging Face token is optional: it is for gated repos and higher rate limits. t stores it in AFK's secret store (T forgets it); config.toml holds only where it is.", max(w-4, 20)) {
		out = append(out, line{sg(t.Dim, " "+l)})
	}
	return out, keys
}
