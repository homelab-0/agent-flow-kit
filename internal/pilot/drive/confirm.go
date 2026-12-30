package drive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"slices"
	"strconv"
	"strings"
	"time"
)

// heldStop is how many steps in a row may be held back before the task ends.
const heldStop = 3

// approve asks the person about one action line. It does so only while the
// screen looks like the picture the model chose the step on, and a yes counts
// only while it still does. For that, all that is the front end's own is put
// back as it was in that picture: the question goes away, and the focus is where
// it was. After the comparison the step is the next thing that happens. ok is
// false when the line must not run; err then ends the task.
func (s *Session) approve(epoch context.Context, seen Frame, c command, described, line string, o *outcome) (ok bool, err error) {
	switch {
	case o.acted:
		return false, s.hold(o, c, line, "it came after other steps, and the model had not seen what those did", false)
	case len(c.at) == 0: // a list can move under a key unseen
		return false, s.hold(o, c, line, "the model did not say where it acts", false)
	}
	if s.front != nil && (c.verb == "press" || c.verb == "type") && s.ready(epoch, false) {
		ready, err := s.front.Aim(epoch, c.chord)
		if epoch.Err() != nil {
			return false, nil
		} else if err != nil {
			return false, s.hold(o, c, line, err.Error(), false)
		} else if !ready {
			return false, s.hold(o, c, line, "the program that the keys are for did not have the focus in your picture; it has it now", false)
		}
	}
	if ok, err = s.asChosen(epoch, seen, c, line, o, false); !ok {
		return false, err
	}
	r, answered := s.wait(epoch, s.question(epoch, Confirm, described, line))
	o.answered = o.answered || answered
	if !answered || !r.yes {
		s.refuse(c, described)
		o.note("not approved: %s; do not do it", quoted(described))
		return false, nil
	}
	held := s.held
	ok, err = s.asChosen(epoch, seen, c, line, o, true)
	s.mu.Lock()
	back := epoch.Err() != nil || !ok && err == nil && s.held == held // not held back for the screen
	s.decided = s.decided && back
	s.mu.Unlock()
	if back { // a no after all, in whatever words that comes
		s.refuse(c, described)
	}
	return ok && !back, err
}

// asChosen reports whether the screen still looks like the picture that the
// step was chosen on. If not, the step is held back. After a yes, anything more
// that the person does in Pilot's window drops it too: that may be a second
// thought, and waiting for it would make the comparison old.
func (s *Session) asChosen(epoch context.Context, seen Frame, c command, line string, o *outcome, yes bool) (ok bool, err error) {
	why, again := "", true
	for again && s.ready(epoch, yes) {
		s.report(Looking, "")
		why, err = s.match(epoch, seen, c.at, yes)
		if again = errors.Is(err, errFloor); yes {
			_, more := s.floor(epoch)
			again = again || more
			break
		}
	}
	switch {
	case epoch.Err() != nil: // a correction or Stop, which the next turn is told about
		return false, nil
	case again:
		o.held = true
		s.report(Held, "You went on after your yes, so AFK did not do that step")
		o.note("held back %s: the person said yes and then turned to you again; look at the new picture and choose again", quoted(line))
		return false, nil
	case err != nil:
		return false, err
	case why != "":
		if err = s.hold(o, c, line, why, yes); yes && err == nil {
			_, where, _ := strings.Cut(why+",", ",") // the place, and a comma
			s.report(Held, "Something on the screen changed after you were asked,"+where+" so AFK did not do that step")
		}
		return false, err
	}
	return true, nil
}

// changed says how the screen no longer looks like the picture that a step without
// a question was chosen on, after it had to wait. For keys without a place any change
// counts, but not along the edge: in another field only the caret may be new.
// As after a yes, the mouse may have been moved.
func (s *Session) changed(epoch context.Context, seen Frame, c command) (why string, err error) {
	at, long := c.at, max(seen.Width, seen.Height)
	for y := long/edgePart + rowRadius; len(c.at) == 0 && y < seen.Height; y += long / nearPart {
		at = append(at, image.Pt(0, min(y, seen.Height-long/edgePart-rowRadius)))
	}
	for s.ready(epoch, false) {
		s.report(Looking, "")
		if why, err = s.match(epoch, seen, at, true); !errors.Is(err, errFloor) {
			return why, err
		}
	}
	return "", nil
}

// hold keeps back a step that needs a yes, and tells the model all that it takes
// to be asked about next turn. Too many in a row end the task.
func (s *Session) hold(o *outcome, c command, line, why string, yes bool) error {
	if s.held++; s.held >= heldStop {
		s.report(Say, "I stopped. "+strconv.Itoa(s.held)+" times in a row I held back a step that needs your yes, because it could have landed on something else: "+why+".")
		return fmt.Errorf("%w: %d steps in a row that need a yes were held back because %s", ErrStuck, s.held, why)
	}
	o.held = true
	said := "nobody was asked"
	if yes {
		said = "the person said yes, but it was not run"
		why += ". A question closes an open menu or list. If the step was in one, do it with a key or in another way"
	}
	o.note("held back %s: %s, because %s. %s", quoted(line), said, why, askedAlone(c))
	return nil
}

// askedAlone tells the model how to write c so that the person is asked.
func askedAlone(c command) string {
	how := "It needs the person's yes. Look at the new picture. If the step is still right, let your next turn be only confirm and then this step, with no other action before it."
	if len(c.at) == 0 {
		how += " " + placeRule
	}
	return how
}

// How much may change between two pictures.
//
// Near a target nothing may, over the whole width: a card can have its name well
// above or below the button. For keys the target is where the model says that
// they act. Elsewhere at most maxSpots things may have changed, none larger than
// spotSize and no two within spotGap, as the parts of one text are. That lets two
// clocks with seconds pass. A name of two or three letters passes there too.
//
// Along the top and the bottom edge many desktops have a bar of up to 48 of a
// program's pixels where something always changes. There only what is within
// rowRadius of a target's height counts.
//
// A picture is at most 1600 pixels wide and does not say how large a program's
// own pixels are on it: from 0.6 to 1.25 on monitors from 1280x800 to 3840x2160
// at scale 2. So near is a part of the longer side, at least 160 of a program's
// pixels where the screen is 1280 of them wide, and more on a larger one. The two
// digits of seconds in letters of 16 are 11 to 22 wide, a name of four letters is
// 20 to 40. When the minute turns too the step is held back and asked for again.
// A caret comes back within matchLimit.
const (
	nearPart   = 8
	edgePart   = 26 // of the longer side too, 48 to 98 of a program's pixels
	rowRadius  = 24
	maxSpots   = 2
	spotSize   = 24
	spotGap    = 4 * spotSize
	matchLimit = 1500 * time.Millisecond
	matchLooks = 4
	caretHalf  = 530 * time.Millisecond
)

// match looks until the screen fits ref, for about matchLimit and matchLooks
// times at least. A caret is on for about caretHalf and then off for as long, so
// the next look comes that much later, whatever time a look takes. why is the
// difference if it never did fit. err ends the task.
//
// After a yes the person may have moved the mouse to answer, and what it rested
// on no longer lights up. If two looks don't fit, which is more than a caret, the
// pointer goes back to where AFK had it. Where it is now can't be known.
func (s *Session) match(epoch context.Context, ref Frame, at []image.Point, yes bool) (why string, err error) {
	var a *image.RGBA
	start := time.Now()
	for n := 1; ; n++ {
		began := time.Now()
		now, err := s.observe(epoch, n == 1, Frame{}) // the focus may still be going back
		if epoch.Err() != nil || errors.Is(err, ErrStuck) || errors.Is(err, errFloor) {
			return "", err
		}
		if err == nil && same(ref, now) {
			return "", nil
		}
		why = "the screen could not be seen"
		if err == nil {
			if a == nil {
				a = decode(ref)
			}
			why = "a picture could not be read"
			if b := decode(now); a != nil && b != nil {
				why = moved(a, b, at)
			}
		}
		if why == "" || n >= matchLooks && time.Since(start) >= matchLimit {
			return why, nil
		}
		if p := s.mouse; n == 2 && yes && s.front != nil && p != nil {
			if taken, _ := s.floor(epoch); taken {
				return "", errFloor
			} else if err := s.call(epoch, true, func(ctx context.Context) error { return s.hands.Move(ctx, p.X, p.Y) }); errors.Is(err, ErrStuck) {
				return "", err
			}
		}
		if pause(epoch, (3*caretHalf-time.Since(began)%(2*caretHalf))%(2*caretHalf)) != nil {
			return why, nil
		}
	}
}

// moved says what differs between two pictures and after a comma where, or nothing.
func moved(a, b *image.RGBA, at []image.Point) string {
	var touched bool
	var spots []image.Rectangle
	far := a.Rect != b.Rect || !changes(a, b, func(x, y int) bool {
		near, counts := weigh(b.Rect, at, y)
		if touched = touched || near; near || !counts {
			return true
		}
		one, i := image.Rect(x, y, x+1, y+1), 0
		for i < len(spots) && !one.Overlaps(spots[i].Inset(-spotGap)) {
			i++
		}
		if i == len(spots) {
			spots = append(spots, one)
		}
		spots[i] = spots[i].Union(one)
		return len(spots) <= maxSpots && spots[i].Dx() <= spotSize && spots[i].Dy() <= spotSize
	})
	for i, r := range spots { // two that grew towards each other are one
		for _, q := range spots[:i] {
			far = far || r.Overlaps(q.Inset(-spotGap))
		}
	}
	switch {
	case a.Rect != b.Rect:
		return "something on the screen moved or changed"
	case far:
		return "something on the screen moved or changed, " + places(a, b, at, false)
	case touched:
		return "something changed near the place it was meant for, " + places(a, b, at, true)
	}
	return ""
}

// weigh reports whether a change at height y is near a target, or else counts.
func weigh(screen image.Rectangle, at []image.Point, y int) (near, counts bool) {
	long := max(screen.Dx(), screen.Dy())
	reach, edge := long/nearPart, min(y, screen.Max.Y-1-y) < long/edgePart
	if edge {
		reach = rowRadius
	}
	for _, p := range at {
		if y >= p.Y-reach && y < p.Y+reach {
			return true, true
		}
	}
	return false, !edge
}

// places says where the changes are that moved found. What lies within spotGap is
// one thing, and beside a larger thing the small ones that may change are left out.
func places(a, b *image.RGBA, at []image.Point, nearOnly bool) string {
	var things []image.Rectangle
	var parts [3][3]bool // of the screen, that something changed in
	w, h := b.Rect.Dx(), b.Rect.Dy()
	changes(a, b, func(x, y int) bool {
		if near, counts := weigh(b.Rect, at, y); !counts || nearOnly && !near {
			return true
		}
		parts[3*y/h][3*x/w] = true
		one := image.Rect(x, y, x+1, y+1)
		for i := 0; i < len(things); i++ {
			if one.In(things[i]) {
				return true
			} else if one.Overlaps(things[i].Inset(-spotGap)) {
				one, things, i = one.Union(things[i]), slices.Delete(things, i, i+1), -1
			}
		}
		things = append(things, one)
		return true
	})
	small := func(r image.Rectangle) bool { return r.Dx() <= spotSize && r.Dy() <= spotSize }
	if !nearOnly && slices.ContainsFunc(things, func(r image.Rectangle) bool { return !small(r) }) {
		things = slices.DeleteFunc(things, small)
	}
	var names []string
	for _, r := range things {
		row, col := 3*(r.Min.Y+r.Max.Y)/2/h, 3*(r.Min.X+r.Max.X)/2/w
		if !parts[row][col] || 3*r.Dx() > 2*w && 3*r.Dy() > 2*h { // no one place
			return "in several places"
		}
		names = append(names, [3][3]string{{"at the top left", "at the top", "at the top right"}, {"on the left", "in the middle", "on the right"},
			{"at the bottom left", "at the bottom", "at the bottom right"}}[row][col])
	}
	slices.Sort(names)
	if names = slices.Compact(names); len(names) > 2 {
		return "in several places"
	}
	return strings.Join(names, " and ")
}

// decode returns nil for a picture that cannot be read.
func decode(f Frame) *image.RGBA {
	img, err := png.Decode(bytes.NewReader(f.PNG))
	if err != nil {
		return nil
	}
	flat := image.NewRGBA(img.Bounds())
	draw.Draw(flat, flat.Rect, img, flat.Rect.Min, draw.Src)
	return flat
}

// changes calls each for every pixel that is not the same in a and b, which have
// the same size, until that returns false.
func changes(a, b *image.RGBA, each func(x, y int) bool) bool {
	for y := a.Rect.Min.Y; y < a.Rect.Max.Y; y++ {
		from := a.PixOffset(a.Rect.Min.X, y)
		p, q := a.Pix[from:from+4*a.Rect.Dx()], b.Pix[from:from+4*a.Rect.Dx()]
		if bytes.Equal(p, q) {
			continue
		}
		for i := 0; i < len(p); i += 4 {
			if [4]byte(p[i:]) != [4]byte(q[i:]) && !each(a.Rect.Min.X+i/4, y) {
				return false
			}
		}
	}
	return true
}
