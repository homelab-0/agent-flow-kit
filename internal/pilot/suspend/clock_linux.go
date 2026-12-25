package suspend

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

var errInterrupted = errors.New("reading the clocks was interrupted every time")

// System is the computer's own Clock. It needs no permission, and setting the
// date or time does not affect it.
func System() (time.Duration, error) { return read(unix.ClockGettime) }

// read compares CLOCK_BOOTTIME, which includes time asleep, to
// CLOCK_MONOTONIC, which is otherwise the same. If the process was held up in
// between, that would look like sleep, so it tries again a few times.
func read(gettime func(clock int32, ts *unix.Timespec) error) (time.Duration, error) {
	for range 10 {
		var at [3]time.Duration
		for i, clock := range [3]int32{unix.CLOCK_MONOTONIC, unix.CLOCK_BOOTTIME, unix.CLOCK_MONOTONIC} {
			var ts unix.Timespec
			if err := gettime(clock, &ts); err != nil {
				return 0, fmt.Errorf("reading clock %d: %w", clock, err)
			}
			at[i] = time.Duration(ts.Nano())
		}
		if took := at[2] - at[0]; took >= 0 && took <= maxRead {
			return at[1] - at[0], nil
		}
	}
	return 0, errInterrupted
}
