// Resolve OOXML package links against archive entries only. Never load a
// workbook-supplied URL or insert workbook XML into the document.
const first = (node, tag) => node?.getElementsByTagNameNS("*", tag)[0];
const all = (node, tag) => Array.from(node?.getElementsByTagNameNS("*", tag) || []);
const pixels = value => Number(value || 0) / 9525; // English Metric Units at 96 dpi

function marker(node) {
  return {
    col: Number(first(node, "col")?.textContent || 0),
    row: Number(first(node, "row")?.textContent || 0),
    x: pixels(first(node, "colOff")?.textContent),
    y: pixels(first(node, "rowOff")?.textContent)
  };
}

function valid(point) {
  return Number.isInteger(point.col) && point.col >= 0 && point.col < 16384 &&
    Number.isInteger(point.row) && point.row >= 0 && point.row < 1048576 &&
    Number.isFinite(point.x) && Number.isFinite(point.y);
}

function anchorBox(anchor) {
  const from = marker(first(anchor, "from"));
  if (!valid(from)) return;
  const end = first(anchor, "to");
  if (end) {
    const to = marker(end);
    if (valid(to)) return {from, to};
    return;
  }
  const pos = first(anchor, "pos");
  if (pos) {
    from.x = pixels(pos.getAttribute("x"));
    from.y = pixels(pos.getAttribute("y"));
  }
  const ext = first(anchor, "ext");
  const width = pixels(ext?.getAttribute("cx")), height = pixels(ext?.getAttribute("cy"));
  if (valid(from) && width > 0 && height > 0 && width < 1e7 && height < 1e7) return {from, width, height};
}

function picture(bytes, path) {
  const type = path.split(".").pop().toLowerCase().replace(/^jpg$/, "jpeg");
  return new Promise(resolve => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result);
    reader.onerror = () => resolve(null);
    reader.readAsDataURL(new Blob([bytes], {type:"image/" + type}));
  });
}

export async function loadDrawings({parts, sheets}) {
  const decoder = new TextDecoder(), parser = new DOMParser();
  const images = new Map();
  function xml(path) {
    const bytes = parts.get(path);
    if (!bytes) return;
    const text = decoder.decode(bytes);
    if (!text.includes("<!DOCTYPE")) return parser.parseFromString(text, "application/xml");
  }
  function links(path) {
    const rels = xml(path.replace(/[^/]+$/, "_rels/$&.rels"));
    const result = new Map();
    for (const rel of all(rels, "Relationship")) {
      const target = rel.getAttribute("Target");
      if (!target || rel.getAttribute("TargetMode") === "External" || /[:\\]|^\/\//.test(target)) continue;
      const key = new URL(target, "https://archive.invalid/" + path).pathname.slice(1);
      result.set(rel.getAttribute("Id"), key);
    }
    return result;
  }
  const workbook = links("xl/workbook.xml");
  for (const sheet of sheets) {
    const path = workbook.get(sheet.id);
    if (!path) continue;
    for (const drawing of links(path).values()) {
      if (!drawing.startsWith("xl/drawings/")) continue;
      const targets = links(drawing);
      for (const anchor of xml(drawing)?.documentElement.children || []) {
        const box = anchorBox(anchor);
        if (!box) continue;
        const blip = first(anchor, "blip"), chart = first(anchor, "chart");
        const ref = Array.from((blip || chart)?.attributes || []).find(a => a.localName === (blip ? "embed" : "id"));
        const target = targets.get(ref?.value);
        if (!parts.has(target)) continue;
        let src;
        if (blip && target.startsWith("xl/media/")) {
          if (!images.has(target)) images.set(target, await picture(parts.get(target), target));
          src = images.get(target);
        } else if (chart && target.startsWith("xl/charts/")) {
          src = chartImage(xml(target), sheets);
        }
        if (!src) continue;
        const image = new Image();
        image.alt = first(anchor, "cNvPr")?.getAttribute("name") || "Worksheet drawing";
        image.src = src;
        image.className = "doc-drawing";
        (sheet.drawings ||= []).push({...box, image});
        sheet.width = Math.max(sheet.width, box.from.col + 1, box.to?.col || 0);
      }
    }
  }
}

// Charts may store a value cache or reference a rectangular worksheet range.
function seriesValues(node, sheets, numeric = false) {
  const points = all(node, "pt");
  if (points.length) {
    const values = [];
    for (const point of points) {
      const i = Number(point.getAttribute("idx"));
      if (Number.isInteger(i) && i >= 0 && i < 10000) values[i] = first(point, "v")?.textContent;
    }
    return values;
  }
  const formula = first(node, "f")?.textContent;
  const range = formula?.match(/^(.+)!\$?([A-Z]{1,3})\$?(\d+)(?::\$?([A-Z]{1,3})\$?(\d+))?$/);
  if (!range) return [];
  const name = range[1].replace(/^'(.*)'$/, "$1").replaceAll("''", "'");
  const sheet = sheets.find(s => s.name === name);
  if (!sheet) return [];
  const col = letters => [...letters].reduce((n, ch) => n * 26 + ch.charCodeAt(0) - 64, 0) - 1;
  const left = col(range[2]), right = col(range[4] || range[2]);
  const top = Number(range[3]), bottom = Number(range[5] || range[3]);
  if (top < 1 || bottom > 1048576 || right >= 16384 || right < left || bottom < top || (bottom - top + 1) * (right - left + 1) > 10000) return [];
  const values = [];
  for (let r = top; r <= bottom; r++) {
    for (let c = left; c <= right; c++) {
      const raw = numeric ? sheet.numbers.get((r - 1) * 16384 + c) : undefined;
      values.push(raw ?? sheet.rows[r - 1]?.[c]);
    }
  }
  return values;
}

function chartImage(doc, sheets) {
  const canvas = document.createElement("canvas");
  canvas.width = 960;
  canvas.height = 520;
  const ctx = canvas.getContext("2d");
  const title = all(first(doc, "title"), "t").map(t => t.textContent).join("");
  ctx.fillStyle = "white";
  ctx.fillRect(0, 0, 960, 520);
  ctx.fillStyle = "#243244";
  ctx.textAlign = "center";
  ctx.font = "bold 30px sans-serif";
  ctx.fillText(title || "Chart", 480, 44, 900);
  const plot = first(doc, "barChart") || first(doc, "lineChart") || first(doc, "pieChart");
  const series = all(plot, "ser").slice(0, 32);
  const labels = seriesValues(first(series[0], "cat"), sheets);
  const data = series.map(s => seriesValues(first(s, "val"), sheets, true).map(v => v != null && String(v).trim() ? Number(v) : NaN));
  const values = data.flat().filter(Number.isFinite);
  ctx.font = "24px sans-serif";
  if (!values.length) {
    ctx.fillText(plot ? "Chart values unavailable. Recalculate and save in Excel." : "Open in Excel to view this chart.", 480, 265, 880);
    return canvas.toDataURL();
  }
  const colors = ["#356ab7", "#e57943", "#219487", "#9372bf", "#eab54a", "#408ea3"];
  const partial = data.some(row => row.length !== row.filter(Number.isFinite).length);
  if (partial) {
    ctx.font = "18px sans-serif";
    ctx.fillStyle = "#a23c1d";
    ctx.fillText("Some source values are unavailable. Showing numeric values only.", 480, 77);
  }
  if (plot.localName === "pieChart") {
    const total = data[0].reduce((sum, v) => sum + (Number.isFinite(v) ? Math.abs(v) : 0), 0);
    let angle = -Math.PI / 2;
    const spacing = Math.min(44, 380 / data[0].length);
    ctx.font = "22px sans-serif";
    data[0].forEach((v, i) => {
      const share = total && Number.isFinite(v) ? Math.abs(v) / total : 0;
      const next = angle + share * 2 * Math.PI;
      ctx.fillStyle = colors[i % colors.length];
      ctx.beginPath();
      ctx.moveTo(270, 290);
      ctx.arc(270, 290, 192, angle, next);
      ctx.fill();
      angle = next;
      if (i >= 14) return;
      const y = 290 + (i - (Math.min(14, data[0].length) - 1) / 2) * Math.max(27, spacing);
      ctx.fillRect(525, y - 13, 20, 20);
      ctx.fillStyle = "#243244";
      ctx.textAlign = "left";
      ctx.fillText(labels[i] || String(i + 1), 560, y + 5, 145);
      ctx.textAlign = "right";
      ctx.fillText(Number.isFinite(v) ? v.toLocaleString() + "  (" + (share * 100).toFixed(1) + "%)" : "Unavailable", 930, y + 5, 205);
    });
    return canvas.toDataURL();
  }
  let min = 0, max = 0;
  for (const v of values) { min = Math.min(min, v); max = Math.max(max, v); }
  const y = v => 438 - 334 * (v - min) / (max - min || 1);
  const count = Math.max(...data.map(row => row.length));
  const step = 810 / count;
  ctx.font = "20px sans-serif";
  ctx.textAlign = "right";
  for (let i = 0; i <= 4; i++) {
    const v = min + (max - min || 1) * i / 4;
    ctx.fillStyle = "#dae0ea";
    ctx.fillRect(120, y(v), 810, 2);
    ctx.fillStyle = "#354257";
    ctx.fillText(Number(v.toPrecision(4)).toLocaleString(), 108, y(v) + 6, 98);
  }
  ctx.textAlign = "center";
  for (let i = 0; i < count; i += Math.ceil(count / 12)) {
    ctx.fillText(labels[i] || String(i + 1), 120 + (i + .5) * step, 478, Math.max(60, step - 6));
  }
  data.forEach((row, j) => {
    ctx.strokeStyle = ctx.fillStyle = colors[j % colors.length];
    const width = step * .78 / data.length;
    ctx.lineWidth = 4;
    ctx.beginPath();
    let connected = false;
    row.forEach((v, i) => {
      if (!Number.isFinite(v)) { connected = false; return; }
      const x = 120 + (i + .5) * step;
      if (plot.localName === "barChart") {
        ctx.fillRect(120 + (i + .11) * step + j * width, y(v), width, y(0) - y(v));
        if (data.length === 1 && width > 55 && first(plot, "showVal")?.getAttribute("val") === "1") {
          ctx.fillText(v.toLocaleString(), x, y(v) - 7, width);
        }
      } else {
        if (connected) ctx.lineTo(x, y(v));
        else ctx.moveTo(x, y(v));
        connected = true;
      }
    });
    ctx.stroke();
  });
  return canvas.toDataURL();
}
