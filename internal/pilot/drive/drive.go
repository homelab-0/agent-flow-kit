// Package drive carries out a person's goal on a computer through command
// lines that a model writes. It knows no display system, model or application.
package drive

import "context"

// Frame is one picture of the screen. Action coordinates are its pixels.
type Frame struct {
	PNG           []byte
	Width, Height int
}

// Screen looks at the screen.
type Screen interface {
	Look(ctx context.Context) (Frame, error)
}

// Hands uses the mouse and keyboard, with coordinates from the last Frame's top
// left. An implementation must send no more input once ctx is done.
type Hands interface {
	Move(ctx context.Context, x, y int) error
	Click(ctx context.Context, x, y int, button string, count int) error // left, right, middle
	Drag(ctx context.Context, x1, y1, x2, y2 int) error
	Scroll(ctx context.Context, x, y, dx, dy int) error // wheel notches; positive dy is down
	Type(ctx context.Context, text string) error        // any Unicode, no trailing Enter added
	Press(ctx context.Context, chord string) error      // "ctrl+l", "enter", "super"
	Release() error                                     // lets go of everything; safe even during another call
}

// Front is what Hands also has when the person answers on the desktop that is
// being driven. Their window then takes the focus, and they need time to type.
type Front interface {
	// Floor reports whether the person has the floor. Then nothing is done on
	// the desktop and no time limit runs. again is whether they did anything
	// there since they last finished a line, such as a yes.
	Floor(ctx context.Context) (taken, again bool)
	// Return gives the focus back to the program the person took it from, unless
	// they have the floor.
	Return(ctx context.Context)
	// Invite gives the person's window the focus for a question, if the program
	// that is being driven has it.
	Invite(ctx context.Context)
	// Aim reports whether keys, chord or when that is empty text, would go to
	// a program that the model may type in. If not, it gives that the focus for
	// the next picture, and fails if there is none.
	Aim(ctx context.Context, chord string) (ready bool, err error)
}

// Mind writes command lines for one turn. emit gets each complete line as it
// arrives. Returning ends the turn. Cancelling ctx stops it at once.
// The next call may start while a cancelled one is still returning.
type Mind interface {
	Next(ctx context.Context, t Turn, emit func(line string)) error
}

// Turn is what the model is given.
type Turn struct {
	Goal    string // the person's words, with corrections
	Frame   Frame
	Results []string // what happened to the last turn's lines
}
