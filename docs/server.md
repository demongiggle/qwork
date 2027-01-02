# Web & Server

> This document defines how the server runs, what the web UI looks like, and where sessions are stored. Design constraints such as portability are normative in [Portability rules](constitution.md).

## Starting the server

```sh
./run.sh serve
# open http://127.0.0.1:7788
```

qwork is a single binary = http server + agent loop + tools + provider.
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

On startup it prints version, listen address, workdir, provider/model — handy for confirming exceptions (see [Portability rules](constitution.md)):

```text
qwork v0.3.0 serving on http://127.0.0.1:7788  (workdir=. provider=openai model=gpt-5-mini)
open http://127.0.0.1:7788 in your browser (localhost only)
```

On startup the server creates `workspace/`, `tmp/`, `tools/`, and `.qwork/sessions/` under its work root. Each chat session gets its own `workspace/<session-id>/` and `tmp/<session-id>/` directories (cleaned up when the session is deleted), while `tools/` is shared across chats.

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
|        |  > input box ..... [Send] [Cancel] |
+--------+----------------------------------+
```

- Left: new chat + search + list (sorted by update time, newest first) + backend info (provider/model).
- Right: title + rename/delete + message stream + input box.
- `Enter` sends, `Shift+Enter` inserts a newline, `Escape` cancels while sending.
- `Send` is disabled while running; `Cancel` is only enabled after Send (idle clicks do nothing).
  Cancel aborts the fetch (`AbortController`) and best-effort `POST /cancel` so the agent loop halts;
  the partial transcript stays on disk and the UI shows `⏹ Cancelled`.
- In Main chat and follow-ups, consecutive tool calls share a row of overlapping icons. The active call shows a short argument summary until it finishes. Hover over an icon to show its argument summary at the end of the row. Moving away restores the active summary or clears the label if all calls have finished. A new message starts a fresh group.
- Enable **Debug mode** in Settings for a separate card per tool call with expandable arguments and results. Approval requests always show the exact proposed arguments.
- Assistant Markdown renders as it streams and when a chat is reopened. Replies support bold and italic text, headings, lists, links, blockquotes, tables, and code. When the turn finishes, the browser renders rich content from the saved message.

Not yet implemented: code block highlighting, server-side search, and multi-select delete.

## Composer selections

Click the provider/model pill or press **Ctrl/Cmd+P** while composing. Choose a provider to use its configured default model and thinking level. Type in the model search and use the arrow keys and Enter to select a model. The two most recently selected models appear first when they match the provider and search. Click the thinking pill to open the picker directly at the current effort. Done, Escape, and a click outside dismiss the picker.

List each connection once in `qwork.toml`, using `[provider]` for the startup default and `[providers.<name>]` for additional connections. The optional `model` sets a single default. The first time you open the picker for a provider, qwork fetches its model list. All chats and tabs share that result until provider settings are saved or the server exits. After restarting qwork, opening the picker fetches the list again. If the provider is unavailable, the default and current model remain usable and **Retry** tries discovery again. Echo is available offline.

Use **Manage providers** in the picker or Settings to add, edit, test, use or delete connections on localhost. Saving rewrites the affected provider section in the active configuration file and refreshes the catalog. If the file changed externally, restart before editing. Saved key file paths stay hidden. Select a credential source again when changing the endpoint. Deleting the active connection selects the default, with offline Echo available when the file has no providers left.

Settings controls the defaults for new chats. Each chat saves its own provider, model and thinking level in `.qwork/selection.json`. New follow-ups and edits copy the parent’s current choice unless you select another model in the prompt. Changes to an existing tab do not change its parent, children or siblings. Older conversations without a saved choice use the workspace default until you choose a model. Image generation and its approval setting stay shared. Other tabs refresh when focused. A saved choice takes precedence over the startup default while its provider is configured. Every send captures its settings for all model and tool rounds. **Default** lets the model choose its own reasoning effort. Ollama also offers **Off**. Echo has no thinking control. Available effort hints describe what the adapter sends, and individual model support depends on the endpoint.

For a new session or the first follow-up turn, pass an optional `model_choice` object containing `provider`, `model` and `thinking_level`. In multipart follow-ups, encode it as JSON before the file parts.

## File attachments

Drag one or more files anywhere onto the main chat panel, including the message history or prompt, or choose **+** in the composer. You can also paste copied files or images into the prompt with **Ctrl+V** or **Cmd+V** when the browser provides them as files. Add more files, remove individual selections, and edit the accompanying prompt before sending. The composer accepts up to 16 files per message with no file size or combined byte limit. An attachment can also be sent on its own.

On Send, the server saves each original file under `workspace/<session-id>/uploads/`. The transcript records workspace-relative paths so sessions remain portable. When running the agent, the harness informs the model of the live session workspace directory and each uploaded file's exact workspace-relative path, resolved full path, and size so the model can access uploads directly with local tools without searching. Image previews appear in the composer and in saved chats.

## Rich replies

Put media files in the session's workspace (`workspace/<session-id>/`) and reference them in assistant messages with Markdown image syntax. For example, `![Experiment](<week 1/demo.webm>)` displays a video player and `![Plot](plot.png)` displays an image. Audio files such as `.mp3` and `.wav` get playback controls too. For HTTPS media, the chat offers a load button showing the host. Local media supports seeking through `GET /api/sessions/{id}/media/<workspace-relative-path>`.

Link any other generated file with a normal Markdown link, for example `[report.csv](report.csv)` or `[slides](<my slides.pdf>)`, using the workspace-relative path (without a `workspace/` prefix). The web client previews PDF, XLSX and DOCX files locally and keeps Download available in the viewer. See [Word editing and preview](reference.md#word-editing-and-preview) for optional local LibreOffice conversion. Loopback clients check `HEAD /api/preview/docx` for availability (200 or 204) and POST the DOCX bytes to that path with the Word OOXML MIME type to obtain an uncached PDF. The server serves the original file as a download through `GET /api/sessions/{id}/files/<workspace-relative-path>`. Image syntax on a non-media file also becomes a download link, and sent non-image attachments are downloadable too.

Use a Mermaid fence for diagrams. The server embeds Mermaid 12.4.1 and loads it on demand. Invalid diagrams display their source.

````markdown
```mermaid
flowchart LR
  Sun --> Panel --> Battery
```
````

Use a widget fence for a self-contained interactive example. The frame allows inline scripts and styles and isolates the widget from the chat document. While the widget is being generated, the chat shows a loading indicator in its place. Once the closing fence arrives, the widget starts as soon as it is visible, even while the rest of the reply streams. Click **Restart** to reset it to its original markup. Reopening the chat also resets it.

````markdown
```widget
<label>Side length <input id="side" type="range" min="1" max="10" value="3"></label>
<p>Square area: <output id="area">9</output></p>
<script>
  const side = document.querySelector("#side");
  side.oninput = () => document.querySelector("#area").value = side.value ** 2;
</script>
```
````

If a model labels a scripted HTML page or a styled interactive fragment as `html`, the chat also previews it in the widget sandbox. **View HTML source** shows the original code. Network requests are blocked inside widgets, so include the data they need in the reply.

## HTTP API (same-origin, no auth, localhost only by default)

Provider management requests require a loopback client and host, plus `X-Qwork-Approval: 1`. Writes and connection tests also require a matching `Origin`. The form sends `id`, `name`, `type`, `base_url`, `model`, `thinking_level`, `auth` and optionally `credential`. Choose `default` to store no credential source and use the backend's ambient environment, `file` with a one-line key file path in `credential`, `store` with a direct API key in `credential`, `none` for unauthenticated Ollama, or `keep` for an existing connection with the same endpoint.

| Method | Path | Description |
|--------|------|-------------|
| GET | `/` | web UI (embed) |
| GET | `/app.js` `/style.css` | static assets (embed, `no-store`) |
| GET | `/api/health` | `{ok, version, provider, model, time}` |
| GET, PUT | `/api/config?session=ID&branch=ID` | Read or save a conversation’s provider, model and thinking level. Omit `branch` for the main chat. |
| GET | `/api/config` | Default `provider`, `model`, `thinking_level`, `recents`, public `providers` catalog, `listen`, and `max_steps` |
| GET | `/api/provider-types`, `/api/providers` | Backend defaults and capabilities, or editable connections without key values, paths or variable names |
| POST | `/api/providers`, `/api/providers/test` | Add a connection or test model discovery without saving |
| GET | `/api/chatgpt/status` | Whether this directory currently has a usable local ChatGPT login (`{"signed_in": true\|false}`). |
| POST | `/api/chatgpt/login` | With `Accept: application/x-ndjson`, each attempt sends an `authorize_url` for the browser, followed by `signed_in` or `error`. Disconnect to cancel. Other clients use the server's browser launcher and get one JSON response. |
| POST | `/api/chatgpt/logout` | Remove the local ChatGPT credential shared by all connections and clear cached ChatGPT models. |
| PUT, DELETE | `/api/providers/{id}` | Update or remove a connection |
| GET | `/api/providers/{provider}/models` | List model IDs from this connection, including its default. A failed lookup returns 502 and can be retried. |
| GET | `/api/update/status` | Running version, channel, last check, progress and pending restart. |
| POST | `/api/update/automatic` | Save an installation-wide preference with `{"automatic":false}` or `{"automatic":true}`. |
| POST | `/api/update/check` | Find the latest eligible release. |
| POST | `/api/update/install` | Recheck eligibility, verify and install for manual restart. |
| PUT | `/api/config` | Save `{"provider":"ollama","model":"llama3.1","thinking_level":""}` and return the updated public config. Invalid choices return 400. |
| GET | `/api/sessions` | list (newest-first summaries) |
| POST | `/api/sessions` | `{title?}` → create a new chat |
| GET | `/api/sessions/{id}` | full session (including `messages`) |
| GET | `/api/sessions/{id}/raw` | debug export: session plus provider/model/`thinking_level`, system prompt, and tool schemas (downloads as JSON) |
| DELETE | `/api/sessions/{id}` | delete transcript, `workspace/{id}/`, and `tmp/{id}/` (missing → 404, running → 409) |
| POST | `/api/sessions/{id}/rename` | `{title}` → rename |
| POST | `/api/sessions/{id}/chat` | JSON `{prompt}` or multipart `prompt` and repeated `files` fields → run the agent (see below; 409 if already running) |
| POST | `/api/sessions/{id}/cancel` | cancel the running chat → `{cancelled: id}` (404 if idle) |
| GET/HEAD | `/api/sessions/{id}/media/{path}` | serve inline browser media from `workspace/{id}/` (supports byte ranges) |
| GET/HEAD | `/api/sessions/{id}/files/{path}` | serve any regular file from `workspace/{id}/` as a download |

`{id}` allows only `[A-Za-z0-9_-]` (`..`, slashes → 400/404); it maps to a filename.

### Two ways `/chat` responds

- `Accept: application/json` (or `?stream=0`): runs to completion, returns the full session JSON in one shot.
- `Accept: text/event-stream` (web default): SSE:

```text
event: delta      {"delta":"..."}        # provider streaming text
event: tool_start {"name":"read","id":"...","args":"..."}
event: tool_end   {"name":"read","id":"...","ok":true}
event: done       {id,title,messages:[...]}  # full transcript
event: cancelled  {id,title,messages:[...]}  # partial transcript after cancel
event: error      {"error":"..."}        # run failed (headers already sent 200, so errors go via event)
```

One run per session at a time: a second `POST /chat` while one is in flight gets `409`
(cancel first). Same-session runs are also mutex-serialized so history never interleaves.
Cancelling (`POST /cancel` or closing the SSE) persists what completed so far
(user prompt + finished tool steps) and emits `cancelled` instead of `done`/`error`.
JSON (`Accept: application/json`) cancelled runs return `409` with the partial session JSON.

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
- Writes go through a same-directory `*.tmp` + `rename` (atomic, no system temp dir, per the portability rules in [constitution.md](constitution.md)).
- `GET /api/sessions` returns only `Summary{id,title,created_at,updated_at,message_count}`.

## Portability & safety

- Config is read from `./qwork.toml` only (or an explicit `-config`); sessions are written to `./.qwork/` only.
- Never reads/writes the home directory, `XDG_*`, or `%APPDATA%`. Any `UserHomeDir` state access is a bug.
- qwork accepts file paths (`api_key_path`) or generated chat key references (`api_key_ref`) for provider keys in `qwork.toml`. See [Configuration](configuration.md#api-keys)
  and [Migrating old keys](configuration.md#migrating-old-keys).
  Protect key files separately. qwork reads them at startup and reloads chat keys on provider saves.
  `/api/config` never returns the key or its path.
- Listens on `127.0.0.1` by default. Exposing it is your explicit exception (change `listen`), at your own risk.
- Same-origin, no auth: localhost is trusted by default; adding a token later requires amending the constitution.

## Debug log (stderr)

`qwork serve` prints one well-defined line per event to stderr so you can
follow what the server is doing. Format:

```text
2026-12-10T12:00:01Z [qwork:server] init version=v0.3.0 workdir=. sessions=./.qwork/sessions provider=ollama model=llama3.1 thinking=default maxsteps=32 listen=127.0.0.1:7788
2026-12-10T12:00:01Z [qwork:http] POST /api/sessions -> 200 (2ms)
2026-12-10T12:00:02Z [qwork:session] create id=20261210-120002-abc123 title="hello web"
2026-12-10T12:00:03Z [qwork:chat] start session=abc123 prompt="hello…" history=1 stream=sse provider=ollama model=llama3.1
2026-12-10T12:00:03Z [qwork:agent] run start model=llama3.1 prompt="hello…" history=1 maxsteps=32
2026-12-10T12:00:03Z [qwork:agent] step 1/32 msgs=2 tools=3
2026-12-10T12:00:04Z [qwork:provider] done model=llama3.1 step=1/32 took=1.2s reply=345chars toolcalls=1
2026-12-10T12:00:04Z [qwork:tool] start name=read id=call_1_1 args={"path":"go.mod"}
2026-12-10T12:00:04Z [qwork:tool] end name=read id=call_1_1 ok=true took=3ms bytes=1234
2026-12-10T12:00:05Z [qwork:chat] done session=abc123 answer=456chars msgs=4 took=2.1s
2026-12-10T12:00:05Z [qwork:store] save session=abc123 msgs=4
```

Categories: `server` (boot/listen), `http` (every request `METHOD path -> status (dur)`),
`session` (create/list/get/rename/delete), `chat` (one `/chat` start/done/error),
`agent` (run start, per-step, finish), `provider` (one LLM round, duration + reply size +
tool count + optional `usage=in:X out:Y`), `tool` (start args / end ok/took/bytes),
`store` (session persistence).

Rules: never logs `api_key`; prompts/answers/args are truncated single-line
previews (full text stays in the session file / SSE stream). Owner: `internal/qlog`.

OpenAI-compatible providers (including OpenCode Go) and Ollama stream assistant text to the web UI and CLI as it arrives. The local echo provider replies in one chunk.

## Limitations

- Concurrent chats on one session queue up (mutex) and never 500, but the second waits for the first to finish.
- The filename is the id: do not rename files by hand; break `List()` and it will silently skip them.

## Software Update

[Update operations](self-update.md) require a loopback peer and a localhost
or loopback Host. POST requests must include a matching Origin. Cross-origin
requests are rejected. Status reads local state without contacting GitHub.
The POST responses use the same fields as status. A concurrent installation
returns HTTP 409. The `pending_restart` field contains the staged version
or an empty string. The `automatic` boolean is omitted on unsupported builds.
The server runs the updater at startup and hourly by default, independently
of browser requests. The main page reads local status on load, focus and
every 30 seconds to show pending restarts.

## Files, Vault and Tools

**Files** in the chat header shows the active chat or follow-up’s working files. Checkpoints are automatic. A follow-up starts from its selected reply snapshot in `.qwork/branches/SESSION/workspace/BRANCH`. Siblings can run concurrently. A competing turn on one branch receives 409. The shell and saved-tool catalog use the tool collection pinned at turn start.

**Vault** stores explicitly saved deliverables with titles, descriptions and numbered versions. Restoring an artifact never writes into a chat. **Use in chat** prepares a draft attachment. **Tools** manages shared scripts separately.

Saved replies, media and attachments use immutable snapshot URLs. Session deletion checkpoints remaining files first. Capture failure stops deletion. Successful deletion removes the conversation and working trees while retaining checkpoints, saved artifacts and tool history. Protect the work root and keep the server on localhost.

See the [user guide](artifact-vault.md) and [HTTP contracts](artifact-vault-implementation.md#http-contracts).
