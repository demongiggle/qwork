// Untrusted network data never uses the assistant's widget or file renderers.
window.webPreview = (() => {
  function element(tag, text) {
    const node = document.createElement(tag);
    if (text != null) node.textContent = text;
    return node;
  }

  function size(bytes) {
    if (bytes < 1024) return bytes + " B";
    if (bytes < 1048576) return (bytes / 1024).toFixed(1) + " KiB";
    return (bytes / 1048576).toFixed(1) + " MiB";
  }

  function card(tool) {
    if (!tool._web) {
      tool._web = element("section");
      tool._web.className = "body web-preview";
      tool.append(tool._web);
    }
    return tool._web;
  }

  function progress(active, p) {
    const tool = active.find(t => t._toolName === "web_fetch" && t._toolId === p.id);
    if (!tool) return;
    const section = card(tool);
    const label = p.type ? p.type + " · " + size(p.read) + (p.total > 0 ? " of " + size(p.total) : "") : "Connecting…";
    const bar = element("progress");
    bar.setAttribute("aria-label", "Fetching web content");
    if (p.total > 0) { bar.max = p.total; bar.value = p.read; }
    section.replaceChildren(element("small", label), bar);
    if (p.sample) section.append(table(p.type, p.sample) || element("pre", p.sample));
  }

  function table(type, text) {
    if (!["text/csv", "text/tab-separated-values"].includes(type)) return;
    const separator = type === "text/csv" ? "," : "\t";
    const grid = element("table");
    let row = element("tr"), value = "", quoted = false;
    for (let i = 0; i <= text.length && grid.rows.length < 100; i++) {
      const ch = text[i] ?? "\n";
      if (i === text.length && !value && !row.cells.length) break;
      if (ch === '"') {
        if (quoted && text[i+1] === '"') { value += '"'; i++; }
        else quoted = !quoted;
      } else if (!quoted && (ch === separator || ch === "\n")) {
        if (row.cells.length < 32) row.append(element(grid.rows.length ? "td" : "th", value));
        value = "";
        if (ch === "\n") {
          grid.append(row);
          row = element("tr");
        }
      } else if (ch !== "\r") value += ch;
    }
    return grid;
  }

  function tree(key, value, depth = 0) {
    if (value === null || typeof value !== "object") return element("div", key + " = " + JSON.stringify(value));
    const node = element("details");
    const keys = Object.keys(value);
    node.append(element("summary", key + " · " + keys.length + (Array.isArray(value) ? " items" : " fields")));
    node.ontoggle = () => {
      if (!node.open || node.childElementCount > 1) return;
      if (depth >= 16) { node.append(element("small", "Depth limit reached")); return; }
      for (const k of keys.slice(0, 100)) node.append(tree(k, value[k], depth + 1));
      if (keys.length > 100) node.append(element("small", "Showing the first 100 entries"));
    };
    if (!depth) node.open = true;
    return node;
  }

  function formatted(type, source, mode, text) {
    if (mode === "structured" || type.includes("json")) {
      try { return tree("JSON", JSON.parse(text)); } catch { /* truncated or invalid */ }
    }
    if (mode !== "links" && mode !== "metadata") {
      if (type.includes("officedocument")) {
        const article = element("article");
        const parts = text.split(/^(?:word\/document|xl\/worksheets\/sheet\d+|ppt\/slides\/slide\d+)\.xml\n/m);
        article.append(element("small", parts.shift().trim()));
        for (const [i, body] of parts.entries()) {
          if (type.includes("spreadsheetml")) {
            article.append(element("strong", "Sheet " + (i+1)), table("text/tab-separated-values", body.trim()));
          } else {
            if (type.includes("presentationml")) article.append(element("strong", "Slide " + (i+1)));
            article.append(element("pre", body.trim()));
          }
        }
        return article;
      }
      const grid = table(type, text);
      if (grid) return grid;
      if ((type.includes("markdown") || /\.md$/i.test(source)) && window.markdownit) {
        const md = window.markdownit({html:false, linkify:false, maxNesting:20});
        // Suppress every remote resource and navigation, including Markdown images.
        md.renderer.rules.image = () => "";
        md.renderer.rules.link_open = md.renderer.rules.link_close = () => "";
        const article = element("article");
        article.innerHTML = md.render(text);
        return article;
      }
      if (/(javascript|yaml|toml|text\/x-)/.test(type) || /\.(js|ts|go|py|rs|java|cpp|yaml|yml|toml|css)$/i.test(source)) {
        const code = element("pre");
        const pattern = /\b(?:function|def|func|const|let|var|import|package|class|return|if|else|for|while|true|false|null|\d+)\b|#[^\n]*|\/\/[^\n]*/g;
        let pos = 0;
        for (const m of text.matchAll(pattern)) {
          if (code.childElementCount >= 1000) break;
          code.append(text.slice(pos, m.index), element("b", m[0]));
          pos = m.index + m[0].length;
        }
        code.append(text.slice(pos));
        return code;
      }
    }
    return element("pre", text);
  }

  function render(tool, result) {
    const meta = result?.web_preview;
    if (!meta) {
      if (tool._web && result?.ok === false) tool._web.replaceChildren(element("small", result.content));
      else tool._web?.remove();
      return;
    }
    const section = card(tool);
    const content = result.content || "";
    const source = content.split("\n",1)[0].replace(/^Source: /,"");
    let host = "", path = "";
    try { const url = new URL(source); host = url.hostname; path = url.pathname; } catch {}
    const url = /^[a-z0-9]{20,50}$/i.test(meta.token || "") ? "/api/web-preview/" + meta.token : "";
    if (meta.type === "application/pdf") {
      const row = element("div");
      row.className = "web-pdf";
      const label = element("div");
      let name = path.split("/").pop() || "Document.pdf";
      try { name = decodeURIComponent(name); } catch {}
      const pages = content.match(/^PDF: (\d+) pages?$/m)?.[1];
      label.append(element("strong", name), element("small", [
        host, "PDF", pages && pages + (pages === "1" ? " page" : " pages"), size(meta.size)
      ].filter(Boolean).join(" · ")));
      row.append(label);
      if (url) {
        const button = element("button", "View PDF pages");
        button.type = "button";
        button.onclick = async () => {
          button.disabled = true;
          try {
            const response = await fetch(url, {method:"HEAD"});
            if (!response.ok) throw Error();
            window.documentViewer.open("preview.pdf", url);
          } catch {
            button.replaceWith(element("small", "Preview expired. Fetch again or open the source."));
          } finally { button.disabled = false; }
        };
        row.append(button);
      }
      if (host && /^https?:\/\//i.test(source)) {
        const link = element("a", "Open source");
        link.target = "_blank";
        link.rel = "noopener noreferrer";
        link.href = source;
        row.append(link);
      }
      section.replaceChildren(row);
      return;
    }
    const details = element("details");
    details.append(element("summary", [host, meta.type, size(meta.size)].filter(Boolean).join(" · ")));
    const frame = element("div");
    frame.className = "web-content";
    details.append(frame);
    section.replaceChildren(details);
    if (meta.title) frame.append(element("strong", meta.title));
    if (meta.description) frame.append(element("p", meta.description));
    const text = content.split("[Untrusted web content]\n\n").slice(1).join("[Untrusted web content]\n\n");
    const unavailable = () => frame.append(element("small", "Preview expired or unavailable. Fetch the resource again."));
    if (url && meta.type.startsWith("image/")) {
      const image = element("img");
      image.alt = "Image from " + host;
      image.onerror = unavailable;
      image.loading = "lazy";
      image.src = url;
      frame.append(image);
    } else if (url && /^(audio|video)\//.test(meta.type)) {
      const player = element(meta.type.split("/")[0]);
      player.controls = true;
      player.preload = "none";
      player.onerror = unavailable;
      player.src = url;
      const info = element("small", "Load media to inspect duration");
      const load = element("button", "Load preview");
      load.type = "button";
      load.onclick = () => { player.preload = "metadata"; player.load(); load.remove(); };
      player.onloadedmetadata = () => {
        const dimensions = player.videoWidth ? player.videoWidth + " × " + player.videoHeight + " · " : "";
        info.textContent = dimensions + (Number.isFinite(player.duration) ? player.duration.toFixed(1) + " seconds" : "Media");
        load.remove();
        if (player.videoWidth && player.paused && !player.currentTime) player.currentTime = 0.01;
      };
      frame.append(player, load, info);
    }
    if (url && meta.mode === "preview" && !/^(image|audio|video)\//.test(meta.type)) {
      details.addEventListener("toggle", async () => {
        if (!details.open || details.dataset.loaded) return;
        details.dataset.loaded = "1";
        try {
          const response = await fetch(url);
          if (!response.ok) throw Error();
          frame.append(formatted(meta.type, path, meta.mode, await response.text()));
        } catch { unavailable(); }
      });
    } else if (text && (!url || !/^(audio|video|image)\//.test(meta.type))) frame.append(formatted(meta.type,path,meta.mode,text));
    details.open = Boolean(url) || meta.mode === "structured" || /csv|tab-separated|officedocument|zip/.test(meta.type);
  }
  return {progress, render};
})();
