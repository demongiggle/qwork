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
        <button class="doc-ask" aria-pressed="false" disabled title="Ask about the selected text, or select an area of the page"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-dasharray="3.5 2.5" aria-hidden="true"><rect x="3.5" y="5" width="17" height="14" rx="1.5"/></svg><span>Ask</span></button>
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
    let viewLabel = () => "", enterCrop = null, cropActive = false;
    // Asking hands the quoted text or cropped area to the composer (app.js).
    // Close a modal viewer first so its focus restore cannot steal the
    // composer's focus; a docked viewer stays open for continued reading.
    function askAbout(detail) {
      if (dialog.matches(":modal")) close();
      window.dispatchEvent(new CustomEvent("qwork:ask-about", {detail}));
    }
    function selectedText() {
      const selection = getSelection();
      if (!selection || selection.isCollapsed || !selection.anchorNode || !stage.contains(selection.anchorNode)) return "";
      let text = selection.toString().replace(/\u00a0/g, " ").trim().replace(/\n{3,}/g, "\n\n");
      if (text.length > 4000) text = text.slice(0, 4000).trimEnd() + " […]";
      return text;
    }
    // One Ask button: with text selected it asks about the selection, with
    // nothing selected on a PDF it starts area selection (click again to
    // cancel). pdfView reports area-mode changes back via reflectCropMode.
    function refreshAskBtn() {
      askBtn.disabled = !(cropActive || enterCrop || selectedText());
    }
    function reflectCropMode(on) {
      cropActive = on;
      askBtn.setAttribute("aria-pressed", String(on));
      askLabel.textContent = on ? "Cancel" : "Ask";
      askBtn.title = on ? "Cancel area selection" : "Ask about the selected text, or select an area of the page";
      askBtn.disabled = false;
    }
    askBtn.onclick = () => {
      if (cropActive) enterCrop?.(false);
      else {
        const text = selectedText();
        if (text) askAbout({file: name, text, context: viewLabel()});
        else enterCrop?.(true);
      }
      refreshAskBtn();
    };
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
      const context = {stage, footer, signal, fail, refresh: () => scale(fit ? null : zoom),
        onCrop: (blob, label) => askAbout({file: name, blob, context: label}), onCropMode: reflectCropMode};
      if (/\.pdf$/i.test(name)) {
        ({resize, find, label: viewLabel, crop: enterCrop} = await pdfView(context, url));
        refreshAskBtn();
      } else {
        const response = local ? source : await fetch(url, {signal});
        if (!local && !response.ok) throw Error();
        const buffer = await response.arrayBuffer();
        if (signal.aborted) return;
        const word = /\.docx$/i.test(name);
        const data = await parseOffice(buffer, word, signal);
        if (signal.aborted) return;
        if (word) {
          await import("/purify-3.5.1.js");
          if (signal.aborted) return;
          ({resize, find} = wordView(stage, data.html));
        } else {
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
      document.addEventListener("selectionchange", refreshAskBtn, {signal});
      scale(null);
    } catch { fail(); }
  }

  function wordView(stage, html) {
    const article = document.createElement("article");
    article.append(DOMPurify.sanitize(html, {
      RETURN_DOM_FRAGMENT:true,
      ALLOWED_TAGS:"p br strong em u s sup sub h1 h2 h3 h4 h5 h6 table thead tbody tr td th ol ul li blockquote pre code img".split(" "),
      ALLOWED_ATTR:["src","alt","colspan","rowspan"]
    }));
    stage.replaceChildren(article);
    const walker = document.createTreeWalker(article, NodeFilter.SHOW_TEXT);
    const nodes = [];
    while (walker.nextNode()) nodes.push(walker.currentNode);
    let previous, index = 0, start = 0;
    return {
      resize(value) {
        const scale = value ?? Math.min(1, (stage.clientWidth - 24) / 740);
        article.style.zoom = scale;
        return scale;
      },
      find(query, dir = 1) {
        if (dir < 0) {
          if (query !== previous) {
            previous = query;
            index = nodes.length - 1;
            start = (nodes[index]?.data.length ?? 0) + query.length;
          }
          for (let n = 0; nodes.length && n <= nodes.length; n++) {
            const node = nodes[index];
            const limit = start - 2 * query.length;
            const at = limit < 0 ? -1 : node.data.toLowerCase().lastIndexOf(query, limit);
            if (at >= 0) {
              start = at + query.length;
              node.parentElement.scrollIntoView({block: "center"});
              getSelection().setBaseAndExtent(node, at, node, start);
              return true;
            }
            index = (index - 1 + nodes.length) % nodes.length;
            start = nodes[index].data.length + query.length;
          }
          return false;
        }
        if (query !== previous) { index = start = 0; previous = query; }
        for (let n = 0; nodes.length && n <= nodes.length; n++) {
          const node = nodes[index];
          const at = node.data.toLowerCase().indexOf(query, start);
          if (at >= 0) {
            start = at + query.length;
            node.parentElement.scrollIntoView({block:"center"});
            getSelection().setBaseAndExtent(node, at, node, start);
            return true;
          }
          index = (index + 1) % nodes.length;
          start = 0;
        }
        return false;
      }
    };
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
    function layoutColumns() {
      for (let c = 0; c < sheet.width; c++) {
        const fitted = sheet.fitted.get(c);
        const pixels = fitted == null ? sheet.widths[c] * scale : Math.ceil(fitted * scale) + cellInsets;
        const width = Math.max(24, Math.round(pixels));
        offsets[c + 1] = offsets[c] + width;
      }
      grid.style.width = gutter + offsets[sheet.width] + "px";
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
      const top = Math.floor(stage.scrollTop / rowHeight);
      let left = 0;
      while (left < sheet.width && offsets[left + 1] <= stage.scrollLeft) left++;
      const end = Math.min(sheet.rows.length, top + Math.ceil(stage.clientHeight / rowHeight) + 1);
      let right = left;
      const limit = stage.scrollLeft + stage.clientWidth - gutter;
      while (right < sheet.width && offsets[right] < limit) right++;
      const cells = document.createDocumentFragment();
      function cell(r, c, text) {
        const el = document.createElement(r < 0 || c < 0 ? "b" : "span");
        el.style.left = (c < 0 ? stage.scrollLeft : offsets[c] + gutter) + "px";
        el.style.top = (r < 0 ? stage.scrollTop : (r + 1) * rowHeight) + "px";
        el.style.width = (c < 0 ? gutter : offsets[c + 1] - offsets[c]) + "px";
        if (match?.r === r && match.c === c) el.className = "found";
        el.textContent = el.title = text;
        cells.append(el);
      }
      for (let r = top; r < end; r++) {
        for (let c = left; c < right; c++) cell(r,c,sheet.rows[r]?.[c] ?? "");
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
      grid.replaceChildren(cells);
    }
    function resize(value) {
      const total = sheet.widths.reduce((sum, width) => sum + width, 0);
      scale = value ?? Math.max(.6, Math.min(1, (stage.clientWidth - 72) / total));
      rowHeight = Math.round(30*scale);
      grid.style.cssText = `height:${(sheet.rows.length+1)*rowHeight}px;--rh:${rowHeight}px;font-size:${14*scale}px`;
      layoutColumns();
      return scale;
    }
    for (const item of sheets) {
      item.widths = new Array(item.width).fill(defaultWidth);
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
            stage.scrollTo(offsets[c], r * rowHeight);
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
          stage.scrollTo(offsets[c],r*rowHeight);
          draw();
          return true;
        }
      }
      return false;
    }};
  }

  async function pdfView({stage, footer, signal, fail, refresh, onCrop, onCropMode}, url) {
    const pdf = await import("/pdf-6.5.438.mjs");
    signal.throwIfAborted();
    pdf.GlobalWorkerOptions.workerSrc = "/pdf.worker-6.5.438.mjs";
    const task = pdf.getDocument({url, disableStream:true, disableAutoFetch:true, isEvalSupported:false, useWasm:false, maxImageSize:16000000});
    signal.addEventListener("abort", () => task.destroy());
    const doc = await task.promise.catch(error => { task.destroy(); throw error; });
    footer.innerHTML = '<button aria-label="Previous page">‹</button><input aria-label="Page" type="number" min="1"><span></span><button aria-label="Next page">›</button>';
    const [prev, input, count, next] = footer.children;
    input.max = doc.numPages;
    count.textContent = "of " + doc.numPages;
    let number = 1, page = await doc.getPage(1), scale, render, layer, ticket = 0;
    let lastQuery, lastIndex = -1;
    // Area selection crops the rendered page canvas, so tables, diagrams and
    // formulas reach the chat even where the text layer is not selectable.
    let cropping = false, drag, box, currentPaper, currentCanvas;
    function setCropping(on) {
      cropping = on;
      stage.classList.toggle("cropping", on);
      if (!on) { drag = null; box?.remove(); box = null; }
      onCropMode(on);
    }
    stage.addEventListener("pointerdown", e => {
      if (!cropping || !e.isPrimary || e.button !== 0 || !currentPaper || !currentCanvas) return;
      const rect = currentPaper.getBoundingClientRect();
      const x = e.clientX - rect.left, y = e.clientY - rect.top;
      if (x < 0 || y < 0 || x > rect.width || y > rect.height) return;
      e.preventDefault();
      getSelection()?.removeAllRanges();
      drag = {x0: x, y0: y, x1: x, y1: y};
      box = document.createElement("div");
      box.className = "doc-crop";
      currentPaper.append(box);
      stage.setPointerCapture?.(e.pointerId);
    }, {signal});
    stage.addEventListener("pointermove", e => {
      if (!drag || !box) return;
      const rect = currentPaper.getBoundingClientRect();
      drag.x1 = e.clientX - rect.left;
      drag.y1 = e.clientY - rect.top;
      box.style.left = Math.min(drag.x0, drag.x1) + "px";
      box.style.top = Math.min(drag.y0, drag.y1) + "px";
      box.style.width = Math.abs(drag.x1 - drag.x0) + "px";
      box.style.height = Math.abs(drag.y1 - drag.y0) + "px";
    }, {signal});
    stage.addEventListener("pointerup", async () => {
      if (!drag) return;
      const {x0, y0, x1, y1} = drag, paper = currentPaper, canvas = currentCanvas, where = "page " + number;
      setCropping(false);
      const locked = render;
      try { await locked?.promise; } catch {}
      if (signal.aborted || canvas !== currentCanvas || !canvas) return;
      const cr = canvas.getBoundingClientRect(), pr = paper.getBoundingClientRect();
      const kx = canvas.width / cr.width, ky = canvas.height / cr.height;
      const sx = Math.max(0, Math.round((Math.min(x0, x1) + pr.left - cr.left) * kx));
      const sy = Math.max(0, Math.round((Math.min(y0, y1) + pr.top - cr.top) * ky));
      const sw = Math.min(canvas.width - sx, Math.round(Math.abs(x1 - x0) * kx));
      const sh = Math.min(canvas.height - sy, Math.round(Math.abs(y1 - y0) * ky));
      if (sw < 1 || sh < 1) return;
      const crop = document.createElement("canvas");
      crop.width = sw;
      crop.height = sh;
      crop.getContext("2d").drawImage(canvas, sx, sy, sw, sh, 0, 0, sw, sh);
      crop.toBlob(blob => { if (blob && !signal.aborted) onCrop(blob, where); }, "image/png");
    }, {signal});
    stage.addEventListener("pointercancel", () => setCropping(false), {signal});
    stage.addEventListener("keydown", e => {
      if (cropping && e.key === "Escape") { e.stopPropagation(); setCropping(false); }
    }, {signal});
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
      currentPaper = paper;
      currentCanvas = canvas;
      drag = null;
      box = null;
      stage.replaceChildren(paper);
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
    return {resize, label: () => "page " + number, crop: setCropping, async find(query, dir = 1) {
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
