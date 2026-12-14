# Artifact Vault

Automatic history for web sessions. See [implementation status and limits](artifact-vault-implementation.md).

A workspace is the editable tree for one conversation branch. An artifact identifies a file across edits. A revision records its bytes and predecessor. A snapshot maps portable paths to revisions at one instant. Main copies live in workspace/SESSION, follow-up copies under .qwork/branches/SESSION, conversations in .qwork/sessions and permanent history in .qwork/vault. tmp/ is disposable.

Capture uploads, writes, edits, generated images, shell results and turn boundaries automatically. Interrupted work gets a separate checkpoint. A completed reply points at a fixed snapshot so its links continue to download the original bytes. Older conversations can inherit only the files still present at migration.

```mermaid
graph TD
 M1[Main v1] --> M2[Main v2]
 M1 --> A[Follow-up A v3]
 M1 --> B[Follow-up B v5]
 A --> A2[Continue A v4]
 A --> C[Nested C v6]
```

If A and B both edit report.csv, each starts with v1 and owns a writable copy. Both revisions descend from v1. Continuing A sees A's edits. A nested question on A's first answer still sees v3. Use Vault to find, inspect, compare and download revisions or copy one into another session or branch. Check the destination revision before replacing a file.

Deleting a conversation first checkpoints all working trees. Persistence errors stop deletion. Removing the chat and working copies leaves history available for reuse. Only explicit Vault deletion removes an artifact's history and breaks its historical links. Live copies can be captured again.

Shared tools have independent script and manifest history. A turn uses a private copy of its selected versions. Publishing a new version or rolling back affects future turns.

Content hashes deduplicate equal bytes. History grows indefinitely and may contain credentials, private uploads and intermediate output. Protect the entire local directory and backups. Shell commands run with the user's privileges and can reach outside a working tree. Branches isolate ordinary relative file operations, not hostile code.

## Using Vault

Open **Vault** above the chat list. Filter by path or chat ID, expand an artifact and choose a dated revision. Preview media or the first 64 KiB of a file, download the entire file, or compare two revisions side by side. The hash comparison covers the entire content. A revision's scope identifies the chat and optional branch where the edit occurred.

For reuse, create the destination chat first. Select that chat or branch, edit the destination path if needed, and choose **Restore or copy**. A replacement needs confirmation. If the destination changed, reopen Vault to inspect the new version before retrying. Copies into a new chat start their own history. Restoring an older version over a file retains the intervening revisions.

In **Tools**, select a previously captured collection as a draft to review its scripts and manifest. **Activate collection** publishes that collection together, including removals. This rolls back all shared tools to the chosen point. Draft selection lets you review an existing version. Saving a tool in chat publishes a new collection automatically.

## Coverage

The web server versions regular files under session and branch workspaces, including uploads. Identity follows edits at a path. Renaming a file or recreating it after a recorded removal generally starts a new history. Snapshots preserve relative paths and executable status, without empty directories, ACLs or timestamps. Local file links in completed replies use the associated snapshot. Explicit history deletion also removes references from those snapshots.

One-shot CLI prompts share the versioned tool registry but have no session or chat snapshots. Neither mode archives scratch files. Files created and removed within a single shell invocation may never reach a checkpoint.
