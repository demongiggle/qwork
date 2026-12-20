const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const {gunzipSync} = require("node:zlib");
const vm = require("node:vm");

const web = join(__dirname, "../internal/server/web");
const node = {querySelector: () => node, addEventListener() {}};
const context = vm.createContext({
  addEventListener() {}, HTMLElement: class {}, customElements: {define() {}},
  ResizeObserver: class { observe() {} }, document: {getElementById: () => node},
});
context.window = context;
vm.runInContext(readFileSync(join(web, "vendor/markdown-it-15.0.3.min.js"), "utf8"), context);
vm.runInContext(gunzipSync(readFileSync(join(web, "vendor/katex-0.19.1.min.js.gz"))).toString(), context);
vm.runInContext(readFileSync(join(web, "rich.js"), "utf8"), context);

function render(text, streaming = false) {
  const body = {classList: {add() {}}, querySelectorAll: () => []};
  context.renderAssistant(body, text, {streaming});
  return body.innerHTML;
}

test("display math preserves underbraces and Chinese text", () => {
  const input = String.raw`$$rG = \underbrace{G + G + G + \cdots + G}_{r\ \text{次}}$$`;
  for (const streaming of [true, false]) {
    const html = render(input, streaming);
    assert.match(html, /katex-display/);
    assert.match(html, /underbrace/);
    assert.match(html, /次/);
  }
});

test("inline and multiline math survive Markdown parsing", () => {
  const html = render("Try $x_1$ and \\(y^2\\).\n\n\\[\n\\frac{a}{b}\n\\]");
  assert.equal(html.match(/class="katex"/g).length, 3);
  assert.equal(html.match(/katex-display/g).length, 1);
});

test("prices, code, escaped dollars and malformed math remain text", () => {
  const html = render("$5 and $10.\n\n`$x$` and \\$y$\n\n```tex\n$$x$$\n```\n\n$$\\unknown{<img>}$$");
  assert.doesNotMatch(html, /katex|<img/);
  assert.match(html, /&lt;img&gt;/);
  assert.match(html, /\$5 and \$10/);
});

test("Tree map previews format Markdown and math without interactive content", () => {
  const preview = context.renderTopicPreview;
  const html = preview("# **Check** $x^2$\n\n[link](doc.txt) ![alt](image.png)");
  assert.match(html, /<strong>Check<\/strong>/);
  assert.match(html, /class="katex"/);
  assert.match(html, /link alt/);
  assert.doesNotMatch(html, /<a |<img|<iframe/);
  assert.match(preview("$$a+b$$"), /katex-display/);
  assert.equal(preview("```widget\n<script>alert(1)</script>\n```"), "<code>&lt;script&gt;alert(1)&lt;/script&gt;</code>");
});

test("sent prompts preserve their source and show formatted text with inert code", () => {
  context.document.createElement = () => ({});
  const element = {dataset: {}, append(child) { this.body = child; }};
  const source = "**Test** $x^2$\n\n```widget\n<script>alert(1)</script>\n```";
  context.renderPrompt(element, source, "you");
  assert.equal(element.dataset.question, source);
  assert.match(element.body.innerHTML, /<strong>Test<\/strong>/);
  assert.match(element.body.innerHTML, /class="katex"/);
  assert.match(element.body.innerHTML, /&lt;script&gt;/);
  assert.doesNotMatch(element.body.innerHTML, /<iframe|<script|data-chat-embed/);
});
