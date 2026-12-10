package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
)

const localUsage = `afk local: this machine, for running models on it

  afk local hw [--json]     the GPUs and their memory, the CPU, memory, free
                            disk where models are kept, and container support
  afk local gpu [--once] [--json]
                            how busy each GPU is now and which programs hold
                            it: AFK's servers, other engines, other programs
  afk local models [MODEL] [--all] [--json]
                            the models this machine can run, from every
                            source that is on: what your engines hold,
                            Hugging Face's trending GGUF repos, and
                            catalogs of tested recipes checked here
  afk local sources [on|off <source>] [--json]
                            where that list comes from: Hugging Face, your
                            engines, the Local AI registry, catalogs of
                            your own; and your Hugging Face token
                            (afk local sources --help says more)
  afk local catalog [update] [--json]
                            the catalogs of recipes kept here, or download
                            them again
  afk local engines [--json]
                            the engines AFK knows, here: installed, running,
                            the build for this GPU, their models
  afk local engine add|update|remove|start|stop <engine>
  afk local engine service <engine> on|off
                            install an engine the vendor's way, start its
                            server, or run it as your user service
                            (afk local engine --help says more)
  afk local pull <model>    download a model into Ollama, llama.cpp or LM Studio (or a
                            recipe's weights into the Hugging Face cache),
                            then load it once to see whether it fits
                            (not LM Studio: lms get only downloads)
  afk local load <model>    load a model once to check it fits, then unload
  afk local rm <model>      delete a model from an engine, or weights AFK
                            pulled
  afk local pulled [--json] what AFK pulled and checked here
                            (afk local pull --help says more)
  afk local search <words|owner/repo>
                            GGUF models on Hugging Face; for a repo, how
                            each quantization fits here, from the model's
                            header (afk local search --help says more)
  afk local run <recipe>    run a catalog recipe in a container (docker or
                            podman): pinned image, the weights AFK pulled,
                            its server on 127.0.0.1
  afk local stop <recipe>   stop and remove it
  afk local ps [--json]     the containers AFK started
                            (afk local run --help says more)
  afk local idle [--json]   the local models AFK's runs hold, the ones it
                            lets go after local.idle (10m), and the servers
                            it stopped for being idle (afk local idle
                            --help says more)
  afk local bench <model|recipe>
                            time how fast a model reads a prompt and writes
                            tokens here; AFK keeps the figures as measured
                            on this PC (afk local bench --help says more)

Every figure is read from the machine (nvidia-smi, sysfs, /proc, sysctl,
statfs) and says where; one nothing could read shows as unknown. A GPU
counts for local models when it has 4 GiB or more of its own memory, or
uses the machine's memory as its own (Apple silicon). The control panel's
Local tab (afk status --tab local) shows the same.

Nothing is downloaded from a source that is off. The Local AI registry
(MIT, by Sybil Solutions) is another project's catalog and is off until
you turn it on: each of its recipes is a model, engine and settings that
passed the registry's checks on one GPU card. A recipe from another card,
for a GPU a catalog doesn't have, is marked as AFK's estimate.
`

// isLocalCommand is "afk local" alone or with one of its commands. A
// prompt that starts with "local" and anything else stays a prompt.
func isLocalCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "local" {
		return false
	}
	if len(argv) == 1 || strings.HasPrefix(argv[1], "-") {
		return true
	}
	return slices.Contains([]string{"hw", "hardware", "gpu", "models", "catalog", "sources", "engines", "engine", "pull", "load", "rm", "pulled", "run", "stop", "ps", "vllm", "bench", "search", "idle", "help"}, argv[1])
}

// probeMachine reads this machine; tests replace it.
var probeMachine = func(ctx context.Context) hw.Machine { return hw.Probe(ctx, hw.DefaultEnv()) }

func localCmd(argv []string, stdout, stderr io.Writer) int {
	if len(argv) == 0 || argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help" {
		fmt.Fprint(stdout, localUsage)
		return 0
	}
	switch argv[0] {
	case "models":
		return localModelsCmd(argv[1:], stdout, stderr)
	case "catalog":
		return localCatalogCmd(argv[1:], stdout, stderr)
	case "sources":
		return localSourcesCmd(argv[1:], stdout, stderr)
	case "engines":
		return localEnginesCmd(argv[1:], stdout, stderr)
	case "engine":
		return localEngineCmd(argv[1:], stdout, stderr)
	case "pull", "load", "rm", "pulled":
		return localPullCmd(argv[0], argv[1:], stdout, stderr)
	case "run", "stop", "ps":
		return localRunCmd(argv[0], argv[1:], stdout, stderr)
	case "vllm":
		return localVLLMCmd(argv[1:], stdout, stderr)
	case "bench":
		return localBenchCmd(argv[1:], stdout, stderr)
	case "search":
		return localSearchCmd(argv[1:], stdout, stderr)
	case "gpu":
		return localGPUCmd(argv[1:], stdout, stderr)
	case "idle":
		return localIdleCmd(argv[1:], stdout, stderr)
	case "hw", "hardware":
		asJSON := false
		for _, a := range argv[1:] {
			switch a {
			case "--json":
				asJSON = true
			case "-h", "--help":
				fmt.Fprint(stdout, localUsage)
				return 0
			default:
				fmt.Fprintf(stderr, "afk local hw: unknown option %q\n", a)
				return 2
			}
		}
		m := probeMachine(context.Background())
		if asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			if err := enc.Encode(m); err != nil {
				fmt.Fprintln(stderr, "afk:", err)
				return 1
			}
			return 0
		}
		if err := printMachine(stdout, m); err != nil {
			fmt.Fprintln(stderr, "afk:", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stderr, "afk local: unknown command %q\n\n", argv[0])
	fmt.Fprint(stderr, localUsage)
	return 2
}

// errWriter keeps the first write error, so a report that couldn't be
// written fails the command.
type errWriter struct {
	w   io.Writer
	err error
	// n is how much was written.
	n int
}

func (e *errWriter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	n, err := e.w.Write(p)
	e.err = err
	e.n += n
	return n, err
}

func printMachine(out io.Writer, m hw.Machine) error {
	w := &errWriter{w: out}
	fmt.Fprintln(w, "GPUs")
	if len(m.GPUs) == 0 {
		fmt.Fprintln(w, "  none found")
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, g := range m.GPUs {
		use := "counts for models"
		if !g.Counts {
			use = "not counted: " + g.Why
		}
		if b := g.Busy(); b != "" {
			use += " · " + b
		}
		if d := g.Detail(); d != "" {
			use += " · " + d
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s (%s)\n", g.Name, g.Memory(), use, g.Source)
	}
	tw.Flush()
	// What was read about a GPU that uses the machine's memory, in full.
	for _, g := range m.GPUs {
		if sh := g.Shared(); sh != "" {
			fmt.Fprintf(w, "      %s: %s\n", hw.ShortName(g.Name), sh)
		}
	}
	fmt.Fprintln(w)
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	cpu := m.CPU.Summary()
	if m.CPU.Model != "" {
		cpu = m.CPU.Model + " · " + cpu
	}
	fmt.Fprintf(tw, "CPU\t%s (%s)\n", cpu, m.CPU.Source)
	mem := m.Memory.Summary()
	if m.Memory.Source != "" {
		mem += " (" + m.Memory.Source + ")"
	}
	fmt.Fprintf(tw, "Memory\t%s\n", mem)
	for i, d := range m.Disks {
		label := ""
		if i == 0 {
			label = "Disk"
		}
		fmt.Fprintf(tw, "%s\t%s free of %s · %s (%s)\n", label, hw.Bytes(d.Free), hw.Bytes(d.Total), diskFolders(d), d.Source)
	}
	if len(m.Disks) == 0 {
		fmt.Fprintln(tw, "Disk\tunknown")
	}
	fmt.Fprintf(tw, "Containers\t%s\n", containersText(m.Containers))
	tw.Flush()
	for _, n := range m.Notes {
		fmt.Fprintln(w, "note:", n)
	}
	return w.err
}

// diskFolders names the folders on a disk: "~/ (home folder), /var/lib/ollama
// (Ollama service's models)".
func diskFolders(d hw.Disk) string {
	var p []string
	for i, path := range d.Paths {
		p = append(p, path+" ("+d.Labels[i]+")")
	}
	return strings.Join(p, ", ")
}

func containersText(c hw.Containers) string {
	var p []string
	if c.Docker != "" {
		p = append(p, "docker")
	}
	if c.Podman != "" {
		p = append(p, "podman")
	}
	if len(p) == 0 {
		return "no docker or podman found"
	}
	s := strings.Join(p, ", ")
	if c.GPU != "" {
		s += " · NVIDIA container support found: " + c.GPU
	} else {
		s += " · no way found to give containers an NVIDIA GPU"
	}
	return s
}
