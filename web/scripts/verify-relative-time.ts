import assert from "node:assert/strict";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
  logLevel: "silent",
  optimizeDeps: { noDiscovery: true, include: [] },
});

try {
  const mod = await server.ssrLoadModule("/src/relativeTime.ts");
  const { RelativeTime } = await server.ssrLoadModule("/src/components/RelativeTime.tsx");
  const formatRelativeTime = mod.formatRelativeTime as (iso: string, nowMs?: number) => string;
  const formatFullDateTime = mod.formatFullDateTime as (
    iso: string,
    opts?: { timeZone?: string },
  ) => string;

  assert.equal(formatRelativeTime(""), "");
  assert.equal(formatRelativeTime("not-a-date"), "");
  assert.equal(formatFullDateTime(""), "");
  console.log("PASS 1: empty and invalid timestamps handled cleanly");

  const base = Date.parse("2026-12-20T12:00:00Z");
  const at = (deltaSec: number) => new Date(base - deltaSec * 1000).toISOString();
  const cases: Array<[number, string]> = [
    [-10, "Just now"],
    [0, "Just now"],
    [59, "Just now"],
    [60, "1 min ago"],
    [3599, "59 mins ago"],
    [3600, "1 hour ago"],
    [23 * 3600 + 59 * 60, "23 hours ago"],
    [86400, "1 day ago"],
    [29 * 86400, "29 days ago"],
    [30 * 86400, "1 month ago"],
    [330 * 86400, "11 months ago"],
    [364 * 86400, "11 months ago"],
    [365 * 86400, "1 year ago"],
    [730 * 86400, "2 years ago"],
  ];
  for (const [deltaSec, expected] of cases) {
    assert.equal(
      formatRelativeTime(at(deltaSec), base),
      expected,
      `deltaSec=${deltaSec}`,
    );
  }
  console.log("PASS 2: unit progression and boundaries match minutes/hours/days/months/years");

  const sample = "2026-12-20T09:08:26Z";
  assert.equal(
    formatFullDateTime(sample, { timeZone: "Asia/Tokyo" }),
    "2026-12-20 18:08:26 UTC+09:00 (Asia/Tokyo)",
  );
  assert.equal(
    formatFullDateTime(sample, { timeZone: "UTC" }),
    "2026-12-20 09:08:26 UTC+00:00 (UTC)",
  );
  assert.equal(
    formatFullDateTime(sample, { timeZone: "Asia/Kolkata" }),
    "2026-12-20 14:38:26 UTC+05:30 (Asia/Kolkata)",
  );
  assert.equal(
    formatFullDateTime(sample, { timeZone: "America/New_York" }),
    "2026-12-20 04:08:26 UTC-05:00 (America/New_York)",
  );
  console.log("PASS 3: full date/time/seconds/UTC offset tooltip formats across time zones");

  const ssrHtml = renderToStaticMarkup(
    React.createElement(RelativeTime, { iso: sample, prefix: "Sent" }),
  );
  assert.ok(ssrHtml.includes('tabindex="0"'));
  assert.ok(ssrHtml.includes('role="button"'));
  assert.ok(ssrHtml.includes('aria-pressed="false"'));
  assert.ok(ssrHtml.includes('aria-label="Sent '));
  assert.ok(ssrHtml.includes('class="relative-time"'));
  console.log("PASS 4: RelativeTime SSR exposes focusable toggle semantics and full aria-label");

  console.log("All 4 relative time verification cases passed.");
} finally {
  await server.close();
}
