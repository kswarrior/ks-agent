# OpenCode OpenAI Proxy

A small OpenAI-compatible API proxy that lets KS Agent (or any OpenAI-compatible
client) use OpenCode's free models on `http://localhost:6060`.

It does **not** extract or copy OpenCode credentials. Instead, every request is
executed through the installed OpenCode CLI (`opencode run --standalone`) using
an isolated temporary HOME and project directory. Free-model quotas, rate
limits, and availability remain controlled by OpenCode.

## Requirements

- Go 1.22+
- OpenCode CLI v2.7+ installed as `opencode` in `PATH` (or at
  `~/.opencode/bin/opencode`, or point `OPENCODE_BIN` at it)
- A working `opencode run --model opencode/<model>` setup where OpenCode's free
  models are available

## Start

From the repository root:

```bash
go run ./opencode-proxy
# or: ./opencode-proxy/start.sh
```

It listens on `127.0.0.1:6060` by default:

- Base URL for OpenAI clients: `http://localhost:6060/v1`
- Models: `GET http://localhost:6060/v1/models`
- Chat completions: `POST http://localhost:6060/v1/chat/completions`
- Health: `GET http://localhost:6060/health`

Optional flags and environment variables:

| Flag | Env | Default | Meaning |
| --- | --- | --- | --- |
| `-host` | `OPENCODE_PROXY_HOST` | `127.0.0.1` | Listen host |
| `-port` | `OPENCODE_PROXY_PORT` | `6060` | Listen port |
| `-opencode` | `OPENCODE_BIN` | `opencode` | OpenCode CLI path |
| `-timeout` | — | `10m` | Per-request timeout |

Example with an explicit binary path:

```bash
OPENCODE_BIN="$HOME/.opencode/bin/opencode" go run ./opencode-proxy
```

Keep the default `127.0.0.1` host unless you intentionally want other machines
on your network to reach the unauthenticated local proxy.

## Use from KS Agent

1. Start the proxy.
2. In KS Agent, add/edit a provider:
   - Type/adapter: OpenAI-compatible
   - Base URL: `http://localhost:6060/v1`
   - API key: any non-empty placeholder, for example `local`
3. Discover models (or add one manually). Model IDs are the free OpenCode model
   names such as `deepseek-v4.1-flash-free`, `big-pickle`, and
   `flint-v1.1-free`. Requests also accept the `opencode/` prefix.

Quick check with curl:

```bash
curl http://localhost:6060/v1/models

curl http://localhost:6060/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "deepseek-v4.1-flash-free",
    "messages": [{"role": "user", "content": "Reply with: hello"}]
  }'
```

## How it works

- The proxy lists free OpenCode models from `opencode models --standalone` and
  caches the list for 5 minutes.
- Each chat completion is converted to one prompt for a temporary, tool-disabled
  OpenCode agent. That agent asks the model to return a single JSON object with
  assistant content, reasoning, and any OpenAI `tool_calls`.
- The proxy converts that JSON back into a standard OpenAI JSON response or
  synthesized SSE stream. KS Agent's own tool definitions and tool results are
  passed through, so KS Agent continues to execute its own tools.
- OpenCode errors are forwarded in OpenAI error format, including `429` and
  `Retry-After` for OpenCode free-usage limits.

## Limitations

- Responses are buffered while OpenCode finishes the request, then returned as
  JSON or as an SSE stream.
- Image and audio content parts are represented by text placeholders rather than
  being sent to the model.
- If OpenCode reports a free-usage limit, the proxy returns HTTP 429 with a
  `Retry-After` header; wait for the limit window to reset or use another
  configured provider.

## Tests

```bash
go test ./opencode-proxy
```

Tests use a fake `opencode` executable, so they do not consume OpenCode quota.
