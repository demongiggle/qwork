// Mammoth owns content, lists, links and images. Apply a narrow subset of
// WordprocessingML formatting to matching sanitized text, never raw XML/CSS.
const ns = "http://schemas.openxmlformats.org/wordprocessingml/2006/main";
const child = (node, tag) => Array.from(node?.children || []).find(e => e.namespaceURI === ns && e.localName === tag);
const attr = (node, key = "val") => node?.getAttributeNS(ns, key);
const val = (node, tag) => attr(child(node, tag));
const hex = value => /^[a-f0-9]{6}$/i.test(value) ? "#" + value : "";
const blocks = "p,h1,h2,h3,h4,h5,h6,li,blockquote,pre";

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

function applyLayout(fragment, layout, page) {
  const doc = parse(layout?.document);
  if (!doc) return;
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
    const extents = p.getElementsByTagNameNS("http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing", "extent");
    el.querySelectorAll("img").forEach((img, i) => {
      const width = Number(extents[i]?.getAttribute("cx")) / 9525;
      if (width > 0 && width <= 8000) img.style.width = width + "px";
    });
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
  for (const img of content.querySelectorAll("img")) {
    if (!/^data:image\/(png|jpeg|gif|webp);base64,/i.test(img.getAttribute("src"))) img.remove();
  }
  const article = document.createElement("article");
  const page = {width:794, height:1123, padding:"72px"};
  applyLayout(content, layout, page);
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
