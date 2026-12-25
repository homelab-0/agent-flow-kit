package suspend

import (
	"errors"
	"testing"
	"time"
)

func TestWatch(t *testing.T) {
	broken := errors.New("broken clock")
	for _, tc := range []struct {
		name       string
		start, now time.Duration
		fail, err  error
		want       time.Duration
	}{
		{"awake", time.Hour, time.Hour, nil, nil, 0},
		{"slept only before", 8 * time.Hour, 8 * time.Hour, nil, nil, 0},
		{"slept", time.Hour, 9 * time.Hour, nil, nil, 8 * time.Hour},
		{"other origin", -time.Hour, time.Hour, nil, nil, 2 * time.Hour},
		{"inexact reading", time.Hour, time.Hour - maxRead, nil, nil, 0},
		{"backwards", time.Hour, time.Hour - maxRead - 1, nil, errBackwards, 0},
		{"fails", time.Hour, 9 * time.Hour, broken, broken, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reading, fail := tc.start, error(nil)
			w, err := Start(func() (time.Duration, error) { return reading, fail })
			if err != nil {
				t.Fatal(err)
			}
			reading, fail = tc.now, tc.fail
			if got, err := w.Asleep(); got != tc.want || err != tc.err {
				t.Errorf("got %v, %v", got, err)
			}
		})
	}
	if _, err := Start(func() (time.Duration, error) { return 0, broken }); err != broken {
		t.Error("started with a broken clock:", err)
	}
}
