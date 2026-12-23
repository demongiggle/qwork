// Run with node --test scripts/sheet-drawings.test.cjs
const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const vm = require("node:vm");

const context = vm.createContext({});
const source = readFileSync(join(__dirname, "../internal/server/web/sheet-drawings.js"), "utf8");
vm.runInContext(source.replace("export async function", "async function"), context);
const {anchorBox, seriesValues} = context;

// Minimal namespace-independent XML nodes for the drawing and chart readers.
function element(children = {}, attributes = {}) {
  return {
    getElementsByTagNameNS: (_, tag) => children[tag] ? [children[tag]] : [],
    getAttribute: name => attributes[name]
  };
}
const text = value => ({textContent: String(value)});

test("image anchors keep cell offsets and use 96 dpi for fixed sizes", () => {
  const from = element({col:text(1), row:text(2), colOff:text(9525)});
  const ext = element({}, {cx:"8572500", cy:"2571750"});
  const fixed = anchorBox(element({from, ext}));
  assert.deepEqual({...fixed.from}, {col:1, row:2, x:1, y:0});
  assert.equal(fixed.width, 900);
  assert.equal(fixed.height, 270);
  const to = element({col:text(6), row:text(12)});
  assert.deepEqual({...anchorBox(element({from, to})).to}, {col:6, row:12, x:0, y:0});
  assert.equal(anchorBox(element({from:element({col:text(16384)}), ext})), undefined);
});

test("chart references use formatted labels and raw numbers without inventing formula results", () => {
  const sheets = [{name:"Jan's Sales", rows:[["$120"], []], numbers:new Map([[0, 120]])}];
  const ref = element({f:text("'Jan''s Sales'!$A$1:$A$2")});
  assert.deepEqual([...seriesValues(ref, sheets)], ["$120", undefined]);
  assert.deepEqual([...seriesValues(ref, sheets, true)], [120, undefined]);
  assert.equal(seriesValues(element({f:text("'Jan''s Sales'!A1:A99999999")}), sheets).length, 0);
});
