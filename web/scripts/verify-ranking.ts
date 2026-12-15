import assert from "node:assert/strict";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

const server = await createServer({
  root: process.cwd(),
  logLevel: "silent",
  optimizeDeps: { noDiscovery: true, include: [] },
  server: { middlewareMode: true },
  appType: "custom",
});

try {
  const { moveRankItem, isCompleteRanking } = await server.ssrLoadModule("/src/ranking.ts");
  const { RankOptions, RankSummary } = await server.ssrLoadModule("/src/components/RankOptions.tsx");

  assert.deepEqual(moveRankItem(["a", "b", "c"], 1, 0), ["b", "a", "c"]);
  assert.deepEqual(moveRankItem(["a", "b", "c"], 0, 2), ["b", "c", "a"]);
  assert.deepEqual(moveRankItem(["a", "b", "c"], 0, -1), ["a", "b", "c"]);
  assert.deepEqual(moveRankItem(["a", "b", "c"], 2, 3), ["a", "b", "c"]);
  console.log("PASS 1: moveRankItem reorders cleanly and ignores out-of-bounds moves");

  assert.equal(isCompleteRanking(["b", "a", "c"], ["a", "b", "c"]), true);
  assert.equal(isCompleteRanking(["a", "b"], ["a", "b", "c"]), false);
  assert.equal(isCompleteRanking(["a", "a", "c"], ["a", "b", "c"]), false);
  assert.equal(isCompleteRanking(["a", "x", "c"], ["a", "b", "c"]), false);
  assert.equal(isCompleteRanking(["a"], ["a"]), false);
  console.log("PASS 2: isCompleteRanking validates exact permutations");

  const item = {
    id: "q1",
    kind: "ranking",
    prompt: "Order priorities",
    multi_select: false,
    allow_custom: false,
    options: [
      { id: "a", label: "Build", description: "Compile binary" },
      { id: "b", label: "Review" },
      { id: "c", label: "Ship" },
    ],
  };
  const openHtml = renderToStaticMarkup(
    React.createElement(RankOptions, {
      item,
      order: ["b", "a", "c"],
      disabled: false,
      onChange: () => {},
    }),
  );
  assert.ok(openHtml.includes('aria-label="Order priorities"'));
  assert.ok(openHtml.includes('aria-label="Move Review up"'));
  assert.ok(openHtml.includes('aria-disabled="true"'));
  assert.ok(openHtml.indexOf("Review") < openHtml.indexOf("Build"));
  console.log("PASS 3: RankOptions SSR renders accessible order and controls");

  const summaryHtml = renderToStaticMarkup(
    React.createElement(RankSummary, {
      item,
      answers: [
        {
          respondent: "Owner",
          answered_at: "2026-12-16T00:00:00Z",
          answers: [
            {
              question_id: "q1",
              selected_option_ids: ["c", "a", "b"],
              selected_labels: ["Ship", "Build", "Review"],
            },
          ],
        },
      ],
    }),
  );
  assert.ok(summaryHtml.includes("<ol>"));
  assert.ok(summaryHtml.indexOf("Ship") < summaryHtml.indexOf("Build"));
  assert.ok(summaryHtml.indexOf("Build") < summaryHtml.indexOf("Review"));
  console.log("PASS 4: RankSummary SSR renders ordered list matching submission");
  console.log("ALL 4 RANKING CASES PASSED");
} finally {
  await server.close();
}
