<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/logo-dark.svg">
    <img src="docs/logo-light.svg" alt="alpakka" width="400">
  </picture>
</p>

<p align="center">Ollama-compatible model server built on llama.cpp</p>

alpakka speaks ollama's API, so the tools you already use keep working, and runs
your models on `llama-server` with the settings ollama doesn't expose: MTP
speculative decoding, reasoning effort per request, explicit KV cache types and
a load that refuses to silently spill onto the CPU.

Decode speed on a Radeon RX 9060 XT 16 GB, ROCm 7.2.4, Ryzen 7 5700X:

| server | code | prose |
|---|---|---|
| ollama, 32k context | 15.3 (718 MiB spilled to CPU) | |
| llama-server by hand, MTP n=2 | 29.44 | 26.57 |
| **alpakka, same settings** | **29.28** | **26.43** |

Tokens per second, greedy, 300 tokens. alpakka costs about half a percent
compared to running llama-server yourself and roughly doubles ollama on this card.

## Why

Two of the biggest wins in llama.cpp can't be reached through ollama. There is no
flag, environment variable or Modelfile parameter for either.

- **Speculative decoding with the model's own MTP head.** Many recent GGUFs ship
  a multi-token prediction head that llama.cpp can use as a built-in draft model.
  Decode is bound by memory bandwidth, and speculative decoding is the one lever
  that gets past that, because it verifies several tokens per pass over the
  weights.
- **`chat_template_kwargs`.** Dropping a model's reasoning effort from `xhigh` to
  `low` took one coding request from 62 s to 18 s. In alpakka it's a request
  option, with no reload.

alpakka is not a fork of ollama. It reads GGUF files from a directory, supervises
one `llama-server` process and translates ollama's wire format to llama.cpp's
and back.

## Quick start

You need Linux, Go and a recent `llama-server` from
[llama.cpp](https://github.com/ggml-org/llama.cpp), new enough for `--fit` and
`--spec-type`. Distro packages are usually too old, so build it from source.

```bash
git clone https://github.com/oswaldsch/alpakka
cd alpakka
./setup.sh
```

`setup.sh` builds alpakka, installs it to `~/.local/bin`, finds your llama.cpp
build, writes `~/.config/alpakka/config.toml`, installs a systemd user service
and starts it. It checks that llama-server has the flags alpakka needs and that
the service can open your GPU, because without GPU access llama-server starts
anyway and runs on the CPU at a few tokens a second. `./setup.sh --help` lists
the options, `--dry-run` shows what it would do.

Pull a model and use it like ollama:

```bash
alpakka pull unsloth/Qwen3.8-27B-GGUF:UD-Q3_K_XL
OLLAMA_HOST=127.0.0.1:11435 ollama run qwen3.8-27b:q3-k-xl
```

alpakka listens on port 11435, so it can run beside ollama. Start it with
`-listen 127.0.0.1:11434` to take over ollama's port instead.

Any client that talks to ollama, OpenAI or Anthropic can point at it. For Claude
Code, set `ANTHROPIC_BASE_URL=http://127.0.0.1:11435`.

## Models

Models are plain GGUF files in `<root>/<name>/<tag>.gguf`, so
`~/models/qwen3.8-27b/iq3-xxs.gguf` is `qwen3.8-27b:iq3-xxs`. A vision projector
sits beside it as `<tag>.mmproj.gguf`, and split models keep llama.cpp's
`<tag>-00001-of-0000N.gguf` names. A bare name works when it has only one tag.

`alpakka pull` downloads from Hugging Face into the first root:

```bash
alpakka pull unsloth/Qwen3.8-27B-GGUF:UD-IQ3_XXS          # -> qwen3.8-27b:iq3-xxs
alpakka pull hf.co/unsloth/Qwen3.8-27B-GGUF/UD-IQ3_XXS
alpakka pull https://huggingface.co/unsloth/Qwen3.8-27B-GGUF/blob/main/Qwen3.8-27B-UD-IQ3_XXS.gguf
```

It resumes interrupted downloads, fetches every part of a split model, offers
the repo's projector and won't overwrite an existing tag without `-f`. Set
`HF_TOKEN` for gated repos. `alpakka rm` deletes a model and its parts.

Models are only added and removed from the command line. `/api/pull`,
`/api/create`, `/api/push`, `/api/copy` and `/api/delete` return 501.

## Commands

```bash
alpakka list                         # models the server can serve
alpakka ps                           # what's loaded and what it's doing, -v for details
alpakka show qwen3.8-27b             # architecture, quant, context, capabilities
alpakka run qwen3.8-27b "why is the sky blue"
alpakka run -o reasoning_effort=low qwen3.8-27b       # interactive chat
git diff | alpakka run qwen3.8-27b "review this"
alpakka stop                         # unload now, --force to cut off a running answer
alpakka logs -f                      # follow llama-server's output
alpakka version                      # alpakka, llama-server and which flags it supports
```

`alpakka help` lists everything. `run` takes any option as `-o key=value`, prints
the reasoning to stderr and the answer to stdout, and collapses the reasoning
into one line on a terminal.

## Configuration

`~/.config/alpakka/config.toml`. Config keys use the same names as ollama's
request `options`, so anything you can set per request you can also set as a
default or per model.

```toml
[server]
listen = "127.0.0.1:11435"

[store]
roots = ["~/models"]             # searched in order, pull writes to the first

[llama]
lib_dir = "/opt/llama.cpp/bin"   # directory holding llama-server
backend = "."                    # ggml backend subdirectory, e.g. "vulkan"

[defaults]
num_ctx = 32768
cache_type_k = "q8_0"
cache_type_v = "q8_0"
keep_alive = "5m"

[models."qwen3.8-27b:q3-k-xl"]
spec_type = "draft-mtp"
spec_draft_n_max = 2
reasoning_effort = "low"
projector = false
```

Settings stack in this order, last wins: built-in defaults, `[defaults]`,
`[models."name"]`, the request's `options`. `config.example.toml` documents every
key.

### Options

**Per request, no reload:** `reasoning_effort` (`low`, `medium`, `xhigh`),
`temperature`, `top_k`, `top_p`, `min_p`, `typical_p`, `repeat_penalty`,
`repeat_last_n`, `presence_penalty`, `frequency_penalty`, `mirostat`,
`mirostat_tau`, `mirostat_eta`, `seed`, `num_predict`, `num_keep`, `stop`.

**Per process, reloads llama-server:** `num_ctx`, `cache_type_k`,
`cache_type_v`, `cache_type_k_draft`, `cache_type_v_draft`, `num_batch`,
`num_ubatch`, `load_mode`, `spec_type`, `spec_draft_n_max`, `spec_draft_n_min`,
`spec_draft_n_ubatch`, `spec_draft_sampling`, `fit_target`, `num_gpu`,
`allow_partial_offload`, `gpu_vram_cap_mib`, `flash_attn`, `backend`,
`projector`, `embeddings`, `pooling`, `num_cpu_moe`, `override_tensor`,
`rpc_servers`, `device`, `tensor_split`, `split_mode`, `main_gpu`,
`no_kv_offload`.

**Config file only, reloads llama-server:** `spec_draft_model`, `parallel`,
`extra_args`.

Ollama ignores option keys it doesn't know, so requests carrying these still work
against ollama.

A reload waits for any answer still streaming from the old process to finish. It
never cuts one off, and a long generation is never evicted by `keep_alive` while
it runs.

`reasoning_effort` only accepts `low`, `medium` and `xhigh`, because Qwen
templates quietly turn `high` into `xhigh`. Ollama's `think: "high"` is mapped to
`xhigh`.

### Patched llama.cpp builds

Running a llama.cpp fork or a build with unmerged PRs? Pass its flags with
`extra_args`. They're appended to the llama-server command line as given, and
alpakka doesn't check them, so they can undo its other guarantees.

```toml
[models."qwen3.8-27b:q3-k-xl"]
extra_args = ["--spec-draft-head-rows", "65536"]
```

## The load either fits or fails

alpakka passes `--fit off`, so llama.cpp can't quietly shrink the context or
move layers to the CPU to make a model fit. After every load it checks that every
layer landed on the GPU. If one didn't, the load fails with llama.cpp's own
reason:

```
llama-server exited during load:
E llama_init_from_model: failed to initialize the context: failed to allocate buffer for kv cache
```

A partial CPU spill is never served, because it shows up as a five-fold slowdown
instead of an error. The check fails closed: if a llama.cpp build stops printing
the offload line, loads are refused instead of passed.

To opt out for one profile, set `allow_partial_offload = true` with an explicit
`num_gpu`. `fit_target` turns llama.cpp's `--fit` back on with a per-device MiB
margin. `gpu_vram_cap_mib` refuses a load whose total VRAM, KV and buffers
included, goes over the cap.

## Measuring a setting

`POST /alpakka/bench` runs real generations and reports llama.cpp's own prefill
and decode timings, so you can compare settings without editing the config:

```bash
curl -s localhost:11435/alpakka/bench -d '{
  "model": "qwen3.8-27b:q3-k-xl",
  "options": {"spec_type": "draft-mtp", "spec_draft_n_max": 2, "num_predict": 300},
  "prompt_tokens": 2048,
  "runs": 3
}'
```

`options` takes everything `/api/chat` does. Each run gets a fresh random prompt
with prompt caching off, so prefill is measured instead of served from cache, and
predictable filler can't flatter a draft model. With speculative decoding on,
results include the draft acceptance rate. The reload cost is reported too.

## API compatibility

**Implemented:** `/api/tags`, `/api/show`, `/api/ps`, `/api/version`,
`/api/chat`, `/api/generate`, `/api/embed`, `/api/embeddings`, the OpenAI
`/v1/chat/completions`, `/v1/completions`, `/v1/embeddings`, `/v1/models`, and
Anthropic's `/v1/messages` and `/v1/messages/count_tokens`. alpakka's own
endpoints are `/alpakka/bench`, `/alpakka/unload` and `/alpakka/logs`.

`/api/ps` adds an `alpakka` key with the runtime settings, where each layer
landed, and whether the model is prefilling or generating. Ollama clients ignore
it.

**Differences from ollama:**

- One model is loaded at a time, and there's no authentication.
- Embeddings run in their own llama-server process, since llama.cpp can't do
  both in one. Switching between chat and embeddings reloads.
- Every prompt goes through the GGUF's own Jinja template. Ollama renders some
  model families with built-in Go code, which can format prompts differently.
- Capabilities are computed from the GGUF for both `/api/tags` and `/api/show`.
  Ollama's two endpoints can disagree.
- `/api/generate` doesn't return the deprecated `context` token list.
- On `/v1/messages`, llama-server only forwards `temperature`, `top_p`, `top_k`
  and `chat_template_kwargs`, so profile `min_p` and `seed` have no effect there.

Compatibility is tested against captured ollama and llama-server traffic, and
checked with the official `ollama` CLI and Python client.

## Development

```bash
go build ./...
go test ./...
```

Tests that need a real llama-server use the build and the smallest model from
your `config.toml` (or `ALPAKKA_LLAMA_LIB_DIR` and `ALPAKKA_LLAMA_BACKEND`), and
skip without one. See [AGENTS.md](AGENTS.md) for the layout and the invariants
the code relies on.

## License

[GPL-3.0](LICENSE)
