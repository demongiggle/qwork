# qwork

**The portable AI workbench that lives next to your files.**

qwork runs on your own computer. You give the AI your files — a spreadsheet, a Word template, some notes — and it works on them and hands you back finished work. You can try different directions without losing your first draft, go back to earlier versions of a file, and choose which AI service does the thinking. Everything lives in one folder: copy that folder, and you've moved everything.

One Go binary for Linux and Windows, with a browser UI for real work and a terminal for quick prompts.

[![CI](https://github.com/demongiggle/qwork/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/demongiggle/qwork/actions/workflows/ci.yml)
[![Go 1.25+](docs/assets/go.svg)](#get-started-in-60-seconds)
[![Linux and Windows](docs/assets/platforms.svg)](docs/dist.md)
[![Ko-fi](https://img.shields.io/badge/Ko--fi-Non--Taiwan-3977B8?style=flat&logo=kofi&logoColor=white)](https://ko-fi.com/X0I82CKO6K) [![Portaly](https://img.shields.io/badge/%E2%99%A5%20Portaly-Taiwan-14B8A6?style=flat)](https://portaly.cc/wowgigo/support)

[Get started](#get-started-in-60-seconds) · [Why qwork](#why-qwork) · [Models](#bring-your-own-model) · [Security](#security) · [Docs](docs/user-guide.md)

![Demo: branch a conversation, change direction mid-work, make a Word plan with saved versions, save a reusable tool, switch brains, and deny a download](docs/assets/qwork-demo.gif)

## Why qwork

- **Try different copies — don't erase the original.** Ask the AI something, like part of the answer, and want another direction? Open a copy of the conversation from that reply and explore it in parallel, each copy with its own context and files. The **Tree map** shows every path side by side; pick a question to jump straight to it. Your first draft stays untouched. See [Conversations and Tree map](docs/user-guide.md#conversations-follow-ups-and-tree-map).
- **Files in, finished documents out.** Most chatbots give you text to copy. qwork gives you actual files: attach a spreadsheet and ask for a chart, or attach a Word template and ask for a filled-in report — the rest of the template stays intact. Preview PDF, Excel, and Word files in place, and download the result ready to use. See [Word documents](docs/user-guide.md#word-documents) and [Files, previews, and documents](docs/user-guide.md#files-and-previews).
- **Every finished file keeps its history.** Finished work saved to **Vault** keeps every version, like version history in a document editor. Compare two versions side by side, or restore an old one with one click — even after the original chat was deleted. See [Files, Vault, and shared tools](docs/artifact-vault.md).
- **The assistant learns reusable tricks.** When the AI solves a repeatable job — cleaning up a monthly spreadsheet, checking a price — it can save the method as a reusable tool in **Tools**. Next time it does the same job in seconds instead of starting from scratch, in any chat. The workspace gets smarter as you use it.
- **Change direction while it's still working.** Realizing mid-task that you want a different angle? Just type the correction. The assistant finishes the step it's on, then picks up your new instruction — no restart, no lost context. Clear the prompt to get **Stop** back.
- **You choose the brain.** qwork is the desk and the tools; the *model* is the brain doing the thinking. Use a free one running on your own computer, a powerful cloud one, or an AI subscription you already pay for. Switch provider, model, or thinking level anytime from the model pill or `Ctrl/Cmd+P`, remembered per workspace — and never get locked into one company. See [Bring your own model](#bring-your-own-model).
- **One folder you can carry anywhere.** Extract the folder and launch qwork. Some features use system services such as the OS credential store. Settings, chats, files, and saved tools all live inside that folder, so copying it to a new machine — or a USB stick — moves your whole workspace. It even works offline once set up, and portable installs check for updates on their own. Layout details: [Packaging and distribution](docs/dist.md).
- **It works in a locked room, and asks before going outside.** The assistant can read and edit files in your workspace and run code offline in an isolated room with no internet and no keys to the rest of your computer. Anything that would send a file out, download something, or install something stops first, shows you exactly what it wants to do, and waits for your yes. Passwords and secret keys are blacked out before anything is sent to the AI service. See [Security](#security).

The small badge above **Settings** tracks your [workspace achievements](docs/reference.md#workspace-achievements). Click it to see what you have tried and discover features such as Ask on a PDF. Hide the badge and notifications under **Settings → Appearance**.

## Get started in 60 seconds

### Everyday use: portable package

1. Download a [portable package from Releases](https://github.com/demongiggle/qwork/releases) and extract it.
2. Copy `qwork.toml.example` to `qwork.toml` and set your provider (see [Configuration](docs/configuration.md)).
3. For **ChatGPT sign-in** or saving API keys in **Manage providers**, check the credential store first. Windows includes Credential Manager. Linux (including WSL) needs an unlocked default keyring on the session D-Bus. On Ubuntu with a GUI, if you lack a Secret Service provider, run `sudo apt install gnome-keyring seahorse` and [set up the default keyring](docs/configuration.md#ubuntu-and-wsl-keyring-setup).
4. Launch it:

   ```sh
   ./run.sh              # Linux
   run.bat               # Windows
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

Think of the *model* as the brain: qwork provides the desk, the files, and the tools, and you bring whichever brain you like. Five providers out of the box — local, cloud, or your existing ChatGPT plan:

| Provider | Best for | Credentials |
| :-- | :-- | :-- |
| `echo` | Offline smoke test | None |
| `ollama` | Local models | None (default) |
| `openai` | Any OpenAI-compatible API | OS credential store, `OPENAI_API_KEY` or a key file |
| `chatgpt` | Your ChatGPT plan | Sign in once |
| `opencode-go` | OpenCode Go gateway | OS credential store, `OPENCODE_API_KEY` / `QWORK_API_KEY` or a key file |

ChatGPT sign-in and API keys entered directly in **Manage providers** use Windows Credential Manager or Linux Secret Service. On a different machine, sign in or enter the keys again. See [OS credential store](docs/configuration.md#os-credential-store) for headless Linux and sign-out.

Multiple connections can coexist — add them in `qwork.toml` or under **Settings → Chat → Manage providers**, no restart needed. Full setup (sign-in, key files, thinking levels): [Configuration: model providers](docs/configuration.md#model-providers).

## Security

**The assistant works in your workspace — and asks before leaving it.** Reading and editing files in the current chat, running code, and making documents are automatic. Anything reaching outside the workspace (sending or downloading files, installs, clones, importing documents from your Desktop/Documents/Downloads) shows you the exact operation, destination, and expiry, and waits for a one-time approval; some things (reading secret stores, disabling isolation) are blocked outright. Credentials are masked before model calls.

**Localhost only.** The web UI has no built-in auth, so never expose it publicly. Shell commands run offline in Bubblewrap (Linux) or a Windows AppContainer — if isolation is unavailable, only the shell is disabled.

Before you share a directory or approve a request, read the green/yellow/red approval table in [Security model and tool approvals](docs/security.md#what-the-agent-can-do).

## Staying up to date

Portable installs check for updates on startup and hourly, and refresh the launchers with the executable. When **Update ready** appears, restart via `run.sh` / `run.bat` — or update anytime from **Settings → Software Update**, `./run.sh update`, or `run.bat update`. Details: [Updating a portable installation](docs/self-update.md).

## Documentation

- **Start here:** [User guide](docs/user-guide.md) · [Configuration](docs/configuration.md) · [Security](docs/security.md)
- **Go deeper:** [Reference](docs/reference.md) · [Web server](docs/server.md) · [Files, Vault, and Tools](docs/artifact-vault.md) · [Portable launchers](docs/portable-bin.md)
- **Build & ship:** [Development](docs/development.md) · [Packaging](docs/dist.md) · [Data schema and migrations](docs/workdir-migrations.md) · [Portability rules](docs/constitution.md)
