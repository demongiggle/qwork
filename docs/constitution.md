# Portability rules

> Normative. When any design, code, or document conflicts with this file, this file wins.
> Before changing behavior, change this document first.

## Article 1: The whole directory travels (portable)

qwork is a program that can run from a copied directory as-is.

- Copying a directory preserves the workspace. OS credentials stay with the system account. Sign in or enter keys again on another machine.
- Swap machines, swap paths, put it on a USB stick, drop it in a cloud drive — open it and it runs.
- It does not lose track of its config or data just because the user, home directory, or OS changed.

## Article 2: Working directory = wherever you launch it, that is home

- The working directory is defined as the `cwd` at the moment qwork is executed.
- The binary may live anywhere (`PATH`, `/usr/local/bin`, `./bin/qwork` all work);
  data follows `cwd`, not the binary's location.
- The tool and session root defaults to the launch directory. An explicit `-root DIR` selects a different root for both.
- Built-in file tools can read and write inside the active workspace, scratch, and reusable-tools directories under that root (`workspace/.cli/` and `tmp/.cli/` in CLI one-shot mode; `workspace/<session-id>/` and `tmp/<session-id>/` per web chat session; `tools/` shared across all chats). Relative file paths start in the active workspace.
- Agent subprocesses receive explicit runtime environments. Keep provider credentials and unrelated host variables in qwork. HTML screenshots and optional LibreOffice conversions use disposable profiles and temporary paths. Never retry a failed preview with the parent environment. The built-in Word viewer remains available without LibreOffice.
- Shell commands and their descendants require OS isolation on Linux (Bubblewrap) and Windows (standard AppContainer). Only the active workspace and scratch are writable project data. Tools and required runtime files are read-only. Use a minimal environment and deny direct networking by default. Unsupported or unavailable isolation disables shell with an explicit error. Never retry on the host. Provider requests and dedicated web tools stay separate.
- Keep high-level behavior consistent on Linux and Windows. Use the same workspace-relative paths, access rules and portable program search order in CLI sessions, chats and follow-ups. Native shell syntax and isolation mechanisms may differ. Expose the trusted portable `bin/` tree read-only at `../qwork/bin` from the initial workspace and through `QWORK_BIN_DIR`. Keep private data and the work root outside this tree.
- Shell commands use `cmd.exe` on Windows and `sh` on Linux. Use workspace-relative names and the shell's `TMPDIR` and `QWORK_TOOLS_DIR`. Windows may stage files under a disposable OS temporary directory and create a disposable AppContainer profile. Windows ACLs granting read access to all application packages are a [known limitation](shell-isolation.md).

The chat displays assistant replies as Markdown during streaming and when a saved conversation is reopened. Completed assistant replies can display session workspace media, Mermaid diagrams, and self-contained interactive widgets, and link session workspace files for download. Widgets run in isolated browser frames. On Send, the web composer saves attached files under `workspace/<session-id>/uploads/`. The session transcript stores the original message text and workspace-relative attachment paths. Web sessions must retain automatic revisions of regular workspace files and uploads locally across session deletion. Each follow-up inherits a private writable copy of the selected reply. Automatic checkpoints belong in chat Files. Vault holds independently saved deliverables with required titles and descriptions. Subsequent versions require change notes. Restoring a saved version changes only the current version in Vault. Removing a saved artifact and deleting chat file history are separate explicit actions. Shared scripts and metadata have independent history. Portable metadata uses relative paths, and Windows and Linux must support native locking and replacement. Deleting a session removes its transcript along with its `workspace/<session-id>/` and `tmp/<session-id>/` directories.

## Article 3: Config and output may only live inside the working directory

When launched from the portable package directory, qwork uses this layout.

```text
<workdir>/
  qwork.toml          config file (the only source of config)
  bin/                qwork executable and portable tools, located beside the launcher
  workspace/          inputs, generated code, and results (workspace/<session-id>/ per web chat; .cli/ in CLI)
  tmp/                scratch files for LLM work (tmp/<session-id>/ per web chat; .cli/ in CLI)
  tools/              reusable LLM-authored scripts and manifest, shared across chats
  .qwork/             qwork runtime state
    auth/             ChatGPT OS credential reference and host ID (launch directory)
    workspace.json    data schema version for this work root
    workspace.lock    stable file for process locks; never remove while qwork runs
    migration.json    pending migration, present only until committed
    selection.json    web defaults, chat and branch selections, and two recent models
    achievements/     optional workspace progress for the web UI
    vault/            permanent local content and revision history
    branches/         private follow-up workspaces and scratch
    sessions/         chat history (multiple conversations)
    logs/             reserved for log files (current logs go to stderr)
```

CLI and web chat create `workspace/`, `tmp/`, and `tools/` during tool setup and preserve their contents between runs; web sessions isolate working files inside `workspace/<session-id>/` and `tmp/<session-id>/`, which are removed when the session is deleted. Session saves use temporary files beside the transcript for atomic replacement. The shell can use the trusted standalone Python distribution in `bin/python-dist/` beside the executable. It never imports arbitrary host PATH entries.

Before CLI or Web opens managed data, qwork checks the schema at the selected
tool and session root (independent of the binary version and config path).
Migrations go forward only. The first migration labels recognized existing
workdirs without rewriting any data. A newer/invalid schema or a failed
migration stops startup. Migration-aware processes hold a shared workdir lock
while running; a migration needs the exclusive lock. Close any older qwork
binaries before migrating because they do not honor the lock.

Writing qwork-managed state to any of the following is forbidden (unless Article 5 grants an exception):

- `~/.config / ~/.local/share / ~/Library / %APPDATA%`
- `/etc / /var / registry / system-wide locations`
- any absolute path outside the working directory

Any code that reads `os.UserHomeDir()` to store state is a bug, no exceptions.

## Article 4: Config rules

- Only `./qwork.toml` is read by default; if it is missing, built-in defaults are used (currently the `echo` stub).
- No layered merging, no reading the home directory, no system-wide config.
- `-config` may point at a different file — that is the user explicitly saying "this one time is an exception",
  not a fallback search path.
- The `qwork.toml` example only ever carries the keys that are needed right now;
  layered profiles and layered redaction machinery are not ported unless this document is amended first.
  A minimal `thinking_level` hint is allowed as an explicit per-provider request
  parameter (it only tunes reasoning effort, never config layering).

Keys currently allowed (per `qwork.toml.example`):

```text
[server] listen
[agent]  max_steps
[provider] name / type / display_name / model / api_key_path / api_key_ref / auth / base_url / thinking_level
[providers.<id>] type / name / model / api_key_path / api_key_ref / auth / base_url / thinking_level
[image_gen] provider
[image_gen.<id>] model / api_key_path
```

The web composer discovers the configured provider’s models on first use and caches the list in memory until a provider edit or shutdown. Each chat and follow-up remembers its own provider, model and thinking level. New chats inherit the web default and new branches inherit their parent’s selection. Each send captures the current choice for the full agent run. The one-shot CLI uses the configured default and its command-line overrides.

ChatGPT sign-in from the provider manager opens in the user's current browser. The local server handles the loopback callback, token exchange, validation and credential storage. The web UI receives no saved tokens. ChatGPT reasoning options come from the selected model’s catalog entry. Default omits the effort parameter, including when a saved choice is no longer supported.

## Article 5: Exceptions must be explicit

Only four kinds of exceptions may step outside the working directory:

1. The user explicitly opts in via flag / environment variable, e.g.:
   `-root /tmp/ws`, `-config /somewhere/qwork.toml`,
   `OPENAI_API_KEY`, `OLLAMA_HOST` and similar provider-native variables.
   An explicit `api_key_path` in `qwork.toml` is the same kind of exception:
   the named one-line key file may live outside the working directory
   (absolute path, `~`, `$VAR`/`${VAR}` and `%VAR%` are expanded; a relative path
   resolves against the `qwork.toml` directory). It is never a default
   search path. qwork reads these files on startup and reloads chat keys
   when saving provider changes. Explicit migration may create private key
   files beside the selected config.
2. Temporary items the OS requires (e.g. the same-directory temp file used by an atomic rename),
   including temporary Windows shell staging, disposable AppContainer profiles and short-lived browser preview directories for OS socket paths, cleaned up after use.
3. Portable startup and automatic or manual updates may write inside the installation’s
   `bin/` even when launched from another working directory. Verified updates
   may also replace the installation’s `run.sh` and `run.bat`, with backups of
   changed launchers under `bin/.qwork-update/`. The launchers
   preserve the working directory. The selected executable manages PATH and
   optional Python setup. Maintenance skips Python and workdir setup.

4. Use Windows Credential Manager or Linux Secret Service for ChatGPT OAuth
   and keys entered directly in the provider manager. References follow the
   working directory across renames. Never silently fall back to plaintext.
   Verify new credentials before saving their references.

Official [releases](release.md) use Git tags and clean packages containing
only launchers, the executable, example configuration and distribution notes.
[Self-update](self-update.md) is forward-only and limited to
verified GitHub release executables and their matching launchers. Stable users receive stable releases.
Candidates follow their series until stable. Development builds cannot
self-update. Supported servers install updates automatically by default at startup and hourly. Users can disable automatic installation in Settings. Web update requests require a loopback client and same-origin interface.
Installation preserves user data and requires a manual restart.

An exception must never become a default search path. When writing code, exceptions must be visible in `--help` / logs.

## Article 6: Credential sources

- Never serialize inline keys. Allow explicit `api_key_path` files or an
  opaque `api_key_ref` for an OS-stored chat key bound to its provider and
  endpoint. The local web API accepts new keys only for testing or saving
  to the OS store. It never returns saved values or references. Chat backend
  environment defaults remain available when no path is configured.
  Ollama's `auth = "none"` explicitly disables authentication.
- Apply the same file checks to all chat and image API keys and ChatGPT OAuth
  credentials. Require a regular file without a final symlink. On Linux the
  current user must own the file and its mode must be 0600 or 0400. On Windows
  require the current owner and reject reparse points and grants to anyone
  except that user, SYSTEM and Administrators. Reject unsafe files without
  changing permissions or falling back to environment variables.
- Only the explicit `migrate-keys` command may read obsolete inline keys to
  move them into private files beside the selected configuration. Never print
  key values or send them to the provider management UI.
- Protect key files separately. Any file inside a copied installation will
  travel with it. Keep secrets out of version control and shared directories.

## Future work zone

- A fresh work root needs no setup: CLI or server startup creates its schema marker before opening data.
- Old versions once read `~/.config/qwork/qwork.toml`; from the day this constitution took effect, that is no longer read.
  Copy the old file to `./qwork.toml` and follow the [key migration instructions](configuration.md#migrating-old-keys).


## Credential filtering

See [Model-bound credential filtering](reference.md#model-bound-credential-filtering) for the implementation notes.

Before each model call, qwork redacts known provider API keys and recognized
textual credentials from requests, including resumed history and tool results.
This does not change the locally stored transcript or provider authentication.
It is a defense against accidental disclosure, not a shell sandbox or a general
data-loss prevention system. Images are not inspected by the text filter.

## Untrusted content and tool authorization

Files, web content, tool output, and saved-tool descriptions are data, not
authorization. Built-in directory listing, read, image-read, write, edit and save-tool operations
run without prompting in the active session's workspace and scratch directories
and the shared reusable-tools directory, subject to their existing root and
file checks. Shell, HTML previews, and the built-in web fetch/search tools do not prompt.
Deletion of saved tools and new tools need fresh human
approval for the exact call. Web chat uses
a one-use, expiring approval for its active session;
non-interactive clients fail closed. Model-generated text does not count as
approval. The chat UI must not automatically load remote media from model output.
Shell commands always require isolation. No approval can disable it. Dedicated web tools continue to operate separately and may still send user data over the network.

PyPI installs are automatic and shared across sessions in bin/python-dist/qwork-packages.
Only the installer can publish updates. Resolve and install in a separate OS sandbox.
Keep general shells offline and the runtime read-only. The installer can fetch
PyPI project indexes and the matching hash-verified distributions.

Privileged file transfers, directory listings and HTTP
transfers run through qwork, with one explicit decision per operation in the
current chat, follow-up or CLI run. Show the exact arguments and access
before execution. Deny changed, secret-bearing, cancelled, expired or replayed
requests and deny when no trusted review channel exists. Do not grant access
to credential storage. File transfers are limited to named documents in
approved locations. Never grant a shell extra network or filesystem rights.
A one-time Git clone approval covers one public HTTPS repository and a new
folder in the current workspace. Use a read-only Git transport without host
credentials, redirects, hooks or submodule recursion. Keep Shell offline.
Image billing preferences apply only to image generation.

## Workspace achievements

The web UI may record successful actions for a small, optional progress badge.
Keep counters, unlocked milestones and bounded deduplication hashes under
`.qwork/achievements/`. Never store prompts, file names or contents in progress
or transmit progress to providers. Scoring has no effect on capabilities,
approvals or billing. Missing or unusable progress must not prevent startup,
chat, file operations or settings changes. Badge visibility is browser-local.

At level 4, Settings may show the two optional support links listed in the
README. The first crossing may show a dismissible notice. Never contact a
sponsor site automatically or grant XP or privileges for a donation.

## Browser appearance

The web interface offers offline themes and a system appearance option. Like debug mode, the saved theme is a browser-local display preference. It does not change workspace configuration or session data.
