// Run with node --test scripts/themes.test.cjs
const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const vm = require("node:vm");

function load() {
  const colors = {};
  const style = {
    setProperty(key, value) { colors[key] = value; },
    removeProperty(key) { delete colors[key]; },
  };
  const context = vm.createContext({
    document: { documentElement: {style, toggleAttribute() {}} },
    matchMedia: () => ({addEventListener() {}}),
    localStorage: {getItem: () => "missing-theme"},
  });
  for (const path of ["vendor/themes.js", "themes.js"]) {
    vm.runInContext(readFileSync(join(__dirname, "../internal/server/web", path), "utf8"), context);
  }
  return {colors, context};
}

function luminance(css) {
  const [r,g,b] = css.match(/\d+/g).map(n => n / 255)
    .map(c => c <= .04045 ? c / 12.92 : ((c + .055) / 1.055) ** 2.4);
  return .2126*r + .7152*g + .0722*b;
}

test("catalog previews maintain readable labels and restore the default", () => {
  const {colors, context} = load();
  assert.deepEqual(colors, {});
  const ids = vm.runInContext("Object.keys(qworkPalettes)", context);
  assert.ok(ids.includes("base16/dracula"));
  const fields = {};
  context.document.getElementById = id => fields[id] ??= {};
  const picker = vm.runInContext("qworkThemes.picker()", context);
  for (const id of ["dark", ...ids]) {
    fields["theme-options"].onchange({target: {value: id}});
    for (const [fg, bg] of [
      ["text", "bg"], ["text", "user-bg"], ["muted", "side"], ["muted", "panel"],
      ["accent-text", "accent"], ["secondary", "panel"], ["danger", "panel"],
    ]) {
      const a = luminance(colors["--" + fg]), b = luminance(colors["--" + bg]);
      const ratio = (Math.max(a, b) + .05) / (Math.min(a, b) + .05);
      assert.ok(ratio >= 4.5, [id, fg, bg, ratio].join(" "));
    }
  }
  picker.restore();
  assert.deepEqual(colors, {});
});
