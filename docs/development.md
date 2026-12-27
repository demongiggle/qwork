# Development

This page collects everything needed to build, test, debug, and release qwork from source. For user-facing setup, see the [README](../README.md); for commands and configuration keys, see the [Reference](reference.md).

## Prerequisites

- **Go 1.25 or later** (the version in `go.mod`).
- **Bubblewrap** (`/usr/bin/bwrap`) on Linux for shell isolation tests; on Windows, standard AppContainer support. If isolation is unavailable, the shell tool is disabled but the rest of qwork still runs — see [Shell isolation](shell-isolation.md).
- Bash, Git, and — for local packaging verification — Python 3 and `sha256sum`.

## Build and test

```sh
make build        # build ./bin/qwork locally (version: dev-<short revision>)
make vet          # go vet ./...
make test         # go test ./... -count=1
go build ./...    # compile check
gofmt -l .        # must print nothing
```

CI runs the same checks on Linux and Windows (`.github/workflows/ci.yml`): formatting, vet, the full test suite, and a build. Run `make test` before pushing; architecture-specific behavior (shell isolation, file locking, key-file paths) is tested on both platforms.

For changes to the preview launchers, install Chrome or Chromium and LibreOffice Writer, then run the same integration checks as `.github/workflows/previews.yml` on Linux or Windows. Set `QWORK_TEST_PREVIEWS=1` in your shell and run

```sh
go test ./internal/previewenv ./internal/tools ./internal/server -run '^(TestRendererEnvironment|TestPreviewHTMLBrowser|TestDOCXPreview.*)$' -count=1
```

The flag requires both renderers. Normal test runs skip launching a browser and check LibreOffice when available. The environment probe and Word fallback tests run without either application.

Run qwork from the repository root during development:

```sh
cp qwork.toml.example qwork.toml   # without this file, the offline echo provider is used
./run.sh serve                     # web UI; reads ./qwork.toml
./run.sh "hello qwork"             # one-shot CLI prompt
```

Always launch through `run.sh` / `run.bat`: the launchers prepend `./bin` to `PATH` and set `QWORK_PORTABLE=1`. See [Portable launchers](portable-bin.md) for how the bundled Python runtime is bootstrapped.

## Debugging

`qwork serve` writes one structured line per event to stderr via `internal/qlog`. It never logs API keys; prompts, answers, and arguments appear as truncated single-line previews.

```text
2026-12-10T12:00:01Z [qwork:server] init version=... workdir=. sessions=./.qwork/sessions provider=... model=... thinking=default maxsteps=32 listen=127.0.0.1:7788
2026-12-10T12:00:01Z [qwork:http] POST /api/sessions -> 200 (2ms)
2026-12-10T12:00:03Z [qwork:chat] start session=... prompt="hello…" history=1 stream=sse provider=... model=...
2026-12-10T12:00:04Z [qwork:provider] done model=... step=1/32 took=1.2s reply=345chars toolcalls=1
2026-12-10T12:00:04Z [qwork:tool] start name=read id=call_1_1 args={"path":"go.mod"}
2026-12-10T12:00:04Z [qwork:tool] end name=read id=call_1_1 ok=true took=3ms bytes=1234
2026-12-10T12:00:05Z [qwork:store] save session=... msgs=4
```

Categories: `server` (boot/listen), `http` (every request), `session`, `chat`, `agent`, `provider`, `tool`, and `store`. Full format details are in [Web server](server.md#debug-log-stderr). For shell-isolation problems, run `go test ./internal/tools -run TestShell -count=1` on a supported host.

## Releases and packaging

Releases are published from annotated Git tags (`vMAJOR.MINOR.PATCH`, with `-rc.N` candidates). The maintainer procedure, the nine assets Actions publishes, and verification steps are in [Releasing qwork](release.md).

For local distribution archives:

```sh
make dist                  # dist/qwork-linux-amd64/ + dist/qwork-windows-amd64/
make dist-linux            # one platform only
make dist-windows
GOARCH=arm64 make dist     # other architectures (amd64 and arm64 are supported)
make zip                   # .zip per platform
make clean                 # remove dist/ (your own files in bin/ are left alone)
```

Each package contains only the launchers, the executable, `qwork.toml.example`, and a generated `README-DIST.txt` — never a concrete `qwork.toml`, sessions, or workspace data. Rebuilding a package first removes the target directory, so copy out anything you need before rebuilding. Details are in [Packaging](dist.md).

To reproduce release-tagged binaries locally without publishing, run `./scripts/artifacts.sh v0.4.0-rc.1 /tmp/qwork-preview` with a new output path, and keep the output separate from real installations.

## Repository layout

| Path | Contents |
| :-- | :-- |
| `cmd/qwork` | Binary entry point: flags, serve/CLI modes, `login`, `migrate-keys`, `update` |
| `internal/config` | `qwork.toml` loading, provider definitions, key migration |
| `internal/llm` | Provider adapters (OpenAI-compatible, Ollama, OpenCode Go, ChatGPT, echo) |
| `internal/agent` | Agent loop and tool dispatch |
| `internal/tools` | Built-in tools, shell isolation, document handling |
| `internal/server` | HTTP server and embedded web UI |
| `internal/sessions`, `internal/vault`, `internal/migration` | Chat storage, artifact Vault, work-root data schema |
| `internal/update`, `internal/chatgptoauth`, `internal/credentialfile` | Self-update, ChatGPT OAuth, key-file handling |
| `scripts/` | Release, packaging, verification, and demo-recording scripts |
| `docs/` | Project documentation; start from the [Reference](reference.md) |

Design constraints that cut across the codebase — portable directory layout, configuration rules, and explicit exceptions — are normative in [Portability rules](constitution.md). When behavior and that document conflict, the document wins and must be changed first.
