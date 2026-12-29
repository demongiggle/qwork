// One active document, docked beside chat or modal above the library.
window.documentViewer = (() => {
  const supports = path => /\.(xlsx|docx|pdf)$/i.test(path);
  const narrow = matchMedia("(max-width: 1099px)");
  let active;

  function bind(link, path) {
    if (!supports(path)) return;
    const name = path.split("/").pop();
    link.title = "Preview " + name;
    link.onclick = event => {
      if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
      event.preventDefault();
      open(name, link.href);
    };
  }

  function close() {
    active?.abort();
  }

  function parseOffice(buffer, word, signal) {
    return new Promise((resolve, reject) => {
      const worker = new Worker("/office-worker.js");
      const timer = setTimeout(() => finish(), 20000);
      function finish(data) {
        clearTimeout(timer);
        worker.terminate();
        if (data && !data.error) resolve(data);
        else reject(Error("Unsupported Office document"));
      }
      signal.addEventListener("abort", () => finish(), {once:true});
      worker.onerror = () => finish();
      worker.onmessage = event => finish(event.data);
      worker.postMessage({buffer, word}, [buffer]);
    });
  }

  async function open(name, source, library = false) {
    close();
    active = new AbortController();
    const {signal} = active;
    const origin = document.activeElement;
    const dialog = document.createElement("dialog");
    dialog.id = "document-viewer";
    dialog.setAttribute("aria-label", "Document preview");
    dialog.innerHTML = `
      <div class="doc-divider" title="Resize"></div>
      <header><strong></strong><span class="doc-controls">
        <button class="zoom-out" aria-label="Zoom out">−</button><output>100%</output><button class="zoom-in" aria-label="Zoom in">+</button>
        <button class="zoom-fit">Fit</button>
        <button class="doc-ask" aria-pressed="false" disabled title="Drag to attach an area as an image"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-dasharray="3.5 2.5" aria-hidden="true"><rect x="3.5" y="5" width="17" height="14" rx="1.5"/></svg><span>Ask</span></button>
        <form><input type="search" size="8" aria-label="Search document" placeholder="Find…"><button type="button" class="find-prev" aria-label="Previous" title="Previous match"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 15l6-6 6 6"/></svg></button><button aria-label="Next" title="Next match"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 9l6 6 6-6"/></svg></button></form>
        <button class="expand" aria-pressed="false" title="Expand" aria-label="Expand"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M8 3H4v4M16 3h4v4M8 21H4v-4M16 21h4v-4"/></svg></button>
        <a download aria-label="Download" title="Download"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3v11M7 10l5 5 5-5M4 21h16"/></svg></a>
        <button class="close" aria-label="Close preview" title="Close preview">×</button>
      </span></header>
      <div class="doc-status" role="status"></div>
      <div class="doc-stage" tabindex="0">Loading preview…</div>
      <footer></footer>`;
    const get = selector => dialog.querySelector(selector);
    const stage = get(".doc-stage"), status = get(".doc-status"), footer = get("footer");
    const expand = get(".expand"), divider = get(".doc-divider");
    const askBtn = get(".doc-ask"), askLabel = askBtn.querySelector("span");
    let cropping = false, drag, ready;
    const box = document.createElement("div");
    box.className = "doc-crop";
    function setCropping(on) {
      cropping = on;
      drag = null;
      box.remove();
      stage.classList.toggle("cropping", on);
      askBtn.setAttribute("aria-pressed", String(on));
      askLabel.textContent = on ? "Cancel" : "Ask";
      askBtn.title = on ? "Cancel area selection" : "Drag to attach an area as an image";
      if (on) {
        getSelection()?.removeAllRanges();
        status.textContent = "";
      }
    }
    askBtn.onclick = () => setCropping(!cropping);
    stage.addEventListener("pointerdown", e => {
      if (!cropping || !e.isPrimary || e.button !== 0) return;
      const page = stage.firstElementChild;
      const rect = page.getBoundingClientRect();
      if (e.clientX < rect.left || e.clientX > rect.right || e.clientY < rect.top || e.clientY > rect.bottom) return;
      e.preventDefault();
      drag = {page, id: e.pointerId, x: e.clientX - rect.left, y: e.clientY - rect.top};
      stage.setPointerCapture(e.pointerId);
      stage.append(box);
      area(e);
    }, {signal});
    function area(e) {
      const rect = drag.page.getBoundingClientRect(), frame = stage.getBoundingClientRect();
      const x = Math.max(0, Math.min(rect.width, e.clientX - rect.left));
      const y = Math.max(0, Math.min(rect.height, e.clientY - rect.top));
      const left = Math.min(x, drag.x), top = Math.min(y, drag.y);
      const width = Math.abs(x - drag.x), height = Math.abs(y - drag.y);
      box.style.left = rect.left - frame.left + stage.scrollLeft + left + "px";
      box.style.top = rect.top - frame.top + stage.scrollTop + top + "px";
      box.style.width = width + "px";
      box.style.height = height + "px";
      return {left, top, width, height};
    }
    stage.addEventListener("pointermove", e => {
      if (drag?.id === e.pointerId) area(e);
    }, {signal});
    stage.addEventListener("lostpointercapture", e => {
      if (drag?.id === e.pointerId) setCropping(false);
    }, {signal});
    stage.addEventListener("pointerup", async e => {
      if (drag?.id !== e.pointerId) return;
      const {page} = drag;
      const region = area(e);
      setCropping(false);
      if (!page.isConnected || region.width < 2 || region.height < 2) return;
      askBtn.disabled = true;
      try {
        await ready?.();
        if (signal.aborted || !page.isConnected) return;
        const blob = await cropImage(page, region);
        if (!blob) throw Error();
        if (signal.aborted) return;
        // Restore composer access before handing off the attachment.
        if (dialog.matches(":modal")) close();
        if (library) document.getElementById("vault")?.close();
        window.dispatchEvent(new CustomEvent("qwork:ask-about", {detail: {file: name, blob}}));
      } catch {
        if (!signal.aborted) status.textContent = "Could not capture this area. Try selecting a smaller area.";
      } finally {
        askBtn.disabled = false;
      }
    }, {signal});
    const local = source instanceof Blob;
    const url = local ? URL.createObjectURL(source) : source;
    get("strong").textContent = get("strong").title = name;
    get("a").href = url;
    get("a").download = name;
    get(".close").onclick = close;
    signal.addEventListener("abort", () => {
      active = null;
      dialog.close();
      dialog.remove();
      if (local) URL.revokeObjectURL(url);
      origin?.focus({preventScroll:true});
    });
    document.addEventListener("keydown", e => {
      if (e.key === "Escape" && cropping) {
        e.preventDefault();
        setCropping(false);
        return;
      }
      if (e.key === "Escape" && !document.querySelector("dialog:modal:not(#document-viewer)") && !dialog.matches(":modal")) close();
    }, {signal});
    dialog.oncancel = e => { e.preventDefault(); close(); };
    document.getElementById("app").append(dialog);
    let expanded = false;
    function layout() {
      const modal = library || narrow.matches || expanded;
      expand.hidden = library || narrow.matches;
      expand.setAttribute("aria-pressed", String(expanded));
      expand.title = expanded ? "Dock" : "Expand";
      expand.setAttribute("aria-label", expand.title);
      if (dialog.open) dialog.close();
      if (modal) dialog.showModal();
      else dialog.show();
    }
    expand.onclick = () => { expanded = !expanded; layout(); };
    narrow.addEventListener("change", layout, {signal});
    layout();
    divider.onpointerdown = e => divider.setPointerCapture(e.pointerId);
    divider.onpointermove = e => {
      if (divider.hasPointerCapture(e.pointerId)) dialog.style.width = innerWidth - e.clientX + "px";
    };

    let zoom = 1, resize, find, fit = true;
    function fail() {
      if (signal.aborted) return;
      stage.textContent = "Preview unavailable. The file may be protected, damaged or too complex. Download it to open locally.";
      footer.replaceChildren();
      get(".doc-controls").hidden = true;
    }
    try {
      const context = {stage, footer, signal, fail, refresh: () => scale(fit ? null : zoom)};
      if (/\.pdf$/i.test(name)) {
        ({resize, find, ready} = await pdfView(context, {url}));
      } else {
        const response = local ? source : await fetch(url, {signal});
        if (!local && !response.ok) throw Error();
        const buffer = await response.arrayBuffer();
        if (signal.aborted) return;
        if (/\.docx$/i.test(name)) {
          ({resize, find, ready} = await wordPreview(context, buffer));
        } else {
          const data = await parseOffice(buffer, false, signal);
          if (signal.aborted) return;
          if (Array.from(data.parts.keys()).some(path => path.startsWith("xl/drawings/"))) {
            const {loadDrawings} = await import("/sheet-drawings.js");
            await loadDrawings(data);
            if (signal.aborted) return;
          }
          ({resize, find} = sheetView(context, data.sheets));
        }
      }
      if (signal.aborted) return;
      function scale(value) {
        fit = value == null;
        zoom = resize(fit ? null : Math.min(3, Math.max(.25, value)));
        get("output").value = Math.round(zoom * 100) + "%";
      }
      get(".zoom-out").onclick = () => scale(zoom / 1.2);
      get(".zoom-in").onclick = () => scale(zoom * 1.2);
      get(".zoom-fit").onclick = () => scale(null);
      async function findWithStatus(dir) {
        const query = get("input").value.trim().toLowerCase();
        status.textContent = "";
        if (!query) return;
        try {
          if (!await find(query, dir)) status.textContent = "No matches";
        } catch { fail(); }
      }
      get("form").onsubmit = e => { e.preventDefault(); findWithStatus(1); };
      get(".find-prev").onclick = () => findWithStatus(-1);
      get("input").oninput = () => status.textContent = "";
      const observer = new ResizeObserver(() => scale(fit ? null : zoom));
      observer.observe(stage);
      signal.addEventListener("abort", () => observer.disconnect());
      askBtn.disabled = false;
      scale(null);
      globalThis.qworkActivity?.("preview", {name, key: local ? [name, source.size, source.lastModified] : url});
    } catch { fail(); }
  }

  async function cropImage(page, {left, top, width, height}) {
    const canvas = document.createElement("canvas");
    const rect = page.getBoundingClientRect();
    const pdf = page.querySelector("canvas");
    const scale = Math.min(pdf ? pdf.width / rect.width : 2, Math.sqrt(16000000 / (width * height)), 16000 / Math.max(width, height));
    canvas.width = Math.max(1, Math.round(width * scale));
    canvas.height = Math.max(1, Math.round(height * scale));
    const ctx = canvas.getContext("2d");
    if (pdf) {
      const sx = pdf.width / rect.width, sy = pdf.height / rect.height;
      ctx.drawImage(pdf, left * sx, top * sy, width * sx, height * sy, 0, 0, canvas.width, canvas.height);
    } else {
      // Let the browser lay out the sanitized Word article or visible sheet
      // cells with the preview's CSS. Only the cropped PNG leaves this view.
      const frame = document.createElement("div");
      frame.className = "doc-stage";
      const style = getComputedStyle(page.parentNode);
      frame.style.cssText = "padding:0;overflow:visible";
      frame.style.font = style.font;
      frame.style.color = style.color;
      for (const key of ["--bg", "--panel", "--border"]) frame.style.setProperty(key, style.getPropertyValue(key));
      const css = document.createElement("style");
      const sheet = document.querySelector('link[href="/style.css"]').sheet;
      css.textContent = Array.from(sheet.cssRules)
        .filter(rule => rule.selectorText === "*" || rule.selectorText?.startsWith(".doc-"))
        .map(rule => rule.cssText).join("\n");
      const copy = page.cloneNode(true);
      copy.style.margin = "0";
      frame.append(css, copy);
      const html = new XMLSerializer().serializeToString(frame);
      const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${canvas.width}" height="${canvas.height}"
        viewBox="${left} ${top} ${width} ${height}" preserveAspectRatio="none">
        <foreignObject width="${Math.ceil(rect.width)}" height="${Math.ceil(rect.height)}">${html}</foreignObject></svg>`;
      const image = new Image();
      image.src = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(svg);
      await image.decode();
      ctx.drawImage(image, 0, 0);
    }
    return new Promise(resolve => canvas.toBlob(resolve, "image/png"));
  }

  function sheetView({stage, footer, signal, refresh}, sheets) {
    let sheet, rowHeight, scale, previous, match, drag;
    const offsets = [0];
    const gutter = 56;
    const defaultWidth = 140;
    const cellInsets = 13; // Horizontal padding and right border
    const grid = document.createElement("div");
    grid.className = "doc-grid";
    stage.replaceChildren(grid);
    function column(i) {
      return (i >= 26 ? column(Math.floor(i/26)-1) : "") + String.fromCharCode(65 + i%26);
    }
    // Sparse height changes keep scrolling independent of the last used row.
    const heightChanges = [];
    function rowTop(r) {
      let lo = 0, hi = heightChanges.length;
      while (lo < hi) {
        const mid = (lo + hi) >> 1;
        if (heightChanges[mid].row < r) lo = mid + 1;
        else hi = mid;
      }
      return rowHeight + r * rowHeight + (heightChanges[lo - 1]?.delta || 0);
    }
    function layoutColumns() {
      for (let c = 0; c < sheet.width; c++) {
        const fitted = sheet.fitted.get(c);
        const pixels = fitted == null ? sheet.widths[c] * scale : Math.ceil(fitted * scale) + cellInsets;
        const width = Math.max(24, Math.round(pixels));
        offsets[c + 1] = offsets[c] + width;
      }
      // Drawing-only sheets can extend well beyond the last populated cell.
      let width = offsets[sheet.width], height = rowTop(sheet.rows.length) - rowHeight;
      for (const {from, to, width: w, height: h, image} of sheet.drawings || []) {
        const x = offsets[from.col] + from.x * scale, y = rowTop(from.row) - rowHeight + from.y * scale;
        const right = to ? offsets[to.col] + to.x * scale : x + w * scale;
        const bottom = to ? rowTop(to.row) - rowHeight + to.y * scale : y + h * scale;
        image.style.cssText = `left:${gutter+x}px;top:${rowHeight+y}px;width:${right-x}px;height:${bottom-y}px`;
        width = Math.max(width, right);
        height = Math.max(height, bottom);
      }
      grid.style.width = gutter + width + "px";
      grid.style.height = rowHeight + height + "px";
      draw();
    }

    function setWidth(c, pixels) {
      sheet.fitted.delete(c);
      sheet.widths[c] = Math.max(24, pixels) / scale;
      layoutColumns();
    }

    function autoFit(c) {
      const context = document.createElement("canvas").getContext("2d");
      context.font = getComputedStyle(grid).font;
      let widest = 0;
      for (const row of sheet.rows) {
        const text = row?.[c];
        if (!text) continue;
        for (const line of text.split(/\r?\n/)) {
          widest = Math.max(widest, context.measureText(line).width);
        }
      }
      if (!widest) return setWidth(c, defaultWidth * scale);
      sheet.fitted.set(c, widest / scale);
      sheet.widths[c] = widest / scale + cellInsets;
      layoutColumns();
    }

    // Capture on the grid because draw() replaces the handles during a drag.
    grid.onpointerdown = event => {
      if (!event.isPrimary || event.button !== 0 || !event.target.matches(".doc-column-resize")) return;
      const c = Number(event.target.dataset.column);
      drag = {c, x: event.clientX, width: offsets[c + 1] - offsets[c]};
      grid.setPointerCapture(event.pointerId);
    };
    grid.onpointermove = event => {
      if (drag && grid.hasPointerCapture(event.pointerId)) {
        setWidth(drag.c, drag.width + event.clientX - drag.x);
      }
    };
    grid.onlostpointercapture = () => { drag = null; };
    grid.ondblclick = event => {
      const handle = document.elementFromPoint(event.clientX, event.clientY);
      if (handle?.matches(".doc-column-resize")) autoFit(Number(handle.dataset.column));
    };

    // Keep only the visible rows and columns in the DOM.
    function draw() {
      if (!rowHeight) return;
      let top = 0, high = sheet.rows.length;
      while (top < high) {
        const mid = (top + high) >> 1;
        if (rowTop(mid + 1) <= stage.scrollTop + rowHeight) top = mid + 1;
        else high = mid;
      }
      let left = 0;
      while (left < sheet.width && offsets[left + 1] <= stage.scrollLeft) left++;
      let end = top;
      while (end < sheet.rows.length && rowTop(end) < stage.scrollTop + stage.clientHeight) end++;
      let right = left;
      const limit = stage.scrollLeft + stage.clientWidth - gutter;
      while (right < sheet.width && offsets[right] < limit) right++;
      let frozen = 0;
      while (frozen < sheet.frozen && frozen < end && rowTop(frozen + 1) < stage.clientHeight) frozen++;
      const visible = [];
      for (let r = 0; r < frozen; r++) visible.push(r);
      for (let r = Math.max(top, frozen); r < end; r++) visible.push(r);
      const cells = document.createDocumentFragment();
      function cell(r, c, text, last = {r,c}) {
        const el = document.createElement(r < 0 || c < 0 ? "b" : "span");
        el.style.left = (c < 0 ? stage.scrollLeft : offsets[c] + gutter) + "px";
        el.style.top = (r < 0 ? stage.scrollTop : rowTop(r)) + "px";
        el.style.width = (c < 0 ? gutter : offsets[last.c + 1] - offsets[c]) + "px";
        if (match?.r === r && match.c === c) el.className = "found";
        el.textContent = el.title = text;
        if (r >= 0) {
          const height = rowTop(last.r + 1) - rowTop(r);
          el.style.height = el.style.lineHeight = height + "px";
        }
        if (r >= 0 && c >= 0) {
          const format = sheet.formats.get(r * 16384 + c);
          if (format) {
            const style = sheet.styles[format.style] || {};
            if (/^[a-f0-9]{6}$/i.test(format.fill)) {
              el.style.backgroundColor = "#" + format.fill;
              el.style.color = "#1c1917";
            }
            if (/^[a-f0-9]{6}$/i.test(format.color || style.color)) el.style.color = "#" + (format.color || style.color);
            if (style.bold) el.style.fontWeight = "bold";
            if (style.italic) el.style.fontStyle = "italic";
            if (style.size) el.style.fontSize = style.size * scale * 4/3 + "px";
            el.style.textAlign = style.align || (format.number ? "right" : "left");
            if (style.wrap === true || style.wrap === "1" || last.r > r) {
              el.style.whiteSpace = "pre-wrap";
              el.style.lineHeight = "1.25";
            }
            if (format.formula) el.title += "\n=" + format.formula;
            if (format.note) {
              el.classList.add("doc-note");
              el.title += "\n" + format.note;
            }
            const target = format.link?.match(/^#'?(.+?)'?![A-Z]+[0-9]+$/i)?.[1];
            const tab = target && sheets.findIndex(item => item.name === target);
            if (Number.isInteger(tab) && tab >= 0) {
              el.classList.add("doc-sheet-link");
              el.onclick = () => footer.children[tab].click();
            }
          }
        }
        if (r >= 0 && r < frozen) {
          el.style.top = stage.scrollTop + rowTop(r) + "px";
          el.style.zIndex = c < 0 ? 2 : 1;
          if (!el.style.backgroundColor) el.style.backgroundColor = "var(--panel)";
        }
        cells.append(el);
      }
      // Draw the whole merge even when its origin has scrolled out of view.
      const covered = new Set();
      for (const {s, e} of sheet.merges) {
        if (s.r >= end || s.c >= right || (e.r < top && e.r >= frozen) || e.c < left || e.c >= sheet.width || e.r >= sheet.rows.length) continue;
        cell(s.r, s.c, sheet.rows[s.r]?.[s.c] ?? "", e);
        for (const r of visible) {
          if (r < s.r || r > e.r) continue;
          for (let c = Math.max(s.c, left); c <= Math.min(e.c, right-1); c++) covered.add(r * 16384 + c);
        }
      }
      for (const r of visible) {
        for (let c = left; c < right; c++) {
          if (!covered.has(r * 16384 + c)) cell(r,c,sheet.rows[r]?.[c] ?? "");
        }
        cell(r,-1,String(r+1));
      }
      for (let c = left; c < right; c++) {
        cell(-1,c,column(c));
        const handle = document.createElement("div");
        handle.className = "doc-column-resize";
        handle.dataset.column = c;
        handle.title = "Drag to resize column " + column(c) + " or double-click to auto-fit";
        handle.style.left = gutter + offsets[c + 1] - 5 + "px";
        handle.style.top = stage.scrollTop + "px";
        cells.append(handle);
      }
      cell(-1,-1,"");
      for (const drawing of sheet.drawings || []) cells.append(drawing.image);
      grid.replaceChildren(cells);
    }
    function resize(value) {
      const starts = [0];
      for (const width of sheet.widths) starts.push(starts.at(-1) + width);
      let total = starts.at(-1);
      for (const {from, width} of sheet.drawings || []) {
        if (width) total = Math.max(total, starts[from.col] + from.x + width);
      }
      scale = value ?? Math.max(.6, Math.min(1, (stage.clientWidth - 72) / total));
      rowHeight = Math.round(21*scale);
      heightChanges.length = 0;
      let delta = 0;
      sheet.heights.forEach((height, row) => {
        if (!height) return;
        delta += Math.round(height * scale) - rowHeight;
        heightChanges.push({row, delta});
      });
      grid.style.cssText = `--rh:${rowHeight}px;font-size:${14*scale}px`;
      layoutColumns();
      return scale;
    }
    for (const item of sheets) {
      item.widths = Array.from({length:item.width}, (_, i) => item.widths[i] || defaultWidth);
      item.fitted = new Map();
      const button = document.createElement("button");
      button.textContent = item.name;
      button.onclick = () => {
        sheet = item;
        match = null;
        for (const tab of footer.children) tab.setAttribute("aria-pressed", String(tab === button));
        stage.scrollTo(0,0);
        if (rowHeight) refresh();
      };
      footer.append(button);
    }
    footer.firstChild.click();
    stage.addEventListener("scroll", draw, {signal});
    return {resize, find(query, dir = 1) {
      const {rows} = sheet;
      if (dir < 0) {
        const same = previous === query && match;
        const from = same ? match.r : rows.length - 1;
        for (let n = 0; rows.length && n <= rows.length; n++) {
          const r = ((from - n) % rows.length + rows.length) % rows.length;
          const row = rows[r] ?? [];
          let c = -1;
          for (let i = Math.min(!n && same ? match.c - 1 : row.length - 1, row.length - 1); i >= 0; i--) {
            if (row[i]?.toLowerCase().includes(query)) { c = i; break; }
          }
          if (c >= 0) {
            match = {r, c};
            previous = query;
            stage.scrollTo(offsets[c], rowTop(r) - rowTop(sheet.frozen));
            draw();
            return true;
          }
        }
        return false;
      }
      const from = previous === query && match ? match.r : 0;
      for (let n = 0; rows.length && n <= rows.length; n++) {
        const r = (from+n) % rows.length;
        const start = !n && previous === query && match ? match.c+1 : 0;
        const c = rows[r]?.findIndex((text,i) => i >= start && text?.toLowerCase().includes(query));
        if (c >= 0) {
          match = {r,c};
          previous = query;
          stage.scrollTo(offsets[c], rowTop(r) - rowTop(sheet.frozen));
          draw();
          return true;
        }
      }
      return false;
    }};
  }

  // Only a local qwork instance may receive unsent attachment bytes. Keep the
  // original buffer for the browser renderer if native conversion fails.
  async function wordPreview(context, buffer) {
    const {signal, stage, footer} = context;
    const endpoint = "/api/preview/docx";
    if (["localhost","127.0.0.1","[::1]"].includes(location.hostname) && buffer.byteLength <= 64 * 1024 * 1024) {
      try {
        const available = await fetch(endpoint, {method:"HEAD", signal});
        if (available.status === 200) {
          stage.textContent = "Preparing Word preview with LibreOffice…";
          const response = await fetch(endpoint, {
            method:"POST", body:buffer, signal,
            headers:{"Content-Type":"application/vnd.openxmlformats-officedocument.wordprocessingml.document"}
          });
          if (response.ok && response.headers.get("Content-Type") === "application/pdf") {
            const pdf = await pdfView(context, {data:await response.arrayBuffer()});
            footer.append("LibreOffice");
            return pdf;
          }
        }
      } catch {
        signal.throwIfAborted();
        footer.replaceChildren();
      }
    }
    signal.throwIfAborted();
    const [data, {wordView}] = await Promise.all([
      parseOffice(buffer, true, signal), import("/word-view.js"), import("/purify-3.5.1.js")
    ]);
    signal.throwIfAborted();
    footer.textContent = "Basic Word preview · Layout may differ";
    return wordView(stage, data);
  }

  // Use only explicit link destinations, never actions or embedded scripts.
  async function wordLinks(doc, page, viewport, paper, go) {
    const matrix = new DOMMatrix(viewport.transform);
    for (const link of await page.getAnnotations({intent:"display"})) {
      if (!paper.isConnected) return;
      if (link.subtype !== "Link" || !link.rect) continue;
      const {x:x1,y:y1} = matrix.transformPoint({x:link.rect[0], y:link.rect[1]});
      const {x:x2,y:y2} = matrix.transformPoint({x:link.rect[2], y:link.rect[3]});
      const a = document.createElement("a");
      if (link.dest) {
        a.href = "#";
        a.title = "Go to section";
        a.onclick = async event => {
          event.preventDefault();
          try {
            const dest = typeof link.dest === "string" ? await doc.getDestination(link.dest) : link.dest;
            const index = Number.isInteger(dest[0]) ? dest[0] : await doc.getPageIndex(dest[0]);
            if (paper.isConnected && index >= 0 && index < doc.numPages) go(index + 1);
          } catch { /* A stale bookmark should not close the preview. */ }
        };
      } else if (/^https?:\/\//i.test(link.url)) {
        a.href = a.title = link.url;
        a.target = "_blank";
        a.rel = "noopener noreferrer";
      } else continue;
      a.className = "doc-word-link";
      Object.assign(a.style, {
        left:Math.min(x1,x2)+"px", top:Math.min(y1,y2)+"px",
        width:Math.abs(x2-x1)+"px", height:Math.abs(y2-y1)+"px"
      });
      paper.append(a);
    }
  }

  async function pdfView({stage, footer, signal, fail, refresh}, source) {
    const pdf = await import("/pdf-6.5.438.mjs");
    signal.throwIfAborted();
    // Bypass immutable worker responses cached before CSP was added.
    pdf.GlobalWorkerOptions.workerSrc = "/pdf.worker-6.5.438.mjs?csp=1";
    const task = pdf.getDocument({...source, disableStream:true, disableAutoFetch:true, isEvalSupported:false, useWasm:false, maxImageSize:16000000});
    signal.addEventListener("abort", () => task.destroy());
    const doc = await task.promise.catch(error => { task.destroy(); throw error; });
    footer.innerHTML = '<button aria-label="Previous page">‹</button><input aria-label="Page" type="number" min="1"><span></span><button aria-label="Next page">›</button>';
    const [prev, input, count, next] = footer.children;
    input.max = doc.numPages;
    count.textContent = "of " + doc.numPages;
    let number = 1, page = await doc.getPage(1), scale, render, layer, ticket = 0;
    let lastQuery, lastIndex = -1;
    function resize(value) {
      scale = value ?? Math.min(3,(stage.clientWidth-32)/page.getViewport({scale:1}).width);
      const viewport = page.getViewport({scale});
      const {width,height} = viewport;
      if (!(width > 0 && height > 0) || width*height > 24000000 || Math.max(width,height)>16000) {
        fail();
        return scale;
      }
      render?.cancel();
      layer?.cancel();
      const paper = document.createElement("div");
      paper.className = "doc-paper";
      const canvas = document.createElement("canvas");
      const text = document.createElement("div");
      text.className = "doc-text";
      text.style.setProperty("--total-scale-factor",scale * page.userUnit);
      const ratio = Math.min(2,devicePixelRatio,Math.sqrt(24000000/(width*height)));
      canvas.width = width*ratio;
      canvas.height = height*ratio;
      canvas.style.width = width+"px";
      canvas.style.height = height+"px";
      paper.append(canvas,text);
      stage.replaceChildren(paper);
      if (source.data) wordLinks(doc, page, viewport, paper, go).catch(() => {});
      render = page.render({canvasContext:canvas.getContext("2d"),viewport,transform:[ratio,0,0,ratio,0,0]});
      const current = render;
      render.promise.catch(() => { if (current === render) fail(); });
      layer = new pdf.TextLayer({textContentSource:page.streamTextContent(),container:text,viewport});
      const currentLayer = layer;
      layer.render().then(() => {
        if (layer !== currentLayer || signal.aborted) return;
        if (lastIndex >= 0) layer.textDivs[lastIndex]?.classList.add("found");
        text.querySelector(".found")?.scrollIntoView({block:"center"});
      }).catch(() => {});
      input.value = number;
      prev.disabled = number === 1;
      next.disabled = number === doc.numPages;
      return scale;
    }
    async function go(n, index = -1) {
      const id = ++ticket;
      try {
        const target = await doc.getPage(Math.max(1, Math.min(doc.numPages,Math.round(n))));
        if (id !== ticket || signal.aborted) return;
        if (page !== target) page.cleanup();
        page = target;
        number = page.pageNumber;
        lastIndex = index;
        stage.scrollTo(0,0);
        refresh();
      } catch { fail(); }
    }
    prev.onclick = () => go(number-1);
    next.onclick = () => go(number+1);
    input.onchange = () => go(Number(input.value));
    return {resize, ready: () => render?.promise, async find(query, dir = 1) {
      const id = ++ticket;
      for (let i = 0; i <= doc.numPages; i++) {
        const n = dir < 0 ? ((number-1-i)%doc.numPages+doc.numPages)%doc.numPages+1 : (number+i-1)%doc.numPages+1;
        const target = await doc.getPage(n);
        const {items} = await target.getTextContent();
        if (signal.aborted || id !== ticket) return true;
        let at = -1;
        if (dir < 0) {
          const start = !i && query === lastQuery && lastIndex >= 0 ? lastIndex : items.length;
          for (let k = Math.min(start - 1, items.length - 1); k >= 0; k--) {
            if (items[k].str?.toLowerCase().includes(query)) { at = k; break; }
          }
        } else {
          const start = !i && query === lastQuery ? lastIndex : -1;
          at = items.findIndex((item,k) => k > start && item.str?.toLowerCase().includes(query));
        }
        if (at >= 0) {
          lastQuery = query;
          await go(n, at);
          return true;
        }
        if (target !== page) target.cleanup();
      }
      return false;
    }};
  }
  return {supports,bind,open,close};
})();
