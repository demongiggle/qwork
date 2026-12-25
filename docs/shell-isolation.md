# Shell isolation

QWork starts each agent shell inside an OS sandbox. Commands, saved scripts
launched from the shell, and their descendants share the same restrictions.
This applies to the Web UI, follow-ups, API chats and one-shot CLI. Offline
work does not need confirmation. There is no switch or approval that gives
a shell host execution or direct network access. QWork can perform
[specific transfers](reference.md#one-time-permissions)
with a separate one-use permission.

If setup fails, QWork returns a shell error and leaves other tools available.
Check the platform requirements below. QWork never retries a failed launch
outside the sandbox.

## Working files

| Resource | Shell access |
| --- | --- |
| Current workspace | Read and write using relative filenames |
| Current scratch | Read and write using `TMPDIR` |
| Current turn's saved scripts | Read and execute using `QWORK_TOOLS_DIR` |
| Standalone Python and required OS runtime | Read and execute |
| Other sessions, host home, QWork settings and credentials | No grants, subject to the Windows limitation below |

The CLI now uses `workspace/.cli/` and `tmp/.cli/`. The parent directories also
contain web sessions. On upgrade, copy only the old CLI inputs you need into
`workspace/.cli/`. QWork leaves existing files where they are. Main chat and
follow-up layouts are unchanged.

Paths reported by file tools refer to the host. Use relative workspace paths
inside scripts. Keep keys, configuration files, private data and other projects
outside the directories made available to the agent. Startup and provider
settings reject custom configuration and key files in these trees. Workspaces and tools
should contain ordinary files and directories. Links and special files can
prevent a shell launch. Commands have a 30-second time budget. QWork drains
combined output and retains its first 64 KiB.

The shell gets a small environment with no inherited provider credentials,
custom PATH entries, proxy settings or agent sockets. For portable Python,
use a trusted installation under `bin/python-dist/` beside QWork. [PyPI installation](reference.md#python-package-installation) uses a separate
sandbox and publishes packages to a shared subdirectory without confirmation.
Normal shells see a read-only runtime.

## Linux

Install the distribution's Bubblewrap package at `/usr/bin/bwrap` (for example,
`sudo apt install bubblewrap` on Debian or Ubuntu). Use a version supporting
`--disable-userns`, user namespaces and seccomp on x86-64 or arm64. If local
policy or an outer container blocks these features, use the remaining QWork
tools or an environment with supported isolation. Do not disable host security
policies to make a command work.

Bubblewrap builds a private mount, PID and network namespace with a minimal
device tree, private procfs, read-only system binaries, libraries, fonts,
locale and timezone data. `/workspace` and `/tmp` are the active writable
mounts. `/tools` and the optional `/runtime` are read-only. A seccomp filter
blocks socket creation and io_uring setup, including in child processes.
Local socket pairs are available to libraries. Shell changes to writable
mounts are immediate, even when a script later fails.

## Windows

Use Windows with standard AppContainer support and a local ACL-capable
temporary drive, normally NTFS. No Docker, virtual machine or separate
sandbox service is required. The launcher creates a random disposable
profile with no network capabilities. It checks the shell token and assigns
the suspended shell to a kill-on-close job before letting it execute. Only
the output pipe and null input handles are inherited.

QWork stages regular files in fresh directories with restricted ACLs instead
of editing permissions on the originals. The runtime copy can be reused for
the duration of a turn. Windows redirects `TMP` and `TEMP` to a private
per-command profile. Use `TMPDIR` for scratch shared across commands.
Allow enough temporary disk space for Python, the
workspace, scratch and the command's results. After the process tree stops,
QWork checks for conflicting host changes and copies changes back, including
deletions and output from commands that returned a nonzero exit code. An
interrupted or timed-out command may lose staged changes. Commits are per
file. Keep other editors off the same files during a command. Abrupt host
termination can leave a `qwork-shell-*` temporary directory or a
`QWork.Shell.*` profile behind.

### Known issue — Windows shared ACLs

Standard AppContainer can read files outside the session when Windows grants
access to **ALL APPLICATION PACKAGES** (`S-1-15-2-1`). This is a local file
permission, independent of network shares. QWork does not remove existing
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
