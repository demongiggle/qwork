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

  // Sandboxed frames have opaque origins. Accept only a bounded height from
  // the matching visible frame, never HTML or commands.
  window.addEventListener("message", event => {
    if (event.origin !== "null" || !Number.isFinite(event.data?.qworkHeight)) return;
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

  const markdown = window.markdownit({ html: false, breaks: true });
  const codeFence = markdown.renderer.rules.fence;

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
        const restart = document.createElement("button");
        restart.type = "button";
        restart.textContent = "Restart";
        restart.title = "Restart widget";
        restart.onclick = () => this.firstElementChild.replaceWith(richFrame("widget", this.source));
        this.replaceChildren(richFrame("widget", this.source), restart);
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

  const linkOpen = markdown.renderer.rules.link_open;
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
    return linkOpen(tokens, index, options, env, self);
  };

  markdown.renderer.rules.fence = (tokens, index, options, env, renderer) => {
    const token = tokens[index];
    const language = token.info.trim().toLowerCase();
    if (!env.streaming && (language === "widget" || language === "mermaid")) {
      // The source range includes both fence lines only when the fence is closed.
      const contentLines = token.content.split("\n").length - 1;
      if (token.map[1] - token.map[0] === contentLines + 2) {
        return slot(env, () => language === "mermaid"
          ? richFrame(language, token.content)
          : new ChatWidget(token.content));
      }
    }
    return codeFence(tokens, index, options, env, renderer);
  };

  return function renderAssistant(body, content, { streaming = false, sessionId = "", shownImages } = {}) {
    const env = { streaming, sessionId, shownImages, embeds: [] };
    body.classList.add("markdown-body");
    body.innerHTML = markdown.render(content || "", env);
    for (const placeholder of body.querySelectorAll("[data-chat-embed]")) {
      placeholder.replaceWith(env.embeds[placeholder.dataset.chatEmbed]());
    }
  };
})();

