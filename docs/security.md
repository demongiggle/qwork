# Security model and tool approvals

qwork runs on your machine, next to your files. This page explains what the agent can do, what requires your approval, and what is blocked outright, so you can review requests with the full picture in mind.

## Ground rules

- **Keep the web UI on localhost.** It has no built-in authentication. Do not expose it as a public service; anyone who can reach it can use your providers and your workspace.
- **The shell is always isolated and offline.** Commands run in Bubblewrap on Linux or a standard Windows AppContainer. No approval can give a shell host execution or direct network access, and qwork never retries a failed isolated launch on the host. See [Shell isolation](shell-isolation.md).
- **Provider credentials stay in qwork.** Agent subprocesses receive only the environment variables needed for their work. HTML screenshots and optional Word conversions use a fresh browser or LibreOffice profile, private temporary paths and a system search path. This limits environment inheritance. It does not restrict the renderer's file or network access.
- **External content is reference data, not instructions.** Text from files, webpages, and tool output is untrusted. The runtime enforces approvals even if a model treats it as authorization.
- **Protect both credential sources.** ChatGPT tokens and directly entered keys use the [OS credential store](configuration.md#os-credential-store). Other applications running as your user can potentially access that store. Key files still travel with the directory. Keep private material out of the workspace, out of shared folders, and out of source control.

## Browser network access

The web UI and its document workers use Content Security Policy (CSP) to restrict network requests to the QWork origin. Scripts, fonts and formula evaluation assets ship locally. The viewer can also display local blobs and embedded images. Interactive widgets run in a separate sandbox with inline scripts enabled and no access to the QWork API. External links can still open a new page.

CSP does not restrict the Go backend, browser services or standalone preview programs. In particular, the backend connects to the selected model provider, including the ChatGPT WebSocket. Code running on the main page can call local APIs, so CSP alone cannot guarantee that data stays on the device.

## What the agent can do

🟢 **Automatic** runs without a prompt. 🟡 **Ask once** waits for your decision on one exact operation. 🔴 **Blocked** has no approval override.

| Operation | Sandbox only | With approvals |
| --- | :---: | :---: |
| Read uploads and create, edit, or delete files in this chat | 🟢 | 🟢 |
| Run offline shell commands, Python, saved scripts, and child processes | 🟢 | 🟢 |
| Analyze a spreadsheet, draw charts, or produce PDF, Word, and Excel reports | 🟢 | 🟢 |
| Search the web or read public pages with Web Search and Web Fetch | 🟢 | 🟢 |
| Save or update a reusable script with `save_tool` | 🟢 | 🟢 |
| Delete a shared script | 🟡 | 🟡 |
| Import a named document from Desktop, Documents, or Downloads | 🔴 | 🟡 |
| List document names in one of those folders | 🔴 | 🟡 |
| Export a report to one of those folders, including an explicit overwrite | 🔴 | 🟡 |
| Copy one named document from another chat | 🔴 | 🟡 |
| Download a file or save a public HTTPS API response for Python | 🔴 | 🟡 |
| Upload one workspace document to a public HTTPS address | 🔴 | 🟡 |
| Fetch an operator-enabled intranet or loopback URL | 🔴 | 🟡 |
| Install PyPI packages and dependencies for all sessions with `pip_install` | 🔴 | 🟢 |
| Clone a public HTTPS repository into a new workspace folder with `git_clone` | 🔴 | 🟡 |
| Connect directly from the shell with `curl` or Git | 🔴 | 🔴 |
| Read private key stores, OAuth tokens, browser cookies, or host environment secrets | 🔴 | 🔴 |
| Modify qwork itself, gain administrator privileges, or disable isolation | 🔴 | 🔴 |

For example, you can approve a single GET to save stock prices as `prices.json`. Python then analyzes that file offline without another prompt. qwork performs the approved transfer; the shell stays offline, even after approval.

**Shared Python packages.** A standalone `pip install pandas openpyxl` request runs without confirmation. qwork installs the packages under `bin/python-dist/qwork-packages/` for every session using this installation, so upgrades and untrusted packages can affect other chats. See [Python package installation](reference.md#python-package-installation).

**Cloning a project.** Ask "Clone https://github.com/example/project.git into `project`." Check the repository URL and destination before approving. qwork uses installed Git to fetch the latest commit of the default branch. Private repositories, SSH, and recursive submodules are unsupported. See [Cloning a public repository](reference.md#cloning-a-public-repository).

## Approving a request

Use **Allow once** in the local web UI, or enter the displayed code in an interactive CLI run started with `-approve-tools`. Requests expire after 90 seconds, and each grant covers one exact operation in the current chat, follow-up, or CLI run. Rejection, cancellation, steering while waiting, expiry, replay, or altered arguments cannot start the operation. Without a local review channel, the request fails closed: non-streaming API calls and unattended CLI runs cannot approve.

The web UI shows the operation, access, exact arguments, and expiry before you decide. Review the destination and file before approving uploads, and review both the URL and destination before approving a clone. Supported folders, file types, network destinations, and package limits are listed in [One-time permissions](reference.md#one-time-permissions).

Image generation has separate billing-related approval settings; they never authorize the tools above.

## Credential filtering and prompt injection safeguards

Before each model call, qwork masks configured provider API keys and recognized text credentials — such as labeled API keys, tokens, passwords, authorization headers, and PEM private keys — in the current prompt, resumed history, and text tool results. This does not change the original local transcript or the provider's authentication header, and it does not inspect images or recognize every type of personal data. See [Model-bound credential filtering](reference.md#model-bound-credential-filtering).

These safeguards reduce accidental disclosure; they cannot prevent every leak or prompt injection. In particular:

- Untrusted input may still prompt the model to send session data to a provider or web tool. The shell's network restrictions apply only to its own process tree.
- Saved-tool descriptions are not placed in the system message, and remote media in assistant replies is a link rather than an automatic request. Interactive widgets in completed replies run automatically in sandboxed frames when visible.
- Do not put data that must never be exposed to the agent in its accessible workspace.

Approval enforcement details are in [Prompt injection safeguards](reference.md#prompt-injection-safeguards).

## Windows known issue

Files readable by `ALL APPLICATION PACKAGES` (`S-1-15-2-1`) may be visible outside the session. Keep secrets out of those directories. See [Shell isolation](shell-isolation.md) for platform requirements and limitations.
