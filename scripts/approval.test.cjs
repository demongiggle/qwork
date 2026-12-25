const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const vm = require("node:vm");

test("one-time review uses the server proposal and sends only the decision", async () => {
  const source = readFileSync(join(__dirname, "../internal/server/web/app.js"), "utf8");
  const element = tag => ({
    tag, children: [],
    append(...items) { this.children.push(...items); },
    appendChild(item) { this.append(item); },
    remove() { this.removed = true; },
  });
  const requests = [];
  const context = vm.createContext({
    document: {createElement: element},
    fetch: async (path, options) => {
      requests.push([path, JSON.parse(options.body)]);
      return {ok: true};
    },
  });
  vm.runInContext(source.slice(source.indexOf("function attachToolApproval("),
    source.indexOf("function finishToolCard(")), context);
  const clone = Object.assign(element("div"), {_toolId: "git", _toolName: "git_clone"});
  const repo = "https://example.org/team/project.git";
  assert.ok(context.attachToolApproval(clone, "chat", {
    id: "git", name: "git_clone", access: "Clone the latest commit", nonce: "clone",
    expires: new Date(Date.now() + 90000).toISOString(),
    arguments: JSON.stringify({url: repo, destination: "local-project"}),
  }));
  const fields = clone._approval.children.find(el => el.tag === "pre");
  assert.equal(fields.textContent, `url = "${repo}"\ndestination = "local-project"`);
  const cur = Object.assign(element("div"), {_toolId: "a", _toolName: "upload_file"});
  const request = {
    id: "a", name: "upload_file", access: "POST this file", nonce: "single",
    expires: new Date(Date.now() + 90000).toISOString(),
    arguments: JSON.stringify({file: "report.pdf", url: "https://example.org/reports"}),
  };
  assert.equal(context.attachToolApproval(cur, "chat", {...request, name: "generate_image"}), false);
  assert.equal(context.attachToolApproval(cur, "chat", request), true);
  const card = cur._approval;
  const details = card.children.map(el => el.textContent).join(" ");
  for (const text of ["POST", "report.pdf", "https://example.org/reports", "Expires"]) {
    assert.ok(details.includes(text));
  }
  const buttons = card.children.filter(el => el.tag === "button");
  assert.deepEqual(buttons.map(b => b.textContent), ["Deny", "Allow once"]);
  await buttons[1].onclick({isTrusted: false});
  assert.equal(requests.length, 0);
  await buttons[1].onclick({isTrusted: true});
  await buttons[1].onclick({isTrusted: true});
  assert.deepEqual(requests, [["/api/sessions/chat/tool-approval", {nonce: "single", allow: true}]]);
  assert.ok(card.removed);
});
