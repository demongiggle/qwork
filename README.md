# qwork

**A portable AI workbench for local files.** Start a chat in your browser or send a one-shot prompt from the terminal. qwork is a single Go binary that keeps its configuration, sessions, and workspaces together in one directory you can copy anywhere.

[![CI](https://github.com/demongiggle/qwork/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/demongiggle/qwork/actions/workflows/ci.yml)
[![Go 1.25+](docs/assets/go.svg)](#quick-start)
[![Linux and Windows](docs/assets/platforms.svg)](docs/dist.md)

[Quick start](#quick-start) · [Features](#features) · [Model providers](#model-providers) · [Security](#security) · [Documentation](#documentation)

## Demo

![Tree map opens a hidden rain forecast, branches into a pricing widget, and returns to the coffee menu](docs/assets/qwork-demo.gif)

Use **Tree map** to revisit a hidden forecast, try a $6 price in a new branch, then jump back to the original prep schedule and menu.

*The [recording script](scripts/demo.py) runs qwork Web locally with scripted replies. No account or API key is required.*

## Quick start

### Try it from source

Build from the repository root with **Go 1.25 or later** and start with the offline `echo` provider to try the interface without a model server or API key. `echo` repeats your prompt and does not run agent tools.

**Linux**

```sh
make build
QWORK_NO_PYTHON=1 ./run.sh -provider echo -listen 127.0.0.1:7788 serve
```

**Windows (PowerShell)**

```powershell
go build -o .\bin\qwork.exe .\cmd\qwork
$env:QWORK_NO_PYTHON = "1"
.\run.bat -provider echo -listen 127.0.0.1:7788 serve
```

Open [http://127.0.0.1:7788](http://127.0.0.1:7788) if the launcher does not open it for you. For a one-shot prompt from the terminal:

```sh
./run.sh -provider echo "Hello from qwork"
```

### Use a portable package

For everyday use, download a [portable package from Releases](https://github.com/demongiggle/qwork/releases), extract it, copy `qwork.toml.example` to `qwork.toml`, and edit the provider settings. Then start the web UI with `./run.sh serve` on Linux or `run.bat serve` on Windows. Package layout, supported platforms, and offline Python setup are covered in [Packaging and distribution](docs/dist.md).

Always start qwork through `run.sh` or `run.bat`, not by invoking the binary under `bin/` directly: the launchers put `./bin` on `PATH` so bundled tools and Python are found. Settings files, chat history, attachments, and scratch files live under the directory you launch from, so moving the whole directory moves the whole workspace.

## Features

- **Branch conversations.** Open a follow-up tab from any reply to explore an alternative without disturbing the main chat. **Tree map** shows every prompt lane side by side; select a question to jump to it. See [Conversations, follow-ups, and Tree map](docs/user-guide.md#conversations-follow-ups-and-tree-map).
- **Steer a running task.** While a reply is running, type a new instruction and press **Enter** or click the send arrow. The current model call or tool finishes first, then your update goes to the next model call. Clear the prompt to show **Stop** again.
- **Work with files and keep finished work.** Attach inputs to a chat, let the model use the built-in file tools, preview PDF, Excel, and Word files in place, and download results from the session. Save finished deliverables to **Vault** with a title and description, then compare or restore versions independently of chats — see [Files, Vault, and shared tools](docs/artifact-vault.md).
- **Create and fill Word documents.** Ask qwork to write a report, letter, or proposal as an editable Word document, or attach a DOCX template and ask qwork to fill in a copy while keeping the rest of the file intact. See [Word documents](docs/user-guide.md#word-documents).
- **Choose the model per turn.** Click the model pill or press **Ctrl/Cmd+P** to change provider, model, or thinking level when supported. Settings are remembered per workspace; a running reply keeps the settings it started with.
- **Rich replies.** Prompts, replies, and Tree map previews support Markdown, offline LaTeX math, Mermaid diagrams, workspace media, and interactive HTML widgets.
- **Make it yours.** Pick from 554 offline [Tinted Theming](https://github.com/tinted-theming/schemes) palettes in **Settings → Appearance → Theme**, or generate images with an optional image provider — see [Image generation](docs/user-guide.md#image-generation).

## Model providers

Copy [`qwork.toml.example`](qwork.toml.example) to `qwork.toml` and configure `[provider]`. Remove `-provider echo` from your launch command to use that configuration.

| Provider | Connection | Credentials |
| :-- | :-- | :-- |
| `echo` | Offline smoke test | None |
| `ollama` | Native Ollama API | None for the default local server |
| `openai` | OpenAI-compatible Chat Completions | `OPENAI_API_KEY` or an `api_key_path` key file |
| `chatgpt` | ChatGPT plan via Responses | Sign in with ChatGPT |
| `opencode-go` | OpenCode Go gateway | `OPENCODE_API_KEY` or `QWORK_API_KEY`, or an `api_key_path` key file |

You can also add connections from the web UI under **Settings → Chat → Manage providers**. Changes apply without a restart, and multiple Ollama servers, OpenCode Go accounts, and OpenAI connections can coexist.

For step-by-step setup — including ChatGPT sign-in, key files, and thinking levels — see [Configuration: model providers](docs/configuration.md#model-providers).

## Security

Keep the web UI bound to localhost: it has no built-in authentication, so it must not be exposed as a public service. Shell commands and their child processes run offline in Bubblewrap on Linux or a standard Windows AppContainer; if isolation is unavailable, only the shell is disabled. Provider requests, web search, and web fetch have separate network access, and operations that reach outside the workspace — importing or exporting documents, transfers, installing shared packages, cloning a repository — follow the approval rules.

qwork masks recognized credentials before model calls and treats external content as reference data, but these safeguards cannot prevent every leak or prompt injection. Before sharing a directory or approving a request, read [Security model and tool approvals](docs/security.md#what-the-agent-can-do).

## Updates

Official portable servers check for updates at startup and hourly by default, and refresh `run.sh` and `run.bat` alongside the executable. When **Update ready** appears, restart qwork using the usual launcher. You can turn off automatic updates in **Settings → Software Update**, or update manually there or via `./run.sh update` (Linux) and `run.bat update` (Windows). Details, including the one-time upgrade from an older package, are in [Updating a portable installation](docs/self-update.md).

## Documentation

| Guide | Contents |
| :-- | :-- |
| [User guide](docs/user-guide.md) | Conversations, Tree map, settings, themes, documents, image generation |
| [Configuration](docs/configuration.md) | `qwork.toml`, model providers, API keys, legacy key migration |
| [Security](docs/security.md) | Tool approvals, shell isolation, credential filtering, untrusted content |
| [Reference](docs/reference.md) | Commands, configuration keys, built-in tools, limits |
| [Web server](docs/server.md) | Sessions, HTTP API, uploads, rich replies |
| [Files, Vault, and Tools](docs/artifact-vault.md) | Saving, versioning, and reusing finished work |
| [Portable launchers](docs/portable-bin.md) | Bundled tools and optional Python |
| [Packaging](docs/dist.md) | Build Linux and Windows distribution archives |
| [Development](docs/development.md) | Build, test, debug, and release procedures for contributors |
| [Data schema and migrations](docs/workdir-migrations.md) | Work-root data versioning and forward-only migration |
| [Portability rules](docs/constitution.md) | Normative design rules for work directories and configuration |

[![ko-fi](https://ko-fi.com/img/githubbutton_sm.svg)](https://ko-fi.com/X0I82CKO6K)
