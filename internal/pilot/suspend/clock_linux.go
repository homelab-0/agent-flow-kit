package suspend

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// System is the computer's own Clock. It needs no permission, and setting the
// date or time does not affect it.
func System() (time.Duration, error) { return read(unix.ClockGettime) }

// read compares CLOCK_BOOTTIME, which includes time asleep, to
// CLOCK_MONOTONIC, which is otherwise the same.
func read(gettime func(clock int32, ts *unix.Timespec) error) (time.Duration, error) {
	return difference(func(all bool) (time.Duration, error) {
		clock := int32(unix.CLOCK_MONOTONIC)
		if all {
			clock = unix.CLOCK_BOOTTIME
		}
		var ts unix.Timespec
		if err := gettime(clock, &ts); err != nil {
			return 0, fmt.Errorf("reading clock %d: %w", clock, err)
		}
		return time.Duration(ts.Nano()), nil
	})
}
