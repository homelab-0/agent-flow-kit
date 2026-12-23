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
- AFK keeps Ollama chat models that can call tools. It excludes tags marked `:cloud` or `-cloud` and models that report a remote host or model in the tag list, model details or running models. An Ollama daemon on this computer can still forward requests. Use a trusted daemon and keep the tag stable during a run.
- LM Studio says which models are embeddings, and those are left out. On other engines, models whose names say embedding, reranker, speech or TTS are left out.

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

Every figure is read from the machine, and each names where: `nvidia-smi` for NVIDIA GPUs (with the CUDA version from its table), the kernel's GPU list (`/sys/class/drm`) for AMD and Intel cards, with their names from `lspci`, `sysctl` (and `vm_stat`) on a Mac, the display drivers' own figures on Windows, `/proc` and cgroup files for the CPU and memory, `statfs` for disks. A figure no source gave says unknown; nothing here is estimated. A GPU's free memory is `nvidia-smi`'s own free figure, which leaves out the driver's reserve. Inside a container with a memory limit, available memory is what is left under that limit. Folders on btrfs subvolumes of one pool share a row.

- **Which GPUs count.** A GPU counts for local models when it has 4 GiB or more of its own memory, or uses the machine's memory as its own. A card whose memory can't be read is listed but not counted (an integrated Intel GPU, or on Linux an NVIDIA card without `nvidia-smi`, which also gets a note).
- **GPUs that share the machine's memory.** Apple silicon and NVIDIA GB10 have no memory of their own: a model there is checked against the machine's free memory. macOS also holds the GPU to a share of memory that it doesn't report, so a fit on a Mac carries a note that a load is what confirms it. If you set `iogpu.wired_limit_mb` (macOS 14 and later), AFK reads it and checks fits against that limit; since macOS doesn't say how much of it is in use, such a fit reads "if the GPU were idle" until a load measures it. A GPU built into an AMD CPU (Ryzen AI, a desktop Ryzen's Radeon) has a small carve-out and borrows the rest, up to the driver's GTT size (`mem_info_gtt_total`). AFK treats a card that way only when the `amdgpu` driver itself says the GPU is part of the CPU, since every AMD card has a GTT size, and only when that size reads 4 GiB or more; otherwise it is a card with just its carve-out, which is too small to count. It counts when it is the only GPU; beside a card with memory of its own AFK sizes models for the card and leaves it out. One whose carve-out you raised to 4 GiB or more in the firmware counts as any card does. `afk local hw` prints a line under the table with everything read about such a GPU: its own part, how much it may take and how much of that is in use.
- **Windows.** NVIDIA cards are read through `nvidia-smi`. AMD and Intel adapters, and NVIDIA ones without `nvidia-smi`, show the memory their driver reports; Windows gives AFK no figure for how much of it is in use, so a fit on those is marked as not measured.
- **CPUs.** The threads are the ones AFK may run on. When the kernel lists more CPUs than are online, or a container limits them (cgroup `cpu.max`), it says so: both slow a model that spills onto the CPU.
- **Memory.** What's available is the OS's own figure on Linux (`MemAvailable`) and Windows (`GlobalMemoryStatusEx`). macOS has no such figure, so on a Mac it is `vm_stat`'s free, inactive and speculative pages, the pages macOS has no current use for, and the source line says so. It is usually lower than what Activity Monitor leaves after "Memory Used", which also counts file caches macOS would have to give up. A container's `memory.max` is shown when it is lower.
- **Disk.** The free space on each filesystem that holds your home folder or a folder an engine keeps models in that exists here (`OLLAMA_MODELS`, `~/.ollama/models`, Ollama's service folders, the Hugging Face cache, llama.cpp's and LM Studio's), each folder named once under its filesystem.
- **Containers.** Docker or Podman, and whether a container can be given an NVIDIA GPU (the NVIDIA container toolkit, or a CDI spec in `/etc/cdi` or `/var/run/cdi`).

`afk local hw --json` prints the same record ([JSON](../reference/json.md#this-machine-afk-machine1)); the web UI shows it under Setup → This machine. Each GPU also shows how busy it was when read, where the GPU says: `nvidia-smi`'s `utilization.gpu`, `amdgpu`'s `gpu_busy_percent`, or on a Mac the "Device Utilization %" macOS's IOAccelerator reports (read with `ioreg`, no root needed).

### Who is using the GPU

`afk local gpu` reads how busy each GPU is three times, a second apart (`--once` reads once), and lists the programs holding it with their memory and, on NVIDIA, their share of the cores. Each program is marked as one of three kinds:

- **AFK's**: a server AFK started (`afk local engine start`), a worker of one, a native `afk local run`, or a process inside a container `afk local run` started.
- **An engine AFK didn't start**: Ollama's system service, a llama-server, LM Studio, KoboldCpp, Lemonade, Strata, or vLLM, SGLang or MLX run by hand.
- **Another program**: a game, the desktop, ComfyUI, anything else. "Other programs" adds these up, since they are what a model load would compete with.

Where the lists come from: on NVIDIA, `nvidia-smi pmon`, which lists graphics programs (games, the desktop) as well as compute ones; when it doesn't answer, `nvidia-smi --query-compute-apps`, which lists compute programs only, and AFK says so. On AMD, the kernel's per-program DRM figures in `/proc/<pid>/fdinfo` (kernel 5.19 or later); the kernel shows other users' programs only to root, so theirs count as "not listed", and when no program's figures are readable for a card, who is using it shows as unknown. When a list can't show every program, "Other programs" says "at least". Memory the GPU has in use that no listed program accounts for (the driver, the desktop on some drivers, other users' programs) shows as "not listed"; when the listed programs add up to more than the GPU has in use (memory two programs share), that figure is left out. macOS doesn't say which program uses the GPU, so on a Mac only how busy it is shows. Intel GPUs and AMD on Windows show neither yet.

`afk local gpu --json` prints `afk-gpu-now/1` ([JSON](../reference/json.md#gpus-now-afk-gpu-now1)); the web UI shows the same under Setup → This machine, in "Using the GPUs now".

## Which models fit

`afk local models`, the Local tab's Models view (`]` on the Local tab) and the web UI's Setup → Local models list the models you can run on this machine. The list comes from sources, and you choose which are on:

| Source | Id | Lists | Default |
|---|---|---|---|
| Hugging Face | `huggingface` | GGUF model repos on huggingface.co: what is trending, and what you search for | on |
| On this machine | `installed` | the models your installed engines already hold, with AFK's last load check and bench of each | on |
| LM Studio's picks | `lmstudio` | the models LM Studio's staff picked, as its own app lists them, with LM Studio's figures | on once LM Studio is installed |
| Local AI registry | `registry` | recipes another project tested on real GPU cards, with pinned images and launch settings | off |
| A catalog of your own | the id you give it | recipes in the registry's format, from an `https` address or a file | on once added |

AFK downloads nothing from a source that is off. The registry is off on a new setup. A machine that already holds the registry's catalog from an earlier AFK version keeps it on until you turn it off.

```
On this machine
  Ollama
    qwen3:8b: fits on the GPU at 64K, checked 2026-12-08 · 142 tok/s
  llama.cpp: not running

Hugging Face · trending GGUF repos · read 2026-12-08 16:02
  REPO                              DOWNLOADS  LIKES  UPDATED
  unsloth/Qwen3-0.6B-GGUF           1.2M       412    2026-11-30
  ...
  afk local search REPO shows how each of a repo's quantizations fits this machine; afk local search WORDS finds others

Off: Local AI registry (registry) · afk local sources on ID turns one on
```

### Sources

```
afk local sources [--json]        where the lists of models come from
afk local sources on <source>     turn one on
afk local sources off <source>    turn one off; nothing is downloaded from it
afk local sources add <id> <https address or file> [name]
afk local sources rm <id>         forget one of your own
afk local sources refresh         read every source that is on again now
afk local sources token [--clear] store your Hugging Face token, or forget it
```

The Local tab's Sources view (`]` past Engines) does the same: `↵` turns the selected source on or off, `a` adds a catalog, `x` twice removes one of yours, `t` stores the Hugging Face token and `T` forgets it. The Config tab has a row for each built-in source, and the web UI has a switch for each on Setup → Local models. They are settings under [`[local.sources]`](../reference/configuration.md#localsources).

**Hugging Face.** AFK asks Hugging Face for the GGUF repos trending now (the most downloaded ones if Hugging Face doesn't take that order), 30 of them, and keeps the list for a day. `afk local models` reads it again when it is older; the control panel and the web UI read it only when you press `u` or **Read sources again**. A repo is checked when you open it: AFK reads its file list and one file's header and works out the fit itself, as [`afk local search`](#any-gguf-model-on-hugging-face) does. AFK sends Hugging Face the search words or the repo name and nothing about your machine. With the source off, `afk local search` and the search box are off too.

**Your Hugging Face token** is optional. Gated repos need one, and it raises Hugging Face's rate limits. `afk local sources token` asks for it without showing it (or reads it from a pipe) and stores it in [AFK's secret store](secrets.md) as `hf.token`; `config.toml` keeps only the reference, `local.sources.huggingface_token = "afk:hf.token"`. Any other reference works there too (`op://...`, `vault://...`). `HF_TOKEN` or `HUGGING_FACE_HUB_TOKEN` in the environment still wins when set. AFK sends the token to huggingface.co only. A recipe run in a container gets it only with `--hf-token`.

**On this machine.** Every installed engine and the models it holds, as [`afk local pulled`](#models) lists them. An engine that isn't running says so.

**LM Studio's picks.** LM Studio's app shows a list its staff picked, and AFK reads the same list from `lmstudio.ai` and keeps it for a day. After a read that fails, AFK waits an hour before it asks again by itself; `afk local sources refresh` (or `u`) asks at once. Each row is a model by the name LM Studio downloads it under, the sizes it comes in, and what LM Studio says about it: tool use, vision, reasoning, the longest context, and the least memory its smallest download takes. Those figures are LM Studio's own. AFK measured none of them and marks only a model whose least-memory figure is more than this machine's RAM and GPU memory together. `afk local pull lmstudio:<owner/name>` downloads one with `lms get`, and LM Studio picks the size for the machine. The source is on once LM Studio is installed and off otherwise; `afk local sources on lmstudio` lists the picks without it. LM Studio doesn't document this list, so it can change or stop answering, in which case AFK says so and shows the copy it kept. AFK sends only the request: no token and nothing about the machine.

**Catalogs.** The Local AI registry's catalog, and any of your own: `afk local sources add lab https://example.org/catalog.json "Lab cards"` or a file path. A catalog of your own has to be in the registry's catalog format (`local-ai-registry/catalog/4`); AFK checks the sha256 it carries the same way. You can add up to 16.

### Catalog recipes

With a catalog on, `afk local models` adds its recipes for this machine's GPUs:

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

The [Local AI registry](https://github.com/sybil-solutions/local-ai-registry)'s catalog is MIT licensed. Each of its recipes is one model on one GPU card with the exact engine image, weights revision and settings it ran with, and the run behind it: the registry's own run that checked it loads, chats, reasons, calls tools, holds its context and decodes at 15 tok/s or more; an older run that checked loading and chat only; or numbers its publisher reported. The basis column says which.

AFK matches each GPU that counts to one of the registry's cards the way the registry's own SDK does: by name, a laptop GPU only to a laptop card, and memory within 2 GB (a tenth of the card's size for a GPU that uses the machine's memory, such as a DGX Spark, which shows less than its 128 GB). A name followed by a variant word is another card: an RTX 2080 SUPER isn't the registry's RTX 2080, and an Apple M4 Pro, Max or Ultra isn't its M4. `lspci` names an AMD card by its chip and every card it is sold as (`Navi 48 [Radeon RX 9070/9070 XT/9070 GRE]`); AFK takes the one of those the registry has with this memory, and says it picked it by memory. When two of them fit equally, it names both and matches neither. Then it checks each of that card's recipes against what [`afk local hw`](#this-machines-hardware) read:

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

A recipe **fits**, has its **GPU busy** (it fits the machine, but other programs use the card's memory now), **needs setup** (a newer driver, or container support), or **doesn't fit**. **fits?** is a recipe that passed every check AFK could make, with one it couldn't (the driver's CUDA version unread, say); the check says "not checked". The speed is from the run the basis names: the registry's run on this card, the publisher's report, or, for an estimate, the run on the other card; `(here)` after the speed means `afk local bench` measured it on this PC. The agents column is yes when the recipe passed the tool-call check and has 64K or more of context; AFK only sends agent CLIs to those. `★` marks the registry's picks for the card; the legend names it only when a row has one. `afk local models <model or recipe>` shows every check of one; `--all` adds recipes for more cards than this machine has; `--json` prints the whole list ([JSON](../reference/json.md#local-models-afk-local-models2)).

A GPU the registry has no card for gets the recipes of up to two cards of its kind: the same vendor, the same NVIDIA generation (from its compute capability), a laptop card only for a laptop GPU, and no more memory than it has. Each says "AFK estimate from <card>": it ran there, not on yours. A GPU whose generation isn't known borrows nothing; nor do AMD and Intel GPUs yet, whose images are built per generation, which AFK doesn't read.

Every name and note in the catalog is shown with control characters removed: its sha256 shows the file arrived whole, not who wrote it.

A catalog that is on is downloaded the first time `afk local models` runs: the registry's from its GitHub repository or, if that fails, `local.sybilsolutions.ai`, and yours from its address. Each is kept in AFK's cache folder. AFK checks the sha256 the catalog carries before keeping it; one that fails never replaces the one kept. `afk local catalog` says which catalogs are kept and `afk local catalog update [id]` downloads them again; `u` on the Models view and **Read sources again** in the web UI do the same, and read Hugging Face's list again too. The control panel and the web UI never download anything on their own.

To download a recipe's weights, or a model into Ollama or llama.cpp, see [models](#models) below.

### Any GGUF model on Hugging Face

`afk local search` looks on Hugging Face for any GGUF model (the Hugging Face source has to be on):

```
afk local search qwen3 coder          # GGUF repos for the words, most downloaded first
afk local search Qwen/Qwen3-8B-GGUF   # each quantization in the repo and how it fits here
```

For a repo, AFK reads its file list and the header of one model file: only the first megabytes, never the weights (a split file counts once, with all its parts; vision projectors, importance matrices and vocabulary files are left out, and so are draft heads and older copies a repo keeps beside the model (files in an `MTP`, `draft` or `old` folder, or named `mtp-…`, `draft-…` or `…_old`; a repo with nothing but such files shows them), and a file whose header says it isn't a model is passed over for the next). The header gives the model's layers, KV heads and head size, so the KV cache at 64K of context is worked out rather than guessed: 2 × layers × KV heads × head size × context × 2 bytes, as llama.cpp keeps it (f16). A file converted for DeepSeek's latent attention says one KV head of the latent's size, counted as llama.cpp keeps it without flash attention (with it, less). Layers without KV heads, the recurrent layers of a hybrid model, add nothing. Each quantization's size is its file's size on Hugging Face. The need is weights plus KV cache plus about 600 MB for llama.cpp, against what the GPUs have free less 512 MiB each, and system memory less 4 GiB. On a GPU that uses the machine's memory (a Mac, an AMD integrated GPU) there is one pool: the machine's available memory less 1 GiB, since what other programs hold is already out of that figure on Linux, and less 2 GiB on a Mac, where the figure counts pages macOS would have to take back from programs:

- **fits on GPU**: all of it on the GPU at 64K.
- **experts on CPU**: a mixture of experts whose experts (their share is read from the header's tensor table) go to system memory and the rest to the GPU; it runs, more slowly.
- **CPU offload**: more than the GPU has, within GPU and system memory together; some layers run on the CPU, slowly. When it would fit on the GPU at a shorter context, AFK says up to which.
- **memory in use**: more than is free now, but within what the machine has (its GPUs' and its own memory, less the reserves). The model isn't too big for the machine; other programs hold the memory. AFK says how much is free and, when it would fit now at a shorter context, up to which. Closing programs and searching again shows the change. On a Mac the fit carries a note, since macOS also holds the GPU to a share it doesn't report. When AFK couldn't read how much memory the machine has, such a model reads unknown.
- **too big**: more than the machine's GPU and system memory together, whatever is free.

A model trained for less than 64K is checked at what it was trained for; the report says so and names that context in its header. Sliding-window layers are counted at the full context, so such a model needs less than shown. Only a model that fits on the GPU (or with its experts on the CPU) at 64K, and whose chat template handles tools, is marked for agents. On a GPU whose memory use AFK can't read (some AMD cards), a fit that needs that GPU says unknown, with what it would be if the card were idle. Every figure is AFK's estimate; `afk local pull <repo>:<QUANT>` downloads one into llama.cpp and loads it once to measure the real one. `--ctx` checks another context, `--rev` another branch or commit, `--json` prints `afk-local-search/1` ([JSON](../reference/json.md#local-search-afk-local-search1)). `HF_TOKEN` is sent when set, for gated repos; without it, a gated repo is reported as gated (Hugging Face hides its files' hashes), and one Hugging Face refuses outright may be gated, private or missing, as Hugging Face answers the same for all three. Two files with one quantization's name (two models, or two folders, in one repo) get no pull command, since `repo:QUANT` can't say which. `s` on the Local tab's Models view and **Search Hugging Face** on the web UI's Setup → Local models (manage level, as it downloads with the machine's token) do the same.

## Engines

`afk local engines` shows the inference engines AFK knows (Ollama, llama.cpp, LM Studio, Strata, KoboldCpp, Lemonade and MLX): whether each is installed, its version and how it was installed (its vendor's script, Homebrew, winget, a system package, mise), the build for this machine's GPU, the service that runs it, whether its server is running, whether it has the Messages API, its models and where it keeps them. The Local tab's Engines view and the web UI's **Setup → Engines** show the same.

```text
afk local engines [--json]
afk local engine add <engine> [--method script|brew|winget|uv|download|manual] [-y] [--dry-run]
afk local engine update <engine> [-y] [--dry-run]
afk local engine remove <engine> [-y] [--dry-run]
afk local engine start <engine>
afk local engine stop <engine>
afk local engine service <engine> on|off [-y] [--dry-run]
afk local engine url [add|rm <address>]
```

**Installing.** `add` installs an engine the way its vendor says to, the first of the vendor's ways this machine can run, or the one `--method` names:

| Engine | Ways, in the vendor's order |
|---|---|
| Ollama | its Linux install script (`https://ollama.com/install.sh`, needs root), Homebrew on macOS, winget on Windows |
| llama.cpp | its install script (`https://llama.app/install.sh`, no root: one program, `llama`, in `~/.local/bin`), Homebrew, winget |
| LM Studio | its install script on Linux and macOS (`https://lmstudio.ai/install.sh`, no root: llmster, LM Studio without its desktop app, in `~/.lmstudio`, with `lms` in `~/.lmstudio/bin`, which the script adds to your shell's PATH), winget on Windows (the desktop app) |

| Strata | its install script on Linux and macOS (`https://github.com/Niko1221/Strata/releases/latest/download/install.sh`, no root: it checks the download against the release's checksum and signature and links `~/.local/bin/strata`). On Windows AFK shows its PowerShell line |
| KoboldCpp | it has no installer, only one program per system: AFK downloads it over https to `~/.local/bin/koboldcpp` (Linux x86-64, Apple silicon). Its vendor publishes no checksum, and AFK says so before you agree. On Windows AFK shows the download line |
| Lemonade | a system package or an installer on every system (snap or a PPA on Linux, an MSI on Windows, a `.pkg` on macOS), each of which sets up its own service: AFK shows the vendor's steps and runs none |
| MLX | `uv tool install mlx-lm`, on Apple silicon only |

A way AFK only shows is `--method manual`: `afk local engine add lemonade` prints the steps and says it runs nothing. Once you have installed the engine yourself, AFK finds it like any other.

The rules are the ones for [installing a CLI](../reference/cli.md#afk-harness): AFK shows what it will run and asks once. A vendor's script is downloaded and kept, shown with its address and sha256, checked again before it runs, and run only after a yes; `-y` runs one only with `--method script`. A way that needs root (Ollama's Linux script) runs in your terminal, where sudo asks for your password itself; AFK never sees it, and won't run it with `--json` or without a terminal. AFK never installs GPU drivers or CUDA.

**The build.** llama.cpp's installer probes the GPU itself (CUDA, then ROCm, then Vulkan, then CPU). AFK says before the install which build this machine should get and why, from [what it read](#this-machines-hardware): CUDA for an NVIDIA GPU that counts, ROCm for an AMD one, Vulkan for another GPU, CPU when none counts. For anything but CUDA it tells the installer to skip the builds before it (`SKIP_CUDA=1` and so on). After an install, `afk local engines` says which build the installer left, when its files show it.

**Engines AFK didn't install** are left where they are. AFK keeps a note of each engine it installs in its state folder, with the program's size and time, so one reinstalled by hand since isn't taken for AFK's. `update` and `remove` act only on an engine AFK installed: `update` runs the vendor's script again, or `brew upgrade` or `winget upgrade`, and `remove` deletes it. For any other engine (a system package from pacman, apt or rpm, mise, Homebrew or a script you ran yourself) `update` says the command to run and runs nothing, and `remove` says how to remove it.

**Running.** `start` starts the engine's server in the background, on `127.0.0.1` only (llama.cpp's `llama serve` on port 9931, in router mode, which loads models when asked; `llama-server` for a Homebrew or winget install; `ollama serve` with `OLLAMA_HOST=127.0.0.1:11434`), with its log in AFK's state folder. `stop` stops a server AFK started, and nothing else. A system service is the system's: for Ollama's `ollama.service` AFK says `sudo systemctl start ollama.service` and never runs it. `service llama.cpp on` writes a user service (`~/.config/systemd/user/afk-llama-cpp.service` with systemd, or a launchd agent on macOS) that starts the server when you log in and restarts it if it fails; Turning it on again restarts a running server, so it runs the command line just written. `off` stops it and removes the file. Ollama brings its own service, so AFK writes none for it.

**LM Studio** runs its server inside its own daemon (the desktop app, or llmster), so AFK keeps no process for it: `start` runs `lms server start --port <port> --bind 127.0.0.1`, which starts the daemon if it isn't running, and `stop` runs `lms server stop`. AFK starts it on 1234, where routing looks for LM Studio, whatever port LM Studio kept from an earlier start (LM Studio keeps the last port it was asked for, even when that start failed because the port was taken); `afk local engines` reads the port LM Studio was last set to (its `.internal/http-server-config.json`), so a server you started on another port shows there. AFK stops only a server it started: it keeps the daemon's pid and start time from LM Studio's `.internal/http-server.json` (written once per daemon, not per server start) and the socket the server listens on (read from `/proc/net/tcp` on Linux), so a server started later (after LM Studio quit, the machine restarted, or the server was stopped and started again in the same daemon, which opens a new socket) isn't taken for AFK's. `afk local engines`, the Local tab and **Setup → Engines** say "started by AFK in LM Studio's daemon" beside a server AFK started. Where AFK can't read which process or socket runs it (macOS, say), it says so and leaves stopping it to you (`lms server stop`). `stop` stops the server, not the daemon, so models LM Studio loaded stay in memory until its own idle time unloads them; `lms daemon down` stops llmster. Under `afk host` as a user service, the daemon gets a systemd scope of its own, so it keeps running when `afk host` stops. A server that asks for an API key counts as running (and as up when AFK starts it), though AFK can't list its models then. AFK finds `lms` on PATH or in `~/.lmstudio/bin` (or the folder `~/.lmstudio-home-pointer` names), reads its version from `lms daemon status` (which starts nothing; no version shows while the daemon is down), and finds its models where LM Studio's settings put them (`downloadsFolder`), else `~/.lmstudio/models`. `remove` never deletes LM Studio, however it was installed, since its folder holds your LM Studio settings (and, unless you moved them, your models): it says how and where your models are. `S` and `service` don't apply: LM Studio starts with your log-in from its own settings.

**Strata and KoboldCpp** need a model chosen before they serve, so AFK doesn't start them: `afk local engine start strata` says to run `strata launch`, which picks the engine build for your GPU and a model and downloads both. AFK finds the server once it runs. `afk local pull`, `load` and `bench` work with Ollama, llama.cpp and LM Studio; for any other engine they refuse `--engine` and say so. KoboldCpp unpacks itself (over 400 MB, about four seconds) every time it runs, so AFK asks it for its version once and keeps the answer until the file changes. KoboldCpp listens on every network interface unless told otherwise, so the start command AFK shows has `--host 127.0.0.1`. KoboldCpp and Lemonade answer some of Ollama's API too; AFK tells each apart by a call only it has (KoboldCpp's version, Lemonade's `/v1/health`) and doesn't list the `inactive` placeholder KoboldCpp shows while it holds no model. An engine counts as running only when an engine's API answers on its port, or AFK started the server itself: another program that answers the health path there doesn't make it so, and the engine's row says the port answers as something else. Lemonade is asked at its own `/live`; with `LEMONADE_API_KEY` set it shows as running with a note that AFK can't list its models. An engine that answers lists its models in `afk local models` even when AFK can't find its program. Models held by an engine AFK doesn't load models in (anything but Ollama, llama.cpp and LM Studio) are listed without a load hint: AFK routes to them and leaves loading to the engine. MLX's server doesn't say what it is, so `afk local engine start mlx` first makes sure nothing else holds the port (AFK refuses to start any engine onto a port another program listens on), then counts MLX as up once the server it started answers and has stayed up for two seconds. It stops only a server it started itself, so for these it names the engine's own command.

**MLX** (`mlx_lm.server`) has the OpenAI chat API only. AFK starts and lists it, but agent CLIs need the Messages API, so its models show as needing a gateway; LM Studio runs MLX models and has that API.

**An engine of your own.** For a server AFK doesn't know by name, give AFK its address: `afk local engine url add http://127.0.0.1:8081` (or `a` on the Engines view). It has to be on this machine. Give the address up to the port and nothing after it: AFK adds `/v1` itself. AFK then looks there beside the usual ports, and routes to its models when it has the Messages API. `localhost` and `127.0.0.1` count as the same address. `afk local engine url` lists the addresses and `url rm` removes one; they are `urls` under [`[local]`](../reference/configuration.md#local).

A server AFK starts, from the CLI, the control panel or the web UI, keeps running after the command, the panel or `afk host` exits, so a model stays loaded for the next prompt. `afk local engine stop <engine>` stops it.

Neither server asks for a key. `llama serve` also answers any web page's request (it allows every origin), so a page open in your browser can reach `127.0.0.1:9931` while it runs (Ollama only lets pages on this machine in by default). Stop the server when you don't use it if that matters to you.

The router finds a running engine on its usual port as before, so a model the engine serves can take routes. `local.installs = off` (or `AFK_LOCAL_INSTALLS=off`) turns installing, updating and removing engines off on a locked-down machine; starting and stopping still work. `--json` prints `afk-local-engines/1` ([JSON](../reference/json.md#local-engines-afk-local-engines1)).

## Models

`afk local pull` downloads a model into an engine AFK found running, then loads it once to see whether it fits. `afk local load` makes that check for a model already there, and `afk local rm` deletes one.

```text
afk local pull <model> [--engine ollama|llama.cpp|lmstudio] [--ctx N] [--no-check] [-y] [--dry-run] [--json]
afk local load <model> [--engine ollama|llama.cpp] [--ctx N] [--keep] [-y] [--json]
afk local rm <model> [--engine ollama|llama.cpp] [-y] [--dry-run] [--json]
afk local pulled [--json]
```

`<model>` is an Ollama name (`qwen3:8b`, or `ollama:qwen3:8b` to be sure), an LM Studio model (`lmstudio:qwen/qwen3-8b`, or any name with `--engine lmstudio`; `@q4_k_m` picks a quantization), a GGUF repository on Hugging Face for llama.cpp (`ggml-org/Qwen3-0.6B-GGUF:Q8_0`; without `:QUANT` llama.cpp takes `Q4_K_M` or the first file), or a recipe key from `afk local models`. `--engine` settles a name that could be either.

**Into an engine.** AFK asks the engine's own server to download: Ollama's `/api/pull`, and llama.cpp's router (`llama serve`), which keeps models in the Hugging Face cache. The engine's server must be running (`afk local engine start <engine>`); LM Studio's `lms get` needs none. AFK shows what it will download and asks once; `-y` skips the question. Without a terminal, or with `--json`, `-y` is needed.

**LM Studio.** AFK downloads with `lms get`, which shows its own progress and starts LM Studio's daemon itself, so the server needn't be running. A name is a model (`owner/name`, or a word to search for), with `@quant`, or a `https://huggingface.co/` link; anything else is refused. In a terminal without `-y`, LM Studio shows what it found and asks too. With `-y` (or `--json`, or no terminal) AFK passes `--yes`: when a name matches several models, LM Studio takes its first pick, and an LM Studio Hub name can also be a preset or plugin, which `--yes` installs. AFK makes no load check in LM Studio, since LM Studio doesn't say how it places a model on the GPU (`lms load --estimate-only <model>` shows its own estimate), so `afk local load` and `afk local rm` don't take LM Studio models (delete them in LM Studio's My Models). `afk local pulled` lists the models LM Studio has while its server runs (every downloaded model, through its `/api/v1` REST API on LM Studio 0.4 and newer; on older ones, what its OpenAI API lists). LM Studio loads a model at the context it is set to (8K unless you changed it), too little for Claude Code, which sends more than that with its first request: set a model's context in LM Studio, or load it with `lms load <model> --context-length 65536`, before you route to it.

**The check.** After a pull, and for `afk local load`, AFK loads the model with no prompt, so no tokens are generated, at 64K tokens of context (`--ctx` changes it; a model trained on less gets its own most), reads how much memory went to each GPU and how much to the CPU, and unloads it again. `--keep` leaves it loaded, and a model that was already loaded stays loaded. Ollama loads a model again when a request asks for another context, and a routed run (Claude Code through Ollama's Anthropic API) asks for none, so it gets Ollama's default. So for Ollama a model that stays loaded after the check is loaded once more at that default context (with `--keep`, until it is unloaded or Ollama stops), and a routed run finds it ready. It says the model **fits on the GPU**, **spills to the CPU** (it runs, but slowly) or **runs on the CPU only**, with the sizes. For Ollama the figures are `size` and `size_vram` from `/api/ps`; for llama.cpp they are the router's per-device memory for the model, its context and its compute buffers. llama.cpp always keeps a little in system memory, even with the whole model on the GPU (the token embeddings and a host buffer), and doesn't say how many layers it put on the GPU. So for llama.cpp AFK shows the system memory beside the GPU figure, and says the model **fills the GPU** when a GPU had under 1 GiB left after the load, where some layers may have stayed on the CPU. A model the engine doesn't have, a check that was cancelled, or one that stopped before the load (the server couldn't be restarted, say) leaves the last check as it was. AFK keeps each check in its state folder: the Local tab's Engines view, `afk local engines`, `afk local pulled` and the web UI's **Setup → Engines** show it as "measured on this PC", with the time. `--no-check` skips it.

llama.cpp takes a model's context from a preset. AFK keeps its own preset file (`llama-presets.ini` in AFK's state folder), with one section per model it checked (`ctx-size` and `load-on-startup = false`), and once the file exists it starts `llama serve` (or `llama-server`) with `--models-preset` pointing to it; the file stays, with no models in it at worst. When a check needs a new or changed preset, AFK restarts the server it started so the server reads it, which unloads the server's other models: `afk local load` asks first (`-y` says yes), and `afk local pull` asks with the download. AFK's user service is written again first, so its command line has the file too. After the restart AFK checks that the server took the preset, and says so if it didn't (a build older than `--models-preset`). A llama.cpp server AFK didn't start keeps running as it is; AFK writes the model's preset and says to start it with `afk local engine start llama.cpp`, or to add `--models-preset <file>` to how you start it. AFK remembers which presets changed since llama.cpp last started, so a server that hasn't read the new context yet is restarted before a check rather than measured at its old context. A preset that changes while the server starts (another `afk local load`, say) stays marked as unread, because the server may have read the file before the change. If `afk local engine service on` fails, AFK puts the old unit file back, starts the unit again if it was running, and stops it (and disables it, if it wasn't enabled) if it was off. A server you started yourself can't be restarted by AFK. If llama.cpp stops or restarts while a check waits for its model to load (another `afk local load` restarting it, say), the check says so and asks you to run it again. Newer llama.cpp builds show, in `GET /models`, the preset each model runs with (AFK's file with the server's own flags over it), and read their presets again on `GET /models?reload=1`. AFK asks for that and goes by what the server then says it holds, even for a model the server first found in its cache (it still lists that one as `cache`). Reading presets again unloads every loaded model whose preset changed, so when that would unload another model, AFK asks first (`-y` says yes). If that's still another context (most often a `-c` of its own, which wins over the preset), whether or not AFK just changed the preset, the check stops before loading anything and names the context the server runs, so `afk local load <model> --ctx <that>` checks it there. With an older build the load is the proof: a load near the preset's context counts as read; a load at another context stops the check, saves nothing, and says the same; a load that reports no context is kept without one, and AFK keeps treating the preset as unread.

**A recipe's weights.** For a recipe key, AFK downloads the weights the recipe names, at the revision it pins (a branch name is read as the commit it points to now, and that commit is what AFK keeps), from Hugging Face into the Hugging Face cache, in its usual layout (`models--<org>--<name>/blobs` and `snapshots/<revision>`), so vLLM, SGLang and llama.cpp find them there. The cache is the first of `LLAMA_CACHE`, `HF_HUB_CACHE` (or `HUGGINGFACE_HUB_CACHE`), `HF_HOME/hub`, `$XDG_CACHE_HOME/huggingface/hub` and `~/.cache/huggingface/hub`. Before it asks, AFK says how much there is to download and how much is free, and stops when that would leave less than 2 GiB. Each large file (kept in Git LFS) that AFK downloads is checked against the sha256 Hugging Face lists for it, and one that doesn't match is deleted, never kept; a small file kept in git is checked by its size. A blob already in the cache under its sha256 name is hashed and used only when it matches; one that doesn't is downloaded again. Where the cache's disk can't hold symbolic links (Windows without the right), each file is copied into its snapshot, and the free-space check counts that copy too, also for a file whose blob is already in the cache. A file already in a snapshot that AFK didn't put there is used only when its sha256 matches; otherwise AFK stops and leaves it. A revision AFK pulled into one cache isn't pulled again into another (after you change `HF_HOME`, say): keep using the first cache, or point the cache back and remove it there with `afk local rm` first. AFK says so before it shows the plan or asks anything. The same folder reached through a link counts as the same cache, and AFK records where it really is, so the weights stay removable after the link is gone. A download that stops, or gets no byte for two minutes, is resumed the next time (a llama.cpp router pull that sends no word for five minutes is given up on too). Ctrl+C stops a pull cleanly (a second Ctrl+C stops at once), so another pull or `afk local rm` can start right after. `HF_TOKEN` (or `HUGGING_FACE_HUB_TOKEN`) is sent for a gated repository.

**Removing.** `afk local rm <model>` asks the engine to delete it (Ollama unloads it first, so its memory is freed). For a recipe, AFK goes by its own record of what it pulled for that recipe (an older revision too, if the catalog has moved on since), and deletes only the files it put in the cache itself (it keeps a list in its state folder), and only once no other recipe it pulled them for needs them. A blob another snapshot still links to stays, and so does any file another tool put there. A download a stopped pull left half done goes too, even when the pull stopped in its first file; another revision's unfinished download stays. A recipe the catalog no longer lists can still be removed by its key, from AFK's record.

**Load times.** AFK times the loads it makes, from asking the engine to the model being ready: `afk local load`, and the load before an `afk local bench` of a model that wasn't loaded (for Ollama, the `load_duration` it reports for the bench's warm-up; a few milliseconds there means Ollama already had the model, and nothing is kept). The check right after `afk local pull` isn't kept, since it reads the file the download just put in memory and is faster than later loads. AFK keeps the last five per engine and model in `local-loads.json` in its state folder, and routing uses the median of the latest three ([below](#warm-and-cold-models)). `afk local load` and `afk local bench` say how long the load took; `afk local pulled`, the Local tab's Models view and the web UI's **Setup → Local models** show it as "the median of the last N loads AFK timed here". A load from the page cache is fast and one off disk after a reboot slower, so the figure moves with how you use the model. `afk local rm` forgets a model's load times.

`afk local pulled` lists each engine's models with AFK's check of each, and the recipe weights AFK pulled. `local.installs = off` turns `pull` and `rm` off; `load` still works. `--json` prints `afk-local-pulled/1` ([JSON](../reference/json.md#local-pulls-afk-local-pulled1)).

## Running a recipe in a container

`afk local run` starts a catalog recipe the way its publisher tested it: in its container image, with docker or podman on this machine. A docker or podman that sends its commands to another machine (a `DOCKER_HOST`, `CONTAINER_HOST`, docker context or podman connection on another host) is passed over, since the GPU and the weights AFK checked are here; a socket, or `tcp://` or `ssh://` to this machine (Docker on WSL, a podman machine), counts as this machine.

```text
afk local run <recipe> [--runtime docker|podman] [--port N] [--dry-run] [--no-wait] [--wait 30m] [--hf-token] [--gpu-memory F] [--json] [-y]
afk local stop <recipe>
afk local ps [--json]
```

Pull the recipe's weights first (`afk local pull <recipe>`); `run` says so when they aren't there, and `--dry-run` shows the plan anyway with a note that they're missing. AFK then shows the image, the server's address, the weights it mounts, any flag it leaves out, what already holds GPU memory (each program's name and its share, from `nvidia-smi`), and the whole command, and asks once (`-y` says yes; `--dry-run` only shows it). It pulls the image, starts the container detached as `afk-<recipe>`, and waits until the server answers `GET /v1/models` (up to `--wait`, 30 minutes by default, as loading weights and compiling can take a while; `--no-wait` returns at once). A container that stops while AFK waits, or doesn't come up in time, is removed, and its last lines are shown. vLLM recipes ask vLLM for a share of each GPU's memory (`--gpu-memory-utilization`, 0.9 unless the recipe says otherwise), and vLLM stops at start when less than that is free. AFK reads each GPU's free memory first and refuses with the numbers when it isn't enough; `--gpu-memory 0.8` (any share from 0.05 to 0.98) asks for less instead, as long as the model and its cache still fit. A container runtime that doesn't answer for a moment doesn't count as a stop. One `afk local run` or `afk local stop` of a recipe acts on its container at a time: a second one, from another terminal, the TUI or the web UI, says the first is still going and changes nothing. A stop removes the container AFK started by its ID, never a later one of the same name. A stopped container left from an earlier run is removed before the new one starts, and only while it is still stopped, so a container of that name that something else started meanwhile stays. A container that can't be removed after a failed start keeps its record, so `afk local stop` can try again.

AFK runs a recipe only when every part of its launch is one it knows to be safe on a desktop:

- The image is pinned by digest (`name@sha256:...`), from a registry (never a podman transport such as `dir:` or `oci-archive:`, which would read a path on this machine, and never a registry named by a loopback, private or link-local address, or by `localhost` or a name ending in `.localhost`, `.local` or `.internal`, which would have the container daemon send requests there. The check reads the name as written; it doesn't look a name up).
- It's for an NVIDIA GPU, on one machine. The GPU is passed with `--gpus all` (docker) or the CDI device `nvidia.com/gpu=all` (podman).
- Its server's port is published on `127.0.0.1` only: the recipe's own port when it's free, else a free one (`--port` picks one). A recipe's `--network host` (or `bridge`) is left out for that reason, so the server isn't reachable from the network; any other network mode (`none`, a named network, another container's) is refused, since AFK couldn't keep it.
- The weights are mounted read-only from AFK's Hugging Face cache: only the repo's own folder (`models--<org>--<name>`) for a recipe that reads a cache, so the container can't read your other models, or each file of the pulled snapshot for one that reads a plain folder. Weights a recipe names by branch run at the commit AFK pulled for that branch.
- Its flags come from a short list: `--shm-size`, `--ulimit` (memlock, stack, nofile), `--cap-add IPC_LOCK` or `SYS_NICE`, `--cap-drop`, `--security-opt no-new-privileges`, `--workdir`, `--entrypoint`, `--user root`, `--memory`, `--cpuset-cpus`, `--oom-score-adj`.
- A file the recipe puts in the container (a patch, say) is written only when it matches the sha256 the recipe gives.
- The host's IPC and `/dev/shm` stay the host's: a recipe's `--ipc host` is left out, and the container gets a `/dev/shm` of its own (the recipe's size, else 16 GiB).
- A recipe that asks for a Hugging Face token (`HF_TOKEN`) gets yours only with `--hf-token` (`--hf-token=false` keeps it off), since the image is a third party's code with network access. It's passed through the environment rather than the command line, so it doesn't show in a process list.
- Each weight file mounted for a plain-folder recipe must be a link into its repo's blobs in AFK's cache; one that leads elsewhere stops the run.

Anything else is refused with the reason: `--privileged`, a folder AFK doesn't know, another capability, several machines, an image built from source, preparation steps, or a host run (a recipe that runs on the machine itself). The container is named `afk-<recipe>-<hash>`. A container of the recipe that is still running stops a second `run`; a stopped one is removed after you say yes (the question names it), and `--dry-run` changes nothing. With podman on an SELinux system, the mounted weights may need `container_file_t` labels, which AFK doesn't change. Routing finds the server where AFK published it, also on a port it doesn't look at by default, and `afk local stop` removes the container (or, when it already went away, AFK's record and files of it). The Local tab's Engines view lists the containers AFK started after the engines (`s` stops one, `b` times it with [`afk local bench`](#how-fast-it-runs-here)), and so does the web UI's **Setup → Engines** (Stop needs the manage level; starting one runs in a terminal, since it pulls an image). `local.installs = off` turns `run` off.

## How fast it runs here

`afk local bench` times a model on this machine: how fast it reads a prompt and how fast it writes. It's something you start; nothing runs it for you, because unlike the check after a pull it generates tokens, so the GPU is busy while it runs (a minute or so for most models).

```text
afk local bench <model> [--engine ollama|llama.cpp|lmstudio] [--prompt N] [--tokens N] [--runs N] [--json]
afk local bench <recipe> [--prompt N] [--tokens N] [--runs N] [--json]
afk local bench --engine <engine>
```

`<model>` is named as for `afk local pull` (`lmstudio:<key>`, or `--engine lmstudio`, for an LM Studio model); a recipe key benches the recipe's server that `afk local run` started (it must be running). With `--engine` alone, in a terminal, AFK lists the engine's models and asks which.

A bench first sends a short request, so loading the model isn't timed. Then it makes `--runs` runs (default 2), each reading a fresh prompt of about `--prompt` tokens (default 4000, about one short agent turn; each starts differently, so a prompt cache can't skip the reading) and writing `--tokens` tokens (default 256). It shows the medians: tokens a second writing (decode) and reading the prompt, and the time to the first token. Ollama and llama.cpp report their own timings, which AFK uses. LM Studio, vLLM and SGLang don't, so AFK times their stream: from sending to the first token for the prompt (which then includes the request's own overhead), and from the first token to the last for writing, over the token count the server reports; the result says it was timed by AFK. AFK asks the server to keep writing to the end (`ignore_eos`) where it takes that; Ollama doesn't, so a model that stops after fewer than 16 tokens gives no figure. For llama.cpp, a run whose prompt came mostly from its cache gives no reading figure. A run counts only when the server says it finished (Ollama's `done`, a `finish_reason` or `[DONE]`): an answer cut off midway, or an error the server sends in the stream, ends the bench with no result. A server that sends nothing for 10 minutes is given up on.

Ollama runs the model at the context AFK last checked it at (`afk local load`), or at just enough for the prompt when AFK hasn't checked it; a model already loaded at a context that holds the prompt keeps that context, and one loaded for good stays so. A model that wasn't loaded is loaded for the bench, which can push other models out of memory, and unloaded after, also when the bench fails or is stopped; one that was loaded stays loaded. One bench or `afk local load` (or the check after `afk local pull`) uses a model at a time: a second one says the first is still going and does nothing, since one could unload the model the other is timing, and two benches would each measure half the GPU. Ctrl+C stops a bench and keeps nothing. LM Studio needs 0.4 or newer (AFK uses its `/api/v1` REST API to see what is loaded) and a server that doesn't ask for an API key. A model LM Studio hasn't loaded is loaded at just enough context for the prompt and unloaded after (AFK names the instance when it can't unload it). LM Studio names an instance only when its load succeeds, so after a load stopped with Ctrl+C (or one that ran out of time) AFK waits up to 30 seconds and unloads the new instance of the model that load left; after a load LM Studio refused, a new instance may be another program's, so AFK only names it; one loaded at a context that holds the prompt is timed as it is and stays loaded; one loaded at a smaller context is left alone, and the bench says so (`lms unload <model>` frees it). Embedding models aren't benched. An untagged Ollama name is benched as `:latest`, as Ollama lists it, and `afk local rm` forgets a model's bench with the model.

AFK keeps the last bench of each model in its state folder (`local-bench.json`). `afk local pulled`, `afk local engines`, the Local tab's Engines view and the web UI's **Setup → Engines** show it as measured on this PC, with the time. For a recipe, `afk local models`, the Models view and **Setup → Local models** show the measured speed in place of the catalog's figure, marked `(here)` (the Models view says "speed measured here"), and say what the catalog's figure was. `afk local pulled` lists every recipe AFK benched, one for another card too, and a running recipe's row in the Engines view and **Setup → Engines** shows its speed. `--json` prints `afk-local-bench/1` ([JSON](../reference/json.md#local-bench-afk-local-bench1)).

## Running a vLLM recipe natively

A recipe made for vLLM's own image (`vllm/vllm-openai:vX.Y.Z`, pinned by digest, whose command is `vllm serve`) can also run without a container, on Linux:

```text
afk local run <recipe> --native [--port N] [--dry-run] [--no-wait] [--wait 30m] [--hf-token] [--gpu-memory F] [--json] [-y]
afk local vllm [--json]
afk local vllm rm <version>
```

AFK keeps one Python environment per vLLM release under its data folder (`$XDG_DATA_HOME/afk/vllm/<version>`, else `~/.local/share/afk/vllm/<version>`), so a recipe runs the vLLM release its image carries. vLLM's own version is pinned; its dependencies (PyTorch, transformers and the rest) are resolved when it is installed, so they can be newer than the image's. The first `--native` run of a release installs it the way vLLM's install guide says, with a recent [uv](https://docs.astral.sh/uv/getting-started/installation/) on `PATH`: `uv venv --python 3.12 --seed --managed-python <dir>`, then `uv pip install vllm==<version> --torch-backend=auto` (uv picks the PyTorch build for this machine's driver). Some kernels (FlashInfer's) compile at the first start, which needs the CUDA toolkit's `nvcc`: AFK finds it on PATH, in `$CUDA_HOME`, `/usr/local/cuda` or `/opt/cuda` and points vLLM at it (`CUDA_HOME`, with its `bin` ahead of the environment's on PATH). vLLM's dependencies can install an `nvcc` of their own in the environment that is newer than the CUDA headers beside it, and kernels built with that one fail ("CUDA compiler and CUDA toolkit headers are incompatible"), so AFK never uses it. When a kernel build fails, the error AFK shows quotes the compiler's line, and the plan says so when there is none. That is several GB; AFK shows the commands first and asks once, and `--dry-run` shows them even before uv is installed. An install that fails or is stopped with Ctrl+C leaves no half-made environment, and the next run starts it again. One run at a time installs or starts on a release (until its server is recorded), and `afk local vllm rm` waits its turn too.

AFK then starts the recipe's own `vllm serve` arguments in that environment, in the background, with its output in `<state>/local-runs/<name>.log`. The run gets a folder of its own under AFK's state that holds what a container run would mount, at the same paths: a link to each weight file of a plain-folder model, a link to the one repo folder of AFK's Hugging Face cache for a recipe that reads a cache (`HF_HUB_CACHE` points there, so the rest of the cache stays out of reach), and the recipe's own files. Each path the recipe gives inside its container becomes that path in the run's folder; a recipe that names any other path in its container (a file inside its image, say) is refused, since outside the container it would be a path on this machine.

Outside a container a few more things are checked:

- The server answers on loopback only. AFK puts `--host 127.0.0.1 --port <port>` last on the command line (the recipe's own `--host` and `--port` are dropped), and sets `VLLM_HOST_IP`, `MASTER_ADDR`, `NCCL_SOCKET_IFNAME` and `GLOO_SOCKET_IFNAME` to loopback. A recipe that would listen or send in other ways is refused: Ray as the executor or data-parallel backend, `--uds`, `--headless`, data-parallel addresses and multi-port serving, several nodes (`--nnodes`, `--master-addr`), KV events, KV transfer or OpenTelemetry traces. The check reads options the way vLLM does: `--a_b` as `--a-b`, a prefix for the whole name, short names such as `-dpa`, and `--kv-transfer-config.key` as a key of `--kv-transfer-config`.
- Options that would reach this machine's files or code are refused: `--allowed-local-media-path`, `--allowed-media-domains`, LoRA adapters, `--download-dir`, and a `--config` file (AFK doesn't check its contents). `--trust-remote-code` is allowed but named in the plan, since the model repo's own Python then runs as you, with no container around it.
- The recipe's environment may only set vLLM, CUDA, NCCL, PyTorch, Triton and Hugging Face settings. Anything else (`LD_PRELOAD`, `PYTHONPATH`, `PATH`, `HOME`, ...) is refused, as are `VLLM_ALLOW_RUNTIME_LORA_UPDATING` and the cache and token paths AFK sets itself.
- The weights are already pulled, so vLLM runs with `HF_HUB_OFFLINE=1`. Your Hugging Face token reaches it only with `--hf-token`: otherwise `HF_TOKEN` is cleared and the token file `huggingface-cli login` keeps is out of its reach (`HF_TOKEN_PATH` points to a file that isn't there, and implicit tokens are off).
- The container's own settings (`--shm-size`, ulimits and the like) don't apply outside it, and the plan says so.

The same checks as a container run apply first: the recipe passes AFK's checks for container recipes, its weights are pulled, and a run of it that is still going stops a second one.

A native server that doesn't come up (or that you stop waiting for with Ctrl+C) gets SIGTERM and, five seconds later, SIGKILL; AFK shows its last lines and the root error vLLM logged. After Ctrl+C the run exits 130, as a container run does. If AFK can't stop it, the run keeps its record and `afk local stop <recipe>` tries again. `afk local stop <recipe>` stops a native run (SIGTERM to its process group, then SIGKILL after 30 seconds, so vLLM's worker processes go too; workers left behind by a server that died are found by their session and stopped as well). `afk local ps`, the Local tab and the web UI's **Setup → Engines** list it beside the containers, and routing finds its server as it finds a container's. AFK knows its process by its pid and start time, so a later program given the same pid is never stopped; when its start time can't be read the run shows as `unknown`, and AFK neither signals nor forgets it until it can tell. `afk local vllm` lists the environments AFK installed (`in use` while a server started on one runs) and `afk local vllm rm <version>` deletes one (not while a recipe runs on it: each server holds its environment for as long as it runs, so a run started from another AFK state folder counts too). `local.installs = off` turns `run --native` off too.

## How they are scored

A model the [benchmark catalog](../reference/benchmark-catalog.md) knows by its open-weights name takes the catalog's scores: `qwen3.6:27b` (Ollama), `Qwen/Qwen3.6-27B` (vLLM) and `qwen3.6-27b-instruct-q4_k_m.gguf` (llama.cpp) are all the catalog's Qwen3.6 27B. Any other model gets a flat estimate of 45, below every plan model, so it is picked only when you ask for it or `prefer = "cheap"` leans that way. The rules in [routing](routing.md) apply as they do to a free gateway model: low-risk work leans toward them, and reviews never go to one unless you allow free reviewers.

Local models have no effort setting, so the card shows `—` and `tab` does nothing on their row.

### Warm and cold models

A local model is **warm** when it is in memory now and **cold** when its engine would load it first. AFK reads that from the engine: Ollama's `/api/ps`, a llama.cpp router's status for each model, and LM Studio's `state`. An engine that serves the one model it was started with (vLLM, SGLang, a plain `llama-server`, TGI, LMDeploy) always has it loaded. Only chat models count; an embedding model an engine holds isn't listed. Ollama counts a model as warm at whatever context it holds it; a model another program loaded at a context of its own still loads again for a routed run, which asks for Ollama's default. Any other engine doesn't say, so its models' state is unknown, never taken as cold.

On a quick task (a typo, a version bump, one tool call), a cold model loses points, so a warm model or a plan model takes the task when there is one: 15 points when AFK never timed a load of it or the load took 3 seconds or more, and 3 when AFK timed it loading in under 3 seconds (still in the page cache). The Why panel lists it as `cold load on a quick task`, with the load time when there is one. Any other task pays nothing for a cold load, since loading is short next to the run. AFK shows only load times it measured here: a model it never timed says `load not timed yet`.

### Loaded for the task, unloaded after

A run on a local model holds it for as long as the run lasts, whether AFK runs it headless, in a session you work in, or for `afk serve`. When the last run on a model ends, AFK lets the model go after `local.idle` (10 minutes unless you set it; `off` leaves everything loaded):

- **Ollama** unloads it itself: AFK sets the model's `keep_alive` to the idle time when the run ends. A model Ollama already unloaded isn't touched, since asking for it would load it again.
- **llama.cpp's router** and **LM Studio** are asked to unload it once it has been idle that long.
- **A server AFK started** with `afk local run` (a container, or vLLM natively) is stopped, and AFK remembers how it started it.
- **A vLLM server started with `local.vllm_sleep = on`** is put to sleep instead (see below).

AFK only lets go of what it took: a model that was cold when the run began (AFK's run loaded it), one an earlier AFK run loaded and that is still waiting out its idle time, and the servers AFK started. A model you loaded yourself stays loaded unless you turn `local.idle_others` on, and AFK never stops a server it didn't start. A run that starts on the model before its time is up keeps it, and the clock starts again when that run ends; when runs overlap, whichever ends last lets the model go. A server is stopped only once no run uses it under any of its model's names. A server you `afk local run` counts as AFK's, so one you also use outside AFK is stopped once AFK's runs on it have been idle that long (stopping or running it again yourself drops the wait that was running then); `afk local run <recipe> --keep` starts one AFK never stops for being idle. `afk local ps` lists the ones AFK stopped beside the ones running. If AFK is killed during a run, the idle watcher (which runs while a run holds a model AFK lets go of) sees the run is gone within half a minute and counts it as ended, then unloads the model once it has been idle. For Ollama it sets the model's `keep_alive` to one minute at that point instead, so a model you started using yourself meanwhile isn't pulled from under you.

The unloading for llama.cpp, LM Studio and the servers AFK started is done by a small watcher AFK starts in the background (`afk local idle _watch`), which waits for the next model that is due, acts, and leaves when nothing is left. Its notes go to `idle-watch.log` in AFK's local-engines state folder. Ollama needs no watcher for its timer once a run lets go (Ollama keeps it), but while a run holds an Ollama model AFK loaded, the watcher runs too, so a run that is killed still has its model let go.

**Starting on route.** A server AFK stopped for being idle stays in routing: its models route as cold, and the card says `stopped · AFK starts it first`, with how long it took to come up last time when AFK timed it. When a route picks one, AFK starts the server again before the run, the same way as before (same port, runtime and options), and says so (`starting <recipe> again ...`, then `up after 48s`). The same goes for an engine AFK installed (`afk local engine add`) that isn't running, for example after a reboot: AFK keeps the models it saw on it while it ran, and starts it (`afk local engine start`) when a route picks one of them. An engine you installed yourself is never started for a route. `local.start_on_route = off` routes only to engines that run now. Two runs that pick the same stopped server start it once: the second waits for the first's start. A server that won't come up stops the run with its reason (`not enough GPU memory free`, say), and routing leaves it out from then on, until you start it yourself.

### When other programs use the GPU

Before it routes to a local model, AFK reads what the GPUs are doing, the same way as [`afk local gpu`](#who-is-using-the-gpu): four reads a second apart, while it asks the engines and the CLIs, so a route takes at most a few seconds longer the first time. Routes within 10 seconds of a read share it, across AFK processes too (the read is kept in `gpu-busy.json` in AFK's state folder). Beside a GPU with memory of its own, a GPU built into the CPU isn't read. Two things come of it:

- **A GPU other programs keep busy.** When programs other than AFK and the engines (a game, a render, another user's job) keep a GPU more than 30% busy over those three seconds, local work goes to a plan model or a gateway model instead, and the card says `local models passed over: the GPU is 78% busy with other programs (game.exe 78%)`. When nothing else can take the work, it runs on the local model anyway and the card says so (`nothing else could take it, so it runs here though the GPU is 78% busy with other programs ...`). That comes before a plan's extra usage, which is paid for. On NVIDIA each program's share comes from `nvidia-smi pmon`, never counted above the GPU's own three-second average. Where programs' shares aren't known (AMD, a Mac, NVIDIA listing compute programs only), the GPU's whole figure counts as other programs', but only when no engine is on that GPU and no AFK run uses a local model right then. Otherwise AFK can't tell whose work it is, and doesn't judge.
- **A cold model that may not fit beside them.** On a GPU with memory of its own, AFK works out the room a model could load into: the GPU's memory less what other programs hold. Memory Ollama holds counts as room, since it lets its idle models go for a new one; memory other engines hold doesn't. A cold model whose weights, plus a tenth for the engine's buffers, don't fit in that room (but would fit in the GPU's whole memory) is passed over, and the card says `big:70b may not fit now: it needs at least 44 GB and other programs leave 20 GB of GPU memory`. Such a model is still used when nothing else can take the work, after a busy GPU and before a plan's extra usage: the engine may split it with system memory, slower but running. The figure is a floor: the context cache comes on top, so a model that passes may still not fit. Only Ollama says how big its models are; other engines' models aren't judged, and neither are GPUs that share the machine's memory (Apple silicon, AMD APUs).

A model you pick yourself (`afk run --model`, a pinned route) is never held back. The card names only local models that would have ranked above the route picked. `local.busy_gate = off` reads nothing. `afk route --explain` prints the same under the choice, and `afk pools --json` has the read as `local_busy`.

**Letting vLLM sleep.** Stopping a vLLM server frees everything, but starting it again takes minutes (a small model took 38 s cold in vLLM's own measurements, a big one much longer). With `local.vllm_sleep = on`, `afk local run` starts vLLM recipes in sleep mode (`--enable-sleep-mode`, and `VLLM_SERVER_DEV_MODE=1`, under which vLLM serves its sleep endpoints). Once such a server has been idle for `local.idle`, AFK puts it to sleep at level 1 (`POST /sleep?level=1`): vLLM moves its weights to system memory and frees its GPU memory but for its CUDA context, and the server keeps running. Routing sees it asleep (`asleep · AFK wakes it first` on the card, with how long the last wake took once AFK timed one), and the next run on it wakes it (`POST /wake_up`, which vLLM measured at a quarter of a second for a small model and a few seconds for big ones) and says so (`waking <recipe>`, then `awake after ...`). Two things to know before turning it on: the machine needs free memory for the weights while the server sleeps, and `VLLM_SERVER_DEV_MODE` turns on vLLM's other development endpoints too, which any program on this machine can reach (AFK publishes the port on 127.0.0.1 only). That includes a web page open in your browser, which can send a `POST` to a loopback address without reading the answer, so a page could put the server to sleep or wake it. It applies to servers started after you turn it on; one started with `--keep` is never put to sleep. `afk local idle` lists the servers asleep. Waking takes back the GPU memory sleeping freed, which AFK reads from `nvidia-smi` as it puts the server to sleep: when other programs hold so much that it wouldn't fit, routing passes the server over like [a model that may not fit](#when-other-programs-use-the-gpu) (`waking it takes back 7 GB and other programs leave 3 GB`), and a run that still lands on it (nothing else could take it) says so before it tries, and when vLLM fails (CUDA out of memory) the error names the memory. A vLLM server found asleep that AFK didn't put to sleep gets no routes, since AFK doesn't know it may wake it.

`afk local idle` lists the models runs hold now, the ones waiting out their idle time (and what happens when it's up), and the servers AFK stopped. `--json` prints `afk-local-idle/1` ([JSON](../reference/json.md#local-idle-afk-local-idle1)). `afk local stop <recipe>` forgets a stopped server too, and removing an engine forgets its models. These settings, and `local.busy_gate` ([when other programs use the GPU](#when-other-programs-use-the-gpu)), are on the Config tab under Local models.

## On the route card

Each engine found is a row of its own, beside the CLIs on their plans, named after the engine with its logo, and the headroom column says where it runs:

```
   OL ollama       qwen36-14b       —      51.0   OL this PC · 5090 free
```

The box for a local route says `Ollama on localhost · nothing leaves this PC` and `runs on  Ollama on this PC (RTX 5090) · idle`. The GPU is `local.gpu` when set, else the one with the most memory that counts for local models (see [this machine's hardware](#this-machines-hardware)); without either the card says `this PC`. The state is the model's own when its engine says ([warm and cold models](#warm-and-cold-models)): `warm (loaded)`, `cold · loads in about 8 s`, or `cold · load not timed yet`; for a server AFK stopped for being idle, or an engine AFK installed that isn't running, it is `stopped · AFK starts it first` ([starting on route](#loaded-for-the-task-unloaded-after)). Otherwise it is the engine's: Ollama says whether it has any model loaded (`idle` or `loaded`), and other engines show `state n/e`. `afk route --explain` prints the same as `model:` under the choice.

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
