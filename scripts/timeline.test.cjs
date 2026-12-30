// Run with node --test scripts/timeline.test.cjs
const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const vm = require("node:vm");

const context = vm.createContext({});
vm.runInContext(readFileSync(join(__dirname, "../internal/server/web/followup.js"), "utf8"), context);
const {mainTimeline, timelineLanes, timelineConnector, selectionAssistantMessage, selectionPopupPosition} = context;

function branch(branchID, index, parentID = "") {
  return {branchID, parentID, index, turns: [{index: 0}, {index: 1}, {index: 2}]};
}

test("only rendered questions create rows, retaining raw reply indexes across tools", () => {
  function message(role, text, replyIndex) {
    return {
      classList: {contains: name => role === name},
      dataset: {replyIndex, question: text},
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

test("edit branches align side-by-side with replaced turns and highlight only prior turns", () => {
  function message(role, text, promptIndex, replyIndex) {
    return {
      classList: {contains: name => role === name},
      dataset: {promptIndex, replyIndex, question: text},
    };
  }
  const main = mainTimeline([
    message("user", "q1", "0"), message("assistant", "a1", undefined, "1"),
    message("user", "q2", "2"), message("assistant", "a2", undefined, "3"),
    message("user", "q3", "4"), message("assistant", "a3", undefined, "5"),
  ]);
  assert.deepEqual(Array.from(main, t => t.promptIndex), [0, 2, 4]);

  // Edit Turn 2 (promptIndex 2) aligns at row 1 and highlights only Turn 1 (row 0) in main.
  const edit2 = {branchID: "e2", parentID: "", kind: "edit", index: 2, turns: [{index: 0}, {index: 1}]};
  let lanes = timelineLanes(main, [edit2], edit2, 0);
  assert.equal(lanes[1].start, 1);
  assert.equal(lanes[1].fork, 0);
  assert.equal(lanes[0].highlight, 0);
  assert.equal(lanes[1].highlight, 0);

  // Edit Turn 1 (promptIndex 0) aligns at row 0, connects back to Main row 0 via edit-root, and highlights no turns in main (-1).
  const edit1 = {branchID: "e1", parentID: "", kind: "edit", index: 0, turns: [{index: 0}]};
  lanes = timelineLanes(main, [edit1], edit1, 0);
  assert.equal(lanes[1].start, 0);
  assert.equal(lanes[1].fork, -1);
  assert.equal(lanes[0].highlight, -1);
  assert.equal(lanes[1].highlight, 0);
  const c1 = timelineConnector(lanes[1]);
  assert.equal(c1.kind, "edit-root");
  assert.equal(c1.from, lanes[0]);
  assert.equal(timelineConnector(lanes[0]), null);

  // Nested edit of Turn 0 of edit1 connects back to edit1 via edit-root.
  const edit1Nested = {branchID: "e1b", parentID: "e1", kind: "edit", index: 0, turns: [{index: 0}]};
  lanes = timelineLanes(main, [edit1, edit1Nested], edit1Nested, 0);
  const cNested = timelineConnector(lanes[2]);
  assert.equal(cNested.kind, "edit-root");
  assert.equal(cNested.from, lanes[1]);

  // Edit Turn 0 of a follow-up branch highlights main through the follow-up fork, not the follow-up turn.
  const follow = branch("f1", 1);
  const editFollow0 = {branchID: "ef0", parentID: "f1", kind: "edit", index: 0, turns: [{index: 0}]};
  lanes = timelineLanes(main, [follow, editFollow0], editFollow0, 0);
  assert.equal(lanes[1].start, 1);
  assert.equal(lanes[2].start, 1);
  assert.equal(lanes[2].fork, -1);
  assert.equal(lanes[1].highlight, -1);
  assert.equal(lanes[0].highlight, 0);
  assert.equal(lanes[2].highlight, 0);
  const cFollow0 = timelineConnector(lanes[2]);
  assert.equal(cFollow0.kind, "branch");
  assert.equal(cFollow0.from, lanes[0]);

  // Follow-up inside an edit branch chains cleanly after the edited turn.
  const followEdit = {branchID: "fe", parentID: "e2", kind: "", index: 0, turns: [{index: 0}]};
  lanes = timelineLanes(main, [edit2, followEdit], followEdit, 0);
  assert.equal(lanes[1].start, 1);
  assert.equal(lanes[2].start, 2);
  assert.equal(lanes[0].highlight, 0);
  assert.equal(lanes[1].highlight, 0);
  assert.equal(lanes[2].highlight, 0);
});

test("selectionAssistantMessage resolves only eligible single assistant reply body selections", () => {
  function makeNode(nodeType, opts = {}) {
    const node = {
      nodeType,
      classes: new Set(opts.classes || []),
      childNodes: [],
      parentNode: null,
      parentElement: null,
      previousSibling: null,
      contains(target) {
        let cur = target;
        while (cur) {
          if (cur === node) return true;
          cur = cur.parentNode;
        }
        return false;
      },
      closest(selector) {
        const wanted = selector.split(".").filter(Boolean);
        let cur = nodeType === 1 ? node : node.parentElement;
        while (cur) {
          if (wanted.every(c => cur.classes.has(c))) return cur;
          cur = cur.parentElement;
        }
        return null;
      },
      querySelector(selector) {
        const cls = selector.replace(/^\./, "");
        for (const child of node.childNodes) {
          if (child.nodeType === 1 && child.classes.has(cls)) return child;
        }
        return null;
      },
    };
    return node;
  }
  function append(parent, child) {
    child.previousSibling = parent.childNodes.at(-1) || null;
    child.parentNode = parent;
    child.parentElement = parent.nodeType === 1 ? parent : parent.parentElement;
    parent.childNodes.push(child);
    return child;
  }

  const list = makeNode(1);
  const assistant = append(list, makeNode(1, {classes: ["msg", "assistant"]}));
  const role = append(assistant, makeNode(1, {classes: ["role"]}));
  const roleText = append(role, makeNode(3));
  const body = append(assistant, makeNode(1, {classes: ["body"]}));
  const para = append(body, makeNode(1));
  const bodyText = append(para, makeNode(3));
  const nextUser = append(list, makeNode(1, {classes: ["msg", "user"]}));
  const userText = append(nextUser, makeNode(3));
  const eligible = new Set([assistant]);

  const sel = (range, text = "selected", collapsed = false) => ({
    isCollapsed: collapsed,
    rangeCount: 1,
    toString: () => text,
    getRangeAt: () => range,
  });

  // Normal selection inside assistant body.
  assert.equal(selectionAssistantMessage(sel({startContainer: bodyText, startOffset: 0, endContainer: bodyText, endOffset: 5}), el => eligible.has(el)), assistant);
  // Triple-click at end of assistant body where endContainer lands at offset 0 of next message.
  assert.equal(selectionAssistantMessage(sel({startContainer: bodyText, startOffset: 0, endContainer: userText, endOffset: 0}), el => eligible.has(el)), assistant);
  // Selection spanning into next message is rejected.
  assert.equal(selectionAssistantMessage(sel({startContainer: bodyText, startOffset: 0, endContainer: userText, endOffset: 2}), el => eligible.has(el)), null);
  // Selection only inside the "assistant" role header (including triple-click landing at body offset 0) is rejected.
  assert.equal(selectionAssistantMessage(sel({startContainer: roleText, startOffset: 0, endContainer: roleText, endOffset: 9}), el => eligible.has(el)), null);
  assert.equal(selectionAssistantMessage(sel({startContainer: roleText, startOffset: 0, endContainer: bodyText, endOffset: 0}), el => eligible.has(el)), null);
  // Ineligible (e.g. streaming) assistant reply is rejected.
  assert.equal(selectionAssistantMessage(sel({startContainer: bodyText, startOffset: 0, endContainer: bodyText, endOffset: 5}), () => false), null);
  // Empty / whitespace / collapsed selection is rejected.
  assert.equal(selectionAssistantMessage(sel({startContainer: bodyText, startOffset: 0, endContainer: bodyText, endOffset: 1}, "   "), el => eligible.has(el)), null);
  assert.equal(selectionAssistantMessage(sel({startContainer: bodyText, startOffset: 0, endContainer: bodyText, endOffset: 0}, "a", true), el => eligible.has(el)), null);
});

test("selectionPopupPosition places popup above selection, falls back below, and hides when scrolled out", () => {
  const viewport = {width: 1000, height: 800};
  const bounds = {top: 60, bottom: 720, left: 0, right: 1000};
  const popupSize = {width: 120, height: 32};

  // Standard placement above selection, centered horizontally.
  // Spread into a host-realm object: strict deepEqual rejects the vm realm's prototype.
  assert.deepEqual(
    {...selectionPopupPosition({left: 300, right: 500, top: 200, bottom: 220, width: 200, height: 20}, popupSize, viewport, bounds)},
    {left: 340, top: 160}
  );
  // Near top edge of scroll container: flips below selection.
  assert.deepEqual(
    {...selectionPopupPosition({left: 300, right: 500, top: 70, bottom: 90, width: 200, height: 20}, popupSize, viewport, bounds)},
    {left: 340, top: 98}
  );
  // Clamps horizontally inside viewport.
  assert.deepEqual(
    {...selectionPopupPosition({left: 0, right: 20, top: 200, bottom: 220, width: 20, height: 20}, popupSize, viewport, bounds)},
    {left: 8, top: 160}
  );
  // Completely scrolled outside visible container returns null.
  assert.equal(
    selectionPopupPosition({left: 300, right: 500, top: 10, bottom: 50, width: 200, height: 40}, popupSize, viewport, bounds),
    null
  );
});
