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

## Launcher updates

A portable update installs the executable and refreshes both `run.sh` and
`run.bat` in the installation directory, even when launched from another
working directory. Unchanged scripts stay in place. Missing scripts are
created and `run.sh` is made executable on Linux.

Before replacing a changed script, qwork backs it up under
`bin/.qwork-update/`, for example `run.sh.before-v1.2.3-*`. This includes
local edits. Move custom environment variables or options to a separate
wrapper that calls the official launcher. A symlink, directory or script
larger than 1 MiB at either launcher path blocks replacement.

Older updaters can only install a versioned executable. On first launch,
the selected new executable finishes the upgrade using embedded copies of
both launchers. A per-version marker prevents repeated replacements on
ordinary restarts. A failed refresh is reported on stderr and retried at
the next launch. Restart with the refreshed script to use its new behavior.

For installations predating self-update, close qwork and extract the matching
portable ZIP separately. Copy both launchers and the base `bin/qwork` or
`bin/qwork.exe` into the existing installation, preserving execute permissions
on Linux. Leave data and installed update slots in place.

## Which release will I receive?

- **Stable** (default): Stable installations use the latest stable release from
  [DemonGiggle/qwork](https://github.com/DemonGiggle/qwork/releases).
  Release candidates installed directly (or remaining after switching back from
  Beta) receive higher candidates for the same major, minor and patch (for
  example, `v0.4.0-rc.2` can receive `v0.4.0-rc.10` and skips `v0.5.0-rc.1`),
  with a qualifying stable release taking precedence; once running stable, the
  installation follows stable releases only.
- **Beta (-rc.x)**: Select **Beta (-rc.x)** under **Settings → Software Update**
  on localhost to opt in. This creates `bin/.qwork-update/.beta-channel` and
  applies to both automatic/manual web checks and `./run.sh update` / `run.bat update`
  across all workspaces in this installation. On the Beta channel, qwork
  installs the highest available release candidate (`-rc.x`) or stable release
  (for example, `v0.4.0` can upgrade to `v0.5.0-rc.1`, then `v0.5.0-rc.2`, and
  then `v0.5.0`). Switching back to **Stable** removes `.beta-channel` and
  applies to future releases (upgrades only move forward).

## Verification and recovery

The updater verifies the matching portable ZIP against its GitHub size and
SHA-256 digest, reads only the two launchers and the platform executable,
and checks the executable against the standalone release asset’s size and
digest. Releases without any ZIP assets use the older verified executable
download. A bad package never triggers that fallback. These checks trust the
repository and GitHub over HTTPS and do not provide an independent signature.

Both launchers are checked before replacement. Each replacement uses an
atomic rename. If installation fails before the executable is activated,
qwork attempts to restore both scripts. After an interruption, retry the
update. Previous launcher copies are available in `bin/.qwork-update/`.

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
