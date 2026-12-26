# qwork

**The portable AI workbench that lives next to your files.**

One Go binary. A browser UI for real work, a terminal for quick prompts. Your config, chats, and workspace travel together in a single folder — copy it, and you've moved everything.

[![CI](https://github.com/demongiggle/qwork/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/demongiggle/qwork/actions/workflows/ci.yml)
[![Go 1.25+](docs/assets/go.svg)](#get-started-in-60-seconds)
[![Linux and Windows](docs/assets/platforms.svg)](docs/dist.md)

[Get started](#get-started-in-60-seconds) · [Why qwork](#why-qwork) · [Models](#bring-your-own-model) · [Security](#security) · [Docs](docs/user-guide.md)

![Tree map opens a hidden rain forecast, branches into a pricing widget, and returns to the coffee menu](docs/assets/qwork-demo.gif)

*Branch a conversation, try a different price, jump back — without losing the original. ([Recording script](scripts/demo.py) — runs fully offline, no key required.)*

## Why qwork

- **Branch, don't rewind.** Open a follow-up from any reply and explore alternatives in parallel. **Tree map** lays every lane side by side; pick a question to jump straight to it. See [Conversations and Tree map](docs/user-guide.md#conversations-follow-ups-and-tree-map).
- **Steer it mid-flight.** Type a new instruction while a reply is running — it lands on the *next* model call, no restart, no lost context. Clear the prompt to get **Stop** back.
- **Files in, finished work out.** Attach inputs, let the model work with built-in file tools, preview PDF / Excel / Word in place, and save deliverables to **Vault** with versions you can compare and restore. See [Files, Vault, and shared tools](docs/artifact-vault.md).
- **Real documents, not just chat text.** Ask for a report or proposal as an editable Word file, or drop in a DOCX template and have qwork fill a copy — the rest of the file stays intact. See [Word documents](docs/user-guide.md#word-documents).
- **The right model for every turn.** Switch provider, model, or thinking level from the model pill or `Ctrl/Cmd+P` — remembered per workspace, applied cleanly to new replies. Plus Markdown, LaTeX, Mermaid, and interactive widgets in replies, and 554 offline themes in **Settings → Appearance**. See [Image generation](docs/user-guide.md#image-generation).

## Get started in 60 seconds

### Everyday use: portable package

1. Download a [portable package from Releases](https://github.com/demongiggle/qwork/releases) and extract it.
2. Copy `qwork.toml.example` to `qwork.toml` and set your provider (see [Configuration](docs/configuration.md)).
3. Launch it:

   ```sh
   ./run.sh serve        # Linux
   run.bat serve         # Windows
   ```

Always start qwork through `run.sh` / `run.bat`, not the binary in `bin/` directly — the launchers wire up bundled tools and Python. Everything (settings, history, attachments) lives in the folder you launch from, so moving the folder moves the whole workspace. Layout and platform details: [Packaging and distribution](docs/dist.md).

### Try it from source — no API key needed

Requires **Go 1.25+**. The built-in `echo` provider repeats your prompt offline, so you can explore the UI before connecting a model:

```sh
make build
QWORK_NO_PYTHON=1 ./run.sh -provider echo -listen 127.0.0.1:7788 serve
```

```powershell
go build -o .\bin\qwork.exe .\cmd\qwork
$env:QWORK_NO_PYTHON = "1"
.\run.bat -provider echo -listen 127.0.0.1:7788 serve
```

Open [http://127.0.0.1:7788](http://127.0.0.1:7788), or fire a one-shot prompt from the terminal: `./run.sh -provider echo "Hello from qwork"`.

## Bring your own model

Five providers out of the box — local, cloud, or your existing ChatGPT plan:

| Provider | Best for | Credentials |
| :-- | :-- | :-- |
| `echo` | Offline smoke test | None |
| `ollama` | Local models | None (default) |
| `openai` | Any OpenAI-compatible API | `OPENAI_API_KEY` or a key file |
| `chatgpt` | Your ChatGPT plan | Sign in once |
| `opencode-go` | OpenCode Go gateway | `OPENCODE_API_KEY` / `QWORK_API_KEY` or a key file |

Multiple connections can coexist — add them in `qwork.toml` or under **Settings → Chat → Manage providers**, no restart needed. Full setup (sign-in, key files, thinking levels): [Configuration: model providers](docs/configuration.md#model-providers).

## Security

**Localhost only.** The web UI has no built-in auth, so never expose it publicly. Shell commands run offline in Bubblewrap (Linux) or a Windows AppContainer — if isolation is unavailable, only the shell is disabled. Anything reaching outside the workspace (network, installs, clones, document transfer) follows the approval rules, and credentials are masked before model calls.

Before you share a directory or approve a request, read the green/yellow/red approval table in [Security model and tool approvals](docs/security.md#what-the-agent-can-do).

## Staying up to date

Portable installs check for updates on startup and hourly, and refresh the launchers with the executable. When **Update ready** appears, restart via `run.sh` / `run.bat` — or update anytime from **Settings → Software Update**, `./run.sh update`, or `run.bat update`. Details: [Updating a portable installation](docs/self-update.md).

## Documentation

- **Start here:** [User guide](docs/user-guide.md) · [Configuration](docs/configuration.md) · [Security](docs/security.md)
- **Go deeper:** [Reference](docs/reference.md) · [Web server](docs/server.md) · [Files, Vault, and Tools](docs/artifact-vault.md) · [Portable launchers](docs/portable-bin.md)
- **Build & ship:** [Development](docs/development.md) · [Packaging](docs/dist.md) · [Data schema and migrations](docs/workdir-migrations.md) · [Portability rules](docs/constitution.md)

[![ko-fi](https://ko-fi.com/img/githubbutton_sm.svg)](https://ko-fi.com/X0I82CKO6K)
