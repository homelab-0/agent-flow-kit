//go:build !linux && !windows

package suspend

import (
	"errors"
	"fmt"
	"time"
)

// System is not available here yet. It always fails, so nothing that depends
// on it can mistake a night asleep for no time at all.
func System() (time.Duration, error) {
	return 0, fmt.Errorf("measuring time asleep: %w", errors.ErrUnsupported)
}
