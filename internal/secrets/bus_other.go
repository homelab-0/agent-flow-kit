//go:build darwin || windows

package secrets

import "time"

var errNoBus error

func busReady() error { return nil }

func wait() time.Duration { return Timeout }
