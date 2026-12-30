package computer

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"testing"
	"time"
)

// taken says which of the stand-in's pictures a frame is.
func taken(t *testing.T, f Frame, err error) int {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(f.PNG))
	if err != nil {
		t.Fatal(err)
	}
	_, green, _, _ := img.At(0, 0).RGBA()
	return int(green >> 8)
}

func TestSecondPicture(t *testing.T) {
	ctx, c := openStandIn(t, &standIn{})
	f, err := c.Look(ctx)
	if n := taken(t, f, err); n != 1 {
		t.Error("a quick look took picture", n)
	}
	ctx, c = openStandIn(t, &standIn{slowFirst: true})
	f, err = c.Look(ctx)
	if n := taken(t, f, err); n != 2 {
		t.Error("a slow look returned picture", n)
	}
	ctx, c = openStandIn(t, &standIn{silentFirst: true})
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if _, err := c.Look(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	f, err = c.Look(ctx)
	if n := taken(t, f, err); n != 3 {
		t.Error("the look after a timeout returned picture", n)
	}
}

func TestPictureAfterRelease(t *testing.T) {
	ctx, c := openStandIn(t, &standIn{silentFirst: true})
	stopped := make(chan error)
	go func() {
		_, err := c.Look(ctx)
		stopped <- err
	}()
	time.Sleep(200 * time.Millisecond)
	if err := c.Release(); err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	f, err := c.Look(ctx)
	if n := taken(t, f, err); n != 3 {
		t.Error("the look after a release returned picture", n)
	}
}
