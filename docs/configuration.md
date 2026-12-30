# Configuration

qwork reads its configuration from `./qwork.toml` in the launch directory (or the file passed with `-config`). There is no home-directory or system-wide fallback. If the file is missing, qwork runs on built-in defaults: the offline `echo` provider, listen address `127.0.0.1:7788`, and `max_steps = 32`.

Copy [`qwork.toml.example`](../qwork.toml.example) to `qwork.toml` and edit it. Unknown keys or sections are rejected at startup.

## Server and agent settings

```toml
[server]
listen = "127.0.0.1:7788"

[agent]
max_steps = 32
```

- `listen` is the web server address. Keep it on `127.0.0.1`: the web UI has no built-in authentication.
- `max_steps` limits the number of model calls per prompt. Each prompt gets up to `max_steps` rounds of model calls and tool use.

All settings can also be overridden per run with command-line flags: `-config`, `-root`, `-listen`, `-provider`, `-model`, `-thinking-level`, `-maxsteps`, and `-approve-tools` (CLI only). See the [Reference](reference.md#run) for the full command list.

## Model providers

The default provider is configured in `[provider]`. Additional connections go in `[providers.<id>]` sections. The web UI starts with `[provider]`, or with the first `[providers.<id>]` entry when no default is specified. `type` selects the backend (it defaults to the section ID, so existing `[providers.ollama]` sections keep working); `name` is an optional display label in the web picker.

Supported backends:

| Provider | Connection | Credentials |
| :-- | :-- | :-- |
| `echo` | Offline smoke test; repeats the prompt, runs no agent tools | None |
| `ollama` | Native Ollama API (`POST /api/chat`) | None for the default local server |
| `openai` | OpenAI-compatible Chat Completions | OS credential store, `OPENAI_API_KEY` or an `api_key_path` key file |
| `chatgpt` | ChatGPT plan via Responses | Sign in with ChatGPT (below) |
| `opencode-go` | OpenCode Go gateway (OpenAI-compatible) | OS credential store, `OPENCODE_API_KEY` or `QWORK_API_KEY`, or an `api_key_path` key file |

Default endpoints: OpenAI `https://api.openai.com/v1`, Ollama `http://127.0.0.1:11434`, OpenCode Go `https://opencode.ai/zen/go/v1`. Leave `base_url` empty to use the backend default, or set it to use a compatible endpoint. Only use trusted endpoints.

`model` sets the default model. When the model picker is opened for a provider, qwork fetches its available models on first use; if discovery fails, the configured default and current model remain usable and **Retry** tries again.

`thinking_level` tunes reasoning effort. Allowed values: `""` (provider default), `off`, `minimal`, `low`, `medium`, `high`, `xhigh` (`none` means `off`). OpenAI and OpenCode Go map it to `reasoning_effort` (`off` omits the field); Ollama maps `off` to `think: false` and other values to `think: low|medium|high`; `echo` ignores it. Individual models may not support every level.

`context_window` optionally sets a manual context window limit in tokens (`0` = auto-discover). qwork automatically discovers limits from Ollama (`/api/ps`, `/api/show`, `/api/tags`), ChatGPT and OpenAI-compatible `/models` metadata, and official OpenAI / OpenCode Go catalogs; set `context_window` when using a custom gateway whose `/models` response omits limits.

Multiple connections with separate credentials, model lists, and thinking levels can coexist — for example, several Ollama servers or OpenCode Go accounts. Use a connection ID with `-provider`, or choose it in the web picker. A connection ID is 1–64 lowercase letters, digits, underscores, or hyphens, starting with a letter or digit.

### Adding providers in the web UI

Open **Settings → Chat → Manage providers**, or **Manage providers** in the model picker. Choose **Add provider**, select the provider type, and optionally enter a display name; qwork generates the connection ID automatically. For Ollama you can choose **No API key**. Choose **API key (OS credential store)** to enter a key directly, or **API key file** to enter a path. Check the endpoint before entering a key. Adding a provider sends the key to that endpoint for model discovery. Click **Add provider** to test the connection and save it. qwork uses the provider's default model if available, or the first model returned, with the default thinking level. Changes apply without a restart.

The manager writes to `qwork.toml` (or the file passed with `-config`) and saves only a file path or an opaque `api_key_ref`. Relative paths start in the configuration file's directory.

### ChatGPT sign-in

Before signing in, check the [OS credential store](#os-credential-store) on the machine running qwork. Windows includes Credential Manager. Linux users can follow the [Ubuntu and WSL keyring setup](#ubuntu-and-wsl-keyring-setup) if Secret Service is missing or locked.

In the provider manager, choose **Add provider → ChatGPT → Sign in with ChatGPT**. If the new tab is blocked, click **Open ChatGPT sign-in** in the banner. Once you approve plan access, qwork connects to ChatGPT, saves the provider, and returns to the provider list automatically.

From the terminal, run `qwork login chatgpt` (or `./run.sh login chatgpt` in the Linux package) and set `name = "chatgpt"` under `[provider]`. If the browser is on another machine, paste the full callback URL into the waiting terminal.

All ChatGPT connections in the directory share one login in the OS credential store. qwork refreshes credentials automatically and sends requests to the official OpenAI Responses endpoint, reusing matching conversation prefixes over WebSocket and falling back to full-history HTTP streaming when needed. Cache hits depend on the service.

To remove the local login, edit a ChatGPT provider and select **Sign out**, or run `qwork logout chatgpt`. This affects all ChatGPT connections sharing the login. It leaves your browser session and chat history intact. Deleting a single provider does not sign out other ChatGPT connections.

### OS credential store

- **Windows** uses Windows Credential Manager under the current user. Large OAuth records are split into entries to fit the Windows size limit.
- **Linux** requires an unlocked default Secret Service collection, such as GNOME Keyring, on a local session D-Bus. Start qwork from that desktop session. On a headless system without a session bus or an unlocked collection, ChatGPT sign-in and direct key storage are unavailable. Use an explicit key file or a supported environment variable for other providers.
- **Locked or unavailable store** — unlock the account's credential service and retry. Restart qwork to reload stored API keys. QWork does not write a plaintext fallback or substitute an environment key for a missing stored key. You can still open the provider manager and repair the connection.
- **Moving the directory** — keep the config and `.qwork/auth/` together. Renaming the directory works with the same OS account and store. On another machine or account, sign in again and re-enter stored keys. Copies using the same store share references until a key or token is replaced. Deleting or rotating a shared credential can require signing in again in the other copy.
- **ChatGPT login** — `.qwork/auth/chatgpt-oauth.json` holds only a credential reference. If you previously signed in with a plaintext token file, sign in again.
- **Stored API keys** — the provider manager binds each key to the connection ID, provider type and endpoint. Changing the endpoint requires fresh authentication. Saving a replacement or deleting the connection retires the old entry. A connection test alone never saves a key. File references and image-provider keys stay file-based.

#### Ubuntu and WSL keyring setup

Use these steps for ChatGPT sign-in or saving API keys in **Manage providers** on Ubuntu Desktop or Ubuntu under WSL with Linux GUI support. The Linux build uses the Linux session's keyring even when the browser runs on Windows.

If you already have a Secret Service provider, use its password manager to unlock the default keyring and skip installation. Otherwise, install `gnome-keyring` to provide Secret Service and `seahorse` (Passwords and Keys) to manage it. Run these commands in Ubuntu.

```sh
sudo apt update
sudo apt install gnome-keyring seahorse
seahorse
```

1. In **Passwords and Keys**, unlock the default password keyring. If none exists, create a **Password Keyring**, choose a password and set it as default.
2. Start qwork as the same Linux user in the same session, then [sign in to ChatGPT](#chatgpt-sign-in). If qwork is already running, retry sign-in.

If you see **OS credential store unavailable or locked** after restarting WSL, reopen `seahorse` and unlock the keyring. If your Linux session has no desktop or session D-Bus, you can run the Windows build on Windows to use Credential Manager.

## API keys

For file-based authentication, use `api_key_path` in `[provider]`, `[providers.<id>]`, or `[image_gen.<id>]`. Set it to a file containing one line with the key:

```toml
[provider]
name = "openai"
model = "gpt-5-mini"
api_key_path = "./keys/openai.key"
```

Path rules:

- Relative paths resolve beside `qwork.toml`. Absolute paths are allowed.
- `~`, `$VAR`, `${VAR}`, and `%VAR%` are expanded. Empty or unset variables, `~user`, drive-relative paths, and Windows rooted paths without a drive letter are rejected.
- On Windows, use single quotes to preserve backslashes, for example `api_key_path = '%USERPROFILE%\.qwork\openai.key'`. On Linux, `'~/keys/openai.key'` works.
- Each file must contain one UTF-8 line. qwork reads **every** configured key file at startup — even for providers not selected this run — and a missing, unreadable, or empty file stops startup. Chat keys are reloaded when provider changes are saved in the web UI.
- A key file takes precedence over environment variables. Keep key files private and outside source control and shared directories.

Without a key file or stored key, chat providers can use their standard environment variables: `OPENAI_API_KEY`, `OPENCODE_API_KEY` or `QWORK_API_KEY` for OpenCode Go, and `OLLAMA_API_KEY` for Ollama. Set `auth = "none"` to disable the environment fallback for unauthenticated Ollama.

Testing a connection requests the model list with the selected credentials and sends no chat prompt.

### Key file permissions

Chat and image key files follow the same file rules as ChatGPT sign-in credentials. Use a regular file owned by your current account. Point `api_key_path` directly at the file. A symbolic link or Windows reparse point in place of the file is rejected.

- **Linux** — Check the owner and permissions with `ls -l ~/keys/openai.key`. For a file you own, run `chmod 600 ~/keys/openai.key` or use `chmod 400 ~/keys/openai.key` for read-only access. Substitute your actual key path.
- **Windows** — Open the file's **Properties → Security → Advanced**. Check that you are the owner. Only your account, **SYSTEM** and **Administrators** may have access grants. If other accounts or groups have inherited access, disable inheritance **on the key file**, convert inherited entries to explicit entries and remove the extra grants. Keep read access for your account. Use a filesystem that supports Windows permissions.

Check permissions again after copying a file or replacing it in an editor. An unsafe file blocks startup even for an inactive provider. qwork leaves the permissions unchanged and never substitutes an environment key for a rejected file. The contents remain plain text. Keep these files out of shared folders and backups that others can read.

## Migrating old keys

Older configurations may contain inline `api_key` or `api_key_env` entries. qwork stops at startup if it finds either key, including empty entries — inline keys are no longer accepted.

Stop qwork and migrate the file:

```sh
./run.sh migrate-keys                          # Linux, default ./qwork.toml
run.bat migrate-keys                           # Windows
qwork migrate-keys path/to/qwork.toml          # custom config
```

Each inline key moves to a separate private, plain-text `.qwork-key-*` file beside the config. The command replaces the settings with relative `api_key_path` entries and removes empty entries. Keep these files out of shared folders, archives, and source control, and rotate any key that was previously shared.

For custom environment variables, create a private one-line key file yourself and replace `api_key_env` with `api_key_path` before migrating; the command never copies environment values to disk. For unauthenticated Ollama, migration converts `api_key_env = "-"` to `auth = "none"`.

## Image generation provider

Image generation is optional. Enable the `[image_gen]` section and the matching provider block in [`qwork.toml.example`](../qwork.toml.example), set `api_key_path` to a dedicated one-line key file for each image provider, and restart qwork:

```toml
[image_gen]
provider = "openai"      # or "gemini"

[image_gen.openai]
model = "gpt-image-1.5"
api_key_path = "./keys/image-openai.key"

[image_gen.gemini]
model = "gemini-3.1-flash-image"
api_key_path = "./keys/image-gemini.key"
```

Use any non-empty model ID compatible with the provider's image API. The provider validates credentials and model access when you approve the first image request. Image keys stay on the server and never appear in `/api/config`. Usage, approval, and limits are described in the [User guide](user-guide.md#image-generation).
