# Updating a portable installation

Official portable releases check GitHub at server startup and every hour,
even with the browser closed. qwork verifies and installs eligible releases
in the background. Failed attempts are logged and retried at the next check.

When the main page shows **Update ready**, finish your work, close the
qwork server and start it again with the usual launcher. Refreshing the
browser cannot activate the update. The banner tracks the newest installed
version and clears once the server runs it. qwork never restarts itself.

To switch to manual updates, open **Settings → Software Update** on localhost
and turn off **Install updates automatically**. This takes effect immediately
for future checks across all workspaces in this installation. It creates
`bin/.qwork-update/.manual-only` and leaves installed updates in place.
Turning it back on removes the marker and resumes checks at the next
scheduled check or startup.

To update manually, choose **Check for updates** and then **Install update**.
The CLI command checks and installs in one step.

```sh
./run.sh update
```

On Windows use `run.bat update`. The command skips Python, configuration and
workdir setup. Official Linux and Windows packages support amd64 and arm64.
Development builds have updates disabled.

## One-time migration

Close all qwork processes. Extract the matching new portable ZIP to a separate
directory. Replace both old launchers (`run.sh` and `run.bat`) and the base
`bin/qwork` or `bin/qwork.exe` with those from the ZIP. Preserve execute
permissions on Linux. This also works for installations predating self-update.
Leave the rest of the installation in place, including existing update slots.
Start the usual launcher with `--version` to confirm the active release.

The new launchers pass the arguments and working directory through to qwork.
The selected executable manages PATH and Python setup. Future updates only
install executables.

## Which release will I receive?

- Stable installations use the latest stable release from
  [DemonGiggle/qwork](https://github.com/DemonGiggle/qwork/releases).
- Candidates receive higher candidates for the same major, minor and patch.
  For example, `v0.4.0-rc.2` can receive `v0.4.0-rc.10` and skips
  `v0.5.0-rc.1`. A qualifying stable release takes precedence. Once running
  stable, the installation follows stable releases only.

## Verification and recovery

The updater trusts the repository and GitHub over HTTPS. It compares the size
and GitHub-provided SHA-256 digest before activating a download. This check
does not provide an independent signature. Interrupted or invalid downloads
cannot become active. Retry after checking connectivity and available space.

Verified executables live in `bin/.qwork-update/`. The base executable stays
in place and launches the highest installed version. The install lock prevents
concurrent CLI and web installations and is released on process exit. Leave
the lock file in place. No running executable is overwritten. Upgrades only
move forward. If startup fails, use the CLI update command again when a newer
fix is available.

Updates leave configuration, portable Python packages, tools, sessions and
workspaces untouched. The new version handles [workdir migrations](workdir-migrations.md)
during normal startup. Maintainers can find the publishing steps in
[Releasing qwork](release.md).
