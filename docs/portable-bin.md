# Portable ./bin and launchers

> Rank: under the constitution (`constitution.md`); implementation details.
> Articles 1 and 2 of the constitution say the whole directory travels and data follows `cwd`;
> this document defines where the carried-along tools live and how they get found.

## Concept

When `qwork` needs to call an external tool (e.g. `python`), it does not assume the
target machine has a dev environment. The approach: the directory carries its own
`./bin`, the tools it needs go in there, and the launcher puts it first on `PATH`
at startup.

```text
<workdir>/                 the directory you carry around
  run.sh                  Linux / macOS launcher
  run.bat                 Windows launcher
  bin/
    qwork / qwork.exe     main binary
    python-dist/          auto-downloaded standalone python (with pip)
      bin/python3         Linux/macOS binary
      python.exe          Windows binary
    python / python3      your own drops work too (legacy layout, respected if present, never overwritten)
    ffmpeg / ...          any other tool you want to carry
  qwork.toml              config, travels with the directory
  workspace/              inputs, generated scripts, and results
  tmp/                    temporary agent files
  tools/                  reusable LLM-authored scripts
  .qwork/                 runtime state
```

- The `binary` itself can live anywhere, but portable tools always go in `<workdir>/bin`.
- The launchers do exactly three things: `ensure python is present` + `PATH="<script dir>/bin:..."` + launch the main binary.
- They do not `cd`; the working directory stays your `cwd` (constitution Article 2).

## The two launchers

| Platform | File | Behavior |
|----------|------|----------|
| Linux / macOS | `run.sh` | `BIN_DIR="$(script dir)/bin"`, `PATH="$BIN_DIR:$PYDIST/bin:$PATH"`, `exec "$BIN_DIR/qwork" "$@"` |
| Windows (cmd) | `run.bat` | `BIN_DIR=%~dp0bin`, `PATH=%BIN_DIR%;%PYDIR%;%PYDIR%\Scripts;%PATH%`, `"%BIN_DIR%\qwork.exe" %*` |

Usage is identical, only the extension differs:

```sh
# Linux
./run.sh "hello qwork"
./run.sh --version

# Windows (cmd)
run.bat "hello qwork"
run.bat --version
```

Arguments are passed through to `qwork` verbatim, so `-config / -provider / -model / -root` all work:

```sh
./run.sh -provider ollama -model llama3.1 "hi"
```

## Auto-download of standalone python3

On first launch, if `./bin` has no python yet, the launcher downloads it automatically:

```text
Source: astral-sh/python-build-standalone (GitHub releases)
  Linux x86_64: cpython-3.12.16+20261208-x86_64-unknown-linux-gnu-install_only.tar.gz
  Windows x86_64: cpython-...-x86_64-pc-windows-msvc-install_only.tar.gz
  macOS / ARM64 / musl (Alpine) pick the triple automatically from uname
Version: 3.12.16 by default (QWORK_PYTHON_VERSION), release tag 20261208
Location: extracted into ./bin/python-dist (the python/... layer inside the tarball, one level stripped)
```

Guarantees:

- `bin/python-dist/bin/python3` (Linux) / `bin/python-dist/python.exe` (Windows) exists → **used as-is, nothing downloaded**.
- A `bin/python` / `bin/python3` / `bin/python.exe` you placed manually → **respected as-is, never overwritten**.
- Second launch → silently skipped, no download messages.
- Download failure (offline) → an error message listing three options: pre-place `bin/python3`, set `QWORK_PYTHON_URL=<mirror>`, or `QWORK_NO_PYTHON=1` to skip.

```sh
# Disable auto-download (CI / you insist on system python)
QWORK_NO_PYTHON=1 ./run.sh --version

# Switch version / mirror (intranet, air-gapped)
QWORK_PYTHON_VERSION=3.12.16 QWORK_PYTHON_RELEASE=20261208 ./run.sh --version
QWORK_PYTHON_URL=https://mirror.internal/python.tar.gz ./run.sh serve
```

Same on Windows (cmd):

```bat
set QWORK_NO_PYTHON=1
run.bat --version
```

## Local pip, system python untouched

The downloaded build ships `pip` (`python -m pip` works out of the box), and it is isolated:

- `python -m pip install <pkg>` installs into `bin/python-dist/lib/.../site-packages`, traveling with the directory.
- System `/usr/bin/python3` / `pip` are completely unaffected (verified: `pip show` cannot see the portable pack).
- The launcher sets `PYTHONNOUSERSITE=1` so `~/.local` packages are never read, keeping machines from polluting each other.
- `pip`'s cache still uses its default (`~/.cache/pip`) — that is only a download cache, safe to delete, not environment pollution.

```sh
# portable pip demo (Linux)
./run.sh serve &   # or any session that lets the launcher run once, fetching python first
./bin/python-dist/bin/python3 -m pip install requests
./bin/python-dist/bin/python3 -c "import requests; print('ok')"
# afterwards the agent's shell tool running python script.py hits this very binary
```

Windows: `bin\python-dist\python.exe -m pip install requests`, same deal — writes stay inside the directory.

## Why this makes ./bin/python just work

`qwork`'s `shell` tool runs commands with `cmd.exe` on Windows and `sh` on Unix.
On Windows, use a drive-letter path for the workspace. For a network share, use a mapped drive.
The shell inherits `qwork`'s `PATH`.
The launcher prepends `./bin` (+ `python-dist/bin`) up front, so whether you type
`python` in the shell or the agent's `shell` tool runs `python script.py`,
what gets found is the portable copy.

```text
run.sh -> PATH=.../bin:.../python-dist/bin:... -> qwork -> shell tool -> python
                                                              ^^^^^^^^ portable copy wins
```

Verification (Linux):

```sh
./run.sh --version                       # first run auto-downloads python
./bin/python-dist/bin/python3 --version  # should print 3.12.16
PATH="./bin:./bin/python-dist/bin:$PATH" python3 --version  # same thing the launcher does
```

Same on Windows: `run.bat` prepends `bin\` + `bin\python-dist\`, `python` resolves to the portable copy first.

## Carrying python to a machine with no environment

Two routes, both fine:

1. **Lazy route (recommended)**: copy the whole directory over; the first `./run.sh serve` downloads automatically (needs GitHub access).
2. **Pre-seeded route (offline machine)**: run `./run.sh --version` once on a connected machine to produce `bin/python-dist/`, then carry the whole thing over. The new machine needs no download and no python install at all.

```sh
# pre-seed demo
./run.sh --version          # produces bin/python-dist/
cp -r my-work /usb/my-work  # carry the whole thing (including python-dist)
cd /usb/my-work && ./run.sh serve   # brand-new machine, runs directly, no download
```

Notes:

- Linux binaries have a glibc / musl split; `run.sh` auto-detects (Alpine → musl). For cross-family copies (Debian package → Alpine machine), re-run the download on the target family.
- Watch 64 / 32-bit on Windows; `run.bat` picks the package from `%PROCESSOR_ARCHITECTURE%` (AMD64 / ARM64). For old 32-bit machines, point `QWORK_PYTHON_URL` at an `i686` package.
- macOS picks `x86_64-apple-darwin` / `aarch64-apple-darwin` from `uname -m`.
- Don't commit oversized runtimes (tens of MB of python-dist) into git — `/bin/` in `.gitignore` already blocks it; carry by copying directories, not by `git push`.

## Relationship to git

- `run.sh / run.bat / docs/ / Makefile` are committed (launcher logic + release logic are part of the program).
- `/bin/` is not committed (build outputs + portable runtime, too big and platform-bound).
- `/dist/` is not committed (release packages produced by `make dist / make zip`; carried by copying directories or via `.zip`).
- Distributing the portable package = `make dist && make zip`; never `git archive` by hand. See `docs/dist.md`.

## FAQ

- **Can I just run `./bin/qwork` directly?** Yes, but then `PATH` is not augmented and python is not auto-downloaded, so you'll get the system `python`. For the portable behavior, always go through `run.sh / run.bat`.
- **Does the launcher modify my system PATH?** No — only its own process and the subprocesses it spawns; once closed, no trace remains.
- **What about PowerShell?** Use `run.bat` for now; both cmd and PowerShell can invoke `.bat`. A `run.ps1` can be added later if needed.
- **`bin/qwork` is missing?** The launcher fails loudly instead of silently falling back to some other version.
- **Download too slow / no network?** Pre-seed `bin/python-dist/` once on a connected machine and carry it over, or host your own mirror via `QWORK_PYTHON_URL`.
- **Want to pin the version?** Fix `QWORK_PYTHON_VERSION` + `QWORK_PYTHON_RELEASE`, or host the tarball on your intranet via `QWORK_PYTHON_URL`.
