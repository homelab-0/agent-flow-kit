package companion

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func breaks(n int) string { return strings.Repeat("\n", n) }

// codes is how the second version shows n line breaks.
func codes(n int) string { return strings.Repeat("\\n\n", n) }

// unspaced leaves out all that is not drawn, so only what can be seen is left.
func unspaced(s string) string { return strings.NewReplacer(" ", "", "\n", "").Replace(s) }

// A jump to the end can pass over words between two long runs of line breaks.
func TestWordsBetweenLongRunsAreAlsoShownAsStored(t *testing.T) {
	in := "Delete a" + breaks(900) + "and b" + breaks(900) + "Thanks"
	stored(t, in, "Delete a"+codes(900)+"and b"+codes(900)+"Thanks")

	w := connect(t)
	_, m := w.deliver(t, View{ApprovalID: 1, Approval: in})
	if !m.Whole || m.View.Approval != in {
		t.Errorf("whole %v, %d characters", m.Whole, len(m.View.Approval))
	}
	for i, line := range strings.Split(m.Order, "\n") {
		if strings.TrimSpace(line) == "" {
			t.Fatalf("line %d of the second version is blank", i+1)
		}
	}
	w.press(t, "allow 1,allow 1", "allow 1")

	// One more line break is another question.
	w.deliver(t, View{ApprovalID: 2, Approval: in})
	if _, m = w.deliver(t, View{ApprovalID: 2, Approval: strings.Replace(in, "and b", "\nand b", 1)}); m.Whole {
		t.Error("the changed text can be allowed")
	}
	w.press(t, "allow 2,decline 2", "decline 2")
}

func TestRunsOfLineBreaksAreAlsoShownAsStored(t *testing.T) {
	for _, n := range []int{2, 3, 4, 40, 900, 1900, maxAsk - 2} {
		stored(t, "a"+breaks(n)+"b", "a"+codes(n)+"b")
	}
	for _, n := range []int{1, 2, 3, 900, maxAsk - 1} {
		stored(t, "a"+breaks(n), "a"+codes(n))
		stored(t, breaks(n)+"a", codes(n)+"a")
	}
	for in, want := range map[string]string{
		"a\nb\n\nc":           "a\\n\nb" + codes(2) + "c", // the single one gets its code too
		"a\n\nb\nc":           "a" + codes(2) + "b\\n\nc",
		"\na\n\n\nb\n\n":      codes(1) + "a" + codes(3) + "b" + codes(2),
		"a b\n\nc  d":         "a b" + codes(2) + `c\x20\x20d`,
		"a \n\n b":            `a\x20` + codes(2) + `\x20b`,
		"\u05d0\n\n1":         `\u05d0` + codes(2) + "1",
		"caf\u00e9\n\n\"b\"":  `caf\u00e9` + codes(2) + `"b"`,
		"a\t\n\n\u200bb":      `a\t` + codes(2) + `\u200bb`,
		"a\r\n\nb":            `a\r` + codes(2) + "b",
		`a\n` + "\n\n" + `\n`: `a\\n` + codes(2) + `\\n`,
		`a\` + "\n\n" + `nb`:  `a\\` + codes(2) + "nb",
	} {
		stored(t, in, want)
	}

	// Each of these breaks is next to something that can be seen.
	for _, in := range []string{"a\nb", "a\nb\nc", "a b\nc d", strings.Repeat("a\n", maxAsk/2-1) + "ab",
		"a\r\n\r\nb", "a\n\t\nb", `a\n\nb`, `a\n` + "\n" + `\nb`, `a\` + "\nn"} {
		if _, order, whole := drawn(t, in); order != "" || !whole {
			t.Errorf("%.40q also shown as %.40q (whole %v)", in, order, whole)
		}
	}
}

// No two of these texts can be drawn alike, wherever their lines wrap.
func TestStoredOrderShowsHowManyLineBreaks(t *testing.T) {
	seen := map[string]string{}
	try := func(name, in string) {
		_, order, whole := drawn(t, in)
		if order == "" || !whole {
			t.Errorf("%s: %d characters stored, whole %v", name, len(order), whole)
			return
		}
		picture := unspaced(order)
		if other, ok := seen[picture]; ok {
			t.Errorf("%s and %s can look the same", other, name)
		}
		seen[picture] = name
	}
	runs := []int{0, 1, 2, 3, 899, 900, 901}
	for _, i := range runs {
		for _, j := range runs {
			if max(i, j) < 2 {
				continue
			}
			try(fmt.Sprintf("%d and %d breaks", i, j), "a"+breaks(i)+"b"+breaks(j)+"c")
		}
		if i > 1 {
			for _, j := range []int{1, 2, 3, 300} { // each takes 3 characters
				try(fmt.Sprintf("%d breaks and %d typed codes", i, j), "a"+breaks(i)+"b"+strings.Repeat(`\n`, j)+"c")
				try(fmt.Sprintf("%d typed codes and %d breaks", j, i), "a"+strings.Repeat(`\n`, j)+"b"+breaks(i)+"c")
			}
		}
		try(fmt.Sprintf("%d breaks, then 2 at the end", i), "a"+breaks(i)+"bc\n\n")
		try(fmt.Sprintf("2 breaks, then %d before the end", i), "\n\na"+breaks(i)+"bc")
	}
}

// The limit counts each line break once, and codes never push out any words.
func TestLineBreaksAtTheLimit(t *testing.T) {
	const cut = `\u2026`
	for _, tc := range []struct {
		name, in, order string
		whole           bool
	}{
		{"inside", "a" + breaks(maxAsk-2) + "b", "a" + codes(maxAsk-2) + "b", true},
		{"inside, too long", "a" + breaks(maxAsk-1) + "b", "a" + codes(maxAsk-1) + cut, false},
		{"two at the limit", strings.Repeat("a", maxAsk-3) + "\n\nb", strings.Repeat("a", maxAsk-3) + codes(2) + "b", true},
		{"two over the limit", strings.Repeat("a", maxAsk-2) + "\n\nb", strings.Repeat("a", maxAsk-2) + codes(2) + cut, false},
		{"at the end", "a" + breaks(maxAsk-1), "a" + codes(maxAsk-1), true},
		{"at the start", breaks(maxAsk-1) + "a", codes(maxAsk-1) + "a", true},
		{"two runs", "a" + breaks(998) + "b" + breaks(999) + "c", "a" + codes(998) + "b" + codes(999) + "c", true},
		{"two runs, too long", "a" + breaks(999) + "b" + breaks(999) + "c", "a" + codes(999) + "b" + codes(999) + cut, false},
		{"doubled backslash, too long", "a" + breaks(maxAsk-3) + `\b`, "a" + codes(maxAsk-3) + `\\` + cut, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := connect(t)
			line, m := w.deliver(t, View{ApprovalID: 1, Approval: tc.in})
			if m.Order != tc.order || m.Whole != tc.whole {
				t.Errorf("whole %v and %d characters stored, want %v and %d", m.Whole, len(m.Order), tc.whole, len(tc.order))
			}
			if tc.whole {
				stored(t, tc.in, tc.order)
				w.press(t, "allow 1", "allow 1")
			} else {
				w.press(t, "allow 1,decline 1", "decline 1")
			}
			// Right-to-left letters take the most room, 15 bytes each.
			empty, err := json.Marshal(message{View: View{}.clean(), Ask: 1})
			if err != nil {
				t.Fatal(err)
			}
			if limit := len(empty) + 15*maxAsk; len(line) > limit {
				t.Errorf("%d bytes, want at most %d", len(line), limit)
			}
		})
	}
}
