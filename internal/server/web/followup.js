// Branch content lives on the server. Only collapsed tabs are browser-local.
function createFollowUps(api, toolUI = {}, refreshActivity = () => {}) {
  const bar = document.getElementById("follow-tabs");
  const tree = document.getElementById("follow-tree");
  const panels = document.getElementById("follow-panels");
  const popup = document.getElementById("follow-prompt");
  const question = popup.querySelector("textarea");
  const sendIcon = document.getElementById("btn-send").innerHTML;
  const cancelIcon = document.getElementById("btn-cancel").innerHTML;
  const tabs = new Set();
  let current, selected, source;
  const treeButtons = new Map();
  let home, hidden;
  const folded = [];

  function updateActivity(mainIDs) {
    const working = new Set(mainIDs);
    const mainBusy = working.has(current);
    for (const tab of tabs) {
      if (tab.controller) working.add(tab.id);
      tab.open.setAttribute("aria-busy", String(Boolean(tab.controller)));
    }
    home?.setAttribute("aria-busy", String(mainBusy));
    for (const [tab, button] of treeButtons) {
      button.setAttribute("aria-busy", String(tab ? Boolean(tab.controller) : mainBusy));
    }
    if (folded.length) {
      hidden.options[0].text = folded.some(tab => tab.controller) ? "Reopen… (working)" : "Reopen…";
      folded.forEach((tab, index) => {
        hidden.options[index + 1].text = (tab.controller ? "Working · " : "") + tab.open.title;
      });
    }
    return working;
  }

  function button(text, label, click) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = text;
    b.title = label;
    b.setAttribute("aria-label", label);
    b.onclick = click;
    return b;
  }

  function enterToSend(event) {
    if (event.key === "Enter" && !event.shiftKey && !event.isComposing) {
      event.preventDefault();
      event.target.form.requestSubmit();
    }
  }

  function select(id, tab = null) {
    if (tab?.folded) fold(tab, false);
    current = id;
    if (selected !== tab) documentViewer.close();
    selected = tab;
    panels.parentElement.classList.toggle("in-follow-up", Boolean(tab));
    home = button("Main chat", "Main chat", () => select(id));
    home.setAttribute("aria-pressed", String(!tab));
    bar.replaceChildren(home);
    hidden = document.createElement("select");
    hidden.setAttribute("aria-label", "Reopen follow-up");
    hidden.add(new Option("Reopen…", ""));
    folded.length = 0;
    for (const item of tabs) {
      item.panel.hidden = item !== tab;
      if (item.id !== id) continue;
      if (item.folded) {
        folded.push(item);
        hidden.add(new Option(item.open.title, String(folded.length)));
        continue;
      }
      item.open.setAttribute("aria-pressed", String(item === tab));
      bar.append(item.group);
    }
    if (folded.length) {
      hidden.onchange = () => {
        const item = folded[Number(hidden.value) - 1];
        if (item) select(id, item);
      };
      bar.append(hidden);
    }
    refreshActivity();
    bar.parentElement.hidden = bar.children.length === 1;
    if (tab) {
      tab.group.scrollIntoView({block: "nearest", inline: "nearest"});
      tab.input.focus({preventScroll: true});
    }
  }

  // Draw from card centers after layout so wrapped questions and uneven subtrees align.
  const treeLayout = new ResizeObserver(() => {
    if (!tree.open) return;
    const lines = tree.querySelector("nav svg");
    const origin = lines.getBoundingClientRect();
    const paths = [];
    for (const [tab, child] of treeButtons) {
      if (!tab || !child.isConnected) continue;
      const parent = child.parentElement.parentElement.previousElementSibling;
      const from = parent.getBoundingClientRect();
      const to = child.getBoundingClientRect();
      const x = from.right - origin.left, y = from.top + from.height / 2 - origin.top;
      const end = to.left - origin.left, bottom = to.top + to.height / 2 - origin.top;
      const mid = (x + end) / 2;
      const path = document.createElementNS(lines.namespaceURI, "path");
      path.setAttribute("d", `M${x} ${y} C${mid} ${y} ${mid} ${bottom} ${end} ${bottom}`);
      if (child.parentElement.matches(":has([aria-current])")) path.classList.add("current-path");
      paths.push(path);
    }
    lines.replaceChildren(...paths);
  });

  tree.onclose = () => {
    treeLayout.disconnect();
    treeButtons.clear();
    tree.querySelector("nav").replaceChildren();
  };
  document.getElementById("show-tree").onclick = () => {
    const id = current;
    const nodes = new Map();
    function node(tab) {
      const item = document.createElement("li");
      const label = tab ? tab.open.title : "Main chat";
      const open = button("", label, () => {
        tree.close();
        select(id, tab);
        if (!tab) document.getElementById("input").focus({preventScroll: true});
      });
      const text = document.createElement("span");
      text.textContent = label;
      const meta = document.createElement("span");
      meta.className = "tree-meta";
      meta.textContent = tab ? `Branch ${nodes.size + 1}` : "Origin";
      open.append(meta, text);
      open.classList.toggle("folded", Boolean(tab?.folded));
      if (tab === selected) open.setAttribute("aria-current", "true");
      if (tab?.folded || tab === selected) {
        const status = document.createElement("small");
        status.textContent = tab?.folded ? "Hidden" : "Current";
        meta.append(status);
        open.setAttribute("aria-label", label + (tab?.folded ? " (reopen hidden tab)" : " (current)"));
      }
      treeButtons.set(tab, open);
      item.append(open);
      return item;
    }

    const root = node(null);
    const list = document.createElement("ul");
    list.append(root);
    // Index first so restored children can precede their parents.
    const parents = new Map();
    for (const tab of tabs) {
      if (tab.id !== id) continue;
      const item = node(tab);
      nodes.set(tab, item);
      if (tab.branchID) parents.set(tab.branchID, item);
    }
    for (const [tab, item] of nodes) {
      const parent = parents.get(tab.parentID) || root;
      let children = parent.querySelector(":scope > ul");
      if (!children) {
        children = document.createElement("ul");
        parent.append(children);
      }
      children.append(item);
    }
    const canvas = document.createElement("div");
    const lines = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    lines.setAttribute("aria-hidden", "true");
    canvas.append(lines, list);
    tree.querySelector("nav").replaceChildren(canvas);
    treeLayout.observe(canvas);
    for (const card of treeButtons.values()) treeLayout.observe(card);
    refreshActivity();
    tree.showModal();
    const active = tree.querySelector("[aria-current]");
    active.focus({preventScroll: true});
    active.scrollIntoView({block: "center", inline: "center"});
  };

  function fold(tab, value) {
    tab.folded = value;
    if (!tab.branchID) return;
    const key = "qwork.fold." + tab.branchID;
    try {
      if (value) localStorage.setItem(key, "1");
      else localStorage.removeItem(key);
    } catch { /* The server still retains the branch. */ }
  }

  function attach(div, id, index, reply, parentID = "") {
    const icon = button("", "Ask a follow-up", () => {
      source = {id, index, reply, parentID};
      question.value = "";
      popup.showModal();
      question.focus();
    });
    icon.className = "follow-icon";
    icon.innerHTML = '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 18H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2h-9l-5 4zM8 10h8m-4-4v8"/></svg>';
    div.append(icon);
  }

  popup.addEventListener("close", () => { source = null; });
  popup.querySelector("button").onclick = () => popup.close();
  question.onkeydown = enterToSend;
  popup.querySelector("form").onsubmit = event => {
    event.preventDefault();
    const prompt = question.value.trim();
    if (!prompt) return;
    const {id, index, reply, parentID} = source;
    popup.close();
    const tab = createTab(id, index, reply, parentID, prompt);
    select(id, tab);
    ask(tab, prompt);
  };

  function createTab(id, index, reply, parentID, prompt, branchID = "") {
    const panel = document.createElement("section");
    panel.className = "follow-panel";
    panel.innerHTML = `<details class="follow-source"><summary>Original reply</summary><div></div></details>
      <div class="follow-messages" aria-live="polite"></div>
      <form><textarea aria-label="Continue follow-up" rows="2" placeholder="Continue this follow-up…"></textarea>
      <div class="composer-actions">
        <button type="button" class="btn-cancel" aria-label="Stop" title="Stop" disabled>${cancelIcon}</button>
        <button type="submit" class="btn-send" aria-label="Send" title="Send (Enter)">${sendIcon}</button>
      </div></form>`;
    panel.querySelector(".follow-source div").textContent = reply;
    const group = document.createElement("div");
    const input = panel.querySelector("textarea");
    const tab = {id, index, group, panel, input, parentID, branchID, revision: 0};
    try { tab.folded = branchID && localStorage.getItem("qwork.fold." + branchID) === "1"; } catch {}
    tab.open = button(prompt, prompt, () => select(id, tab));
    group.append(tab.open, button("×", "Hide follow-up: " + prompt, () => {
      fold(tab, true);
      select(id, selected === tab ? null : selected);
    }));
    input.onkeydown = enterToSend;
    input.form.onsubmit = event => {
      event.preventDefault();
      if (tab.controller) return tab.steering?.submit();
      const value = input.value.trim();
      if (!value) return;
      input.value = "";
      ask(tab, value);
    };
    tabs.add(tab);
    panels.append(panel);
    return tab;
  }

  function appendUser(messages, text) {
    const user = document.createElement("div");
    user.className = "msg user";
    user.textContent = text;
    messages.append(user);
    return user;
  }

  function appendAssistant(messages) {
    const answer = document.createElement("div");
    answer.className = "msg assistant";
    const body = document.createElement("div");
    body.className = "body";
    answer.append(body);
    messages.append(answer);
    return {answer, body};
  }

  function renderSavedTurn(list, id, branchID, index, turn) {
    const source = fileSource(id, turn.snapshot);
    const shownImages = new Set();
    if (turn.messages?.length) {
      const callById = new Map();
      for (const m of turn.messages) {
        if (m.tool_calls) {
          for (const tc of m.tool_calls) {
            if (tc.id) callById.set(tc.id, tc);
          }
        }
      }
      let lastAssistant = null;
      for (const m of turn.messages) {
        if (m.internal || m.role === "system") continue;
        if (m.role === "user") {
          appendUser(list, m.content || "");
        } else if (m.role === "tool" && toolUI.renderToolMessage) {
          list.append(toolUI.renderToolMessage(m, callById, fileSource(id, m.snapshot || turn.snapshot), shownImages));
        } else if (m.role === "assistant") {
          if (m.tool_calls?.length && !m.content?.trim()) continue;
          const {answer, body} = appendAssistant(list);
          renderAssistant(body, m.content || "", {sessionId: source, shownImages});
          lastAssistant = answer;
        }
      }
      if (turn.answer) {
        if (!lastAssistant) {
          const {answer, body} = appendAssistant(list);
          renderAssistant(body, turn.answer, {sessionId: source, shownImages});
          lastAssistant = answer;
        }
        attach(lastAssistant, id, index, turn.answer, branchID);
        return false;
      }
      const {body} = appendAssistant(list);
      body.textContent = "No saved answer.";
      return true;
    }
    appendUser(list, turn.question);
    const {answer, body} = appendAssistant(list);
    if (turn.answer) {
      renderAssistant(body, turn.answer, {sessionId: source, shownImages});
      attach(answer, id, index, turn.answer, branchID);
      return false;
    }
    body.textContent = "No saved answer.";
    return true;
  }

  async function restore(id, messages) {
    const rows = await (await api("/api/sessions/" + encodeURIComponent(id) + "/follow-up")).json();
    if (current !== id) return;
    const byID = new Map(rows.map(row => [row.id, row]));
    for (const row of rows) {
      const reply = row.parent_id ? byID.get(row.parent_id)?.turns[row.index]?.answer : messages[row.index]?.content;
      if (!row.turns.length || !reply) continue;
      let tab = [...tabs].find(t => t.id === id && t.branchID === row.id);
      if (tab?.controller) continue;
      if (!tab) tab = createTab(id, row.index, reply, row.parent_id, row.turns[0].question, row.id);
      if (tab.revision === row.turns.length && !tab.interrupted) continue;
      const list = tab.panel.querySelector(".follow-messages");
      list.replaceChildren();
      tab.revision = row.turns.length;
      tab.interrupted = false;
      row.turns.forEach((turn, index) => {
        if (renderSavedTurn(list, id, row.id, index, turn)) {
          tab.interrupted = true;
        }
      });
    }
    select(id, selected);
  }

  async function ask(tab, prompt) {
    const {panel, id, input} = tab;
    let snapshot;
    const messages = panel.querySelector(".follow-messages");
    const send = input.form.querySelector(".btn-send");
    const cancel = input.form.querySelector(".btn-cancel");
    appendUser(messages, prompt);
    const thinking = document.createElement("div");
    thinking.className = "msg assistant thinking";
    thinking.textContent = "Thinking…";
    messages.append(thinking);
    messages.scrollTop = messages.scrollHeight;
    tab.controller = new AbortController();
    refreshActivity();
    const updateAction = () => updateComposerAction(input, send, cancel, tab.controller && tab);
    input.oninput = updateAction;
    updateAction();
    cancel.onclick = () => tab.controller?.abort();

    let live = null;
    let text = "";
    let frame = 0;
    let tool = null;
    let buffer = "";

    const isPinned = () => messages.scrollHeight - messages.scrollTop - messages.clientHeight < 64;
    const shownImages = new Set();
    function stopTool(state, payload = null) {
      if (!tool) return;
      const cur = tool;
      tool = null;
      toolUI.finishToolCard?.(cur, state, payload, id, shownImages);
    }
    function paint() {
      frame = 0;
      if (live) {
        const pinned = isPinned();
        renderAssistant(live.body, text, {streaming: true, sessionId: id, shownImages});
        if (pinned) messages.scrollTop = messages.scrollHeight;
      }
    }
    function finishBubble() {
      if (!live) return;
      cancelAnimationFrame(frame);
      frame = 0;
      renderAssistant(live.body, text, {sessionId: id, shownImages});
      live = null;
      text = "";
    }

    try {
      const res = await api("/api/sessions/" + encodeURIComponent(id) + "/follow-up", {
        method: "POST", headers: {"Content-Type": "application/json"},
        body: JSON.stringify({index: tab.index, prompt, parent_id: tab.parentID, branch_id: tab.branchID, revision: tab.revision}),
        signal: tab.controller.signal
      });
      tab.steering = createSteering(api, id, res, input, cancel, updateAction, prompt => {
        input.value = [prompt, input.value].filter(Boolean).join("\n");
      });
      updateAction();
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
      while (true) {
        const {value, done} = await reader.read();
        if (done) throw new Error("Response ended early.");
        const lines = (buffer + value).split("\n");
        buffer = lines.pop();
        for (const line of lines) {
          if (!line.trim()) continue;
          const part = JSON.parse(line);
          if (part.snapshot) snapshot = part.snapshot;
          if (part.branch_id) {
            tab.branchID = part.branch_id;
            tab.revision++;
            if (tab.folded) fold(tab, true);
            continue;
          }
          if (part.error) throw new Error(part.error);
          const pinned = isPinned();
          if (part.steer) {
            tab.steering?.applied();
            finishBubble();
            appendUser(messages, part.steer);
            messages.append(thinking);
            if (pinned) messages.scrollTop = messages.scrollHeight;
            continue;
          }
          if (part.tool_start) {
            finishBubble();
            stopTool("done");
            thinking.remove();
            if (toolUI.startToolCard) {
              tool = toolUI.startToolCard(part.tool_start);
              messages.append(tool);
            }
            if (pinned) messages.scrollTop = messages.scrollHeight;
            continue;
          }
          if (part.tool_approval) {
            if (toolUI.attachToolApproval?.(tool, id, part.tool_approval) && pinned) {
              messages.scrollTop = messages.scrollHeight;
            }
            continue;
          }
          if (part.tool_end) {
            stopTool(part.tool_end.ok ? "done" : "failed", part.tool_end);
            messages.append(thinking);
            if (pinned) messages.scrollTop = messages.scrollHeight;
            continue;
          }
          if (part.answer) {
            thinking.remove();
            stopTool("done");
            cancelAnimationFrame(frame);
            frame = 0;
            if (!live) live = appendAssistant(messages);
            renderAssistant(live.body, part.answer, {sessionId: fileSource(id, snapshot), shownImages});
            attach(live.answer, id, tab.revision - 1, part.answer, tab.branchID);
            live = null;
            text = "";
            if (pinned) messages.scrollTop = messages.scrollHeight;
            return;
          }
          if (part.delta) {
            if (!live) {
              thinking.remove();
              live = appendAssistant(messages);
            }
            text += part.delta;
            if (!frame) frame = requestAnimationFrame(paint);
          }
        }
      }
    } catch (err) {
      tab.interrupted = true;
      cancelAnimationFrame(frame);
      frame = 0;
      thinking.remove();
      if (live) {
        if (text) renderAssistant(live.body, text, {sessionId: id, shownImages});
        else live.answer.remove();
        live = null;
      }
      stopTool(err.name === "AbortError" ? "cancelled" : "failed");
      const {answer, body} = appendAssistant(messages);
      answer.classList.add(err.name === "AbortError" ? "cancelled" : "error");
      body.textContent = err.name === "AbortError" ? "Stopped." : err.message;
      if (!input.value && !tab.steering?.hasPending()) input.value = prompt;
    } finally {
      cancelAnimationFrame(frame);
      stopTool("cancelled");
      tab.steering?.close();
      tab.steering = null;
      tab.controller = null;
      refreshActivity();
      cancel.onclick = null;
      input.oninput = null;
      updateAction();
    }
  }

  return {attach, select, restore, updateActivity, branch: () => selected?.branchID, active: () => Boolean(selected), remove(id) {
    for (const tab of tabs) if (tab.id === id) {
      tab.controller?.abort();
      fold(tab, false);
      tabs.delete(tab);
      tab.panel.remove();
    }
    select(null);
  }};
}

function updateComposerAction(input, send, cancel, active, creating = false) {
  const steer = Boolean(active && input.value.trim());
  cancel.disabled = !active || steer;
  send.hidden = creating || Boolean(active && !steer);
  send.disabled = send.hidden || (steer && (!active.steering || active.steering.sending));
  send.setAttribute("aria-label", steer ? "Steer" : "Send");
  send.title = steer ? "Steer (Enter)" : "Send (Enter)";
}

// Keep pending instructions with this stream, including while its tab is hidden.
// The stream can acknowledge an instruction before its POST returns.
function createSteering(api, id, response, input, cancel, updateAction, restore) {
  const run = response.headers.get("X-Qwork-Run");
  if (!run) return null;
  let sending = false;
  const notice = document.createElement("span");
  notice.className = "steer-status";
  notice.setAttribute("role", "status");
  cancel.parentElement.after(notice);
  const pending = [];
  let closed = false;

  function show(visible) {
    notice.hidden = !visible;
  }

  function update() {
    notice.textContent = pending.length ? "Queued for the next step · " + pending.join(" · ") : "";
  }

  async function submit() {
    const prompt = input.value.trim();
    if (!prompt || closed || notice.hidden || sending) return;
    sending = true;
    input.value = "";
    input.dispatchEvent(new Event("input"));
    input.focus();
    pending.push(prompt);
    update();
    try {
      await api("/api/sessions/" + encodeURIComponent(id) + "/steer", {
        method: "POST", headers: {"Content-Type": "application/json"},
        body: JSON.stringify({run, prompt})
      });
    } catch (err) {
      if (!closed && pending.at(-1) === prompt) {
        pending.pop();
        restore(prompt);
        notice.textContent = err.message;
      }
    } finally {
      sending = false;
      if (!closed) updateAction();
    }
  }

  return {show, submit, get sending() { return sending; }, hasPending: () => pending.length > 0, applied() {
    pending.shift();
    update();
  }, close() {
    closed = true;
    notice.remove();
    if (pending.length) restore(pending.join("\n"));
  }};
}
