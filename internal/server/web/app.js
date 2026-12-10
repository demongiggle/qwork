// qwork web client — vanilla JS, no CDN, works offline.
// Talks to the local server only (same origin, localhost).
(() => {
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
  const deleteBtn = $("btn-delete");
  const backendInfo = $("backend-info");

  let sessions = [];
  let currentId = null;
  let sending = false;
  let activeChat = null;
  let shownMessages = [];
  let abortCtrl = null;

  const picker = $("file-picker");
  const attachBtn = $("btn-attach");
  const status = $("composer-status");
  const drafts = new Map();
  let draft = { text: "", files: [] };
  let submitting = null;

  function chip(name, url, remove, title = name) {
    const el = document.createElement("div");
    el.className = "file-chip";
    if (url) {
      const img = document.createElement("img");
      img.alt = "";
      img.src = url;
      el.append(img);
    }
    const label = document.createElement("span");
    label.textContent = name;
    label.title = title;
    el.append(label);
    if (remove) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.textContent = "×";
      btn.setAttribute("aria-label", "Remove " + name);
      btn.disabled = draft === submitting;
      btn.onclick = remove;
      el.append(btn);
    }
    return el;
  }

  function renderDraft() {
    if (inputEl.value !== draft.text) inputEl.value = draft.text;
    inputEl.readOnly = draft === submitting;
    attachBtn.disabled = draft === submitting;
    $("attachment-list").replaceChildren(...draft.files.map(entry => chip(entry.file.name, entry.url, () => {
      draft.files.splice(draft.files.indexOf(entry), 1);
      if (entry.url) URL.revokeObjectURL(entry.url);
      status.textContent = "";
      renderDraft();
      inputEl.focus();
    })));
  }

  function useDraft(id, carry = false) {
    if (!carry) {
      drafts.set(currentId, draft);
      draft = drafts.get(id) || { text: "", files: [] };
    }
    drafts.set(id, draft);
    status.textContent = "";
    renderDraft();
  }

  function showSentFiles(el, paths) {
    if (!paths?.length) return;
    const list = document.createElement("div");
    list.className = "sent-files";
    for (const path of paths) {
      const url = /\.(png|jpe?g|gif|webp|avif|svg)$/i.test(path) && path.startsWith("uploads/") ?
        "/api/media/" + path.split("/").map(encodeURIComponent).join("/") : "";
      list.append(chip(path.split("/").pop(), url, null, path));
    }
    el.append(list);
  }

  inputEl.oninput = () => { draft.text = inputEl.value; };
  attachBtn.onclick = () => picker.click();
  picker.onchange = () => {
    const files = [...picker.files];
    picker.value = "";
    const bytes = draft.files.reduce((n, item) => n + item.file.size, 0);
    if (files.length + draft.files.length > 16 || bytes + files.reduce((n, file) => n + file.size, 0) > 32 * 1024 * 1024) {
      status.textContent = "Choose up to 16 files totaling 32 MiB or less.";
      return;
    }
    for (const file of files) {
      const url = file.type.startsWith("image/") ? URL.createObjectURL(file) : "";
      draft.files.push({ file, url });
    }
    status.textContent = "";
    renderDraft();
    inputEl.focus();
  };

  function esc(s) {
    return String(s ?? "").replace(/[&<>"']/g, (c) => ({
      "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
    }[c]));
  }

  // Tiny markdown-lite: ``` blocks, `inline`, line breaks. No deps.
  function renderLite(s) {
    const text = String(s ?? "");
    const parts = text.split("```");
    let out = "";
    for (let i = 0; i < parts.length; i++) {
      if (i % 2 === 1) {
        out += "<pre><code>" + esc(parts[i].replace(/^\n/, "")) + "</code></pre>";
      } else {
        let t = esc(parts[i]);
        t = t.replace(/`([^`\n]+)`/g, "<code>$1</code>");
        t = t.replace(/\n/g, "<br>");
        out += t;
      }
    }
    return out;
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

  async function refreshBackend() {
    try {
      const h = await (await api("/api/health")).json();
      const c = await (await api("/api/config")).json();
      backendInfo.textContent = `${c.provider}/${c.model} · ${h.version}`;
    } catch (e) {
      backendInfo.textContent = "offline";
    }
  }

  function filtered() {
    const q = searchEl.value.trim().toLowerCase();
    if (!q) return sessions;
    return sessions.filter((s) => (s.title || "").toLowerCase().includes(q));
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
      const m = document.createElement("div");
      m.className = "m";
      m.textContent = `${s.message_count} messages · ${fmtTime(s.updated_at)}`;
      div.appendChild(d);
      div.appendChild(m);
      div.onclick = () => selectSession(s.id);
      listEl.appendChild(div);
    }
    if (filtered().length === 0) {
      const empty = document.createElement("div");
      empty.className = "m";
      empty.style.padding = "8px";
      empty.textContent = "No chats yet — press the + New chat button to start.";
      listEl.appendChild(empty);
    }
  }

  function toolLabel(m) {
    const name = m.name || "tool";
    const id = m.tool_call_id ? " · " + m.tool_call_id : "";
    return `[tool: ${name}${id}]`;
  }

  function renderMessages(msgs = []) {
    msgs = msgs || [];
    // Keep existing widgets and media mounted while appending a finished turn.
    const history = activeChat?.history;
    const appendTurn = activeChat?.id === currentId && activeChat?.view.parentNode === msgsEl && history.length > 0 &&
      history.length <= msgs.length && history.every((m, i) => JSON.stringify(m) === JSON.stringify(msgs[i]));
    if (appendTurn) activeChat.view.remove();
    else msgsEl.replaceChildren();
    shownMessages = msgs;
    if (!msgs || msgs.length === 0) {
      const d = document.createElement("div");
      d.className = "msg assistant";
      d.innerHTML = `<div class="role">assistant</div><div class="body">Hi, I'm qwork running locally. Ask me anything — if I need to read files or run commands, I'll call tools myself.</div>`;
      msgsEl.appendChild(d);
      return;
    }
    for (const m of appendTurn ? msgs.slice(history.length) : msgs) {
      if (m.role === "system") continue;
      const div = document.createElement("div");
      if (m.role === "user") {
        div.className = "msg user";
        div.innerHTML = `<div class="role">you</div><div class="body">${esc(m.content)}</div>`;
        showSentFiles(div, m.attachments);
      } else if (m.role === "tool") {
        div.className = "msg tool";
        div.innerHTML = `<div class="role">${esc(toolLabel(m))}</div>` +
          `<details><summary>Result (${(m.content || "").length} chars)</summary>` +
          `<div class="body">${renderLite(m.content)}</div></details>`;
      } else {
        div.className = "msg assistant";
        let inner = `<div class="role">assistant</div><div class="body"></div>`;
        if (m.tool_calls && m.tool_calls.length) {
          inner += `<details><summary>Tool calls ×${m.tool_calls.length}</summary><div class="body">` +
            m.tool_calls.map((tc) => esc(`• ${tc.name} ${shortArgs(tc.arguments)}`)).join("<br>") +
            `</div></details>`;
        }
        div.innerHTML = inner;
        renderAssistant(div.querySelector(".body"), m.content);
      }
      msgsEl.appendChild(div);
    }
    msgsEl.scrollTop = msgsEl.scrollHeight;
  }

  function shortArgs(args) {
    try {
      const s = typeof args === "string" ? args : JSON.stringify(args);
      return s.length > 160 ? s.slice(0, 160) + "…" : s;
    } catch { return ""; }
  }

  async function loadSessions(selectFirst) {
    const r = await api("/api/sessions");
    sessions = await r.json();
    if (selectFirst && !currentId && sessions.length) {
      useDraft(sessions[0].id);
      currentId = sessions[0].id;
    }
    renderList();
    updateHeader();
  }

  function updateHeader() {
    const s = sessions.find((x) => x.id === currentId);
    titleEl.textContent = s ? s.title : "Select or start a new chat";
    renameBtn.disabled = !currentId;
    deleteBtn.disabled = !currentId;
  }

  async function selectSession(id) {
    if (id !== currentId) useDraft(id);
    currentId = id;
    renderList();
    updateHeader();
    if (activeChat?.id === id) {
      if (activeChat.view.parentNode !== msgsEl) {
        renderMessages(activeChat.history);
        if (!activeChat.history.length) msgsEl.replaceChildren();
        msgsEl.append(activeChat.view);
      }
      msgsEl.scrollTop = msgsEl.scrollHeight;
      return;
    }
    const r = await api("/api/sessions/" + encodeURIComponent(id));
    const full = await r.json();
    if (currentId !== id || activeChat?.id === id) return;
    titleEl.textContent = full.title || "(untitled)";
    renderMessages(full.messages);
  }

  async function newChat() {
    const r = await api("/api/sessions", { method: "POST", headers: { "Content-Type": "application/json" }, body: "{}" });
    const s = await r.json();
    sessions.unshift({ id: s.id, title: s.title, created_at: s.created_at, updated_at: s.updated_at, message_count: 0 });
    useDraft(s.id, !currentId);
    currentId = s.id;
    renderList();
    updateHeader();
    renderMessages([]);
    inputEl.focus();
  }

  function setSending(on) {
    sending = on;
    sendBtn.disabled = on;
    // Cancel is only clickable while a run is in flight.
    cancelBtn.disabled = !on;
    if (!on) abortCtrl = null;
  }

  async function cancelChat() {
    // Only valid after Send; idle clicks are ignored (button is disabled anyway).
    if (!sending || !abortCtrl) return;
    const target = (activeChat && activeChat.id) || currentId;
    // 1) stop the SSE immediately on the client.
    try { abortCtrl.abort(); } catch {}
    // 2) best-effort server stop so the agent loop halts even if the
    //    SSE disconnect is slow to propagate. Never aborts this POST itself.
    if (target) {
      try {
        await fetch("/api/sessions/" + encodeURIComponent(target) + "/cancel", { method: "POST" });
      } catch {}
    }
  }

  async function sendPrompt() {
    const prompt = inputEl.value.trim();
    if ((!prompt && !draft.files.length) || sending) return;
    const outgoing = draft;
    const files = outgoing.files.slice();
    outgoing.text = "";
    outgoing.files = [];
    submitting = files.length ? outgoing : null;
    renderDraft();
    status.textContent = files.length ? "Uploading files…" : "";
    abortCtrl = new AbortController();
    setSending(true);
    try {
      if (!currentId) await newChat();
      await streamPrompt(currentId, prompt, outgoing, files);
    } catch (e) {
      if (!outgoing.text && !outgoing.files.length) {
        outgoing.text = prompt;
        outgoing.files = files;
      } else {
        for (const entry of files) {
          if (entry.url) URL.revokeObjectURL(entry.url);
        }
      }
      status.textContent = e.message;
    } finally {
      submitting = null;
      renderDraft();
      setSending(false);
      inputEl.focus();
    }
  }

  async function streamPrompt(id, prompt, outgoing, files) {
    // Keep the in-flight view with its session when the user switches chats.
    const view = document.createElement("div");
    view.className = "stream-view";
    if (!shownMessages?.length) msgsEl.replaceChildren();
    msgsEl.appendChild(view);
    activeChat = { id, view, history: shownMessages || [] };

    const user = document.createElement("div");
    user.className = "msg user";
    user.innerHTML = `<div class="role">you</div><div class="body">${esc(prompt)}</div>`;
    showSentFiles(user, files.map(entry => entry.file.name));
    const thinking = document.createElement("div");
    thinking.className = "msg assistant thinking";
    thinking.textContent = "Thinking…";
    view.append(user, thinking);
    msgsEl.scrollTop = msgsEl.scrollHeight;

    let live = null;
    let text = "";
    let frame = 0;
    let tool = null;
    function paint() {
      frame = 0;
      if (live) renderAssistant(live.querySelector(".body"), text, { streaming: true });
      if (view.isConnected) msgsEl.scrollTop = msgsEl.scrollHeight;
    }
    function finishBubble() {
      if (!live) return;
      cancelAnimationFrame(frame);
      paint();
      live.querySelector(".role").textContent = "assistant";
      live = null;
      text = "";
    }
    function appendDelta(delta) {
      if (!live) {
        thinking.remove();
        live = document.createElement("div");
        live.className = "msg assistant";
        live.innerHTML = '<div class="role">assistant · streaming</div><div class="body"></div>';
        view.appendChild(live);
      }
      text += delta;
      if (!frame) frame = requestAnimationFrame(paint);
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
        signal: abortCtrl ? abortCtrl.signal : undefined,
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
      submitting = null;
      if (outgoing === draft) {
        status.textContent = "";
        renderDraft();
      }
      const ct = resp.headers.get("content-type") || "";
      if (!ct.includes("text/event-stream")) {
        // Fallback: plain JSON (stream disabled server-side).
        const j = await resp.json();
        if (currentId === id) renderMessages(j.messages);
        return;
      }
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
          if (ev === "delta") {
            appendDelta(payload.delta);
          } else if (ev === "tool_start") {
            finishBubble();
            thinking.remove();
            tool = document.createElement("div");
            tool.className = "msg tool";
            tool.textContent = `Calling tool: ${payload.name} …`;
            view.appendChild(tool);
            if (view.isConnected) msgsEl.scrollTop = msgsEl.scrollHeight;
          } else if (ev === "tool_end" && tool) {
            tool.textContent = `${payload.name} · ${payload.ok ? "completed" : "failed"}`;
            tool = null;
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
      if (wasCancelled) {
        // Server stopped mid-run and saved a partial transcript.
        // Render what we have, then mark it clearly as cancelled.
        if (donePayload?.messages && currentId === id) {
          renderMessages(donePayload.messages);
          titleEl.textContent = donePayload.title || titleEl.textContent;
        } else if (currentId === id) {
          try {
            const r = await api("/api/sessions/" + encodeURIComponent(id));
            const full = await r.json();
            renderMessages(full.messages);
          } catch {}
        }
        const note = document.createElement("div");
        note.className = "msg assistant cancelled";
        note.textContent = "\u23F9 Cancelled — partial progress kept, send again to continue.";
        if (currentId === id) msgsEl.appendChild(note);
        else view.appendChild(note);
        if (view.isConnected) msgsEl.scrollTop = msgsEl.scrollHeight;
        return;
      }
      if (!donePayload?.messages) throw new Error("Response stream ended early");
      if (currentId === id) {
        renderMessages(donePayload.messages);
        titleEl.textContent = donePayload.title || titleEl.textContent;
      }
    } catch (e) {
      finishBubble();
      try { thinking.remove(); } catch {}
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
      if ((e && e.name === "AbortError") || (abortCtrl && abortCtrl.signal && abortCtrl.signal.aborted)) {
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
            }
          } catch {}
          msgsEl.scrollTop = msgsEl.scrollHeight;
        }
        return;
      }
      const error = document.createElement("div");
      error.className = "msg assistant error";
      error.textContent = "Error: " + e.message;
      view.appendChild(error);
      if (view.isConnected) {
        view.replaceWith(...view.childNodes);
        msgsEl.scrollTop = msgsEl.scrollHeight;
      }
    } finally {
      if (outgoing === draft && submitting === outgoing) status.textContent = "";
      activeChat = null;
      try { await loadSessions(false); } catch {}
    }
  }

  sendBtn.onclick = sendPrompt;
  cancelBtn.onclick = cancelChat;
  // Escape also cancels while sending (same rule: only after Send).
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && sending) cancelChat();
  });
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
  deleteBtn.onclick = async () => {
    if (!currentId) return;
    if (!confirm("Delete this chat?")) return;
    await api("/api/sessions/" + encodeURIComponent(currentId), { method: "DELETE" });
    for (const entry of draft.files) {
      if (entry.url) URL.revokeObjectURL(entry.url);
    }
    drafts.delete(currentId);
    currentId = null;
    draft = { text: "", files: [] };
    renderDraft();
    await loadSessions(true);
    const s = sessions.find((x) => x.id === currentId);
    if (s) await selectSession(s.id);
    else { renderMessages([]); updateHeader(); }
  };

  refreshBackend();
  loadSessions(true).then(() => {
    if (currentId) selectSession(currentId);
    else renderMessages([]);
  }).catch((e) => {
    renderMessages([]);
    backendInfo.textContent = "load failed: " + e.message;
  });
})();
