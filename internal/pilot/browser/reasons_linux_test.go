package browser

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// reasonsOf lists the fixed reasons that a caller can find in err.
func reasonsOf(err error) (found []error) {
	for _, reason := range []error{ErrFocus, ErrNoVisibility, ErrFocusRule, ErrNoSandbox, ErrSlow, ErrNoChromium, ErrHidden, ErrClosed, ErrLeftover} {
		if errors.Is(err, reason) {
			found = append(found, reason)
		}
	}
	return found
}

// Launch says which of its fixed reasons it was in the same words as ever. What the desktop
// or the browser writes is never taken for one.
func TestLaunchReasons(t *testing.T) {
	const could = "could not open the Pilot browser: "
	for _, tc := range []struct {
		name, act string
		answer    func(string) []byte
		sway      bool
		text      string
		want      []error
	}{
		{"no visible", "", deskShows(`"mapped":true,"focusHistoryID":1`), false, could + errNoVisibility.Error(), []error{ErrNoVisibility}},
		{"no mapped", "", deskShows(`"visible":true,"focusHistoryID":1`), false, could + errNoVisibility.Error(), []error{ErrNoVisibility}},
		{"neither", "", deskShows(`"title":"private"`), false, could + errNoVisibility.Error(), []error{ErrNoVisibility}},
		{"focus", "", deskShows(`"mapped":true,"visible":true,"focusHistoryID":0`), false, could + "the desktop gave it keyboard focus", []error{ErrFocus}},
		{"rule", "", always("private"), false, could + "the compositor refused the no-focus rule for the Pilot browser", []error{ErrFocusRule}},
		{"sway rule", "", swayAlways(swayBody(`[{"success":false,"error":"private"}]`)), true,
			could + "sway refused the no-focus rule for the Pilot browser", []error{ErrFocusRule}},
		{"sandbox", "sandbox Page.enable", deskShows(unfocused), false,
			could + "the Pilot browser is closed: Chromium's sandbox is unavailable on this system", []error{ErrNoSandbox, ErrClosed}},
		{"other exit", "leave Page.enable", deskShows(unfocused), false, could + "the Pilot browser is closed", []error{ErrClosed}},
		{"same words", "", always(ErrSlow.Error()), false, could + "the compositor refused the no-focus rule for the Pilot browser", []error{ErrFocusRule}},
		{"same words later", "", func(request string) []byte {
			if request == "j/clients" {
				return []byte(ErrNoSandbox.Error())
			}
			return []byte("ok")
		}, false, could + "the compositor gave no usable answer", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			standIn(t, tc.act) // checks that nothing is left
			var stop func() []string
			if tc.sway {
				path, end := desktopPeer(t, tc.answer)
				t.Setenv("SWAYSOCK", path)
				stop = end
			} else {
				stop = hyprlandPeer(t, tc.answer)
			}
			b, err := Launch(t.Context(), Config{})
			refusedLaunch(t, b, err)
			if err == nil || err.Error() != tc.text || !slices.Equal(reasonsOf(err), tc.want) {
				t.Errorf("%v, which is %q", err, reasonsOf(err))
			}
			if got := stop(); !tc.sway {
				undone(t, got)
			}
		})
	}
}

func TestSlowLaunchReason(t *testing.T) {
	standIn(t, "")
	stop := hyprlandPeer(t, deskShows(unfocused))
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*launchTime)
		defer cancel()
		ctx, hold := turn.New(ctx)
		hold.Set(true) // as in TestLaunchTimeLimit
		b, err := Launch(ctx, Config{})
		if refusedLaunch(t, b, err); err != ErrSlow || err.Error() != "the Pilot browser did not open in time" {
			t.Error(err)
		}
	})
	undone(t, stop())
}

// A failed cleanup is reported beside each reason. The end of the caller's context still
// hides the reason, but not that.
func TestLaunchReasonsWithLeftover(t *testing.T) {
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for reason, err := range map[error]error{ErrFocus: errFocus, ErrNoVisibility: errNoVisibility, ErrFocusRule: ErrFocusRule,
		ErrNoSandbox: ErrNoSandbox, ErrSlow: context.DeadlineExceeded} {
		if got := launchError(t.Context(), err, ErrLeftover); !slices.Equal(reasonsOf(got), []error{reason, ErrLeftover}) {
			t.Errorf("%v is %q", got, reasonsOf(got))
		}
		if got := launchError(ended, err, ErrLeftover); !errors.Is(got, context.Canceled) || !slices.Equal(reasonsOf(got), []error{ErrLeftover}) {
			t.Errorf("ended: %v is %q", got, reasonsOf(got))
		}
		if got := launchError(t.Context(), errors.New(reason.Error()), nil); reasonsOf(got) != nil {
			t.Errorf("the words alone: %q", reasonsOf(got))
		}
	}
}
