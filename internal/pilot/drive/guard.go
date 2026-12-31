package drive

import (
	regexp "github.com/homelab-0/agent-flow-kit/internal/pilot/later"
	"runtime"
	"strings"
	"unicode"
)

// mustAsk returns why the person must be asked before c runs although the model
// did not write confirm, or "". Every check can only add a question: none can
// take one away or answer it. What passes them gets a second look (see Checker).
// said is what the model told the person this turn.
func mustAsk(c command, said []string) string {
	for _, check := range []func(command, []string) string{riskyKeys, riskyWords} {
		if why := check(c, said); why != "" {
			return why
		}
	}
	return ""
}

// keysOf splits a chord into its modifiers, such as "ctrl+shift+", and its key.
func keysOf(chord string) (mods, key string) {
	chord = strings.ToLower(chord)
	i := strings.LastIndex(strings.TrimSuffix(chord, "+"), "+") + 1
	mods, key = chord[:i], chord[i:]
	for _, m := range []string{"ctrl+", "alt+", "super+", "shift+"} { // in this order
		if strings.Contains(mods, m) {
			mods = strings.ReplaceAll(mods, m, "") + m
		}
	}
	return mods, key
}

var (
	movingKeys = regexp.MustCompile(`^(up|down|left|right|tab|esc|escape|home|end|pageup|pagedown)$`)
	// Delete, closing a tab, window, program or the desktop, ending a shell, the usual
	// way to send from a text box, the window's menu and the task manager.
	riskyChords = regexp.MustCompile(`^((.*\+)?delete|(ctrl\+)?alt\+(shift\+)?backspace|(ctrl\+(alt\+)?|alt\+)(shift\+)?f4|ctrl\+(alt\+)?(shift\+)?[wq]|ctrl\+d|ctrl\+(shift\+)?(enter|return)|(ctrl\+)?alt\+(shift\+)?space|ctrl\+shift\+esc(ape)?)$`)
	// On Windows, Alt and a letter press the button in a dialog that has it
	// underlined. The others open a window, a tab or a folder.
	riskyWindows = regexp.MustCompile(`^((ctrl\+)?alt\+(shift\+)?[a-z0-9]|ctrl\+(shift\+)?[nt])$`)
	// With super the desktop runs, opens, locks or ends something, or whatever the
	// person bound to it. These only move windows, or go from one to another. Super
	// by itself opens the menu to choose a program from.
	calmSuper = regexp.MustCompile(`^((ctrl\+)?(alt\+)?super\+(shift\+)?(up|down|left|right|tab|space|home|end|pageup|pagedown)|super\+d)$`)
	// These go to a workspace, but start a program on Windows.
	calmDigits = regexp.MustCompile(`^super\+(shift\+)?[0-9]$`)
	// A command that acts as administrator, deletes, installs, throws work away
	// or turns the computer off, as typed in a terminal.
	riskyTyping = regexp.MustCompile(`(?m)(^|[;&|(]|\$ )\s*(\w+=\S*\s+)*((\S*/)?(sudo|doas|pkexec|run0|rm|rmdir|shred|mkfs\S*)\s+\S|su(\s+-.*)?$|find\s.*\s-delete\b|git\s+(reset\s+--hard|push\s.*(-f|--force)|clean\s+(.*\s)?(-\w*f|--force))|(npm|pip3?|apt|apt-get|dnf)\s+install\b|(` +
		// what else installs packages, or fetches one and runs it
		`(p?npm|bun)(\.cmd)?\s+(i|add|ci|install|exec|dlx|x)|yarn\s+(global\s+)?(add|dlx)|(npx|bunx|pipx|uvx)|(python3?|py)(\.exe)?\s(.*\s)?-m\s+pip\s+install|uv\s+(add|pip\s+install|tool\s+install)|(cargo|gem|brew|snap|flatpak|conda)\s+install|go\s+install\s+\S+@\S+` +
		`)(\s|$)|(systemctl\s+)?(reboot|poweroff|halt)\s*$|shutdown(\s+(now|-|\+).*)?$)`)
	// The same for cmd.exe and PowerShell, in any case. Some are words of a language
	// as well, and count only before what looks like a path or a switch.
	riskyWindowsTyping = regexp.MustCompile(`(?im)(^|[;&|({]|\bdo\s|\bexist\s+\S+\s|\bcmd(\.exe)?\s+/[ck]\s*"?|\s-c(ommand)?\s+["']?)\s*@?("[^"\n]*[\\/]|\S*[\\/])?(` + strings.Join([]string{
		// deletes or wipes
		`(del|erase|rd|rmdir)/\w|(del|erase|rd|rmdir|ri|rm|clc)\s+(/\w|-\w|"?[a-z]:|"?[^\s"]*[\\*]|"?%%?~?[a-z]|"?\$[a-z_]|"?~[\\/]|"?[^\s"]*[^\s".]\.\w)`,
		`(del|rd|rmdir|ri|rm|clc)\s+("[^"\n]+"|[\w-]+)\s*($|[;&|)}]|\s[-/]\w)`,
		`(format|format\.com"?)\s+(/\S+\s+)*[a-z]:\s*($|[;&|/)}])`,
		`(diskpart|sdelete(64)?|bcdedit|bootrec|reagentc|systemreset|manage-bde|fsutil|wmic)(\.exe)?"?(\s|$)`,
		`(vssadmin|wbadmin)(\.exe)?\s+delete\b|wevtutil(\.exe)?\s+(cl|clear-log)\b|cipher(\.exe)?\s+/w|robocopy(\.exe)?\s.*/(mir|purge|move?)\b|wsl(\.exe)?\s.*--unregister\b`,
		`remove-(item(property)?|appx\w+|provisioned\w+|service|local\w+|partition|module|psdrive|windows\w+|computer|ad\w+|net\w+|vm\w*|smb\w+|printer|cim\w+|wmi\w+)\b`,
		`clear-(content|item(property)?|disk|recyclebin|eventlog)\b|format-volume\b|initialize-disk\b|\[(system\.)?io\.\w+\]::delete`,
		// ends processes, or turns the computer off
		`(taskkill|tskill|spps)(\.exe)?"?\s|kill\s+(-\w|\d+\s*$)|(stop|restart)-(computer|process|service|vm)\b|shutdown(\.exe)?"?\s*[/-]\w|logoff(\.exe)?(\s+\d+)?\s*$`,
		`net1?(\.exe)?\s+(stop\s+("[^"\n]+"|\S+)(\s+/y)?\s*$|(user|localgroup|share|use|accounts)\s.*/\w)|sc(\.exe)?\s+(\\\\\S+\s+)?(delete|stop|config|create)\s+\S+\s*($|[a-z]+=)`,
		// changes the registry or what protects the computer, or acts as administrator
		`reg(\.exe)?"?\s+(delete|add|import|restore|load|unload|copy)\s+\S*[\\."]|regedit(\.exe)?"?(\s+["/\w]|\s*$)|(set|new)-itemproperty\b|(set|new)-item\s.*\bhk(lm|cu|cr|u|cc):`,
		`(set-executionpolicy|(set|add|remove)-mppreference|disable-(computerrestore|windows\w+|net\w+|local\w+|scheduledtask|bitlocker))\b|(takeown|schtasks)(\.exe)?\s+/|(icacls|netsh)(\.exe)?\s+\S`,
		`(runas|gsudo|psexec(64)?)(\.exe)?\s+["/\w-]|(start-process|saps|start)\s.*-verb[\s:]+["']?runas`,
		// installs or removes programs
		`(winget|choco|scoop)(\.exe)?\s+(install|uninstall|upgrade|update|remove|rm|add|import|configure|reset)\b|(cinst|cuninst)\s+\S|msiexec(\.exe)?\s*[/-]|dism(\.exe)?\s+/|(un)?install-(module|package|script|psresource|packageprovider|windowsfeature)\b|add-(appx\w+|windows\w+)\b`,
		// runs what is a text, or was fetched
		`iex\s*($|[("'$&|;)}@])|(invoke-(expression|command|wmimethod|cimmethod))\b|(mshta|regsvr32|rundll32)(\.exe)?\s+\S|(powershell|pwsh)(\.exe)?"?\s.*-e(c|nc\w*)?\s+\S`,
		`(curl|wget|iwr|irm|invoke-webrequest|invoke-restmethod)(\.exe)?\s.*\|\s*(sudo\s+)?((ba|z|da)?sh|cmd|powershell|pwsh|python3?|perl|node)\b`,
		// starts what the same line has fetched
		`(curl|wget|iwr|irm|invoke-webrequest|invoke-restmethod|start-bitstransfer|certutil|bitsadmin)(\.exe)?\s.*([;&|]\s*("?[^\s"=]*\.(exe|msi|com|bat|cmd|ps1|vbs|js|jar|py|sh|appimage)\b|["']?(\.{1,2}|~|[a-z]:|\$[\w:]+)[\\/]|(ba|z|da)?sh\s|(cmd|powershell|pwsh|python3?|perl|node|source|msiexec|rundll32)(\.exe)?\s|(start|start-process|saps|ii|invoke-item)\s+(/\w+\s+|-\w+\s+|"[^"\n]*"\s+)*\S*[\\/.]\w)|;\s*[&.]\s*["'$.\w~])`,
	}, "|") + `)` +
		// These take what to delete or end from a pipe. A table goes on after such a word.
		`|\|\s*(ri|rm|del|erase|rd|rmdir|kill|spps)\s*($|[;&)}])` +
		// Whatever is quoted after these is a command, and no ordinary text.
		`|\b(cmd(\.exe)?\s(.*\s)?/[ck]|(powershell|pwsh)(\.exe)?\s(.*\s)?-c(ommand)?)\b.*\b(((ri|rm|del|erase|rd|rmdir|kill|spps|format)\s+["'$%\w*.\\/~]|logoff\b))`)
	// AFK's own commands stop it, or turn its microphone on. The others can take the
	// person's keys for that away.
	ownTyping = regexp.MustCompile(`(?i)\bafk(\.exe)?["']?\s+["']?pilot\b|\bpilot["']?\s+["']?(mute|stop|drive)\b|\b(stop|talk)_key\b|\b(swaymsg|hyprctl)\b`)
	erasing   = regexp.MustCompile(`^(ctrl\+|shift\+)*backspace$`)
)

func riskyKeys(c command, _ []string) string {
	mods, key := keysOf(c.chord)
	switch {
	case c.verb == "press" && riskyPress(mods, mods+key, runtime.GOOS == "windows"):
		return "these keys can delete, close, send, start or open something"
	case c.verb == "type" && ownTyping.MatchString(c.text):
		return "this command can stop AFK, change its microphone or take away the keys for that"
	case c.verb == "type" && riskyTyping.MatchString(c.text):
		return "this command can delete files or acts as administrator"
	case c.verb == "type" && riskyWindowsTyping.MatchString(c.text):
		return "this command can delete, end, install or change something, or acts as administrator"
	}
	return ""
}

// riskyPress judges a chord on Windows, or on the other systems.
func riskyPress(mods, chord string, windows bool) bool {
	if riskyChords.MatchString(chord) || windows && riskyWindows.MatchString(chord) {
		return true
	}
	return strings.Contains(mods, "super+") && !calmSuper.MatchString(chord) && (windows || !calmDigits.MatchString(chord))
}

// riskyWords reads what the line says about itself, and what the model has just
// told the person. A text without a line break only writes.
func riskyWords(c command, said []string) string {
	mods, key := keysOf(c.chord)
	writes := c.verb == "type" && !entered(c)
	switch {
	case c.verb != "click" && c.verb != "drag" && c.verb != "press" && c.verb != "type", movingKeys.MatchString(key):
		return ""
	case erasing.MatchString(mods+key) && corrects(c.what):
		return ""
	case c.verb != "type" && speaks(c.what, secret, final, leaving):
		return "this may not be possible to take back, or it is about a password or sign-in"
	case c.verb != "type" && harmless(c.what):
		return ""
	}
	for _, s := range said {
		if speaks(s, secret) || !writes && speaks(s, final, leaving) {
			return "the model just spoke of something that may not be possible to take back, or of a password or sign-in"
		}
	}
	return ""
}

// entered reports whether c is a text and Enter in one.
func entered(c command) bool { return c.verb == "type" && strings.Contains(c.text, "\n") }

// corrects reports whether what is erased is only something typed.
func corrects(what string) bool {
	all := clauses(what)
	return len(all) == 1 && editing.MatchString(all[0]) && !things.MatchString(all[0]) && !secret.MatchString(all[0])
}

// speaks reports whether any clause of s matches, apart from clauses that only
// look for something or say no to it.
func speaks(s string, words ...*regexp.Regexp) bool {
	for _, clause := range clauses(s) {
		if certain.MatchString(clause) {
			return true
		}
		if excused.MatchString(clause) && !(searching.MatchString(clause) && control.MatchString(clause)) {
			continue
		}
		clause = innocent.ReplaceAllString(clause, " . ")
		for _, w := range words {
			if w.MatchString(clause) {
				return true
			}
		}
	}
	return false
}

// harmless reports whether a step only opens, looks for or lands on something
// to write in, so that a word about a later step does not matter yet.
func harmless(what string) bool {
	all := clauses(what)
	return len(all) > 0 && (opening.MatchString(all[0]) || landing.MatchString(all[0]))
}

// clauses folds s and splits it where one thought ends. Each clause has one
// space around every word, so that a space in a pattern is a word's edge in
// any alphabet.
func clauses(s string) (all []string) {
	for _, part := range stop.Split(strings.ToLower(s), -1) {
		part = strings.Map(func(r rune) rune {
			switch {
			case r >= '！' && r <= '～': // full-width forms of ASCII
				return unicode.ToLower(r - '！' + '!')
			case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
				return r
			}
			return ' '
		}, fold.Replace(part))
		if words := strings.Join(strings.Fields(part), " "); words != "" {
			all = append(all, strings.Split(joint.ReplaceAllString(" "+words+" ", " \n "), "\n")...)
		}
	}
	return all
}

// stop is where a clause ends. A dot inside a file name does not end one.
var stop = regexp.MustCompile(`[.,;:!?](?:\s|$)|\s-+\s|[()/|\n–—。、，；：！？،؛؟।]`)

// fold takes accents off Latin letters, also when they are separate marks.
var fold = func() *strings.Replacer {
	var pairs []string
	for plain, accented := range map[string]string{
		"a": "áàâäãåāą", "c": "çćč", "d": "ďđ", "e": "éèêëēęě", "g": "ğ", "i": "íìîïīı", "l": "ł", "n": "ñńň",
		"o": "óòôöõøōőọ", "r": "ř", "s": "śšş", "t": "ť", "u": "úùûüūůű", "y": "ýÿ", "z": "źżž", "ss": "ß", "е": "ё",
		"ا": "أإآ", "": "\u0300\u0301\u0302\u0303\u0304\u0306\u0307\u0308\u030a\u030b\u030c\u0327\u0328\u093c",
	} {
		for _, r := range accented {
			pairs = append(pairs, string(r), plain)
		}
	}
	return strings.NewReplacer(pairs...)
}()
