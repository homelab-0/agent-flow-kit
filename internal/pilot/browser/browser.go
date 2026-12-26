// Package browser runs Pilot's own Chromium on Linux: one page in a new profile, in
// a window that is kept from taking the focus. Its actions search, open a result,
// read and scroll. The address rules cover the search page, its results and the
// pages they lead to.
package browser

import "errors"

// Config selects the search page. An empty SearchURL means Google. The only
// other accepted value is a loopback http URL, for isolated fixtures.
type Config struct{ SearchURL string }

// Result is one organic result, in the order shown on the page.
type Result struct{ Title, URL string }

// Callers must not silently retry a browser action after any of these errors.
var (
	// ErrHandoff: sign-in, consent, a challenge or a covered control needs the
	// person. It permits nothing, and does not prove that there is a challenge.
	// Only one that was read from the page pauses Pilot. The person can look at
	// that page, but its links and forms load no other document. Until an action
	// takes over, every other one fails like this.
	ErrHandoff = errors.New("the browser page needs you")
	// ErrStale: the page or its results changed since they were read.
	ErrStale = errors.New("the browser page changed")
	// ErrAmbiguous: there is no single clear target.
	ErrAmbiguous = errors.New("the browser target is not clear")
	// ErrBlocked: the destination or its behavior is outside Pilot's scope.
	ErrBlocked = errors.New("the browser destination is not allowed")
	// ErrUnverified: the expected result was not observed. Input may have
	// reached the page.
	ErrUnverified = errors.New("the browser result could not be verified")
	// ErrHidden: the window is not visible, so nothing was done.
	ErrHidden = errors.New("the Pilot browser window is not visible")
	// ErrEnd: the page cannot scroll further in that direction.
	ErrEnd = errors.New("the page is already at the end")
	// ErrClosed: the browser is gone. Launch a new one.
	ErrClosed = errors.New("the Pilot browser is closed")
)
