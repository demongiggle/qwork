# Shell isolation

qwork starts each agent shell inside an OS sandbox. Commands, saved scripts
launched from the shell, and their descendants share the same restrictions.
This applies to the Web UI, follow-ups, API chats and one-shot CLI. Offline
work does not need confirmation. There is no switch or approval that gives
a shell host execution or direct network access. qwork can perform
[specific transfers](reference.md#one-time-permissions)
with a separate one-use permission.

If setup fails, qwork returns a shell error and leaves other tools available.
Check the platform requirements below. qwork never retries a failed launch
outside the sandbox.

## Working files

| Resource | Shell access |
| --- | --- |
| Current workspace | Read and write using relative filenames |
| Current scratch | Read and write using `TMPDIR` |
| Current turn's saved scripts | Read and execute using `QWORK_TOOLS_DIR` |
| Portable `bin/` and required OS runtime | Read and execute |
| Other sessions, host home, qwork settings and credentials | No grants, subject to the Windows limitation below |

The CLI now uses `workspace/.cli/` and `tmp/.cli/`. The parent directories also
contain web sessions. On upgrade, copy only the old CLI inputs you need into
`workspace/.cli/`. qwork leaves existing files where they are. Main chat and
follow-up layouts are unchanged.

Paths reported by file tools refer to the host. Use relative workspace paths
inside scripts. Keep keys, configuration files, private data and other projects
outside the directories made available to the agent. Startup and provider
settings reject custom configuration and key files in these trees. Workspaces and tools
should contain ordinary files and directories. Links and special files can
prevent a shell launch. Commands have a 30-second time budget. qwork drains
combined output and retains its first 64 KiB.

The shell gets a small environment with no inherited provider credentials,
custom PATH entries, proxy settings or agent sockets. For portable Python,
use a trusted installation under `bin/python-dist/` beside qwork. [PyPI installation](reference.md#python-package-installation) uses a separate
sandbox and publishes packages to a shared subdirectory without confirmation.
Normal shells see the entire portable `bin/` tree read-only, including qwork
and any update slots. Keep this directory dedicated to trusted software.
Keep the work root, settings and key files outside it.

From the initial workspace, scripts on both platforms can use `../qwork/bin`
or read `QWORK_BIN_DIR` for an absolute path valid inside the current shell.
Use the environment variable after changing directories. The same layout
applies to CLI sessions, chats and follow-ups. The shell searches portable
Python first, then the portable bin directory, then each visible package
directory in name order (its `bin` child first), then system commands.
Dot-prefixed directories stay off the search path.

## Linux

Install the distribution's Bubblewrap package at `/usr/bin/bwrap` (for example,
`sudo apt install bubblewrap` on Debian or Ubuntu). Linux isolation requires
user namespaces and seccomp on x86-64 or arm64. If local
policy or an outer container blocks these features, use the remaining qwork
tools or an environment with supported isolation. Do not disable host security
policies to make a command work.

Bubblewrap builds a private mount, PID and network namespace with a minimal
device tree, private procfs, read-only system binaries, libraries, fonts,
locale and timezone data. `/workspace` and `/tmp` are the active writable
mounts. The portable directory appears at `/qwork/bin`. The `/runtime`
alias for standalone Python remains available. Both are read-only, as is
`/tools`. A seccomp filter
blocks socket creation, io_uring setup, and nested user namespaces (`unshare`,
`clone` with `CLONE_NEWUSER`, and `clone3` via `ENOSYS` fallback), including in
child processes. Local socket pairs are available to libraries. Shell changes
to writable mounts are immediate, even when a script later fails.

## Windows

Use Windows with standard AppContainer support and a local ACL-capable
temporary drive, normally NTFS. No Docker, virtual machine or separate
sandbox service is required. The launcher creates a random disposable
profile with no network capabilities. It checks the shell token and assigns
the suspended shell to a kill-on-close job before letting it execute. Only
the output pipe and null input handles are inherited.

On first shell use, qwork checks the trusted `bin` directory for
links and adds an inheritable read and execute permission for a Windows
capability specific to that directory. This requires permission to update the
directory ACL and may take a few seconds on a large installation. Keep only
trusted runtime files here. New files inherit this permission. The setup
does not grant access to all application packages. Each turn uses a private
directory junction at `..\qwork\bin` pointing to the same installation.
The separate package installer uses a grant limited to `bin/python-dist`.

All sessions and subsequent launches use Python directly from this directory.
The permission persists until removed or the directory is deleted. Moving or
replacing the directory can trigger setup again. Keep the runtime on a local
ACL-capable volume and allow package changes through the installer.

qwork still stages workspace, scratch and saved tools in fresh directories with
restricted ACLs. The 30-second command timer starts after staging.
Staging and copying results back each have a separate five-minute limit.
Canceling the request also cancels these steps. Windows redirects `TMP` and `TEMP` to a private
per-command profile. Use `TMPDIR` for scratch shared across commands.
Use the built-in `list_directory` tool to inspect folders on both platforms.
Windows AppContainer can deny the shell command `dir`.

Allow enough temporary disk space for the workspace, scratch and the command's
results. After the process tree stops,
qwork checks for conflicting host changes and copies changes back, including
deletions and output from commands that returned a nonzero exit code. An
interrupted or timed-out command may lose staged changes. Commits are per
file. Keep other editors off the same files during a command. Abrupt host
termination can leave a `qwork-shell-*` temporary directory or a
`qwork.Shell.*` profile behind.

### Known issue — Windows shared ACLs

Standard AppContainer can read files outside the session when Windows grants
access to **ALL APPLICATION PACKAGES** (`S-1-15-2-1`). This is a local file
permission, independent of network shares. qwork does not remove existing
grants. Do not put secrets in locations readable by all application packages.
This limitation is accepted for the current implementation. The more
restrictive LPAC mode blocked the shared fixture but also prevented Python
and nested cmd.exe from starting in the
[Windows Server 2025 experiment](https://github.com/demongiggle/qwork/actions/runs/51767157265).

## Network boundary and verification

Provider connections, web search, web fetch, updates and the launcher's
Python bootstrap operate outside the shell. Untrusted session content may
still influence a model's use of those tools. Isolation of shell processes
does not provide a system-wide data-loss prevention policy.

The [Windows network comparison](https://github.com/demongiggle/qwork/actions/runs/51769752302)
observed explicit HTTPS connection denial without `internetClient` and success
with that capability. Both sandbox groups timed out on local TCP. The
unrestricted control succeeded. Timeout alone does not establish the cause.

Run `go test ./internal/tools -run TestShell -count=1` on a supported host.
For the Windows Python integration test set `QWORK_TEST_PYTHON_DIST` to a
trusted standalone directory containing python.exe. This variable is used
only by the test. It exercises a saved Python tool and its child in a
follow-up, with private synthetic fixtures, live local TCP and UDP controls
and checks for host delivery. No public network endpoint is required.
