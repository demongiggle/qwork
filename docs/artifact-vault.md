# Files, Vault and Tools

**Files** shows what you are working on in the selected chat or follow-up.
**Vault** keeps finished work that you or the assistant explicitly saved.
**Tools** holds shared scripts for future requests.

## Save your first artifact

1. Upload a CSV in a chat or ask the assistant to create one.
2. Open **Files** in the chat header and select the file.
3. Choose **Save to Vault**. Give it a title such as *Monthly revenue* and a
   description such as *Sales by region for May and June, ready for the finance review*.
4. Save it. The sidebar’s **Vault** now shows that title and description.
   Search by either one, by filename or by a change note. **Edit details**
   updates the title and description without changing the file.

The assistant can save a finished result directly. You can also ask it to
save a particular file to Vault. Each artifact needs a title and description,
even if the filename is already clear. Automatic checkpoints stay in Files.

## Revise, compare and restore

Ask the assistant to add July to the original CSV in the same chat. When the
turn finishes successfully, Vault saves the final change as version 2. Multiple
edits in one turn produce one automatic version. A version already saved by the
assistant keeps its change note. Unchanged files and interrupted turns do not
trigger an automatic save.

If a previous edit was missed, open the artifact and choose **Save as version 2**
when offered. Preview the file and describe the change. If the source is
ambiguous, the file has moved or you want to use another file, open **Files**,
choose **Save as new version**, select *Monthly revenue* and enter *Added July sales*.
Restoring an older version pauses automatic saves until you select the latest
version again or save a new version manually.

Select a version in **Vault** to preview it or download it. **Compare with**
shows two previews and checks the complete file contents. Text previews show
up to the first 64 KiB. Downloads contain the entire file.

To return to May and June, select **Version 1** and choose **Restore this
version**. Version 1 becomes current in Vault. Version 2 stays in the list.
You can do this even after deleting the original chat. No chat file changes.

## Use a copy in another conversation

Select a version, choose **Use in chat**, choose an existing or new main chat,
then **Add to draft**. Review the attachment and send your message when ready.
The usual limits of 16 files and 32 MiB total per message apply. Download
larger files directly. To save a later edit, explicitly add another version.

## What happens when I delete something?

- **Delete chat** removes the conversation and working copies. Saved artifacts,
  file checkpoints and shared tool versions remain on disk.
- **Delete artifact** removes that Vault entry and all its saved versions.
  Chat files, reply links and automatic checkpoints remain.
- **Files → File history** shows automatic checkpoints for the current chat or
  follow-up. **All chat history** also includes earlier installations and deleted
  chats. Open any chat to browse it. You can save a checkpoint to Vault or copy
  it into the active chat’s files. Check the destination before replacing a file.
- **Delete file history** removes the selected file’s checkpoints across
  branches and breaks historical links. Saved artifacts remain. A working
  file that still exists can be captured again.

Protect the whole working directory and backups. Local history can grow
indefinitely and contain sensitive files. Equal content shares storage.
Deleting one reference does not guarantee erasure of all copies.

## Follow-ups and shared tools

Each follow-up inherits its own copy of the selected reply’s files. Edits in
one branch leave sibling branches alone. Saved replies keep links to their
original contents. The one-shot CLI has no chat checkpoints.

**Tools** lists the shared scripts available to future turns in every chat.
Select a script to preview, download or compare versions. **Restore this version**
makes that script and its saved metadata current. Other scripts stay unchanged.
Running turns keep their own copies. Choose **Removed tools** to recover a
deleted script.

See the [implementation reference](artifact-vault-implementation.md) for
storage, HTTP routes, recovery and limits.
