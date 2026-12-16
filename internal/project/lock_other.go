//go:build !unix && !windows

package project

import (
	"errors"
	"os"
)

func lockJournal(*os.File) error { return errors.New("project memory requires file locking") }
