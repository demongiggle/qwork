// qwork web client — vanilla JS, no CDN, works offline.
// Talks to the local server only (same origin, localhost).
function setToolDebug(enabled) {
  document.documentElement.classList.toggle("tool-debug", enabled);
  try { localStorage.setItem("qwork.toolDebug", String(enabled)); } catch {}
}

(() => {
  try {
    document.documentElement.classList.toggle("tool-debug", localStorage.getItem("qwork.toolDebug") === "true");
  } catch {}
  const $ = (id) => document.getElementById(id);
  const listEl = $("session-list");
  const msgsEl = $("messages");
  const inputEl = $("input");
  const titleEl = $("chat-title");
  const sendBtn = $("btn-send");
  const cancelBtn = $("btn-cancel");
  const newBtn = $("btn-new");
  const searchEl = $("search");
  const renameBtn = $("btn-rename");
  const rawBtn = $("btn-raw");
  const pinBtn = $("btn-pin");
  let pinPending = false;
  const deleteBtn = $("btn-delete");
  const backendInfo = $("backend-info");

  let sessions = [];
  let sessionListRequest = 0;
  let currentId = null;
  const activeChats = new Map();
  // A timeline jump can leave the reader several turns above a live reply.
  msgsEl.addEventListener("scroll", () => {
    const run = activeChats.get(currentId);
    if (run && msgsEl.clientHeight) {
      run.readingHistory = msgsEl.scrollHeight - msgsEl.scrollTop - msgsEl.clientHeight > 64;
    }
  });
  let shownMessages = [];

  const picker = $("file-picker");
  const attachBtn = $("btn-attach");
  const status = $("composer-status");
  const followUps = createFollowUps(api, { picker: () => selectionPicker, createSVGPreviews, appendTool, renderToolMessage, startToolCard, attachToolApproval, finishToolCard, chip, showSentFiles, onCacheChange() { if ($("cache-report").open) renderCacheReport(); } }, refreshActivity);
  const drafts = new Map();
  let draft = { text: "", files: [] };

  function chip(name, url, remove, title = name, file, disabled = false) {
    const el = document.createElement("div");
    el.className = "file-chip";
    if (url) {
      const img = document.createElement("img");
      img.alt = name;
      enableImagePreview(img);
      img.src = url;
      el.append(img);
    }
    const label = document.createElement("span");
    label.textContent = name;
    label.title = title;
    el.append(label);
    if (file && documentViewer.supports(name)) {
      const preview = document.createElement("button");
      preview.type = "button";
      preview.className = "document-link";
      preview.append(label);
      el.append(preview);
      preview.onclick = () => documentViewer.open(name, file);
    }
    if (remove) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.textContent = "×";
      btn.setAttribute("aria-label", "Remove " + name);
      btn.disabled = disabled;
      btn.onclick = remove;
      el.append(btn);
    }
    return el;
  }

  function updateAction() {
    updateComposerAction(inputEl, sendBtn, cancelBtn, activeChats.get(currentId), draft.creating);
  }

  function renderDraft() {
    if (inputEl.value !== draft.text) inputEl.value = draft.text;
    const active = activeChats.has(currentId);
    updateAction();
    inputEl.readOnly = Boolean(draft.creating || draft.uploading);
    attachBtn.disabled = active || Boolean(draft.creating);
    $("attachment-list").replaceChildren(...draft.files.map(entry => chip(entry.file.name, entry.url, () => {
      draft.files.splice(draft.files.indexOf(entry), 1);
      if (entry.url) URL.revokeObjectURL(entry.url);
      status.textContent = "";
      renderDraft();
      inputEl.focus();
    }, entry.file.name, entry.file, Boolean(draft.creating || draft.uploading))));
  }

  function useDraft(id, carry = false) {
    if (!carry) {
      drafts.set(currentId, draft);
      draft = drafts.get(id) || { text: "", files: [] };
    }
    if (currentId !== id) documentViewer.close();
    currentId = id;
    drafts.set(id, draft);
    for (const [session, chat] of activeChats) chat.steering?.show(session === id);
    status.textContent = draft.uploading ? "Uploading files…" : "";
    renderDraft();
  }

  function showSentFiles(el, paths, sessionId = currentId, local = []) {
    if (!paths?.length) return;
    const base = fileBase(sessionId);
    const list = document.createElement("div");
    list.className = "sent-files";
    for (const [index, path] of paths.entries()) {
      const url = base && /\.(png|jpe?g|gif|webp|avif|svg)$/i.test(path) && path.startsWith("uploads/") ?
        base + "/media/" + path.split("/").map(encodeURIComponent).join("/") : "";
      list.append(chip(path.split("/").pop(), url, null, path, local[index]?.file));
    }
    // Non-image attachments get the same download link as generated files.
    const labelEls = list.querySelectorAll(".file-chip span");
    paths.forEach((path, i) => {
      if (base && path.startsWith("uploads/") && labelEls[i] && !list.children[i].querySelector("img")) {
        const a = document.createElement("a");
        a.href = base + "/files/" + path.split("/").map(encodeURIComponent).join("/");
        a.download = "";
        a.textContent = path.split("/").pop();
        a.title = path;
        documentViewer.bind(a, path);
        labelEls[i].replaceWith(a);
      }
    });
    el.append(list);
  }

  inputEl.oninput = () => {
    draft.text = inputEl.value;
    updateAction();
  };
  inputEl.addEventListener("paste", event => {
    const files = event.clipboardData?.files;
    if (!files?.length) return;
    event.preventDefault();
    attachFiles([...files]);
  });
  attachBtn.onclick = () => picker.click();
  picker.onchange = () => {
    const files = [...picker.files];
    picker.value = "";
    attachFiles(files);
  };

  const main = $("main");
  const canAttach = () => !followUps.active() && !attachBtn.disabled;
  main.addEventListener("dragover", event => {
    if (!event.dataTransfer.types.includes("Files")) return;
    event.preventDefault();
    const allowed = canAttach();
    event.dataTransfer.dropEffect = allowed ? "copy" : "none";
    main.classList.toggle("dragging-files", allowed);
  });
  main.addEventListener("dragleave", event => {
    if (!main.contains(event.relatedTarget)) main.classList.remove("dragging-files");
  });
  main.addEventListener("drop", event => {
    main.classList.remove("dragging-files");
    if (!event.dataTransfer.types.includes("Files")) return;
    event.preventDefault();
    attachFiles([...event.dataTransfer.files], {drop: true});
  });

  function attachFiles(files, origin) {
    if (!canAttach() || !files.length) return;
    if (files.length + draft.files.length > 16) {
      status.textContent = "Choose up to 16 files.";
      return;
    }
    for (const file of files) {
      const url = file.type.startsWith("image/") ? URL.createObjectURL(file) : "";
      draft.files.push({ file, url, origin });
    }
    status.textContent = "";
    renderDraft();
    inputEl.focus();
  }

  window.addEventListener("qwork:ask-about", event => {
    const {file, blob} = event.detail || {};
    if (!file || !blob) return;
    const name = file.replace(/\.[^.]+$/, "") + "-area.png";
    const cropped = new File([blob], name, {type: "image/png"});
    if (followUps.active()) {
      followUps.attachFiles([cropped]);
      return;
    }
    if (!canAttach()) {
      status.textContent = "Wait for the current reply to finish, then select the area again.";
      return;
    }
    attachFiles([cropped], {ask: file});
  });

  function esc(s) {
    return String(s ?? "").replace(/[&<>"']/g, (c) => ({
      "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
    }[c]));
  }


  function fmtTime(iso) {
    try {
      const d = new Date(iso);
      return d.toLocaleString();
    } catch { return ""; }
  }

  async function api(path, opts) {
    const r = await fetch(path, opts);
    if (!r.ok) {
      let msg = r.status + " " + r.statusText;
      try { const j = await r.json(); if (j.error) msg = j.error; } catch {}
      throw new Error(msg);
    }
    return r;
  }

  let version = "";
  let contextReq = 0;
  const contextMeter = $("context-meter");
  renderContextMeter(contextMeter, null);

  async function refreshContext(sessionId = currentId) {
    const req = ++contextReq;
    const url = sessionId ? "/api/context?session=" + encodeURIComponent(sessionId) : "/api/context";
    try {
      const data = await (await api(url)).json();
      if (req === contextReq && sessionId === currentId) {
        renderContextMeter(contextMeter, data);
      }
    } catch {
      if (req === contextReq && sessionId === currentId) {
        renderContextMeter(contextMeter, null);
      }
    }
  }

  const selectionPicker = createComposerPicker(api, (config) => {
    $("image-state").hidden = !config.image_active;
    $("image-state").title = config.image_active || "";
    const current = config.providers.find(p => p.name === config.provider);
    backendInfo.textContent = [providerLabel(current) + "/" + config.model, version].filter(Boolean).join(" · ");
    if (followUps.active()) followUps.refreshContext();
    else refreshContext();
  });

  async function refreshBackend() {
    try {
      const h = await (await api("/api/health")).json();
      version = h.version;
      await selectionPicker.refresh();
    } catch (e) {
      backendInfo.textContent = "offline";
      status.textContent = e.message;
    }
  }

  function filtered() {
    const q = searchEl.value.trim().toLowerCase();
    if (!q) return sessions;
    return sessions.filter((s) => (s.title || "").toLowerCase().includes(q));
  }

  function refreshActivity() {
    const working = followUps.updateActivity(activeChats.keys());
    for (const row of listEl.querySelectorAll(".session-item")) {
      row.setAttribute("aria-busy", String(working.has(row.dataset.id)));
    }
  }

  function renderList() {
    listEl.innerHTML = "";
    for (const s of filtered()) {
      const div = document.createElement("div");
      div.className = "session-item" + (s.id === currentId ? " active" : "");
      div.dataset.id = s.id;
      const d = document.createElement("div");
      d.className = "t";
      d.textContent = s.title || "(untitled)";
      if (s.pinned) {
        const pin = pinBtn.querySelector("svg").cloneNode(true);
        pin.classList.add("session-pin");
        pin.removeAttribute("aria-hidden");
        pin.setAttribute("role", "img");
        pin.setAttribute("aria-label", "Pinned");
        d.prepend(pin);
      }
      const m = document.createElement("div");
      m.className = "m";
      m.textContent = `${s.message_count} messages · ${fmtTime(s.updated_at)}`;
      div.appendChild(d);
      div.appendChild(m);
      div.onclick = () => selectSession(s.id);
      listEl.appendChild(div);
    }
    refreshActivity();
    if (filtered().length === 0) {
      const empty = document.createElement("div");
      empty.className = "m";
      empty.style.padding = "8px";
      empty.textContent = "No chats yet — press the + New chat button to start.";
      listEl.appendChild(empty);
    }
  }

  const TOOL_ICONS = {
    read: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="16" y1="13" x2="8" y2="13"/><line x1="16" y1="17" x2="8" y2="17"/></svg>',
    write: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>',
    install: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M16.5 9.4 7.55 4.24"/><path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/><polyline points="3.27 6.96 12 12.01 20.73 6.96"/><line x1="12" y1="22.08" x2="12" y2="12"/></svg>',
    download: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>',
    search: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="11" cy="11" r="8"/><line x1="21" y1="21" x2="16.65" y2="16.65"/></svg>',
    script: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="16 18 22 12 16 6"/><polyline points="8 6 2 12 8 18"/></svg>',
    build: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z"/></svg>',
    git: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="6" y1="3" x2="6" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/></svg>',
    process: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polygon points="12 2 2 7 12 12 22 7 12 2"/><polyline points="2 17 12 22 22 17"/><polyline points="2 12 12 17 22 12"/></svg>',
    shell: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/></svg>',
    tool: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>',
  };

  function parseToolArgs(raw) {
    if (!raw) return {};
    if (typeof raw === "object") return raw;
    try { const v = JSON.parse(raw); return v && typeof v === "object" ? v : {}; } catch { return {}; }
  }

  function imageReferences(args) {
    if (Array.isArray(args.references)) return args.references.filter(path => typeof path === "string");
    return typeof args.reference === "string" ? [args.reference] : [];
  }

  // Summarize simple shell commands for the card without evaluating them.
  // Keep quoted targets together and omit unrelated pipeline stages.
  function shellTargets(command) {
    const parts = command.replace(/\\\r?\n/g, " ").match(/(?:[^\s"';&|\\]|\\.|"[^"]*"|'[^']*')+|[;&|\n]/g) || [];
    const packages = new Set(), searches = new Set();
    let words = [], directory = "", executable = "", script = false;
    for (const part of [...parts, "\n"]) {
      if (!/^[;&|\n]$/.test(part)) {
        words.push(part.replace(/(["'])(.*?)\1/g, "$2").replace(/\\ /g, " "));
        continue;
      }
      const args = words;
      words = [];
      while (/^(?:sudo|env|\w+=.*)$/.test(args[0])) args.shift();
      if (!args.length) continue;
      if (/^cd$/i.test(args[0]) && args[1]) directory = args[1];
      // Prefer the script runner over setup commands. Keep other arguments out of the card.
      const base = args[0].split(/[\\/]/).pop().replace(/\d*[<>].*$/, "");
      const runner = /^(?:python[0-9.]*|py|node|deno|bun|bash|sh|ruby|perl|Rscript|pwsh|powershell)(?:\.exe)?$/i.test(base);
      if (!executable || /^cd$/i.test(executable) || (runner && !script)) {
        executable = base;
        script = runner;
        if (script && args[1] && !args[1].startsWith("-")) {
          const file = args[1].split(/[\\/]/).pop();
          if (/\.(?:pyw?|[cm]?js|ts|sh|rb|pl|r|ps1)$/i.test(file)) executable += " " + file;
        }
      }
      if (/^(?:.*[\\/])?(?:python[0-9.]*|py)(?:\.exe)?$/i.test(args[0]) && args[1] === "-m") args.splice(0, 2);
      if (!args.length) continue;
      const program = args.shift().split(/[\\/]/).pop().replace(/\.exe$/i, "").toLowerCase();
      if (/^(grep|rg|find|fd|locate|ls|dir|tree|where|which)$/.test(program)) {
        const targets = targetNames(args, false);
        if (directory) targets.unshift(directory);
        searches.add(targets.join(" · ") || "Current directory");
      } else if (/^(pip[0-9.]*|uv|npm|pnpm|yarn|bun|conda|mamba|apt|apt-get|brew|yum|dnf|apk|pacman|cargo|winget|choco|go)$/.test(program)) {
        const verb = args.findIndex(a => /^(install|add|upgrade|i)$/i.test(a) || (program === "go" && a === "get"));
        if (verb < 0) continue;
        const targets = targetNames(args.slice(verb + 1), true);
        packages.add(targets.join(", ") || "Project dependencies");
      }
    }
    return { install: [...packages].join(" · "), search: [...searches].join(" · "), executable, script };
  }

  function targetNames(args, install) {
    const takesValue = install
      ? /^(-i|--index-url|--extra-index-url|--trusted-host|--registry|--proxy|--prefix|--target|-t|--cache-dir|--userconfig|--python|--platform|--root|--source|-c|--channel|-n|--name|--token|--password|--find-links|-f)$/
      : /^(-type|-maxdepth|-mindepth|-size|-mtime|-mmin|--depth|--max-depth|--exclude|--exclude-dir|-A|-B|-C)$/;
    const targets = [];
    for (let i = 0; i < args.length; i++) {
      const arg = args[i];
      if (/^\d*[<>]|^#|^-(exec|execdir|ok|printf|fprintf)$/.test(arg)) break;
      if (takesValue.test(arg)) {
        i++;
        continue;
      }
      const value = arg.replace(install ? /^--(?:requirement|file|id)=|^-r(?=.)/ : /^--(?:glob|iglob|include)=|^-g(?=.)/, "");
      if (!value || value.startsWith("-") || /^(?:\.|\\?[()])$/.test(value)) continue;
      if (value.includes("://")) {
        // Registry URLs can contain credentials and signed query strings.
        try { targets.push(new URL(value).pathname.split("/").filter(Boolean).pop() || "Remote file"); } catch {}
      } else {
        targets.push(value);
      }
    }
    return targets;
  }

  function classifyTool(name, rawArgs) {
    const nm = String(name || "tool").toLowerCase();
    const args = parseToolArgs(rawArgs);
    const fileBase = (p) => {
      if (!p) return "";
      const parts = String(p).replace(/\\/g, "/").split("/");
      return parts[parts.length - 1] || String(p);
    };
    if (nm === "web_search") {
      return { cat: "search", title: "Searching the web", doneTitle: "Web search", detail: typeof args.query === "string" ? args.query : "" };
    }
    if (nm === "web_fetch") {
      let site = "";
      try { site = new URL(args.url).hostname; } catch {}
      return { cat: "download", title: "Reading web page", doneTitle: "Read web page", detail: site, webURL: args.url };
    }
    if (nm === "view_image" || nm === "preview_html") {
      const image = nm === "view_image";
      return { cat: "read", title: image ? "Viewing image" : "Previewing page",
        doneTitle: image ? "Viewed image" : "Previewed page", detail: fileBase(args.path) };
    }
    if (nm === "edit_docx") {
      return { cat: "write", detail: fileBase(args.output_path || args.path),
        title: "Editing Word document", doneTitle: "Edited Word document" };
    }
    if (nm === "generate_docx") {
      return { cat: "write", detail: fileBase(args.filename),
        title: "Creating Word document", doneTitle: "Created Word document" };
    }
    if (nm === "generate_svg") {
      return { cat: "write", detail: fileBase(args.filename),
        title: "Generating SVG", doneTitle: "Generated SVG" };
    }
    if (nm === "generate_image") {
      const refs = imageReferences(args);
      return { cat: "write", detail: refs.map(fileBase).join(", ") || args.aspect_ratio,
        title: refs.length ? "Editing image" : "Generating image", doneTitle: refs.length ? "Edited image" : "Generated image" };
    }
    if (nm === "list_directory") {
      return { cat: "read", title: "Listing directory", doneTitle: "Listed directory", detail: args.path || "." };
    }
    if (nm === "read") {
      const f = fileBase(args.path);
      return { cat: "read", target: f, title: f ? `Reading ${f}` : "Reading file", doneTitle: f ? `Read ${f}` : "Read file" };
    }
    if (nm === "write") {
      const f = fileBase(args.path);
      return { cat: "write", target: f, title: f ? `Writing ${f}` : "Writing file", doneTitle: f ? `Wrote ${f}` : "Wrote file" };
    }
    if (nm === "edit") {
      const f = fileBase(args.path);
      return { cat: "write", target: f, title: f ? `Editing ${f}` : "Editing file", doneTitle: f ? `Edited ${f}` : "Edited file" };
    }
    if (nm === "save_tool") {
      const f = fileBase(args.name);
      return { cat: "write", target: f, title: f ? `Saving tool ${f}` : "Saving tool", doneTitle: f ? `Saved tool ${f}` : "Saved tool" };
    }
    if (nm === "delete_tool") {
      const f = fileBase(args.name);
      return { cat: "tool", target: f, title: f ? `Deleting tool ${f}` : "Deleting tool", doneTitle: f ? `Deleted tool ${f}` : "Deleted tool" };
    }
    if (nm === "shell") {
      const cmd = String(args.command || "").trim();
      const cmdStart = /(?:^|[;&|(]\s*)(?:sudo\s+)?/;
      const hasCmd = (re) => new RegExp(cmdStart.source + re.source, "i").test(cmd);
      const targets = shellTargets(cmd);
      if (targets.install) {
        return { cat: "install", title: "Installing packages", doneTitle: "Package install", detail: targets.install };
      }
      if (hasCmd(/(curl|wget|git\s+(clone|fetch|pull)|scp|rsync|Invoke-WebRequest)\b/)) {
        return { cat: "download", title: "Downloading / fetching", doneTitle: "Download / fetch" };
      }
      if (/\b(pytest|unittest|go\s+(test|build|vet)|npm\s+(test|run\s+build)|cargo\s+(test|build))\b/i.test(cmd) || hasCmd(/(make|cmake|gcc|g\+\+|clang|javac|tsc)\b/)) {
        return { cat: "build", title: "Building / testing", doneTitle: "Build / test" };
      }
      if (hasCmd(/git\b/)) {
        return { cat: "git", title: "Running git", doneTitle: "Git command" };
      }
      if (targets.search) {
        return { cat: "search", title: "Searching files", doneTitle: "File search", detail: targets.search };
      }
      if (hasCmd(/(tar|unzip|zip|gzip|gunzip|7z|ffmpeg|ffprobe|convert|magick|pdftotext|sqlite3)\b/)) {
        return { cat: "process", title: "Processing files", doneTitle: "File processing" };
      }
      if (targets.script) {
        return { cat: "script", title: "Running script", doneTitle: "Script execution", detail: targets.executable };
      }
      return { cat: "shell", title: "Running command", doneTitle: "Shell command", detail: targets.executable };
    }
    const label = nm.replace(/[_-]+/g, " ").trim() || "tool";
    return { cat: "tool", title: `Running ${label}`, doneTitle: label[0].toUpperCase() + label.slice(1) };

  }

  function fmtElapsed(sec) {
    if (sec < 60) return `${sec}s`;
    const m = Math.floor(sec / 60);
    const s = sec % 60;
    return `${m}m ${s}s`;
  }

  function buildToolHeader(name, id, rawArgs, state) {
    const info = classifyTool(name, rawArgs);
    const head = document.createElement("div");
    head.className = "tool-head";
    const icon = document.createElement("span");
    icon.className = `tool-icon cat-${info.cat}`;
    icon.innerHTML = TOOL_ICONS[info.cat] || TOOL_ICONS.tool;
    const meta = document.createElement("div");
    meta.className = "tool-meta";
    const title = document.createElement("div");
    title.className = "tool-title";
    title.textContent = state === "running" ? info.title : info.doneTitle;
    meta.append(title);
    if (info.detail) {
      const detail = document.createElement("div");
      detail.className = "tool-sub";
      detail.textContent = info.detail;
      meta.append(detail);
    }
    const sub = document.createElement("div");
    sub.className = "tool-sub debug-only";
    sub.textContent = id ? `${name || "tool"} · ${id}` : (name || "tool");
    meta.append(sub);
    head.append(icon, meta);
    let badge = null;
    if (state) {
      badge = document.createElement("span");
      badge.className = "tool-badge";
      head.appendChild(badge);
    }
    return { head, title, badge, info };
  }

  function setToolBadge(badge, state, sec) {
    if (!badge) return;
    const dur = typeof sec === "number" ? ` · ${fmtElapsed(sec)}` : "";
    if (state === "running") {
      badge.innerHTML = `<span class="tool-spinner" aria-hidden="true"></span><span>Running${dur}</span>`;
    } else if (state === "done") {
      badge.textContent = `✓ Completed${dur}`;
    } else if (state === "failed") {
      badge.textContent = `✕ Failed${dur}`;
    } else if (state === "cancelled") {
      badge.textContent = `■ Stopped${dur}`;
    }
  }

  function chatGreeting() {
    const greetings = [
      "Hi! What’s on your mind?",
      "What shall we work on today?",
      "Hello! How can I help?",
      "What would you like to explore?",
      "Where shall we start?",
      "What are we making today?",
    ];
    const emojis = ["👋", "🌱", "✨", "☀️", "🚀", "💡", "🌻", "🎨"];
    const pick = items => items[Math.floor(Math.random() * items.length)];
    const heading = document.createElement("h2");
    heading.className = "chat-greeting";
    const emoji = document.createElement("span");
    emoji.setAttribute("aria-hidden", "true");
    emoji.textContent = pick(emojis);
    heading.append(emoji, pick(greetings));
    return heading;
  }

  function renderMessages(msgs = [], sessionId = currentId) {
    msgs = msgs || [];
    // Keep existing widgets and media mounted while appending a finished turn.
    const activeChat = activeChats.get(sessionId);
    const history = activeChat?.history;
    const appendTurn = activeChat?.view.parentNode === msgsEl && msgs.length > 0 &&
      history.length <= msgs.length && history.every((m, i) => JSON.stringify(m) === JSON.stringify(msgs[i]));
    // Leave the live view connected until its interactive replies have moved
    // into the saved transcript. Removing it first would reset their frames.
    const widgets = appendTurn ? activeChat.widgets : [];
    if (!appendTurn) msgsEl.replaceChildren();
    shownMessages = msgs;
    if ($("cache-report").open) renderCacheReport();
    if (!msgs.length) {
      if (!activeChat) msgsEl.appendChild(chatGreeting());
      return;
    }
    const callById = new Map();
    for (const m of msgs) {
      if (m.tool_calls) {
        for (const tc of m.tool_calls) {
          if (tc.id) callById.set(tc.id, tc);
        }
      }
    }
    const shownImages = new Set();
    for (let index = appendTurn ? history.length : 0; index < msgs.length; index++) {
      const m = msgs[index];
      const source = fileSource(sessionId, m.snapshot);
      if (m.internal || m.role === "system") continue;
      const match = m.role === "assistant" ? widgets.findIndex(item => item.text === m.content?.trimEnd()) : -1;
      const div = match < 0 ? document.createElement("div") : widgets.splice(match, 1)[0].bubble;
      if (m.role === "user") {
        shownImages.clear();
        div.dataset.promptIndex = index;
        renderPrompt(div, m.content || "", "you");
        showSentFiles(div, m.attachments, source);
        followUps.attachEdit(div, sessionId, index, m.content || "", m.attachments || [], "", source);
      } else if (m.role === "tool") {
        appendTool(msgsEl, renderToolMessage(m, callById, source, shownImages));
        continue;
      } else {
        div.className = "msg assistant";
        if (m.tool_calls?.length && !m.content?.trim()) continue;
        if (match < 0) div.innerHTML = `<div class="role">assistant</div><div class="body"></div>`;
        renderAssistant(div.querySelector(".body"), m.content, { sessionId: source, shownImages });
        if (m.role === "assistant" && m.content?.trim() && !m.tool_calls?.length) {
          div.dataset.replyIndex = index;
          followUps.attach(div, sessionId, index, m.content);
        }
      }
      if (match >= 0 && msgsEl.moveBefore) msgsEl.moveBefore(div, null);
      else msgsEl.appendChild(div);
    }
    if (appendTurn) activeChat.view.remove();
    if (!appendTurn || !activeChat.readingHistory) msgsEl.scrollTop = msgsEl.scrollHeight;
  }

  // Only adjacent calls share a strip. Keep each original card for debug mode,
  // approval controls and generated media, even when the mode changes mid-run.
  function appendTool(list, tool) {
    let group = list.lastElementChild;
    // A model may emit a widget and request the same resource in one
    // response. Keep the fetch card and any surrounding assistant prose.
    if (tool._info.webURL) {
      const reply = group?.classList.contains("tool-group") ? group.previousElementSibling : group;
      const body = reply?.matches(".msg.assistant") && reply.querySelector(".body");
      if (body) {
        for (const link of body.querySelectorAll(".remote-widget-link")) {
          if (link.href !== tool._info.webURL) continue;
          link.remove();
          if (!body.childElementCount && !body.textContent.trim()) reply.remove();
        }
      }
    }
    if (!group?.classList.contains("tool-group")) {
      group = document.createElement("div");
      group.className = "tool-group";
      group.innerHTML = '<div class="tool-strip"><div class="tool-icons"></div><span class="tool-live"></span></div>';
      list.append(group);
    }
    group.append(tool);
    const icons = group.querySelector(".tool-icons");
    const icon = tool.querySelector(".tool-icon").cloneNode(true);
    icon.setAttribute("role", "img");
    icons.append(icon);
    tool._compactIcon = icon;
    const {title, detail, target} = tool._info;
    const argument = target || detail || title;
    const live = group.querySelector(".tool-live");
    icon.onmouseenter = () => { live.textContent = argument; };
    icon.onmouseleave = () => { live.textContent = live.dataset.running || ""; };
    if (tool.classList.contains("running")) {
      updateToolIcon(tool, "running");
      tool._live = live;
      live.dataset.running = argument;
      if (!icons.querySelector(".tool-icon:hover")) live.textContent = argument;
      icons.scrollLeft = icons.scrollWidth;
    } else {
      updateToolIcon(tool, tool.classList.contains("failed") ? "failed" : "done");
    }
  }

  function updateToolIcon(tool, state) {
    const icon = tool._compactIcon;
    const status = {running: "Running", done: "Completed", failed: "Failed", cancelled: "Stopped"};
    const {title, doneTitle, detail} = tool._info;
    const label = [state === "done" ? doneTitle : title, detail, status[state]].filter(Boolean).join(" · ");
    icon.dataset.state = state;
    icon.setAttribute("aria-label", label);
    if (state !== "running" && tool._live) {
      delete tool._live.dataset.running;
      if (!icon.parentElement.querySelector(".tool-icon:hover")) tool._live.textContent = "";
    }
  }

  function renderToolMessage(m, callById, sessionId, shownImages) {
    const div = document.createElement("div");
    const isErr = typeof m.content === "string" && m.content.startsWith("error:");
    div.className = "msg tool " + (isErr ? "failed" : "done");
    const matched = m.tool_call_id ? callById.get(m.tool_call_id) : null;
    const { head, badge, info } = buildToolHeader(m.name || matched?.name || "tool", m.tool_call_id, matched?.arguments, isErr ? "failed" : "done");
    div._info = info;
    setToolBadge(badge, isErr ? "failed" : "done");
    div.append(head);
    if (matched) div.append(toolDetails("Arguments", matched.arguments));
    div.append(toolDetails("Result", m.content));
    if (m.web_preview) webPreview.render(div, m);
    showGeneratedImage(div, m.name || matched?.name, m.content, sessionId, shownImages);
    return div;
  }

  function startToolCard(payload) {
    const tool = document.createElement("div");
    tool.className = "msg tool running";
    const nm = payload.name || "tool";
    const argsText = typeof payload.args === "string" ? payload.args : JSON.stringify(payload.args ?? {});
    const { head, title, badge, info } = buildToolHeader(nm, payload.id, argsText, "running");
    const startedAt = Date.now();
    setToolBadge(badge, "running", 0);
    const timer = setInterval(() => {
      setToolBadge(badge, "running", Math.max(0, Math.floor((Date.now() - startedAt) / 1000)));
    }, 1000);
    const det = toolDetails("Arguments", argsText);
    tool.append(head, det);
    tool._titleEl = title;
    tool._badgeEl = badge;
    tool._info = info;
    tool._startedAt = startedAt;
    tool._timer = timer;
    tool._argsDet = det;
    tool._toolName = nm;
    tool._imageModel = payload.image_model;
    if (nm === "generate_image") tool._references = imageReferences(parseToolArgs(argsText));
    tool._toolId = payload.id;
    return tool;
  }

  function attachToolApproval(cur, sessionId, payload) {
    if (!cur || cur._toolId !== payload.id || cur._toolName !== payload.name) return false;
    const card = document.createElement("div");
    card.className = "tool-approval";
    const note = document.createElement("p");
    const isImage = cur._toolName === "generate_image";
    note.textContent = isImage
      ? `Send the prompt and any listed reference images to ${cur._imageModel} for one image? Charges may apply. Session approval covers future image generation and edits in this chat and its follow-ups until qwork restarts.`
      : payload.access;
    const heading = document.createElement("strong");
    heading.textContent = "Permission requested · " + payload.name;
    const proposal = document.createElement("pre");
    // Show the exact server proposal, even when the preceding tool card
    // is collapsed. Render model-controlled values only as text.
    proposal.textContent = payload.arguments;
    if (["import_document", "export_document", "list_documents", "copy_session_document",
         "upload_file", "download_file", "git_clone"].includes(payload.name)) {
      const fields = JSON.parse(payload.arguments);
      proposal.textContent = Object.entries(fields)
        .map(([key, value]) => key + " = " + JSON.stringify(value)).join("\n");
    }
    const expiry = document.createElement("p");
    expiry.className = "approval-expiry";
    expiry.textContent = "Expires at " + new Date(payload.expires).toLocaleTimeString();
    card.append(heading, note, proposal, expiry);
    if (isImage && payload.preview) {
      const previews = document.createElement("div");
      previews.className = "image-previews";
      cur._references.forEach((path, index) => {
        const figure = document.createElement("figure");
        const img = document.createElement("img");
        img.src = "/api/sessions/" + encodeURIComponent(sessionId) + "/image-preview/" + encodeURIComponent(payload.preview) + "/" + index;
        img.alt = "Reference " + (index + 1);
        const label = document.createElement("figcaption");
        label.textContent = (index + 1) + ". " + path.split("/").pop();
        label.title = path;
        enableImagePreview(img);
        figure.append(img, label);
        previews.append(figure);
      });
      card.append(previews);
    }
    cur._approval = card;
    const buttons = [];
    const choices = [["Deny", {allow: false}], ["Allow once", {allow: true}]];
    if (isImage) choices.push(["Allow this session", {allow: true, session: true}]);
    for (const [label, decision] of choices) {
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = label;
      button.onclick = async (event) => {
        if (!event.isTrusted || button.disabled) return;
        buttons.forEach(b => { b.disabled = true; });
        try {
          const reply = await fetch("/api/sessions/" + encodeURIComponent(sessionId) + "/tool-approval", {
            method: "POST",
            headers: { "Content-Type": "application/json", "X-Qwork-Approval": "1" },
            body: JSON.stringify({ nonce: payload.nonce, ...decision }),
          });
          if (!reply.ok) throw new Error("approval not accepted");
          card.remove();
        } catch {
          note.textContent = "Approval was not accepted. The tool will not run without a valid approval.";
          buttons.forEach(b => { b.disabled = false; });
        }
      };
      buttons.push(button);
      card.appendChild(button);
    }
    cur.appendChild(card);
    return true;
  }

  function finishToolCard(cur, state, payload = null, sessionId = "", shownImages) {
    if (!cur) return;
    if (cur._toolName === "web_fetch") webPreview.render(cur, payload);
    cur._approval?.remove();
    if (cur._timer) {
      clearInterval(cur._timer);
      cur._timer = null;
    }
    const sec = cur._startedAt ? Math.max(0, Math.floor((Date.now() - cur._startedAt) / 1000)) : undefined;
    cur.classList.remove("running");
    if (state) {
      cur.classList.add(state);
      updateToolIcon(cur, state);
      if (cur._titleEl && cur._info) cur._titleEl.textContent = cur._info.doneTitle;
      setToolBadge(cur._badgeEl, state, sec);
    }
    if (payload) {
      if (cur._argsDet) cur._argsDet.open = false;
      const content = typeof payload.content === "string" ? payload.content : "";
      cur.append(toolDetails("Result", content));
      if (payload.ok && sessionId) showGeneratedImage(cur, cur._toolName, content, fileSource(sessionId, payload.snapshot), shownImages);
    }
  }

  // Drafts are image resources only. Never insert model markup into the DOM.
  function createSVGPreviews(view, waiting) {
    const drafts = new Map();
    function remove(id) {
      drafts.get(id)?.card.remove();
      drafts.delete(id);
    }
    return {
      update({id, svg}) {
        let draft = drafts.get(id);
        if (!draft) {
          const card = document.createElement("div");
          card.className = "msg assistant";
          const role = document.createElement("div");
          role.className = "role";
          role.textContent = "Generating SVG…";
          const body = document.createElement("div");
          body.className = "body";
          const image = document.createElement("img");
          image.alt = "SVG in progress";
          body.append(image);
          card.append(role, body);
          waiting.remove();
          view.append(card);
          draft = {card, image};
          drafts.set(id, draft);
        }
        draft.image.src = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(svg);
      },
      finish(tool) {
        if (tool.name !== "generate_svg") return;
        remove(tool.id);
        remove(""); // The agent assigns an ID if the provider omitted it.
      },
      clear() {
        for (const id of drafts.keys()) remove(id);
      }
    };
  }

  function showGeneratedImage(container, name, filename, sessionId, shownImages) {
    const isImage = name === "generate_image" && /^image-[A-Za-z0-9]+[.](png|jpg|webp)$/.test(filename);
    const isSVG = name === "generate_svg" && /^[A-Za-z0-9][A-Za-z0-9._-]*[.]svg$/i.test(filename) && !filename.includes("..");
    if (!isImage && !isSVG) return;
    if (shownImages.has(filename)) return;
    shownImages.add(filename);
    const body = document.createElement("div");
    body.className = "body";
    container.appendChild(body);
    renderAssistant(body, isSVG ? `![Generated SVG](${filename})` : `![Generated image](${filename})`, { sessionId });
    const link = document.createElement("a");
    link.href = fileBase(sessionId) + "/files/" + filename;
    link.download = filename;
    link.title = filename;
    link.textContent = isSVG ? "Download SVG" : "Download image";
    body.appendChild(link);
  }

  function toolDetails(label, value) {
    const det = document.createElement("details");
    det.className = "debug-only";
    const sum = document.createElement("summary");
    sum.textContent = label;
    const pre = document.createElement("pre");
    const raw = typeof value === "string" ? value : JSON.stringify(value ?? {});
    pre.textContent = raw.replace(/[\p{Cf}\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]/gu,
      c => "\\u" + c.codePointAt(0).toString(16).padStart(4, "0"));
    det.append(sum, pre);
    return det;
  }

  async function loadSessions(selectFirst) {
    const request = ++sessionListRequest;
    const r = await api("/api/sessions");
    const rows = await r.json();
    if (request !== sessionListRequest) return;
    sessions = rows;
    if (selectFirst && !currentId && sessions.length) {
      useDraft(sessions[0].id);
    }
    renderList();
    updateHeader();
  }

  function updateHeader() {
    const s = sessions.find((x) => x.id === currentId);
    titleEl.textContent = s ? s.title : "Select or start a new chat";
    $("btn-files").disabled = !currentId;
    renameBtn.disabled = !currentId;
    rawBtn.disabled = !currentId;
    $("btn-cache").disabled = !currentId;
    pinBtn.disabled = !s || pinPending;
    pinBtn.classList.toggle("pinned", !!s?.pinned);
    pinBtn.title = s?.pinned ? "Unpin chat" : "Pin chat";
    pinBtn.setAttribute("aria-label", pinBtn.title);
    deleteBtn.disabled = !s || pinPending || !!s.pinned;
    deleteBtn.title = s?.pinned ? "Unpin chat to delete" : "Delete chat";
  }

  async function selectSession(id) {
    followUps.select(id);
    if (id !== currentId) {
      useDraft(id);
      shownMessages = [];
      msgsEl.replaceChildren();
    }
    renderList();
    updateHeader();
    refreshContext(id);
    const activeChat = activeChats.get(id);
    if (activeChat) {
      if (activeChat.view.parentNode !== msgsEl) {
        renderMessages(activeChat.history);
        msgsEl.append(activeChat.view);
      }
      msgsEl.scrollTop = msgsEl.scrollHeight;
      return;
    }
    const r = await api("/api/sessions/" + encodeURIComponent(id));
    const full = await r.json();
    if (currentId !== id || activeChats.has(id)) return;
    titleEl.textContent = full.title || "(untitled)";
    renderMessages(full.messages);
    followUps.restore(id, full.messages || []).catch(e => {
      if (currentId === id) status.textContent = e.message;
    });
  }

  async function newChat() {
    const model_choice = currentId ? undefined : selectionPicker.draftChoice();
    const r = await api("/api/sessions", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({model_choice})
    });
    const s = await r.json();
    // A background completion may still be refreshing an older list.
    sessionListRequest++;
    sessions = sessions.filter(row => row.id !== s.id);
    const pinnedCount = sessions.filter(row => row.pinned).length;
    sessions.splice(pinnedCount, 0, { id: s.id, title: s.title, created_at: s.created_at, updated_at: s.updated_at, message_count: 0 });
    useDraft(s.id, !currentId);
    followUps.select(s.id);
    renderList();
    updateHeader();
    renderMessages([]);
    refreshContext(s.id);
    inputEl.focus();
  }

  async function cancelChat() {
    const target = currentId;
    const chat = activeChats.get(target);
    if (!chat || chat.controller.signal.aborted) return;
    chat.controller.abort();
    // Stop the server loop even if the stream disconnect is slow to propagate.
    try {
      await fetch("/api/sessions/" + encodeURIComponent(target) + "/cancel", { method: "POST" });
    } catch {}
  }

  async function sendPrompt() {
    const chat = activeChats.get(currentId);
    if (chat) return chat.steering?.submit();
    const sendingDraft = draft;
    if (!(await selectionPicker.readyToSend()) || sendingDraft !== draft) return;
    if (draft.creating || activeChats.has(currentId)) return;
    if (!inputEl.value.trim() && !draft.files.length) return;
    const outgoing = draft;
    if (!currentId) {
      outgoing.creating = true;
      renderDraft();
      try {
        await newChat();
      } catch (e) {
        if (outgoing === draft) status.textContent = e.message;
        return;
      } finally {
        outgoing.creating = false;
        if (outgoing === draft) renderDraft();
      }
      if (outgoing !== draft) return;
    }
    const id = currentId;
    const prompt = inputEl.value.trim();
    const files = outgoing.files;
    outgoing.text = "";
    outgoing.files = [];
    outgoing.uploading = files.length > 0;
    status.textContent = files.length ? "Uploading files…" : "";
    const run = { controller: new AbortController(), view: document.createElement("div"), history: shownMessages, widgets: [] };
    activeChats.set(id, run);
    refreshActivity();
    renderDraft();
    inputEl.focus();
    try {
      await streamPrompt(id, run, prompt, outgoing, files);
    } finally {
      run.steering?.close();
      activeChats.delete(id);
      outgoing.uploading = false;
      if (outgoing === draft) {
        status.textContent = run.compactedNotice || "";
        renderDraft();
      }
      refreshActivity();
      try { await loadSessions(false); } catch {}
    }
  }

  async function streamPrompt(id, run, prompt, outgoing, files) {
    // Each stream owns its view even while another session is selected.
    const {view, controller} = run;
    view.className = "stream-view";
    if (!run.history.length) msgsEl.replaceChildren();
    msgsEl.appendChild(view);

    const user = document.createElement("div");
    renderPrompt(user, prompt, "you");
    showSentFiles(user, files.map(entry => entry.file.name), id, files);
    const waiting = document.createElement("div");
    waiting.className = "msg assistant waiting";
    waiting.textContent = "Waiting for a response…";
    view.append(user, waiting);
    msgsEl.scrollTop = msgsEl.scrollHeight;

    function scrollToLatest() {
      if (currentId === id && !run.readingHistory) msgsEl.scrollTop = msgsEl.scrollHeight;
    }
    let live = null;
    let text = "";
    let frame = 0;
    const svgPreviews = createSVGPreviews(view, waiting);
    const activeTools = [];
    const shownImages = new Set();
    function stopActiveTool(state, payload = null) {
      // Tool results arrive in proposal order, including parallel reads.
      while (activeTools.length) {
        const cur = activeTools.shift();
        finishToolCard(cur, state, payload, id, shownImages);
        if (payload) break;
      }
    }
    function paint(streaming) {
      frame = 0;
      if (live) renderAssistant(live.querySelector(".body"), text, { streaming, sessionId: id, shownImages });
      scrollToLatest();
    }
    function finishBubble() {
      if (!live) return;
      cancelAnimationFrame(frame);
      paint(false);
      live.querySelector(".role").textContent = "assistant";
      if (live.querySelector("qwork-widget")) run.widgets.push({text: text.trimEnd(), bubble: live});
      live = null;
      text = "";
    }
    function appendDelta(delta) {
      if (!live) {
        waiting.remove();
        live = document.createElement("div");
        live.className = "msg assistant";
        live.innerHTML = '<div class="role">assistant · streaming</div><div class="body"></div>';
        view.appendChild(live);
      }
      text += delta;
      if (!frame) frame = requestAnimationFrame(() => paint(true));
    }
    let accepted = false;
    try {
      const headers = { Accept: "text/event-stream" };
      let body;
      if (files.length) {
        body = new FormData();
        body.append("prompt", prompt);
        for (const { file } of files) body.append("files", file);
      } else {
        headers["Content-Type"] = "application/json";
        body = JSON.stringify({ prompt });
      }
      const resp = await fetch("/api/sessions/" + encodeURIComponent(id) + "/chat", {
        method: "POST", headers, body,
        signal: controller.signal,
      });
      if (!resp.ok) {
        let msg = resp.status + " " + resp.statusText;
        try { const j = await resp.json(); if (j.error) msg = j.error; } catch {}
        throw new Error(msg);
      }
      accepted = true;
      for (const entry of files) {
        if (entry.url) URL.revokeObjectURL(entry.url);
      }
      outgoing.uploading = false;
      if (outgoing === draft) {
        status.textContent = run.compactedNotice || "";
        renderDraft();
      }
      const ct = resp.headers.get("content-type") || "";
      if (!ct.includes("text/event-stream")) {
        // Fallback: plain JSON (stream disabled server-side).
        const j = await resp.json();
        if (currentId === id) {
          renderMessages(j.messages);
          refreshContext(id);
        }
        return;
      }
      run.steering = createSteering(api, id, resp, inputEl, cancelBtn, updateAction, prompt => {
        outgoing.text = [prompt, outgoing.text].filter(Boolean).join("\n");
        if (outgoing === draft) renderDraft();
      });
      run.steering?.show(currentId === id);
      if (currentId === id) updateAction();
      const reader = resp.body.getReader();
      const dec = new TextDecoder();
      let buf = "";
      let donePayload = null;
      let wasCancelled = false;
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        let idx;
        while ((idx = buf.indexOf("\n\n")) >= 0) {
          const raw = buf.slice(0, idx);
          buf = buf.slice(idx + 2);
          const lines = raw.split("\n");
          let ev = "message", data = "";
          for (const ln of lines) {
            if (ln.startsWith("event:")) ev = ln.slice(6).trim();
            else if (ln.startsWith("data:")) data += ln.slice(5).trim();
          }
          if (!data) continue;
          let payload = {};
          try { payload = JSON.parse(data); } catch {}
          if (ev === "thinking") {
            waiting.textContent = "Thinking…";
          } else if (ev === "context") {
            if (currentId === id) renderContextMeter(contextMeter, payload);
          } else if (ev === "compacted") {
            run.compactedNotice = formatCompactionNotice(payload);
            if (currentId === id) {
              if (payload.context) renderContextMeter(contextMeter, payload.context);
              status.textContent = run.compactedNotice;
            }
          } else if (ev === "steer") {
            run.steering?.applied();
            finishBubble();
            const instruction = document.createElement("div");
            renderPrompt(instruction, payload.prompt, "you · steer");
            waiting.textContent = "Waiting for a response…";
            view.append(instruction, waiting);
            scrollToLatest();
          } else if (ev === "delta") {
            appendDelta(payload.delta);
          } else if (ev === "web_progress") {
            webPreview.progress(activeTools, payload);
            scrollToLatest();
          } else if (ev === "svg_preview") {
            svgPreviews.update(payload);
            scrollToLatest();
          } else if (ev === "tool_start") {
            finishBubble();
            waiting.textContent = "Waiting for a response…";
            try { waiting.remove(); } catch {}
            globalThis.qworkActivity?.("tool_start", {run, tool: payload});
            const tool = startToolCard(payload);
            activeTools.push(tool);
            appendTool(view, tool);
            scrollToLatest();
          } else if (ev === "tool_approval") {
            if (attachToolApproval(activeTools[0], id, payload)) {
              scrollToLatest();
            }
          } else if (ev === "tool_end" && activeTools.length) {
            globalThis.qworkActivity?.("tool_end", {run, tool: payload});
            svgPreviews.finish(payload);
            stopActiveTool(payload.ok ? "done" : "failed", payload);
            if (!activeTools.length) view.appendChild(waiting);
            scrollToLatest();
          } else if (ev === "done") {
            donePayload = payload;
          } else if (ev === "cancelled") {
            donePayload = payload;
            wasCancelled = true;
          } else if (ev === "error") {
            if (payload.error && /cancel/i.test(payload.error)) {
              wasCancelled = true;
              try { donePayload = JSON.parse(data); } catch {}
              if (!donePayload || !donePayload.messages) {
                // Fall through to Abort-style rendering below.
              }
            } else {
              throw new Error(payload.error || "chat failed");
            }
          }
        }
      }
      finishBubble();
      stopActiveTool(wasCancelled ? "cancelled" : "done");
      try { waiting.remove(); } catch {}
      if (wasCancelled) {
        // Server stopped mid-run and saved a partial transcript.
        // Render what we have, then mark it clearly as cancelled.
        if (donePayload?.messages && currentId === id) {
          renderMessages(donePayload.messages);
          titleEl.textContent = donePayload.title || titleEl.textContent;
          refreshContext(id);
        } else if (currentId === id) {
          try {
            const r = await api("/api/sessions/" + encodeURIComponent(id));
            const full = await r.json();
            if (currentId === id) {
              renderMessages(full.messages);
              refreshContext(id);
            }
          } catch {}
        }
        const note = document.createElement("div");
        note.className = "msg assistant cancelled";
        note.textContent = "\u23F9 Cancelled — partial progress kept, send again to continue.";
        if (currentId === id) msgsEl.appendChild(note);
        else view.appendChild(note);
        scrollToLatest();
        return;
      }
      if (!donePayload?.messages) throw new Error("Response stream ended early");
      globalThis.qworkActivity?.("reply", {run, id, index: donePayload.messages.length, files, view});
      if (currentId === id) {
        renderMessages(donePayload.messages);
        titleEl.textContent = donePayload.title || titleEl.textContent;
        refreshContext(id);
      }
    } catch (e) {
      finishBubble();
      const aborted = e?.name === "AbortError" || controller.signal.aborted;
      stopActiveTool(aborted ? "cancelled" : "failed");
      try { waiting.remove(); } catch {}
      if (!accepted) {
        if (!outgoing.text && !outgoing.files.length) {
          outgoing.text = prompt;
          outgoing.files = files;
          if (outgoing === draft) renderDraft();
        } else {
          for (const entry of files) {
            if (entry.url) URL.revokeObjectURL(entry.url);
          }
        }
      }
      if (aborted) {
        const note = document.createElement("div");
        note.className = "msg assistant cancelled";
        note.textContent = "\u23F9 Cancelled.";
        view.appendChild(note);
        if (view.isConnected) {
          // Reload the saved partial transcript so the view matches disk,
          // then keep the Cancelled marker at the bottom.
          try {
            const r = await api("/api/sessions/" + encodeURIComponent(id));
            const full = await r.json();
            if (currentId === id) {
              renderMessages(full.messages);
              msgsEl.appendChild(note);
              refreshContext(id);
            }
          } catch {}
          scrollToLatest();
        }
        return;
      }
      const error = document.createElement("div");
      error.className = "msg assistant error";
      error.textContent = "Error: " + e.message;
      view.appendChild(error);
      if (view.isConnected) {
        view.replaceWith(...view.childNodes);
        scrollToLatest();
      }
    } finally {
      svgPreviews.clear();
      stopActiveTool("cancelled");
    }
  }

  sendBtn.onclick = sendPrompt;
  cancelBtn.onclick = cancelChat;
  // Escape also cancels while sending (same rule: only after Send).
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && activeChats.has(currentId) && !document.querySelector("dialog:modal") && !followUps.active()) cancelChat();
  });
  setupVault(api, () => sessions, () => currentId, followUps, async (file, id) => {
    if (id) await selectSession(id);
    else await newChat();
    if (!canAttach()) throw new Error("Wait for this chat to finish sending.");
    const before = draft.files.length;
    attachFiles([file]);
    if (draft.files.length === before) throw new Error(status.textContent);
    inputEl.focus();
  });
  const sidebar = $("sidebar");
  const sidebarBtn = $("btn-sidebar");
  const sidebarResize = $("sidebar-resize");
  function setSidebarCollapsed(collapsed) {
    sidebar.hidden = collapsed;
    sidebarBtn.setAttribute("aria-expanded", String(!collapsed));
    sidebarBtn.title = collapsed ? "Expand sessions panel" : "Collapse sessions panel";
    sidebarBtn.setAttribute("aria-label", sidebarBtn.title);
  }
  try { setSidebarCollapsed(localStorage.getItem("qwork.sidebarCollapsed") === "true"); } catch {}
  sidebarBtn.onclick = () => {
    setSidebarCollapsed(!sidebar.hidden);
    try { localStorage.setItem("qwork.sidebarCollapsed", String(sidebar.hidden)); } catch {}
  };

  // Draggable right edge of the sidebar. The width is clamped, applied
  // inline (CSS caps it again on narrow windows), and remembered.
  const SIDEBAR_MIN_WIDTH = 180;
  const SIDEBAR_MAX_WIDTH = 560;
  function defaultSidebarWidth() { return window.innerWidth <= 760 ? 200 : 260; }
  function setSidebarWidth(width, persist = false) {
    const clamped = Math.round(Math.min(SIDEBAR_MAX_WIDTH, Math.max(SIDEBAR_MIN_WIDTH, width)));
    sidebar.style.width = clamped + "px";
    sidebarResize.setAttribute("aria-valuenow", String(clamped));
    if (persist) {
      try { localStorage.setItem("qwork.sidebarWidth", String(clamped)); } catch {}
    }
    return clamped;
  }
  try {
    const stored = Number(localStorage.getItem("qwork.sidebarWidth"));
    if (Number.isFinite(stored) && stored > 0) setSidebarWidth(stored);
    else sidebarResize.setAttribute("aria-valuenow", String(Math.round(sidebar.getBoundingClientRect().width) || defaultSidebarWidth()));
  } catch {}
  let sidebarDrag = null;
  sidebarResize.onpointerdown = (event) => {
    if (!event.isPrimary || event.button !== 0) return;
    event.preventDefault();
    sidebarDrag = {id: event.pointerId, x: event.clientX, width: sidebar.getBoundingClientRect().width};
    sidebarResize.setPointerCapture(event.pointerId);
    document.body.classList.add("sidebar-resizing");
  };
  sidebarResize.onpointermove = (event) => {
    if (sidebarDrag?.id === event.pointerId) {
      setSidebarWidth(sidebarDrag.width + event.clientX - sidebarDrag.x);
    }
  };
  sidebarResize.onlostpointercapture = () => {
    if (!sidebarDrag) return;
    sidebarDrag = null;
    document.body.classList.remove("sidebar-resizing");
    const width = sidebarResize.getAttribute("aria-valuenow");
    if (width) {
      try { localStorage.setItem("qwork.sidebarWidth", width); } catch {}
    }
  };
  sidebarResize.ondblclick = () => {
    setSidebarWidth(defaultSidebarWidth());
    try { localStorage.removeItem("qwork.sidebarWidth"); } catch {}
  };
  sidebarResize.onkeydown = (event) => {
    const current = Number(sidebarResize.getAttribute("aria-valuenow")) || sidebar.getBoundingClientRect().width;
    const step = event.shiftKey ? 48 : 16;
    let width;
    if (event.key === "ArrowLeft") width = current - step;
    else if (event.key === "ArrowRight") width = current + step;
    else if (event.key === "Home") width = SIDEBAR_MIN_WIDTH;
    else if (event.key === "End") width = SIDEBAR_MAX_WIDTH;
    else return;
    event.preventDefault();
    setSidebarWidth(width, true);
  };

  newBtn.onclick = newChat;
  inputEl.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      sendPrompt();
    }
  });
  searchEl.addEventListener("input", renderList);
  renameBtn.onclick = async () => {
    if (!currentId) return;
    const cur = sessions.find((x) => x.id === currentId);
    const v = prompt("Rename chat:", cur ? cur.title : "");
    if (v === null) return;
    const r = await api("/api/sessions/" + encodeURIComponent(currentId) + "/rename", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ title: v }),
    });
    const j = await r.json();
    titleEl.textContent = j.title;
    await loadSessions(false);
  };
  function renderCacheReport() {
    const requests = followUps.active()
      ? followUps.activeUsage()
      : shownMessages.filter(m => m.role === "assistant").map(m => m.usage || {});
    const count = requests.length;
    const share = $("cache-share");
    $("cache-details").hidden = !count;
    if (!count) {
      share.textContent = "No completed requests yet.";
      return;
    }

    // Use the same subset for both sides of the ratio, as in qcode's /usage.
    const paired = requests.filter(u => u.prompt_tokens != null && u.cache_read_tokens != null);
    const sum = (rows, key) => rows.reduce((total, u) => total + u[key], 0);
    const input = sum(paired, "prompt_tokens");
    const read = sum(paired, "cache_read_tokens");
    if (input) {
      const percent = (100 * read / input).toFixed(1);
      const label = read && percent === "0.0" ? "<0.1" : percent;
      share.textContent = `${label}% cached · ${read.toLocaleString()} of ${input.toLocaleString()} input tokens across ${paired.length}/${count} requests`;
    } else {
      share.textContent = "Cached input share unavailable for this chat.";
    }

    const metrics = [
      ["Input", "prompt_tokens"], ["Output", "completion_tokens"],
      ["Cache read", "cache_read_tokens"], ["Cache write", "cache_write_tokens"],
    ];
    function addRow(body, values) {
      const row = body.insertRow();
      for (const value of values) row.insertCell().textContent = value?.toLocaleString() ?? "—";
    }
    const totals = $("cache-totals");
    totals.replaceChildren();
    for (const [name, key] of metrics) {
      const reported = requests.filter(u => u[key] != null);
      addRow(totals, [name, reported.length ? sum(reported, key) : null, `${reported.length}/${count}`]);
    }
    const recent = $("cache-recent");
    recent.replaceChildren();
    requests.slice(-5).reverse().forEach((u, i) => {
      addRow(recent, [count - i, ...metrics.map(([, key]) => u[key])]);
    });
  }

  $("btn-cache").onclick = () => {
    renderCacheReport();
    $("cache-report").showModal();
  };

  rawBtn.onclick = async () => {
    if (!currentId) return;
    try {
      const r = await api("/api/sessions/" + encodeURIComponent(currentId) + "/raw");
      const j = await r.json();
      const blob = new Blob([JSON.stringify(j, null, 2)], { type: "application/json" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      const cur = sessions.find((x) => x.id === currentId);
      const base = (cur && cur.title ? cur.title : currentId).toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 40) || currentId;
      a.href = url;
      a.download = base + "-raw.json";
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 5000);
    } catch (e) {
      status.textContent = "Raw export failed: " + e.message;
    }
  };
  pinBtn.onclick = async () => {
    const session = sessions.find(row => row.id === currentId);
    if (!session || pinPending) return;
    pinPending = true;
    updateHeader();
    try {
      await api("/api/sessions/" + encodeURIComponent(session.id) + "/pin", {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ pinned: !session.pinned }),
      });
      await loadSessions(false);
    } catch (e) {
      status.textContent = "Could not update pin: " + e.message;
    } finally {
      pinPending = false;
      updateHeader();
    }
  };
  deleteBtn.onclick = async () => {
    if (!currentId || deleteBtn.disabled) return;
    if (!confirm("Delete this chat, follow-ups and working copies? Saved artifacts and file history will remain on disk.")) return;
    try {
      await api("/api/sessions/" + encodeURIComponent(currentId), { method: "DELETE" });
    } catch (e) {
      status.textContent = "Delete failed: " + e.message;
      return;
    }
    for (const entry of draft.files) {
      if (entry.url) URL.revokeObjectURL(entry.url);
    }
    followUps.remove(currentId);
    drafts.delete(currentId);
    currentId = null;
    draft = { text: "", files: [] };
    renderDraft();
    await loadSessions(true);
    const s = sessions.find((x) => x.id === currentId);
    if (s) await selectSession(s.id);
    else { renderMessages([]); updateHeader(); refreshContext(null); }
  };

  const refreshUpdates = setupUpdates(api, current => {
    if (version && version !== current) {
      version = current;
      selectionPicker.refresh().catch(() => {});
    }
  });
  refreshBackend().then(() => setupSettings(api, selectionPicker, refreshUpdates));
  window.addEventListener("focus", () => {
    selectionPicker.refresh().catch(e => { status.textContent = e.message; });
  });
  loadSessions(true).then(() => {
    if (currentId) selectSession(currentId);
    else renderMessages([]);
  }).catch((e) => {
    renderMessages([]);
    backendInfo.textContent = "load failed: " + e.message;
  });
})();


function setupSettings(api, picker, refreshUpdates) {
  const field = name => document.getElementById("settings-" + name);
  const page = field("page"), provider = field("provider"), model = field("model");
  const thinking = field("thinking"), image = field("image"), save = field("save");
  const names = {chatgpt: "ChatGPT", openai: "OpenAI", gemini: "Gemini", ollama: "Ollama", "opencode-go": "OpenCode Go", echo: "Echo"};
  let config, loading = 0, saving = false, modelAbort = null;
  function cancelModelLoad() {
    if (!modelAbort) return;
    modelAbort.abort();
    modelAbort = null;
  }

  async function loadProvider() {
    cancelModelLoad();
    const ticket = ++loading;
    const p = config.providers.find(item => item.name === provider.value);
    const current = p.name === config.provider;
    const selected = current ? config.model : p.default_model;
    let catalog;
    const initial = current ? config.thinking_level : p.default_thinking;
    const updateLevels = value => fillThinkingLevels(thinking, modelLevels(p, model.value, catalog), value);
    model.onchange = () => updateLevels(thinking.value);
    model.replaceChildren(...[...new Set([selected, p.default_model])].map(id => new Option(id, id)));
    updateLevels(initial);
    const hint = field("discovery");
    hint.textContent = "";
    if (p.type === "echo") return;
    hint.textContent = "Loading available models…";
    const abort = new AbortController();
    modelAbort = abort;
    try {
      catalog = await (await api("/api/providers/" + encodeURIComponent(p.name) + "/models?details=1", {signal: abort.signal})).json();
      if (ticket !== loading) return;
      const ids = catalog.models;
      if (p.type === "chatgpt") updateLevels(initial);
      const known = new Set([selected, p.default_model]);
      for (const id of new Set(ids)) if (!known.has(id)) model.add(new Option(id, id));
      hint.textContent = "";
    } catch (e) {
      if (abort.signal.aborted) return;
      if (ticket === loading) hint.textContent = "Could not load additional models. " + e.message;
    } finally {
      if (modelAbort === abort) modelAbort = null;
    }
  }

  provider.onchange = loadProvider;
  field("manage").onclick = () => manageProviders(api, async () => {
    await picker.refresh();
    config = await (await api("/api/config")).json();
    provider.replaceChildren(...config.providers.map(p => new Option(providerLabel(p), p.name)));
    // Reflect what the manager left active (Use, or deletion fallback).
    provider.value = config.provider;
    loadProvider();
  });
  const theme = qworkThemes.picker();
  const button = document.getElementById("btn-settings");
  button.onclick = () => { location.hash = "settings"; };
  async function syncPage() {
    if (location.hash !== "#settings") {
      if (page.open) page.close();
      return;
    }
    if (page.open) return;
    if (!await picker.readyToSend()) {
      history.replaceState(null, "", location.pathname + location.search);
      return;
    }
    if (location.hash !== "#settings") return;
    cancelModelLoad();
    const ticket = ++loading;
    field("error").textContent = "";
    field("fields").disabled = save.disabled = true;
    theme.reset();
    page.showModal();
    refreshUpdates();
    try {
      const next = await (await api("/api/config")).json();
      if (ticket !== loading) return;
      config = next;
      field("debug").checked = document.documentElement.classList.contains("tool-debug");
      provider.replaceChildren(...config.providers.map(p => new Option(providerLabel(p), p.name)));
      provider.value = config.provider;
      image.replaceChildren(new Option("Off", "off"), ...config.image_options.map(id => {
        const split = id.indexOf("/");
        const name = id.slice(0, split);
        const label = (names[name] || name) + " / " + id.slice(split + 1);
        return new Option(label + (id === config.image_default ? " (Default)" : ""), id);
      }));
      image.value = config.image_active || "off";
      field("confirm-images").checked = config.confirm_images !== false;
      const notes = [];
      if (config.image_choice && config.image_choice !== "off" && !config.image_active) {
        notes.push("Your saved image model is unavailable. Image generation is off.");
      }
      if (config.image_warning) notes.push(config.image_warning + " Restart qwork after editing the config.");
      if (!config.image_options.length && !config.image_warning) {
        notes.push("To add a provider, configure [image_gen] with api_key_path and restart qwork.");
      }
      field("image-note").textContent = notes.join(" ");
      field("steps").textContent = config.max_steps;
      field("fields").disabled = save.disabled = false;
      loadProvider();
    } catch (e) {
      if (ticket === loading) field("error").textContent = e.message;
    } finally {
      if (page.open) page.dispatchEvent(new Event("qwork:settings-open"));
    }
  }
  page.onclose = () => {
    theme.restore();
    cancelModelLoad();
    ++loading;
    if (location.hash === "#settings") history.replaceState(null, "", location.pathname + location.search);
    button.focus();
  };
  window.addEventListener("hashchange", syncPage);
  syncPage();
  page.oncancel = e => { if (saving) e.preventDefault(); };
  field("cancel").onclick = field("close").onclick = () => { if (!saving) page.close(); };
  field("form").onsubmit = async e => {
    e.preventDefault();
    if (save.disabled) return;
    const next = {provider: provider.value, model: model.value, thinking_level: thinking.value};
    if (image.value !== (config.image_active || "off")) next.image_choice = image.value;
    const headers = {"Content-Type": "application/json"};
    const confirmImages = field("confirm-images").checked;
    if (confirmImages !== (config.confirm_images !== false)) {
      next.confirm_images = confirmImages;
      headers["X-Qwork-Approval"] = "1";
    }
    saving = field("fields").disabled = save.disabled = true;
    field("error").textContent = "";
    try {
      await api("/api/config", {method: "PUT", headers, body: JSON.stringify(next)});
      theme.save();
      globalThis.qworkActivity?.("model", {before: config, after: next});
      window.dispatchEvent(new CustomEvent("qwork:appearance-saved"));
      setToolDebug(field("debug").checked);
      await picker.refresh();
      page.close();
    } catch (e) {
      field("error").textContent = e.message;
    } finally {
      saving = field("fields").disabled = save.disabled = false;
    }
  };
}

function setupUpdates(api, onVersion) {
  const field = name => document.getElementById("settings-" + name);
  const banner = document.getElementById("restart-notice");
  const check = field("check"), install = field("install"), automatic = field("automatic");
  const channelSelect = field("channel-select"), channelRow = field("channel-row");
  const message = field("update");
  let writing = false, ticket = 0, timer, savedAutomatic = false, savedChannel = "stable";

  async function refresh(action = "status") {
    if (writing) return;
    const request = ++ticket;
    writing = action !== "status";
    clearTimeout(timer);
    let delay = 30000;
    if (action !== "status") {
      check.disabled = install.disabled = automatic.disabled = channelSelect.disabled = true;
      message.textContent = action === "install" ? "Downloading and verifying…" :
        action === "check" ? "Checking for updates…" : "Saving preference…";
    }
    try {
      const options = action === "status" ? {signal: AbortSignal.timeout(10000)} : {method: "POST"};
      if (action === "automatic") {
        options.headers = {"Content-Type": "application/json"};
        options.body = JSON.stringify({automatic: automatic.checked});
      } else if (action === "channel") {
        options.headers = {"Content-Type": "application/json"};
        options.body = JSON.stringify({channel: channelSelect.value});
      }
      const state = await (await api("/api/update/" + action, options)).json();
      if (request !== ticket) return;
      const pending = state.pending_restart;
      const notice = pending ?
        `Update ready — qwork ${pending}. Restart qwork to use the new version. Currently running ${state.current}.` : "";
      if (banner.textContent !== notice) banner.textContent = notice;
      banner.hidden = !pending;
      onVersion(state.current);
      field("version").textContent = state.current;
      field("channel").textContent = state.channel;
      field("latest").textContent = pending || state.latest || "—";
      automatic.checked = savedAutomatic = !!state.automatic;
      automatic.disabled = state.automatic == null || !!state.progress;
      channelSelect.value = savedChannel = state.beta ? "beta" : "stable";
      channelSelect.disabled = state.beta == null || !!state.progress;
      channelRow.hidden = state.beta != null && (state.channel === "Stable" || state.channel === "Beta");
      check.disabled = !state.enabled || !!state.progress;
      install.disabled = !state.available || !!state.progress;
      if (state.progress) delay = 1000;
      const detail = state.progress ? state.progress + "…" :
        pending ? "Restart qwork manually to use " + pending + "." :
        !state.enabled ? "Updates require an official portable release." :
        state.available ? "A newer release is available." :
        action === "channel" ? "Update channel saved. Check for updates to look for releases." :
        state.latest || action === "check" ? "No newer release is available." : "";
      if (message.textContent !== detail) message.textContent = detail;
    } catch (e) {
      if (request !== ticket) return;
      // Losing contact during a restart does not confirm the new version.
      automatic.checked = savedAutomatic;
      channelSelect.value = savedChannel;
      message.textContent = e.message;
      if (action !== "status") delay = 5000;
    } finally {
      if (request === ticket) {
        writing = false;
        timer = setTimeout(refresh, delay);
      }
    }
  }
  check.onclick = () => refresh("check");
  install.onclick = () => refresh("install");
  automatic.onchange = () => refresh("automatic");
  channelSelect.onchange = () => refresh("channel");
  window.addEventListener("focus", () => refresh());
  refresh();
  return refresh;
}
