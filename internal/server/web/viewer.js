// One active document, docked beside chat or modal above the library.
window.documentViewer = (() => {
  const supports = path => /\.(xlsx|docx|pdf)$/i.test(path);
  const narrow = matchMedia("(max-width: 1099px)");
  const limit = 32 * 1024 * 1024;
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
      <header><strong></strong><button class="expand">Expand</button>
        <a download>Download</a><button class="close" aria-label="Close preview">×</button></header>
      <div class="doc-tools">
        <button aria-label="Zoom out">−</button><output>100%</output><button aria-label="Zoom in">+</button>
        <button>Fit</button>
        <form><input type="search" aria-label="Search document" placeholder="Find…"><button>Next</button></form>
      </div>
      <div class="doc-status" role="status"></div>
      <div class="doc-stage" tabindex="0">Loading preview…</div>
      <footer></footer>`;
    const get = selector => dialog.querySelector(selector);
    const stage = get(".doc-stage"), status = get(".doc-status"), footer = get("footer");
    const expand = get(".expand"), divider = get(".doc-divider");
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
      expand.textContent = expanded ? "Dock" : "Expand";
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
      get(".doc-tools").hidden = true;
    }
    try {
      if (local && source.size > limit) throw Error();
      const response = local ? null : await fetch(url, {signal});
      if (response && (!response.ok || Number(response.headers.get("Content-Length")) > limit)) throw Error();
      const buffer = await (local ? source : response).arrayBuffer();
      if (signal.aborted) return;
      if (buffer.byteLength > limit) throw Error();
      const context = {stage, footer, signal, fail, buffer, refresh: () => scale(fit ? null : zoom)};
      if (/\.pdf$/i.test(name)) {
        ({resize, find} = await pdfView(context));
      } else {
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
      const [minus,plus,reset] = dialog.querySelectorAll(".doc-tools > button");
      minus.onclick = () => scale(zoom / 1.2);
      plus.onclick = () => scale(zoom * 1.2);
      reset.onclick = () => scale(null);
      get("form").onsubmit = async e => {
        e.preventDefault();
        const query = get("input").value.trim().toLowerCase();
        status.textContent = "";
        if (!query) return;
        try {
          if (!await find(query)) status.textContent = "No matches";
        } catch { fail(); }
      };
      get("input").oninput = () => status.textContent = "";
      const observer = new ResizeObserver(() => scale(fit ? null : zoom));
      observer.observe(stage);
      signal.addEventListener("abort", () => observer.disconnect());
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
      find(query) {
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
    let sheet, rowHeight, colWidth, previous, match;
    const grid = document.createElement("div");
    grid.className = "doc-grid";
    stage.replaceChildren(grid);
    function column(i) {
      return (i >= 26 ? column(Math.floor(i/26)-1) : "") + String.fromCharCode(65 + i%26);
    }
    // Keep only the visible rows and columns in the DOM.
    function draw() {
      if (!rowHeight) return;
      const top = Math.floor(stage.scrollTop / rowHeight);
      const left = Math.floor(stage.scrollLeft / colWidth);
      const end = Math.min(sheet.rows.length, top + Math.ceil(stage.clientHeight / rowHeight) + 1);
      const right = Math.min(sheet.width, left + Math.ceil(stage.clientWidth / colWidth) + 1);
      const cells = document.createDocumentFragment();
      function cell(r, c, text) {
        const el = document.createElement(r < 0 || c < 0 ? "b" : "span");
        el.style.left = (c < 0 ? stage.scrollLeft : c * colWidth + 56) + "px";
        el.style.top = (r < 0 ? stage.scrollTop : (r + 1) * rowHeight) + "px";
        if (c < 0) el.style.width = "56px";
        if (match?.r === r && match.c === c) el.className = "found";
        el.textContent = el.title = text;
        cells.append(el);
      }
      for (let r = top; r < end; r++) {
        for (let c = left; c < right; c++) cell(r,c,sheet.rows[r]?.[c] ?? "");
        cell(r,-1,String(r+1));
      }
      for (let c = left; c < right; c++) cell(-1,c,column(c));
      cell(-1,-1,"");
      grid.replaceChildren(cells);
    }
    function resize(value) {
      const scale = value ?? Math.max(.6,Math.min(1,(stage.clientWidth - 72)/(140*sheet.width)));
      rowHeight = Math.round(30*scale);
      colWidth = Math.round(140*scale);
      grid.style.cssText = `width:${56+sheet.width*colWidth}px;height:${(sheet.rows.length+1)*rowHeight}px;--cw:${colWidth}px;--rh:${rowHeight}px;font-size:${14*scale}px`;
      draw();
      return scale;
    }
    for (const item of sheets) {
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
    return {resize, find(query) {
      const {rows} = sheet;
      const from = previous === query && match ? match.r : 0;
      for (let n = 0; rows.length && n <= rows.length; n++) {
        const r = (from+n) % rows.length;
        const start = !n && previous === query && match ? match.c+1 : 0;
        const c = rows[r]?.findIndex((text,i) => i >= start && text?.toLowerCase().includes(query));
        if (c >= 0) {
          match = {r,c};
          previous = query;
          stage.scrollTo(c*colWidth,r*rowHeight);
          draw();
          return true;
        }
      }
      return false;
    }};
  }

  async function pdfView({stage, footer, signal, fail, buffer, refresh}) {
    const pdf = await import("/pdf-6.5.438.mjs");
    signal.throwIfAborted();
    pdf.GlobalWorkerOptions.workerSrc = "/pdf.worker-6.5.438.mjs";
    const task = pdf.getDocument({data:buffer, isEvalSupported:false, useWasm:false, maxImageSize:16000000});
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
    return {resize, async find(query) {
      const id = ++ticket;
      for (let i = 0; i <= doc.numPages; i++) {
        const n = (number+i-1)%doc.numPages+1;
        const target = await doc.getPage(n);
        const {items} = await target.getTextContent();
        if (signal.aborted || id !== ticket) return true;
        const start = !i && query === lastQuery ? lastIndex : -1;
        const at = items.findIndex((item,k) => k > start && item.str?.toLowerCase().includes(query));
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
