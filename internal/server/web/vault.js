function fileSource(id, snapshot) {
  return snapshot ? {id, snapshot} : id;
}
function fileBase(source) {
  if (source?.snapshot) return "/api/vault/snapshots/" + encodeURIComponent(source.snapshot);
  return source ? "/api/sessions/" + encodeURIComponent(source) : "";
}

function setupVault(api, sessions, current, followUps, attach) {
  const byId = id => document.getElementById(id);
  const dialog = byId("vault"), list = byId("vault-list"), detail = byId("vault-detail");
  const search = byId("vault-search"), filter = byId("vault-filter"), status = byId("vault-status");
  const root = "/api/vault";
  const date = value => new Date(value).toLocaleString(undefined, {dateStyle:"medium", timeStyle:"short"});
  const base = path => path.split("/").pop();
  const displayPath = path => path.startsWith("uploads/") ? base(path) : path;
  const url = rev => root + "/revisions/" + rev.ID;
  const chatName = scope => {
    const [id, branch] = scope.split("/");
    return (sessions().find(s => s.id === id)?.title || "Former chat") + (branch ? " · Follow-up" : "");
  };
  let data, mode, scope, selected, request = 0;

  function el(tag, text, cls) {
    const node = document.createElement(tag);
    if (text != null) node.textContent = text;
    if (cls) node.className = cls;
    return node;
  }
  function action(label, fn, cls) {
    const b = el("button", label, cls);
    b.type = "button";
    b.onclick = async () => {
      b.disabled = true;
      status.textContent = "";
      try { await fn(); } catch (e) { status.textContent = e.message; }
      finally { b.disabled = false; }
    };
    return b;
  }
  function bar(...buttons) {
    const node = el("div", null, "vault-actions");
    node.append(...buttons);
    return node;
  }
  async function post(path, body) {
    return (await api(root + path, {method:"POST", headers:{"Content-Type":"application/json"},
      body:JSON.stringify(body)})).json();
  }
  function open(view, key, message = "") {
    mode = view;
    scope = current() + (followUps.branch() ? "/" + followUps.branch() : "");
    const files = view === "Files", vault = view === "Vault";
    byId("vault-title").textContent = view;
    byId("vault-hint").textContent = files ? chatName(scope) + " · Save finished files to Vault to keep them separately." :
      vault ? "Saved deliverables. Restoring a version changes only the copy in Vault." :
      "Shared scripts available to future turns in every chat.";
    search.placeholder = view === "Tools" ? "Search tools, descriptions or tags" : vault ? "Search titles, descriptions or filenames" : "Search filenames";
    search.value = "";
    filter.hidden = vault;
    if (view === "Tools") filter.replaceChildren(new Option("Current tools", "current"), new Option("Removed tools", "removed"));
    else filter.replaceChildren(new Option("Current files", "current"), new Option("File history", "history"),
      new Option("All chat history", "all"));
    if (!dialog.open) dialog.showModal();
    search.focus();
    return refresh(key, message);
  }
  async function refresh(key, message = "") {
    const ticket = ++request;
    data = null;
    selected = key;
    list.replaceChildren();
    detail.replaceChildren();
    status.textContent = "Loading…";
    try {
      if (mode === "Files" && scope) {
        try { await post("/scan", {scope}); }
        catch (e) { message = "Showing the last saved files. " + e.message; }
      }
      const next = await (await api(mode === "Tools" ? root + "/tools" : root)).json();
      if (ticket !== request) return;
      data = next;
      status.textContent = message;
      render();
    } catch (e) { if (ticket === request) status.textContent = e.message; }
  }

  function download(rev) {
    const link = el("a", "Download");
    link.href = url(rev) + "/files";
    link.download = "";
    return link;
  }
  function preview(rev) {
    const box = el("section", null, "vault-preview");
    box.append(el("small", displayPath(rev.Path) + " · " + rev.Size.toLocaleString() + " bytes"));
    const ext = rev.Path.split(".").pop().toLowerCase();
    const tag = /^(png|jpg|jpeg|webp|avif|gif|svg)$/.test(ext) ? "img" :
      /^(mp4|m4v|webm|ogv)$/.test(ext) ? "video" : /^(mp3|wav|m4a|ogg|flac)$/.test(ext) ? "audio" : "";
    if (documentViewer.supports(rev.Path)) {
      box.append(action("Preview", () => documentViewer.open(base(rev.Path), url(rev) + "/files", true)));
    } else if (tag) {
      const media = el(tag);
      media.controls = true;
      media.alt = base(rev.Path);
      if (tag === "img") enableImagePreview(media);
      media.src = url(rev) + "/media";
      box.append(media);
    } else if (rev.Size) {
      const pre = el("pre", "Loading preview…");
      box.append(pre);
      api(url(rev) + "/files", {headers:{Range:"bytes=0-65535"}}).then(async response => {
        const text = await response.text();
        pre.textContent = text.includes("\0") ? "Download this file to view it." :
          text + (rev.Size > 65536 ? "\n… (first 64 KiB)" : "");
      }).catch(e => { pre.textContent = e.message; });
    } else box.append(el("p", "Empty file"));
    return box;
  }

  function form(heading, fields, submit, save, cancel) {
    const editor = el("form");
    editor.append(el("h3", heading));
    for (const [name, label, value, limit] of fields) {
      const wrap = el("label", label);
      const input = value instanceof HTMLElement ? value : el(limit > 160 ? "textarea" : "input");
      input.name = name;
      input.required = true;
      if (limit) {
        input.maxLength = limit;
        input.value = value;
      }
      wrap.append(input);
      editor.append(wrap);
    }
    const button = el("button", submit, "primary");
    editor.append(bar(button, action("Cancel", cancel)));
    editor.onsubmit = async event => {
      event.preventDefault();
      button.disabled = true;
      try { await save(Object.fromEntries(new FormData(editor))); }
      catch (e) { status.textContent = e.message; }
      finally { button.disabled = false; }
    };
    detail.replaceChildren(editor);
    detail.scrollTop = 0;
    editor.elements[0].focus();
  }
  function detailsForm(rev, item, cancel) {
    form(item ? "Edit details" : "Save " + base(rev.Path) + " to Vault", [
      ["title", "Title", item?.Title || "", 160],
      ["description", "Description · What is this file for?", item?.Description || "", 2000]
    ], item ? "Save changes" : "Save to Vault", async fields => {
      const result = await post(item ? "/artifacts/" + item.ID + "/details" : "/artifacts",
        {...fields, revision:rev.ID, expected:item?.Token, scope:!item && filter.value === "current" ? scope : undefined});
      if (!item) globalThis.qworkActivity?.("save", rev);
      await open("Vault", result.ID, item ? "Details updated." : "Saved to Vault.");
    }, cancel);
  }
  function saveVersion(rev, cancel, existing) {
    const target = el("select");
    target.add(new Option("Choose a saved artifact", ""));
    for (const a of Object.values(data.Artifacts)) {
      target.add(new Option(a.Title + " · " + base(data.Revisions[a.Current].Path), a.ID));
    }
    const fields = [["change", "What changed?", "", 500]];
    if (!existing) fields.unshift(["artifact", "Artifact", target]);
    const heading = existing ? "New version of " + existing.Title : "Save " + base(rev.Path) + " as a new version";
    form(heading, fields, "Save version", async ({artifact, change}) => {
      const a = existing || data.Artifacts[artifact];
      await post("/artifacts/" + a.ID + "/versions", {expected:a.Token, revision:rev.ID, change});
      globalThis.qworkActivity?.("version", rev);
      await open("Vault", a.ID, "New version saved.");
    }, cancel);
    if (existing) detail.append(preview(rev));
  }
  function useInChat(rev, cancel) {
    const target = el("select");
    target.add(new Option("New chat", "new"));
    for (const chat of sessions()) {
      const active = chat.id === current();
      target.add(new Option((active ? "Current chat · " : "") + chat.title, chat.id, false, active));
    }
    form("Attach a copy of " + base(rev.Path), [["chat", "Chat", target]], "Add to draft", async ({chat}) => {
      const ticket = request;
      const blob = await (await api(url(rev) + "/files")).blob();
      if (!dialog.open || ticket !== request || !target.isConnected) return;
      await attach(new File([blob], base(rev.Path)), chat === "new" ? null : chat);
      dialog.close();
      byId("input").focus();
    }, cancel);
    detail.append(el("p", "You can review the attachment before sending. Changes in the chat stay separate from Vault."));
  }

  function showArtifact(a, revision = a.Current) {
    detail.scrollTop = 0;
    const rev = data.Revisions[revision], index = a.Versions.findIndex(v => v.Revision === revision);
    const back = () => showArtifact(a, revision);
    const path = "/artifacts/" + a.ID;
    const controls = bar(action("Use in chat", () => useInChat(rev, back), revision === a.Current ? "primary" : ""), download(rev),
      action("Edit details", () => detailsForm(rev, a, back)));
    const history = el("div");
    const comparison = el("div");
    detail.replaceChildren(el("h3", a.Title), el("p", a.Description, "vault-description"),
      el("small", "Version " + (index + 1) + (revision === a.Current ? " · Current" : "") +
        " · From " + chatName(a.Versions[index].Source)), controls, preview(rev), comparison,
      el("h4", "Version history"), history);
    const pending = data.Revisions[data.PendingVersions?.[a.ID]];
    if (pending && revision === a.Current) {
      const notice = bar(el("span", "A newer copy is in the original chat."),
        action("Save as version " + (a.Versions.length + 1), () => saveVersion(pending, back, a)));
      notice.classList.add("vault-pending");
      controls.before(notice);
    }
    if (revision !== a.Current) controls.prepend(action("Restore this version", async () => {
      if (!confirm("Make version " + (index + 1) + " current in Vault? All versions and chat files will be kept.")) return;
      await post(path + "/restore", {expected:a.Token, revision});
      globalThis.qworkActivity?.("restore", revision);
      await refresh(a.ID, "Restored version " + (index + 1) + " in Vault.");
    }, "primary"));
    versionHistory(history, comparison, a.Versions.map(v => ({
      Revision:data.Revisions[v.Revision], Change:v.Change
    })), index, a.Versions.findIndex(v => v.Revision === a.Current), i => showArtifact(a, a.Versions[i].Revision));
    detail.append(action("Delete artifact", async () => {
      if (!confirm("Delete “" + a.Title + "” and all its saved versions? Chat files and checkpoints will remain.")) return;
      await api(root + path + "?expected=" + encodeURIComponent(a.Token), {method:"DELETE"});
      await refresh(null, "Artifact deleted.");
    }, "danger"));
  }

  function showFile(rev) {
    detail.scrollTop = 0;
    const back = () => showFile(rev);
    const controls = bar(action("Save to Vault", () => detailsForm(rev, null, back), "primary"));
    if (Object.keys(data.Artifacts).length) controls.append(action("Save as new version", () => saveVersion(rev, back)));
    controls.append(download(rev), action("Use in chat", () => useInChat(rev, back)));
    detail.replaceChildren(el("h3", base(rev.Path)), el("small", chatName(rev.Scope) + " · " + date(rev.Created)), controls, preview(rev));
    if (filter.value !== "current") {
      const expected = data.Snapshots[data.Heads[scope]]?.Files[rev.Path] || "";
      if (expected !== rev.ID) detail.append(action("Copy into current chat files", async () => {
        if (expected && !confirm("Replace " + displayPath(rev.Path) + " in " + chatName(scope) + "?")) return;
        await post("/restore", {scope, revision:rev.ID, path:rev.Path, expected});
        globalThis.qworkActivity?.("restore", rev.ID);
        await open("Files", null, "Copied to chat files.");
      }));
      detail.append(action("Delete file history", async () => {
        if (!confirm("Delete all checkpoints of " + displayPath(rev.Path) + " across branches? Old reply links will break. Saved Vault items and working files remain.")) return;
        await api(root + "/history/" + rev.Artifact, {method:"DELETE"});
        await refresh(null, "File history deleted.");
      }, "danger"));
    }
  }

  function versionHistory(history, comparison, versions, index, current, show) {
    const label = i => "Version " + (i + 1);
    if (versions.length > 1) {
      const other = el("select");
      other.ariaLabel = "Compare with";
      const parent = versions.findIndex(v => v.Revision.ID === versions[index].Revision.Parent);
      const preferred = current >= 0 && current !== index ? current : parent >= 0 ? parent : index - 1;
      versions.forEach((v, i) => {
        if (i !== index) other.add(new Option(label(i), i, false, i === preferred));
      });
      comparison.append(bar(action("Compare with", () => {
        const left = Number(other.value);
        const pair = el("div", null, "vault-pair");
        for (const i of [left, index]) {
          const side = el("div");
          side.append(el("strong", label(i)));
          if (versions[i].Metadata) side.append(toolDetails(versions[i]));
          side.append(preview(versions[i].Revision));
          pair.append(side);
        }
        const same = versions[left].Revision.Hash === versions[index].Revision.Hash;
        comparison.replaceChildren(el("p", same ? "Identical file content" : "Content differs"), pair,
          action("Close comparison", () => show(index)));
      }), other));
    }
    for (let i = versions.length - 1; i >= 0; i--) {
      const v = versions[i];
      const row = action("", () => show(i), "vault-row");
      row.setAttribute("aria-pressed", String(i === index));
      row.append(el("strong", label(i) + (i === current ? " · Current" : "")));
      const description = v.Metadata ? v.Metadata.description : v.Change;
      if (description) row.append(el("span", description));
      row.append(el("small", date(v.Created || v.Revision.Created)));
      history.append(row);
    }
  }

  function toolDetails(version) {
    const m = version.Metadata;
    return el("p", [m.description, m.usage, m.tags?.join(" · "), version.Revision.Executable && "Executable"]
      .filter(Boolean).join("\n"), "vault-description");
  }

  function showTool(path, tool, index = (tool.Current || tool.Versions.length) - 1) {
    detail.scrollTop = 0;
    const version = tool.Versions[index], current = tool.Current - 1;
    const controls = bar(download(version.Revision));
    if (index !== current) controls.prepend(action("Restore this version", async () => {
      if (!confirm("Use version " + (index + 1) + " of " + path + " in future turns? Other tools will stay unchanged.")) return;
      await post("/tools", {path, snapshot:version.Snapshot, expected:data.Head});
      globalThis.qworkActivity?.("restore_tool", [path, version.Snapshot]);
      filter.value = "current";
      search.value = "";
      await refresh(path, "Restored version " + (index + 1) + " of " + path + ".");
    }, "primary"));
    const comparison = el("div"), history = el("div");
    detail.replaceChildren(el("h3", path), toolDetails(version),
      el("small", "Version " + (index + 1) + (current < 0 ? " · Removed" : index === current ? " · Current" : "") +
        " · " + date(version.Created)), controls, preview(version.Revision), comparison, el("h4", "Version history"), history);
    versionHistory(history, comparison, tool.Versions, index, current, i => showTool(path, tool, i));
  }

  function render() {
    if (!data) return;
    list.replaceChildren();
    detail.replaceChildren();
    const matches = text => text.toLowerCase().includes(search.value.trim().toLowerCase());
    const rows = [];
    if (mode === "Vault") {
      for (const a of Object.values(data.Artifacts)) {
        const path = data.Revisions[a.Current].Path;
        if (matches([a.Title,a.Description,path,...a.Versions.map(v => v.Change)].join(" ")))
          rows.push({id:a.ID, title:a.Title, description:a.Description, meta:base(path), time:a.Updated, show:() => showArtifact(a)});
      }
    } else if (mode === "Files") {
      const files = filter.value === "current" ?
        Object.values(data.Snapshots[data.Heads[scope]]?.Files || {}).map(id => data.Revisions[id]) :
        Object.values(data.Revisions).filter(r => r.Scope !== "vault" && r.Scope !== "tools" &&
          (filter.value === "all" || r.Scope === scope));
      for (const r of files) {
        if (matches(r.Path + " " + chatName(r.Scope))) rows.push({id:r.ID, title:base(r.Path),
          description:r.Path.startsWith("uploads/") ? "Uploaded file" : r.Path.includes("/") ? r.Path : "", meta:chatName(r.Scope), time:r.Created, show:() => showFile(r)});
      }
    } else {
      for (const [path, tool] of Object.entries(data.Tools)) {
        if ((filter.value === "removed") !== (tool.Current === 0)) continue;
        const number = tool.Current || tool.Versions.length;
        const version = tool.Versions[number - 1], m = version.Metadata;
        if (matches([path, m.description, m.usage, ...(m.tags || [])].join(" "))) {
          rows.push({id:path, title:path, description:m.description, meta:"Version " + number,
            time:version.Created, show:() => showTool(path, tool)});
        }
      }
    }
    rows.sort((a,b) => Date.parse(b.time) - Date.parse(a.time));
    if (!rows.length && mode === "Tools") {
      list.append(el("p", search.value ? "No matches." : filter.value === "removed" ? "No removed tools." : "No shared tools yet."));
      detail.append(el("h3", "Shared tools"), el("p", search.value ? "Try a different search." :
        "Ask the assistant to save a reusable script. Each tool keeps its own version history."));
      return;
    }
    if (!rows.length) {
      list.append(el("p", search.value ? "No matches." : mode === "Vault" ? "No saved artifacts yet." : "No files yet."));
      detail.append(el("h3", mode === "Vault" ? "Keep a finished file" : "Find a file"),
        el("p", search.value ? "Try a different search." : mode === "Vault" ?
          "Open Files in a chat, select a file and choose Save to Vault. Give it a title and a description so you can find it later." :
          "Upload a file or ask the assistant to create one. You can also browse file history."));
      return;
    }
    if (!rows.some(row => row.id === selected)) selected = rows[0].id;
    for (const row of rows) {
      const button = action("", () => {
        selected = row.id;
        for (const b of list.children) b.setAttribute("aria-pressed", String(b === button));
        row.show();
        detail.scrollTop = 0;
      }, "vault-row");
      button.append(el("strong", row.title));
      if (row.description) button.append(el("span", row.description));
      button.append(el("small", row.meta + " · " + date(row.time)));
      button.setAttribute("aria-pressed", String(row.id === selected));
      list.append(button);
      if (row.id === selected) row.show();
    }
  }
  byId("btn-vault").onclick = () => open("Vault");
  byId("btn-tools").onclick = () => open("Tools");
  byId("btn-files").onclick = () => open("Files");
  byId("vault-close").onclick = () => dialog.close();
  dialog.onclose = () => { request++; detail.replaceChildren(); };
  filter.onchange = search.oninput = render;
}
