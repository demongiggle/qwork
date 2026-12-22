const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const vm = require("node:vm");

test("restart banner tracks installed releases across failed polls and restart", async () => {
  const source = readFileSync(join(__dirname, "../internal/server/web/app.js"), "utf8");
  const elements = {};
  const element = id => elements[id] ||= {};
  let poll, focus, delay;
  const context = vm.createContext({
    document: {getElementById: element},
    window: {addEventListener(name, fn) { if (name === "focus") focus = fn; }},
    AbortSignal, clearTimeout() {},
    setTimeout(fn, ms) { poll = fn; delay = ms; },
  });
  vm.runInContext(source.slice(source.indexOf("function setupUpdates(")), context);
  const state = {current: "v1.0.0", pending_restart: "v1.1.0", automatic: true};
  let offline = false;
  context.setupUpdates(async (path, options) => {
    if (offline) throw Error("offline");
    if (path === "/api/update/automatic") Object.assign(state, JSON.parse(options.body));
    return {json: async () => ({...state})};
  }, () => {});
  await new Promise(resolve => setImmediate(resolve));
  const banner = element("restart-notice");
  assert.equal(delay, 30000);
  assert.equal(banner.hidden, false);
  assert.match(banner.textContent, /v1\.1\.0/);
  const toggle = element("settings-automatic");
  toggle.checked = false;
  await toggle.onchange();
  assert.equal(state.automatic, false);
  assert.equal(banner.hidden, false);
  offline = true;
  await poll();
  assert.equal(banner.hidden, false);
  offline = false;
  state.pending_restart = "v1.2.0";
  await focus();
  assert.match(banner.textContent, /v1\.2\.0/);
  state.current = state.pending_restart;
  state.pending_restart = "";
  await poll();
  assert.equal(banner.hidden, true);
  assert.equal(element("settings-version").textContent, "v1.2.0");
});
