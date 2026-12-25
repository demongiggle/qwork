# qwork

**A portable AI workbench for local files.** Start a browser chat or send a one-shot prompt from the terminal. qwork ships as a single Go binary and keeps its configuration, sessions, and workspaces together.

[![CI](https://github.com/demongiggle/qwork/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/demongiggle/qwork/actions/workflows/ci.yml)
[![Go 1.25+](docs/assets/go.svg)](#quick-start)
[![Linux and Windows](docs/assets/platforms.svg)](docs/dist.md)

[Quick start](#quick-start) · [Model providers](#model-providers) · [Security](#security) · [Documentation](#documentation)

## Demo

![Tree map opens a hidden rain forecast, branches into a pricing widget, and returns to the coffee menu](docs/assets/qwork-demo.gif)

Use **Tree map** to revisit a hidden forecast, try a $6 price in a new branch, then jump back to the original prep schedule and menu.

*The [recording script](scripts/demo.py) runs qwork Web locally with scripted replies. No account or API key is required.*

## Quick start

Build from the repository root with **Go 1.25 or later**. Start with `echo` to try the interface without a model server or API key. Echo repeats a prompt; it does not run agent tools.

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

Open [http://127.0.0.1:7788](http://127.0.0.1:7788) if the launcher doesn't open it for you.

For a **one-shot CLI** prompt on Linux:

```sh
./run.sh -provider echo "Hello from qwork"
```

## What you can do

- **Choose a theme.** Open **Settings → Appearance → Theme** to search 554 [Tinted Theming](https://github.com/tinted-theming/schemes) palettes, filter by light or dark, or follow your system appearance. Try Dracula, Nord, Tokyo Night, or Catppuccin Mocha. **Save changes** remembers your choice in this browser. **Cancel** restores the previous theme. The catalog works offline.
- **Steer a running task.** In the main chat or a follow-up, type an instruction to replace **Stop** with the send arrow. Press **Enter** or click the arrow to steer. The current model call or running tool finishes first. qwork dismisses pending approval requests, skips remaining tools in the batch, and sends your update to the next model call. Clear the prompt to show **Stop** again.
- **Work with files.** Attach inputs to a chat, let the model use built-in tools, and download the results from that session.
- **Choose the model per turn.** Click the model pill or press **Ctrl/Cmd+P** to change the provider, model, or thinking level when supported.
- **Keep finished work in Vault.** Open **Files** in a chat and save a file with a title and description. Compare or restore saved versions independently of chats. **Use in chat** attaches a copy to a draft. See [Vault behavior](docs/artifact-vault.md) and [implementation details](docs/artifact-vault-implementation.md).
- **Keep your workspace portable.** Chat history, attachments, and scratch files live under the selected work directory. Reusable tools are shared between sessions.
- **Fill Word templates.** Attach a DOCX and ask qwork to fill in a copy. It can read numbered body paragraphs and table cells, then use `edit_docx` to change their text while keeping the rest of the package. Review the result before sharing. See [Word editing and preview](docs/reference.md#word-editing-and-preview).
- **Create Word documents.** Ask for a Word report, letter, or proposal. The built-in `generate_docx` tool writes editable A4 documents with named headings, bold text, lists, tables and page breaks locally, without an Office installation. It replaces the entire file when reusing a filename.
- **Preview documents.** Click a PDF, .xlsx or .docx filename in chat, or choose **Preview** in Files or Vault. Drag the divider to resize the viewer or choose **Expand**. Small screens open full screen. Previews run locally and are read-only. Chat uploads and previews have no fixed file size limit. Large documents can exhaust browser memory or available disk space. Excel previews show embedded raster images, merged cells, formatting, and basic bar, line, and pie charts. Saved formula results take priority. For missing results, the local IronCalc engine attempts a calculation. Unsupported formulas, chart types, and layout features may differ from Excel. On localhost, qwork uses an installed LibreOffice to preview eligible Word files as PDF. Download still returns the DOCX. The built-in browser preview uses approximate pagination when conversion is unavailable. Click **Ask**, then drag over an area of the preview to attach it as a PNG. Your draft stays unchanged. Click **Cancel** or press Escape to leave selection mode.
- **View rich replies.** Prompts, replies, and Tree map previews support Markdown and offline LaTeX math with `$...$` for inline math and `$$...$$` for display equations. View Mermaid diagrams, workspace media, and interactive HTML widgets inline. Widgets start automatically when visible.

## Model providers

Copy [`qwork.toml.example`](qwork.toml.example) to `qwork.toml` and configure `[provider]`. Remove `-provider echo` from your launch command to use that configuration.

| Provider | Connection | Credentials |
| :-- | :-- | :-- |
| `echo` | Offline smoke test | None |
| `ollama` | Native Ollama API | None for the default local server |
| `openai` | OpenAI-compatible Chat Completions | `OPENAI_API_KEY` or an `api_key_path` key file |
| `chatgpt` | ChatGPT plan via Responses | Sign in with ChatGPT |
| `opencode-go` | OpenCode Go gateway | `OPENCODE_API_KEY` or `QWORK_API_KEY`, or an `api_key_path` key file |

For **ChatGPT**, choose **Add provider → ChatGPT → Sign in with ChatGPT** in the provider manager. If the new tab is blocked, click **Open ChatGPT sign-in** in the banner. Once you approve plan access, QWork connects to ChatGPT, saves the provider and returns to the provider list automatically.

For terminal setup, run `qwork login chatgpt` (or `./run.sh login chatgpt` in the Linux package) and set `name = "chatgpt"` under `[provider]`. If the browser is on another machine, paste the full callback URL into the waiting terminal. All ChatGPT connections share the local account in `.qwork/auth/chatgpt-oauth.json`. The client refreshes credentials automatically and sends requests to the official OpenAI Responses endpoint. It reuses matching conversation prefixes over WebSocket and falls back to full-history HTTP streaming when needed. Cache hits depend on the service.

Open **Settings → Chat → Manage providers** or **Manage providers** in the model picker. Choose **Add provider**, select the provider type and optionally enter a display name. QWork generates the connection ID automatically. For Ollama, you can choose **No API key**. For key-based authentication, select **API key file** and enter the path to a one-line key file. Click **Add provider** to check the connection and save. QWork uses the provider’s default model if available or the first model returned, with the default thinking level. Select the new connection in the model picker. You can change the model and thinking level in **Settings → Chat**. Multiple Ollama servers, OpenCode Go accounts and OpenAI connections can coexist. Changes apply without a restart.

The manager writes to `qwork.toml` or the file passed with `-config`. Only `api_key_path` can be saved for API keys. Relative paths start in the configuration file’s directory. See the [provider reference](docs/reference.md#providers) for endpoints and defaults.

### Migrating old keys

QWork stops at startup if it finds `api_key` or `api_key_env`, including empty entries. Stop QWork and run `./run.sh migrate-keys` on Linux or `run.bat migrate-keys` on Windows. With a custom config, run `qwork migrate-keys path/to/qwork.toml`. Each inline key moves to a separate private, plain-text `.qwork-key-*` file beside the config. The command replaces the original settings with relative paths and removes empty entries. Keep these files out of shared folders, archives and source control. Rotate any key that was previously shared.

For custom environment variables, create a private one-line key file yourself and replace `api_key_env` with `api_key_path` before migrating. The command never copies environment values to disk. Chat providers can also use their standard environment variables when no path is set. For unauthenticated Ollama, migration converts `api_key_env = "-"` to `auth = "none"`.

## Follow-up tabs

Click the speech bubble with a plus below an assistant reply. Type a question
and press Enter to open a saved tab above the conversation. Shift+Enter
adds a line. Continue in that tab, branch again from a reply, or choose
**Main chat** to return to your draft.

Each tab uses the conversation context through the selected reply (including
prior tool calls and attachments) plus its own follow-ups, and can run the
session's tools with the same approval flow as the main chat. Questions, tool
calls, and completed answers survive reloads and restarts.

Choose **Tree map** to review your prompts in **Main chat**, even before
you create a follow-up. Read down each lane in conversation order. A follow-up
starts one row below the reply it branches from. Questions on the same row
may have been asked at different times. Select a question to jump to it.
The × hides a tab in this browser. Selecting any of its questions reopens
it, even if its parent is hidden. You can also use **Reopen…**.
Each new tab gets a writable copy of the selected reply’s files. Deleting the main chat removes conversations and working copies while preserving Vault history and shared tool versions.

The server stores branches in `.qwork/sessions/<session-id>.json.branches`.
Each branch has an ID, creation time, parent branch ID and zero-based fork
index. An empty parent points to a message in the main chat. Otherwise the
index identifies a turn in the parent branch. Only new turns are stored.
Branches never appear as separate sidebar sessions.

## Settings

Open **Settings** at the bottom of the sidebar or visit `/#settings`. Choose
the chat provider, model and thinking level, then select **Save changes**.
The workspace remembers these choices in `.qwork/selection.json`. Messages
already running keep their original settings.

Image generation starts with the model marked **(Default)** in Settings,
as configured in `qwork.toml`. Choose **Off** or a different model and save
to remember your choice across restarts. If a saved model becomes unavailable,
Settings shows **Off** and explains why. Keys stay on the server.

## Image generation

Enable the optional `[image_gen]` section and the matching provider block in
[qwork.toml.example](qwork.toml.example). Set `api_key_path` to a dedicated
one-line key file for each image provider and
restart qwork. The **Image generation enabled** label below
the composer means a provider, model name and key are configured. Hover
to see the image provider and model. You can use any compatible model ID.
The provider checks credentials and model access on the first approved request.

Ask “Draw a tortoiseshell cat” or attach a PNG, JPEG or WebP (up to 20 MiB)
and ask “Change the background to pale blue.” You can reuse earlier uploads
and generated images in the same conversation. For example, attach a portrait
and a room photo, then ask to put the person in that room. On the next turn,
attach only a new room photo and ask “Use this room instead.” To edit the latest
result, ask “Make the light warmer” without attaching anything.

Each edit accepts up to 16 distinct references totaling 32 MiB. Individual
models may have lower limits. Follow-ups use the history visible in that branch.
The Web UI displays the saved result with a download link.

By default, qwork shows numbered reference previews and asks before sending the prompt and images.
Choose **Deny**, **Allow once**, or **Allow this session**. Session approval
covers image generation and edits in this chat and its follow-ups until you
delete the chat or restart qwork.

In **Settings → Image generation**, turn off **Ask before generating or editing
images** to skip confirmation across the workspace. This preference persists
across restarts. Requests can incur charges. Turning confirmation back on
clears existing session approvals.

qwork offers 1:1, 3:2 and 2:3 for OpenAI and Gemini. Gemini also offers
16:9, 9:16, 4:3 and 3:4. Individual models may reject some ratios. The selected provider receives at most one submission per turn.
A timeout may still incur a charge. qwork never retries or switches providers.
Non-streaming chat cannot approve calls. CLI generation requires
`-approve-tools` and an interactive terminal.

## Security

Keep the Web UI bound to localhost. It has no built-in authentication. Shell commands and their child processes run offline in Bubblewrap on Linux or a standard Windows AppContainer. Install Bubblewrap at `/usr/bin/bwrap` on Linux. If isolation is unavailable, only the shell is disabled. Providers, web search and web fetch have separate network access.

### What can the agent do?

🟢 **Automatic** runs without a prompt. 🟡 **Ask once** waits for your decision on
one exact operation. 🔴 **Blocked** has no approval override.

| Operation | Sandbox only (#16, #18) | With approvals (#19) |
| --- | :---: | :---: |
| Read uploads and create, edit or delete files in this chat | 🟢 | 🟢 |
| Run offline shell commands, Python, saved scripts and child processes | 🟢 | 🟢 |
| Analyze a spreadsheet, draw charts or produce PDF, Word and Excel reports | 🟢 | 🟢 |
| Search the web or read public pages with Web Search and Web Fetch | 🟢 | 🟢 |
| Save or update a reusable script with `save_tool` | 🟢 | 🟢 |
| Delete a shared script | 🟡 | 🟡 |
| Import a named document from Desktop, Documents or Downloads | 🔴 | 🟡 |
| List document names in one of those folders | 🔴 | 🟡 |
| Export a report to one of those folders, including an explicit overwrite | 🔴 | 🟡 |
| Copy one named document from another chat | 🔴 | 🟡 |
| Download a file or save a public HTTPS API response for Python | 🔴 | 🟡 |
| Upload one workspace document to a public HTTPS address | 🔴 | 🟡 |
| Fetch an operator-enabled intranet or loopback URL | 🔴 | 🟡 |
| Install PyPI packages and dependencies for all sessions with `pip_install` | 🔴 | 🟢 |
| Clone a public HTTPS repository into a new workspace folder with `git_clone` | 🔴 | 🟡 |
| Connect directly from the shell with `curl` or Git | 🔴 | 🔴 |
| Read private key stores, OAuth tokens, browser cookies or host environment secrets | 🔴 | 🔴 |
| Modify QWork itself, gain administrator privileges or disable isolation | 🔴 | 🔴 |

For example, you can approve a single GET to save stock prices as `prices.json`.
Python then analyzes that file offline without another prompt. QWork performs
the approved transfer. The shell stays offline, even after approval.

**Shared Python packages** — A standalone `pip install pandas openpyxl`
request runs without confirmation. QWork installs the packages under
`bin/python-dist/qwork-packages/` for every session using this installation.
Upgrades and untrusted packages can affect other chats.
See [Python package installation](docs/reference.md#python-package-installation).

To clone a project, ask “Clone https://github.com/example/project.git into
`project`.” Check the repository URL and destination before approving.
QWork uses installed Git to fetch the latest commit of the default branch.
Private repositories, SSH and recursive submodules are unsupported.

Use **Allow once** in the local Web UI or enter the displayed code in the
interactive CLI with `-approve-tools`. Requests expire after 90 seconds.
[Supported folders, file types, network destinations and package limits](docs/reference.md#one-time-permissions)
apply on both Linux and Windows. Image billing settings are separate.

**Windows known issue** — Files readable by `ALL APPLICATION PACKAGES` may be visible outside the session. Keep secrets out of those directories. See [Shell isolation](docs/shell-isolation.md) for requirements, limitations and the CLI move to `workspace/.cli/`.

qwork masks recognized text credentials before model calls and treats external content as reference data. These safeguards cannot prevent every leak or every prompt injection. See [credential filtering](docs/reference.md#model-bound-credential-filtering) and [approval rules](docs/reference.md#prompt-injection-safeguards).

## Documentation

| Guide | What's inside |
| :-- | :-- |
| [Reference](docs/reference.md) | Configuration, providers, tools, diagnostics, and security limits |
| [Workdir schema](docs/workdir-migrations.md) | Data versioning and forward-only migration |
| [Web server](docs/server.md) | Sessions, HTTP API, uploads, and rich replies |
| [Portable launchers](docs/portable-bin.md) | Bundled tools and optional Python |
| [Maintainer releases](docs/release.md) | Validate and publish release candidates and stable versions |
| [Packaging](docs/dist.md) | Build Linux and Windows distribution archives |
| [Portability rules](docs/constitution.md) | Work-directory and configuration conventions |

## Updates

Official portable servers install updates at startup and hourly by default.
Updates refresh `run.sh` and `run.bat` alongside the executable. Changed scripts are backed up in `bin/.qwork-update/`. Keep custom settings in a separate wrapper.
When **Update ready** appears, restart qwork using the usual launcher.
Disable automatic updates in **Settings → Software Update**. Manual updates are available there or via `./run.sh update` (Linux) and `run.bat update`
(Windows). Restart qwork to use the new version. See [self-update](docs/self-update.md)
for the one-time upgrade from an older package and how workspace data is handled.

[![ko-fi](https://ko-fi.com/img/githubbutton_sm.svg)](https://ko-fi.com/X0I82CKO6K)
