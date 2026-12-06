package hw

import (
	"os"
	"path/filepath"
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
		ds = append(ds, modelDir{path: p, label: "Ollama's models (OLLAMA_MODELS)"})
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
			modelDir{path: "/usr/share/ollama/.ollama/models", label: "Ollama's models (its service)", system: true},
			modelDir{path: "/var/lib/ollama", label: "Ollama's models (its service)", system: true},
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
	for _, d := range modelDirs(e) {
		real := d.path
		if d.system {
			real = e.path(d.path)
		}
		if seen[d.path] {
			continue
		}
		if _, err := os.Stat(real); err != nil {
			continue
		}
		seen[d.path] = true
		free, total, dev, err := e.Statfs(real)
		if err != nil || total <= 0 {
			continue
		}
		if i, ok := byDev[dev]; ok {
			out[i].Paths = append(out[i].Paths, d.path)
			out[i].Labels = append(out[i].Labels, d.label)
			continue
		}
		byDev[dev] = len(out)
		out = append(out, Disk{Paths: []string{d.path}, Labels: []string{d.label}, Free: free, Total: total, Source: "statfs"})
	}
	return out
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
