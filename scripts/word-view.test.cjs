const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const {deflateRawSync} = require("node:zlib");
const vm = require("node:vm");

const source = name => readFileSync(join(__dirname, "../internal/server/web", name), "utf8");
const context = vm.createContext({});
const worker = vm.createContext({Blob, TextDecoder, DecompressionStream});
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
