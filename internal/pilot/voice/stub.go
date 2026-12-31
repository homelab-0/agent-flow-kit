//go:build !linux && !windows

package voice

import (
	"context"
	"errors"
)

var errUnsupported = errors.New("AFK can't use the microphone or read aloud on this system yet")

// Input is one microphone. None can be found on this system.
type Input struct{ ID, Name string }

// Recorder cannot be found on this system.
type Recorder struct{}

// Speaker cannot be found on this system.
type Speaker struct{}

func DefaultInput(context.Context) (Input, error)                         { return Input{}, errUnsupported }
func DefaultOutput(context.Context) (string, error)                       { return "", errUnsupported }
func (Input) Listen(context.Context, Transcriber, func(Event)) error      { return errUnsupported }
func (Input) ListenClean(context.Context, Transcriber, func(Event)) error { return errUnsupported }
func FindRecorder() (Recorder, error)                                     { return Recorder{}, errUnsupported }
func (Recorder) Close()                                                   {}
func FindSpeaker() (*Speaker, error)                                      { return nil, errUnsupported }
func (*Speaker) Close()                                                   {}
func (*Speaker) ReadPausable(context.Context, string, func() (bool, <-chan struct{})) error {
	return errUnsupported
}
