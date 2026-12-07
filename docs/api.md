# API

alpakka listens on `127.0.0.1:11435` by default.

## Endpoints

**ollama:** `/api/tags`, `/api/show`, `/api/ps`, `/api/version`, `/api/chat`,
`/api/generate`, `/api/embed`, `/api/embeddings`.

**OpenAI:** `/v1/chat/completions`, `/v1/completions`, `/v1/embeddings`,
`/v1/models`. These are proxied to llama-server with the model resolved and
loaded, profile defaults filled in, and explicit client values left alone.
Process-level options can be sent in a top-level `options` object.

**Anthropic:** `/v1/messages` and `/v1/messages/count_tokens`, proxied to
llama-server's own Anthropic endpoint.

**alpakka:** `/alpakka/bench` (see [configuration](configuration.md#measuring-a-setting)),
`/alpakka/unload` and `/alpakka/logs`. No ollama or OpenAI client reaches these.

`/api/pull`, `/api/create`, `/api/push`, `/api/copy` and `/api/delete` return
501. Models are added and removed with `alpakka pull` and `alpakka rm`.

## /api/ps

Next to ollama's own fields, `/api/ps` carries an `alpakka` key that ollama
clients ignore:

- `runtime`: the settings llama-server was started with
- `fit`: where the layers and KV cache landed, and anything on the CPU
- `started_at`, `uptime_ms`, `busy`
- `status`: the current `phase` (`idle`, `prefilling` or `generating`) and the
  tokens per second of each phase

`alpakka ps -v` prints the same.

## Differences from ollama

- One model is loaded at a time, and there's no authentication.
- Every prompt goes through the GGUF's own Jinja template. Ollama renders some
  model families (gemma4, qwen3.5, qwen3.6) with built-in Go code, which can
  format prompts differently.
- Capabilities are computed from the GGUF for both `/api/tags` and `/api/show`.
  Ollama answers `/api/tags` from a cache built at pull time, so its two
  endpoints can disagree.
- `context_length` is reported for the gemma4 omni models, where ollama reports
  zero.
- `/api/generate` doesn't return the deprecated `context` token list.
- On `/v1/messages`, llama-server only forwards `temperature`, `top_p`, `top_k`,
  `stream` and `chat_template_kwargs`, so profile `min_p` and `seed` have no
  effect there.

## Embeddings

llama.cpp only serves embeddings from a process started with `--embeddings`, and
that process refuses generation. So embeddings get their own llama-server, and
switching between chat and embeddings reloads. Like ollama, any model can be used
for embeddings.

A causal model declares no pooling type, and llama.cpp's OpenAI endpoint rejects
the resulting `none`, so alpakka passes `--pooling last` unless the GGUF names
one or `pooling` is set. `num_ctx` is capped at the model's trained context for
embedding loads.

## Testing

Compatibility is tested against captured ollama and llama-server traffic in
`internal/translate/testdata`, and checked with the official `ollama` CLI and
Python client.
