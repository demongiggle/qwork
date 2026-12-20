// Run with node --test scripts/timeline.test.cjs
const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const vm = require("node:vm");

const context = vm.createContext({});
vm.runInContext(readFileSync(join(__dirname, "../internal/server/web/followup.js"), "utf8"), context);
const {mainTimeline, timelineLanes} = context;

function branch(branchID, index, parentID = "") {
  return {branchID, parentID, index, turns: [{index: 0}, {index: 1}, {index: 2}]};
}

test("only rendered questions create rows, retaining raw reply indexes across tools", () => {
  function message(role, text, replyIndex) {
    return {
      classList: {contains: name => role === name},
      querySelector: () => ({textContent: text}),
      dataset: {replyIndex},
    };
  }
  const first = message("user", "Long ".repeat(200));
  const main = mainTimeline([first, message("assistant"), message("tool"),
    message("assistant", "answer", "7"), message("user", "unfinished")]);
  assert.equal(main.length, 2);
  assert.equal(main[0].element, first);
  assert.equal(main[0].index, 7);
  assert.equal(main[0].interrupted, false);
  assert.equal(main[1].interrupted, true);
  assert.equal(timelineLanes(main, [branch("a", 7)], null)[1].start, 1);
});

test("early and repeated forks preserve the entire main lane", () => {
  const main = [2, 5, 8, 10, 13].map(index => ({index}));
  const lanes = timelineLanes(main, [branch("a", 2), branch("b", 8), branch("c", 2)], null);
  assert.equal(lanes[0].turns, main);
  assert.equal(main.length, 5);
  assert.equal(lanes[0].highlight, 4);
  assert.deepEqual(Array.from(lanes, lane => lane.start), [0, 3, 1, 1]);
  assert.deepEqual(Array.from(lanes, lane => lane.column), [0, 1, 2, 3]);
});

test("out-of-order nested lanes highlight only ancestors through their forks", () => {
  const parent = branch("parent", 4);
  const child = branch("child", 1, "parent");
  const sibling = branch("sibling", 4);
  const lanes = timelineLanes([{index: 1}, {index: 4}, {index: 6}], [child, parent, sibling], child);
  assert.deepEqual(Array.from(lanes, lane => lane.start), [0, 2, 4, 2]);
  assert.deepEqual(Array.from(lanes, lane => lane.highlight), [1, 1, 2, undefined]);
  assert.equal(lanes[2].parent, lanes[1]);
});

test("the selected prompt ends the highlighted path, including the first prompt", () => {
  const main = [{index: 1}, {index: 3}, {index: 5}];
  const tab = branch("a", 3);
  for (const position of [0, 1]) {
    const lanes = timelineLanes(main, [tab], tab, position);
    assert.equal(lanes[0].highlight, 1);
    assert.equal(lanes[1].highlight, position);
    assert.equal(timelineLanes(main, [tab], null, position)[0].highlight, position);
  }
});
