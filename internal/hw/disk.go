package hw

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// modelDir is a folder worth knowing the free space of.
type modelDir struct {
	path, label string
	// system: an absolute path under the OS's own folders (read under
	// Env.Root in tests); the others are under the home folder or named
	// by a variable.
	system bool
}

// modelDirs are the home folder and the folders engines keep models in
// that exist here.
func modelDirs(e Env) []modelDir {
	var ds []modelDir
	if e.Home != "" {
		ds = append(ds, modelDir{path: e.Home, label: "home folder"})
	}
	get := func(k string) string {
		if e.Getenv == nil {
			return ""
		}
		return e.Getenv(k)
	}
	if p := get("OLLAMA_MODELS"); p != "" {
		ds = append(ds, modelDir{path: p, label: "Ollama's models, from OLLAMA_MODELS"})
	}
	hf := get("HF_HOME")
	if e.Home != "" {
		ds = append(ds,
			modelDir{path: filepath.Join(e.Home, ".ollama", "models"), label: "Ollama's models"},
			modelDir{path: filepath.Join(e.Home, ".cache", "llama.cpp"), label: "llama.cpp's downloads"},
			modelDir{path: filepath.Join(e.Home, ".lmstudio", "models"), label: "LM Studio's models"},
		)
		if hf == "" {
			hf = filepath.Join(e.Home, ".cache", "huggingface")
		}
	}
	if hf != "" {
		ds = append(ds, modelDir{path: hf, label: "Hugging Face cache"})
	}
	if e.GOOS == "linux" {
		// Ollama's Linux install script runs it as its own user, with its
		// models under that user's home or /var/lib/ollama.
		ds = append(ds,
			modelDir{path: "/usr/share/ollama/.ollama/models", label: "Ollama service's models", system: true},
			modelDir{path: "/var/lib/ollama", label: "Ollama service's models", system: true},
		)
	}
	return ds
}

// probeDisks is the free space on each filesystem that holds one of the
// model folders, the folders on it named.
func probeDisks(e Env) []Disk {
	if e.Statfs == nil {
		return nil
	}
	var out []Disk
	byDev := map[uint64]int{}
	seen := map[string]bool{}
	// One budget for every folder: on a stale network home each would
	// otherwise wait its own turn. After a read gives up, the rest are
	// skipped.
	deadline := time.Now().Add(statfsTimeout)
	for _, d := range modelDirs(e) {
		left := time.Until(deadline)
		if left <= 0 {
			break
		}
		real := d.path
		if d.system {
			real = e.path(d.path)
		}
		if seen[d.path] {
			continue
		}
		seen[d.path] = true
		// The folder must exist; both reads sit under the deadline since
		// either can hang on a stale network mount.
		read := func(p string) (int64, int64, uint64, error) {
			if _, err := os.Stat(p); err != nil {
				return 0, 0, 0, err
			}
			return e.Statfs(p)
		}
		free, total, dev, err := statfsWithin(read, real, left)
		if errors.Is(err, errStatfsTimeout) {
			break
		}
		if err != nil || total <= 0 {
			continue
		}
		i, ok := byDev[dev]
		if !ok {
			// btrfs subvolumes (and bind mounts of some filesystems) have
			// their own device ids on one pool: the same free and total to
			// the byte is the same space.
			for j, o := range out {
				if o.Free == free && o.Total == total {
					i, ok = j, true
					byDev[dev] = j
					break
				}
			}
		}
		if ok {
			out[i].Paths = append(out[i].Paths, d.path)
			out[i].Labels = append(out[i].Labels, d.label)
			continue
		}
		byDev[dev] = len(out)
		out = append(out, Disk{Paths: []string{d.path}, Labels: []string{d.label}, Free: free, Total: total, Source: "statfs"})
	}
	return out
}

// statfsTimeout bounds the disk reads together: a stale network mount
// would otherwise hang the Local tab and the machine endpoint.
const statfsTimeout = 3 * time.Second

var errStatfsTimeout = errors.New("disk read timed out")

type statfsResult struct {
	free, total int64
	dev         uint64
	err         error
}

// statfsWithin reads a folder's filesystem, giving up after d. A read
// that never returns is left behind; its goroutine ends if it ever does.
func statfsWithin(f func(string) (int64, int64, uint64, error), path string, d time.Duration) (int64, int64, uint64, error) {
	ch := make(chan statfsResult, 1)
	go func() {
		free, total, dev, err := f(path)
		ch <- statfsResult{free, total, dev, err}
	}()
	select {
	case r := <-ch:
		return r.free, r.total, r.dev, r.err
	case <-time.After(d):
		return 0, 0, 0, errStatfsTimeout
	}
}

func probeContainers(e Env) Containers {
	var c Containers
	if e.LookPath == nil {
		return c
	}
	if p, err := e.LookPath("docker"); err == nil {
		c.Docker = p
	}
	if p, err := e.LookPath("podman"); err == nil {
		c.Podman = p
	}
	for _, t := range []string{"nvidia-ctk", "nvidia-container-cli"} {
		if _, err := e.LookPath(t); err == nil {
			c.GPU = "NVIDIA container toolkit (" + t + ")"
			return c
		}
	}
	for _, p := range []string{"/etc/cdi/nvidia.yaml", "/var/run/cdi/nvidia.yaml"} {
		if _, err := os.Stat(e.path(p)); err == nil {
			c.GPU = "CDI spec " + p
			return c
		}
	}
	return c
}

// FreeSpace is the bytes free on the filesystem that holds path, or
// would hold it: a path that doesn't exist yet is read at its nearest
// existing parent. ok is false where it can't be read.
func FreeSpace(path string) (free int64, ok bool) {
	// The walk up stats each folder, which can hang on a stale network
	// mount just as statfs can, so both run within the one wait.
	f, _, _, err := statfsWithin(func(string) (int64, int64, uint64, error) {
		for p := filepath.Clean(path); ; p = filepath.Dir(p) {
			_, err := os.Stat(p)
			if err == nil {
				return statfs(p)
			}
			// Only a folder that isn't there yet is read at its parent:
			// one that fails to answer (a mount with an I/O error, no
			// permission) may be another filesystem, so the reading is
			// unknown rather than the parent's.
			if !errors.Is(err, os.ErrNotExist) {
				return 0, 0, 0, err
			}
			if filepath.Dir(p) == p {
				return 0, 0, 0, os.ErrNotExist
			}
		}
	}, path, 3*time.Second)
	return f, err == nil
}
