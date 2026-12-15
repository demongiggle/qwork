# Workdir data schema

A workdir is the tool/session root: the launch directory by default, or the
directory passed with `-root`. Its data schema is independent of the qwork
binary version. The first CLI or Web start creates `.qwork/workspace.json` with
`{"schema_version":1}` after checking any unversioned qwork metadata. This does
not rewrite configuration, chat history, model settings, or tools, and does
not scan or move user files during marker creation. The separate Vault initialization below reads workspace files. `--version` does not open the workdir.

If the schema is newer than the binary supports, use a newer qwork. If the
marker or unversioned metadata is invalid, keep the original files and correct
the problem before starting again. Do not delete or edit the marker to force
a version. qwork does not support downgrading data.

## Migration contract

- Register one step in `internal/migration` for each transition `N → N+1`.
  Increment `CurrentVersion` only when a format or layout actually changes.
- Use read-only preflight to reject unrecognized input and destination
  conflicts. The runner persists a pending journal before calling the step.
  Only an exclusive workdir lock permits migration. A running CLI/Web process
  holds a shared lock. Locks apply to programs aware of this protocol on a
  filesystem that supports them; stop all pre-schema qwork processes before
  migration. Do not delete `workspace.lock`; an idle file does not mean a lock
  is held.
- For a real layout change, the step owns its staging, durable progress, and
  recovery strategy. Its apply function must safely resume after interruption:
  distinguish its own completed writes from existing user data and never
  overwrite a collision. Keep the original data or a verifiable recovery copy
  until the destination has been checked. Don't modify `qwork.toml` as part of a
  layout migration. Keep the control files under `.qwork/` in place so startup
  can find the marker and a pending journal.
- Verification must be read-only and confirm that the new format is usable,
  including any attachment references affected by a move. The runner publishes
  the next version only after verification. If the process was interrupted before
  then, the next start resumes the pending step; if the marker was already
  published, startup only clears the journal. A failed step stops startup
  rather than opening partially migrated data.
- Include old workdir fixtures and test the normal, interrupted, and conflicting
  cases. Test both Linux and Windows. There is no binary updater in this change.

## Vault schema and recovery

Vault schema 2 adds a library of explicitly saved artifacts under `.qwork/vault/`. Existing schema 1 catalogs upgrade on the next catalog write. Earlier revisions remain in **Files → All chat history**. Save selected files to Vault with a title and description. Older builds that only support schema 1 cannot read an upgraded catalog. Close older processes and back up your work root before upgrading. The existing workdir marker stays at version 1. The web server scans existing session files and branch trees on startup. Existing tools are imported when the registry synchronizes. Original transcripts and files stay in place. Legacy replies without snapshot IDs use the earliest available main baseline. A busy session can be skipped until the next startup.

Stop all qwork processes and back up the entire directory before repair. Resolve file locks, disk space, permissions, unsupported names or case collisions, then restart. Keep `transactions/pending.json` and the catalog together for automatic replay. Pending tool activation also resumes on synchronization. For an invalid catalog or journal, restore a consistent backup of the complete Vault, including objects. Do not remove lock files, rewrite schema numbers or mix backups from different checkpoints. See [implementation precautions](artifact-vault-implementation.md#implementation-precautions).
