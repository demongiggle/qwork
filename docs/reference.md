# qwork reference

[Back to the README](../README.md)

This reference collects command-line usage, configuration keys, built-in tools, and limits. For guided setup see [Configuration](configuration.md); for everyday web UI use see the [User guide](user-guide.md); for tool approval rules see [Security](security.md).

## Layout

```text
<workdir>/          # cwd = workdir, data follows cwd not binary
  qwork.toml        # only config source (or -config)
  .qwork/achievements/  # optional local web progress
  .qwork/sessions/  # one <id>.json per chat, auto-created
  workspace/        # workspace/<session-id>/ per web chat (.cli/ in CLI)
  tmp/              # tmp/<session-id>/ scratch per web chat (.cli/ in CLI)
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

For guided setup — adding providers in the web UI, ChatGPT sign-in, key files, and legacy key migration — see [Configuration](configuration.md). This section is the compact key reference.

Unknown keys fail. Flags override: `-provider -model -listen -maxsteps -thinking-level -root -config`.


```toml
[server]
listen = "127.0.0.1:7788"
[agent]
max_steps = 32
[provider]
name = "openai"   # echo / chatgpt / openai / ollama / opencode-go
model = "gpt-5-mini"
# api_key_path = "./keys/openai.key" # one-line key file
base_url = ""     # empty = provider default
thinking_level = ""  # "",off,minimal,low,medium,high,xhigh
# [image_gen]
# provider = "openai" # or "gemini"
# [image_gen.openai]
# model = "gpt-image-1.5"
# api_key_path = "./keys/image-openai.key"
# [image_gen.gemini]
# model = "gemini-3.1-flash-image"
# api_key_path = "./keys/image-gemini.key"
```

Chat providers can use a generated `api_key_ref` from the [OS credential store](configuration.md#os-credential-store). Use `api_key_path` for file-based credentials in `[provider]`, `[providers.<name>]` or `[image_gen.<name>]`. Each file must contain one UTF-8 line and meet the [key file permission requirements](configuration.md#key-file-permissions). qwork reads all configured files at startup, even for inactive providers, and reloads chat keys when saving provider changes. An unreadable, unsafe, empty or invalid file stops startup. See [Migrating old keys](configuration.md#migrating-old-keys) for older configurations.

Paths are relative to the configuration directory. Absolute paths and `~`, `$VAR`, `${VAR}` and `%VAR%` expansion are supported. Empty or unset variables, `~user`, drive-relative paths and Windows rooted paths without a drive are rejected. Use single quotes on Windows, e.g. `'%USERPROFILE%\.qwork\openai.key'`, to preserve backslashes. On Linux, `'~/keys/openai.key'` works. Keep key files private and outside source control.

Optional `[image_gen]` selects an independent image provider (`openai` or `gemini`). Set `model` and `api_key_path` in `[image_gen.<name>]`. Use any nonempty model ID compatible with the provider’s image API. The provider validates model access when you approve a request. Image keys stay on the server and never appear in `/api/config`.

The web composer starts with `[provider]` or the first `[providers.<id>]` when no default is specified. In a named section, `type` selects the backend and `name` is an optional display label. Omitting `type` uses the ID as the backend, so existing `[providers.ollama]` sections still work. In the legacy `[provider]` section, `name` remains the ID and `display_name` sets the label.

Use 1–64 lowercase letters, digits, underscores or hyphens for an ID, starting with a letter or digit. For example, `-provider work-go` selects `[providers.work-go]` from [qwork.toml.example](../qwork.toml.example). The ID stays fixed when you edit a label. Connections have separate credentials, model lists, default models and thinking levels.

Without a stored key or key file, chat providers can read their standard environment variables (`OPENAI_API_KEY`, `OPENCODE_API_KEY` or `QWORK_API_KEY`, and `OLLAMA_API_KEY`). Set `auth = "none"` to disable this fallback for unauthenticated Ollama. Only use trusted endpoints. Testing requests the model list with the selected credentials and sends no chat prompt.

Click the provider/model pill or press **Ctrl/Cmd+P** in the composer to switch. Each chat and follow-up saves its own choice under the workspace’s `.qwork/`. A running reply keeps the settings it started with. CLI prompts use the configured default and command-line flags.


## Providers

| name | wire | default base/model | key |
|---|---|---|---|
| `echo` | stub, offline | — / `echo` | none |
| `openai` | `POST {base}/chat/completions` | `https://api.openai.com/v1` / `gpt-5-mini` | OS store, `api_key_path` or `OPENAI_API_KEY` |
| `ollama` | `POST {base}/api/chat` native | `http://127.0.0.1:11434` / `llama3.1` | optional OS store, `api_key_path` or `OLLAMA_API_KEY` |
| `opencode-go` | `POST {base}/chat/completions` + `User-Agent: qwork` + `x-opencode-session` | `https://opencode.ai/zen/go/v1` / `kimi-k3` | OS store, `api_key_path`, `OPENCODE_API_KEY` or `QWORK_API_KEY` |

Notes: OpenAI-compatible connections use `chat/completions`; Ollama uses its native `/api/chat` endpoint; the `/responses` and `/messages` routes are not used; the internal helper only reports them. Transient 429/502/503/504 retried with backoff.

Prompt cache: chat routes rely on implicit prefix caching only — no `prompt_cache_key`/`cache_control` is sent (Ollama has no cache surface). Full history is resent each turn; the system prompt + deterministic tool schemas form the prefix, but the live saved-tools catalog is refreshed as untrusted reference data each turn (`save_tool`/`delete_tool` busts the prefix). Usage parses `prompt_tokens_details.cached_tokens` and `reasoning_tokens` with presence semantics (`nil` = unreported); OpenAI-compatible always streams with `include_usage` so cached tokens are reported even without a text callback. Each session owns a stable `cache_session_id` (persisted in `.qwork/sessions/*.json`, restored per turn, never exposed via API). Creating a new chat mints a fresh one.


## Agent + tools

Each prompt gets up to `max_steps` model calls (default 32). After three consecutive identical tool calls, qwork skips further repeats and gives the model a chance to recover. If three consecutive Word creation calls report the same missing block text, qwork omits the generator from the next model request even if the title or subtitle changed. Missing tool IDs use `call_<step>_<idx>`. Up to four adjacent `read`, `list_directory`, `web_fetch` and `web_search` calls can run concurrently. Results retain proposal order. Other tools and approval requests run individually.

Within a turn, qwork reuses redacted copies of unchanged messages and tool arguments. The system prompt uses the stable `$QWORK_TOOLS_DIR/filename` alias for file tools. It resolves inside the current pinned tools directory, so its random path no longer changes the prompt prefix.

Ollama streams show “Thinking…” only when the model sends a nonempty thinking field. The provider discards the reasoning text and sends only a status flag to the UI. Provider logs include `load`, `prompt_eval` and `generation` durations when Ollama reports them.

- `list_directory(path=".", offset=1, limit=200)` — list one level of the current workspace, scratch directory or pinned tools without a shell. Use a relative workspace path, an absolute path inside an allowed directory, or `$QWORK_TOOLS_DIR`. Results include hidden names and entry types, sorted by name. Follow the returned 1-based offset for the next page. Each page is limited to 200 entries and 64 KiB.
- `read(path, offset=1, limit=200)` — 64K truncation
- `write(path, content)` — mkdirs parent
- `edit(path, old_text, new_text, replace_all=false)` — replace a unique text match in an existing file, or every match with `replace_all`. An empty replacement deletes the selected text.
- `shell(command)` — isolated offline `sh` on Linux or `cmd.exe` on Windows, 30s timeout, 64 KiB output limit. See [Shell isolation](shell-isolation.md)
- `web_fetch(url, mode="auto", preview=true, max_chars=65536)` — read a public resource and optionally show a [web preview](#web-previews).
- `web_search(query, max_results=5)` — DuckDuckGo HTML results (1–10), 20s limit, 64K truncation
- `view_image(path)` — load a PNG, JPEG, WEBP, or GIF (20 MiB) from the active workspace, scratch, or `tools/` and send it to a vision-capable model
- `generate_svg(svg, filename?)` — validate and save model-authored SVG markup in the session workspace (no provider call). Markup must be well-formed XML with an `<svg>` root, ≤1 MiB, with no `<script>`, `<foreignObject>`, `on*` handlers, DOCTYPE, or external `href`/`src`/`style` references (internal `#id` references only); rejected markup writes no file and returns a fixable error. In chats and follow-ups, providers that stream tool arguments can show validated previews as SVG elements finish. Native Ollama web chats request a dedicated `qwork-svg` text fence because native tool calls deliver complete argument objects. The app converts a completed fence into the usual validated tool call. Ordinary `svg` code examples stay as text. Drafts are temporary. The saved image appears inline with a download link after validation. Always available unless toggled off; it never enters the paid-image approval flow
- `edit_docx(path, edits, output_path?)` — replace text in existing Word paragraphs or cells. Read the file first. See [Word editing and preview](#word-editing-and-preview).
- `generate_docx(filename, blocks, title?, subtitle?)` — create or replace an editable Word file in the session workspace using a plain `.docx` filename. Use `heading`, `subheading`, `paragraph`, `bullet` and `number` blocks with `text` and optional `align`. Use `**bold**` for emphasis. A `table` block takes rectangular `rows` of strings with column headings in the first row. A `page_break` block starts a new page. The tool runs locally and returns the filename.
- `preview_html(path)` — render a workspace HTML file in headless Chrome/Edge (1280x800 screenshot plus JS errors with file/line/column and source excerpt); reports directly when no browser is available. On errors use the excerpt or `read(path, offset, limit)`, fix with `edit`, then preview again
- `create_artifact(path, title, description)` — save a finished web chat file to Vault
- `save_artifact_version(path, artifact_id, token, change)` — save an updated file with a change note using the previous save’s ID and token in the same web chat
- `save_tool(name, description, usage, content, tags?)` — save or update a tested, parameterized reusable script in `tools/` and record its metadata in `tools/manifest.json`
- `delete_tool(name)` — remove a saved script from `tools/` and prune it from `tools/manifest.json`

Each web chat session is isolated in `workspace/<session-id>/` and `tmp/<session-id>/` (removed automatically when the session is deleted); one-shot CLI uses `workspace/.cli/` and `tmp/.cli/`. The file tools resolve relative paths like `report.csv` inside the active workspace and accept paths inside the active workspace, active scratch directory, or pinned copy of the shared `tools/` directory. Built-in file access is confined to these directories (a session cannot access another session's files). File tools follow relative symlinks that stay inside the selected directory. For shell commands use relative filenames, `TMPDIR` for scratch and `QWORK_TOOLS_DIR` for the turn's read-only tool snapshot. A live catalog of saved scripts in `tools/` is injected into each model turn so similar future questions can reuse them across chats.

Web tools only reach public HTTP(S) destinations: loopback, private, link-local, and other non-public addresses are rejected on every redirect. Returned pages are wrapped as untrusted reference data. `view_image` and `preview_html` screenshots use the provider's multimodal message format (OpenAI-compatible content parts or native Ollama `images`); the active model must support image input.

`-root DIR` selects the parent of `workspace/`, `tmp/`, `tools/`, and `.qwork/sessions/`. Config lookup follows the launch directory. The launchers resolve `bin/` beside the script, so portable tools are available from any workspace.


### Web previews

`web_fetch` makes public HTTP(S) GET requests. In chats and follow-ups, the tool card shows download progress and a sample of incoming text. Expand the card to inspect the result. Binary previews stay outside the model context. Use `download_file` separately to save an original in the workspace.

| Format | Fetch limit | Result |
|---|---:|---|
| HTML, XHTML, JSON, Markdown, source code, YAML, TOML and other text | 2 MiB | Readable text, basic code highlighting or an expandable JSON tree |
| CSV, TSV, XML, RSS and Atom | 5 MiB | Tables or extracted fields |
| SVG | 1 MiB | Validated static image with active elements and external resources blocked |
| PNG, JPEG and WebP | 10 MiB | Re-encoded PNG preview up to 1,600 pixels on the longest side, from at most 16 million source pixels |
| PDF | 25 MiB | Text from up to 100 pages and an on-demand page viewer. No OCR. Files above 2,000 pages are rejected |
| DOCX, XLSX and PPTX | 25 MiB | Extracted paragraphs, worksheet values or slide text. Layout and embedded objects are omitted |
| ZIP | 25 MiB | Entry names and sizes only. ZIP and Office packages allow up to 2,048 entries and 64 MiB declared expanded size |
| Audio | 50 MiB | On-demand MP3, MP4, WebM, Ogg, WAV or FLAC player |
| Video | 100 MiB | On-demand MP4, WebM or Ogg player with a first-frame preview |

**Modes**

`auto` selects a handler from the response type. `text` requests readable content. `structured` requests JSON, including CSV rows as arrays. `links` lists up to 128 HTTP(S) links in an HTML document without following them. `metadata` summarizes the resource. `preview` shows content in chat while returning a summary to the model. Set `preview=false` to suppress the card and progress events. `max_chars` limits the returned body to 1–65,536 Unicode characters. The total result, including source and headers, is capped at 64 KiB. Truncation may cut a structured result short.

Text must be UTF-8 or ASCII. Requests have a 20-second timeout and follow up to five checked redirects. The browser receives extracted content without running page scripts or automatically loading external images. A separate parser process handles raster images, PDFs and Office/ZIP packages with a clean environment, an eight-second deadline and memory monitoring. It is not a full OS sandbox. Macros are never run. Unknown or incompatible types, malformed documents and over-limit files may be rejected.

Binary previews and preview-only text use a shared in-memory cache of up to 48 entries and 128 MiB. They expire after 20 minutes, on eviction or at restart. Ordinary text results remain in chat history. Media inspection reads up to 64 KiB initially. Larger media requires a known size. **Load preview** requests metadata and a video frame through qwork. Playback depends on browser codec support. The proxy limits single byte ranges to 4 MiB, and each preview to 256 upstream requests and four file lengths of transfer budget. An origin that ignores ranges may send the full file on first playback and may not support seeking.

## Version management

Open **Files** for current chat files and automatic checkpoints. Use **Save to Vault** for a named deliverable. Successful agent edits to its linked file in the same chat save a new version automatically. Use **Save as new version** to choose a revised file manually. In **Vault**, restoring changes only the selected artifact. **Use in chat** attaches a copy to a draft. See the [walkthrough](artifact-vault.md).

Both CLI and web pin a tool collection at turn start. Use `save_tool` to publish or `delete_tool` to retire a shared script. Changes to the private tool copy alone expire. In **Tools**, select a script to compare versions or restore its code and metadata. Choose **Removed tools** to recover a deleted script. See [API details](artifact-vault-implementation.md#http-contracts).


## Server

Web replies support `mermaid` diagrams, interactive HTML in `widget` fences, images, video, and audio via `![description](workspace-relative-file)`, and downloads of any other generated file via a normal `[name](workspace-relative-file)` link. See [rich replies](server.md#rich-replies) for examples.

Auto `mkdir .qwork/sessions`. Same-origin, no auth, bind `127.0.0.1` by default.

```text
GET  /, /app.js, /style.css      embedded UI (vanilla JS, no CDN)
GET  POST /api/achievements       read progress / submit local web actions
GET  /api/health, /api/config    new chat defaults and public config
PUT  /api/config                 set new chat defaults and workspace image settings
GET  PUT /api/config?session=ID   chat selection, add &branch=ID for a follow-up
GET  POST /api/sessions           list newest-first / create
GET  DELETE /api/sessions/{id}    {id} = [A-Za-z0-9_-]; DELETE also removes workspace/{id}/ & tmp/{id}/
POST /api/sessions/{id}/rename
POST /api/sessions/{id}/chat      Accept: text/event-stream -> thinking/delta/tool_start/tool_end/done/error
                                  Accept: application/json or ?stream=0 -> full session JSON
GET  /api/sessions/{id}/media/... serve session workspace media (supports byte ranges)
GET  /api/sessions/{id}/files/... download any regular file from session workspace
```

Same-session chats serialized by mutex. Session file: `{id,title,created_at,updated_at,messages}`; system message re-injected, not stored; writes via same-dir tmp+rename.


## Workspace achievements

Open the badge above **Settings** or beside the collapsed sidebar button to see your level, XP and progress on each achievement. **Settings → Appearance** controls the badge and notifications in this browser. Hiding them leaves workspace progress active. All web chats in the same work root share the same progress. CLI activity and old chat history are excluded.

The first use of a feature earns triple its base XP. A main chat reply earns 5 XP, a document preview earns 10, Ask on a PDF earns 25, and saving a reusable tool earns 60. The first reply also unlocks Hello World for 20 bonus XP, bringing the total to 35. Main chat XP is capped at 50 per local calendar day. Bonuses are separate and awarded once. Changing the theme and switching models each score once. Approvals, package installs, token use and paid image generation give no XP. Levels never change tool permissions or billing.

At level 4 (600 XP), **Donate** appears at the bottom of **Settings**. A one-time notice offers a shortcut when the workspace reaches or passes that level. Hiding achievement notifications suppresses the notice and keeps the links available. The optional Ko-fi (outside Taiwan) and Portaly (Taiwan) links open in a new tab only when clicked. Donating has no effect on progress.

The browser reports completed actions to the local server with an action ID and a digest used to ignore repeats. The server keeps counters, awards and the most recent 2,048 action keys in `.qwork/achievements/progress.json`. Repeating an old action after its key expires can score again. Progress is best effort. If storage is busy, unreadable or from a newer version, the update is skipped and the original operation continues. No progress is sent to a model or remote service.

For contributors, edit XP, thresholds and milestones in [rules.go](../internal/achievements/rules.go). Keep persisted IDs stable. Map new browser signals in [activity.js](../internal/server/web/activity.js) and test success, failure and replay. Use explicit tool results and UI events. The observer ignores shell text and the contents of conversations and files.

## Portable python

First `./run.sh serve` fetches standalone `cpython-3.12.16` (`astral-sh/python-build-standalone`) into `bin/python-dist/` with pip. Exists → skip. Own `bin/python3` wins. `PYTHONNOUSERSITE=1`, `PYTHONUTF8=1`. Opt-out: `QWORK_NO_PYTHON=1`, mirror: `QWORK_PYTHON_URL=<url>`.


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

## Model-bound credential filtering

On each model call, qwork masks configured provider API keys and recognized
text credentials (such as labeled API keys, tokens, passwords, authorization
headers and PEM private keys). This applies to the current prompt, resumed
history and text tool results in both Web and CLI. It does not change the
original local transcript or the provider's authentication header.

Credential masking does not inspect images or recognize every type of personal data. Shell isolation is enforced separately by the OS.
Do not put data that must never be exposed to the agent in its accessible workspace.


## One-time permissions

The local Web UI displays the operation, access, exact arguments and expiry.
Select **Allow once** or **Deny**. In an interactive terminal, run
`qwork -approve-tools "your prompt"` and enter the displayed one-time code.
Press Enter to deny. A timeout retires the CLI approval reader for that run
so a late response cannot approve a later operation.

Each grant matches one request in the current chat, follow-up or CLI run.
The 90-second deadline applies to starting the operation. Rejection, cancellation,
steering while waiting, expired or replayed decisions and altered arguments
cannot start that operation. Without a local review channel the request fails
closed. Non-streaming API calls and unattended CLI runs cannot approve.
Image generation settings never authorize these tools.

| Tool | Requested access and limits |
| --- | --- |
| `list_documents` | Names of supported files directly in one folder with up to 500 entries. No recursive listing. |
| `import_document` | Copy a file into the workspace using its original name. The model may subsequently read the copy. |
| `export_document` | Copy a workspace file under its original name. Set `overwrite` to false to create a new file or true to replace an existing one. |
| `copy_session_document` | Copy a top-level file from the specified main chat ID. No transcript, scratch or follow-up access. |
| `download_file` | One GET into a new workspace file. |
| `upload_file` | One POST of the entire workspace file as raw bytes to a public HTTPS URL. Review the destination and file before approving. |
| `git_clone` | Shallow clone one public HTTPS repository into a new workspace folder. Review both `url` and `destination`. |


Document tools use a single filename, up to 32 MiB, directly under the active
workspace or the home directory's `Desktop`, `Documents` or `Downloads` folder.
Supported extensions are PDF, DOCX, XLSX, PPTX, CSV, TSV, TXT, MD, JSON, PNG,
JPG, JPEG and WebP. Avoid links, hidden files and credential names. Configured
key files and settings are excluded. Ordinary documents can still contain
sensitive data. Keep private material out of files you authorize.

Transfers do not follow redirects or accept custom authentication headers.
Use public HTTPS URLs without credentials. Query fields are limited to common
date, symbol, pagination and format parameters. Private and loopback GETs
also require the operator to set `QWORK_LOCAL_GET_URLS` before starting qwork.
Use one exact URL per line with a literal IP and explicit port, such as
`http://127.0.0.1:8090/prices`. Only enable trusted read-only endpoints.
Each use still prompts. Private uploads and link-local addresses are blocked.

### Python package installation

The `pip_install` tool and standalone `pip install`, `pip3 install` and
`python -m pip install` commands run automatically. For example,
`pip install pandas openpyxl==3.1.5` lets pip choose compatible versions
of pandas and dependencies while pinning openpyxl. Use PyPI names, extras
and version constraints. No custom indexes, VCS references, local paths,
requirements files or arbitrary installer flags are forwarded.

qwork starts pip in a disposable sandbox without the conversation files.
qwork retrieves official PyPI project indexes and checks the SHA-256
of advertised distributions. Both native and pure Python wheels work.
Source builds need a compatible toolchain and build dependencies already
available in the sandbox. The installer has a ten-minute time budget.

Successful installs replace the shared package directory
`bin/python-dist/qwork-packages/`. Ordinary sandbox Python processes
load it via `PYTHONPATH`. Python's isolated mode (`-I`) ignores that
variable. The installation survives closing a chat and restarting qwork.
A failed install leaves the previous packages in place. Run only one
installation at a time.

**Trust boundary** — New packages can run code in later sandbox sessions.
An incompatible upgrade can also disrupt other chats. Disable `pip_install`
to prevent automatic installs. The shell remains offline and cannot modify
the portable runtime directly.

### Cloning a public repository

```json
{"url":"https://github.com/example/project.git","destination":"project"}
```

Use an up-to-date Git at `/usr/bin/git` on Linux or
`%ProgramFiles%\Git\cmd\git.exe` on Windows. The destination is a single
new folder in this chat. Use letters, digits, underscores, dots or hyphens,
starting with a letter, digit or underscore. Existing folders are never reused.

qwork runs Git in a temporary directory with a clean environment. A temporary
loopback relay forwards only Git discovery and upload-pack requests to the
approved public HTTPS repository on port 443. Use the canonical Smart HTTP
URL without embedded credentials, query parameters, fragments or redirects.
Each response is limited to 64 MiB. The operation times out after 90 seconds.
qwork checks the staged tree for portable paths, at most 20,000 entries and
256 MiB before completing the copy into the workspace. Allow additional
disk space for Git staging and workspace history.

The clone includes `.git`, the original remote URL and one commit from the
default branch. Symbolic links are checked out as text. There is no sign-in,
host Git configuration, hook execution, submodule recursion or LFS download.
A clone approval does not authorize later fetches or pushes. Treat repository
content as untrusted input.


## Prompt injection safeguards

Text from files, webpages and tools is untrusted reference material, not
authorization. Saved-tool descriptions are not placed in the system message.
The runtime enforces approvals even if a model ignores those distinctions:

- Built-in directory listings, reads, writes, edits, image reads and saving reusable tools work
  without confirmation. They are confined to the current session's
  `workspace/` and `tmp/`, and the shared `tools/` directory. The CLI uses
  reserved `.cli` subdirectories for workspace and scratch.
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

Untrusted input may still prompt the model to send session data to a provider or web tool. The shell's network restrictions only apply to its own process tree.
Do not run qwork's local Web UI as a public service.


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

- [User guide](user-guide.md) — conversations, previews, settings, image generation
- [Configuration](configuration.md) — providers, API keys, legacy key migration
- [Security](security.md) — approval model and safeguards overview
- [Web server](server.md) — server, HTTP API, sessions, debug log
- [Portable launchers](portable-bin.md) — launcher behavior and bundled Python
- [Packaging](dist.md) — distribution archives
- [Development](development.md) — build, test, and release procedures
- [Portability rules](constitution.md) — normative design rules
