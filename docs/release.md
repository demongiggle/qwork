# Releasing qwork

The annotated Git tag is the official version. Use `vMAJOR.MINOR.PATCH` for a
stable release. Increment major for breaking changes, minor for compatible
features and patch for compatible fixes. Append `-rc.N` for a candidate.
Start at 1 for each version and increment by one. Use decimal numbers without
leading zeroes. Candidate numbers compare numerically, so `rc.10` follows
`rc.9` and precedes the stable tag for the same version.

## Maintainer procedure

Use Bash, Git and the Go version in go.mod. Merge and push the intended commit
to origin/main first. On a clean local main branch, validate the proposed tag.
The versions below are examples.

```sh
./scripts/release.sh v0.4.0-rc.1 --dry-run
```

The script fetches origin/main without importing tags, checks the branch,
working tree, commit and published tags, runs the Go suite, then repeats the
repository checks. A dry run stops there. To publish that candidate, run

```sh
./scripts/release.sh v0.4.0-rc.1
```

The script creates an annotated tag and pushes only that tag. Watch the
release workflow finish before starting the next release. For a revised
candidate use `v0.4.0-rc.2`. When ready for stable, run

```sh
./scripts/release.sh v0.4.0 --dry-run
./scripts/release.sh v0.4.0
```

## What Actions publishes

The [workflow](../.github/workflows/release.yml) checks tag order and runs
Linux and Windows tests. It builds Linux and Windows for amd64 and arm64
in fresh staging directories. Every release has exactly nine assets.

| Count | File | Use |
| --- | --- | --- |
| 4 | `qwork-<tag>-<os>-<arch>.zip` | Portable installations and updates |
| 2 | `qwork-linux-<arch>` | Linux executable verification and older updaters |
| 2 | `qwork-windows-<arch>.exe` | Windows executable verification and older updaters |
| 1 | `SHA256SUMS` | SHA-256 of all eight downloads |

Verification checks target OS and architecture, embedded version, ZIP contents,
Unix executable permissions, embedded launcher copies, identical standalone and packaged binaries,
and checksums. To reproduce locally on Linux with Make, Python 3 and sha256sum,
run `./scripts/artifacts.sh v0.4.0-rc.1 /tmp/qwork-preview` with a new output
path. This makes release-tagged test binaries. Keep them separate from real
installations. Use `make zip` for ordinary development builds.

Actions generates release notes and marks candidates as prereleases. Stable
releases become latest. Check the release page and run `sha256sum -c SHA256SUMS`
in a directory containing all nine downloads. Keep executable names unchanged
for installed updaters. Never move a published tag or replace its assets.
For a transient failure before publication, retry the workflow for that tag.
For a code or packaging fix, publish a higher version.
