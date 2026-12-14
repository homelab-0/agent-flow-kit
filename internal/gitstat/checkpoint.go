package gitstat

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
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
	s.Index = fmt.Sprintf("%x", sha256.Sum256([]byte(index)))
	status, over, err := gitUpTo(c, s.Root, 4<<20, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil || over {
		return s, errors.New("cannot fingerprint working files")
	}
	entries := splitZ(status)
	if len(entries) > maxHashed {
		return s, errors.New("too many changed files to fingerprint")
	}
	h := sha256.New()
	io.WriteString(h, status)
	var total int64
	for _, entry := range entries {
		if len(entry) < 4 || c.Err() != nil {
			return s, errors.New("incomplete Git status")
		}
		file := filepath.Join(s.Root, entry[3:])
		st, err := os.Lstat(file)
		if os.IsNotExist(err) {
			io.WriteString(h, "missing\x00")
			continue
		}
		if err != nil {
			return s, err
		}
		fmt.Fprintf(h, "%o:", st.Mode())
		content := sha256.New()
		switch {
		case st.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(file)
			if err != nil {
				return s, err
			}
			io.WriteString(content, target)
		case st.Mode().IsRegular():
			const limit = 256 << 20
			if st.Size() > limit-total {
				return s, errors.New("changed files exceed 256 MiB")
			}
			f, err := os.Open(file)
			if err != nil {
				return s, err
			}
			n, err := io.Copy(content, io.LimitReader(f, st.Size()+1))
			f.Close()
			if err != nil || n != st.Size() {
				return s, errors.New("files changed while fingerprinting")
			}
			total += n
		default:
			return s, errors.New("cannot fingerprint a dirty submodule or special file")
		}
		h.Write(content.Sum(nil))
	}
	s.Work = fmt.Sprintf("%x", h.Sum(nil))
	return s, nil
}
