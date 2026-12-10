package main

import (
	"context"
	"os"
	"testing"
)

// The tests make repositories of their own and run git in them. A
// GIT_DIR, GIT_WORK_TREE or GIT_INDEX_FILE in the environment they are
// run from (inside a git hook, say) would send every one of those
// commands, and the ones AFK itself runs, to the caller's repository.
func TestMain(m *testing.M) {
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		os.Unsetenv(k)
	}
	// This machine's GPUs, and what runs on them, don't move a test's
	// routes (TestGPUBusyKeptAndMax reads its own).
	busyRead = func(context.Context) gpuNowView { return gpuNowView{} }
	busyPath = func() string { return "" }
	// A state folder you set for yourself is never written by a test.
	os.Unsetenv("AFK_STATE_DIR")
	// Nor is your config: a test that sets HOME alone would still write
	// the config.toml XDG_CONFIG_HOME or AFK_CONFIG points at. Every
	// test starts from a home of the run's own.
	for _, k := range []string{"AFK_CONFIG", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		os.Unsetenv(k)
	}
	home, err := os.MkdirTemp("", "afk-test-home-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	os.Setenv("USERPROFILE", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
