# Configuration

alpakka reads `~/.config/alpakka/config.toml`. `config.example.toml` in the repo
documents every key.

Config keys use the same names as ollama's request `options`, so anything you can
set per request you can also set as a default or per model. Settings stack in this
order, last wins: built-in defaults, `[defaults]`, `[models."name"]`, the
request's `options`. A tagged model inherits a profile written for its bare name.

```toml
[server]
listen = "127.0.0.1:11435"
# origins = ["https://chat.example"]   # browser origins, default mirrors ollama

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

## Options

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
`extra_args`, `log_verbosity`.

Ollama ignores option keys it doesn't know, so requests carrying these still work
against ollama.

A request whose process-level options differ from the running process reloads
it, and the reload is logged. It waits for any answer still streaming from the
old process to finish and never cuts one off. A generation that runs longer than
`keep_alive` is never evicted while it runs, and `keep_alive: 0` unloads once the
request completes.

### Reasoning

`reasoning_effort` is passed to the model's chat template through
`chat_template_kwargs`. It only accepts `low`, `medium` and `xhigh`, because Qwen
templates quietly turn `high` into `xhigh`. Ollama's `think: "high"` is mapped to
`xhigh`, and a boolean `think` turns thinking on or off.

Reasoning tokens count toward `num_predict`. A model that spends the whole budget
thinking ends with `done_reason: length` and an empty answer.

### KV cache and batching

`cache_type_k_draft` and `cache_type_v_draft` set the KV type of the MTP draft
context, which llama.cpp otherwise leaves at f16 (512 MiB at 128K on Qwen3.8-27B).
`num_batch` and `num_ubatch` are `-b` and `-ub`. A smaller ubatch shrinks the
compute buffers (27B: 256 frees about 450 MiB at no prefill cost), a larger one
speeds up MoE prefill (35B-A3B: 2048 is 2.4x with `load_mode = "none"`).
`load_mode` is `--load-mode`: `auto`, `none`, `mmap`, `mlock`, `mmap+mlock` or
`dio`.

### MoE placement

`num_cpu_moe` is `--n-cpu-moe`: the expert weights of the first N layers stay on
the CPU, trading their bandwidth for the VRAM to hold everything else.
`override_tensor` is `--override-tensor`, a list of `pattern=buffer` entries for
placing named tensors by hand:

```toml
num_cpu_moe = 12
override_tensor = ['blk\.[0-9]*[13579]\.ffn_.*_exps=CPU']
```

Neither counts as the spill the fit check refuses. llama.cpp's offload count
doesn't see per-tensor placement, so a load steered by these still has to put
every layer on the GPU. What did land on the CPU is reported in the ready line.

### Several GPUs

`device`, `tensor_split`, `split_mode`, `main_gpu` and `no_kv_offload` are
`--device`, `--tensor-split`, `--split-mode`, `--main-gpu` and
`--no-kv-offload`. `device` takes names from `llama-server --list-devices`, and
its order also numbers the entries of `tensor_split` and `main_gpu`. llama.cpp
keeps each layer's KV cache on the GPU holding that layer, so `tensor_split` also
decides where the KV cache goes, and `no_kv_offload` is the only way to put it in
host RAM, at a large decode cost.

```toml
device = ["Vulkan1", "Vulkan0"]
tensor_split = "12,6"
```

`rpc_servers` is `--rpc`: a list of `"host:port"` llama.cpp `rpc-server`
endpoints, each one another device the layer split can use. `rpc-server` has no
authentication or encryption, so only use it on a trusted LAN.

### Patched llama.cpp builds

Running a llama.cpp fork or a build with unmerged PRs? Pass its flags with
`extra_args`. They're appended to the llama-server command line as given, and
alpakka doesn't check them, so they can undo its other guarantees.

```toml
[models."qwen3.8-27b:q3-k-xl"]
extra_args = ["--spec-draft-head-rows", "65536"]
```

## The load either fits or fails

alpakka passes `--fit off`, so llama.cpp can't quietly shrink the context or move
layers to the CPU to make a model fit. After every load it checks that every
layer landed on the GPU. If one didn't, the load fails with llama.cpp's own
reason:

```
llama-server exited during load:
E llama_init_from_model: failed to initialize the context: failed to allocate buffer for kv cache
```

The check fails closed: if a llama.cpp build stops printing the offload line,
loads are refused instead of passed. The offload line is a libllama INFO message,
so the default `log_verbosity = 4` (trace) already prints it; `log_verbosity = 5`
adds llama-server's debug output, which is the full body of every request and
response.

Three settings loosen it for a profile:

- `allow_partial_offload = true` with an explicit `num_gpu` between 0 and 98
  keeps the remaining layers on the CPU, for that profile only.
- `fit_target` turns llama.cpp's `--fit` back on, with a MiB margin per device,
  e.g. `"256,512"`.
- `gpu_vram_cap_mib` measures the whole llama-server allocation after load, KV
  cache and buffers included, and refuses the load if it goes over the cap or
  can't be measured.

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

- `options` takes everything `/api/chat` does. Settings that differ from the
  running process reload it, and the reload cost comes back as `load_ms`.
- `prompt_tokens` builds a random prompt of about that length, fresh for each run
  and with prompt caching off, so prefill is measured instead of served from
  cache and predictable filler can't flatter a draft model. `prompt` sends your
  own text instead.
- Each run decodes `options.num_predict` tokens (default 128) with `ignore_eos`,
  so every run produces the same count. `"ignore_eos": false` lets the model stop.
- `runs` above one adds an `aggregate`. The first run on a fresh process is
  always the slowest.
- With speculative decoding on, each run reports `draft_tokens`,
  `draft_accepted` and `draft_acceptance`.
