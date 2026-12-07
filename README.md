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

Decode speed of qwen3.8-27b IQ4_XS on a Radeon RX 9060 XT 16 GB, 32k context,
Ryzen 7 5700X:

| server | code | prose |
|---|---|---|
| ollama 0.40.21, defaults (0.7 GiB spilled to CPU) | 17.5 | 17.8 |
| ollama, flash attention, q4_0 KV cache | 18.9 | 18.9 |
| alpakka, no MTP | 19.7 | 19.7 |
| llama-server by hand, MTP n=2 | 39.3 | 33.7 |
| **alpakka, MTP n=2** | **38.6** | **34.2** |

Tokens per second, 300 tokens, mean of 3 runs. llama.cpp is upstream `a97b3799`
on Vulkan, ollama runs on ROCm 7.2. alpakka's overhead over running llama-server
yourself is within run-to-run noise, and MTP makes it about twice as fast as
ollama on code.

Two things make the difference, and ollama has no flag, environment variable or
Modelfile parameter for either:

- **Speculative decoding with the model's own MTP head.** Many recent GGUFs ship
  a multi-token prediction head that llama.cpp can use as a built-in draft model.
  Decode is bound by memory bandwidth, and this verifies several tokens per pass
  over the weights.
- **Reasoning effort per request.** Dropping a model's reasoning effort from
  `xhigh` to `low` took one coding request from 62 s to 18 s, with no reload.

alpakka is not a fork of ollama. It reads GGUF files from a directory, supervises
one `llama-server` process and translates between ollama's wire format and
llama.cpp's.

## Why not llama-swap or llama-server's router mode

Both run `llama-server` for you and switch between models, and both are good at
it. They speak the OpenAI API, not ollama's, so clients that only know ollama
(editor plugins with just an ollama provider, scripts using the ollama library,
anything calling `/api/chat` or `/api/pull`) can't use them. If everything you
run speaks OpenAI and you're happy writing a command line per model, use
llama-swap. alpakka is for keeping your ollama clients and getting llama.cpp's
speed and settings behind them.

## Quick start

You need Linux and a recent `llama-server` from
[llama.cpp](https://github.com/ggml-org/llama.cpp), new enough for `--fit` and
`--spec-type`. Distro packages are usually too old, so build it from source.

To install a release, download the tarball for your architecture from
[GitHub Releases](https://github.com/oswaldsch/alpakka/releases), extract it and run
the script. It still needs `llama-server`, but not Go.

```bash
tar xf alpakka_*_linux_amd64.tar.gz
cd alpakka_*_linux_amd64
./setup.sh
```

To build from source instead you also need Go:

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

If you only want the binary, `go install github.com/oswaldsch/alpakka/cmd/alpakka@latest`
works too, but it skips the service and config setup.

It looks for llama-server in the usual install paths, `~/llama.cpp/build*/bin` and
`PATH`. If yours is elsewhere, point at it:

```bash
./setup.sh --lib-dir ~/path/to/llama.cpp/build/bin
```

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
default or per model:

```toml
[llama]
lib_dir = "/opt/llama.cpp/bin"   # directory holding llama-server

[defaults]
num_ctx = 32768
cache_type_k = "q8_0"
cache_type_v = "q8_0"

[models."qwen3.8-27b:q3-k-xl"]
spec_type = "draft-mtp"
spec_draft_n_max = 2
reasoning_effort = "low"
```

Sampling options and `reasoning_effort` apply per request. Options like
`num_ctx` or `spec_type` restart llama-server, and only once the answer in
progress has finished. Running a patched llama.cpp? `extra_args` passes its
flags through.

**The load either fits or fails.** alpakka turns off llama.cpp's automatic
fitting and refuses any load that leaves layers on the CPU, because a partial
spill shows up as a five-fold slowdown instead of an error. You get llama.cpp's
out-of-memory message instead, and can opt out per model.

`POST /alpakka/bench` measures prefill and decode for any set of options, so you
can compare settings without touching the config.

See [docs/configuration.md](docs/configuration.md) for every option and
[docs/api.md](docs/api.md) for endpoints and differences from ollama.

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
