window.renderAssistant = (() => {
  const video = /\.(mp4|m4v|webm|ogv)$/i;
  const audio = /\.(mp3|m4a|wav|ogg|flac)$/i;

  function media(label, target) {
    let url;
    const remote = /^https:\/\//i.test(target);
    if (remote) {
      try { url = new URL(target); } catch { return null; }
      if (url.username || url.password) return null;
    } else {
      let path;
      try { path = decodeURIComponent(target.replace(/^\.\//, "")); } catch { return null; }
      if (/[\\:\x00-\x1f]/.test(path) || path.split("/").some(p => !p || p === "." || p === "..")) return null;
      url = new URL("/api/media/" + path.split("/").map(encodeURIComponent).join("/"), location.origin);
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

  // Reserve DOM slots for content that needs a media element or an isolated frame.
  function slot(env, create) {
    const index = env.embeds.push(create) - 1;
    return `<span data-chat-embed="${index}"></span>`;
  }

  markdown.renderer.rules.image = (tokens, index, options, env, renderer) => {
    const token = tokens[index];
    const label = renderer.renderInlineAsText(token.children, options, env);
    const target = token.attrGet("src");
    if (env.streaming) return markdown.utils.escapeHtml(label || target);
    return slot(env, () => media(label, target) || document.createTextNode(label || target));
  };

  markdown.renderer.rules.fence = (tokens, index, options, env, renderer) => {
    const token = tokens[index];
    const language = token.info.trim().toLowerCase();
    if (!env.streaming && (language === "widget" || language === "mermaid")) {
      // The source range includes both fence lines only when the fence is closed.
      const contentLines = token.content.split("\n").length - 1;
      if (token.map[1] - token.map[0] === contentLines + 2) {
        return slot(env, () => richFrame(language, token.content));
      }
    }
    return codeFence(tokens, index, options, env, renderer);
  };

  return function renderAssistant(body, content, { streaming = false } = {}) {
    const env = { streaming, embeds: [] };
    body.classList.add("markdown-body");
    body.innerHTML = markdown.render(content || "", env);
    for (const placeholder of body.querySelectorAll("[data-chat-embed]")) {
      placeholder.replaceWith(env.embeds[placeholder.dataset.chatEmbed]());
    }
  };
})();
