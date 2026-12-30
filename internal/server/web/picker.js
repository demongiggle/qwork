// Workspace-wide web settings. The server owns the catalog and the saved choice.
function createComposerPicker(api, onConfig, onModelsLoaded) {
  const el = id => document.getElementById(id);
  const dialog = el("selection-picker");
  const search = el("model-search");
  const models = el("model-options");
  const modelPill = el("model-pill");
  const effortPill = el("effort-pill");

  const efforts = {
    "": ["Default", "Use the model’s default reasoning effort."],
    off: ["Off", "Request that the model skip thinking."],
    minimal: ["Minimal", "Request the least reasoning effort."],
    low: ["Low", "Favor a quicker response."],
    medium: ["Medium", "Balance response speed and reasoning effort."],
    high: ["High", "Allow more reasoning before answering."],
    xhigh: ["Extra high", "Request extra reasoning effort."]
  };
  let config;
  let choice;
  let cursor = -1;
  let pending = Promise.resolve();
  let saving = 0;
  let revision = 0;
  let saveError = "";
  let listing;
  let modelAbort = null;

  function cancelModelLoad() {
    if (!modelAbort) return;
    modelAbort.abort();
    modelAbort = null;
  }

  function selected(config) {
    const {provider, model, thinking_level} = config;
    return {provider, model, thinking_level};
  }

  async function refresh() {
    if (saving) return;
    const at = ++revision;
    const latest = await (await api("/api/config")).json();
    if (at !== revision) return;
    config = latest;
    choice = selected(latest);
    render();
    onConfig(config);
  }

  function showError(message) {
    saveError = message;
    el("selection-error").textContent = message;
    if (message || el("composer-status").hasAttribute("data-selection-error")) {
      el("composer-status").textContent = message;
      el("composer-status").toggleAttribute("data-selection-error", Boolean(message));
    }
  }

  function choose(next) {
    const entry = config.providers.find(p => p.name === next.provider);
    if (listing?.provider === next.provider && !listing.loading && !modelLevels(entry, next.model, listing).includes(next.thinking_level)) {
      next.thinking_level = "";
    }
    ++revision;
    ++saving;
    choice = next;
    showError("");
    render();
    // Preserve click order even when two settings are changed in quick succession.
    pending = pending.then(async () => {
      try {
        const before = config;
        config = await (await api("/api/config", {
          method: "PUT", headers: {"Content-Type": "application/json"}, body: JSON.stringify(next)
        })).json();
        globalThis.qworkActivity?.("model", {before, after: config});
        if (choice === next) {
          choice = selected(config);
          render();
          onConfig(config);
        }
      } catch (e) {
        if (choice === next) {
          choice = selected(config);
          render();
          showError("Could not save this choice. Choose again to retry, or use Done to keep the previous selection. " + e.message);
        }
      } finally {
        --saving;
      }
    });
  }

  function renderChoices(container, values, active, label, click) {
    // Reuse buttons for this section so keyboard focus survives selection.
    const children = [...container.children];
    if (children.length !== values.length || children.some((b, i) => b.value !== values[i])) {
      container.replaceChildren(...values.map(value => {
        const button = document.createElement("button");
        button.type = "button";
        button.value = value;
        button.textContent = label(value);
        button.onclick = () => click(value);
        return button;
      }));
    }
    for (const button of container.children) {
      button.textContent = label(button.value);
      button.setAttribute("aria-pressed", String(button.value === active));
    }
  }

  async function loadModels(entry) {
    cancelModelLoad();
    const abort = new AbortController();
    modelAbort = abort;
    const request = {provider: entry.name, ids: [], loading: true, error: ""};
    listing = request;
    renderModels(entry);
    let loaded = false;
    try {
      const data = await (await api("/api/providers/" + encodeURIComponent(entry.name) + "/models?details=1", {signal: abort.signal})).json();
      request.ids = data.models;
      request.efforts = data.efforts;
      loaded = true;
    } catch (e) {
      if (abort.signal.aborted) return;
      request.error = e.message;
    } finally {
      if (modelAbort === abort) modelAbort = null;
      request.loading = false;
      if (listing === request && choice.provider === entry.name) {
        render();
        if (loaded) onModelsLoaded?.(entry.name);
      }
    }
  }

  function renderModels(entry) {
    const catalog = listing?.provider === entry.name ? listing : null;
    const available = new Set([entry.default_model, ...(catalog?.ids || []), choice.model]);
    const recent = config.recents.filter(item => item.provider === entry.name && available.has(item.model)).map(item => item.model);
    const query = search.value.trim().toLowerCase();
    const ids = [...new Set([...recent, ...available])].filter(id => id.toLowerCase().includes(query));
    el("model-load-status").textContent = catalog?.loading ? "Loading models…" : catalog?.error || "";
    el("retry-models").hidden = !catalog?.error;
    const activeModel = models.children[cursor]?.dataset.model;
    models.replaceChildren(...ids.map((id, index) => {
      const row = document.createElement("li");
      row.id = "model-option-" + index;
      row.dataset.model = id;
      row.setAttribute("role", "option");
      row.setAttribute("aria-selected", String(id === choice.model));
      row.textContent = id;
      if (recent.includes(id)) {
        const tag = document.createElement("small");
        tag.textContent = "Recent";
        row.append(tag);
      }
      row.onclick = () => {
        cursor = index;
        choose({...choice, model: id});
        search.focus();
      };
      return row;
    }));
    cursor = ids.indexOf(activeModel);
    if (cursor < 0) cursor = Math.max(0, ids.indexOf(choice.model));
    el("no-models").hidden = ids.length > 0 || Boolean(catalog?.loading || catalog?.error);
    highlight(false);
  }

  function highlight(scroll) {
    const active = models.children[cursor];
    for (const row of models.children) row.classList.toggle("cursor", row === active);
    if (active) {
      search.setAttribute("aria-activedescendant", active.id);
      if (scroll) active.scrollIntoView({block: "nearest"});
    } else {
      search.removeAttribute("aria-activedescendant");
    }
  }

  function render() {
    const entry = config.providers.find(p => p.name === choice.provider);
    el("selection-pills").hidden = false;
    el("pill-provider").textContent = providerLabel(entry);
    el("pill-model").textContent = choice.model;
    modelPill.dataset.provider = entry.type;
    modelPill.title = providerLabel(entry) + " / " + choice.model + " (Ctrl/Cmd+P)";
    const catalog = listing?.provider === entry.name ? listing : null;
    const levels = modelLevels(entry, choice.model, catalog);
    const active = levels.includes(choice.thinking_level) ? choice.thinking_level : "";
    const describe = level => {
      if (!level || (entry.type !== "chatgpt" && Object.hasOwn(efforts, level))) return efforts[level];
      return [level[0].toUpperCase() + level.slice(1), "Reasoning effort supported by " + choice.model + "."];
    };
    const [label, hint] = describe(active);
    effortPill.hidden = entry.type !== "chatgpt" && levels.length < 2;
    effortPill.textContent = label;
    effortPill.setAttribute("aria-label", "Thinking level: " + label);
    effortPill.title = hint;
    renderChoices(el("provider-options"), config.providers.map(p => p.name), entry.name, id => providerLabel(config.providers.find(p => p.name === id)), id => {
      if (id === choice.provider) return;
      const p = config.providers.find(p => p.name === id);
      cancelModelLoad();
      search.value = "";
      cursor = -1;
      choose({provider: id, model: p.default_model, thinking_level: p.default_thinking});
    });
    if ((dialog.open || (entry.type === "chatgpt" && choice.thinking_level)) && entry.type !== "echo" && listing?.provider !== entry.name) {
      loadModels(entry);
    } else {
      renderModels(entry);
    }
    el("effort-section").hidden = effortPill.hidden;
    renderChoices(el("effort-options"), levels, active, v => describe(v)[0],
      level => choose({...choice, thinking_level: level}));
    el("effort-hint").textContent = hint;
  }

  function position() {
    const box = el("composer").getBoundingClientRect();
    dialog.style.setProperty("--picker-left", box.left + "px");
    dialog.style.setProperty("--picker-width", box.width + "px");
    dialog.style.setProperty("--picker-bottom", (innerHeight - box.top + 6) + "px");
    dialog.style.setProperty("--picker-space", Math.max(100, box.top - 16) + "px");
  }

  function open(effort = false) {
    if (!config || dialog.open) return;
    search.value = "";
    cursor = -1;
    position();
    dialog.showModal();
    listing = null;
    render();
    modelPill.setAttribute("aria-expanded", "true");
    effortPill.setAttribute("aria-expanded", "true");
    (effort ? el("effort-options").querySelector('[aria-pressed="true"]') || search : search).focus();
  }

  dialog.addEventListener("close", () => {
    cancelModelLoad();
    modelPill.setAttribute("aria-expanded", "false");
    effortPill.setAttribute("aria-expanded", "false");
    el("input").focus();
  });
  dialog.addEventListener("click", e => {
    if (e.target !== dialog) return;
    const r = dialog.getBoundingClientRect();
    if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) dialog.close();
  });
  window.addEventListener("resize", () => { if (dialog.open) position(); });
  el("retry-models").onclick = () => loadModels(config.providers.find(p => p.name === choice.provider));
  el("manage-providers").onclick = async () => {
    await pending;
    manageProviders(api, async () => {
      cancelModelLoad();
      listing = null;
      search.value = "";
      await refresh();
    });
  };
  modelPill.onclick = () => open();
  effortPill.onclick = () => open(true);
  el("picker-done").onclick = () => {
    if (saveError) showError("");
    dialog.close();
  };
  el("composer").addEventListener("keydown", e => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "p" && config) {
      e.preventDefault();
      if (dialog.open) dialog.close(); else open();
    }
  });
  search.addEventListener("input", () => { cursor = -1; render(); });
  search.addEventListener("keydown", e => {
    if (e.isComposing || !models.children.length) return;
    if (e.key === "Enter") {
      e.preventDefault();
      models.children[cursor]?.click();
    } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      cursor = Math.max(0, Math.min(models.children.length - 1, cursor + (e.key === "ArrowDown" ? 1 : -1)));
      highlight(true);
    }
  });

  return {refresh, async readyToSend() {
    while (saving) await pending;
    if (saveError) { open(); return false; }
    return true;
  }};
}
