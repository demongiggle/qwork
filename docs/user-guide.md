# User guide

This guide covers everyday qwork Web usage: conversations, previews, documents, settings, and image generation. For setup and credentials see [Configuration](configuration.md); for what the agent may do without asking see [Security](security.md); for files and saved work see [Files, Vault, and Tools](artifact-vault.md).

## Conversations, follow-ups, and Tree map

Click the speech bubble with a plus below an assistant reply — or select text in the reply and click **Ask follow-up** to focus the follow-up on that excerpt — to open a follow-up tab. Type a question and press **Enter** to save the tab above the conversation; **Shift+Enter** adds a line. Continue in that tab, branch again from a reply, or choose **Main chat** to return to your draft.

Each tab uses the conversation context through the selected reply — including prior tool calls and attachments — plus its own follow-ups, and can run the session's tools with the same approval flow as the main chat. Attach files in the popup or tab with the attach button, paste, or drag-and-drop; they are saved in the tab's own workspace copy and shown with the message after reloads. Questions, tool calls, and completed answers survive reloads and restarts.

Choose **Tree map** to review your prompts in **Main chat**, even before you create a follow-up. Read down each lane in conversation order; a follow-up starts one row below the reply it branches from. Questions on the same row may have been asked at different times. Select a question to jump to it. The × hides a tab in this browser; selecting any of its questions reopens it, and you can also use **Reopen…**.

Each new tab gets a writable copy of the selected reply's files. Deleting the main chat removes the conversations and their working copies while preserving Vault history and shared tool versions.

While a task is running, you can also steer it: type an instruction and press **Enter** or click the send arrow. The current model call or running tool finishes first; qwork dismisses pending approval requests, skips the remaining tools in the batch, and sends your update to the next model call. Clear the prompt to show **Stop** again.

## Files and previews

Attach inputs to a chat, let the model use the built-in tools, and download the results from that session. Open **Files** in the chat header to see current-chat files and automatic checkpoints. To keep finished work separate from chats, save it to **Vault** — see [Files, Vault and Tools](artifact-vault.md).

Click a PDF, `.xlsx`, or `.docx` filename in chat, or choose **Preview** in Files or Vault. Drag the divider to resize the viewer or choose **Expand**; small screens open full screen. Previews run locally and are read-only.

Chat uploads and previews have no fixed file size limit, but large documents can exhaust browser memory or available disk space. Excel previews show embedded raster images, merged cells, formatting, and basic bar, line, and pie charts. Saved formula results take priority; for missing results, the local IronCalc engine attempts a calculation. Unsupported formulas, chart types, and layout features may differ from Excel.

On localhost, qwork uses an installed LibreOffice to preview eligible Word files as PDF; download still returns the DOCX. When conversion is unavailable, the built-in browser preview uses approximate pagination. Click **Ask**, then drag over an area of the preview to attach it as a PNG; your draft stays unchanged. Click **Cancel** or press **Escape** to leave selection mode.

## Word documents

**Create a document.** Ask for a Word report, letter, or proposal. The built-in `generate_docx` tool writes editable A4 documents with named headings, bold text, lists, tables, and page breaks locally, without an Office installation. Reusing a filename replaces the entire file.

**Fill a template.** Attach a DOCX and ask qwork to fill in a copy. qwork reads numbered body paragraphs and table cells, then uses `edit_docx` to change their text while keeping the rest of the package. Review the result before sharing. How paragraph numbering, `[cell]` markers, and LibreOffice preview work is described in [Word editing and preview](reference.md#word-editing-and-preview).

## Rich replies

Prompts, replies, and Tree map previews support Markdown and offline LaTeX math with `$...$` for inline math and `$$...$$` for display equations. View Mermaid diagrams, workspace media, and interactive HTML widgets inline. Widgets start automatically when visible.

## Settings

For ChatGPT sign-in or saving API keys, check the [credential store requirements](configuration.md#os-credential-store) first. Linux users may need to [install and unlock a keyring](configuration.md#ubuntu-and-wsl-keyring-setup).

Open **Settings** at the bottom of the sidebar or visit `/#settings`. Under **New chat defaults**, choose the provider, model and thinking level, then select **Save changes**.

Use the model pill or **Ctrl/Cmd+P** in a chat to change its settings. Follow-ups and edited prompts start with the parent’s settings. You can pick a different model before sending the first question or change it later in the follow-up tab. Each tab remembers its own choice across restarts. A running reply keeps its original settings. Switching providers sends the conversation context to the newly selected provider on the next turn.

Image generation starts with the model marked **(Default)** in Settings, as configured in `qwork.toml`. Choose **Off** or a different model and save to remember your choice across restarts. If a saved model becomes unavailable, Settings shows **Off** and explains why. Keys stay on the server.

### Appearance

Open **Settings → Appearance → Theme** to search 554 [Tinted Theming](https://github.com/tinted-theming/schemes) palettes, filter by light or dark, or follow your system appearance. Try Dracula, Nord, Tokyo Night, or Catppuccin Mocha. **Save changes** remembers your choice in this browser; **Cancel** restores the previous theme. The catalog works offline, and the saved theme is a browser-local display preference — it does not change workspace configuration or session data.

## Image generation

Enable the optional `[image_gen]` section and the matching provider block in [`qwork.toml.example`](../qwork.toml.example), set `api_key_path` to a dedicated one-line key file for each image provider, and restart qwork (see [Configuration](configuration.md#image-generation-provider)). The **Image generation enabled** label below the composer means a provider, model name, and key are configured; hover to see the image provider and model. You can use any compatible model ID. The provider checks credentials and model access on the first approved request.

Ask "Draw a tortoiseshell cat" or attach a PNG, JPEG, or WebP (up to 20 MiB) and ask "Change the background to pale blue." You can reuse earlier uploads and generated images in the same conversation. For example, attach a portrait and a room photo, then ask to put the person in that room. On the next turn, attach only a new room photo and ask "Use this room instead." To edit the latest result, ask "Make the light warmer" without attaching anything.

Each edit accepts up to 16 distinct references totaling 32 MiB; individual models may have lower limits. Follow-ups use the history visible in that branch. The web UI displays the saved result with a download link.

By default, qwork shows numbered reference previews and asks before sending the prompt and images. Choose **Deny**, **Allow once**, or **Allow this session**. Session approval covers image generation and edits in this chat and its follow-ups until you delete the chat or restart qwork.

In **Settings → Image generation**, turn off **Ask before generating or editing images** to skip confirmation across the workspace. This preference persists across restarts. Requests can incur charges. Turning confirmation back on clears existing session approvals.

qwork offers 1:1, 3:2, and 2:3 for OpenAI and Gemini. Gemini also offers 16:9, 9:16, 4:3, and 3:4. Individual models may reject some ratios. The selected provider receives at most one submission per turn. A timeout may still incur a charge: qwork never retries or switches providers. Non-streaming chat cannot approve calls. CLI generation requires `-approve-tools` and an interactive terminal.
