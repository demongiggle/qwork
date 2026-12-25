// Check OOXML structure and guard against extreme compression ratios before passing them to either parser.
function checkArchive(buffer, word) {
  const view = new DataView(buffer);
  const u32 = i => view.getUint32(i, true);
  const u16 = i => view.getUint16(i, true);
  let end = buffer.byteLength - 22;
  while (end >= 0 && u32(end) !== 0x06054b50) end--;
  if (end < 0 || u16(end + 10) > 5000) throw Error();
  const layout = {};
  let offset = u32(end + 16), total = 0, found = false;
  for (let i = 0; i < u16(end + 10); i++) {
    if (u32(offset) !== 0x02014b50 || u16(offset + 8) & 1) throw Error();
    total += u32(offset + 24);
    if (total > buffer.byteLength * 1000) throw Error();
    const name = new TextDecoder().decode(new Uint8Array(buffer, offset + 46, u16(offset + 28)));
    if (name === (word ? "word/document.xml" : "xl/workbook.xml")) found = true;
    if (word && (name === "word/document.xml" || name === "word/styles.xml")) {
      layout[name] = {offset:u32(offset + 42), compressed:u32(offset + 20), size:u32(offset + 24), method:u16(offset + 10)};
    }
    offset += 46 + u16(offset + 28) + u16(offset + 30) + u16(offset + 32);
  }
  if (!found || offset !== end) throw Error();
  return layout;
}

// Read only the two optional layout inputs. Bound this extra pass separately
// so large documents and older browsers still get Mammoth's semantic preview.
async function wordLayout(buffer, entries) {
  async function read({offset, compressed, size, method}) {
    if (!size || size > 4 * 1024 * 1024) return;
    const view = new DataView(buffer, offset);
    const start = offset + 30 + view.getUint16(26, true) + view.getUint16(28, true);
    const input = new Uint8Array(buffer, start, compressed);
    let bytes;
    if (method === 0 && size === compressed) bytes = input;
    if (method === 8) {
      const stream = new Blob([input]).stream().pipeThrough(new DecompressionStream("deflate-raw"));
      const reader = stream.getReader();
      bytes = new Uint8Array(size);
      let pos = 0;
      for (;;) {
        const {value, done} = await reader.read();
        if (done) break;
        if (pos + value.length > size) { await reader.cancel(); return; }
        bytes.set(value, pos);
        pos += value.length;
      }
      if (pos !== size) return;
    }
    return bytes && new TextDecoder().decode(bytes);
  }
  try {
    const document = await read(entries["word/document.xml"]);
    if (document) return {document, styles:await read(entries["word/styles.xml"] || {})};
  } catch { /* Layout is optional. */ }
}

// Evaluate only missing formula results, inside the disposable Office worker.
// Cached results stay authoritative. Literal strings must never become formulas.
async function calculate(book) {
  const {default: init, Model} = await import("/ironcalc-0.9.1/wasm.js");
  await init();
  const model = new Model("Preview", "en", "UTC", "en");
  try {
    model.pauseEvaluation();
    book.SheetNames.forEach((name, i) => {
      if (i) model.newSheet();
    });
    // Avoid collisions with default names when sheets are reordered.
    book.SheetNames.forEach((_, i) => model.renameSheet(i, "_preview_" + i));
    book.SheetNames.forEach((name, i) => model.renameSheet(i, name));
    const missing = [];
    book.SheetNames.forEach((name, i) => {
      for (const [key, cell] of Object.entries(book.Sheets[name])) {
        if (key.startsWith("!")) continue;
        const {r, c} = XLSX.utils.decode_cell(key);
        let input;
        if (cell.t === "z" && cell.f) {
          input = "=" + cell.f;
          missing.push({cell, i, r, c});
        } else if (cell.t === "z" || cell.v == null) continue;
        else if (cell.t === "s" || cell.t === "str") input = "'" + cell.v;
        else if (cell.t === "e") input = XLSX.utils.format_cell(cell);
        else input = String(cell.v);
        model.setUserInput(i, r+1, c+1, input);
      }
    });
    model.resumeEvaluation();
    model.evaluate();
    for (const {cell, i, r, c} of missing) {
      const value = model.getFormattedCellValue(i, r+1, c+1);
      if (model.getCellType(i, r+1, c+1) === 1 && value && Number.isFinite(Number(value))) {
        cell.t = "n";
        cell.v = Number(value);
        delete cell.w;
      } else {
        cell.w = value;
      }
    }
  } finally {
    model.free();
  }
}

// Extract the specific style records missing from SheetJS cell objects.
function sheetMetadata(book, id) {
  const decode = path => new TextDecoder().decode(book.files[path]?.content);
  const rels = decode("xl/_rels/workbook.xml.rels");
  const rel = rels.match(/<(?:\w+:)?Relationship\s[^>]*>/g)?.find(tag => attr(tag, "Id") === id);
  const indices = new Map();
  if (!rel) return {indices, rules:[], frozen:0};
  const path = new URL(attr(rel, "Target"), "https://archive.invalid/xl/workbook.xml").pathname.slice(1);
  const xml = decode(path);
  for (const [tag] of xml.matchAll(/<(?:\w+:)?c\s[^>]*>/g)) {
    const index = Number(attr(tag, "s"));
    if (index) indices.set(attr(tag, "r"), index);
  }
  const pane = xml.match(/<pane\s[^>]*>/)?.[0] || "";
  const split = Number(attr(pane, "ySplit"));
  const frozen = attr(pane, "state") === "frozen" && Number.isInteger(split) && split > 0 && split < 1048576 ? split : 0;
  const rules = xml.match(/<conditionalFormatting\s[^>]*>[\s\S]*?<\/conditionalFormatting>/g) || [];
  return {indices, rules, frozen};
}

function attr(tag, key) {
  return tag.match(new RegExp(`\\s${key}=["']([^"']+)["']`))?.[1];
}

// Support two-color min/max scales and exact text highlights. Only iterate
// existing cells so a rule spanning a whole column cannot expand the grid.
function applyHighlights(rules, sheet, formats, dxfs) {
  const rgb = tag => attr(tag, "rgb")?.slice(-6);
  for (const rule of rules) {
    const range = attr(rule, "sqref");
    if (!/^[A-Z]{1,3}\d+:[A-Z]{1,3}\d+$/.test(range)) continue;
    const {s,e} = XLSX.utils.decode_range(range);
    const cells = [];
    for (const [pos, style] of formats) {
      const r = Math.floor(pos / 16384), c = pos % 16384;
      if (r < s.r || r > e.r || c < s.c || c > e.c) continue;
      const cell = sheet[XLSX.utils.encode_cell({r,c})];
      if (cell) cells.push({style, cell});
    }
    if (attr(rule, "type") === "colorScale") {
      const colors = (rule.match(/<color\s[^>]*>/g) || []).map(rgb);
      if (colors.length !== 2 || !colors.every(Boolean) || !rule.includes('type="min"') || !rule.includes('type="max"')) continue;
      let low = Infinity, high = -Infinity;
      for (const {cell} of cells) {
        if (cell.t !== "n") continue;
        low = Math.min(low, cell.v);
        high = Math.max(high, cell.v);
      }
      for (const {cell, style} of cells) {
        if (cell.t !== "n") continue;
        const t = (cell.v - low) / (high - low || 1);
        style.fill = [0, 2, 4].map(i => {
          const [a,b] = colors.map(color => parseInt(color.slice(i, i+2), 16));
          return Math.round(a + (b-a)*t).toString(16).padStart(2, "0");
        }).join("");
      }
    } else if (attr(rule, "type") === "cellIs" && attr(rule, "operator") === "equal") {
      const literal = rule.match(/<formula>"([^"]+)"<\/formula>/)?.[1];
      const dxf = dxfs[Number(attr(rule, "dxfId"))];
      if (!literal || !dxf) continue;
      const fill = rgb(dxf.match(/<fgColor\s[^>]*>/)?.[0] || "");
      const color = rgb(dxf.match(/<color\s[^>]*>/)?.[0] || "");
      for (const {cell, style} of cells) {
        if (cell.v !== literal) continue;
        if (fill) style.fill = fill;
        if (color) style.color = color;
      }
    }
  }
}

async function workbook(buffer) {
  importScripts("/xlsx-0.20.3.js");
  const book = XLSX.read(buffer, {cellHTML:false, cellFormula:true, cellStyles:true, cellNF:true, bookFiles:true});
  if (book.SheetNames.some(name => Object.values(book.Sheets[name]).some(cell => cell.t === "z" && cell.f))) {
    try { await calculate(book); } catch { /* Fall back to showing formula text. */ }
  }
  const dxfs = new TextDecoder().decode(book.files["xl/styles.xml"]?.content).match(/<dxf>[\s\S]*?<\/dxf>/g) || [];
  const styles = (book.Styles?.CellXf || []).map(xf => {
    const font = book.Styles.Fonts?.[xf.fontId] || {};
    return {color:font.color?.rgb, bold:font.bold, italic:font.italic, size:font.sz, align:xf.alignment?.horizontal, wrap:xf.alignment?.wrapText};
  });
  // Pass just the drawing parts and relationships to the browser's XML parser.
  const parts = new Map();
  for (const [path, entry] of Object.entries(book.files)) {
    if (/^xl\/(?:_rels\/workbook\.xml\.rels|worksheets\/_rels\/[^/]+\.rels|drawings\/(?:_rels\/[^/]+\.rels|[^/]+\.xml)|charts\/[^/]+\.xml|media\/[^/]+\.(?:png|jpe?g|webp|gif|bmp))$/i.test(path)) {
      parts.set(path, entry.content);
    }
  }
  const hasCharts = Array.from(parts.keys()).some(path => path.startsWith("xl/charts/"));
  const sheets = book.SheetNames.map((name, index) => {
    const sheet = book.Sheets[name], rows = [], numbers = new Map();
    const id = book.Workbook?.Sheets?.[index]?.id;
    const {indices, rules, frozen} = sheetMetadata(book, id), formats = new Map();
    const merges = sheet["!merges"] || [], cols = sheet["!cols"] || [], heights = sheet["!rows"] || [];
    let width = Math.max(1, Math.min(16384, cols.length));
    for (const {e} of merges) {
      if (e.r < 1048576 && e.c < 16384) {
        rows.length = Math.max(rows.length, e.r + 1);
        width = Math.max(width, e.c + 1);
      }
    }
    for (const key of Object.keys(sheet)) {
      if (key.startsWith("!")) continue;
      const {r, c} = XLSX.utils.decode_cell(key);
      const cell = sheet[key];
      const text = cell.t === "z" && cell.f ? cell.w || "=" + cell.f : XLSX.utils.format_cell(cell);
      const style = indices.get(key);
      if (rules.length || style || cell.f || cell.c || cell.l || cell.t === "n") {
        formats.set(r * 16384 + c, {style, fill:cell.s?.fgColor?.rgb, formula:cell.f,
          number:cell.t === "n", note:cell.c?.map(note => note.t).join("\n"), link:cell.l?.Target});
      }
      if (r >= 1048576 || c >= 16384) throw Error(); // XLSX worksheet bounds
      (rows[r] ||= [])[c] = text;
      // Currency, percent and other formatted strings are not chart values.
      if (hasCharts && sheet[key].t === "n" && String(sheet[key].v) !== text) {
        numbers.set(r * 16384 + c, sheet[key].v);
      }
      width = Math.max(width, c + 1);
    }
    applyHighlights(rules, sheet, formats, dxfs);
    return {name, rows, width, numbers, id, formats, merges, styles, frozen,
      widths:cols.map(col => col?.width ? Math.round(col.width * 7) : undefined),
      heights:heights.map(row => row?.hpt ? Math.round(row.hpt * 4 / 3) : undefined)};
  });
  return {sheets, parts};
}

onmessage = async ({data:{buffer, word}}) => {
  try {
    const entries = checkArchive(buffer, word);
    if (!word) return postMessage(await workbook(buffer));
    importScripts("/mammoth-1.13.1.js");
    const result = await mammoth.convertToHtml({arrayBuffer:buffer}, {
      externalFileAccess:false, includeEmbeddedStyleMap:false, ignoreEmptyParagraphs:false,
      styleMap:["p.Title => h1.word-title:fresh", "p.Subtitle => p.word-subtitle:fresh",
        "p[style-name='Title'] => h1.word-title:fresh", "p[style-name='Subtitle'] => p.word-subtitle:fresh",
        "u => u", "strike => s", "br[type='page'] => br.word-break"],
      convertImage:mammoth.images.imgElement(async image => {
        if (!/^image\/(png|jpeg|gif|webp)$/.test(image.contentType)) return {};
        return {src:"data:" + image.contentType + ";base64," + await image.readAsBase64String()};
      })
    });
    postMessage({html:result.value, layout:await wordLayout(buffer, entries)});
  } catch {
    postMessage({error:true});
  }
};
