// Mammoth owns content, lists, links and images. Apply a narrow subset of
// WordprocessingML formatting to matching sanitized text, never raw XML/CSS.
const ns = "http://schemas.openxmlformats.org/wordprocessingml/2006/main";
const relNS = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";
const wpNS = "http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing";
const aNS = "http://schemas.openxmlformats.org/drawingml/2006/main";
const svgBlipNS = "http://schemas.microsoft.com/office/drawing/2016/SVG/main";
const mcNS = "http://schemas.openxmlformats.org/markup-compatibility/2006";
const svgNS = "http://www.w3.org/2000/svg";
const rasterDataURI = /^data:image\/(png|jpeg|gif|webp|bmp);base64,/i;
const svgDataURI = /^data:image\/svg\+xml;base64,([a-z0-9+/=\s]+)$/i;
const svgBlockedTags = new Set([
  "script", "foreignobject", "handler", "listener", "iframe", "embed",
  "object", "applet", "frame", "frameset", "link", "base", "meta", "audio", "video"
]);
const svgBlockedAttrs = new Set(["src", "action", "formaction", "poster", "data", "cite", "background"]);
const svgAnimTags = new Set(["animate", "set", "animatetransform", "animatemotion"]);
const child = (node, tag) => Array.from(node?.children || []).find(e => e.namespaceURI === ns && e.localName === tag);
const attr = (node, key = "val") => node?.getAttributeNS(ns, key);
const val = (node, tag) => attr(child(node, tag));
const hex = value => /^[a-f0-9]{6}$/i.test(value) ? "#" + value : "";
const blocks = "p,h1,h2,h3,h4,h5,h6,li,blockquote,pre";

function toBase64(bytes) {
  let bin = "";
  for (let i = 0; i < bytes.length; i += 0x8000) {
    bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  }
  return btoa(bin);
}

function fromBase64(str) {
  const bin = atob(str.replace(/\s+/g, ""));
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return bytes;
}

function safeSVGStyle(css) {
  const clean = css.replace(/\/\*[\s\S]*?\*\//g, "");
  if (/@import|expression\s*\(|javascript:|vbscript:|-moz-binding|behavior:|\\/i.test(clean)) return false;
  const opens = (clean.match(/url\s*\(/gi) || []).length;
  let closed = 0;
  for (const [, raw] of clean.matchAll(/url\s*\(([^)]*)\)/gi)) {
    closed++;
    const ref = raw.trim().replace(/^["']|["']$/g, "").trim();
    if (!/^#[^\s]+$/.test(ref)) return false;
  }
  return opens === closed;
}

function sanitizeSVG(source) {
  if (typeof source !== "string" || !source || source.length > 4 * 1024 * 1024) return "";
  let text = source.replace(/^\ufeff/, "").trim();
  if (!text || /<!ENTITY\b/i.test(text) || /<\?xml-stylesheet\b/i.test(text)) return "";
  text = text.replace(/<!DOCTYPE\s+svg\b[^>[\]]*>/i, "");
  if (/<!DOCTYPE\b/i.test(text)) return "";
  const parser = new DOMParser();
  let doc = parser.parseFromString(text, "image/svg+xml");
  if (doc.documentElement?.localName === "svg" && !doc.documentElement.namespaceURI) {
    doc = parser.parseFromString(text.replace(/<svg\b/, `<svg xmlns="${svgNS}"`), "image/svg+xml");
  }
  const root = doc.documentElement;
  if (!root || root.namespaceURI !== svgNS || root.localName !== "svg" ||
    doc.getElementsByTagNameNS("*", "parsererror").length) return "";
  let count = 0;
  const stack = [root];
  while (stack.length) {
    const node = stack.pop();
    if (++count > 50000) return "";
    for (const childNode of Array.from(node.childNodes || [])) {
      if (childNode.nodeType === 7 || childNode.nodeType === 8) {
        childNode.remove();
        continue;
      }
      if (childNode.nodeType !== 1) continue;
      const tag = childNode.localName.toLowerCase();
      if (svgBlockedTags.has(tag)) {
        childNode.remove();
        continue;
      }
      if (svgAnimTags.has(tag)) {
        const target = (childNode.getAttribute("attributeName") || "").replace(/\s+/g, "");
        const vals = ["values", "to", "from", "by"].map(k => childNode.getAttribute(k) || "").join(" ");
        if (/^(?:xlink:)?href$|^on/i.test(target) || /(?:javascript|vbscript|data):/i.test(vals)) {
          childNode.remove();
          continue;
        }
      }
      stack.push(childNode);
    }
    const tag = node.localName.toLowerCase();
    for (const a of Array.from(node.attributes || [])) {
      const name = a.localName.toLowerCase();
      const value = a.value.trim();
      if (name.startsWith("on") || svgBlockedAttrs.has(name)) {
        node.removeAttributeNode(a);
      } else if (name === "href") {
        const ok = /^#[^\s]+$/.test(value) ||
          (tag === "image" && rasterDataURI.test(value) && /^data:image\/[a-z]+;base64,[a-z0-9+/=\s]+$/i.test(value));
        if (!ok) node.removeAttributeNode(a);
      } else if (name === "style" || /url\s*\(/i.test(value)) {
        if (!safeSVGStyle(value)) node.removeAttributeNode(a);
      }
    }
    if (tag === "style" && !safeSVGStyle(node.textContent || "")) {
      node.remove();
    }
  }
  if (!root.prefix && !root.getAttribute("xmlns")) root.setAttribute("xmlns", svgNS);
  const vb = (root.getAttribute("viewBox") || "").trim().split(/[\s,]+/).map(Number);
  const hasVB = vb.length === 4 && vb.every(Number.isFinite) && vb[2] > 0 && vb[3] > 0;
  const absLen = v => /^\s*\d+(?:\.\d+)?(?:px|pt|pc|in|cm|mm)?\s*$/i.test(v || "") && parseFloat(v) > 0;
  const pxLen = v => {
    const m = (v || "").trim().match(/^(\d+(?:\.\d+)?)(?:px)?$/i);
    return m && Number(m[1]) > 0 ? Number(m[1]) : 0;
  };
  if (hasVB) {
    if (!absLen(root.getAttribute("width"))) root.setAttribute("width", String(vb[2]));
    if (!absLen(root.getAttribute("height"))) root.setAttribute("height", String(vb[3]));
  } else {
    const w = pxLen(root.getAttribute("width")), h = pxLen(root.getAttribute("height"));
    if (w && h) root.setAttribute("viewBox", `0 0 ${w} ${h}`);
  }
  const xml = new XMLSerializer().serializeToString(root);
  return "data:image/svg+xml;base64," + toBase64(new TextEncoder().encode(xml));
}

function parse(xml) {
  if (!xml || /<!DOCTYPE/i.test(xml)) return;
  const root = new DOMParser().parseFromString(xml, "application/xml").documentElement;
  if (root.namespaceURI === ns) return root;
}

function runStyle(style, props) {
  if (!props) return;
  const color = hex(val(props, "color"));
  const size = Number(val(props, "sz"));
  if (color) style.color = color;
  if (size >= 8 && size <= 288) style.fontSize = size / 2 + "pt";
  if (child(props, "b")) style.fontWeight = /^(0|off|false)$/.test(val(props, "b")) ? "normal" : "bold";
  if (child(props, "i")) style.fontStyle = /^(0|off|false)$/.test(val(props, "i")) ? "normal" : "italic";
  const highlight = val(props, "highlight");
  if (/^(yellow|green|cyan|magenta|blue|red|darkBlue|darkCyan|darkGreen|darkMagenta|darkRed|darkYellow|lightGray|darkGray|black|white)$/.test(highlight)) {
    style.backgroundColor = highlight === "darkYellow" ? "olive" : highlight;
  }
}

function paragraphStyle(el, props) {
  if (!props) return;
  const align = val(props, "jc");
  if (/^(center|left|right|start|end|both)$/.test(align)) el.style.textAlign = align === "both" ? "justify" : align;
  const spacing = child(props, "spacing");
  for (const [key, prop] of [["before","marginTop"], ["after","marginBottom"]]) {
    const size = attr(spacing, key);
    if (size && size >= 0 && size <= 2880) el.style[prop] = size / 20 + "pt";
  }
  const line = Number(attr(spacing, "line"));
  if ((!attr(spacing, "lineRule") || attr(spacing, "lineRule") === "auto") && line >= 240 && line <= 960) {
    // Word uses a multiple of the font's single-spaced line box.
    el.style.lineHeight = 1.2 * line / 240;
  }
  const first = Number(attr(child(props, "ind"), "firstLine"));
  if (first > 0 && first <= 2880) el.style.textIndent = first / 20 + "pt";
  if (child(props, "pageBreakBefore")) el.classList.toggle("word-new-page", !/^(0|off|false)$/.test(val(props, "pageBreakBefore")));
}

// Text can span several DOM nodes, and Mammoth coalesces adjacent runs.
// Match character offsets instead of assuming a 1:1 mapping of elements.
function textNodes(block) {
  const walker = document.createTreeWalker(block, NodeFilter.SHOW_TEXT);
  const nodes = [];
  while (walker.nextNode()) {
    const node = walker.currentNode;
    if (node.length && node.parentElement.closest(blocks) === block) nodes.push(node);
  }
  return nodes;
}

function formatRuns(nodes, paragraph, styles) {
  let i = 0, node = nodes[0];
  for (const run of paragraph.getElementsByTagNameNS(ns, "r")) {
    const props = child(run, "rPr");
    const inherited = child(styles.get(val(props, "rStyle")), "rPr");
    let length = Array.from(run.getElementsByTagNameNS(ns, "t"), t => t.textContent).join("").length;
    while (node && length > 0) {
      const next = length < node.length ? node.splitText(length) : nodes[++i];
      length -= node.length;
      if (props) {
        const span = document.createElement("span");
        runStyle(span.style, inherited);
        runStyle(span.style, props);
        if (span.style.length) {
          node.replaceWith(span);
          span.append(node);
        }
      }
      node = next;
    }
  }
}

function choiceState(node, stop) {
  for (let cur = node.parentElement; cur && cur !== stop; cur = cur.parentElement) {
    if (cur.namespaceURI === mcNS && cur.localName === "Choice") {
      const alt = cur.parentElement;
      if (alt?.namespaceURI === mcNS && alt.localName === "AlternateContent") {
        const fallback = Array.from(alt.children || []).find(e => e.namespaceURI === mcNS && e.localName === "Fallback");
        return fallback && fallback.getElementsByTagNameNS("*", "imagedata").length ? "skip" : "choice";
      }
    }
  }
  return "";
}

function applyDrawings(el, p, svgs, svgCache, sanitized) {
  const imgs = Array.from(el.querySelectorAll("img"));
  let imgIndex = 0;
  const resolveSVG = id => {
    if (!id || !svgs?.[id]) return "";
    if (!svgCache.has(id)) {
      const clean = sanitizeSVG(svgs[id]);
      svgCache.set(id, clean);
      if (clean) sanitized.add(clean);
    }
    return svgCache.get(id);
  };
  for (const drawing of p.getElementsByTagNameNS(ns, "drawing")) {
    const state = choiceState(drawing, p);
    if (state === "skip") continue;
    const extent = drawing.getElementsByTagNameNS(wpNS, "extent")[0];
    const docPr = drawing.getElementsByTagNameNS(wpNS, "docPr")[0];
    const width = Number(extent?.getAttribute("cx")) / 9525;
    for (const blip of drawing.getElementsByTagNameNS(aNS, "blip")) {
      const hasMain = Boolean(blip.getAttributeNS(relNS, "embed") || blip.getAttributeNS(relNS, "link"));
      const svgBlip = blip.getElementsByTagNameNS(svgBlipNS, "svgBlip")[0];
      const svgSrc = resolveSVG(svgBlip?.getAttributeNS(relNS, "embed"));
      let img;
      if (hasMain && state !== "choice" && imgs[imgIndex]) {
        img = imgs[imgIndex++];
        if (svgSrc) img.setAttribute("src", svgSrc);
      } else if (svgSrc) {
        img = document.createElement("img");
        img.setAttribute("src", svgSrc);
        const alt = docPr?.getAttribute("descr") || docPr?.getAttribute("title") || "";
        if (alt) img.setAttribute("alt", alt);
        if (imgs[imgIndex]) imgs[imgIndex].before(img);
        else el.append(img);
      }
      if (img && width > 0 && width <= 8000) img.style.width = width + "px";
    }
  }
}

function applyLayout(fragment, layout, page, sanitized = new Set()) {
  const doc = parse(layout?.document);
  if (!doc) return;
  const svgCache = new Map();
  const styles = new Map();
  const defs = parse(layout.styles);
  let normal;
  for (const style of defs?.getElementsByTagNameNS(ns, "style") || []) {
    styles.set(attr(style, "styleId"), style);
    if (attr(style, "type") === "paragraph" && attr(style, "default") === "1") normal = style;
  }
  const section = child(child(doc, "body"), "sectPr");
  const size = child(section, "pgSz"), margins = child(section, "pgMar");
  for (const [key, prop] of [["w","width"], ["h","height"]]) {
    const n = Number(attr(size, key));
    if (n >= 3600 && n <= 36000) page[prop] = n / 15;
  }
  const padding = ["top","right","bottom","left"].map((key, i) => {
    const n = attr(margins, key);
    const max = (i % 2 ? page.width : page.height) / 3;
    return Math.min(max, n && n >= 0 ? n / 15 : 72);
  });
  page.padding = padding.map(n => n + "px").join(" ");
  const contentWidth = page.width - padding[1] - padding[3];

  const targets = fragment.querySelectorAll(blocks);
  let index = 0;
  for (const p of doc.getElementsByTagNameNS(ns, "p")) {
    const text = Array.from(p.getElementsByTagNameNS(ns, "t"), t => t.textContent).join("");
    // Skip unrendered fields, notes and other unsupported content without
    // shifting all subsequent formatting onto the wrong paragraphs.
    let el, nodes;
    for (let j = index; j < Math.min(index + 4, targets.length); j++) {
      nodes = textNodes(targets[j]);
      if (nodes.map(n => n.data).join("") === text) {
        el = targets[j];
        index = j + 1;
        break;
      }
    }
    if (!el) continue;
    const props = child(p, "pPr");
    const chain = [];
    let style = styles.get(val(props, "pStyle")) || normal;
    while (style && chain.length < 12 && !chain.includes(style)) {
      chain.unshift(style);
      style = styles.get(val(style, "basedOn"));
    }
    for (const s of chain) {
      paragraphStyle(el, child(s, "pPr"));
      runStyle(el.style, child(s, "rPr"));
    }
    paragraphStyle(el, props);
    formatRuns(nodes, p, styles);
    const cell = el.closest("td,th");
    if (cell && p.parentElement.localName === "tc") {
      const tc = child(p.parentElement, "tcPr");
      const fill = hex(attr(child(tc, "shd"), "fill"));
      if (fill) cell.style.backgroundColor = fill;
      const width = child(tc, "tcW");
      const n = Number(attr(width, "w"));
      if (n > 0 && n <= 36000 && attr(width, "type") === "dxa") {
        cell.style.width = Math.min(100, 100 * n / (15 * contentWidth)) + "%";
      }
      if (n > 0 && n <= 5000 && attr(width, "type") === "pct") cell.style.width = n / 50 + "%";
    }
    applyDrawings(el, p, layout.svgs, svgCache, sanitized);
  }
}

function paginate(article, content, page) {
  article.style.width = page.width + "px";
  let section;
  function newPage() {
    section = document.createElement("section");
    section.className = "doc-word-page";
    section.style.minHeight = page.height + "px";
    section.style.padding = page.padding;
    article.append(section);
  }
  newPage();
  for (const block of Array.from(content.children)) {
    if (block.classList.contains("word-new-page") && section.childElementCount) newPage();
    if (block.matches(blocks) && block.querySelector("br.word-break")) {
      for (const br of block.querySelectorAll("br.word-break")) {
        const range = document.createRange();
        range.setStart(block, 0);
        range.setEndBefore(br);
        const before = block.cloneNode(false);
        before.append(range.extractContents());
        if (before.textContent || before.querySelector("img")) section.append(before);
        br.remove();
        newPage();
      }
      if (!block.textContent && !block.querySelector("img, br")) continue;
    }
    section.append(block);
  }
}

// Approximate automatic page breaks using the browser's unzoomed layout.
// Measure first, then move whole paragraphs, list items and unmerged rows.
// Oversize indivisible blocks can extend a page rather than being clipped.
function flowPages(article, page) {
  const measured = Array.from(article.children, section => {
    if (section.offsetHeight <= Math.ceil(page.height)) return;
    const style = getComputedStyle(section);
    const available = page.height - parseFloat(style.paddingTop) - parseFloat(style.paddingBottom);
    const items = [];
    let bottom = section.getBoundingClientRect().top + parseFloat(style.paddingTop);
    for (const block of section.children) {
      const rect = block.getBoundingClientRect();
      const gap = Math.max(0, rect.top - bottom);
      bottom = rect.bottom;
      const list = block.matches("ul,ol");
      const table = block.matches("table") && block.tBodies.length === 1 && !block.querySelector("[rowspan]");
      // Keep unusually large headers intact instead of multiplying them across pages.
      const header = block.tHead?.getBoundingClientRect().height || 0;
      const parts = list ? block.children : table && header < available / 2 ? block.tBodies[0].rows : null;
      if (!parts?.length) {
        items.push({block, gap, height:rect.height, heading:block.matches("h1,h2,h3,h4,h5,h6")});
        continue;
      }
      let last = rect.top + header;
      Array.from(parts).forEach((part, i) => {
        const box = part.getBoundingClientRect();
        items.push({block, part, i, table, header, height:box.height, gap:i ? box.top - last : gap});
        last = box.bottom;
      });
    }
    return {section, items, available};
  });

  for (const group of measured) {
    if (!group) continue;
    const {section, items, available} = group;
    section.replaceChildren();
    let current = section, used = 0, container;
    items.forEach(({block, part, i, table, header, height, gap, heading}, index) => {
      const next = items[index + 1];
      const reserve = heading && next ? next.gap + (next.header || 0) + next.height : 0;
      if (used && used + gap + height + (i === 0 ? header : 0) + reserve > available) {
        const fresh = section.cloneNode(false);
        current.after(fresh);
        current = fresh;
        used = 0;
      }
      if (!part) {
        current.append(block);
      } else {
        if (!i || !used) {
          const copy = block.cloneNode(false);
          current.append(copy);
          if (table) {
            if (block.tHead) copy.append(block.tHead.cloneNode(true));
            container = copy.createTBody();
            used += header;
          } else {
            if (copy.matches("ol")) copy.start = i + 1;
            container = copy;
          }
        }
        container.append(part);
      }
      used += height + Math.max(0, gap);
    });
  }
}

export async function wordView(stage, {html, layout}) {
  const content = DOMPurify.sanitize(html, {
    RETURN_DOM_FRAGMENT:true,
    ALLOWED_TAGS:"p br strong em u s sup sub h1 h2 h3 h4 h5 h6 table thead tbody tr td th ol ul li blockquote pre code img".split(" "),
    ALLOWED_ATTR:["src","alt","colspan","rowspan","class"],
    ALLOW_DATA_ATTR:false
  });
  for (const el of content.querySelectorAll("[class]")) {
    if (!/^(word-title|word-subtitle|word-break)$/.test(el.className)) el.removeAttribute("class");
  }
  const sanitized = new Set();
  const article = document.createElement("article");
  const page = {width:794, height:1123, padding:"72px"};
  applyLayout(content, layout, page, sanitized);
  for (const img of content.querySelectorAll("img")) {
    const src = img.getAttribute("src") || "";
    if (rasterDataURI.test(src) || sanitized.has(src)) continue;
    const m = src.match(svgDataURI);
    if (m) {
      let clean = "";
      try { clean = sanitizeSVG(new TextDecoder().decode(fromBase64(m[1]))); } catch { /* Invalid base64/SVG. */ }
      if (clean) {
        img.setAttribute("src", clean);
        sanitized.add(clean);
        continue;
      }
    }
    img.remove();
  }
  paginate(article, content, page);
  await Promise.all(Array.from(article.querySelectorAll("img"), img => img.decode().catch(() => {})));
  stage.replaceChildren(article);
  flowPages(article, page);

  // Search across style changes within a paragraph, including inside cells.
  const entries = Array.from(article.querySelectorAll(blocks), block => {
    const nodes = textNodes(block);
    return {block, nodes, text:nodes.map(n => n.data).join("").toLowerCase()};
  });
  let previous, index, offset;
  return {
    resize(value) {
      const scale = value ?? Math.min(1, Math.max(1, stage.clientWidth - 24) / page.width);
      article.style.zoom = scale;
      return scale;
    },
    find(query, dir = 1) {
      if (!query || !entries.length) return false;
      if (query !== previous) {
        previous = query;
        index = dir > 0 ? 0 : entries.length - 1;
        offset = null;
      }
      for (let n = 0; n <= entries.length; n++) {
        const {block, nodes, text} = entries[index];
        const limit = offset === null ? text.length : offset - query.length;
        const at = dir > 0 ? text.indexOf(query, offset === null ? 0 : offset + query.length)
          : limit < 0 ? -1 : text.lastIndexOf(query, limit);
        if (at >= 0) {
          offset = at;
          function position(pos) {
            for (const node of nodes) {
              if (pos <= node.length) return [node, pos];
              pos -= node.length;
            }
            return [block, block.childNodes.length];
          }
          block.scrollIntoView({block:"center"});
          getSelection().setBaseAndExtent(...position(at), ...position(at + query.length));
          return true;
        }
        index = (index + dir + entries.length) % entries.length;
        offset = null;
      }
      return false;
    }
  };
}
