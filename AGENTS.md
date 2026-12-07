# AGENTS.md

alpakka is an ollama-compatible HTTP server that supervises one `llama-server`
process. It reads GGUF models from disk, starts llama-server with the settings a
request needs, and translates or proxies the traffic. `README.md` is the full
reference for configuration, endpoints and known divergences from ollama.

## Build and test

```bash
go build ./...
go test ./...
go vet ./...
gofmt -l .
```

`main` must always build and pass `go test ./...`. Most tests run against
synthetic GGUF files and recorded wire fixtures in `internal/translate/testdata`.
Tests that need a real llama-server skip without one.

## Layout

- `cmd/alpakka`: the CLI (`serve`, `pull`, `list`, `ps`, `show`, `run`, `stop`,
  `rm`, `logs`, `version`).
- `internal/api`: HTTP server, ollama endpoints, OpenAI and Anthropic proxying.
- `internal/translate`: ollama and OpenAI wire shapes, NDJSON and SSE streaming.
- `internal/supervisor`: starts, reuses, reloads and stops llama-server.
- `internal/config`: TOML config and profile merging.
- `internal/store`: model roots, name and tag resolution.
- `internal/gguf`: GGUF metadata reader.
- `internal/hub`: `alpakka pull` from Hugging Face.

## Invariants

Breaking any of these causes failures that are hard to trace back to the change.

- alpakka never renders a chat template. llama-server runs with `--jinja` and
  uses the template inside the GGUF.
- Profiles merge in this order, last wins: built-in defaults, `[defaults]`,
  `[models."name"]`, request options. Request-level options never reload the
  server. Process-level options always do.
- A reload waits for in-flight requests to finish. It never truncates a stream.
- llama-server runs directly in its own process group with its working
  directory set to the backend directory. A shell wrapper can orphan the
  process that owns the VRAM, and a wrong cwd can make ROCm silently fall back
  to CPU.
- A load that does not put every layer on the GPU is refused. If llama.cpp stops
  printing the `offloaded N/N layers to GPU` line, the load fails rather than
  skipping the check.
- The model store is read-only over HTTP. Store mutations return 501. Models
  are added with `alpakka pull`.

## Conventions

- Conventional commit subjects, one line, e.g. `fix(store): skip imatrix files`.
- Linear history: rebase onto `main`, merge with `git merge --ff-only`.
- Comments only where a line would look wrong without a fact from outside the
  code (llama.cpp, ollama's API, the GGUF format, the kernel). One lowercase line
  directly above it. No doc comments.
