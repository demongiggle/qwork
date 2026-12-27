// Adapt completed UI operations to anonymous counters. This observer never
// awaits the server on a chat/file/settings path. Abandoned turns are weakly
// held and only a successful reply flushes their tool events.
(() => {
  const turns = new WeakMap();
  function state(run) {
    if (!turns.has(run)) turns.set(run, {pending: [], completed: []});
    return turns.get(run);
  }

  function published(events, path, key) {
    if (/\.pdf$/i.test(path)) events.push(["publish_pdf", key]);
    if (/\.xlsx$/i.test(path)) events.push(["publish_xlsx", key]);
  }

  function reply({run, id, index, files = [], tab, tabs, view}) {
    const turn = [id, tab?.branchID, index];
    const events = [];
    if (tab) {
      const parent = tab.parentID && [...tabs].find(t => t.branchID === tab.parentID);
      events.push([parent?.parentID ? "deep" : tab.parentID ? "nested" : "followup", turn]);
    } else {
      events.push(["chat", turn]);
    }
    if (view.querySelector("qwork-widget")) events.push(["widget", turn]);
    if (view.querySelector('iframe[title="Mermaid diagram"]')) events.push(["mermaid", turn]);
    let spreadsheet = false;
    for (const {file, origin} of files) {
      if (origin?.ask) {
        events.push([/\.pdf$/i.test(origin.ask) ? "ask_pdf" : "ask", [id, origin.ask]]);
        continue;
      }
      const key = [id, file.name, file.size, file.lastModified];
      events.push(["upload", key]);
      if (origin?.drop) events.push(["drop", key]);
      spreadsheet ||= /\.(xlsx|csv)$/i.test(file.name);
    }
    for (const {name, path} of state(run).completed) {
      const key = path ? [id, tab?.branchID, path] : turn;
      switch (name) {
        case "web_search": case "web_fetch":
          events.push([name, turn]);
          break;
        case "save_tool":
          if (path) events.push([name, path]);
          break;
        case "generate_svg": case "generate_docx": case "edit_docx":
          events.push([name, key]);
          break;
        case "create_artifact": case "save_artifact_version":
          events.push(name === "create_artifact" ? ["save", key] : ["version", [turn, path]]);
          published(events, path, key);
          break;
      }
    }
    turns.delete(run);
    if (spreadsheet && events.some(([a]) => a === "generate_svg")) events.push(["visualize", turn]);
    if (spreadsheet && events.some(([a]) => a === "publish_pdf")) events.push(["report", turn]);
    return events;
  }

  function collect(kind, data) {
    switch (kind) {
      case "tool_start": {
        // Tool results arrive in proposal order, including parallel reads.
        const {name, args} = data.tool;
        let path;
        if (["generate_svg", "generate_docx", "edit_docx", "save_tool", "create_artifact", "save_artifact_version"].includes(name)) {
          try {
            const arg = JSON.parse(args);
            path = arg.filename || arg.path || arg.name;
          } catch {}
        }
        state(data.run).pending.push({name, path});
        return [];
      }
      case "tool_end": {
        const turn = state(data.run);
        const call = turn.pending.shift();
        if (data.tool.ok && call?.name === data.tool.name) turn.completed.push(call);
        return [];
      }
      case "reply": return reply(data);
      case "preview": return [[data.name.split(".").pop().toLowerCase(), data.key]];
      case "save": case "version": {
        const events = [[kind, data.ID]];
        published(events, data.Path, data.ID);
        return events;
      }
      case "restore": case "restore_tool": return [[kind, data]];
      case "theme": return [["theme", "theme"]];
      case "model": return data.before.provider !== data.after.provider || data.before.model !== data.after.model
        ? [["model", "model"]] : [];
      default: return [];
    }
  }

  async function encode([action, identity]) {
    const bytes = new TextEncoder().encode(JSON.stringify(identity));
    const hash = await crypto.subtle.digest("SHA-256", bytes);
    const key = Array.from(new Uint8Array(hash, 0, 16), b => b.toString(16).padStart(2, "0")).join("");
    return {action, key};
  }

  // Keep responses in submission order. A failed request cannot poison
  // later updates. Only the action and a fixed-size digest leave the page.
  let queue = Promise.resolve();
  function sync(events) {
    queue = queue.then(async () => {
      const options = {signal: AbortSignal.timeout(5000)};
      if (events.length) {
        options.method = "POST";
        options.headers = {"Content-Type": "application/json"};
        options.body = JSON.stringify(await Promise.all(events.map(encode)));
      }
      const res = await fetch("/api/achievements", options);
      if (res.ok) window.dispatchEvent(new CustomEvent("qwork:progress", {
        detail: {progress: await res.json(), notify: events.length > 0}
      }));
    }).catch(() => {});
  }
  globalThis.qworkActivity = (kind, data) => {
    try {
      const events = collect(kind, data);
      if (events.length || kind === "refresh") sync(events);
    } catch { /* Optional progress must never interrupt an operation. */ }
  };
})();
