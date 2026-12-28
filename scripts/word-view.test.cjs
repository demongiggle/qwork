const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const {deflateRawSync, gunzipSync} = require("node:zlib");
const vm = require("node:vm");

const source = name => readFileSync(join(__dirname, "../internal/server/web", name), "utf8");
const mammothSrc = gunzipSync(readFileSync(join(__dirname, "../internal/server/web/vendor/mammoth-1.13.1.js.gz"))).toString("utf8");

// Minimal XML/SVG DOM shim so sanitizeSVG and applyDrawings can be tested in Node without extra dependencies.
function parseXMLTree(xml) {
  const stack = [{children: [], childNodes: [], ns: {"": "", xml: "http://www.w3.org/XML/1998/namespace"}}];
  const token = /<!--[\s\S]*?-->|<\?[\s\S]*?\?>|<\/([A-Za-z_][\w:.-]*)\s*>|<([A-Za-z_][\w:.-]*)((?:\s+[^<>'"=]+=(?:"[^"]*"|'[^']*'))*)\s*(\/?)>|([^<]+)/g;
  let m, last = 0;
  const makeNode = (name, rawAttrs, parentNS) => {
    const ns = {...parentNS};
    const attrs = [];
    for (const [, k, q1, q2] of rawAttrs.matchAll(/\s+([A-Za-z_][\w:.-]*)\s*=\s*(?:"([^"]*)"|'([^']*)')/g)) {
      const value = q1 ?? q2 ?? "";
      if (k === "xmlns") ns[""] = value;
      else if (k.startsWith("xmlns:")) ns[k.slice(6)] = value;
      attrs.push({name: k, value});
    }
    const [prefix, local] = name.includes(":") ? name.split(":", 2) : ["", name];
    const el = {
      nodeType: 1, tagName: name, prefix, localName: local, namespaceURI: ns[prefix] || "",
      ns, parentElement: null, children: [], childNodes: [], style: {},
      attributes: attrs.map(({name: k, value}) => {
        const [ap, al] = k.includes(":") ? k.split(":", 2) : ["", k];
        return {name: k, prefix: ap, localName: al, namespaceURI: ap ? (ns[ap] || "") : "", value};
      }),
      getAttribute(k) { return this.attributes.find(a => a.name === k)?.value ?? null; },
      getAttributeNS(uri, k) {
        return this.attributes.find(a => a.localName === k && (!uri || a.namespaceURI === uri))?.value ?? null;
      },
      setAttribute(k, v) {
        const cur = this.attributes.find(a => a.name === k);
        if (cur) { cur.value = String(v); return; }
        const [ap, al] = k.includes(":") ? k.split(":", 2) : ["", k];
        this.attributes.push({name: k, prefix: ap, localName: al, namespaceURI: "", value: String(v)});
      },
      removeAttributeNode(a) { this.attributes = this.attributes.filter(x => x !== a); },
      remove() {
        const p = this.parentElement;
        if (!p) return;
        p.children = p.children.filter(x => x !== this);
        p.childNodes = p.childNodes.filter(x => x !== this);
        this.parentElement = null;
      },
      append(c) { c.parentElement = this; this.children.push(c); this.childNodes.push(c); },
      before(c) {
        const p = this.parentElement;
        if (!p) return;
        c.parentElement = p;
        const ci = p.children.indexOf(this), ni = p.childNodes.indexOf(this);
        p.children.splice(ci, 0, c);
        p.childNodes.splice(ni, 0, c);
      },
      querySelectorAll(sel) {
        const out = [];
        const walk = n => {
          for (const c of n.children) {
            if (c.localName === sel) out.push(c);
            walk(c);
          }
        };
        walk(this);
        return out;
      },
      getElementsByTagNameNS(uri, tag) {
        const out = [];
        const walk = n => {
          for (const c of n.children) {
            if ((tag === "*" || c.localName === tag) && (uri === "*" || c.namespaceURI === uri)) out.push(c);
            walk(c);
          }
        };
        walk(this);
        return out;
      },
      get textContent() { return this.childNodes.map(c => c.nodeType === 3 ? c.data : c.textContent || "").join(""); }
    };
    return el;
  };
  while ((m = token.exec(xml))) {
    if (m.index !== last) return {documentElement: null, getElementsByTagNameNS: () => [{}]};
    last = token.lastIndex;
    const top = stack[stack.length - 1];
    if (m[0].startsWith("<!--")) {
      const c = {nodeType: 8, parentElement: top, remove() { top.childNodes = top.childNodes.filter(x => x !== this); }};
      top.childNodes.push(c);
    } else if (m[0].startsWith("<?")) {
      if (!/^<\?xml\s/i.test(m[0])) {
        const pi = {nodeType: 7, parentElement: top, remove() { top.childNodes = top.childNodes.filter(x => x !== this); }};
        top.childNodes.push(pi);
      }
    } else if (m[1]) {
      if (stack.length < 2 || top.tagName !== m[1]) return {documentElement: null, getElementsByTagNameNS: () => [{}]};
      stack.pop();
    } else if (m[2]) {
      const el = makeNode(m[2], m[3], top.ns);
      el.parentElement = top;
      top.children.push(el);
      top.childNodes.push(el);
      if (!m[4]) stack.push(el);
    } else if (m[5]) {
      top.childNodes.push({nodeType: 3, data: m[5]});
    }
  }
  if (last !== xml.length || stack.length !== 1 || stack[0].children.length !== 1) {
    return {documentElement: null, getElementsByTagNameNS: () => [{}]};
  }
  const root = stack[0].children[0];
  root.parentElement = null;
  return {
    documentElement: root,
    getElementsByTagNameNS: (uri, tag) => {
      const list = root.getElementsByTagNameNS(uri, tag);
      if ((tag === "*" || root.localName === tag) && (uri === "*" || root.namespaceURI === uri)) list.unshift(root);
      return list;
    }
  };
}

function serializeXML(node) {
  if (node.nodeType === 3) return node.data;
  if (node.nodeType !== 1) return "";
  const attrs = node.attributes.map(a => ` ${a.name}="${a.value.replaceAll("&", "&amp;").replaceAll('"', "&quot;")}"`).join("");
  if (!node.childNodes.length) return `<${node.tagName}${attrs}/>`;
  return `<${node.tagName}${attrs}>${node.childNodes.map(serializeXML).join("")}</${node.tagName}>`;
}

// Build a valid stored-entry ZIP archive in memory.
function buildZip(files) {
  const locals = [], centrals = [];
  let offset = 0;
  for (const [name, content] of Object.entries(files)) {
    const nameBytes = Buffer.from(name, "utf8");
    const data = Buffer.isBuffer(content) ? content : Buffer.from(content, "utf8");
    const local = Buffer.alloc(30 + nameBytes.length);
    local.writeUInt32LE(0x04034b50, 0);
    local.writeUInt16LE(20, 4);
    local.writeUInt32LE(data.length, 18);
    local.writeUInt32LE(data.length, 22);
    local.writeUInt16LE(nameBytes.length, 26);
    nameBytes.copy(local, 30);
    locals.push(local, data);

    const central = Buffer.alloc(46 + nameBytes.length);
    central.writeUInt32LE(0x02014b50, 0);
    central.writeUInt16LE(20, 4);
    central.writeUInt16LE(20, 6);
    central.writeUInt32LE(data.length, 20);
    central.writeUInt32LE(data.length, 24);
    central.writeUInt16LE(nameBytes.length, 28);
    central.writeUInt32LE(offset, 42);
    nameBytes.copy(central, 46);
    centrals.push(central);
    offset += local.length + data.length;
  }
  const cd = Buffer.concat(centrals);
  const eocd = Buffer.alloc(22);
  eocd.writeUInt32LE(0x06054b50, 0);
  eocd.writeUInt16LE(centrals.length, 8);
  eocd.writeUInt16LE(centrals.length, 10);
  eocd.writeUInt32LE(cd.length, 12);
  eocd.writeUInt32LE(offset, 16);
  const full = Buffer.concat([...locals, cd, eocd]);
  return full.buffer.slice(full.byteOffset, full.byteOffset + full.byteLength);
}

const makeEl = tag => parseXMLTree(`<${tag}/>`).documentElement;
const context = vm.createContext({
  DOMParser: class { parseFromString(s) { return parseXMLTree(s); } },
  XMLSerializer: class { serializeToString(n) { return serializeXML(n); } },
  document: { createElement: makeEl },
  TextEncoder, TextDecoder, atob, btoa
});
const worker = vm.createContext({
  Blob, TextDecoder, TextEncoder, DecompressionStream, URL, atob, btoa,
  Uint8Array, Uint16Array, Uint32Array, Int8Array, Int16Array, Int32Array, ArrayBuffer, DataView,
  Promise, setTimeout, clearTimeout,
  importScripts: path => {
    if (path === "/mammoth-1.13.1.js") vm.runInContext(mammothSrc, worker);
  }
});
worker.self = worker;
vm.runInContext(source("office-worker.js"), worker);
vm.runInContext(source("word-view.js").replace("export async function", "async function"), context);

test("optional Word layout reads stored and deflated parts within its budget", async () => {
  const document = Buffer.from("<document>摘要</document>");
  const compressed = deflateRawSync(document);
  const styles = Buffer.from("<styles/>");
  const data = Buffer.concat([Buffer.alloc(30),compressed,Buffer.alloc(30),styles]);
  const buffer = Uint8Array.from(data).buffer;
  const main = {offset:0,compressed:compressed.length,size:document.length,method:8};
  const entries = {
    "word/document.xml":main,
    "word/styles.xml":{offset:30 + compressed.length,compressed:styles.length,size:styles.length,method:0}
  };
  assert.deepEqual({...await worker.wordLayout(buffer, entries)}, {document:String(document), styles:String(styles)});
  for (const size of [document.length - 1, document.length + 1, 5000000]) {
    main.size = size;
    assert.equal(await worker.wordLayout(buffer, entries), undefined);
  }
});

const node = (localName, attrs = {}, ...children) => ({
  localName, namespaceURI:"http://schemas.openxmlformats.org/wordprocessingml/2006/main",
  getAttributeNS: (_,key) => attrs[key] ?? null, children
});

test("Word styles use half-points and twips and only accept safe CSS values", () => {
  const style = {};
  context.runStyle(style, node("rPr", {}, node("sz",{val:"27"}),node("color",{val:"174663"})));
  context.paragraphStyle({style}, node("pPr", {}, node("jc",{val:"both"}),node("spacing",{after:"120"})));
  assert.deepEqual(style, {fontSize:"13.5pt", color:"#174663", textAlign:"justify", marginBottom:"6pt"});
  const bad = {};
  context.runStyle(bad, node("rPr", {}, node("sz",{val:"10000"}),node("color",{val:"url(x)"}),node("highlight",{val:"inherit"})));
  context.paragraphStyle({style:bad}, node("pPr",{},node("jc",{val:"auto"}),node("spacing",{before:"-2"})));
  assert.deepEqual(bad,{});
  assert.equal(context.parse('<!DOCTYPE x><document/>'), undefined);
});

test("image sniffing accepts raster formats and SVG regardless of declared MIME type", () => {
  const png = Uint8Array.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  const jpg = Uint8Array.from([0xff, 0xd8, 0xff, 0xe0]);
  const gif = new TextEncoder().encode("GIF89a");
  const webp = new TextEncoder().encode("RIFF\x00\x00\x00\x00WEBP");
  const bmp = new TextEncoder().encode("BM\x00\x00");
  const svg = new TextEncoder().encode('\ufeff<?xml version="1.0"?><!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd"><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"/>');
  const html = new TextEncoder().encode("<html><script>alert(1)</script></html>");
  assert.equal(worker.detectImageType(png, "application/octet-stream"), "image/png");
  assert.equal(worker.detectImageType(jpg, "image/jpg"), "image/jpeg");
  assert.equal(worker.detectImageType(gif, null), "image/gif");
  assert.equal(worker.detectImageType(webp, null), "image/webp");
  assert.equal(worker.detectImageType(bmp, "image/x-ms-bmp"), "image/bmp");
  assert.equal(worker.detectImageType(svg, null), "image/svg+xml");
  assert.equal(worker.detectImageType(html, "image/png"), "");
});

test("office worker converts direct SVG, svgBlip, and image/jpg DOCX embeds", async () => {
  const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==", "base64");
  const jpg = Buffer.from("/9j/4AAQSkZJRgABAQEASABIAAD/2wBDAP//////////////////////////////////////////////////////////////////////////////////////wgALCAABAAEBAREA/8QAFBABAAAAAAAAAAAAAAAAAAAAAP/aAAgBAQABPxA=", "base64");
  const svg = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 60"><text>圖表</text></svg>';
  const NS = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"
    xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"
    xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing"
    xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"
    xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"
    xmlns:asvg="http://schemas.microsoft.com/office/drawing/2016/SVG/main"`;
  const runWorker = async files => {
    let reply;
    worker.postMessage = msg => { reply = msg; };
    await worker.onmessage({data: {buffer: buildZip(files), word: true}});
    return reply;
  };
  const reply = await runWorker({
    "[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
      <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
      <Default Extension="xml" ContentType="application/xml"/>
      <Default Extension="png" ContentType="image/png"/>
      <Default Extension="jpg" ContentType="image/jpg"/>
      <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
    </Types>`,
    "_rels/.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
      <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
    </Relationships>`,
    "word/_rels/document.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
      <Relationship Id="rIdDirect" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/direct.svg"/>
      <Relationship Id="rIdPng" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/fallback.png"/>
      <Relationship Id="rIdExtSvg" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="/word/media/chart.svg"/>
      <Relationship Id="rIdJpg" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/photo.jpg"/>
      <Relationship Id="rIdEvil" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="https://evil.invalid/x.svg" TargetMode="External"/>
    </Relationships>`,
    "word/media/direct.svg": svg,
    "word/media/fallback.png": png,
    "word/media/chart.svg": svg,
    "word/media/photo.jpg": jpg,
    "word/document.xml": `<?xml version="1.0"?><w:document ${NS}><w:body>
      <w:p><w:r><w:drawing><wp:inline><wp:extent cx="1905000" cy="952500"/><wp:docPr id="1" name="Direct"/><a:graphic><a:graphicData><pic:pic><pic:blipFill><a:blip r:embed="rIdDirect"/></pic:blipFill></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>
      <w:p><w:r><w:drawing><wp:inline><wp:extent cx="1905000" cy="952500"/><wp:docPr id="2" name="SvgBlip"/><a:graphic><a:graphicData><pic:pic><pic:blipFill><a:blip r:embed="rIdPng"><a:extLst><a:ext uri="{96DAC541-7B7A-43D3-8B79-37D633B846F1}"><asvg:svgBlip r:embed="rIdExtSvg"/></a:ext></a:extLst></a:blip></pic:blipFill></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>
      <w:p><w:r><w:drawing><wp:inline><wp:extent cx="1905000" cy="952500"/><wp:docPr id="3" name="Evil"/><a:graphic><a:graphicData><pic:pic><pic:blipFill><a:blip><a:extLst><a:ext uri="{96DAC541-7B7A-43D3-8B79-37D633B846F1}"><asvg:svgBlip r:embed="rIdEvil"/></a:ext></a:extLst></a:blip></pic:blipFill></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>
      <w:p><w:r><w:drawing><wp:inline><wp:extent cx="952500" cy="952500"/><wp:docPr id="4" name="Photo"/><a:graphic><a:graphicData><pic:pic><pic:blipFill><a:blip r:embed="rIdJpg"/></pic:blipFill></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>
    </w:body></w:document>`
  });
  assert.equal(reply.error, undefined);
  assert.match(reply.html, /data:image\/svg\+xml;base64,/);
  assert.match(reply.html, /data:image\/jpeg;base64,/);
  assert.equal(reply.layout.svgs.rIdExtSvg, svg);
  assert.equal(reply.layout.svgs.rIdEvil, undefined);
});

test("SVG sanitizer preserves safe vector markup, CJK text and dimensions while stripping active content", () => {
  const decode = uri => {
    assert.match(uri, /^data:image\/svg\+xml;base64,/);
    return Buffer.from(uri.slice("data:image/svg+xml;base64,".length), "base64").toString("utf8");
  };
  const safe = decode(context.sanitizeSVG(
    '<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd">' +
    '<svg viewBox="0 0 400 200" onload="alert(1)">' +
    '<style>.a{fill:url(#g1)}</style>' +
    '<style>@import url(https://evil.invalid/a.css);</style>' +
    '<defs><linearGradient id="g1"/></defs>' +
    '<script>alert(1)</script><foreignObject><div>x</div></foreignObject>' +
    '<rect class="a" fill="url(#g1)" stroke="url(https://evil.invalid/s)" onclick="x()"/>' +
    '<use href="#g1"/><use xlink:href="https://evil.invalid/u.svg#x"/>' +
    '<animate attributeName="href" to="javascript:alert(1)"/>' +
    '<text>測試圖表</text></svg>'
  ));
  assert.match(safe, /xmlns="http:\/\/www\.w3\.org\/2000\/svg"/);
  assert.match(safe, /width="400"/);
  assert.match(safe, /height="200"/);
  assert.match(safe, /測試圖表/);
  assert.match(safe, /fill="url\(#g1\)"/);
  assert.match(safe, /href="#g1"/);
  assert.doesNotMatch(safe, /script|foreignObject|onload|onclick|@import|evil\.invalid|animate/i);

  const sized = decode(context.sanitizeSVG('<svg xmlns="http://www.w3.org/2000/svg" width="320" height="160"><rect/></svg>'));
  assert.match(sized, /viewBox="0 0 320 160"/);

  assert.equal(context.sanitizeSVG('<!DOCTYPE svg [<!ENTITY xxe "bad">]><svg xmlns="http://www.w3.org/2000/svg"/>'), "");
  assert.equal(context.sanitizeSVG('<?xml-stylesheet href="https://evil.invalid/a.xsl"?><svg xmlns="http://www.w3.org/2000/svg"/>'), "");
});

test("applyDrawings upgrades fallback PNG to svgBlip, inserts svgBlip-only drawings, and keeps valid fallback on bad SVG", () => {
  const NS = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"
    xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"
    xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing"
    xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"
    xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"
    xmlns:asvg="http://schemas.microsoft.com/office/drawing/2016/SVG/main"`;
  const goodSVG = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 200 100"><rect width="200" height="100"/></svg>';
  const badSVG = '<!DOCTYPE svg [<!ENTITY x "y">]><svg/>';
  const doc = parseXMLTree(`<w:document ${NS}><w:body>
    <w:p><w:r><w:drawing><wp:inline><wp:extent cx="2857500" cy="1428750"/><wp:docPr id="1" descr="Chart 1"/><a:graphic><a:graphicData><pic:pic><pic:blipFill><a:blip r:embed="rIdPng1"><a:extLst><a:ext><asvg:svgBlip r:embed="rIdSvg1"/></a:ext></a:extLst></a:blip></pic:blipFill></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>
    <w:p><w:r><w:drawing><wp:inline><wp:extent cx="1905000" cy="952500"/><wp:docPr id="2" title="Chart 2"/><a:graphic><a:graphicData><pic:pic><pic:blipFill><a:blip><a:extLst><a:ext><asvg:svgBlip r:embed="rIdSvg1"/></a:ext></a:extLst></a:blip></pic:blipFill></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>
    <w:p><w:r><w:drawing><wp:inline><wp:extent cx="952500" cy="952500"/><wp:docPr id="3" name="Bad"/><a:graphic><a:graphicData><pic:pic><pic:blipFill><a:blip r:embed="rIdPng2"><a:extLst><a:ext><asvg:svgBlip r:embed="rIdBad"/></a:ext></a:extLst></a:blip></pic:blipFill></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>
  </w:body></w:document>`).documentElement;
  const paragraphs = doc.getElementsByTagNameNS("http://schemas.openxmlformats.org/wordprocessingml/2006/main", "p");
  const svgs = {rIdSvg1: goodSVG, rIdBad: badSVG};
  const cache = new Map(), sanitized = new Set();

  // 1. Replaces fallback PNG with sanitized SVG and sets width from wp:extent (300px)
  const p1 = makeEl("p");
  const img1 = makeEl("img");
  img1.setAttribute("src", "data:image/png;base64,AAAA");
  p1.append(img1);
  context.applyDrawings(p1, paragraphs[0], svgs, cache, sanitized);
  assert.match(img1.getAttribute("src"), /^data:image\/svg\+xml;base64,/);
  assert.equal(img1.style.width, "300px");
  assert.equal(sanitized.has(img1.getAttribute("src")), true);

  // 2. Inserts a new <img> when <a:blip> omits r:embed and only provides svgBlip
  const p2 = makeEl("p");
  context.applyDrawings(p2, paragraphs[1], svgs, cache, sanitized);
  const imgs2 = p2.querySelectorAll("img");
  assert.equal(imgs2.length, 1);
  assert.match(imgs2[0].getAttribute("src"), /^data:image\/svg\+xml;base64,/);
  assert.equal(imgs2[0].getAttribute("alt"), "Chart 2");
  assert.equal(imgs2[0].style.width, "200px");

  // 3. Keeps existing fallback PNG when svgBlip fails sanitization
  const p3 = makeEl("p");
  const img3 = makeEl("img");
  img3.setAttribute("src", "data:image/png;base64,BBBB");
  p3.append(img3);
  context.applyDrawings(p3, paragraphs[2], svgs, cache, sanitized);
  assert.equal(img3.getAttribute("src"), "data:image/png;base64,BBBB");
  assert.equal(img3.style.width, "100px");
});
