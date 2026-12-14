function fileSource(id, snapshot) {
  return snapshot ? {id, snapshot} : id;
}
function fileBase(source) {
  if (source?.snapshot) return "/api/vault/snapshots/" + encodeURIComponent(source.snapshot);
  return source ? "/api/sessions/" + encodeURIComponent(source) : "";
}

function setupVault(api, sessions, current) {
  const byId = id => document.getElementById(id);
  const dialog = byId("vault"), list = byId("vault-list"), status = byId("vault-status");
  const search = byId("vault-search"), type = byId("vault-type");
  const root = "/api/vault";
  let data;
  function el(tag, text) {
    const node = document.createElement(tag);
    if (text != null) node.textContent = text;
    return node;
  }
  function action(label, fn) {
    const button = el("button", label);
    button.onclick = async () => {
      button.disabled = true;
      try { await fn(); } catch (e) { status.textContent = e.message; }
      finally { button.disabled = false; }
    };
    return button;
  }
  async function refresh(message = "") {
    data = await (await api(root)).json();
    render();
    status.textContent = message;
  }
  async function post(path, body, message) {
    await api(root + path, {method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify(body)});
    await refresh(message);
  }
  function preview(rev) {
    const box = el("section");
    box.append(el("small", rev.Path + " · " + rev.Size + " bytes · " + rev.Hash));
    const url = root + "/revisions/" + rev.ID;
    const link = el("a", "Download");
    link.href = url + "/files";
    link.download = "";
    box.append(link);
    const show = action("Preview", async () => {
      const ext = rev.Path.split(".").pop().toLowerCase();
      const tag = /^(png|jpg|jpeg|webp|avif|gif|svg)$/.test(ext) ? "img" :
        /^(mp4|m4v|webm|ogv)$/.test(ext) ? "video" : /^(mp3|wav|m4a|ogg|flac)$/.test(ext) ? "audio" : "";
      if (tag) {
        const media = el(tag);
        media.controls = true;
        media.src = url + "/media";
        show.replaceWith(media);
      } else {
        const response = await api(url + "/files", {headers:{Range:"bytes=0-65535"}});
        show.replaceWith(el("pre", (await response.text()) + (rev.Size > 65536 ? "\n… (64 KiB preview)" : "")));
      }
    });
    box.append(show);
    return box;
  }
  function revision(row, rev, history) {
    const box = preview(rev);
    const other = el("select");
    other.ariaLabel = "Compare revision";
    for (const item of history.filter(item => item !== rev)) {
      other.add(new Option(stamp(item), item.ID, false, item.ID === rev.Parent));
    }
    if (other.length) box.append(other, action("Compare", () => {
      const earlier = data.Revisions[other.value];
      const pair = el("div");
      pair.className = "vault-pair";
      pair.append(preview(earlier), preview(rev));
      box.append(el("p", earlier.Hash === rev.Hash ? "Identical content" : "Content differs"), pair);
      for (const button of pair.querySelectorAll("button")) button.click();
    }));
    const target = el("select");
    target.ariaLabel = "Destination chat or branch";
    for (const chat of sessions()) {
      target.add(new Option(chat.title + " · " + chat.id, chat.id, false, chat.id === current()));
      for (const key of Object.keys(data.Heads).filter(k => k.startsWith(chat.id + "/"))) {
        target.add(new Option(chat.title + " · Branch " + key.split("/")[1], key));
      }
    }
    const name = el("input");
    name.value = rev.Path;
    name.ariaLabel = "Destination path";
    if (target.length) box.append(el("hr"), target, name, action("Restore or copy", async () => {
      const scope = target.value;
      const expected = data.Snapshots[data.Heads[scope]]?.Files[name.value] || "";
      if (expected && !confirm("Replace " + name.value + " in " + scope + "?")) return;
      await post("/restore", {scope, revision:rev.ID, path:name.value, expected}, "Copied into " + scope);
    }));
    else box.append(el("p", "Create a chat to reuse this file."));
    row.append(box);
  }
  function stamp(item) {
    return new Date(item.Created).toLocaleString() + " · " + item.ID.slice(0,8) + " · " + item.Scope;
  }
  function render() {
    if (!data) return;
    list.replaceChildren();
    const query = search.value.toLowerCase();
    const matches = text => text.toLowerCase().includes(query);
    const latest = (a,b) => Date.parse(b.Created) - Date.parse(a.Created);
    const groups = new Map();
    for (const r of Object.values(data.Revisions).sort(latest)) {
      if (r.Scope === "tools") continue;
      if (!groups.has(r.Artifact)) groups.set(r.Artifact, []);
      groups.get(r.Artifact).push(r);
    }
    if (type.value === "Tools") {
      for (const snap of Object.values(data.Snapshots).filter(s => s.Scope === "tools").sort(latest)) {
        if (!matches(Object.keys(snap.Files).join(" ") + " " + snap.ID)) continue;
        const row = el("details"), active = data.Heads.tools;
        row.append(el("summary", (active === snap.ID ? "Active · " : "") + (data.Draft === snap.ID ? "Draft · " : "") + stamp(snap)));
        for (const [label, activate] of [["Select draft",false],["Activate collection",true]]) {
          row.append(action(label, async () => {
            if (activate && !confirm("Replace shared scripts and manifest with this collection for future turns?")) return;
            await post("/tools",{snapshot:snap.ID,expected:active,activate},"Tool selection updated.");
          }));
        }
        for (const key of Object.values(snap.Files)) row.append(preview(data.Revisions[key]));
        list.append(row);
      }
    } else for (const [id, history] of groups) {
      if (!history.some(r => matches(r.Path + " " + r.Scope))) continue;
      const row = el("details");
      row.append(el("summary", history[0].Path + " · " + history.length + " revision(s)"));
      row.ontoggle = () => {
        if (!row.open || row.children.length > 1) return;
        for (const rev of history) {
          const entry = el("details");
          entry.append(el("summary", stamp(rev)));
          entry.ontoggle = () => { if (entry.open && entry.children.length === 1) revision(entry, rev, history); };
          row.append(entry);
        }
        row.append(action("Delete all revisions", async () => {
          if (!confirm("Permanently remove all history of " + history[0].Path + " across branches? Historical links will break. Working copies remain.")) return;
          await api(root + "/artifacts/" + id, {method:"DELETE"});
          await refresh("History deleted.");
        }));
      };
      list.append(row);
    }
    if (!list.children.length) list.append(el("p","No matching files."));
  }
  byId("btn-vault").onclick = async () => {
    dialog.showModal();
    try { await refresh(); } catch(e) { status.textContent = e.message; }
  };
  byId("vault-close").onclick = () => dialog.close();
  type.onchange = search.oninput = render;
}
