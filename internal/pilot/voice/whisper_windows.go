package voice

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/procgroup"
	"golang.org/x/sys/windows"
)

// ErrNoWhisper means that no folder on PATH has a whisper-cli.exe that can be used.
var ErrNoWhisper = errors.New("whisper-cli.exe not found. Install whisper.cpp yourself and add its folder to Path in Windows")

// NewWhisper checks an installed CLI and a local model. An empty path looks for
// whisper-cli.exe on PATH, and never in the current folder. Until Close, Windows lets
// nobody write to, rename, move or delete either file, nor rename the folders that they
// are in. The DLLs beside the program are the person's to look after, like the
// libraries on Linux. A model that isn't there is fs.ErrNotExist.
func NewWhisper(path, model, lang string) (Whisper, error) {
	if !language.MatchString(lang) {
		return Whisper{}, errLanguage
	}
	paths := []string{path}
	if path == "" {
		paths = nil
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			if filepath.IsAbs(dir) {
				paths = append(paths, filepath.Join(dir, "whisper-cli.exe"))
			}
		}
	}
	w, err := Whisper{language: lang}, ErrNoWhisper
	for _, path := range paths {
		if w.binary, w.Path, err = hold(path); err == nil {
			break
		}
	}
	if err != nil {
		return Whisper{}, ErrNoWhisper
	}
	if w.model, w.Model, err = hold(model); err == nil {
		if w.Model, err = plainPath(w.Model); err == nil {
			return w, nil
		}
		w.model.Close()
	}
	w.binary.Close()
	return Whisper{}, err
}

// hold opens a file that nobody can change or replace until it is closed. The path it
// returns has no links in it, so it goes on leading there.
func hold(path string) (*os.File, string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, "", err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, "", err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	switch err {
	case nil:
	case windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND:
		return nil, "", fs.ErrNotExist
	case windows.ERROR_SHARING_VIOLATION:
		return nil, "", errors.New("another program is still writing to the file " + path)
	default:
		return nil, "", errors.New("Windows does not let AFK read the file " + path)
	}
	f := os.NewFile(uintptr(h), path)
	info, err := f.Stat()
	real := make([]uint16, windows.MAX_LONG_PATH)
	n, unknown := windows.GetFinalPathNameByHandle(h, &real[0], uint32(len(real)), 0)
	if err != nil || unknown != nil || int(n) > len(real) || !info.Mode().IsRegular() || info.Size() == 0 {
		f.Close()
		return nil, "", errors.New("this is no file with something in it: " + path)
	}
	// A folder on another computer comes as UNC\ and could be changed there.
	found, _ := strings.CutPrefix(windows.UTF16ToString(real[:n]), `\\?\`)
	if len(filepath.VolumeName(found)) != 2 {
		f.Close()
		return nil, "", errors.New("this file is not on a drive of this computer: " + path)
	}
	return f, found, nil
}

// plainPath returns a path to the same file that whisper-cli understands. It takes the
// letters of a path for two different alphabets, one after the other, so only those
// that are the same in both work. Most drives have a second, short name for others.
func plainPath(path string) (string, error) {
	ascii := func(s string) bool { return strings.IndexFunc(s, func(r rune) bool { return r > '~' }) < 0 }
	if ascii(path) {
		return path, nil
	}
	short := make([]uint16, windows.MAX_LONG_PATH)
	if name, err := windows.UTF16PtrFromString(path); err == nil {
		if n, err := windows.GetShortPathName(name, &short[0], uint32(len(short))); err == nil && int(n) < len(short) {
			if found := windows.UTF16ToString(short[:n]); found != "" && ascii(found) {
				return found, nil
			}
		}
	}
	return "", errors.New("whisper-cli can't open a model in a folder whose name has letters other than a to z, as in " + path)
}

// Transcribe implements Transcriber. The audio goes through a pipe and never has a
// name on disk.
func (w Whisper) Transcribe(ctx context.Context, a Audio) (string, error) {
	cmd := w.reader()
	cmd.Stdin = bytes.NewReader(a.padded().WAV())
	return transcript(ctx, cmd)
}

// reader is whisper-cli with a WAV file as its standard input. It loads any ggml-*.dll
// of the folder it runs in, so that is its own. AFK's environment stays behind, with
// the API keys, a PATH to look for DLLs on, and GGML_BACKEND_PATH.
func (w Whisper) reader(options ...string) *exec.Cmd {
	cmd := exec.Command(w.Path, w.fromStdin(w.Model, options)...)
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot")}
	cmd.Dir = filepath.Dir(w.Path)
	return cmd
}

func runGroup(ctx context.Context, cmd *exec.Cmd) error {
	err := procgroup.Run(ctx, cmd)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch windows.NTStatus(exit.ExitCode()) {
		case windows.STATUS_DLL_NOT_FOUND, windows.STATUS_ENTRYPOINT_NOT_FOUND, windows.STATUS_INVALID_IMAGE_FORMAT:
			return errIncomplete
		}
	}
	return err
}
