const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {webcrypto} = require("node:crypto");
const {join} = require("node:path");
const vm = require("node:vm");

function client({offline = false} = {}) {
  const batches = [];
  const ctx = vm.createContext({
    crypto: webcrypto, TextEncoder, AbortSignal,
    async fetch(url, options) {
      if (options.body) batches.push(JSON.parse(options.body));
      if (offline) { offline = false; throw Error("offline"); }
      return {ok: true, json: async () => ({})};
    },
    window: new EventTarget(), CustomEvent: class extends Event {},
  });
  vm.runInContext(readFileSync(join(__dirname, "../internal/server/web/activity.js"), "utf8"), ctx);
  const event = ctx.qworkActivity;
  const view = {querySelector: () => null};
  const updated = () => new Promise(resolve => ctx.window.addEventListener("qwork:progress", resolve, {once:true}));
  function reply(run, extra) {
    const done = updated();
    event("reply", {run, id:"chat-id", index:2, view, ...extra});
    return done;
  }
  function tool(run, name, args, ok = true) {
    event("tool_start", {run, tool: {name, args:JSON.stringify(args)}});
    event("tool_end", {run, tool: {name, ok}});
  }
  return {event, tool, reply, batches, updated};
}

test("only successful, completed turns score and file details stay local", {timeout:3000}, async () => {
  const {tool, reply, batches} = client();
  const cancelled = {}, active = {};
  tool(cancelled, "generate_docx", {filename:"private.docx"});
  tool(active, "save_tool", {name:"failed.py"}, false);
  tool(active, "pip_install", {});
  tool(active, "shell", {});
  tool(active, "generate_image", {});
  tool(active, "generate_svg", {filename:"plot.svg"});
  tool(active, "create_artifact", {path:"report.PDF"});
  await reply(active, {files:[
    {file:{name:"private.xlsx", size:50, lastModified:12}, origin:{drop:true}},
    {file:{name:"area.png"}, origin:{ask:"private.pdf"}}
  ]});
  assert.equal(batches.length, 1);
  assert.deepEqual(batches[0].map(e => e.action),
    ["chat","upload","drop","ask_pdf","generate_svg","save","publish_pdf","visualize","report"]);
  for (const e of batches[0]) {
    assert.deepEqual(Object.keys(e), ["action","key"]);
    assert.match(e.key, /^[0-9a-f]{32}$/);
  }
});

test("a failed update does not block the next one, replay keys are stable", {timeout:3000}, async () => {
  const {event, reply, batches, updated} = client({offline:true});
  event("preview", {name:"report.pdf",key:"/file"});
  event("preview", {name:"report.pdf",key:"/file"});
  await updated();
  event("model", {before:{model:"x"},after:{model:"x"}});
  await reply({}, {tab:{branchID:"leaf", parentID:"child"}, tabs:[{branchID:"child",parentID:"root"}]});
  await reply({});
  assert.deepEqual(batches[0], batches[1]);
  assert.equal(batches[2][0].action, "deep");
  assert.equal(batches[3][0].action, "chat");
});

test("Donate starts hidden and opens only the two README sponsor links in new tabs", () => {
  const read = path => readFileSync(join(__dirname, "..", path), "utf8");
  const readme = read("README.md");
  const html = read("internal/server/web/index.html");
  const section = html.match(/<section id="settings-donate"[^>]* hidden>[\s\S]*?<\/section>/);
  assert.ok(section);
  const links = [...section[0].matchAll(/<a href="([^"]+)"[^>]*>/g)];
  assert.equal(links.length, 2);
  assert.deepEqual(links.map(([,href]) => new URL(href).hostname), ["ko-fi.com", "portaly.cc"]);
  for (const [tag, href] of links) {
    assert.ok(href.startsWith("https://") && readme.includes("](" + href + ")"));
    assert.match(tag, /target="_blank"/);
    assert.match(tag, /rel="noopener noreferrer"/);
  }
});
