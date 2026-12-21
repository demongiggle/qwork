function providerLabel(p) {
  const labels = new Map([["openai", "OpenAI"], ["ollama", "Ollama"], ["echo", "Echo"], ["opencode-go", "OpenCode Go"]]);
  return p.display_name || labels.get(p.name) || p.name;
}

async function manageProviders(api, changed) {
  const el = id => document.getElementById("pm-" + id);
  const dialog = document.getElementById("provider-manager");
  const form = el("form"), list = el("list"), status = el("status");
  const type = el("type"), auth = el("auth"), credential = el("credential");
  const headers = {"X-Qwork-Approval": "1", "Content-Type": "application/json"};
  const request = async (path, method = "GET", data) =>
    (await api("/api/" + path, {method, headers, body: JSON.stringify(data)})).json();
  let types, editing, busy = false;
  const kind = () => types.find(t => t.type === type.value);

  async function run(action) {
    if (busy) return;
    busy = true;
    dialog.setAttribute("aria-busy", "true");
    status.textContent = "Working…";
    status.className = "";
    form.inert = list.inert = true;
    try {
      await action();
    } catch (error) {
      status.className = "error";
      status.textContent = error.message;
    } finally {
      form.inert = list.inert = busy = false;
      dialog.removeAttribute("aria-busy");
    }
  }

  function button(label, onclick) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = label;
    b.onclick = onclick;
    return b;
  }

  async function showList() {
    const entries = await request("providers");
    credential.value = "";
    form.hidden = true;
    list.hidden = false;
    el("title").textContent = "Manage providers";
    list.replaceChildren();
    for (const p of entries) {
      const row = document.createElement("div");
      const title = document.createElement("strong");
      const info = document.createElement("small");
      const t = types.find(t => t.type === p.type);
      title.textContent = p.name || (p.id === t.type ? t.label : p.id);
      info.textContent = [t.label, p.name && p.id, p.base_url || t.base_url].filter(Boolean).join(" · ");
      title.append(info);
      row.append(title, button("Edit", () => edit(p)));
      if (entries.length > 1 || p.id !== "echo") {
        row.append(button("Delete", () => {
          if (!confirm("Delete " + p.id + " from the configuration? If active, the default provider will be selected.")) return;
          run(async () => {
            await request("providers/" + p.id, "DELETE");
            await changed();
            await showList();
          });
        }));
      }
      list.append(row);
    }
    list.append(button("Add provider", () => edit(null)));
    status.textContent = "";
  }

  function showCredential() {
    const label = {file: "Key file path", env: "Environment variable", key: "API key"}[auth.value];
    credential.parentElement.hidden = !label;
    credential.value = "";
    credential.required = Boolean(label);
    credential.type = auth.value === "key" ? "password" : "text";
    el("source").textContent = label || "";
    el("hint").textContent = ({
      key: "This key will be saved as plain text in the configuration file.",
      file: "Relative paths start beside the configuration file.",
      env: "Use a variable available to the QWork process.",
      keep: "To change the endpoint, choose authentication again."
    })[auth.value] || "";
  }

  function configure(p) {
    const t = kind();
    el("url").placeholder = t.base_url;
    el("model").placeholder = t.model;
    el("models").replaceChildren();
    el("url").parentElement.hidden = auth.parentElement.hidden = t.type === "echo";
    auth.replaceChildren();
    if (p) auth.add(new Option("Keep current (" + p.auth + ")", "keep"));
    if (!t.key_required) auth.add(new Option("None", "none"));
    auth.add(new Option("API key file", "file"));
    auth.add(new Option("Environment variable", "env"));
    auth.add(new Option("API key", "key"));
    showCredential();
    el("level").replaceChildren(...t.thinking_levels.map(v => new Option(v || "Default", v)));
    el("level").value = p?.thinking_level || "";
    el("level").parentElement.hidden = t.thinking_levels.length === 1;
    el("test").hidden = t.type === "echo";
  }

  function edit(p) {
    editing = p;
    list.hidden = true;
    form.hidden = false;
    status.textContent = "";
    el("title").textContent = p ? "Edit provider" : "Add provider";
    type.value = p?.type || types[0].type;
    type.disabled = el("id").readOnly = !!p;
    el("id").value = p?.id || "";
    el("name").value = p?.name || "";
    el("url").value = p?.base_url || "";
    el("model").value = p?.model || "";
    configure(p);
    el(p ? "name" : "type").focus();
  }

  function values() {
    return {id: el("id").value, name: el("name").value, type: type.value,
      base_url: el("url").value, model: el("model").value, thinking_level: el("level").value,
      auth: auth.value, credential: credential.value};
  }

  type.onchange = () => {
    el("url").value = el("model").value = "";
    configure(null);
  };
  auth.onchange = showCredential;
  form.oninput = e => {
    status.className = "";
    status.textContent = "";
    if (e.target !== el("model")) el("models").replaceChildren();
  };
  el("test").onclick = () => {
    if (!form.reportValidity()) return;
    run(async () => {
      const models = await request("providers/test", "POST", values());
      el("models").replaceChildren(...models.map(id => new Option(id, id)));
      status.textContent = "Connected. Available models — " + models.length + ".";
      if (models.length && !el("model").value) el("model").value = models.includes(kind().model) ? kind().model : models[0];
    });
  };
  form.onsubmit = e => {
    e.preventDefault();
    run(async () => {
      await request(editing ? "providers/" + editing.id : "providers", editing ? "PUT" : "POST", values());
      credential.value = "";
      await changed();
      await showList();
    });
  };
  el("cancel").onclick = () => run(showList);
  el("close").onclick = () => { if (!busy) dialog.close(); };
  dialog.oncancel = e => { if (busy) e.preventDefault(); };
  dialog.onclose = () => { credential.value = ""; };
  list.replaceChildren();
  form.hidden = true;
  dialog.showModal();
  await run(async () => {
    types = await request("provider-types");
    type.replaceChildren(...types.map(t => new Option(t.label, t.type)));
    await showList();
  });
}
