# qwork — local AI workbench

> A client-server program that runs on your machine: all computation lives inside this one program,
> and the browser drives it over `localhost` only. The UI is modeled on ChatGPT for now.

Extracted from [qcode](https://github.com/DemonGiggle/qcode) `@ a0ec122` —
the core loop + basic tool calls — it has since grown into server + web (single binary, browser over localhost).

> Constitution first: the supreme principles of this product live in [`docs/constitution.md`](./docs/constitution.md) —
> the whole directory travels together, and config and output live only inside the working directory.

## Product concept

```text
+------------------+     localhost      +------------------+
|  qwork (local)   |  <-------------->  |  Browser (thin)  |
|                  |   http://         |                   |
|  agent loop      |   127.0.0.1:7788  |  multiple chats   |
|  tools           |                   |  like ChatGPT     |
|  provider conn.  |                   |  list left, chat  |
|  workdir = cwd   |                   |  on the right     |
+------------------+                   +-------------------+
```

- **Local compute**: agent inference, tool execution (read / write / shell) and provider
  calls all run inside the `qwork` binary — no external services required.
- **The browser is just a shell**: it talks over `localhost`, there is no backend cloud; close `qwork`
  and there is nothing left.
- **Working directory = the whole thing travels**: whichever directory you launch `qwork` from is the working directory.
  Config is read from `./qwork.toml` only, output is written to `./.qwork/` only, and nothing ever touches `~/.config`-style system paths.
  The tools' read / write / shell are all confined to this directory. See the constitution.
- **Multiple chats**: the web UI works like ChatGPT — a column of history on the left,
  the current conversation on the right; start new topics, switch, keep chatting.

## Web UI (modeled on ChatGPT)

```text
+--------+----------------------------------+
| New    |  Current chat title         ...  |
+--------+----------------------------------+
| Search |                                  |
|-------- |  user: take a look at this repo |
| Chat 1 |                                  |
| Chat 2 |  assistant: sure, here is the…   |
| Chat 3 |  [tool: read go.mod]             |
| ...    |                                  |
|        |  > input box .............. [Send]|
+--------+----------------------------------+
```

The first version is live (see `docs/server.md`):

- Left: chat list + new chat + switching + search (frontend filter)
- Right: message stream + input box + send (`Enter` sends, `Shift+Enter` newline)
- Streaming output: SSE `delta / tool_start / tool_end / done` (whatever the provider gives, shown live)
- Rename and delete already done; simple code block rendering (``` + `inline`, no highlighting) done
- Later: code highlighting, server-side search, multi-select delete

## Server

A single binary that is also:

```text
cmd/qwork            entry point
  ├─ http server     127.0.0.1:7788, serves embedded web + /api
  ├─ agent loop      internal/agent (moved over from qcode)
  ├─ tools           internal/tools (read / write / shell)
  └─ provider        internal/llm (echo stub first, qcode to follow)
```

CLI + server + web are all working now:

- [x] core loop + tool call, compiles and runs
- [x] config file loading (`qwork.toml`, only the four sections that are needed)
- [x] real providers (`openai` chat-completions + native `ollama` `/api/chat` + `opencode-go` chat-completions, copied from qcode with simplifications)
- [x] http server + embedded web static files (`internal/server/web/`, `go:embed`, no CDN)
- [x] multi-chat sessions API + persistence (`./.qwork/sessions/<id>.json`, SSE streaming)

## Providers (copied from qcode)

What qcode's `internal/llm` already supports, to be ported in order:

```text
ollama       local models, most convenient for development
openai       primarily the Responses API
gemini       native + OpenAI-compatible, both flavors
chatgpt      Codex account system
opencode-go  compatibility layer
```

`qwork` does not port everything at once; the first batch is `openai + ollama + opencode-go`
to get the server → agent → provider path working end to end; the rest come later.

`opencode-go` currently only does `/chat/completions` (same wire format as `openai`, plus
`User-Agent: qwork` + `x-opencode-session`). Some qcode models go through
`/responses` / `/messages`; that part has not been ported yet, `OpenCodeGoRoute()` is just a lookup table reminder.

## Config (only what's needed now)

Start with one simple TOML, not the whole qcode machinery — server, agent loop,
provider, and one reasoning hint (thinking_level).

Portability rule: `./qwork.toml` is the only file read by default; there is no home-directory fallback.
`-config` can point elsewhere explicitly — that's the exception, not the default.

```toml
# qwork.toml (place it in the run directory)

[server]
listen = "127.0.0.1:7788"

[agent]
max_steps = 32

[provider]
name = "openai"      # echo / openai / ollama / opencode-go
model = "gpt-5-mini"
api_key = ""         # empty → falls back to OPENAI_API_KEY
base_url = ""        # empty → default; set to override (for ollama / self-hosted)
thinking_level = ""  # "" = default; off/minimal/low/medium/high/xhigh (none = off)
```

Notes:

- `server.listen`: localhost-only by default, not exposed. Change the port here if you need to.
- `agent.max_steps`: how many rounds one prompt may spin the model, maps to the CLI's `-maxsteps`.
- `provider.name / model`: will map directly onto qcode's provider kind.
- `api_key / base_url`: empty string = default / env var; set = override.
- `provider.thinking_level`: reasoning effort hint ("" = provider default).
  `openai`/`opencode-go` send `reasoning_effort`, `ollama` sends `think`,
  `echo` ignores it. Override per run with `-thinking-level <level>`.
  qcode's layered config, profiles, and redaction are still not ported;
  thinking_level is the one plain per-provider hint allowed by the constitution.

## Directory layout

```text
docs/constitution.md       the constitution: the whole directory travels, highest authority, read this first
docs/server.md             web + server + sessions: how to run, API, file format, portability notes
docs/portable-bin.md       portable ./bin explained: how the launcher fixes PATH, how python is carried
docs/dist.md               release packages: make dist / zip output layout, copy-and-go workflow
Makefile                   release pipeline: build / dist-linux / dist-windows / zip / clean
run.sh / run.bat           launchers: prepend ./bin to PATH, then start (Linux / Windows)
bin/                       portable tools home: qwork + python etc., not committed to git, carried by copying the directory
cmd/qwork/main.go        entry point: with a prompt it runs the CLI, `serve` or no prompt runs the web server
internal/agent/          core loop (system/user/tool loops, maxSteps,
                         blocks the same tool called 3x in a row identically, fills in call_<step>_<idx> ids,
                         SetHistory + tool observer for the server)
internal/sessions/       multi-chat persistence (./.qwork/sessions/<id>.json, portable file store)
internal/server/         localhost http + embedded web (go:embed) + sessions API + SSE
internal/server/web/     frontend trio: index.html + app.js + style.css (vanilla, no CDN)
internal/config/         qwork.toml loader (server/agent/provider sections, zero-dep hand-written mini parser)
internal/llm/            Provider interface + echo (runs without a key) + openai (chat-completions)
                         + ollama (native /api/chat) + opencode-go + NewProvider factory
internal/tools/          read / write / shell (confined to root, shell 30s timeout)
.qwork/                  runtime output (sessions/ wired up; logs/ tmp/ reserved; not committed to git)
```

## Build & run (web is the main act, CLI still around)

Development goes through `make` (version auto-tracks `git describe`):

```sh
make build   # = CGO_ENABLED=0 go build -o ./bin/qwork ./cmd/qwork
make vet
make test
cp qwork.toml.example qwork.toml   # without this file, the echo stub is used

# Portable launch: always go through run.sh (Linux) / run.bat (Windows);
# they prepend ./bin to PATH before starting, see docs/portable-bin.md

# --- web (main flow) ---
./run.sh serve                       # reads ./qwork.toml, opens http://127.0.0.1:7788
./run.sh serve -listen 127.0.0.1:8899
./run.sh -provider ollama -model llama3.1 serve
# no prompt argument in the terminal also lands in serve (web is the real product)

# --- one-shot CLI (with a prompt it's the CLI) ---
./run.sh "hello qwork"
./run.sh -maxsteps 10 -root /tmp/ws "read go.mod"
echo "hi" | ./run.sh
./run.sh -config ./qwork.toml -provider ollama -model llama3.1 "hi"
```

To carry it to a machine with no environment, use the release package (see `docs/dist.md`):

```sh
make dist    # produces dist/qwork-linux-amd64/ + dist/qwork-windows-amd64/
make zip     # pack those into dist/qwork-<version>-<os>-amd64.zip for easy carrying

# copy one package over; set up the config and go:
cp -r dist/qwork-linux-amd64 /tmp/demo-work
cd /tmp/demo-work
cp qwork.toml.example qwork.toml
vim qwork.toml      # fill in api_key or switch to ollama
./run.sh serve      # web opens at http://127.0.0.1:7788
./run.sh "hello qwork"   # one-shot CLI still works
```

Running `./bin/qwork` directly also works, but it does not prepend `PATH`;
if you need carried-along tools like `./bin/python`, go through `run.sh / run.bat`.

provider notes (`internal/llm`, simplified copy from qcode):

```text
echo    no key needed, local fake replies, the default when no config exists
openai  POST {base}/chat/completions, reads OPENAI_API_KEY when api_key is unset
ollama  POST {base}/api/chat stream:false, default http://127.0.0.1:11434, no key needed
```

server mode usage (implemented):

```sh
./run.sh serve             # starts in the current directory, reads ./qwork.toml
open http://127.0.0.1:7788 # chat in your browser (see docs/server.md)
```
