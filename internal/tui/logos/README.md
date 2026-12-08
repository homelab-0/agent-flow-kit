# Route logos

The 64×64 PNGs drawn in the route rows, the gateway row, the local engine rows and the lists of local models on terminals that show images.

Single-colour marks have a light copy (`-light`, for dark terminals) and a dark copy (`-dark`).

- Agent CLIs: `claude`, `codex`, `grok-*`, `ollama-*`, `pi-*`, `cursor-*`, `kimi-*`, `vllm`, `agy`, `devin`, `kiro`, `qwen` and `gemini` (the Gemini CLI mark) are rendered from [lobe-icons](https://github.com/lobehub/lobe-icons) v1.106.0 (MIT).
- `opencode-*` is OpenCode's own mark, the frame with a grey block from sst/opencode `packages/ui/src/assets/favicon/favicon.svg` (MIT), drawn white for dark terminals and near-black for light ones.
- Gateways and engines from lobe-icons v1.106.0 (MIT): `openrouter-*`, `cloudflare`, `vercel-*`, `openai-*`, `anthropic-*`, `lmstudio-*` and `tgi` (the Hugging Face mark).
- `xinference` is from lobe-icons v1.106.0 (MIT).
- From [Simple Icons](https://github.com/simple-icons/simple-icons) 15.0.0 (CC0): `kong-*`, `envoy` (Envoy Proxy) and `docker` (Docker Model Runner), in their brand colours.
- `copilot-*` is the GitHub Copilot mark, `githubcopilot` in Simple Icons 15.0.0, which lists it as MIT: it is `copilot-24` from GitHub's [Octicons](https://primer.style/foundations/icons/copilot-24). It is drawn in the two colours of the other single-colour marks. The `copilot` CLI is GitHub's, so its row does not show Microsoft Copilot's ribbon.
- From [selfh.st/icons](https://github.com/selfhst/icons) (CC BY 4.0): `litellm` and `llamacpp-*`.
- From [Dashboard Icons](https://github.com/homarr-labs/dashboard-icons) (Apache-2.0): `localai`.
- From the projects' own repositories: `sglang` (sgl-project/sglang `assets/logo.png`) and `mlx-*` (ml-explore/mlx `docs/src/_static/mlx_logo*.png`), trimmed and given a transparent background.
- `koboldcpp` is KoboldCpp's own icon (LostRuins/koboldcpp `niko.ico`), `lemonade` is Lemonade's (lemonade-sdk/lemonade `src/app/assets/logo.svg`) and `lmdeploy` is the mark cut from LMDeploy's logo (InternLM/lmdeploy `docs/en/_static/image/lmdeploy-logo.svg`).
- `strata` is Strata's app icon (Niko1221/Strata `app/desktop/src-tauri/icons/Square310x310Logo.png`, MIT).
- Model families, rendered from the static PNGs of lobe-icons 2.13.0 (MIT; the older marks above stay at v1.106.0): `deepseek`, `meta` (Llama), `gemma`, `mistral`, `microsoft` (Phi), `zhipu` (GLM), `nvidia` (Nemotron), `minimax`, `cohere`, `stepfun`, `ibm-*` (Granite), `liquid-*` (LFM) and `nousresearch-*` (Hermes). Qwen, Gemini, Kimi, GPT, Claude and Grok reuse `qwen`, `gemini`, `kimi-*`, `openai-*`, `claude` and `grok-*`. The lists of local models draw them for a model whose name matches the family's pattern in `logo_family.go`; `web/src/ui.tsx` holds the same table and a test keeps the two equal.
- `gw-*` is each family mark again, a little smaller, with an indigo dot in a dark ring in the lower right corner. A gateway AFK can't name draws it, so a Qwen model on a gateway doesn't look like the Qwen CLI. `mkgw.py` in this folder makes them (Pillow); run it again when a family mark changes. They are the TUI's only: the web UI's build leaves them out, and they have no pixel mark.
- TabbyAPI publishes no logo, so it keeps its `TA` text tag.
- `portkey` is the hexagon mark cut from Portkey's logo in Portkey-AI/docs-core (`images/portkey-PANW-company-logo-positive.png`).
- `agentgateway` is cut from the agentgateway wordmark.

The marks belong to their owners. AFK shows them only to say where a task is going.
