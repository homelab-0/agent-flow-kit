//go:build !linux && !windows

package suspend

import (
	"errors"
	"testing"
)

// Without a clock that counts time asleep, nobody may be told that there was
// none.
func TestSystemUnsupported(t *testing.T) {
	if _, err := System(); !errors.Is(err, errors.ErrUnsupported) {
		t.Error("read a clock:", err)
	}
	if _, err := Start(System); !errors.Is(err, errors.ErrUnsupported) {
		t.Error("started without a clock:", err)
	}
}
