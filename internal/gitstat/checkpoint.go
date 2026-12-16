package gitstat

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// Checkout describes the working folder at a checkpoint. Digests keep
// paths and contents out of the comparison metadata.
type Checkout struct {
	Root  string `json:"root"`
	Head  string `json:"head"`
	Ref   string `json:"ref"`
	Index string `json:"index"`
	Work  string `json:"work"`
}

// Inspect binds a checkpoint to a committed checkout, including changes
// to staged bytes even if the working files end up identical. Never
// follow dirty symlinks or open special files to determine their content.
func Inspect(dir string) (Checkout, error) {
	var s Checkout
	c, cancel := ctx()
	defer cancel()
	root, err := git(c, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return s, errors.New("resume needs a Git checkout")
	}
	s.Root = strings.TrimSuffix(root, "\n")
	if !filepath.IsAbs(s.Root) {
		return s, errors.New("cannot identify checkout")
	}
	head, err := git(c, s.Root, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return s, errors.New("make the first commit before saving a checkpoint")
	}
	s.Head = strings.TrimSpace(head)
	ref, err := git(c, s.Root, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil {
		return s, err
	}
	s.Ref = strings.TrimSpace(ref)
	index, over, err := gitUpTo(c, s.Root, 4<<20, "diff", "--cached", "--raw", "--no-abbrev", "--no-renames", "--no-ext-diff", "--ignore-submodules=none", "-z", s.Head, "--")
	if err != nil || over {
		return s, errors.New("cannot fingerprint staged changes")
	}
	// A cached diff's U entry omits the base, ours and theirs blobs.
	stages, over, err := gitUpTo(c, s.Root, 4<<20, "ls-files", "--unmerged", "-z")
	if err != nil || over {
		return s, errors.New("cannot fingerprint conflict stages")
	}
	s.Index = fmt.Sprintf("%x", sha256.Sum256([]byte(index+"\x00"+stages)))
	status, over, err := gitUpTo(c, s.Root, 4<<20, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil || over {
		return s, errors.New("cannot fingerprint working files")
	}
	entries := splitZ(status)
	if len(entries) > maxHashed {
		return s, errors.New("too many changed files to fingerprint")
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if len(entry) < 4 {
			return s, errors.New("incomplete Git status")
		}
		paths = append(paths, entry[3:])
	}
	hashes, err := fingerprints(c, s.Root, paths, true)
	if err != nil {
		return s, err
	}
	h := sha256.New()
	io.WriteString(h, status)
	for _, file := range paths {
		io.WriteString(h, hashes[file]+"\x00")
	}
	s.Work = fmt.Sprintf("%x", h.Sum(nil))
	return s, nil
}

// InspectVisible declines to compare working files when Git may omit
// tracked edits from status (assume-unchanged or skip-worktree).
func InspectVisible(dir string) (Checkout, error) {
	c, cancel := ctx()
	defer cancel()
	files, over, err := gitUpTo(c, dir, 8<<20, "ls-files", "-v", "-z", ":(top)")
	if err != nil || over {
		return Checkout{}, errors.New("cannot inspect index flags")
	}
	for len(files) > 0 {
		entry, rest, ok := strings.Cut(files, "\x00")
		if !ok || len(entry) < 3 || entry[0] == 'S' || entry[0] >= 'a' && entry[0] <= 'z' {
			return Checkout{}, errors.New("Git can hide tracked edits")
		}
		files = rest
	}
	return Inspect(dir)
}
