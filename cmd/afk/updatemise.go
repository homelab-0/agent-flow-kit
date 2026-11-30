package main

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// miseApproveOption is the option on a mise npm tool that approves that
// one package for aube's reputation checks: a new package name, few
// weekly downloads, or a name like a popular one. The thresholds stay as
// they are, its dependencies are still checked, and aube's malicious
// package advisory check still runs.
const miseApproveOption = "allow_low_downloads"

// miseApproveCommand is mise use -g for a version with the approval set.
// mise use writes the option on afk's entry in the global config, and a
// later mise use that leaves it out keeps it there.
func miseApproveCommand(version string) []string {
	return []string{"mise", "use", "-g", "npm:" + afkPackage + "[" + miseApproveOption + "=true]@" + version}
}

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// miseRefusal says whether what mise printed is its npm installer
// (aube) refusing to add afk and pointing at the approval, and why it
// refused ("" when mise didn't say).
func miseRefusal(out []byte) (why string, ok bool) {
	s := ansiEscape.ReplaceAllString(string(out), "")
	if !strings.Contains(s, miseApproveOption) {
		return "", false
	}
	if !strings.Contains(s, "refusing to add") {
		return "", true
	}
	// The reason is the rest of the refusal's line, up to mise's help.
	line := s[strings.LastIndex(s, "refusing to add"):]
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = line[:i]
	}
	if i := strings.Index(line, "help:"); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimPrefix(line, "refusing to add "+afkPackage+":")
	return strings.TrimSuffix(strings.TrimSpace(line), "."), true
}

// shellArg quotes an argument for a POSIX shell when it needs it, so a
// command shown to copy (mise's brackets) runs as shown.
func shellArg(a string) string {
	if strings.ContainsAny(a, "[]*? '\"$`\\") {
		return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return a
}

func shellLine(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = shellArg(a)
	}
	return strings.Join(q, " ")
}

// miseRefused handles mise refusing afk as a package that is too new or
// too little used: it says what happened and what approving it changes,
// and with a yes in a terminal approves afk alone and installs again.
// -y doesn't count as that yes: it answers the update, and this is a
// separate choice about mise's supply-chain check.
func miseRefused(ctx context.Context, o hops, why, newest string, yes bool, stdout, stderr io.Writer) int {
	cmd := miseApproveCommand(newest)
	fmt.Fprintf(stderr, "afk update: mise refused to install %s %s. Its npm installer turns away packages that are newly published, little used, or named like a popular one, until you approve them", afkPackage, newest)
	if why != "" {
		fmt.Fprintf(stderr, ". It said: %s", why)
	}
	fmt.Fprintln(stderr, ". Nothing was changed.")
	fmt.Fprintf(stdout, "To approve %s alone, run:\n  %s\n", afkPackage, shellLine(cmd))
	fmt.Fprintf(stdout, "That sets %s = true on afk's entry in your global mise config. Your thresholds stay as they are for every other package, and mise still checks afk's dependencies and its malicious-package advisories. Later afk updates keep the approval.\n", miseApproveOption)
	if yes || !o.isTTY {
		fmt.Fprintln(stdout, "Run it yourself, or run afk update again in a terminal to be asked.")
		return 1
	}
	if !o.confirm("Approve " + afkPackage + " in mise and install it?") {
		fmt.Fprintln(stdout, "Nothing was changed.")
		return 1
	}
	out, code, err := o.run(ctx, cmd)
	if err != nil || code != 0 {
		failed(stderr, cmd, out, code, err)
		return 1
	}
	return miseAfter(ctx, o, out, newest, stdout)
}

// failed reports a package manager command that failed, with the end of
// what it printed, one line per line: the end is where it says why.
func failed(stderr io.Writer, cmd []string, out []byte, code int, err error) {
	fmt.Fprintf(stderr, "afk update: %s failed (exit %d)", shellLine(cmd), code)
	if err != nil {
		fmt.Fprintf(stderr, ": %v", err)
	}
	said := lastLines([]byte(ansiEscape.ReplaceAllString(string(out), "")), 6, 1024)
	if said == "" {
		fmt.Fprintln(stderr, ".")
		return
	}
	fmt.Fprintln(stderr, ". It said:")
	for _, l := range strings.Split(said, "\n") {
		fmt.Fprintln(stderr, "  "+l)
	}
}
