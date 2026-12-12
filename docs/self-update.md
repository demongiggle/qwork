# Updating a portable installation

In an official portable release, run:

```sh
./run.sh update
```

On Windows, use `run.bat update`. Supported targets are Linux and Windows,
on amd64 and arm64. This command does not need Python or load `qwork.toml`.
Restart any running qwork process to use the new version. Use the normal
launcher afterwards; no new command or PATH changes are needed.

The updater uses the latest stable `vMAJOR.MINOR.PATCH` GitHub Release from
`demongiggle/qwork`. It only installs newer versions and verifies the selected
asset's size and GitHub-provided SHA-256 before activating it. This trusts the
official GitHub repository and HTTPS; it is not an independent release signature.
If a download or verification fails, the new executable is not activated.

The initial `bin/qwork[.exe]` stays in place as the launcher. Verified versions
are stored separately in `bin/.qwork-update/`, so a running Windows executable
is never overwritten. The original launcher picks the highest installed release.
There is no downgrade or rollback command, and a failed launch does not select
an older version. Run the update command again once a newer fix is available.
Only qwork's executable is updated; scripts and portable Python stay as-is.

No config, tools, sessions, or workspace files are read or changed by the update
command. The new executable handles [workdir migrations](workdir-migrations.md)
when it opens a workspace in the normal way.

## First installation and publishing

An installation that predates the updater must be upgraded manually once:
install the first updater-enabled portable ZIP (or copy just its launcher
and `bin/qwork[.exe]` into the existing installation after closing qwork).
Do not replace your config, workspace, or portable Python. Development builds
without a stable tag do not self-update.

Push a stable version tag from the intended release commit to trigger
`.github/workflows/release.yml`. That workflow publishes portable ZIPs for
initial installation and individual, platform-specific executables for updates.
Do not replace assets under an existing release tag; publish a new tag instead.
