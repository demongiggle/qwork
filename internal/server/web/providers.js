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
  if (p.display_name) return p.display_name;
  const label = labels.get(p.type || p.name);
  if (!label) return p.name;
  const suffix = p.name.startsWith(p.type + "-") ? p.name.slice(p.type.length + 1) : "";
  return /^\d+$/.test(suffix) ? label + " " + suffix : label;
}

// Two views in one dialog: a scannable list of connections, then one grouped
// form (Connection / Authentication) with inline validation. Saving
// returns to the list with a persistent confirmation and the option to use
// the provider right away, so the add/edit loop always ends somewhere useful.
async function manageProviders(api, changed, picker = null) {
  const el = id => document.getElementById("pm-" + id);
  const dialog = document.getElementById("provider-manager");
  const form = el("form"), listView = el("list-view"), list = el("list"), scroll = el("scroll");
  const footer = el("form-footer"), type = el("type"), auth = el("auth"), credential = el("credential");
  const banner = el("banner"), bannerText = el("banner-text"), bannerAction = el("banner-action");
  const fields = {name: el("name"), url: el("url")};
  const headers = {"X-Qwork-Approval": "1", "Content-Type": "application/json"};
  const request = async (path, method = "GET", data, signal) =>
    (await api("/api/" + path, {method, headers, body: JSON.stringify(data), signal})).json();

  const authLabels = {
    chatgpt: "ChatGPT sign-in", default: "Backend default key", file: "API key file", store: "OS credential store",
    none: "No API key", keep: "Current authentication",
  };

  let types = [], entries = [], activeID = "";
  let editing = null, busy = false, snapshot = "", origURL = "";
  let prevType = null, chatGPTSignedIn = false;
  let bannerCallback = null;

  const kind = () => types.find(t => t.type === type.value);
  const byID = id => entries.find(p => p.id === id);
  const displayOf = p => providerLabel({display_name: p.name, name: p.id, type: p.type});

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
    busy = true;
    dialog.setAttribute("aria-busy", "true");
    showBanner("Working…", "working");
    form.inert = listView.inert = footer.inert = true;
    try {
      return await action();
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
    const [listData, cfg, chatGPT] = await Promise.all([request("providers"), picker ? picker.current() : request("config"), request("chatgpt/status")]);
    entries = listData;
    activeID = cfg.provider;
    chatGPTSignedIn = Boolean(chatGPT.signed_in);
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
      use.setAttribute("aria-label", "Use " + displayOf(p));
      container.append(use);
    }
    const edit = button("Edit", () => editProvider(p), "pm-edit");
    edit.setAttribute("aria-label", "Edit " + displayOf(p));
    container.append(edit);
    if (entries.length > 1 || p.id !== "echo") {
      container.append(button("Delete", () => confirmDelete(p, container), "pm-delete"));
    }
  }

  function confirmDelete(p, container) {
    container.replaceChildren();
    const text = document.createElement("span");
    text.className = "pm-confirm-text";
    text.textContent = `Delete ${displayOf(p)}? ` +
      (p.id === activeID ? "It is in use — the default provider will take over." : "This cannot be undone.");
    const yes = button("Delete", () =>
      run(async () => {
        const result = await request("providers/" + encodeURIComponent(p.id), "DELETE");
        await changed();
        await loadData();
        showListView({focusId: entries[0]?.id});
        showBanner(result.warning || `Deleted ${displayOf(p)}.`, result.warning ? "warning" : "success");
      }), "pm-danger-solid");
    yes.setAttribute("aria-label", "Confirm delete " + displayOf(p));
    const no = button("Cancel", () => fillActions(p, container));
    container.append(text, yes, no);
    yes.focus();
  }

  async function useProvider(p) {
    await run(async () => {
      const cfg = picker ? picker.current() : await request("config");
      const entry = cfg.providers.find(x => x.name === p.id);
      const next = {
        provider: p.id,
        model: entry?.default_model || p.model || "",
        thinking_level: entry?.default_thinking || p.thinking_level || "",
      };
      if (picker) await picker.use(next);
      else await request("config", "PUT", next);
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
    const source = auth.value === "store" ? "Enter an API key." : auth.value === "file" && "Enter the path of the one-line key file.";
    if (!source) return setFieldError(credential, "credential-error", "");
    const v = credential.value.trim();
    let message = "";
    if (!v) message = source;
    else if (v === "-" || /[\r\n\x00]/.test(v)) message = source;
    return setFieldError(credential, "credential-error", message);
  }

  function validateForm() {
    const results = [validateURL(), validateCredential()];
    if (results.every(Boolean)) return true;
    showBanner("Fix the highlighted fields, then try again.", "error");
    const first = [fields.url, credential].find(f => f.getAttribute("aria-invalid") === "true");
    first?.scrollIntoView({block: "center"});
    first?.focus();
    return false;
  }

  function newProviderID() {
    let id = type.value;
    for (let n = 2; byID(id); n++) id = type.value + "-" + n;
    return id;
  }

  function values() {
    return {
      id: editing?.id ?? newProviderID(), name: fields.name.value, type: type.value,
      base_url: fields.url.value, model: editing?.model ?? (type.value === "echo" ? "echo" : ""),
      thinking_level: editing?.thinking_level ?? "",
      auth: auth.value || "default", credential: credential.value,
    };
  }

  function showCredential() {
    credential.value = "";
    const direct = auth.value === "store";
    credential.type = direct ? "password" : "text";
    credential.autocomplete = direct ? "new-password" : "off";
    const label = direct ? "API key" : auth.value === "file" ? "Key file path" : "";
    el("credential-row").hidden = !label;
    el("source").textContent = label || "";
    credential.required = Boolean(label);
    credential.placeholder = direct ? "Enter API key" : "~/keys/provider.key or work.key";
    el("auth-hint").textContent = {
      store: "Saved in your OS credential store. Only a reference goes into qwork.toml.",
      file: "One line of text. Relative paths start beside qwork.toml.",
      keep: "Reused only while the type and base URL stay the same.",
      none: "Sent without a key. The endpoint must accept unauthenticated requests, and ambient env keys will not be used.",
    }[auth.value] || "";
    setFieldError(credential, "credential-error", "");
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
      auth.selectedIndex = 0;
      showCredential();
      showBanner("Base URL changed — the saved credential can't be reused for a new endpoint. Choose authentication again.", "warning");
    }
  }

  function syncChatGPT() {
    const chatGPT = kind()?.type === "chatgpt";
    el("login").hidden = chatGPTSignedIn;
    el("logout").hidden = !chatGPTSignedIn;
    el("chatgpt-hint").textContent = chatGPTSignedIn
      ? "Signed in with ChatGPT. All ChatGPT connections in this directory share this account."
      : "Connect your ChatGPT plan in the browser on this computer. All ChatGPT connections use this account.";
    if (chatGPT && !editing) {
      el("subtitle").textContent = chatGPTSignedIn
        ? "QWork will check the connection and choose a model. You can change it in the model picker."
        : "After you sign in, QWork will connect and save this provider automatically.";
    }
  }

  el("logout").onclick = () => {
    if (busy) return;
    showBanner("Sign out of all ChatGPT connections in this QWork directory?", "warning", "Sign out", () =>
      run(async () => {
        await request("chatgpt/logout", "POST");
        chatGPTSignedIn = false;
        syncChatGPT();
        await changed();
        showBanner("Signed out of ChatGPT in QWork.", "success");
      }));
  };

  el("login").onclick = async () => {
    if (busy || !validateForm()) return;
    const signedIn = await run(signInWithChatGPT, "Retry", () => el("login").click());
    if (!signedIn) return;
    chatGPTSignedIn = true;
    syncChatGPT();
    if (editing) showBanner("Signed in with ChatGPT.", "success");
    else form.requestSubmit();
  };

  async function signInWithChatGPT() {
    // Open during the click, before awaiting the server, so the browser can
    // honor the user gesture even when QWork runs without a desktop.
    let tab = window.open("about:blank", "_blank");
    if (tab) tab.opener = null;
    const controller = new AbortController();
    const cancel = () => controller.abort();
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
          if (part.signed_in) return !controller.signal.aborted;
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
  }

  function configure(p) {
    const t = kind();
    const isEcho = t.type === "echo";
    fields.url.placeholder = t.base_url || "";
    el("url-hint").textContent = t.base_url
      ? `Leave blank to use the default: ${t.base_url}`
      : "This provider runs locally — no endpoint is needed.";
    const chatGPT = t.type === "chatgpt";
    if (chatGPT) fields.url.value = "";
    if (!p) el("subtitle").textContent = chatGPT && !chatGPTSignedIn
      ? "After you sign in, QWork will connect and save this provider automatically."
      : "QWork will check the connection and choose a model. You can change it in the model picker.";
    el("chatgpt").hidden = !chatGPT;
    syncChatGPT();
    el("url-row").hidden = isEcho || chatGPT;
    el("auth-group").hidden = isEcho || chatGPT;
    auth.replaceChildren();
    if (!isEcho && !chatGPT) {
      if (!t.key_required) auth.add(new Option("No API key", "none"));
      auth.add(new Option("API key (OS credential store)", "store"));
      auth.add(new Option("API key file", "file"));
      if (p) {
        auth.add(new Option("Keep current authentication", "keep"));
        auth.value = "keep";
      }
    }
    showCredential();

    prevType = t;
  }

  function editProvider(p) {
    editing = p;
    origURL = p?.base_url || "";
    clearBanner();
    el("discard").hidden = true;
    el("cancel").hidden = false;
    listView.hidden = true;
    form.hidden = false;
    footer.hidden = false;
    el("title").textContent = p ? "Edit provider" : "Add provider";
    if (p) el("subtitle").textContent = "Changes apply immediately. Replies already running keep the provider they started with.";
    el("save").textContent = p ? "Save changes" : "Add provider";

    type.value = p?.type || types[0].type;
    type.disabled = !!p;
    fields.name.value = p?.name || "";
    fields.url.value = p?.base_url || "";
    setFieldError(fields.url, "url-error", "");
    configure(p);
    snapshot = JSON.stringify(values());
    scroll.scrollTop = 0;
    (p ? fields.name : type).focus();
  }

  // --- Wiring ---

  type.onchange = () => {
    if (fields.url.value.trim() === prevType?.base_url) fields.url.value = "";
    configure(null);
  };

  auth.onchange = showCredential;

  form.addEventListener("input", () => {
    if (banner.dataset.mode === "error") clearBanner();
  });
  fields.url.onblur = validateURL;
  fields.url.oninput = () => {
    if (fields.url.value.trim()) validateURL();
    syncKeep();
  };
  credential.oninput = () => {
    if (credential.value) validateCredential();
  };
  credential.onblur = validateCredential;

  async function connectProvider(provider) {
    const progress = el("connecting");
    const controller = new AbortController();
    const stop = el("stop");
    stop.disabled = false;
    stop.onclick = () => controller.abort();
    progress.oncancel = event => {
      event.preventDefault();
      if (!stop.disabled) controller.abort();
    };
    clearBanner();
    el("connecting-label").textContent = provider.type === "chatgpt" ? "Connecting to ChatGPT…" : "Connecting to provider…";
    progress.showModal();
    try {
      const models = await request("providers/test", "POST", provider, controller.signal);
      if (controller.signal.aborted) return;
      if (!models.length) throw new Error("Connected, but no models were available. Check model access and try again.");
      const preferred = kind().model;
      provider.model = models.includes(preferred) ? preferred : models[0];
      // Once saving starts, cancellation can no longer prevent a write.
      stop.disabled = true;
      await saveProvider(provider);
    } catch (error) {
      if (!controller.signal.aborted) throw error;
    } finally {
      progress.close();
    }
  }

  async function saveProvider(saved) {
    const result = await request(editing ? "providers/" + encodeURIComponent(editing.id) : "providers", editing ? "PUT" : "POST", saved);
    credential.value = "";
    await changed();
    await loadData();
    showListView({focusId: saved.id});
    const label = saved.name.trim() || displayOf(byID(saved.id) || {...saved, type: saved.type});
    if (result.warning) {
      showBanner(result.warning, "warning");
    } else if (saved.id === activeID) {
      showBanner(`Saved ${label}.`, "success");
    } else {
      showBanner(`Saved ${label}.`, "success", "Use this provider", () => useProvider(byID(saved.id)));
    }
  }

  form.onsubmit = async e => {
    e.preventDefault();
    if (busy || !validateForm()) return;
    const saved = values();
    await run(() => {
      if (!editing && saved.type !== "echo") return connectProvider(saved);
      return saveProvider(saved);
    });
    if (!form.hidden && !editing) el("save").focus();
  };

  function isDirty() {
    return !form.hidden && JSON.stringify(values()) !== snapshot;
  }

  function leaveForm() {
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
  dialog.onclose = () => { credential.value = ""; };

  form.hidden = true;
  footer.hidden = true;
  dialog.showModal();
  const loadWithRetry = () => run(loadAll, "Retry", loadWithRetry);
  await loadWithRetry();
}
