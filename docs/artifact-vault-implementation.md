# Vault implementation reference

The web server captures session workspaces. CLI and web turns share tool versioning. The on-disk Vault schema is version 2. Version 1 catalogs upgrade on the next write. Existing file history remains accessible in Files. See [user behavior](artifact-vault.md).

## Implementation precautions

* Keep immutable objects separate from writable trees. Never hard-link them or allow a user-supplied path to select a digest. Use slash paths in metadata and native paths for I/O. Reject traversal, Windows device names, trailing spaces or dots, case collisions, links and nonregular entries.
* Hold the branch lease through capture and transcript publication. Never fall back from a missing historical file to the current working tree. Never collect content while any artifact or tool revision references it.
* Flush new content before publishing metadata. Never delete a destination to retry replacement. Treat sharing violations, failed syncs, invalid catalogs and incomplete reads as errors. Keep working copies when reconciliation fails.
* Preserve lock files. Back up the entire stopped work root before recovery. Do not hand-edit digests, pending journals, manifest revisions or snapshot references.
* Keep tool restoration and publication inside the tools lease. Do not use the mutable shared directory for a running agent's shell environment or tool summary.

## Ownership and storage

- `internal/vault` owns objects, catalog transactions, native leases, forks, restore and tool publication recovery. `internal/server` coordinates migration, chat and follow-up boundaries, deletion, HTTP routes and the embedded UI.
- `internal/sessions` persists main messages and branch turns with optional `snapshot` IDs. `internal/tools` reports mutations after execution, including failed commands, and pins tool collections. The agent carries tool-result snapshot IDs into the transcript.
- Main files live in `workspace/SESSION`. Follow-ups use `.qwork/branches/SESSION/workspace/BRANCH` and corresponding `tmp/BRANCH` scratch directories. A fork populates a sibling staging tree, verifies copied hashes, then renames the tree and adopts the source head. An existing published tree can be adopted after interruption.
- `.qwork/vault/objects/HEX` holds SHA-256 content. `artifacts/catalog.json` is the single atomic index for revisions, snapshots and tools. The `snapshots/` and `tools/` subdirectories are reserved. JSON keys use exported Go field names. `Revisions` maps random IDs to Artifact, Parent, Hash, Path, Scope, Created, Size and Executable. `Snapshots` maps IDs to Scope, Parent, Kind, Created and Files (path to revision ID). `Heads` maps SESSION, SESSION/BRANCH or tools to snapshot IDs. `PendingTools` references the snapshot being installed. Legacy draft selections are ignored.
- `Artifacts` maps saved item IDs to Title, Description, Updated, Token, Current and an ordered Versions list. Each version has a revision ID, change note, source scope and source revision ID. Earlier versions without a source revision ID are matched by scope, basename, hash and creation time only when the file history is unambiguous. Saving copies the revision metadata with a fresh ID and the original filename, sharing the immutable content. The new revision belongs to the saved artifact and uses scope `vault`. Its parent is the current saved revision at publication time. Restoring changes Current and rotates Token without touching a workspace. Creation requires a title and description. Subsequent versions require a change note.
- Unchanged files reuse revision IDs. Changed files retain the predecessor's artifact ID. The same bytes can appear under different identities. Explicit artifact deletion removes all matching references and rechecks digests under lock before unlinking unreferenced objects. Interrupted cleanup can leave unreachable bytes. There is no periodic garbage collector or secure erasure guarantee.

## Transactions and concurrency

Main chats and follow-ups hold shared session leases. Deletion and startup reconciliation use exclusive leases. A nonblocking run lease rejects competing writers on the same branch. Follow-up sidecar updates hold a short metadata lock. Beginning a turn under that lock only tries the run lease without waiting. Finishing a turn holds its run lease and waits for metadata. Tool publication holds the tools lease. Catalog transactions acquire the catalog lock last and release it before model calls. Unix uses flock and Windows uses LockFileEx. These locks coordinate cooperating local processes.

Each scan hashes regular files, checks sizes and modification times, verifies existing objects, and flushes new objects before publishing the full catalog through `transactions/pending.json`. The next catalog access validates and replays a pending replacement. On Linux the containing directory is synced. Windows uses MoveFileEx with replace and write-through flags for the catalog and objects. Working copies use Go root-relative renames. Windows path components are bounded to 255 UTF-16 units and relative paths to 30,000. Absolute path limits, permissions and sharing errors still apply. Native cmd.exe execution is unchanged.

A prompt checkpoint follows upload parsing. Writes, edits, image generation, shell exits, tool publication and deletion trigger checkpoints. A final reply or interrupted checkpoint precedes transcript publication. Transcript and catalog writes are separate. A crash can leave a checkpoint without a reply. Startup scans and pre-delete scans reconcile remaining files. Deletion starts removing trees only after all captures succeed. A filesystem failure during cleanup can leave partially removed working copies. Resolve the lock or permissions and retry. Committed versions remain in Vault.

The successful reply checkpoint saves final tool edits to linked artifacts in the same catalog transaction. The prompt and reply delimit the turn for main chats and follow-ups. A new file at a previously deleted path has a different identity. Restored older versions, competing edits, ambiguous links and interrupted turns skip automatic publication. GET /api/vault exposes a computed `PendingVersions` map from saved artifact ID to a newer working revision for manual review.

Tool snapshots represent complete collections, including `tools/manifest.json`. The active head is copied into private scratch at turn start. Edits there expire with the turn. save_tool and delete_tool stage changes against the latest shared collection. A pending collection ID is durable before installation. The next synchronization retries installation before scanning shared tools. External edits to shared tools become visible on synchronization. The Tools view groups checkpoints by script filename. Distinct combinations of file content, executable flag, description, usage and tags receive a version number. Restoring a version stages only the selected script and its manifest entry against the latest shared files. Pinning does not constrain commands that deliberately use absolute host paths.

## HTTP contracts

All routes below are under `/api/vault`. Mutations use local requests and JSON POST bodies. Busy or stale destinations return 409. Missing historical resources return 404.

| Method | Suffix | Result or request |
|---|---|---|
| GET | (empty) | Versioned catalog including histories and heads |
| GET | /snapshots/{id} | Single snapshot |
| GET/HEAD | /snapshots/{id}/{mode}/{path} | File resolved from that snapshot only |
| GET/HEAD | /revisions/{id}/{mode} | Original bytes with range support |
| POST | /restore | scope, revision, optional path, expected destination revision (empty for absent). Returns destination snapshot |
| POST | /scan | scope. Refresh the working file list under the session and run locks |
| POST | /artifacts | revision, title, description, optional scope. A supplied scope must still contain that revision |
| POST | /artifacts/{id}/details | expected, title, description. Update metadata |
| POST | /artifacts/{id}/versions | expected, revision, change. Append a version from a checkpoint |
| POST | /artifacts/{id}/restore | expected, revision. Make a saved version current |
| DELETE | /artifacts/{id}?expected=TOKEN | Remove the saved artifact and its versions |
| DELETE | /history/{id} | Remove a working file’s checkpoints across branches |
| GET | /tools | Synchronize shared files and return `Head` and per-filename `Tools` with `Versions` and a one-based `Current` (zero when removed) |
| POST | /tools | Restore one script and its metadata using `path`, source `snapshot` and `expected` current head. Stale writes return 409 |

Artifact writes return the updated item. Send its latest `Token` as `expected` on subsequent changes. Stale writes return 409. `Use in chat` downloads the chosen revision into an unsent attachment and uses the regular upload path on Send.

Mode `files` forces download. Mode `media` restricts inline content to supported media with sandbox headers. The follow-up stream emits a snapshot event before its final answer. The existing session file routes continue to read the live main workspace.

## Migration, testing and limits

See [workdir recovery](workdir-migrations.md). Startup takes an additive baseline for readable sessions and existing tools. Historical bytes predating the baseline cannot be inferred. Detached writers, changes between scans, and shell access outside working trees bypass these guarantees. Scans read all file bytes under the catalog lock. The complete catalog is loaded on reads and rewritten for each new checkpoint. Large workspaces and long histories can increase latency and temporary storage.

Run `go test ./... -count=1`, `go vet ./...` and `go build ./...` on native Linux and Windows. The CI matrix runs these checks. The Windows-only test exercises sharing violations and read-only replacement. Also test concurrent forks, migration without transcript rewrites, nested inheritance, interruption replay, deduplication, deletion failure, reuse, stale restores and pinned tool rollback. Use the race detector on supported hosts. Cross-compilation checks build compatibility only.
