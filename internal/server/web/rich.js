// Only completed assistant messages use the rich renderer. All ordinary text
// is inserted through DOM text nodes. Generated HTML lives in an opaque frame.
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

  function appendInline(body, text) {
    const tokens = /`([^`\n]+)`|!\[([^\]\n]*)\]\((?:<([^>\n]+)>|([^\s)]+))\)/g;
    let start = 0;
    for (const m of text.matchAll(tokens)) {
      body.append(text.slice(start, m.index));
      if (m[1] !== undefined) {
        const code = document.createElement("code");
        code.textContent = m[1];
        body.append(code);
      } else {
        body.append(media(m[2], m[3] || m[4]) || m[0]);
      }
      start = m.index + m[0].length;
    }
    body.append(text.slice(start));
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

  return function renderAssistant(body, content) {
    const lines = (content || "").replace(/\r\n/g, "\n").split("\n");
    let prose = [];
    function flush() {
      if (prose.length) appendInline(body, prose.join("\n"));
      prose = [];
    }
    for (let i = 0; i < lines.length; i++) {
      const opening = /^ {0,3}(`{3,})([^`]*)$/.exec(lines[i]);
      if (!opening) { prose.push(lines[i]); continue; }
      flush();
      const language = opening[2].trim().toLowerCase();
      const closing = new RegExp("^ {0,3}`{" + opening[1].length + ",}\\s*$");
      const start = ++i;
      while (i < lines.length && !closing.test(lines[i])) i++;
      const source = lines.slice(start, i).join("\n");
      if (i < lines.length && (language === "widget" || language === "mermaid")) {
        body.append(richFrame(language, source));
      } else {
        const pre = document.createElement("pre");
        const code = document.createElement("code");
        code.textContent = source;
        pre.append(code);
        body.append(pre);
      }
    }
    flush();
  };
})();
