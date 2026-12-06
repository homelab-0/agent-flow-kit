# Local models

AFK finds the inference engines running on this machine and routes to their models like any other route. A local model runs in Claude Code pointed at the engine, from a config directory of its own, so no plan login is used and nothing leaves this PC.

## What AFK looks for

Each time it routes, AFK asks these addresses on this machine what they serve:

| Port | Usually |
|---|---|
| 11434 | Ollama |
| 1234 | LM Studio |
| 8080 | llama.cpp (`llama-server`, also inside llamafile and Jan), LocalAI, MLX, Strata |
| 8000 | vLLM |
| 30000 | SGLang |
| 5000 | TabbyAPI |
| 5001 | KoboldCpp |
| 9997 | Xinference |
| 12434 | Docker Model Runner |
| 13305 | Lemonade |
| 23333 | LMDeploy |
| 9931 | llama.cpp's `llama serve` (the default port of its 1.x builds) |

It works out which engine answers (from Ollama's own API, the `owned_by` of the models an OpenAI-compatible server lists, or the endpoints only one engine has) and keeps the models that can run Claude Code:

- The engine must have the Anthropic Messages API (`/v1/messages`). AFK checks with an empty request, which such an engine refuses as malformed and any other answers with "not found"; nothing is generated. Ollama has it from 0.14, llama.cpp's `llama-server`, vLLM and LM Studio in their current releases, and KoboldCpp, Xinference, Docker Model Runner, Lemonade and Strata have it too. An engine without it (TabbyAPI and LMDeploy today) gets no routes. It still shows on the Usage tab's Gateways & local models view as "no API · needs a gateway": put a gateway that speaks the Messages API in front of it and add that [gateway](gateways.md).
- Ollama says which models can call tools, and only those are kept (Claude Code needs tools). LM Studio says which models are embeddings, and those are left out. On other engines, models whose names say embedding, reranker, speech or TTS are left out.

An engine on another port goes in `local.urls`. Only addresses on this machine are probed (`localhost`, `127.0.0.1`, `::1`); an engine on another machine is a [gateway](gateways.md).

```toml
[local]
engines = "auto"                          # "off": only the urls below
urls = ["http://127.0.0.1:9000"]          # more engines on this machine
gpu = "RTX 5090"                          # label for the route card
```

`AFK_LOCAL_ENGINES=off` turns the search off for one run.

## This machine's hardware

`afk local hw`, and the control panel's Local tab (`9`, or `afk status --tab local`), show the hardware AFK runs on: what decides which models this machine can run.

```
GPUs
  NVIDIA GeForce RTX 5090          31.8 GiB · 28.9 GiB free  counts for models · driver 620.73.04 · CUDA 13.5 · compute 12.0 (nvidia-smi)
  AMD Granite Ridge [Radeon 610M]  512 MiB · 472 MiB free    not counted: under 4 GiB of memory of its own, so not used for models (sysfs)

CPU         AMD Ryzen 9 9950X3D 16-Core Processor · 8 cores, 8 threads · avx2, avx512f, avx_vnni (/proc/cpuinfo)
Memory      91.0 GiB · 76.2 GiB available (/proc/meminfo)
Disk        2.2 TiB free of 2.4 TiB · /home/you (home folder), /var/lib/ollama (Ollama service's models) (statfs)
Containers  docker, podman · NVIDIA container support found: NVIDIA container toolkit (nvidia-ctk)
```

Every figure is read from the machine, and each names where: `nvidia-smi` for NVIDIA GPUs (with the CUDA version from its table), the kernel's GPU list (`/sys/class/drm`) for AMD and Intel cards, with their names from `lspci`, `sysctl` on a Mac, `/proc` and cgroup files for the CPU and memory, `statfs` for disks. A figure no source gave says unknown; nothing here is estimated. A GPU's free memory is `nvidia-smi`'s own free figure, which leaves out the driver's reserve. Inside a container with a memory limit, available memory is what is left under that limit. Folders on btrfs subvolumes of one pool share a row.

- **Which GPUs count.** A GPU counts for local models when it has 4 GiB or more of its own memory, or uses the machine's memory as its own (Apple silicon, NVIDIA GB10). An integrated GPU with a small carve-out is listed but not counted, and so is a card whose memory can't be read (an Intel card, or an NVIDIA card without `nvidia-smi`, which also gets a note).
- **CPUs.** The threads are the ones AFK may run on. When the kernel lists more CPUs than are online, or a container limits them (cgroup `cpu.max`), it says so: both slow a model that spills onto the CPU.
- **Memory.** Linux and Windows give what's available as well as the total; a Mac gives the total only. A container's `memory.max` is shown when it is lower.
- **Disk.** The free space on each filesystem that holds your home folder or a folder an engine keeps models in that exists here (`OLLAMA_MODELS`, `~/.ollama/models`, Ollama's service folders, the Hugging Face cache, llama.cpp's and LM Studio's), each folder named once under its filesystem.
- **Containers.** Docker or Podman, and whether a container can be given an NVIDIA GPU (the NVIDIA container toolkit, or a CDI spec in `/etc/cdi` or `/var/run/cdi`).

`afk local hw --json` prints the same record ([JSON](../reference/json.md#this-machine-afk-machine1)); the web UI shows it under Setup → This machine.

## Which models fit

`afk local models`, the Local tab's Models view (`]` on the Local tab) and the web UI's Setup → Local models show which models can run on this machine:

```
Catalog: Local AI registry (MIT, by Sybil Solutions) · downloaded 2026-12-06 07:21 · sha256 5fdf04bcf76e

NVIDIA GeForce RTX 5090: the registry's GeForce RTX 5090 (rtx-5090-32gb)
  STATUS    MODEL              ENGINE       CONTEXT  SPEED      AGENTS  BASIS
  fits      Qwen3.8-27B        tabbyapi     256K     155 tok/s  yes     tested on this card, 2026-09-25
  fits      Qwen4-35B-A3B      llama.cpp    128K     235 tok/s  yes     tested on this card, 2026-12-04
  fits      Gemma 4 12B        sglang       128K     -          no      an older run checked load, chat
  GPU busy  Qwen3.8-27B ★      sglang-exl3  256K     174 tok/s  yes     tested on this card, 2026-09-28
  GPU busy: needs 29.3 GiB of the card free (--mem-fraction-static 0.92); 28.9 GiB free now, other programs use 2.9 GiB
```

The models come from the [Local AI registry](https://github.com/sybil-solutions/local-ai-registry)'s catalog (MIT). Each of its recipes is one model on one GPU card with the exact engine image, weights revision and settings it ran with, and the run behind it: the registry's own run that checked it loads, chats, reasons, calls tools, holds its context and decodes at 15 tok/s or more; an older run that checked loading and chat only; or numbers its publisher reported. The basis column says which.

AFK matches each GPU that counts to one of the registry's cards the way the registry's own SDK does: by name, a laptop GPU only to a laptop card, and memory within 2 GB (a tenth of the card's size for a GPU that uses the machine's memory, such as a DGX Spark, which shows less than its 128 GB). A name followed by a variant word is another card: an RTX 2080 SUPER isn't the registry's RTX 2080. `lspci` names an AMD card by its chip and every card it is sold as (`Navi 48 [Radeon RX 9070/9070 XT/9070 GRE]`); AFK takes the one of those the registry has with this memory, and says it picked it by memory. When two of them fit equally, it names both and matches neither. Then it checks each of that card's recipes against what [`afk local hw`](#this-machines-hardware) read:

| Check | Passes when |
|---|---|
| card | the GPU matched the recipe's card, and the machine has as many as the recipe needs |
| gpu memory | for vLLM and SGLang, the share of the card the recipe takes at start (`--gpu-memory-utilization`, `--mem-fraction-static`) is free now, on the least used of the cards it needs. Other engines get a note when other programs use more than 1 GiB of the card |
| memory (unified) | on a GPU that uses the machine's memory, the weights fit in the memory free now (the context needs more on top) |
| cuda | the driver supports the CUDA version the recipe's image needs |
| memory | the free system memory the recipe needs, for one that keeps weights in RAM |
| cpus | the CPUs the recipe needs, when it says |
| disk | the free space in your home folder covers the weights |
| storage | the recipe needs its weights on an NVMe drive: shown, not checked yet |
| containers | Docker or Podman, and a way to give containers the NVIDIA GPU, for a recipe that runs in a container |
| host | a recipe that runs as a program is built for this OS |
| tools, context | tool calls passed the registry's check, and the context is 64K or more: what agent CLIs need. A publisher's own report of tool calls isn't the registry's check, and doesn't count |
| run | a run the registry keeps although it failed one of its checks (too slow, say) says which |

A recipe **fits**, has its **GPU busy** (it fits the machine, but other programs use the card's memory now), **needs setup** (a newer driver, or container support), or **doesn't fit**. **fits?** is a recipe that passed every check AFK could make, with one it couldn't (the driver's CUDA version unread, say); the check says "not checked". The speed is from the run the basis names: the registry's run on this card, the publisher's report, or, for an estimate, the run on the other card. The agents column is yes when the recipe passed the tool-call check and has 64K or more of context; AFK only sends agent CLIs to those. `★` marks the registry's picks for the card. `afk local models <model or recipe>` shows every check of one; `--all` adds recipes for more cards than this machine has; `--json` prints the report ([JSON](../reference/json.md#local-models-afk-local-models1)).

A GPU the registry has no card for gets the recipes of up to two cards of its kind: the same vendor, the same NVIDIA generation (from its compute capability), a laptop card only for a laptop GPU, and no more memory than it has. Each says "AFK estimate from <card>": it ran there, not on yours. A GPU whose generation isn't known borrows nothing; nor do AMD and Intel GPUs yet, whose images are built per generation, which AFK doesn't read.

Every name and note in the catalog is shown with control characters removed: its sha256 shows the file arrived whole, not who wrote it.

The catalog is downloaded the first time `afk local models` runs, from the registry's GitHub repository or, if that fails, `local.sybilsolutions.ai`, and kept in AFK's cache folder. AFK checks the sha256 the catalog carries before keeping it; one that fails never replaces the one kept. `afk local catalog` says which catalog is kept and `afk local catalog update` downloads it again; `u` on the Models view and **Update catalog** in the web UI do the same. The control panel and the web UI never download it on their own.

Downloading models from these recipes comes next; installing the engines they run on is below.

## Engines

`afk local engines` shows the inference engines AFK can install and run, Ollama and llama.cpp so far: whether each is installed, its version and how it was installed (its vendor's script, Homebrew, winget, a system package, mise), the build for this machine's GPU, the service that runs it, whether its server is running, whether it has the Messages API, its models and where it keeps them. The Local tab's Engines view and the web UI's **Setup → Engines** show the same.

```text
afk local engines [--json]
afk local engine add <engine> [--method script|brew|winget] [-y] [--dry-run]
afk local engine update <engine> [-y] [--dry-run]
afk local engine remove <engine> [-y] [--dry-run]
afk local engine start <engine>
afk local engine stop <engine>
afk local engine service <engine> on|off [-y] [--dry-run]
```

**Installing.** `add` installs an engine the way its vendor says to, the first of the vendor's ways this machine can run, or the one `--method` names:

| Engine | Ways, in the vendor's order |
|---|---|
| Ollama | its Linux install script (`https://ollama.com/install.sh`, needs root), Homebrew on macOS, winget on Windows |
| llama.cpp | its install script (`https://llama.app/install.sh`, no root: one program, `llama`, in `~/.local/bin`), Homebrew, winget |

The rules are the ones for [installing a CLI](../reference/cli.md#afk-harness): AFK shows what it will run and asks once. A vendor's script is downloaded and kept, shown with its address and sha256, checked again before it runs, and run only after a yes; `-y` runs one only with `--method script`. A way that needs root (Ollama's Linux script) runs in your terminal, where sudo asks for your password itself; AFK never sees it, and won't run it with `--json` or without a terminal. AFK never installs GPU drivers or CUDA.

**The build.** llama.cpp's installer probes the GPU itself (CUDA, then ROCm, then Vulkan, then CPU). AFK says before the install which build this machine should get and why, from [what it read](#this-machines-hardware): CUDA for an NVIDIA GPU that counts, ROCm for an AMD one, Vulkan for another GPU, CPU when none counts. For anything but CUDA it tells the installer to skip the builds before it (`SKIP_CUDA=1` and so on). After an install, `afk local engines` says which build the installer left, when its files show it.

**Engines AFK didn't install** are left where they are. AFK keeps a note of each engine it installs in its state folder, with the program's size and time, so one reinstalled by hand since isn't taken for AFK's. `update` and `remove` act only on an engine AFK installed: `update` runs the vendor's script again, or `brew upgrade` or `winget upgrade`, and `remove` deletes it. For any other engine (a system package from pacman, apt or rpm, mise, Homebrew or a script you ran yourself) `update` says the command to run and runs nothing, and `remove` says how to remove it.

**Running.** `start` starts the engine's server in the background, on `127.0.0.1` only (llama.cpp's `llama serve` on port 9931, in router mode, which loads models when asked; `llama-server` for a Homebrew or winget install; `ollama serve` with `OLLAMA_HOST=127.0.0.1:11434`), with its log in AFK's state folder. `stop` stops a server AFK started, and nothing else. A system service is the system's: for Ollama's `ollama.service` AFK says `sudo systemctl start ollama.service` and never runs it. `service llama.cpp on` writes a user service (`~/.config/systemd/user/afk-llama-cpp.service` with systemd, or a launchd agent on macOS) that starts the server when you log in and restarts it if it fails; `off` stops it and removes the file. Ollama brings its own service, so AFK writes none for it.

A server AFK starts, from the CLI, the control panel or the web UI, keeps running after the command, the panel or `afk host` exits, so a model stays loaded for the next prompt. `afk local engine stop <engine>` stops it.

Neither server asks for a key. `llama serve` also answers any web page's request (it allows every origin), so a page open in your browser can reach `127.0.0.1:9931` while it runs (Ollama only lets pages on this machine in by default). Stop the server when you don't use it if that matters to you.

The router finds a running engine on its usual port as before, so a model the engine serves can take routes. `local.installs = off` (or `AFK_LOCAL_INSTALLS=off`) turns installing, updating and removing engines off on a locked-down machine; starting and stopping still work. `--json` prints `afk-local-engines/1` ([JSON](../reference/json.md#local-engines-afk-local-engines1)).

## How they are scored

A model the [benchmark catalog](../reference/benchmark-catalog.md) knows by its open-weights name takes the catalog's scores: `qwen3.6:27b` (Ollama), `Qwen/Qwen3.6-27B` (vLLM) and `qwen3.6-27b-instruct-q4_k_m.gguf` (llama.cpp) are all the catalog's Qwen3.6 27B. Any other model gets a flat estimate of 45, below every plan model, so it is picked only when you ask for it or `prefer = "cheap"` leans that way. The rules in [routing](routing.md) apply as they do to a free gateway model: low-risk work leans toward them, and reviews never go to one unless you allow free reviewers.

Local models have no effort setting, so the card shows `—` and `tab` does nothing on their row.

## On the route card

Each engine found is a row of its own, beside the CLIs on their plans, named after the engine with its logo, and the headroom column says where it runs:

```
   OL ollama       qwen36-14b       —      51.0   OL this PC · 5090 free
```

The box for a local route says `Ollama on localhost · nothing leaves this PC` and `runs on  Ollama on this PC (RTX 5090) · idle`. The GPU is `local.gpu` when set, else the one with the most memory that counts for local models (see [this machine's hardware](#this-machines-hardware)); without either the card says `this PC`. Ollama says whether a model is loaded (`idle` or `loaded`); other engines show `state n/e`.

## How it launches

```
ANTHROPIC_BASE_URL=http://127.0.0.1:11434
ANTHROPIC_AUTH_TOKEN=local                 # a placeholder; local engines need no key
CLAUDE_CONFIG_DIR=~/.local/state/afk/local-claude
ANTHROPIC_MODEL, ANTHROPIC_DEFAULT_{OPUS,SONNET,HAIKU}_MODEL, CLAUDE_CODE_SUBAGENT_MODEL = the model
claude --model <model>
```

Every other Claude and Anthropic variable is unset, as for a gateway route, so your plan login can't reach the engine. Every model Claude Code would ask for (its fast model, subagents) is the local one, because the engine has no other. A local route that names an address off this machine is refused.

An engine started with an API key of its own (vLLM's `--api-key`, for example) is best set up as a [gateway](gateways.md), where AFK sends the key.
