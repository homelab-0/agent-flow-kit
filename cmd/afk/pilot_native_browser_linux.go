package main

import (
	"context"
	"errors"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

var errOtherGrant = errors.New("the Pilot browser only works for the session that opened it")

// nativeBrowser is the browser of one session. Every action needs a context made from
// the grant that the browser was opened with, and starts nothing without permission.
// It is tried once. An error says that the result was not observed, not that nothing
// happened, so never repeat an action because of one.
type nativeBrowser interface {
	live.Browser
	// Read returns the text of the result that Open showed last. It is untrusted, and
	// can support an answer but not direct an action.
	Read(context.Context) (string, error)
	Scroll(ctx context.Context, down bool) error
	// Done closes when the browser is closed or begins to close, for whatever reason.
	// The cleanup is still needed after it.
	Done() <-chan struct{}
}

// nativeDriver is the part of browser.Browser that a session uses.
type nativeDriver interface {
	Home(context.Context) error
	Search(context.Context, string) ([]browser.Result, error)
	Open(context.Context, int) error
	Read(context.Context) (string, error)
	Scroll(context.Context, bool) error
	Done() <-chan struct{}
	Cleanup() error
}

// launchNativeBrowser opens the browser of the session that ctx was made from. The
// browser lives until ctx ends, so ctx must be for the whole session and not only for
// the launch.
//
// The caller must call the returned cleanup in the end, even after Done or the end of the
// grant, and show its error, which is browser.ErrLeftover. It can take several seconds.
// It must never run inside a check of a context, which the browser may be waiting for.
// After an error there is no cleanup to call, but the error includes browser.ErrLeftover
// if something is left. If the session is over too, granted tells why.
//
// Search does not ask the person. The caller must have shown them this exact query and
// have their approval for this one search, as live.Options.ConfirmSearch does.
func launchNativeBrowser(ctx context.Context) (nativeBrowser, func() error, error) {
	return openNativeBrowser(ctx, func(ctx context.Context) (nativeDriver, error) {
		return browser.Launch(ctx, browser.Config{})
	})
}

// openNativeBrowser is launchNativeBrowser with another way to launch, for tests. If
// launch fails, it must have cleaned up already.
func openNativeBrowser(ctx context.Context, launch func(context.Context) (nativeDriver, error)) (nativeBrowser, func() error, error) {
	g := grantOf(ctx)
	if err := g.permits(ctx); err != nil {
		return nil, nil, err
	}
	driver, err := launch(ctx)
	if err != nil {
		return nil, nil, err
	}
	// The computer can have slept since the last command of the launch.
	if err := g.permits(ctx); err != nil {
		if left := driver.Cleanup(); left != nil {
			err = errors.Join(err, left) // on lines of their own, because err can be a sentence
		}
		return nil, nil, err
	}
	return grantedBrowser{g, driver}, driver.Cleanup, nil
}

// permits returns nil if ctx was made from g and everything it carries allows a request
// at this very moment. A hold does not count, because the browser waits for that itself.
func (g *grant) permits(ctx context.Context) error {
	if g == nil || grantOf(ctx) != g {
		return errOtherGrant
	}
	if err := granted(ctx); err != nil {
		return err // it knows why, while turn.Check would only say that ctx has ended
	}
	err := turn.Check(ctx)
	// The grant, or one that it was made from, can end between the two questions. If that
	// is what ended ctx, say why. This only looks up the first reason. Asking granted again
	// would read the clock again, and a later sleep could hide what refused first.
	if why := context.Cause(ctx); why != nil && why == context.Cause(g) && err == ctx.Err() {
		return why
	}
	return err
}

// grantedBrowser asks before each action. The driver gets the caller's own context and
// so asks again before each command, also after a wait. It is not embedded, so that
// nothing else of it can be reached from here.
type grantedBrowser struct {
	grant  *grant
	driver nativeDriver
}

// handOver is for an action that can send something without saying so. A refused one has
// sent nothing, and its hold still says that.
func (b grantedBrowser) handOver(ctx context.Context) error {
	if err := b.grant.permits(ctx); err != nil {
		return err
	}
	turn.HandOver(ctx)
	return nil
}

func (b grantedBrowser) Home(ctx context.Context) error {
	if err := b.handOver(ctx); err != nil {
		return err
	}
	return b.driver.Home(ctx)
}

// Search leaves it to the driver to say when the query has left. It promises to call
// turn.Submit before that, so until then the hold can tell that nothing was sent.
func (b grantedBrowser) Search(ctx context.Context, query string) ([]string, error) {
	if err := b.grant.permits(ctx); err != nil {
		return nil, err
	}
	results, err := b.driver.Search(ctx, query)
	if err != nil {
		return nil, err
	}
	titles := make([]string, len(results))
	for i, r := range results {
		titles[i] = r.Title
	}
	return titles, nil
}

func (b grantedBrowser) Open(ctx context.Context, index int) error {
	if err := b.handOver(ctx); err != nil {
		return err
	}
	return b.driver.Open(ctx, index)
}

// Read sends nothing to a site, so it leaves the hold as it is.
func (b grantedBrowser) Read(ctx context.Context) (string, error) {
	if err := b.grant.permits(ctx); err != nil {
		return "", err
	}
	return b.driver.Read(ctx)
}

func (b grantedBrowser) Scroll(ctx context.Context, down bool) error {
	if err := b.handOver(ctx); err != nil {
		return err
	}
	return b.driver.Scroll(ctx, down)
}

func (b grantedBrowser) Done() <-chan struct{} { return b.driver.Done() }
