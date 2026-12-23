function modelLevels(provider, model, catalog) {
  if (provider.type !== "chatgpt") return provider.thinking_levels;
  const levels = catalog?.efforts?.[model];
  return Array.isArray(levels) ? ["", ...levels] : [""];
}

function fillThinkingLevels(select, levels, choice) {
  select.replaceChildren(...levels.map(level => new Option(level ? level[0].toUpperCase() + level.slice(1) : "Default", level)));
  select.value = levels.includes(choice) ? choice : "";
  select.disabled = levels.length < 2;
}

function providerLabel(p) {
  const labels = new Map([["chatgpt", "ChatGPT"], ["openai", "OpenAI"], ["ollama", "Ollama"], ["echo", "Echo"], ["opencode-go", "OpenCode Go"]]);
  return p.display_name || labels.get(p.name) || p.name;
}

// Two views in one dialog: a scannable list of connections, then one grouped
// form (Connection / Authentication / Model) with inline validation. Saving
// returns to the list with a persistent confirmation and the option to use
// the provider right away, so the add/edit loop always ends somewhere useful.
async function manageProviders(api, changed) {
  const el = id => document.getElementById("pm-" + id);
  const dialog = document.getElementById("provider-manager");
  const form = el("form"), listView = el("list-view"), list = el("list"), scroll = el("scroll");
  const footer = el("form-footer"), type = el("type"), auth = el("auth"), credential = el("credential");
  const banner = el("banner"), bannerText = el("banner-text"), bannerAction = el("banner-action");
  const fields = {name: el("name"), id: el("id"), url: el("url"), model: el("model"), level: el("level")};
  const headers = {"X-Qwork-Approval": "1", "Content-Type": "application/json"};
  const request = async (path, method = "GET", data, signal) =>
    (await api("/api/" + path, {method, headers, body: JSON.stringify(data), signal})).json();

  const authLabels = {
    chatgpt: "ChatGPT sign-in", default: "Backend default key", file: "API key file", env: "Environment variable",
    key: "API key", none: "No API key", keep: "Current authentication",
  };
  const defaultAuthHint = t => ({
    openai: "Uses OPENAI_API_KEY from QWork's environment — nothing is stored in qwork.toml.",
    "opencode-go": "Uses OPENCODE_API_KEY or QWORK_API_KEY from QWork's environment.",
    ollama: "Uses OLLAMA_API_KEY if set; otherwise no key is sent.",
  })[t] || "";

  let types = [], entries = [], activeID = "", catalog = null;
  let editing = null, busy = false, idTouched = false, snapshot = "", origURL = "";
  let prevType = null, tested = false, testSnapshot = "", testGoodMessage = "";
  let bannerCallback = null, testAbort = null;

  const kind = () => types.find(t => t.type === type.value);
  const byID = id => entries.find(p => p.id === id);
  const displayOf = p => p.name || (p.id === p.type ? types.find(t => t.type === p.type)?.label : null) || p.id;
  const labelOf = p => displayOf(p) === p.id ? p.id : `${displayOf(p)} (${p.id})`;

  // --- Banner: the one place for working / success / error / warning. ---

  function showBanner(message, mode = "status", actionLabel = "", action = null) {
    banner.hidden = false;
    banner.dataset.mode = mode;
    bannerText.setAttribute("role", mode === "error" ? "alert" : "status");
    bannerText.textContent = message;
    bannerCallback = action;
    bannerAction.hidden = !actionLabel;
    bannerAction.textContent = actionLabel;
    el("banner-close").hidden = mode === "working";
  }

  function clearBanner() {
    banner.hidden = true;
    bannerText.textContent = "";
    bannerCallback = null;
    bannerAction.hidden = true;
  }

  bannerAction.onclick = () => {
    const action = bannerCallback;
    clearBanner();
    if (action) action();
  };
  el("banner-close").onclick = clearBanner;

  async function run(action, retryLabel = "", retry = null) {
    if (busy) return;
    cancelTest();
    busy = true;
    dialog.setAttribute("aria-busy", "true");
    showBanner("Working…", "working");
    form.inert = listView.inert = footer.inert = true;
    try {
      await action();
    } catch (error) {
      showBanner(error.message, "error", retryLabel, retry);
    } finally {
      form.inert = listView.inert = footer.inert = busy = false;
      dialog.removeAttribute("aria-busy");
      if (banner.dataset.mode === "working") clearBanner();
    }
  }

  function button(label, onclick, className = "") {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = label;
    if (className) b.className = className;
    b.onclick = onclick;
    return b;
  }

  // --- Data ---

  async function loadData() {
    const [listData, cfg] = await Promise.all([request("providers"), request("config")]);
    entries = listData;
    activeID = cfg.provider;
  }

  async function loadAll() {
    types = await request("provider-types");
    type.replaceChildren(...types.map(t => new Option(t.label, t.type)));
    await loadData();
    showListView();
  }

  // --- List view ---

  function fillActions(p, container) {
    container.replaceChildren();
    if (p.id !== activeID) {
      const use = button("Use", () => useProvider(p));
      use.setAttribute("aria-label", "Use " + labelOf(p));
      container.append(use);
    }
    const edit = button("Edit", () => editProvider(p), "pm-edit");
    edit.setAttribute("aria-label", "Edit " + labelOf(p));
    container.append(edit);
    if (entries.length > 1 || p.id !== "echo") {
      container.append(button("Delete", () => confirmDelete(p, container), "pm-delete"));
    }
  }

  function confirmDelete(p, container) {
    container.replaceChildren();
    const text = document.createElement("span");
    text.className = "pm-confirm-text";
    text.textContent = `Delete ${labelOf(p)}? ` +
      (p.id === activeID ? "It is in use — the default provider will take over." : "This cannot be undone.");
    const yes = button("Delete", () =>
      run(async () => {
        await request("providers/" + encodeURIComponent(p.id), "DELETE");
        await changed();
        await loadData();
        showListView({focusId: entries[0]?.id});
        showBanner(`Deleted ${labelOf(p)}.`, "success");
      }), "pm-danger-solid");
    yes.setAttribute("aria-label", "Confirm delete " + labelOf(p));
    const no = button("Cancel", () => fillActions(p, container));
    container.append(text, yes, no);
    yes.focus();
  }

  async function useProvider(p) {
    await run(async () => {
      const cfg = await request("config");
      const entry = cfg.providers.find(x => x.name === p.id);
      await request("config", "PUT", {
        provider: p.id,
        model: entry?.default_model || p.model || "",
        thinking_level: entry?.default_thinking || p.thinking_level || "",
      });
      await changed();
      await loadData();
      showListView({focusId: p.id});
      showBanner(`Now using ${displayOf(p)}${entry ? " · " + entry.default_model : ""}.`, "success");
    });
  }

  function showListView({focusId} = {}) {
    editing = null;
    form.hidden = true;
    footer.hidden = true;
    listView.hidden = false;
    el("title").textContent = "Manage providers";
    el("subtitle").textContent = "Saved to qwork.toml and applied immediately — no restart.";
    el("count").textContent = `${entries.length} provider${entries.length === 1 ? "" : "s"} · Echo works offline`;

    list.replaceChildren(...entries.map(p => {
      const t = types.find(x => x.type === p.type);
      const row = document.createElement("article");
      row.className = "pm-row";
      row.dataset.id = p.id;
      const dot = document.createElement("span");
      dot.className = "pm-dot";
      dot.dataset.type = p.type;
      dot.setAttribute("aria-hidden", "true");

      const main = document.createElement("div");
      main.className = "pm-row-main";
      const titleRow = document.createElement("div");
      titleRow.className = "pm-row-title";
      const strong = document.createElement("strong");
      strong.textContent = displayOf(p);
      titleRow.append(strong);
      if (p.id === activeID) {
        const badge = document.createElement("span");
        badge.className = "pm-badge pm-active";
        badge.textContent = "In use";
        titleRow.append(badge);
      }
      if (p.type === "echo") {
        const badge = document.createElement("span");
        badge.className = "pm-badge";
        badge.textContent = "Offline";
        titleRow.append(badge);
      }
      const meta = document.createElement("small");
      meta.className = "pm-row-meta";
      meta.textContent = [
        t?.label || p.type,
        p.id,
        p.model ? "Model " + p.model : null,
        p.base_url || (t?.base_url ? t.base_url + " (default)" : null),
        authLabels[p.auth] || p.auth,
      ].filter(Boolean).join(" · ");
      main.append(titleRow, meta);

      const actions = document.createElement("div");
      actions.className = "pm-actions";
      fillActions(p, actions);
      row.append(dot, main, actions);
      return row;
    }));

    scroll.scrollTop = 0;
    const target = focusId && list.querySelector(`[data-id="${CSS.escape(focusId)}"] .pm-edit`);
    // run() keeps the views inert until the action settles, so defer past it.
    requestAnimationFrame(() => (target || el("add")).focus());
  }

  // --- Form helpers ---

  function setFieldError(input, errorID, message) {
    const error = el(errorID);
    input.setAttribute("aria-invalid", String(Boolean(message)));
    error.hidden = !message;
    error.textContent = message || "";
    return !message;
  }

  function validateID({announce = true} = {}) {
    if (editing) return setFieldError(fields.id, "id-error", "");
    const v = fields.id.value.trim();
    let message = "";
    if (!v) message = announce ? "Give this provider an ID — it is how qwork.toml and -provider name it." : "";
    else if (!/^[a-z0-9][a-z0-9_-]{0,63}$/.test(v)) message = "Use lowercase letters, digits, underscores or hyphens, starting with a letter or digit (max 64).";
    else if (byID(v)) message = `“${v}” already exists. Pick a different ID.`;
    else {
      const taken = types.find(t => t.type === v);
      if (taken && taken.type !== type.value) message = `“${v}” is the built-in ${taken.label} ID. Use “${v}-work” (or similar) for this connection.`;
    }
    return setFieldError(fields.id, "id-error", message);
  }

  function validateURL() {
    const v = fields.url.value.trim();
    if (!v) return setFieldError(fields.url, "url-error", "");
    let message = "";
    try {
      const u = new URL(v);
      if (!["http:", "https:"].includes(u.protocol) || !u.hostname || u.username || u.password || u.search || u.hash) throw new Error();
    } catch {
      message = "Enter an http(s) URL without credentials, query or fragment — or leave it blank for the default.";
    }
    return setFieldError(fields.url, "url-error", message);
  }

  function validateCredential() {
    const source = {file: "Enter the path of the one-line key file.", env: "Name the environment variable QWork should read.", key: "Paste the API key."}[auth.value];
    if (!source) return setFieldError(credential, "credential-error", "");
    const v = credential.value.trim();
    let message = "";
    if (!v) message = source;
    else if (auth.value === "env" && !/^[A-Za-z_][A-Za-z0-9_]*$/.test(v)) message = "Use a valid variable name, e.g. WORK_API_KEY.";
    else if (v === "-" || /[\r\n\x00]/.test(v)) message = "Enter a credential value or source.";
    return setFieldError(credential, "credential-error", message);
  }

  function validateForm() {
    const results = [validateID(), validateURL(), validateCredential()];
    if (results.every(Boolean)) return true;
    showBanner("Fix the highlighted fields, then try again.", "error");
    const first = [fields.id, fields.url, credential].find(f => f.getAttribute("aria-invalid") === "true");
    first?.scrollIntoView({block: "center"});
    first?.focus();
    return false;
  }

  function suggestsID() {
    if (editing || idTouched) return;
    const slug = fields.name.value.toLowerCase().trim().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 64) || type.value;
    let candidate = slug, n = 2;
    const unusable = id => byID(id) || types.some(t => t.type === id && t.type !== type.value);
    while (unusable(candidate)) candidate = `${slug}-${n++}`;
    fields.id.value = candidate.slice(0, 64);
    setFieldError(fields.id, "id-error", "");
  }

  function connectionSnapshot() {
    return JSON.stringify([type.value, fields.url.value.trim(), auth.value, auth.value === "keep" ? "" : credential.value]);
  }

  function setTestStatus(message, mode = "") {
    const status = el("test-status");
    status.className = "pm-test-status " + mode;
    status.setAttribute("role", mode === "error" ? "alert" : "status");
    status.textContent = message;
  }

  function cancelTest(message = "") {
    if (!testAbort) return;
    const abort = testAbort;
    testAbort = null;
    abort.abort();
    el("test").textContent = "Test connection";
    setTestStatus(message);
  }

  function markTestStale() {
    if (testAbort) cancelTest();
    if (!tested) return;
    if (connectionSnapshot() === testSnapshot) setTestStatus(testGoodMessage, "ok");
    else {
      tested = false;
      setTestStatus("Connection settings changed — test again before saving.", "warn");
    }
  }

  function values() {
    return {
      id: fields.id.value.trim(), name: fields.name.value, type: type.value,
      base_url: fields.url.value, model: fields.model.value, thinking_level: fields.level.value,
      auth: auth.value, credential: credential.value,
    };
  }

  function showCredential() {
    const label = {file: "Key file path", env: "Environment variable", key: "API key"}[auth.value];
    el("credential-row").hidden = !label;
    el("source").textContent = label || "";
    credential.required = Boolean(label);
    credential.type = auth.value === "key" ? "password" : "text";
    credential.placeholder = {file: "~/keys/provider.key or work.key", env: "WORK_API_KEY", key: "Paste the API key"}[auth.value] || "";
    credential.autocomplete = auth.value === "key" ? "new-password" : "off";
    const toggle = el("show-credential");
    toggle.hidden = auth.value !== "key";
    toggle.textContent = credential.type === "password" ? "Show" : "Hide";
    toggle.setAttribute("aria-pressed", String(credential.type === "text"));
    el("auth-hint").textContent = {
      key: "Saved as plain text in qwork.toml — prefer a key file or environment variable.",
      file: "One line of text. Relative paths start beside qwork.toml.",
      env: "QWork must be launched with this variable set.",
      keep: "Reused only while the type and base URL stay the same.",
      none: "Sent without a key. The endpoint must accept unauthenticated requests, and ambient env keys will not be used.",
      default: defaultAuthHint(type.value),
    }[auth.value] || "";
    if (!label) setFieldError(credential, "credential-error", "");
  }

  // "Keep" only works for the endpoint it was saved against; the moment the
  // URL changes, fall back to a fresh choice instead of failing at Save.
  function syncKeep() {
    if (!editing) return;
    const changedURL = fields.url.value.trim() !== origURL;
    const keep = auth.querySelector('option[value="keep"]');
    if (keep) {
      keep.disabled = changedURL;
      keep.textContent = changedURL ? "Keep current authentication (endpoint changed)" : "Keep current authentication";
    }
    if (changedURL && auth.value === "keep") {
      auth.value = "default";
      showCredential();
      showBanner("Base URL changed — the saved credential can't be reused for a new endpoint. Choose authentication again.", "warning");
    }
  }

  el("login").onclick = () => run(async () => {
    // Open during the click, before awaiting the server, so the browser can
    // honor the user gesture even when QWork runs without a desktop.
    let tab = window.open("about:blank", "_blank");
    if (tab) tab.opener = null;
    const controller = new AbortController();
    const cancel = () => controller.abort();
    catalog = null;
    updateLevels("");
    tested = false;
    setTestStatus("");
    el("models").replaceChildren();
    showBanner("Starting ChatGPT sign-in…", "working", "Cancel", cancel);
    try {
      const response = await api("/api/chatgpt/login", {
        method: "POST", headers: {...headers, Accept: "application/x-ndjson"}, signal: controller.signal,
      });
      const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
      let buffer = "";
      while (true) {
        const {value, done} = await reader.read();
        if (done) throw new Error("ChatGPT sign-in ended early. Try again.");
        const lines = (buffer + value).split("\n");
        buffer = lines.pop();
        for (const line of lines) {
          if (!line.trim()) continue;
          const part = JSON.parse(line);
          if (part.error) throw new Error(part.error);
          if (part.signed_in) {
            showBanner("Signed in with ChatGPT. Test the connection to load available models.", "success");
            return;
          }
          const url = new URL(part.authorize_url);
          if (url.origin !== "https://auth.openai.com" || url.pathname !== "/api/accounts/authorize") {
            throw new Error("Unexpected ChatGPT sign-in address.");
          }
          const opened = tab && !tab.closed;
          if (opened) tab.location.replace(url.href);
          tab = null;
          showBanner(opened ? "Finish signing in on the new tab. " : "Continue in a new tab. ", "working", "Cancel", cancel);
          const link = document.createElement("a");
          link.href = url.href;
          link.target = "_blank";
          link.rel = "noopener noreferrer";
          link.textContent = "Open ChatGPT sign-in";
          bannerText.append(link);
        }
      }
    } catch (error) {
      if (controller.signal.aborted) return;
      throw error;
    } finally {
      tab?.close();
      controller.abort();
    }
  }, "Retry", () => el("login").click());

  function updateLevels(value) {
    const t = kind();
    const levels = modelLevels(t, fields.model.value.trim() || t.model, catalog);
    fillThinkingLevels(fields.level, levels, value);
    el("level-row").hidden = t.type !== "chatgpt" && levels.length < 2;
  }
  fields.model.oninput = () => updateLevels(fields.level.value);

  function configure(p) {
    const t = kind();
    const isEcho = t.type === "echo";
    fields.url.placeholder = t.base_url || "";
    el("url-hint").textContent = t.base_url
      ? `Leave blank to use the default: ${t.base_url}`
      : "This provider runs locally — no endpoint is needed.";
    fields.model.placeholder = t.model;
    fields.model.disabled = isEcho;
    const chatGPT = t.type === "chatgpt";
    if (chatGPT) fields.url.value = "";
    el("chatgpt").hidden = !chatGPT;
    el("url-row").hidden = isEcho || chatGPT;
    el("auth-group").hidden = isEcho || chatGPT;
    el("test-row").hidden = isEcho;
    catalog = null;
    el("models").replaceChildren();
    tested = false;
    setTestStatus("");

    auth.replaceChildren();
    if (p) auth.add(new Option("Keep current authentication", "keep"));
    auth.add(new Option("QWork default for this backend", "default"));
    if (!t.key_required) auth.add(new Option("None — no API key", "none"));
    auth.add(new Option("Environment variable", "env"));
    auth.add(new Option("API key file", "file"));
    auth.add(new Option("API key (stored in qwork.toml)", "key"));
    auth.value = p ? "keep" : "default";
    showCredential();

    updateLevels(p?.thinking_level || "");
    if (chatGPT && p) {
      const initial = values();
      request("providers/" + encodeURIComponent(p.id) + "/models?details=1").then(data => {
        if (editing !== p || catalog || testAbort || form.hidden) return;
        catalog = data;
        updateLevels(p.thinking_level);
        if (snapshot === JSON.stringify(initial)) snapshot = JSON.stringify({...initial, thinking_level: fields.level.value});
      }).catch(() => {
        if (editing === p && !catalog && !testAbort) setTestStatus("Test the connection to load thinking levels.", "warn");
      });
    }
    prevType = t;
  }

  function editProvider(p) {
    cancelTest();
    editing = p;
    idTouched = false;
    origURL = p?.base_url || "";
    clearBanner();
    el("discard").hidden = true;
    el("cancel").hidden = false;
    listView.hidden = true;
    form.hidden = false;
    footer.hidden = false;
    el("title").textContent = p ? "Edit provider" : "Add provider";
    el("subtitle").textContent = p
      ? "Changes apply immediately. Replies already running keep the provider they started with."
      : "Test the connection, then save — no restart needed.";
    el("save").textContent = p ? "Save changes" : "Add provider";

    type.value = p?.type || types[0].type;
    type.disabled = !!p;
    fields.id.readOnly = !!p;
    fields.id.value = p?.id || "";
    fields.name.value = p?.name || "";
    fields.url.value = p?.base_url || "";
    fields.model.value = p?.model || "";
    credential.value = "";
    el("id-hint").textContent = p
      ? `Stored as [providers.${p.id}] in qwork.toml. The ID cannot be changed.`
      : "Stable name in qwork.toml and for -provider. Cannot be changed after saving.";
    setFieldError(fields.id, "id-error", "");
    setFieldError(fields.url, "url-error", "");
    configure(p);
    if (!p) type.onchange();
    if (p?.type === "echo") fields.model.value = p.model || "echo";
    snapshot = JSON.stringify(values());
    scroll.scrollTop = 0;
    fields.name.focus();
  }

  // --- Wiring ---

  type.onchange = () => {
    // Keep a custom URL/model: only clear values that were the old type's defaults.
    if (fields.url.value.trim() === (prevType?.base_url || "") ) fields.url.value = "";
    if (fields.model.value.trim() === (prevType?.model || "")) fields.model.value = "";
    if (kind()?.type === "echo") fields.model.value = "echo";
    credential.value = "";
    configure(null);
    suggestsID();
    markTestStale();
  };

  auth.onchange = () => {
    credential.value = "";
    showCredential();
    markTestStale();
  };

  el("show-credential").onclick = () => {
    credential.type = credential.type === "password" ? "text" : "password";
    const show = credential.type === "password";
    el("show-credential").textContent = show ? "Show" : "Hide";
    el("show-credential").setAttribute("aria-pressed", String(!show));
    credential.focus();
  };

  form.addEventListener("input", () => {
    if (banner.dataset.mode === "error") clearBanner();
  });
  fields.name.oninput = suggestsID;
  fields.id.oninput = () => {
    idTouched = fields.id.value.trim() !== "";
    if (fields.id.value) validateID();
    else setFieldError(fields.id, "id-error", "");
    if (testAbort) cancelTest();
  };
  fields.id.onblur = () => validateID();
  fields.url.onblur = validateURL;
  fields.url.oninput = () => {
    if (fields.url.value.trim()) validateURL();
    syncKeep();
    markTestStale();
  };
  credential.oninput = () => {
    if (credential.value) validateCredential();
    markTestStale();
  };
  credential.onblur = validateCredential;

  el("test").onclick = async () => {
    if (testAbort) {
      cancelTest("Connection test cancelled.");
      return;
    }
    if (![validateID(), validateURL(), validateCredential()].every(Boolean)) {
      showBanner("Fix the highlighted fields, then test.", "error");
      [fields.id, fields.url, credential].find(f => f.getAttribute("aria-invalid") === "true")?.focus();
      return;
    }
    if (busy) return;
    const abort = new AbortController();
    testAbort = abort;
    const testButton = el("test");
    testButton.textContent = "Cancel test";
    setTestStatus("Contacting the endpoint to list its models…");
    try {
      const data = await request("providers/test?details=1", "POST", values(), abort.signal);
      if (testAbort !== abort) return;
      catalog = data;
      const models = data.models;
      el("models").replaceChildren(...models.map(id => new Option(id, id)));
      tested = true;
      testSnapshot = connectionSnapshot();
      let message = `Connected — ${models.length} model${models.length === 1 ? "" : "s"} found.`;
      let mode = "ok";
      if (models.length && !fields.model.value.trim()) {
        const pick = models.includes(kind().model) ? kind().model : models[0];
        fields.model.value = pick;
        // Autofill is a suggestion, not an edit — don't dirty the form with it.
        try {
          const saved = JSON.parse(snapshot);
          if (!saved.model) snapshot = JSON.stringify({...saved, model: pick});
        } catch {}
        message += ` Default model set to ${pick}.`;
      } else if (models.length && !models.includes(fields.model.value.trim())) {
        mode = "warn";
        message += ` “${fields.model.value.trim()}” wasn't in the returned list — it may still work if the endpoint allows it.`;
      }
      updateLevels(fields.level.value);
      testGoodMessage = message;
      if (banner.dataset.mode === "error") clearBanner();
      setTestStatus(message, mode);
    } catch (error) {
      if (abort.signal.aborted || testAbort !== abort) return;
      tested = false;
      setTestStatus(error.message, "error");
    } finally {
      if (testAbort === abort) {
        testAbort = null;
        testButton.textContent = "Test connection";
      }
    }
  };

  form.onsubmit = e => {
    e.preventDefault();
    if (busy || !validateForm()) return;
    run(async () => {
      const wasEditing = editing;
      const saved = values();
      await request(wasEditing ? "providers/" + encodeURIComponent(wasEditing.id) : "providers", wasEditing ? "PUT" : "POST", saved);
      credential.value = "";
      await changed();
      await loadData();
      showListView({focusId: saved.id});
      const label = saved.name.trim() || displayOf(byID(saved.id) || {...saved, type: saved.type});
      if (saved.id === activeID) {
        showBanner(`Saved ${label}.`, "success");
      } else {
        showBanner(`Saved ${label}.`, "success", "Use this provider", () => useProvider(byID(saved.id)));
      }
    });
  };

  function isDirty() {
    return !form.hidden && JSON.stringify(values()) !== snapshot;
  }

  function leaveForm() {
    cancelTest();
    credential.value = "";
    el("discard").hidden = true;
    el("cancel").hidden = false;
    showListView({focusId: editing?.id});
  }

  function requestLeave() {
    if (busy) return;
    if (!isDirty()) return leaveForm();
    el("discard").hidden = false;
    el("cancel").hidden = true;
    el("discard-yes").focus();
  }

  el("cancel").onclick = requestLeave;
  el("discard-no").onclick = () => {
    el("discard").hidden = true;
    el("cancel").hidden = false;
    el("cancel").focus();
  };
  el("discard-yes").onclick = leaveForm;
  el("add").onclick = () => editProvider(null);
  el("close").onclick = () => {
    if (busy) return;
    if (!form.hidden && isDirty()) requestLeave();
    else dialog.close();
  };
  dialog.oncancel = e => {
    if (busy) e.preventDefault();
    else if (!form.hidden && isDirty()) {
      e.preventDefault();
      requestLeave();
    }
  };
  dialog.onclose = () => { cancelTest(); credential.value = ""; };

  form.hidden = true;
  footer.hidden = true;
  dialog.showModal();
  const loadWithRetry = () => run(loadAll, "Retry", loadWithRetry);
  await loadWithRetry();
}
