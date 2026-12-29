window.renderAssistant = (() => {
  const video = /\.(mp4|m4v|webm|ogv)$/i;
  const audio = /\.(mp3|m4a|wav|ogg|flac)$/i;
  const mediaExt = /\.(png|jpe?g|gif|webp|avif|svg|mp4|m4v|webm|ogv|mp3|m4a|wav|ogg|flac)$/i;

  // Resolve a chat link/image target to a validated workspace-relative path,
  // or null when it is not a local workspace file (remote URL, anchor, ...).
  // A leading "workspace/" (and optional "<sessionId>/") segment is dropped:
  // files live in workspace/<sessionId>/, and models sometimes write the folder
  // name into the path.
  function workspacePath(target, sessionId) {
    if (!target || target.startsWith("#") || target.startsWith("/api/")) return null;
    if (/^[a-z][a-z0-9+.-]*:/i.test(target) || target.startsWith("//")) return null;
    let path;
    try { path = decodeURIComponent(target.replace(/^\.\//, "")); } catch { return null; }
    if (path.startsWith("/workspace/")) path = path.slice("/workspace/".length);
    else if (path.startsWith("/")) return null;
    const parts = path.split("/");
    if (parts[0] === "workspace" && parts.length > 1) parts.shift();
    if (sessionId && parts[0] === (sessionId.id || sessionId) && parts.length > 1) parts.shift();
    if (!parts.length || /[\\:\x00-\x1f]/.test(path) || parts.some(p => !p || p === "." || p === "..")) return null;
    return parts.join("/");
  }

  function sessionBase(sessionId) {
    if (sessionId?.snapshot) return "/api/vault/snapshots/" + encodeURIComponent(sessionId.snapshot);
    return sessionId ? "/api/sessions/" + encodeURIComponent(sessionId) : null;
  }

  function filesURL(path, sessionId) {
    const base = sessionBase(sessionId);
    if (!base) return null;
    return base + "/files/" + path.split("/").map(encodeURIComponent).join("/");
  }

  function mediaURL(path, sessionId) {
    const base = sessionBase(sessionId);
    if (!base) return null;
    return base + "/media/" + path.split("/").map(encodeURIComponent).join("/");
  }

  function downloadLink(label, target, sessionId) {
    const path = workspacePath(target, sessionId);
    const href = path ? filesURL(path, sessionId) : null;
    if (!href) return null;
    const text = markdown.utils.escapeHtml(label || path.split("/").pop());
    return `<a href="${markdown.utils.escapeHtml(href)}" download>${text}</a>`;
  }

  function media(label, target, sessionId) {
    let url;
    const remote = /^https:\/\//i.test(target);
    if (remote) {
      try { url = new URL(target); } catch { return null; }
      if (url.username || url.password) return null;
      const link = document.createElement("a");
      link.href = url.href;
      link.target = "_blank";
      link.rel = "noopener noreferrer";
      link.textContent = "Open external media: " + (label || url.hostname);
      return link;
    } else {
      const path = workspacePath(target, sessionId);
      const href = path ? mediaURL(path, sessionId) : null;
      if (!href) return null;
      url = new URL(href, location.origin);
    }
    const kind = video.test(url.pathname) ? "video" : audio.test(url.pathname) ? "audio" : "img";
    const el = document.createElement(kind);
    if (kind === "img") {
      el.alt = label;
      el.loading = "lazy";
      el.referrerPolicy = "no-referrer";
    } else {
      el.controls = true;
      el.preload = "metadata";
      el.setAttribute("aria-label", label || kind);
    }
    el.addEventListener("error", () => {
      const path = workspacePath(target, sessionId);
      const href = path ? filesURL(path, sessionId) : null;
      if (href) {
        // Media failed to load (missing or unsupported type): offer the file
        // as a download instead of a dead label.
        const link = document.createElement("a");
        link.href = href;
        link.download = "";
        link.textContent = "Download " + (label || path.split("/").pop());
        link.className = "file-download";
        el.replaceWith(link);
        return;
      }
      const failure = document.createElement("span");
      failure.textContent = "Could not load " + (label || target);
      el.replaceWith(failure);
    }, { once: true });
    if (!remote) {
      el.src = url.href;
      return el;
    }
    const load = document.createElement("button");
    load.type = "button";
    load.textContent = "Load " + (label || kind) + " from " + url.host;
    load.onclick = () => { load.replaceWith(el); el.src = url.href; };
    return load;
  }

  // A sandboxed frame can only resize or dismiss its own preview.
  window.addEventListener("message", event => {
    if (event.origin !== "null") return;
    if (event.data === "qwork:escape") {
      const frame = document.querySelector(".frame-preview:modal > iframe");
      if (frame && frame.contentWindow === event.source) frame.parentElement.close();
      return;
    }
    if (!Number.isFinite(event.data?.qworkHeight)) return;
    for (const frame of document.querySelectorAll("iframe.rich-frame")) {
      if (frame.contentWindow === event.source) {
        frame.style.height = Math.min(720, Math.max(64, Math.ceil(event.data.qworkHeight))) + "px";
        break;
      }
    }
  });

  function richFrame(language, source) {
    const frame = document.createElement("iframe");
    const diagram = language === "mermaid";
    frame.title = diagram ? "Mermaid diagram" : "Interactive widget";
    frame.className = "rich-frame";
    frame.setAttribute("sandbox", "allow-scripts");
    frame.referrerPolicy = "no-referrer";
    const nonce = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, "0")).join("");
    const policy = "default-src 'none'; base-uri 'none'; form-action 'none'; img-src data:; style-src 'unsafe-inline'; script-src " +
      (diagram ? "'nonce-" + nonce + "'" : "'unsafe-inline'");
    const head = `<!doctype html><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="${policy}"><style>body{margin:8px;font:16px system-ui,sans-serif}svg,canvas,img{max-width:100%}pre{white-space:pre-wrap}</style>
      <script nonce="${nonce}">
        addEventListener("keydown", event => {
          if (event.key === "Escape" && !event.defaultPrevented) parent.postMessage("qwork:escape", "*");
        });
        addEventListener("DOMContentLoaded", () => {
          new ResizeObserver(() => parent.postMessage({qworkHeight: document.body.offsetHeight + 20}, "*")).observe(document.body);
        });
      </script>`;
    if (diagram) {
      const escaped = document.createElement("pre");
      escaped.textContent = source;
      frame.srcdoc = head + `<pre id="source">${escaped.innerHTML}</pre><script nonce="${nonce}" src="/mermaid-12.4.1.min.js"></script>
        <script nonce="${nonce}">
          (async () => {
            const source = document.getElementById("source");
            try {
              mermaid.initialize({ startOnLoad: false, securityLevel: "strict", suppressErrorRendering: true });
              const { svg } = await mermaid.render("diagram", source.textContent);
              const output = document.createElement("div");
              output.innerHTML = svg;
              source.replaceWith(output);
            } catch {
              source.before("Could not render this Mermaid diagram.");
            }
          })();
        </script>`;
    } else {
      frame.srcdoc = head + source;
    }
    return frame;
  }

  // Keep the iframe mounted in the same dialog when it enters the top layer.
  // Moving it to another parent would reload the widget and discard its state.
  function framePreview(language, source) {
    const slot = document.createElement("div");
    const dialog = document.createElement("dialog");
    dialog.className = "frame-preview";
    dialog.open = true;
    const frame = richFrame(language, source);
    dialog.setAttribute("aria-label", frame.title);
    const actions = document.createElement("div");
    actions.className = "preview-actions";
    if (language === "widget") {
      const restart = document.createElement("button");
      restart.type = "button";
      restart.textContent = "Restart";
      restart.title = "Restart widget";
      restart.onclick = () => dialog.querySelector("iframe").replaceWith(richFrame(language, source));
      actions.append(restart);
    }
    const expand = document.createElement("button");
    expand.type = "button";
    expand.textContent = "Expand";
    expand.onclick = () => {
      if (dialog.matches(":modal")) {
        dialog.close();
        return;
      }
      slot.style.height = slot.offsetHeight + "px";
      dialog.open = false;
      expand.textContent = "Close";
      dialog.showModal();
      expand.focus();
    };
    dialog.onclose = () => {
      dialog.open = true;
      slot.style.height = "";
      expand.textContent = "Expand";
      expand.focus({ preventScroll: true });
    };
    actions.append(expand);
    dialog.append(actions, frame);
    slot.append(dialog);
    return slot;
  }

  const markdown = window.markdownit({ html: false, breaks: true });
  const codeFence = markdown.renderer.rules.fence;

  // Capture TeX before Markdown consumes backslashes, underscores or line breaks.
  // Code spans and fences consume their own content without invoking this rule.
  markdown.inline.ruler.before("escape", "math", (state, silent) => {
    const {src, pos, posMax} = state;
    const dollar = src[pos] === "$";
    if (!dollar && src[pos] !== "\\") return false;
    const opening = dollar && src[pos + 1] !== "$" ? "$" : src.slice(pos, pos + 2);
    const closing = opening === "\\(" ? "\\)" : opening === "\\[" ? "\\]" : opening;
    if (!dollar && closing === opening) return false;
    const start = pos + opening.length;
    if (opening === "$" && /\s/.test(src[start])) return false;
    for (let end = start; end + closing.length <= posMax; end++) {
      if (src.startsWith(closing, end)) {
        // Leave ordinary prices such as "$5 and $10" alone.
        if (opening === "$" && (/\s/.test(src[end - 1]) || /\d/.test(src[end + 1]))) return false;
        const content = src.slice(start, end);
        if (!content.trim()) return false;
        if (!silent) {
          const token = state.push("math", "", 0);
          token.content = content;
          token.markup = opening;
          token.meta = {source: src.slice(pos, end + closing.length)};
        }
        state.pos = end + closing.length;
        return true;
      }
      if (src[end] === "\\") end++;
      else if (opening === "$" && src[end] === "\n") return false;
    }
    return false;
  });

  markdown.renderer.rules.math = (tokens, index) => {
    const {content, markup, meta} = tokens[index];
    try {
      return window.katex.renderToString(content, {
        displayMode: markup === "$$" || markup === "\\[",
        trust: false, maxSize: 20, maxExpand: 500, strict: "ignore",
      });
    } catch {
      return markdown.utils.escapeHtml(meta.source);
    }
  };

  // Share the parser, but keep prompt code fences inert and avoid loading media.
  const promptRenderer = window.markdownit().renderer;
  promptRenderer.rules.math = markdown.renderer.rules.math;
  promptRenderer.rules.image = (tokens, index) => markdown.utils.escapeHtml(tokens[index].content);
  // A topic is already a button, so show link labels without nested controls.
  promptRenderer.rules.link_open = promptRenderer.rules.link_close = (tokens, i, options, env, self) =>
    env.topic ? "" : self.renderToken(tokens, i, options);

  window.renderPrompt = (element, text = "", role = "") => {
    element.className = "msg user";
    element.dataset.question = text;
    if (role) {
      const label = document.createElement("div");
      label.className = "role";
      label.textContent = role;
      element.append(label);
    }
    const body = document.createElement("div");
    body.className = "body markdown-body";
    body.innerHTML = promptRenderer.render(markdown.parse(text, {}), markdown.options, {});
    element.append(body);
  };

  window.renderTopicPreview = question => {
    const parts = [];
    const tokens = markdown.parse(question.slice(0, 2048), {});
    for (const [i, token] of tokens.entries()) {
      if (token.type === "inline") {
        const html = promptRenderer.renderInline(token.children, markdown.options, {topic: true});
        parts.push(tokens[i - 1]?.type === "heading_open" ? "<strong>" + html + "</strong>" : html);
      } else if (token.type === "fence" || token.type === "code_block") {
        parts.push("<code>" + markdown.utils.escapeHtml(token.content.trim()) + "</code>");
      }
      if (parts.length === 2) break;
    }
    return parts.join("<br>") || markdown.utils.escapeHtml(question.slice(0, 2048));
  };

  // Delay creating the script-enabled frame until the widget is visible.
  // Disconnect observers when a chat is replaced before it comes into view.
  class ChatWidget extends HTMLElement {
    constructor(source) {
      super();
      this.source = source;
    }

    connectedCallback() {
      if (this.firstChild) return;
      this.observer = new IntersectionObserver(entries => {
        if (!this.isConnected || !entries.some(entry => entry.isIntersecting)) return;
        this.observer.disconnect();
        this.append(framePreview("widget", this.source));
      });
      this.observer.observe(this);
    }

    disconnectedCallback() {
      this.observer?.disconnect();
    }
  }
  customElements.define("qwork-widget", ChatWidget);

  // Reserve DOM slots for content that needs a media element or an isolated frame.
  function slot(env, create) {
    const index = env.embeds.push(create) - 1;
    return `<span data-chat-embed="${index}"></span>`;
  }

  markdown.renderer.rules.image = (tokens, index, options, env, renderer) => {
    const token = tokens[index];
    const label = renderer.renderInlineAsText(token.children, options, env);
    const target = token.attrGet("src");
    const path = workspacePath(target, env.sessionId);
    // The generation card already displays this file and its download link.
    if (env.shownImages?.has(path)) return markdown.utils.escapeHtml(label);
    if (env.streaming) return markdown.utils.escapeHtml(label || target);
    // Image syntax on a non-media file is a download link, not a broken <img>.
    if (path && !mediaExt.test(path)) return downloadLink(label, target, env.sessionId) || markdown.utils.escapeHtml(label || target);
    return slot(env, () => media(label, target, env.sessionId) || document.createTextNode(label || target));
  };

  markdown.renderer.rules.link_open = (tokens, index, options, env, self) => {
    const href = tokens[index].attrGet("href");
    // Local session workspace files download via /api/sessions/{id}/files/;
    // media stays inline via image syntax. Remote links keep markdown-it's safe rendering.
    const path = href ? workspacePath(href, env.sessionId) : null;
    if (path) {
      const targetURL = mediaExt.test(path) ? mediaURL(path, env.sessionId) : filesURL(path, env.sessionId);
      if (targetURL) {
        return `<a href="${markdown.utils.escapeHtml(targetURL)}"${mediaExt.test(path) ? "" : " download"}>`;
      }
    }
    return self.renderToken(tokens, index, options);
  };

  // Models sometimes label a complete widget as HTML. Leave ordinary
  // examples (including standalone script tags) as code.
  function looksLikeWidget(source) {
    return /<script\b[^>]*>[\s\S]*?<\/script\s*>/i.test(source) &&
      (/^\s*(?:<!doctype\s+html\b|<html\b)/i.test(source) ||
        (/<style\b/i.test(source) && /<(?:div|section|main|article|button|input|canvas|svg|form)\b/i.test(source)));
  }

  // An external document cannot load in a widget's offline sandbox. Parse
  // only standalone embeds in an inert template, then keep just a safe link.
  function remoteWidgetLink(source) {
    if (!/^\s*<(iframe|embed|object)\b/i.test(source)) return;
    const template = document.createElement("template");
    template.innerHTML = source.trim();
    const node = template.content.firstElementChild;
    if (template.content.childNodes.length !== 1 || !node?.matches("iframe, embed, object")) return;
    let url;
    try { url = new URL(node.getAttribute(node.matches("object") ? "data" : "src")); }
    catch { return; }
    if (!/^https?:$/.test(url.protocol) || url.username || url.password) return;
    const link = document.createElement("a");
    link.className = "remote-widget-link";
    link.href = url.href;
    link.rel = "noopener noreferrer";
    link.target = "_blank";
    link.textContent = url.hostname + url.pathname;
    return link;
  }

  markdown.renderer.rules.fence = (tokens, index, options, env, renderer) => {
    const token = tokens[index];
    const language = token.info.trim().toLowerCase();
    if (language === "widget" || language === "html" || (language === "mermaid" && !env.streaming)) {
      // The source range includes both fence lines only when the fence is closed.
      // A partial last line also counts, even before its newline arrives.
      const contentLines = token.content.split("\n").length - 1;
      const closed = (!token.content || token.content.endsWith("\n")) &&
        token.map[1] - token.map[0] === contentLines + 2;
      // An HTML fence may turn out to be an interactive page. Wait to classify it.
      if (!closed && env.streaming) {
        return '<div class="waiting widget-loading" role="status">Preparing ' +
          (language === "widget" ? "widget" : "HTML") + '…</div>';
      }
      if (!closed && (language === "widget" || looksLikeWidget(token.content))) return "<p>Widget incomplete.</p>";
      if (closed) {
        if (language === "mermaid") return slot(env, () => framePreview(language, token.content));
        if (language === "widget") {
          const link = remoteWidgetLink(token.content);
          return slot(env, () => link || new ChatWidget(token.content));
        }
        if (looksLikeWidget(token.content)) {
          const preview = slot(env, () => new ChatWidget(token.content));
          if (env.streaming) return preview;
          const code = codeFence(tokens, index, options, env, renderer);
          return preview +
            `<details><summary>View HTML source</summary>${code}</details>`;
        }
      }
    }
    return codeFence(tokens, index, options, env, renderer);
  };

  // Replacing an iframe or any ancestor restarts its scripts. Patch around
  // widgets (including those inside lists and quotes) as the reply grows.
  const persistent = "qwork-widget, .widget-loading";
  function updateChildren(parent, next) {
    const children = Array.from(next.childNodes);
    children.forEach((child, index) => {
      const current = parent.childNodes[index];
      if (!current) return parent.append(child);
      if (current instanceof ChatWidget && child instanceof ChatWidget && current.source === child.source) return;
      if (current.matches?.(".widget-loading") && current.isEqualNode(child)) return;
      if (current.querySelector?.(persistent) && current.cloneNode(false).isEqualNode(child.cloneNode(false))) {
        updateChildren(current, child);
      } else {
        current.replaceWith(child);
      }
    });
    while (parent.childNodes.length > children.length) parent.lastChild.remove();
  }

  return function renderAssistant(body, content, { streaming = false, sessionId = "", shownImages } = {}) {
    const env = { streaming, sessionId, shownImages, embeds: [] };
    body.classList.add("markdown-body");
    const target = body.querySelectorAll(persistent).length ? document.createElement("div") : body;
    target.innerHTML = markdown.render(content || "", env);
    for (const placeholder of target.querySelectorAll("[data-chat-embed]")) {
      placeholder.replaceWith(env.embeds[placeholder.dataset.chatEmbed]());
    }
    if (target !== body) updateChildren(body, target);
    for (const link of body.querySelectorAll("a[download]")) {
      documentViewer.bind(link, decodeURIComponent(link.pathname));
    }
    for (const img of body.querySelectorAll("img")) {
      if (!img.closest("a")) enableImagePreview(img);
    }
  };
})();


// One viewer shared by chat images, attachments, and Vault previews.
window.enableImagePreview = (() => {
  const viewer = document.getElementById("image-viewer");
  const stage = viewer.querySelector(".image-stage");
  const image = stage.querySelector("img");
  const minus = viewer.querySelector("#zoom-out");
  const plus = viewer.querySelector("#zoom-in");
  const level = viewer.querySelector("#zoom-level");
  let zoom = 1;
  let drag;

  // Keep the point under the pointer (or the viewport centre) in place.
  function scale(value, x = stage.clientWidth / 2, y = stage.clientHeight / 2) {
    if (!image.naturalWidth || !image.naturalHeight) return;
    const fit = Math.min(stage.clientWidth / image.naturalWidth, stage.clientHeight / image.naturalHeight);
    const px = (stage.scrollLeft + x - image.offsetLeft) / image.offsetWidth;
    const py = (stage.scrollTop + y - image.offsetTop) / image.offsetHeight;
    zoom = Math.max(0.25, Math.min(8, value));
    image.style.width = Math.max(1, image.naturalWidth * fit * zoom) + "px";
    image.style.height = Math.max(1, image.naturalHeight * fit * zoom) + "px";
    stage.scrollLeft = image.offsetLeft + px * image.offsetWidth - x;
    stage.scrollTop = image.offsetTop + py * image.offsetHeight - y;
    level.textContent = Math.round(zoom * 100) + "%";
    minus.disabled = zoom === 0.25;
    plus.disabled = zoom === 8;
    stage.classList.toggle("can-pan", zoom > 1);
  }

  image.onload = () => scale(1);
  new ResizeObserver(() => {
    if (viewer.open) scale(zoom);
  }).observe(stage);
  minus.onclick = () => scale(zoom / 1.25);
  plus.onclick = () => scale(zoom * 1.25);
  viewer.querySelector("#zoom-fit").onclick = () => scale(1);
  viewer.querySelector("#image-close").onclick = () => viewer.close();
  viewer.onclose = () => {
    image.removeAttribute("src");
    drag = null;
  };
  stage.addEventListener("wheel", event => {
    event.preventDefault();
    const rect = stage.getBoundingClientRect();
    scale(zoom * (event.deltaY < 0 ? 1.1 : 1 / 1.1), event.clientX - rect.left, event.clientY - rect.top);
  }, { passive: false });
  stage.onpointerdown = event => {
    if (event.pointerType !== "mouse" || event.button !== 0 || zoom <= 1) return;
    stage.setPointerCapture(event.pointerId);
    drag = { x: stage.scrollLeft + event.clientX, y: stage.scrollTop + event.clientY };
  };
  stage.onpointermove = event => {
    if (!drag) return;
    stage.scrollLeft = drag.x - event.clientX;
    stage.scrollTop = drag.y - event.clientY;
  };
  stage.onlostpointercapture = () => { drag = null; };

  return function enableImagePreview(img) {
    img.classList.add("zoomable");
    img.tabIndex = 0;
    img.setAttribute("role", "button");
    img.setAttribute("aria-haspopup", "dialog");
    img.setAttribute("aria-label", "Expand " + (img.alt || "image"));
    img.onclick = () => {
      zoom = 1;
      image.alt = img.alt;
      image.src = img.src;
      viewer.showModal();
    };
    img.onkeydown = event => {
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        img.click();
      }
    };
  };
})();
