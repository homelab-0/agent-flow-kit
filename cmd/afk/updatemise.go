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
// weekly downloads, or a name like a popular one. Those checks look only
// at the names you add, never at dependencies. The thresholds stay as
// they are for every other package, and aube's malicious-package
// advisory check still runs for afk.
const miseApproveOption = "allow_low_downloads"

// miseApproveCommand is mise use -g for a version with the approval set.
// mise use writes the option on afk's entry in the global config, and a
// later mise use that leaves it out keeps it there.
func miseApproveCommand(version string) []string {
	return []string{"mise", "use", "-g", "npm:" + afkPackage + "[" + miseApproveOption + "=true]@" + version}
}

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// miseRefusal says whether what mise printed is its npm installer
// (aube) refusing to add afk itself for a reputation check that the
// approval covers, and why it refused ("" when it didn't say). The
// refusal has to name afk, and mise's help has to point at the approval
// (allow_low_downloads from embedded aube, --allow-low-downloads from an
// aube CLI): mise also prints the word in warnings of its own, and a
// refusal for any other reason is passed on as it is.
func miseRefusal(out []byte) (why string, ok bool) {
	s := ansiEscape.ReplaceAllString(string(out), "")
	refusal := "refusing to add " + afkPackage + ":"
	i := strings.LastIndex(s, refusal)
	if i < 0 || !strings.Contains(s, miseApproveOption) && !strings.Contains(s, "allow-low-downloads") {
		return "", false
	}
	// The reason is the rest of the refusal's line, up to mise's help.
	line := s[i+len(refusal):]
	if j := strings.IndexAny(line, "\r\n"); j >= 0 {
		line = line[:j]
	}
	if j := strings.Index(line, "help:"); j >= 0 {
		line = line[:j]
	}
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
	fmt.Fprintf(stdout, "That sets %s = true on afk's entry in your global mise config. The approval covers afk's own name only: your thresholds stay as they are for every other package, and aube's malicious-package advisory check still runs for afk. Later afk updates keep the approval.\n", miseApproveOption)
	if !o.isTTY {
		fmt.Fprintln(stdout, "Run it yourself, or run afk update again in a terminal to be asked.")
		return 1
	}
	if yes {
		fmt.Fprintln(stdout, "Run it yourself, or run afk update again without -y to be asked.")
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

// failed reports a package manager command that failed, with what it
// printed, one line per line and without terminal escapes. npm says why
// at the top (npm error code EACCES) and mise at the bottom, so a long
// output keeps its first and last lines.
func failed(stderr io.Writer, cmd []string, out []byte, code int, err error) {
	fmt.Fprintf(stderr, "afk update: %s failed (exit %d)", shellLine(cmd), code)
	if err != nil {
		fmt.Fprintf(stderr, ": %v", err)
	}
	said := headTail(ansiEscape.ReplaceAllString(string(out), ""), 4, 4)
	if len(said) == 0 {
		fmt.Fprintln(stderr, ".")
		return
	}
	fmt.Fprintln(stderr, ". It said:")
	for _, l := range said {
		fmt.Fprintln(stderr, "  "+l)
	}
}

// headTail is the lines of s that have something on them: all of them
// when there are no more than head+tail, else the first head and the
// last tail with "..." between. Each line is cut at 300 bytes.
func headTail(s string, head, tail int) []string {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if len(l) > 300 {
				l = strings.ToValidUTF8(l[:300], "") + "..."
			}
			lines = append(lines, l)
		}
	}
	if len(lines) <= head+tail {
		return lines
	}
	return append(append(lines[:head:head], "..."), lines[len(lines)-tail:]...)
}
