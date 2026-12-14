import assert from "node:assert/strict";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
  logLevel: "silent",
});

try {
  const mod = (await server.ssrLoadModule("/src/messageWindow.ts")) as {
    INITIAL_RENDER_WINDOW: number;
    RENDER_WINDOW_STEP: number;
    computeMessageWindow: <T extends { seq: number }>(
      messages: readonly T[],
      startSeq: number | null,
      isFiltered: boolean,
    ) => { renderedMessages: readonly T[]; hiddenEarlierCount: number; startIndex: number };
    expandWindowStartSeq: <T extends { seq: number }>(
      messages: readonly T[],
      currentStartIndex: number,
      step?: number,
    ) => number | null;
    windowStartSeqForTarget: <T extends { seq: number }>(
      messages: readonly T[],
      targetSeq: number,
      currentStartIndex: number,
      padding?: number,
    ) => number | null;
  };

  const makeMsgs = (start: number, end: number) =>
    Array.from({ length: end - start + 1 }, (_, i) => ({ seq: start + i }));

  // 1. Initial load of 200 messages slices tail 80 (121..200).
  const initial = makeMsgs(1, 200);
  const w0 = mod.computeMessageWindow(initial, null, false);
  assert.equal(w0.renderedMessages.length, mod.INITIAL_RENDER_WINDOW);
  assert.equal(w0.renderedMessages[0]?.seq, 121);
  assert.equal(w0.renderedMessages[w0.renderedMessages.length - 1]?.seq, 200);
  assert.equal(w0.hiddenEarlierCount, 120);
  assert.equal(w0.startIndex, 120);
  console.log("PASS 1: initial tail slice mounts latest 80 messages (#121..#200)");

  // 2. Live messages #201..#203 append while anchored at startSeq=121: zero top eviction + tail seq advances.
  const startSeq = w0.renderedMessages[0]!.seq;
  const extended = makeMsgs(1, 203);
  const w1 = mod.computeMessageWindow(extended, startSeq, false);
  assert.equal(w1.renderedMessages[0]?.seq, 121);
  assert.equal(w1.renderedMessages[w1.renderedMessages.length - 1]?.seq, 203);
  assert.equal(w1.renderedMessages.length, 83);
  assert.equal(w1.hiddenEarlierCount, 120);
  console.log("PASS 2: live appends preserve startSeq=121 without evicting top rows");

  // 3. Expanding backwards steps back RENDER_WINDOW_STEP rows cleanly.
  const expandedSeq = mod.expandWindowStartSeq(extended, w1.startIndex);
  assert.equal(expandedSeq, 41);
  const w2 = mod.computeMessageWindow(extended, expandedSeq, false);
  assert.equal(w2.renderedMessages[0]?.seq, 41);
  assert.equal(w2.hiddenEarlierCount, 40);
  console.log("PASS 3: expandWindowStartSeq expands backward cleanly to #41");

  // 4. Jump to target seq earlier than current window includes padding above target.
  const jumpSeq = mod.windowStartSeqForTarget(extended, 15, w2.startIndex);
  assert.equal(jumpSeq, 5);
  assert.equal(mod.windowStartSeqForTarget(extended, 100, w2.startIndex), null);
  console.log("PASS 4: windowStartSeqForTarget expands only for unrendered earlier targets");

  // 5. If anchored startSeq row is removed/hidden (e.g. gap after #121), falls forward to next existing seq (>=121).
  const gapped = extended.filter((m) => m.seq !== 121);
  const wGap = mod.computeMessageWindow(gapped, 121, false);
  assert.equal(wGap.renderedMessages[0]?.seq, 122);
  console.log("PASS 5: removed anchor seq resolves to next visible seq");

  // 6. Filtered search/decisions views always bypass window slicing.
  const wFiltered = mod.computeMessageWindow(extended, 121, true);
  assert.equal(wFiltered.renderedMessages.length, extended.length);
  assert.equal(wFiltered.hiddenEarlierCount, 0);
  console.log("PASS 6: filtered view renders all matching messages");

  console.log("ALL 6 MESSAGE_WINDOW CASES PASSED");
} finally {
  await server.close();
}
