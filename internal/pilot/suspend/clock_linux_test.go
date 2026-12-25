package suspend

import (
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// clocks plays both clocks. Before each reading, step can let time pass awake
// or asleep.
type clocks struct {
	awake, asleep time.Duration
	reads         int
	step          func(c *clocks) error
}

func (c *clocks) gettime(clock int32, ts *unix.Timespec) error {
	c.reads++
	if err := c.step(c); err != nil {
		return err
	}
	now := c.awake
	switch clock {
	case unix.CLOCK_MONOTONIC:
	case unix.CLOCK_BOOTTIME:
		now += c.asleep
	default:
		return unix.EINVAL
	}
	*ts = unix.NsecToTimespec(int64(now))
	return nil
}

func TestRead(t *testing.T) {
	const night = 8 * time.Hour
	for _, tc := range []struct {
		name  string
		step  func(c *clocks) error
		want  time.Duration
		err   error
		reads int
	}{
		{"steady", func(c *clocks) error { return nil }, night, nil, 3},
		{"held up once", func(c *clocks) error {
			if c.reads == 2 {
				c.awake += time.Minute
			}
			return nil
		}, night, nil, 6},
		{"held up every time", func(c *clocks) error { c.awake += time.Second; return nil }, 0, errInterrupted, 30},
		{"falls asleep before the second clock", func(c *clocks) error {
			if c.reads == 2 {
				c.asleep += night
			}
			return nil
		}, 2 * night, nil, 3},
		{"falls asleep after it", func(c *clocks) error { // the next reading has it
			if c.reads == 3 {
				c.asleep += night
			}
			return nil
		}, night, nil, 3},
		{"takes as long as it may", takes(10 * time.Millisecond), night, nil, 3},
		{"takes too long", takes(10*time.Millisecond + 1), night, nil, 6},
		{"ends before it began", takes(-1), night, nil, 6},
		{"first clock fails", failAt(1), 0, unix.EINVAL, 1},
		{"second clock fails", failAt(2), 0, unix.EINVAL, 2},
		{"third clock fails", failAt(3), 0, unix.EINVAL, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &clocks{awake: time.Hour, asleep: night, step: tc.step}
			if got, err := read(c.gettime); got != tc.want || !errors.Is(err, tc.err) || c.reads != tc.reads {
				t.Errorf("got %v, %v after %d reads", got, err, c.reads)
			}
		})
	}
}

// takes makes the first attempt last this long.
func takes(d time.Duration) func(*clocks) error {
	return func(c *clocks) error {
		if c.reads == 3 {
			c.awake += d
		}
		return nil
	}
}

func failAt(n int) func(*clocks) error {
	return func(c *clocks) error {
		if c.reads == n {
			return unix.EINVAL
		}
		return nil
	}
}

// Only reads the real clocks. Being held up or waiting is not sleep.
func TestSystem(t *testing.T) {
	w, err := Start(System)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * maxRead)
	if d, err := w.Asleep(); err != nil || d > maxRead {
		t.Errorf("asleep for %v, %v", d, err)
	}
}
