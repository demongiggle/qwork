// qwork web client — vanilla JS, no CDN, works offline.
// Talks to the local server only (same origin, localhost).
(() => {
  const $ = (id) => document.getElementById(id);
  const listEl = $("session-list");
  const msgsEl = $("messages");
  const inputEl = $("input");
  const titleEl = $("chat-title");
  const sendBtn = $("btn-send");
  const newBtn = $("btn-new");
  const searchEl = $("search");
  const renameBtn = $("btn-rename");
  const deleteBtn = $("btn-delete");
  const backendInfo = $("backend-info");

  let sessions = [];
  let currentId = null;
  let sending = false;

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

  function renderMessages(msgs) {
    msgsEl.innerHTML = "";
    if (!msgs || msgs.length === 0) {
      const d = document.createElement("div");
      d.className = "msg assistant";
      d.innerHTML = `<div class="role">assistant</div><div class="body">Hi, I'm qwork running locally. Ask me anything — if I need to read files or run commands, I'll call tools myself.</div>`;
      msgsEl.appendChild(d);
      return;
    }
    for (const m of msgs) {
      if (m.role === "system") continue;
      const div = document.createElement("div");
      if (m.role === "user") {
        div.className = "msg user";
        div.innerHTML = `<div class="role">you</div><div class="body">${esc(m.content)}</div>`;
      } else if (m.role === "tool") {
        div.className = "msg tool";
        div.innerHTML = `<div class="role">${esc(toolLabel(m))}</div>` +
          `<details open><summary>Result (${(m.content || "").length} chars)</summary>` +
          `<div class="body">${renderLite(m.content)}</div></details>`;
      } else {
        div.className = "msg assistant";
        let inner = `<div class="role">assistant</div><div class="body">${renderLite(m.content)}</div>`;
        if (m.tool_calls && m.tool_calls.length) {
          inner += `<details><summary>Tool calls ×${m.tool_calls.length}</summary><div class="body">` +
            m.tool_calls.map((tc) => esc(`• ${tc.name} ${shortArgs(tc.arguments)}`)).join("<br>") +
            `</div></details>`;
        }
        div.innerHTML = inner;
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
    currentId = id;
    renderList();
    updateHeader();
    const r = await api("/api/sessions/" + encodeURIComponent(id));
    const full = await r.json();
    titleEl.textContent = full.title || "(untitled)";
    renderMessages(full.messages);
  }

  async function newChat() {
    const r = await api("/api/sessions", { method: "POST", headers: { "Content-Type": "application/json" }, body: "{}" });
    const s = await r.json();
    sessions.unshift({ id: s.id, title: s.title, created_at: s.created_at, updated_at: s.updated_at, message_count: 0 });
    currentId = s.id;
    renderList();
    updateHeader();
    renderMessages([]);
    inputEl.focus();
  }

  function appendThinking() {
    const div = document.createElement("div");
    div.className = "msg assistant thinking";
    div.id = "thinking";
    div.textContent = "Thinking… (local agent running loop + tools)";
    msgsEl.appendChild(div);
    msgsEl.scrollTop = msgsEl.scrollHeight;
    return div;
  }

  // Streaming chat: POST returns SSE (text/event-stream).
  // The user bubble is appended optimistically FIRST and is never removed:
  // the server persists the prompt before running the agent, so even when
  // the run fails (provider down, 500, SSE error) the message stays in the
  // window and in storage. Success paths replace it via full renderMessages.
  async function sendPrompt() {
    const prompt = inputEl.value.trim();
    if (!prompt || sending) return;
    if (!currentId) await newChat();
    sending = true;
    sendBtn.disabled = true;
    inputEl.value = "";

    // Optimistic user bubble: visible immediately, kept on failure.
    const u = document.createElement("div");
    u.className = "msg user";
    u.innerHTML = `<div class="role">you</div><div class="body">${esc(prompt)}</div>`;
    msgsEl.appendChild(u);
    msgsEl.scrollTop = msgsEl.scrollHeight;
    appendThinking();

    // Live assistant bubble for deltas.
    let live = null;
    let liveBody = null;
    function ensureLive() {
      if (live) return;
      const t = document.getElementById("thinking");
      if (t) t.remove();
      live = document.createElement("div");
      live.className = "msg assistant";
      live.innerHTML = `<div class="role">assistant · streaming</div><div class="body"></div>`;
      liveBody = live.querySelector(".body");
      msgsEl.appendChild(live);
    }

    try {
      const resp = await fetch("/api/sessions/" + encodeURIComponent(currentId) + "/chat", {
        method: "POST",
        headers: { "Content-Type": "application/json", "Accept": "text/event-stream" },
        body: JSON.stringify({ prompt }),
      });
      if (!resp.ok) {
        let msg = resp.status + " " + resp.statusText;
        try { const j = await resp.json(); if (j.error) msg = j.error; } catch {}
        throw new Error(msg);
      }
      const ct = resp.headers.get("content-type") || "";
      if (!ct.includes("text/event-stream")) {
        // Fallback: plain JSON (stream disabled server-side).
        const j = await resp.json();
        const t = document.getElementById("thinking");
        if (t) t.remove();
        if (live) live.remove();
        titleEl.textContent = j.title || titleEl.textContent;
        renderMessages(j.messages);
        await loadSessions(false);
        return;
      }
      const reader = resp.body.getReader();
      const dec = new TextDecoder();
      let buf = "";
      let donePayload = null;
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
            ensureLive();
            // deltas are HTML-escaped progressively: keep raw then re-render lite.
            liveBody.dataset.raw = (liveBody.dataset.raw || "") + (payload.delta || "");
            liveBody.innerHTML = renderLite(liveBody.dataset.raw);
            msgsEl.scrollTop = msgsEl.scrollHeight;
          } else if (ev === "tool_start") {
            ensureLive();
            const d = document.createElement("div");
            d.className = "thinking";
            d.textContent = `Calling tool: ${payload.name || "tool"} …`;
            msgsEl.appendChild(d);
          } else if (ev === "done") {
            donePayload = payload;
          } else if (ev === "error") {
            throw new Error(payload.error || "chat failed");
          }
        }
      }
      const t = document.getElementById("thinking");
      if (t) t.remove();
      if (donePayload && donePayload.messages) {
        if (live) live.remove();
        // Remove intermediate tool_start hints, then full render.
        renderMessages(donePayload.messages);
        if (donePayload.title) titleEl.textContent = donePayload.title;
      }
      await loadSessions(false);
    } catch (e) {
      // Keep the optimistic user bubble above: the server already persisted
      // the prompt before running the agent, so the message is not lost.
      // Turn the thinking row into a permanent error record (drop its id so
      // the next send gets a fresh #thinking) and keep any partial stream.
      const t = document.getElementById("thinking");
      if (t) {
        t.removeAttribute("id");
        t.classList.remove("thinking");
        t.classList.add("msg", "assistant", "error");
        t.textContent = "Error: " + e.message + " — your message above is kept, fix the backend and retry.";
      } else {
        const d = document.createElement("div");
        d.className = "msg assistant error";
        d.textContent = "Error: " + e.message + " — your message above is kept, fix the backend and retry.";
        msgsEl.appendChild(d);
      }
      if (live && liveBody && live.isConnected) {
        liveBody.innerHTML += `<br><span class="thinking">(interrupted: ${esc(e.message)})</span>`;
      }
      msgsEl.scrollTop = msgsEl.scrollHeight;
      try { await loadSessions(false); } catch {}
    } finally {
      sending = false;
      sendBtn.disabled = false;
      inputEl.focus();
    }
  }

  sendBtn.onclick = sendPrompt;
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
    currentId = null;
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
