# Route logos

The 64×64 PNGs drawn in the route rows, the gateway row and the local engine rows on terminals that show images.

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
- Model families, rendered from lobe-icons' static PNGs 2.13.0 (MIT): `deepseek`, `meta` (Llama), `gemma`, `mistral`, `microsoft` (Phi), `zhipu` (GLM), `nvidia` (Nemotron), `minimax`, `cohere`, `stepfun`, `ibm-*` (Granite), `liquid-*` (LFM) and `nousresearch-*` (Hermes). They are drawn for a model whose name starts with the family's word, on a gateway AFK can't name and in lists of local models (`logo_family.go`).
- TabbyAPI publishes no logo, so it keeps its `TA` text tag.
- `portkey` is the hexagon mark cut from Portkey's logo in Portkey-AI/docs-core (`images/portkey-PANW-company-logo-positive.png`).
- `agentgateway` is cut from the agentgateway wordmark.

The marks belong to their owners. AFK shows them only to say where a task is going.
