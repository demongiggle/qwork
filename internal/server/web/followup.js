// Main reply/prompt indexes refer to raw messages. Branch indexes refer to saved turns.
function mainTimeline(messages) {
  const turns = [];
  for (const element of messages) {
    if (element.classList.contains("user")) {
      const question = element.dataset.question || "Attachments";
      const promptIndex = element.dataset.promptIndex !== undefined ? Number(element.dataset.promptIndex) : undefined;
      turns.push({question, element, promptIndex, interrupted: true});
    } else if (turns.length && element.dataset.replyIndex !== undefined) {
      const turn = turns.at(-1);
      turn.index = Number(element.dataset.replyIndex);
      turn.interrupted = false;
    }
  }
  return turns;
}

function timelineLanes(main, tabs, selected, selectedTurn) {
  const root = {tab: null, turns: main, start: 0, children: []};
  const branches = tabs.map(tab => ({tab, turns: tab.turns, children: []}));
  const byID = new Map(branches.map(lane => [lane.tab.branchID, lane]));
  for (const lane of branches) {
    const {parentID, index, kind} = lane.tab;
    const parent = parentID ? byID.get(parentID) : root;
    if (!parent) continue;
    const isEdit = kind === "edit";
    const match = isEdit
      ? (parent === root
        ? parent.turns.findIndex(turn => turn.promptIndex === index)
        : parent.turns.findIndex(turn => turn.index === index))
      : parent.turns.findIndex(turn => turn.index === index);
    if (match < 0) continue;
    lane.parent = parent;
    lane.isEdit = isEdit;
    lane.fork = isEdit ? match - 1 : match;
    parent.children.push(lane);
  }
  const lanes = [];
  function place(lane) {
    lane.column = lanes.length;
    lanes.push(lane);
    // Later forks stay closer to the trunk so connectors don't cross older lanes.
    lane.children.sort((a, b) => b.fork - a.fork);
    for (const child of lane.children) {
      child.start = lane.start + child.fork + 1;
      place(child);
    }
  }
  place(root);
  let lane = lanes.find(item => item.tab === selected) || root;
  lane.highlight = lane.turns[selectedTurn] ? selectedTurn : lane.turns.length - 1;
  while (lane.parent) {
    lane.parent.highlight = lane.fork;
    lane = lane.parent;
  }
  return lanes;
}

function timelineConnector(lane) {
  let origin = lane;
  while (origin.parent && origin.fork < 0) origin = origin.parent;
  if (origin.parent) return {kind: "branch", from: origin.parent};
  if (lane.parent) return {kind: "edit-root", from: lane.parent};
  return null;
}

function selectionAssistantMessage(selection, isEligible) {
  if (!selection || selection.isCollapsed || !selection.rangeCount) return null;
  if (!String(selection.toString() || "").trim()) return null;
  const range = selection.getRangeAt(0);
  const toElement = node => (node?.nodeType === 1 ? node : node?.parentElement || null);
  const prevBefore = node => {
    let cur = node;
    while (cur && !cur.previousSibling) cur = cur.parentNode;
    return cur?.previousSibling || null;
  };
  let startNode = range.startContainer;
  if (startNode?.nodeType === 1 && startNode.childNodes?.length) {
    startNode = startNode.childNodes[range.startOffset] || startNode;
  }
  let endNode = range.endContainer;
  if (range.endOffset === 0 && endNode !== range.startContainer) {
    endNode = prevBefore(endNode) || endNode;
  } else if (endNode?.nodeType === 1 && range.endOffset > 0 && endNode.childNodes?.length) {
    endNode = endNode.childNodes[range.endOffset - 1] || endNode;
  }
  const startMsg = toElement(startNode)?.closest?.(".msg.assistant");
  const endMsg = toElement(endNode)?.closest?.(".msg.assistant");
  if (!startMsg || startMsg !== endMsg || !isEligible(startMsg)) return null;
  const body = startMsg.querySelector?.(".body");
  if (!body) return null;
  const inBody = node => Boolean(node && (node === body || body.contains?.(node)));
  if (!inBody(startNode) && !inBody(endNode)) {
    const wrapsBody = Boolean(startNode?.contains?.(body));
    const spansBody = typeof body.compareDocumentPosition === "function" &&
      Boolean(body.compareDocumentPosition(startNode) & 2) &&
      Boolean(body.compareDocumentPosition(endNode) & 4);
    if (!wrapsBody && !spansBody) return null;
  }
  return startMsg;
}

function selectionPopupPosition(selectionRect, popupSize, viewport, bounds = null) {
  if (!selectionRect || (!selectionRect.width && !selectionRect.height)) return null;
  const pad = 8;
  const gap = 8;
  const area = bounds || {top: 0, bottom: viewport.height, left: 0, right: viewport.width};
  if (selectionRect.bottom <= area.top || selectionRect.top >= area.bottom) return null;
  const minTop = Math.max(pad, area.top + 4);
  const maxBottom = Math.min(viewport.height - pad, area.bottom - 4);
  let left = selectionRect.left + selectionRect.width / 2 - popupSize.width / 2;
  left = Math.max(pad, Math.min(viewport.width - popupSize.width - pad, left));
  const above = selectionRect.top - popupSize.height - gap;
  const below = selectionRect.bottom + gap;
  let top;
  if (above >= minTop) top = above;
  else if (below + popupSize.height <= maxBottom) top = below;
  else top = Math.max(minTop, Math.min(above, Math.max(minTop, maxBottom - popupSize.height)));
  return {left: Math.round(left), top: Math.round(top)};
}

// Branch content lives on the server. Only collapsed tabs are browser-local.
function createFollowUps(api, toolUI = {}, refreshActivity = () => {}) {
  const bar = document.getElementById("follow-tabs");
  const tree = document.getElementById("follow-tree");
  const panels = document.getElementById("follow-panels");
  const popup = document.getElementById("follow-prompt");
  const popupSelection = popup.querySelector(".follow-selection");
  const selectionPopup = document.getElementById("follow-selection-popup");
  const question = popup.querySelector("textarea");
  const editPopup = document.getElementById("edit-prompt");
  const editInput = editPopup?.querySelector("textarea");
  const editFilesEl = editPopup?.querySelector(".follow-attachments");
  const editNoteEl = editPopup?.querySelector(".follow-submit small");
  const sendIcon = document.getElementById("btn-send").innerHTML;
  const cancelIcon = document.getElementById("btn-cancel").innerHTML;
  const attachIcon = document.getElementById("btn-attach").innerHTML;
  const tabs = new Set();
  const followTargets = new WeakMap();
  let current, selected, selectedTurn, source, editSource;
  let selectionTarget = null;
  let selectionFrame = 0;
  let pointerDown = false;
  let popupPressed = false;
  let mainBusy = false;
  let home, hidden;
  const folded = [];

  function hideSelectionPopup() {
    if (selectionFrame) {
      cancelAnimationFrame(selectionFrame);
      selectionFrame = 0;
    }
    selectionTarget = null;
    if (selectionPopup) selectionPopup.hidden = true;
  }

  function openFollowUp(target, selectedText = "") {
    hideSelectionPopup();
    const selection = String(selectedText || "").trim();
    source = {...target, selection};
    if (popupSelection) {
      popupSelection.textContent = selection;
      popupSelection.hidden = !selection;
    }
    question.placeholder = selection ? "Ask about this selection…" : "Ask about this reply…";
    question.value = "";
    popupDraft.clear();
    popup.showModal();
    toolUI.picker().activate(target.id, {parentID: target.parentID}, popup);
    question.focus();
  }

  function updateActivity(mainIDs) {
    const working = new Set(mainIDs);
    if (!selected && !mainBusy && working.has(current)) selectedTurn = undefined;
    mainBusy = working.has(current);
    for (const tab of tabs) {
      if (tab.controller) working.add(tab.id);
      tab.open.setAttribute("aria-busy", String(Boolean(tab.controller)));
    }
    home?.setAttribute("aria-busy", String(mainBusy));
    if (tree.open) drawTimeline();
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

  // One attach draft per composer (a follow-up tab or the new-tab popup).
  // Chips are rendered by the main chat UI through toolUI.chip.
  function fileDraft(list, input, attachBtn, dropZone = null, canAttach = () => true, onStatus = () => {}) {
    const draft = {files: []};
    const picker = document.createElement("input");
    picker.type = "file";
    picker.multiple = true;
    picker.hidden = true;
    (attachBtn.closest("form") || document.body).appendChild(picker);
    function render() {
      attachBtn.disabled = !canAttach();
      list.replaceChildren(...draft.files.map(entry => toolUI.chip?.(entry.file.name, entry.url, () => {
        draft.files.splice(draft.files.indexOf(entry), 1);
        if (entry.url) URL.revokeObjectURL(entry.url);
        onStatus("");
        render();
      }, entry.file.name, entry.file)).filter(Boolean));
    }
    function add(files) {
      if (!files.length) return false;
      if (!canAttach()) {
        onStatus("Wait for this follow-up to finish before attaching files.");
        return "busy";
      }
      if (files.length + draft.files.length > 16) {
        onStatus("Choose up to 16 files.");
        return "full";
      }
      for (const file of files) {
        draft.files.push({file, url: file.type.startsWith("image/") ? URL.createObjectURL(file) : ""});
      }
      onStatus("");
      render();
      input.focus();
      return true;
    }
    attachBtn.onclick = () => picker.click();
    picker.onchange = () => {
      const files = [...picker.files];
      picker.value = "";
      add(files);
    };
    input.addEventListener("paste", event => {
      const files = event.clipboardData?.files;
      if (!files?.length) return;
      event.preventDefault();
      add([...files]);
    });
    if (dropZone) {
      dropZone.addEventListener("dragover", event => {
        if (!event.dataTransfer.types.includes("Files")) return;
        event.preventDefault();
        event.stopPropagation();
        event.dataTransfer.dropEffect = canAttach() ? "copy" : "none";
        dropZone.classList.toggle("dragging-files", canAttach());
      });
      dropZone.addEventListener("dragleave", event => {
        if (!dropZone.contains(event.relatedTarget)) dropZone.classList.remove("dragging-files");
      });
      dropZone.addEventListener("drop", event => {
        dropZone.classList.remove("dragging-files");
        if (!event.dataTransfer.types.includes("Files")) return;
        event.preventDefault();
        event.stopPropagation();
        add([...event.dataTransfer.files]);
      });
    }
    draft.add = add;
    draft.notify = onStatus;
    draft.render = render;
    draft.clear = () => {
      for (const entry of draft.files) if (entry.url) URL.revokeObjectURL(entry.url);
      draft.files = [];
      onStatus("");
      render();
    };
    draft.take = () => {
      const files = draft.files;
      draft.files = [];
      onStatus("");
      render();
      return files;
    };
    draft.restore = files => {
      draft.files = files;
      render();
    };
    render();
    return draft;
  }

  async function refreshTabContext(tab) {
    if (!tab?.contextEl) return;
    const req = ++tab.contextReq;
    const params = new URLSearchParams();
    if (tab.id) params.set("session", tab.id);
    if (tab.branchID) params.set("branch", tab.branchID);
    try {
      const data = await (await api("/api/context?" + params.toString())).json();
      if (tab.contextReq === req) renderContextMeter(tab.contextEl, data);
    } catch {
      if (tab.contextReq === req) renderContextMeter(tab.contextEl, null);
    }
  }

  function select(id, tab = null) {
    hideSelectionPopup();
    if (tab?.folded) fold(tab, false);
    if (current !== id || selected !== tab) selectedTurn = undefined;
    current = id;
    if (selected !== tab) documentViewer.close();
    selected = tab;
    if (!popup.open && !editPopup?.open) toolUI.picker().activate(id, tab);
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
    toolUI.onCacheChange?.();
    if (tab) {
      tab.group.scrollIntoView({block: "nearest", inline: "nearest"});
      tab.input.focus({preventScroll: true});
      refreshTabContext(tab);
    }
  }

  const nav = tree.querySelector("nav");
  tree.onclose = () => nav.replaceChildren();

  function drawTimeline(center = false) {
    const messages = document.getElementById("messages");
    const main = mainTimeline(messages.querySelectorAll(":scope > .msg, :scope > .stream-view > .msg"));
    if (!main.length) {
      const empty = document.createElement("p");
      empty.textContent = "Your prompts will appear here after you send a message.";
      nav.replaceChildren(empty);
      if (center) tree.showModal();
      return;
    }
    const lanes = timelineLanes(main, [...tabs].filter(tab => tab.id === current), selected, selectedTurn);
    const canvas = document.createElement("div");
    const headings = document.createElement("div");
    headings.className = "lane-headings";
    const lines = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    lines.setAttribute("aria-hidden", "true");
    canvas.append(headings, lines);
    const width = 232, height = 68, header = 42;
    const top = lanes.some(lane => timelineConnector(lane)?.kind === "edit-root") ? 18 : 0;
    const x = lane => lane.column * width + 20;
    const y = row => header + top + row * height + height / 2;
    if (lanes.length > 1) canvas.style.width = lanes.length * width + "px";
    canvas.style.setProperty("--lane-width", lanes.length === 1 ? "100%" : width + "px");
    headings.style.height = header + "px";
    let rows = 0, active;
    function path(d, highlighted) {
      const line = document.createElementNS(lines.namespaceURI, "path");
      line.setAttribute("d", d);
      if (highlighted) line.classList.add("current-path");
      lines.append(line);
    }

    for (const lane of lanes) {
      const {tab, turns, start, column, highlight} = lane;
      const name = tab ? (tab.kind === "edit" ? "Edited " : "Follow-up ") + column : "Main chat";
      const heading = document.createElement("strong");
      heading.textContent = name + (tab?.folded ? " · Hidden" : tab === selected ? " · Current" : "");
      headings.append(heading);
      rows = Math.max(rows, start + turns.length);
      const connector = timelineConnector(lane);
      if (connector?.kind === "branch") {
        const mid = y(start) - height / 2;
        path(`M${x(connector.from)} ${y(start - 1)} V${mid - 10} q0 10 10 10 H${x(lane) - 10} q10 0 10 10 V${y(start)}`, highlight !== undefined);
      } else if (connector?.kind === "edit-root") {
        const arch = header + 14;
        path(`M${x(connector.from)} ${y(0)} V${arch + 10} q0 -10 10 -10 H${x(lane) - 10} q10 0 10 10 V${y(0)}`, highlight !== undefined);
      }
      if (turns.length > 1) path(`M${x(lane)} ${y(start)} V${y(start + turns.length - 1)}`, false);
      if (highlight > 0) path(`M${x(lane)} ${y(start)} V${y(start + highlight)}`, true);

      turns.forEach((turn, i) => {
        const last = i === turns.length - 1;
        const busy = last && (tab ? Boolean(tab.controller) : mainBusy);
        const interrupted = !busy && Boolean(turn.interrupted);
        const status = busy ? "Working" : interrupted ? "Interrupted" : "";
        const label = [name, "Turn " + (i + 1), turn.question, status, tab?.folded && "Reopen hidden tab"].filter(Boolean).join(" · ");
        const open = button("", label, () => {
          tree.close();
          select(current, tab);
          selectedTurn = i;
          if (!tab) document.getElementById("input").focus({preventScroll: true});
          turn.element.scrollIntoView({block: "start", inline: "nearest"});
        });
        open.style.left = column * width + "px";
        open.style.top = y(start + i) - 23 + "px";
        open.classList.toggle("current-path", i <= highlight);
        open.classList.toggle("interrupted", interrupted);
        open.setAttribute("aria-busy", String(busy));
        const dot = document.createElement("span");
        dot.className = "tree-meta";
        const preview = document.createElement("span");
        if (interrupted) {
          const flag = document.createElement("b");
          flag.textContent = "Interrupted · ";
          preview.append(flag);
        }
        preview.insertAdjacentHTML("beforeend", renderTopicPreview(turn.question));
        open.append(dot, preview);
        if (tab === selected && i === highlight) {
          open.setAttribute("aria-current", "true");
          active = open;
        }
        canvas.append(open);
      });
    }
    canvas.style.height = header + top + rows * height + "px";
    const focused = [...nav.querySelectorAll("button")].indexOf(document.activeElement);
    nav.replaceChildren(canvas);
    if (center) {
      tree.showModal();
      active?.focus({preventScroll: true});
      active?.scrollIntoView({block: "center", inline: "center"});
    } else if (focused >= 0) {
      canvas.querySelectorAll("button")[focused]?.focus({preventScroll: true});
    }
  }
  document.getElementById("show-tree").onclick = () => {
    hideSelectionPopup();
    drawTimeline(true);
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
    const target = {id, index, reply, parentID};
    followTargets.set(div, target);
    const icon = button("", "Ask a follow-up", () => openFollowUp(target));
    icon.className = "follow-icon";
    icon.innerHTML = '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 18H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2h-9l-5 4zM8 10h8m-4-4v8"/></svg>';
    div.append(icon);
  }

  function visibleSelectionRect(range, bounds) {
    const raw = typeof range.getClientRects === "function" ? [...range.getClientRects()] : [];
    const visible = raw.filter(r => (r.width > 0 || r.height > 0) && r.bottom > bounds.top && r.top < bounds.bottom);
    if (visible.length) {
      const left = Math.min(...visible.map(r => r.left));
      const right = Math.max(...visible.map(r => r.right));
      const top = Math.min(...visible.map(r => r.top));
      const bottom = Math.max(...visible.map(r => r.bottom));
      return {left, right, top, bottom, width: right - left, height: bottom - top};
    }
    const rect = range.getBoundingClientRect?.();
    if (!rect || (!rect.width && !rect.height)) return null;
    return rect;
  }

  function updateSelectionPopup() {
    selectionFrame = 0;
    if (!selectionPopup) return;
    if (document.querySelector("dialog:modal")) return hideSelectionPopup();
    const sel = window.getSelection?.();
    const msg = selectionAssistantMessage(sel, el => followTargets.has(el));
    if (!msg || !msg.isConnected || msg.closest("[hidden]")) return hideSelectionPopup();
    const target = followTargets.get(msg);
    const range = sel.getRangeAt(0);
    const container = msg.closest("#messages, .follow-messages");
    const viewport = {width: window.innerWidth, height: window.innerHeight};
    const bounds = container ? container.getBoundingClientRect() : {top: 0, bottom: viewport.height, left: 0, right: viewport.width};
    if (!bounds.width || !bounds.height) return hideSelectionPopup();
    const selRect = visibleSelectionRect(range, bounds);
    if (!selRect) return hideSelectionPopup();
    const selectedText = String(sel.toString() || "").trim();
    if (!selectedText) return hideSelectionPopup();
    selectionTarget = {...target, selection: selectedText};
    selectionPopup.hidden = false;
    const popupRect = selectionPopup.getBoundingClientRect();
    const pos = selectionPopupPosition(selRect, {width: popupRect.width, height: popupRect.height}, viewport, bounds);
    if (!pos) return hideSelectionPopup();
    selectionPopup.style.left = pos.left + "px";
    selectionPopup.style.top = pos.top + "px";
  }

  function scheduleSelectionPopup() {
    if (!selectionPopup || selectionFrame) return;
    selectionFrame = requestAnimationFrame(updateSelectionPopup);
  }

  if (selectionPopup) {
    selectionPopup.addEventListener("pointerdown", () => {
      popupPressed = true;
    });
    selectionPopup.addEventListener("mousedown", event => {
      event.preventDefault();
    });
    selectionPopup.addEventListener("click", () => {
      popupPressed = false;
      const target = selectionTarget;
      if (!target) return hideSelectionPopup();
      openFollowUp(target, target.selection);
    });
    document.addEventListener("pointerdown", event => {
      if (selectionPopup.contains(event.target)) return;
      pointerDown = true;
      hideSelectionPopup();
    });
    window.addEventListener("pointerup", () => {
      if (popupPressed) {
        setTimeout(() => {
          if (!popupPressed) return;
          popupPressed = false;
          scheduleSelectionPopup();
        }, 0);
      }
      if (!pointerDown) return;
      pointerDown = false;
      scheduleSelectionPopup();
    });
    window.addEventListener("pointercancel", () => {
      popupPressed = false;
      pointerDown = false;
    });
    document.addEventListener("selectionchange", () => {
      if (popupPressed) return;
      const sel = window.getSelection?.();
      if (!sel || sel.isCollapsed || !sel.toString().trim()) {
        hideSelectionPopup();
        return;
      }
      if (!pointerDown) scheduleSelectionPopup();
    });
    document.addEventListener("keydown", event => {
      if (event.key === "Escape" && !selectionPopup.hidden) hideSelectionPopup();
    });
    document.addEventListener("scroll", () => {
      if (!selectionPopup.hidden) scheduleSelectionPopup();
    }, {capture: true, passive: true});
    window.addEventListener("resize", () => {
      if (!selectionPopup.hidden) scheduleSelectionPopup();
    });
  }

  function attachEdit(div, id, index, promptText = "", attachments = [], parentID = "", fileOrigin = id) {
    if (!editPopup || div.querySelector(".edit-icon")) return;
    const icon = button("", "Edit prompt", () => {
      hideSelectionPopup();
      editSource = {id, index, promptText, attachments: attachments || [], parentID, fileOrigin};
      editInput.value = promptText;
      editFilesEl.replaceChildren();
      if (editSource.attachments.length) {
        toolUI.showSentFiles?.(editFilesEl, editSource.attachments, fileOrigin);
      }
      editNoteEl.textContent = editSource.attachments.length
        ? "Existing attachments are kept · Opens in a new tab"
        : "Opens in a new tab";
      editPopup.showModal();
      toolUI.picker().activate(id, {parentID}, editPopup);
      editInput.focus();
      editInput.setSelectionRange(editInput.value.length, editInput.value.length);
    });
    icon.className = "edit-icon";
    icon.innerHTML = '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M15 5l4 4M3 21l5-1L21 7a2.83 2.83 0 0 0-4-4L4 16z"/></svg>';
    div.append(icon);
  }

  for (const modal of [popup, editPopup]) {
    modal?.addEventListener("close", () => toolUI.picker().activate(current, selected));
  }
  const popupStatus = popup.querySelector(".attach-status");
  const popupDraft = fileDraft(popup.querySelector(".follow-attachments"), question, popup.querySelector(".btn-attach"), popup, () => true, msg => { popupStatus.textContent = msg; });

  popup.addEventListener("close", () => {
    popupDraft.clear();
    if (popupSelection) {
      popupSelection.hidden = true;
      popupSelection.textContent = "";
    }
    question.placeholder = "Ask about this reply…";
    source = null;
  });
  popup.querySelector("button").onclick = () => popup.close();
  question.onkeydown = enterToSend;
  popup.querySelector("form").onsubmit = async event => {
    event.preventDefault();
    const prompt = question.value.trim();
    if (!prompt && !popupDraft.files.length) return;
    if (!await toolUI.picker().readyToSend() || !popup.open) return;
    const modelChoice = toolUI.picker().draftChoice();
    const {id, index, reply, parentID, selection = ""} = source;
    const files = popupDraft.take();
    popup.close();
    const tab = createTab(id, index, reply, parentID, prompt || files[0].file.name, "", "", selection);
    tab.modelChoice = modelChoice;
    select(id, tab);
    ask(tab, prompt, files);
  };

  if (editPopup) {
    editPopup.addEventListener("close", () => { editFilesEl.replaceChildren(); editSource = null; });
    editPopup.querySelector("button").onclick = () => editPopup.close();
    editInput.onkeydown = enterToSend;
    editPopup.querySelector("form").onsubmit = async event => {
      event.preventDefault();
      if (!editSource || !await toolUI.picker().readyToSend() || !editPopup.open) return;
      const modelChoice = toolUI.picker().draftChoice();
      const prompt = editInput.value.trim();
      const {id, index, promptText, attachments, parentID} = editSource;
      if (!prompt && !attachments.length) return;
      editPopup.close();
      const label = prompt || attachments[0]?.split("/").pop() || "Attachments";
      const original = promptText || attachments[0]?.split("/").pop() || "Attachments";
      const inheritedSelection = index === 0 && parentID
        ? ([...tabs].find(t => t.id === id && t.branchID === parentID)?.selection || "")
        : "";
      const tab = createTab(id, index, original, parentID, label, "", "edit", inheritedSelection);
      tab.modelChoice = modelChoice;
      select(id, tab);
      ask(tab, prompt, [], attachments);
    };
  }

  function createTab(id, index, reply, parentID, prompt, branchID = "", kind = "", selection = "") {
    const isEdit = kind === "edit";
    const panel = document.createElement("section");
    panel.className = "follow-panel";
    panel.innerHTML = `${selection ? '<details class="follow-source follow-source-selection" open><summary>Selected text</summary><div></div></details>' : ""}<details class="follow-source"><summary>${isEdit ? "Original prompt" : "Original reply"}</summary><div></div></details>
      <div class="follow-messages" aria-live="polite"></div>
      <form><div class="follow-attachments" aria-label="Selected files"></div><textarea aria-label="Continue follow-up" rows="2" placeholder="Continue this follow-up…"></textarea>
      <div class="composer-actions">
        <button type="button" class="btn-attach" aria-label="Attach files" title="Attach files">${attachIcon}</button>
        ${contextMeterMarkup()}
        <button type="button" class="btn-cancel" aria-label="Stop" title="Stop" disabled>${cancelIcon}</button>
        <button type="submit" class="btn-send" aria-label="Send" title="Send (Enter)">${sendIcon}</button>
      </div><span class="attach-status" role="status"></span></form>`;
    if (selection) panel.querySelector(".follow-source-selection div").textContent = selection;
    panel.querySelector(".follow-source:not(.follow-source-selection) div").textContent = reply;
    const group = document.createElement("div");
    if (isEdit) group.dataset.kind = "edit";
    const input = panel.querySelector("textarea");
    const contextEl = panel.querySelector(".context-meter");
    renderContextMeter(contextEl, null);
    const tab = {id, index, kind, selection, group, panel, input, contextEl, contextReq: 0, parentID, branchID, revision: 0, turns: []};
    const attachStatus = panel.querySelector(".attach-status");
    tab.draft = fileDraft(panel.querySelector(".follow-attachments"), input, panel.querySelector(".btn-attach"), panel, () => !tab.controller, msg => { attachStatus.textContent = msg; });
    try { tab.folded = branchID && localStorage.getItem("qwork.fold." + branchID) === "1"; } catch {}
    tab.open = button(prompt, (isEdit ? "Edited: " : "") + prompt, () => select(id, tab));
    group.append(tab.open, button("×", "Hide tab: " + prompt, () => {
      fold(tab, true);
      select(id, selected === tab ? null : selected);
    }));
    input.onkeydown = enterToSend;
    input.form.onsubmit = async event => {
      event.preventDefault();
      if (tab.controller) return tab.steering?.submit();
      if (!await toolUI.picker().readyToSend() || selected !== tab || tab.controller) return;
      if (!tab.branchID) tab.modelChoice = toolUI.picker().draftChoice();
      const value = input.value.trim();
      if (!value && !tab.draft.files.length) return;
      input.value = "";
      ask(tab, value, tab.draft.take());
    };
    tabs.add(tab);
    panels.append(panel);
    return tab;
  }

  function appendUser(messages, text) {
    const user = document.createElement("div");
    renderPrompt(user, text);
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
      let firstUser, lastAssistant;
      for (const m of turn.messages) {
        if (m.internal || m.role === "system") continue;
        if (m.role === "user") {
          const user = appendUser(list, m.content || "");
          const msgSource = fileSource(id, m.snapshot || turn.snapshot);
          toolUI.showSentFiles?.(user, m.attachments, msgSource);
          if (!firstUser) {
            firstUser = user;
            attachEdit(user, id, index, m.content || turn.question || "", m.attachments || [], branchID, msgSource);
          }
        } else if (m.role === "tool" && toolUI.renderToolMessage) {
          toolUI.appendTool(list, toolUI.renderToolMessage(m, callById, fileSource(id, m.snapshot || turn.snapshot), shownImages));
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
        return firstUser || lastAssistant;
      }
      const {answer, body} = appendAssistant(list);
      body.textContent = "No saved answer.";
      return firstUser || answer;
    }
    const user = appendUser(list, turn.question);
    attachEdit(user, id, index, turn.question || "", [], branchID, source);
    const {answer, body} = appendAssistant(list);
    if (turn.answer) {
      renderAssistant(body, turn.answer, {sessionId: source, shownImages});
      attach(answer, id, index, turn.answer, branchID);
      return user;
    }
    body.textContent = "No saved answer.";
    return user;
  }

  async function restore(id, messages) {
    const rows = await (await api("/api/sessions/" + encodeURIComponent(id) + "/follow-up")).json();
    if (current !== id) return;
    const byID = new Map(rows.map(row => [row.id, row]));
    for (const row of rows) {
      const isEdit = row.kind === "edit";
      const anchor = row.parent_id ? byID.get(row.parent_id)?.turns[row.index] : messages[row.index];
      if (!row.turns.length || !anchor) continue;
      const sourceText = isEdit
        ? ((row.parent_id ? anchor.question : anchor.content) || "Attachments")
        : (row.parent_id ? anchor.answer : anchor.content);
      if (!isEdit && !sourceText) continue;
      let tab = [...tabs].find(t => t.id === id && t.branchID === row.id);
      if (tab?.controller) continue;
      if (!tab) {
        const first = row.turns[0];
        const attachment = first.messages?.find(m => m.attachments?.length)?.attachments[0];
        tab = createTab(id, row.index, sourceText, row.parent_id, first.question || attachment?.split("/").pop() || "", row.id, row.kind || "", row.selection || "");
      }
      if (tab.revision === row.turns.length && !tab.interrupted) continue;
      const list = tab.panel.querySelector(".follow-messages");
      list.replaceChildren();
      tab.revision = row.turns.length;
      tab.interrupted = false;
      tab.turns = row.turns.map((turn, index) => {
        const element = renderSavedTurn(list, id, row.id, index, turn);
        if (!turn.answer) tab.interrupted = true;
        const usage = (turn.messages || []).filter(m => m.role === "assistant").map(m => m.usage || {});
        return {index, element, usage, question: turn.question || turn.messages?.find(m => m.attachments?.length)?.attachments[0]?.split("/").pop() || "Attachments", interrupted: !turn.answer};
      });
    }
    select(id, selected);
  }

  async function ask(tab, prompt, files = [], preservedAttachments = []) {
    const {panel, id, input} = tab;
    let snapshot;
    const messages = panel.querySelector(".follow-messages");
    const send = input.form.querySelector(".btn-send");
    const cancel = input.form.querySelector(".btn-cancel");
    const turn = {
      question: prompt || files[0]?.file.name || preservedAttachments[0]?.split("/").pop() || "Attachments",
      element: appendUser(messages, prompt),
      usage: [],
    };
    if (files.length) {
      toolUI.showSentFiles?.(turn.element, files.map(entry => entry.file.name), id, files);
    } else if (preservedAttachments.length) {
      toolUI.showSentFiles?.(turn.element, preservedAttachments, id);
    }
    if (selected === tab) selectedTurn = undefined;
    tab.turns.push(turn);
    const waiting = document.createElement("div");
    waiting.className = "msg assistant waiting";
    waiting.textContent = "Waiting for a response…";
    messages.append(waiting);
    messages.scrollTop = messages.scrollHeight;
    tab.controller = new AbortController();
    if (!tab.branchID && selected === tab) toolUI.picker().setStarting(true);
    refreshActivity();
    const updateAction = () => updateComposerAction(input, send, cancel, tab.controller && tab);
    input.oninput = updateAction;
    updateAction();
    tab.draft?.render();
    cancel.onclick = () => tab.controller?.abort();

    let accepted = false;
    let restored = false;
    let live = null;
    let text = "";
    let frame = 0;
    const svgPreviews = toolUI.createSVGPreviews?.(messages, waiting);
    const activeTools = [];
    let buffer = "";

    const isPinned = () => messages.scrollHeight - messages.scrollTop - messages.clientHeight < 64;
    const shownImages = new Set();
    function stopTool(state, payload = null) {
      // Tool results arrive in proposal order, including parallel reads.
      while (activeTools.length) {
        const cur = activeTools.shift();
        toolUI.finishToolCard?.(cur, state, payload, id, shownImages);
        if (payload) break;
      }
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
      const meta = {index: tab.index, prompt, parent_id: tab.parentID, branch_id: tab.branchID, revision: tab.revision};
      if (!tab.branchID && tab.modelChoice) meta.model_choice = tab.modelChoice;
      if (!tab.branchID && tab.kind) meta.kind = tab.kind;
      if (!tab.branchID && tab.selection) meta.selection = tab.selection;
      let body = JSON.stringify(meta);
      const headers = files.length ? undefined : {"Content-Type": "application/json"};
      if (files.length) {
        body = new FormData();
        for (const [name, value] of Object.entries(meta)) body.append(name, name === "model_choice" ? JSON.stringify(value) : String(value));
        for (const entry of files) body.append("files", entry.file);
      }
      const res = await api("/api/sessions/" + encodeURIComponent(id) + "/follow-up", {
        method: "POST", headers,
        body,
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
            accepted = true;
            tab.branchID = part.branch_id;
            if (selected === tab && !popup.open && !editPopup?.open) toolUI.picker().activate(id, tab);
            const turnAttachments = part.attachments?.length ? part.attachments : preservedAttachments;
            const promptSource = fileSource(id, part.snapshot);
            if (part.attachments?.length) {
              turn.element.querySelector(".sent-files")?.remove();
              toolUI.showSentFiles?.(turn.element, part.attachments, promptSource);
            }
            turn.index = tab.revision++;
            attachEdit(turn.element, id, turn.index, prompt, turnAttachments, tab.branchID, promptSource);
            if (tab.folded) fold(tab, true);
            continue;
          }
          if (part.usage) {
            turn.usage = Array.isArray(part.usage) ? part.usage.map(u => u || {}) : [];
            continue;
          }
          if (part.error) throw new Error(part.error);
          const pinned = isPinned();
          if (part.thinking) {
            waiting.textContent = "Thinking…";
            continue;
          }
          if (part.context) {
            renderContextMeter(tab.contextEl, part.context);
            continue;
          }
          if (part.compacted) {
            if (part.compacted.context) renderContextMeter(tab.contextEl, part.compacted.context);
            tab.compactedNotice = formatCompactionNotice(part.compacted);
            tab.draft?.notify(tab.compactedNotice);
            continue;
          }
          if (part.steer) {
            tab.steering?.applied();
            finishBubble();
            waiting.textContent = "Waiting for a response…";
            appendUser(messages, part.steer);
            if (!activeTools.length) messages.append(waiting);
            if (pinned) messages.scrollTop = messages.scrollHeight;
            continue;
          }
          if (part.web_progress) {
            webPreview.progress(activeTools, part.web_progress);
            if (pinned) messages.scrollTop = messages.scrollHeight;
            continue;
          }
          if (part.svg_preview) {
            svgPreviews?.update(part.svg_preview);
            if (pinned) messages.scrollTop = messages.scrollHeight;
            continue;
          }
          if (part.tool_start) {
            globalThis.qworkActivity?.("tool_start", {run: turn, tool: part.tool_start});
            finishBubble();
            waiting.textContent = "Waiting for a response…";
            waiting.remove();
            if (toolUI.startToolCard) {
              const tool = toolUI.startToolCard(part.tool_start);
              activeTools.push(tool);
              toolUI.appendTool(messages, tool);
            }
            if (pinned) messages.scrollTop = messages.scrollHeight;
            continue;
          }
          if (part.tool_approval) {
            if (toolUI.attachToolApproval?.(activeTools[0], id, part.tool_approval) && pinned) {
              messages.scrollTop = messages.scrollHeight;
            }
            continue;
          }
          if (part.tool_end) {
            globalThis.qworkActivity?.("tool_end", {run: turn, tool: part.tool_end});
            svgPreviews?.finish(part.tool_end);
            stopTool(part.tool_end.ok ? "done" : "failed", part.tool_end);
            if (!activeTools.length) messages.append(waiting);
            if (pinned) messages.scrollTop = messages.scrollHeight;
            continue;
          }
          if (part.answer) {
            waiting.remove();
            waiting.textContent = "Waiting for a response…";
            cancelAnimationFrame(frame);
            frame = 0;
            if (!live) live = appendAssistant(messages);
            renderAssistant(live.body, part.answer, {sessionId: fileSource(id, snapshot), shownImages});
            attach(live.answer, id, tab.revision - 1, part.answer, tab.branchID);
            globalThis.qworkActivity?.("reply", {run: turn, id, index: turn.index, tab, tabs, view: live.body});
            toolUI.onCacheChange?.();
            live = null;
            text = "";
            if (pinned) messages.scrollTop = messages.scrollHeight;
            return;
          }
          if (part.delta) {
            if (!live) {
              waiting.remove();
              live = appendAssistant(messages);
            }
            text += part.delta;
            if (!frame) frame = requestAnimationFrame(paint);
          }
        }
      }
    } catch (err) {
      turn.interrupted = tab.interrupted = true;
      cancelAnimationFrame(frame);
      frame = 0;
      waiting.remove();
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
      if (!accepted && files.length && !tab.draft.files.length) { tab.draft.restore(files); restored = true; }
    } finally {
      cancelAnimationFrame(frame);
      svgPreviews?.clear();
      stopTool("cancelled");
      tab.steering?.close();
      tab.steering = null;
      tab.controller = null;
      if (!tab.branchID && selected === tab) toolUI.picker().setStarting(false);
      refreshActivity();
      cancel.onclick = null;
      input.oninput = null;
      updateAction();
      tab.draft?.notify(tab.compactedNotice || "");
      tab.compactedNotice = "";
      tab.draft?.render();
      refreshTabContext(tab);
      if (!restored) for (const entry of files) if (entry.url) URL.revokeObjectURL(entry.url);
    }
  }

  return {attach, attachEdit, select, restore, updateActivity, refreshContext() { if (selected) refreshTabContext(selected); }, activeUsage() { return selected ? selected.turns.flatMap(t => t.usage || []) : []; }, attachFiles(files) { return selected?.draft?.add(files) === true; }, branch: () => selected?.branchID, active: () => Boolean(selected), remove(id) {
    for (const tab of tabs) if (tab.id === id) {
      tab.controller?.abort();
      tab.draft?.clear();
      fold(tab, false);
      tabs.delete(tab);
      tab.panel.remove();
    }
    select(null);
  }};
}

function contextMeterMarkup() {
  return `<button type="button" class="context-meter" data-state="unknown" aria-label="Context availability unavailable">
    <svg class="context-ring" viewBox="0 0 20 20" width="18" height="18" aria-hidden="true">
      <circle class="context-track" cx="10" cy="10" r="7.5"/>
      <circle class="context-arc" cx="10" cy="10" r="7.5"/>
    </svg>
    <span class="context-pct" hidden></span>
    <span class="context-tooltip" role="tooltip"></span>
  </button>`;
}

function formatCompactTokens(n) {
  const num = Math.max(0, Math.round(Number(n) || 0));
  if (num >= 1_000_000) return (num / 1_000_000).toFixed(1).replace(/\.0$/, "") + "M";
  if (num >= 100_000) return Math.round(num / 1_000) + "K";
  if (num >= 1_000) return (num / 1_000).toFixed(1).replace(/\.0$/, "") + "K";
  return String(num);
}

function formatCompactionNotice(info) {
  const base = info?.mode === "summary"
    ? "Summarized earlier turns to free context"
    : "Compacted older tool outputs to free context";
  const saved = Number(info?.saved_tokens) || 0;
  return saved > 0 ? `${base} (~${formatCompactTokens(saved)} tokens freed)` : base;
}

function renderContextMeter(el, info) {
  if (!el) return;
  const pctEl = el.querySelector(".context-pct");
  const tipEl = el.querySelector(".context-tooltip");
  if (!info || !info.known || !(info.context_window > 0)) {
    el.dataset.state = "unknown";
    el.style.setProperty("--ctx-ratio", "0");
    if (pctEl) {
      pctEl.hidden = true;
      pctEl.textContent = "";
    }
    const headline = "Context availability unavailable";
    const detail = "This provider doesn’t report context window info for this model.";
    if (tipEl) {
      tipEl.replaceChildren();
      const title = document.createElement("strong");
      title.textContent = headline;
      tipEl.append(title, document.createTextNode(detail));
    }
    el.setAttribute("aria-label", headline + ". " + detail);
    return;
  }
  const pct = Math.max(0, Math.min(100, Math.round(Number(info.remaining_percent) || 0)));
  el.dataset.state = pct <= 10 ? "low" : pct <= 25 ? "warn" : "ok";
  el.style.setProperty("--ctx-ratio", String(pct / 100));
  const prefix = info.estimated ? "~" : "";
  const used = Math.max(0, Number(info.used_tokens) || 0);
  const limit = Number(info.context_window);
  const left = Math.max(0, limit - used);
  if (pctEl) {
    pctEl.hidden = false;
    pctEl.textContent = prefix + pct + "%";
  }
  const headline = `${prefix}${pct}% context available`;
  const detail = `${prefix}${formatCompactTokens(used)} / ${formatCompactTokens(limit)} tokens used (${formatCompactTokens(left)} left)`;
  if (tipEl) {
    tipEl.replaceChildren();
    const title = document.createElement("strong");
    title.textContent = headline;
    tipEl.append(title, document.createTextNode(detail));
  }
  el.setAttribute("aria-label", headline + ". " + detail);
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
