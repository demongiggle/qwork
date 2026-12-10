# Web & Server

> Rank: under the constitution. The constitution says the whole directory travels and data follows `cwd`;
> this document defines how the server runs, what the web UI looks like, and where sessions are stored.

## In one line

```sh
./run.sh serve
# open http://127.0.0.1:7788
```

`qwork` is a single binary = http server + agent loop + tools + provider.
The browser is just a thin client on localhost; all computation happens locally.

## Running it

```sh
# development (repo root)
make build
cp qwork.toml.example qwork.toml   # without this file, the echo stub is used
./run.sh serve                       # = ./bin/qwork serve, reads ./qwork.toml
./run.sh serve -listen 127.0.0.1:8899
./run.sh -provider ollama -model llama3.1 serve

# one-shot CLI still exists (with a prompt it's the CLI; with no prompt in a terminal it's serve)
./run.sh "hello qwork"
echo "hi" | ./run.sh

# release package (copy it over, edit the config, done)
make dist
cp -r dist/qwork-linux-amd64 /tmp/demo-work
cd /tmp/demo-work
cp qwork.toml.example qwork.toml
vim qwork.toml
./run.sh serve
```

On startup it prints version, listen address, workdir, provider/model — handy for confirming exceptions (constitution Article 5):

```text
qwork v0.3.0 serving on http://127.0.0.1:7788  (workdir=. provider=openai model=gpt-5-mini)
open http://127.0.0.1:7788 in your browser (localhost only)
```

On startup it auto-`mkdir -p ./.qwork/sessions/`; an empty directory still lets the web UI open with an empty list.

## Web UI (modeled on ChatGPT)

```text
+--------+----------------------------------+
| + New  |  Current chat title         ...   |
+--------+----------------------------------+
| Search |                                  |
|-------- |  you: take a look at this repo |
| Chat 1 |                                  |
| Chat 2 |  assistant: sure, here is the structure … |
| Chat 3 |  [tool: read go.mod]             |
| ...    |                                  |
|        |  > input box .............. [Send] |
+--------+----------------------------------+
```

- Left: new chat + search + list (sorted by update time, newest first) + backend info (provider/model).
- Right: title + rename/delete + message stream + input box.
- `Enter` sends, `Shift+Enter` inserts a newline.
- Streaming: after sending you see `echo`-like deltas grow in live; a tool call inserts
  a `Calling tool: read …` line; after a run completes, the full transcript is redrawn once.
- Rendering: pure frontend `renderLite` (``` blocks + `inline` + newlines), no CDN, works offline.
- Tool results land in a yellow dashed box: `[tool: name · id]` + result length, expanded by default.

Later: delete confirmation already done, rename/search already done; code block highlighting, server-side search,
multi-select delete not yet done.

## HTTP API (same-origin, no auth, localhost only by default)

| Method | Path | Description |
|--------|------|-------------|
| GET | `/` | web UI (embed) |
| GET | `/app.js` `/style.css` | static assets (embed, `no-store`) |
| GET | `/api/health` | `{ok, version, provider, model, time}` |
| GET | `/api/config` | `{listen, max_steps, provider, model}` (no `api_key`) |
| GET | `/api/sessions` | list (newest-first summaries) |
| POST | `/api/sessions` | `{title?}` → create a new chat |
| GET | `/api/sessions/{id}` | full session (including `messages`) |
| DELETE | `/api/sessions/{id}` | delete (missing → 404) |
| POST | `/api/sessions/{id}/rename` | `{title}` → rename |
| POST | `/api/sessions/{id}/chat` | `{prompt}` → run the agent (see below) |

`{id}` allows only `[A-Za-z0-9_-]` (`..`, slashes → 400/404); it maps to a filename.

### Two ways `/chat` responds

- `Accept: application/json` (or `?stream=0`): runs to completion, returns the full session JSON in one shot.
- `Accept: text/event-stream` (web default): SSE:

```text
event: delta      {"delta":"..."}        # provider streaming text
event: tool_start {"name":"read","id":"...","args":"..."}
event: tool_end   {"name":"read","id":"...","ok":true}
event: done       {id,title,messages:[...]}  # full transcript
event: error      {"error":"..."}        # run failed (headers already sent 200, so errors go via event)
```

Concurrent chats on the same session are serialized with a mutex to avoid interleaving history.

## Sessions file format

```text
<workdir>/.qwork/sessions/<id>.json
```

```json
{
  "id": "20261210-055443-ddc9ad8db0b3",
  "title": "hello web",
  "created_at": "2026-12-10T05:54:43Z",
  "updated_at": "2026-12-10T05:54:46Z",
  "messages": [
    {"role": "user", "content": "hello web"},
    {"role": "assistant", "content": "echo: hello web"},
    {"role": "assistant", "tool_calls": [{"id": "call_1_1", "name": "read", "arguments": {"path": "go.mod"}}]},
    {"role": "tool", "name": "read", "tool_call_id": "call_1_1", "content": "..."}
  ]
}
```

- `id` = `YYYYMMDD-HHMMSS-` + 6 bytes hex (filesystem-safe).
- `title` on the first turn comes from `DefaultTitle(prompt)` automatically (single-line, truncated to 24 chars + `…`).
- `messages` is the `llm.Message` array: `system` is not stored (the agent re-injects it on replay).
- Writes go through a same-directory `*.tmp` + `rename` (atomic, no system temp dir, per Article 5 of the constitution).
- `GET /api/sessions` returns only `Summary{id,title,created_at,updated_at,message_count}`.

## Portability & safety

- Config is read from `./qwork.toml` only (or an explicit `-config`); sessions are written to `./.qwork/` only.
- Never reads/writes the home directory, `XDG_*`, or `%APPDATA%`. Any `UserHomeDir` state access is a bug.
- `api_key` travels with the directory (constitution Article 6): `qwork.toml` is not committed to git, scrub keys before sharing.
  `/api/config` never returns the key.
- Listens on `127.0.0.1` by default. Exposing it is your explicit exception (change `listen`), at your own risk.
- Same-origin, no auth: localhost is trusted by default; adding a token later requires amending the constitution.

## Limitations (the honest version)

- The provider streams whatever it gives us to stream: `echo` returns in one shot, `openai/ollama` are both
  non-streaming (`stream:false`) → the progressive display you see is "one big chunk at once",
  not token-level. Real streaming needs provider-side `stream:true`.
- Concurrent chats on one session queue up (mutex) and never 500, but the second waits for the first to finish.
- The filename is the id: do not rename files by hand; break `List()` and it will silently skip them.
