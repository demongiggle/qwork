# qwork reference

[Back to the README](../README.md)

## Layout

```text
<workdir>/          # cwd = workdir, data follows cwd not binary
  qwork.toml        # only config source (or -config)
  .qwork/sessions/  # one <id>.json per chat, auto-created
  workspace/        # workspace/<session-id>/ per web chat (direct in CLI)
  tmp/              # tmp/<session-id>/ scratch per web chat (direct in CLI)
  tools/            # reusable LLM-authored scripts + manifest, shared across chats
  bin/qwork         # built binary (qwork.exe on Windows)
  bin/python-dist/  # optional portable Python beside the launcher
```

No `~/.config`, no system paths. `qwork.toml` holds secrets, never committed.

## Run

```sh
make build                  # requires Go 1.25 or later
cp qwork.toml.example qwork.toml
./run.sh serve              # opens the configured localhost address; QWORK_NO_BROWSER=1 disables this
./run.sh -provider ollama -model llama3.1 serve
./run.sh -provider openai "hello"   # one-shot CLI
echo "hi" | ./run.sh
```

`qwork serve` / `-serve` / bare TTY with no prompt → serve. Piped stdin → CLI.
Windows: `run.bat serve`. Always use launchers: they prepend `./bin` to `PATH`.

## Config (`qwork.toml`)

```toml
[server]
listen = "127.0.0.1:28763"
[agent]
max_steps = 32
[provider]
name = "openai"   # echo / openai / ollama / opencode-go
model = "gpt-5-mini"
api_key = ""      # empty = env fallback
api_key_path = "" # one-line key file (beats env; conflicts with api_key)
base_url = ""     # empty = provider default
thinking_level = ""  # "",off,minimal,low,medium,high,xhigh
# [image_gen]
# provider = "openai" # or "gemini"
# [image_gen.openai]
# model = "gpt-image-1.5"
# api_key_env = "QWORK_IMAGE_OPENAI_KEY"
# api_key_path = "" # one-line key file (wins over api_key_env)
# [image_gen.gemini]
# model = "gemini-3.1-flash-image"
# api_key_env = "QWORK_IMAGE_GEMINI_KEY"
# api_key_path = ""
```

Unknown keys fail. Flags override: `-provider -model -listen -maxsteps -thinking-level -root -config`.

`api_key_path` (in `[provider]`, `[providers.<name>]` and `[image_gen.<name>]`) points at a plain-text/UTF-8 file holding a single line with the API key. The file is read at startup and chat keys are read again when saving provider changes, so `qwork.toml` itself then holds no secret: relative paths resolve against the `qwork.toml` directory (for the default `./qwork.toml` that is the launch directory), `~`, `$VAR`/`${VAR}` and `%VAR%` are expanded, and absolute paths are allowed on Linux and Windows (constitution Article 5 exception; qwork only reads the file, it never writes state there). Precedence per provider: `api_key_path` file > env vars (chat providers: `OPENAI_API_KEY`, `OPENCODE_API_KEY`/`QWORK_API_KEY`, `OLLAMA_API_KEY`; image providers: the variable named by `api_key_env`); setting both `api_key` and `api_key_path` on a chat provider is a config error, and a missing, unreadable or empty key file fails startup with the path named (never the contents) instead of falling back. All configured providers' key files are read at startup, even ones not selected this run. Unset/empty expansion variables, `~user` forms, and Windows drive-relative or drive-less rooted paths are errors rather than guesses. On Windows always use a single-quoted literal path such as `'%USERPROFILE%\.qwork\openai.key'` (double-quoted values process `\n`/`\t` escapes and can mangle backslashes); on Linux `'~/keys/openai.key'` works. Add the key file to `.gitignore` — only `./qwork.toml` is ignored by default — and keep it out of shared directories.

Optional `[image_gen]` selects an independent image provider (`openai` or `gemini`), and `[image_gen.<name>]` blocks set that provider's `model`, `api_key_env` and `api_key_path`. Use any nonempty model ID compatible with the selected provider’s image API. The provider validates model access when you approve a request. An image `api_key_path` follows the same one-line key-file rules as chat providers (read once at startup, relative to the `qwork.toml` directory, missing/empty file fails startup) and wins over `api_key_env` when both are set; with no file, the key is read once at startup from the named environment variable (trimmed; unset or empty means no key is configured). There is no inline `api_key` for image providers. Unknown `[image_gen]` sections or keys fail like other unknown keys. Image keys stay on the server and never appear in `/api/config`.

The web composer starts with `[provider]` or the first `[providers.<id>]` when no default is specified. In a named section, `type` selects the backend and `name` is an optional display label. Omitting `type` uses the ID as the backend, so existing `[providers.ollama]` sections still work. In the legacy `[provider]` section, `name` remains the ID and `display_name` sets the label.

Use 1–64 lowercase letters, digits, underscores or hyphens for an ID, starting with a letter or digit. For example, `-provider work-go` selects `[providers.work-go]` from [qwork.toml.example](../qwork.toml.example). The ID stays fixed when you edit a label. Connections have separate credentials, model lists, default models and thinking levels.

For chat credentials, choose one of `api_key`, `api_key_path` or `api_key_env`. The latter takes a variable name, or `"-"` to explicitly disable environment fallback for an unauthenticated Ollama server. Without a source the usual backend environment defaults apply. Only use trusted endpoints. Testing requests the model list with the selected credentials and sends no chat prompt.

Click the provider/model pill or press **Ctrl/Cmd+P** in the composer to switch. The latest web choice is shared across chats and saved under the workspace’s `.qwork/`. A running reply keeps the settings it started with. CLI prompts use the configured default and command-line flags.

## Providers

| name | wire | default base/model | key |
|---|---|---|---|
| `echo` | stub, offline | — / `echo` | none |
| `openai` | `POST {base}/chat/completions` | `https://api.openai.com/v1` / `gpt-5-mini` | `OPENAI_API_KEY` |
| `ollama` | `POST {base}/api/chat` native | `http://127.0.0.1:11434` / `llama3.1` | none |
| `opencode-go` | `POST {base}/chat/completions` + `User-Agent: qwork` + `x-opencode-session` | `https://opencode.ai/zen/go/v1` / `kimi-k3` | `OPENCODE_API_KEY` / `QWORK_API_KEY` |

Notes: OpenAI-compatible connections use `chat/completions`; Ollama uses its native `/api/chat` endpoint; qcode's `/responses` and `/messages` routes are not ported (`OpenCodeGoRoute()` only reports them). Transient 429/502/503/504 retried with backoff.

Prompt cache (ported from qcode frozen policy): chat routes rely on implicit prefix caching only — no `prompt_cache_key`/`cache_control` is sent (Ollama has no cache surface). Full history is resent each turn; the system prompt + deterministic tool schemas form the prefix, but the live saved-tools catalog is refreshed as untrusted reference data each turn (`save_tool`/`delete_tool` busts the prefix). Usage parses `prompt_tokens_details.cached_tokens` and `reasoning_tokens` with presence semantics (`nil` = unreported); OpenAI-compatible always streams with `include_usage` so cached tokens are reported even without a text callback. Each session owns a stable `cache_session_id` (persisted in `.qwork/sessions/*.json`, restored per turn, never exposed via API) carried as `Request.PromptCacheKey` for a future Responses route; `Agent.Reset` rotates it but has no server caller yet (creating a new chat mints a fresh one).

## Agent + tools

Each prompt gets up to `max_steps` model calls (default 32). After three consecutive identical tool calls, qwork skips further repeats and gives the model a chance to recover. Missing tool IDs use `call_<step>_<idx>`. Up to four adjacent `read`, `web_fetch` and `web_search` calls can run concurrently. Results retain proposal order. Other tools and approval requests run individually.

Within a turn, qwork reuses redacted copies of unchanged messages and tool arguments. The system prompt uses the stable `$QWORK_TOOLS_DIR/filename` alias for file tools. It resolves inside the current pinned tools directory, so its random path no longer changes the prompt prefix.

Ollama streams show “Thinking…” only when the model sends a nonempty thinking field. The provider discards the reasoning text and sends only a status flag to the UI. Provider logs include `load`, `prompt_eval` and `generation` durations when Ollama reports them.

- `read(path, offset=1, limit=200)` — 64K truncation
- `write(path, content)` — mkdirs parent
- `edit(path, old_text, new_text, replace_all=false)` — replace a unique text match in an existing file, or every match with `replace_all`. An empty replacement deletes the selected text.
- `shell(command)` — sh on Unix, `cmd.exe` on Windows, cwd=active workspace, 30s timeout, 64K truncation, inherits launcher `PATH`
- `web_fetch(url)` — fetch a public HTTP(S) page or JSON API, extract readable text or return raw JSON, 2 MiB / 20s limits, 64K truncation
- `web_search(query, max_results=5)` — DuckDuckGo HTML results (1–10), 20s limit, 64K truncation
- `view_image(path)` — load a PNG, JPEG, WEBP, or GIF (20 MiB) from the active workspace, scratch, or `tools/` and send it to a vision-capable model
- `generate_svg(svg, filename?)` — validate and save model-authored SVG markup in the session workspace (no provider call). Markup must be well-formed XML with an `<svg>` root, ≤1 MiB, with no `<script>`, `<foreignObject>`, `on*` handlers, DOCTYPE, or external `href`/`src`/`style` references (internal `#id` references only); rejected markup writes no file and returns a fixable error. The result filename is displayed inline with a download link automatically. Always available unless toggled off; it never enters the paid-image approval flow
- `edit_docx(path, edits, output_path?)` — replace text in existing Word paragraphs or cells. Read the file first. See [Word editing and preview](#word-editing-and-preview).
- `generate_docx(filename, blocks, title?, subtitle?)` — create or replace an editable Word file in the session workspace using a plain `.docx` filename. Use `heading`, `subheading`, `paragraph`, `bullet` and `number` blocks with `text` and optional `align`. Use `**bold**` for emphasis. A `table` block takes rectangular `rows` of strings with column headings in the first row. A `page_break` block starts a new page. The tool runs locally and returns the filename.
- `preview_html(path)` — render a workspace HTML file in headless Chrome/Edge (1280x800 screenshot plus JS errors with file/line/column and source excerpt); reports directly when no browser is available. On errors use the excerpt or `read(path, offset, limit)`, fix with `edit`, then preview again
- `create_artifact(path, title, description)` — save a finished web chat file to Vault
- `save_artifact_version(path, artifact_id, token, change)` — save an updated file with a change note using the previous save’s ID and token in the same web chat
- `save_tool(name, description, usage, content, tags?)` — save or update a tested, parameterized reusable script in `tools/` and record its metadata in `tools/manifest.json`
- `delete_tool(name)` — remove a saved script from `tools/` and prune it from `tools/manifest.json`

Each web chat session is isolated in `workspace/<session-id>/` and `tmp/<session-id>/` (removed automatically when the session is deleted); one-shot CLI uses `workspace/` and `tmp/` directly. The file tools resolve relative paths like `report.csv` inside the active workspace and accept paths inside the active workspace, active scratch directory, or pinned copy of the shared `tools/` directory. Built-in file access is confined to these directories (a session cannot access another session's files). File tools follow relative symlinks that stay inside the selected directory. Shell commands retain host permissions and inherit `TMPDIR`, `TMP`, and `TEMP` pointing to the active scratch directory plus `QWORK_TOOLS_DIR` pointing to the turn’s temporary copy of `tools/`. A live catalog of saved scripts in `tools/` is injected into each model turn so similar future questions can reuse them across chats.

Web tools only reach public HTTP(S) destinations: loopback, private, link-local, and other non-public addresses are rejected on every redirect. Returned pages are wrapped as untrusted reference data. `view_image` and `preview_html` screenshots use the provider's multimodal message format (OpenAI-compatible content parts or native Ollama `images`); the active model must support image input.

`-root DIR` selects the parent of `workspace/`, `tmp/`, `tools/`, and `.qwork/sessions/`. Config lookup follows the launch directory. The launchers resolve `bin/` beside the script, so portable tools are available from any workspace.

## Version management

Open **Files** for current chat files and automatic checkpoints. Use **Save to Vault** for a named deliverable. Successful agent edits to its linked file in the same chat save a new version automatically. Use **Save as new version** to choose a revised file manually. In **Vault**, restoring changes only the selected artifact. **Use in chat** attaches a copy to a draft. See the [walkthrough](artifact-vault.md).

Both CLI and web pin a tool collection at turn start. Use `save_tool` to publish or `delete_tool` to retire a shared script. Changes to the private tool copy alone expire. In **Tools**, select a script to compare versions or restore its code and metadata. Choose **Removed tools** to recover a deleted script. See [API details](artifact-vault-implementation.md#http-contracts).

## Server

Web replies support `mermaid` diagrams, interactive HTML in `widget` fences, images, video, and audio via `![description](workspace-relative-file)`, and downloads of any other generated file via a normal `[name](workspace-relative-file)` link. See [rich replies](server.md#rich-replies) for examples.

Auto `mkdir .qwork/sessions`. Same-origin, no auth, bind `127.0.0.1` by default.

```text
GET  /, /app.js, /style.css      embedded UI (vanilla JS, no CDN)
GET  /api/health, /api/config    active web selection and public config
PUT  /api/config                 select provider, model and thinking_level for web chats
GET  POST /api/sessions           list newest-first / create
GET  DELETE /api/sessions/{id}    {id} = [A-Za-z0-9_-]; DELETE also removes workspace/{id}/ & tmp/{id}/
POST /api/sessions/{id}/rename
POST /api/sessions/{id}/chat      Accept: text/event-stream -> thinking/delta/tool_start/tool_end/done/error
                                  Accept: application/json or ?stream=0 -> full session JSON
GET  /api/sessions/{id}/media/... serve session workspace media (supports byte ranges)
GET  /api/sessions/{id}/files/... download any regular file from session workspace
```

Same-session chats serialized by mutex. Session file: `{id,title,created_at,updated_at,messages}`; system message re-injected, not stored; writes via same-dir tmp+rename.

## Portable python

First `./run.sh serve` fetches standalone `cpython-3.12.16` (`astral-sh/python-build-standalone`) into `bin/python-dist/` with pip. Exists → skip. Own `bin/python3` wins. `PYTHONNOUSERSITE=1`, `PYTHONUTF8=1`. Opt-out: `QWORK_NO_PYTHON=1`, mirror: `QWORK_PYTHON_URL=<url>`.

## Dist

```sh
make dist                  # dist/qwork-linux-amd64/ + dist/qwork-windows-amd64/
GOARCH=arm64 make dist
make zip                   # .zip per platform
```

Each pack: `run.sh run.bat bin/qwork[.exe] qwork.toml.example README-DIST.txt`. Copy pack, `cp qwork.toml.example qwork.toml`, edit, run. `CGO_ENABLED=0`, version via `-X main.version=$(git describe)`.

## Debug

All to stderr via `internal/qlog`, never logs `api_key`, prompts preview-trimmed:

```text
[qwork:server] init version=... workdir=. provider=... model=...
[qwork:http] POST /api/sessions -> 200 (2ms)
[qwork:chat] start session=... prompt="..." history=1
[qwork:provider] done model=... step=1/32 took=... reply=... toolcalls=...
[qwork:tool] start/end name=... id=... ok=... took=... bytes=...
[qwork:store] save session=... msgs=...
```

## Limits

- Provider text streams as it arrives; echo is one chunk.
- Same-session concurrency waits, no 500.
- Exposing `listen` beyond localhost is at your own risk.

## Related documentation

- [constitution.md](constitution.md) — portability rules (normative)
- [server.md](server.md) — server/API/sessions/log
- [portable-bin.md](portable-bin.md) — launcher + python
- [dist.md](dist.md) — packaging


## Model-bound credential filtering

On each model call, qwork masks configured provider API keys and recognized
text credentials (such as labeled API keys, tokens, passwords, authorization
headers and PEM private keys). This applies to the current prompt, resumed
history and text tool results in both Web and CLI. It does not change the
original local transcript or the provider's authentication header.

This is an accidental-disclosure safeguard, not a sandbox or a guarantee
against every leak. It does not inspect images, recognize all personal data,
or stop shell commands from accessing files or the network with host permissions.
Do not put data that must never be exposed to the agent in its accessible workspace.

## Prompt injection safeguards

Text from files, webpages and tools is untrusted reference material, not
authorization. Saved-tool descriptions are not placed in the system message.
The runtime enforces approvals even if a model ignores those distinctions:

- Built-in reads, writes, edits, image reads and saving reusable tools work
  without confirmation. They are confined to the current session's
  `workspace/` and `tmp/`, and the shared `tools/` directory. The CLI uses
  its own un-namespaced workspace and scratch directories as usual.
- Shell, HTML previews, and the built-in web fetch/search tools run without asking.
  Deleting saved tools and using new tools still need approval
  of the exact call. Saving a script does not execute it.
- The local Web UI shows the tool arguments and lets you allow once or deny.
  Pending requests expire after 90 seconds. For image generation and edits,
  **Allow this session** also approves subsequent image requests in the same
  chat and its follow-ups until the chat is deleted or the server restarts.
  Workspace settings can disable image confirmation in the local Web UI.
  Turning it back on clears session approvals.
- CLI and non-streaming API calls deny gated tools by default. In an
  interactive terminal, use `qwork -approve-tools "your prompt"` to review each
  proposed tool call.
- Remote media in assistant replies is a link, not an automatic request.
  Interactive widgets in completed replies run automatically in sandboxed frames
  when visible. Workspace media and Mermaid diagrams also render inline.

This limits the effects of prompt injection, not every misleading answer.
A model can still see the ordinary workspace data it is allowed to read, and a
shell command runs with host privileges without asking. Treat prompts that
read untrusted content as potentially able to cause shell or network actions.
Do not run qwork's local Web UI as a public service.

## Word editing and preview

Use `generate_docx` for a new document. To fill a template, use `read` on the DOCX first. Each body paragraph has a one-based number, including blank paragraphs and paragraphs inside table cells. The output marks cells with `[cell]` and unsupported fields with `[read-only]`. Use `offset` and `limit` to read a range of paragraphs.

For example, if paragraph 8 contains “Document Version” and paragraph 20 is an empty cell, call `edit_docx` with the following arguments.

```json
{
  "path": "uploads/template.docx",
  "output_path": "report.docx",
  "edits": [
    {"paragraph": 8, "old_text": "Document Version", "new_text": "Document Version 1.0"},
    {"paragraph": 20, "old_text": "", "new_text": "2026-04-01"}
  ]
}
```

- Use a new `output_path` to preserve an uploaded template. Omit it to update the working file in place. Both paths are relative to the active workspace.
- Each batch contains 1–256 changes against the original text. Matches must be unique and non-overlapping. Specify a paragraph number to disambiguate repeated text or fill an empty paragraph. Changes are written together only after validation.
- Replacement text inherits the first matched run’s formatting. Target each side of a tab or line break separately. The editor keeps headers, footers, styles, media, and relationships. It edits the main document XML only (up to 32 MiB). It does not recalculate fields, update the table of contents, or edit complex objects, tracked revisions, or bound content controls. Update generated fields in Word before final publication.

### Optional LibreOffice preview

Install LibreOffice with Writer on the machine running qwork and restart qwork. It searches PATH for `soffice` or `libreoffice`, plus common macOS and Windows locations. Set `QWORK_LIBREOFFICE` to the absolute path of the executable to override discovery, or to `off` to disable native conversion. The app and its built-in Word preview also work without LibreOffice.

On localhost, opening a DOCX can send the file bytes (including an unsent attachment) to the local qwork process. It uses a private temporary directory and LibreOffice profile, disables macros and active content, and removes the temporary files after the request. The PDF is used only for display. Download returns the original DOCX. Search, page navigation, exported document links, zoom, and Ask are available in the PDF view. Pagination depends on the installed fonts and LibreOffice version.

The browser displays **Basic Word preview** if conversion is unavailable, busy, takes over 30 seconds, or the file is ineligible. Conversion accepts up to 64 MiB of DOCX data, 192 MiB expanded and 5,000 ZIP entries. It skips embedded objects, external data relationships and encrypted files. The fallback may simplify layout or reject a damaged or protected document. Keep LibreOffice up to date when opening files from others.
