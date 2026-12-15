import assert from "node:assert/strict";
import { createServer } from "vite";

const server = await createServer({
  root: process.cwd(),
  logLevel: "silent",
  optimizeDeps: { noDiscovery: true, include: [] },
  server: { middlewareMode: true },
  appType: "custom",
});

try {
  const { parseUpdateInfo, canInstallUpdate, observeUpdate, formatBytes } =
    await server.ssrLoadModule("/src/updateState.ts");

  const curID = "a".repeat(64);
  const newID = "b".repeat(64);
  const base = {
    supported: true,
    available: true,
    reason: "",
    state: "idle",
    checked_at: "2026-12-16T00:00:00Z",
    current: { version: "0.2.0", build_id: curID, commit: "1234567" },
    latest: {
      version: "0.3.0",
      build_id: newID,
      commit: "abcdef0",
      size: 7500000,
      notes: "Updates",
    },
    progress: null,
    error: "",
    last_result: null,
  };

  const parsed = parseUpdateInfo(base);
  assert.equal(canInstallUpdate(parsed), true);
  console.log("PASS 1: parseUpdateInfo accepts valid payload and canInstallUpdate returns true");

  assert.throws(() => parseUpdateInfo({ ...base, latest: { ...base.latest, build_id: "short" } }));
  assert.throws(() => parseUpdateInfo({ ...base, supported: true, current: { version: "0.2.0", build_id: "" } }));
  assert.throws(() => parseUpdateInfo({ ...base, state: "bogus" }));
  assert.equal(canInstallUpdate(parseUpdateInfo({ ...base, supported: false, available: false })), false);
  assert.equal(canInstallUpdate(parseUpdateInfo({ ...base, latest: { ...base.latest, build_id: curID } })), false);
  console.log("PASS 2: parseUpdateInfo rejects malformed payloads and canInstallUpdate gates properly");

  assert.equal(observeUpdate(parsed), "idle");
  assert.equal(observeUpdate(parseUpdateInfo({ ...base, state: "downloading" }), newID, Date.now()), "downloading");
  assert.equal(
    observeUpdate(parseUpdateInfo({ ...base, current: { version: "0.3.0", build_id: newID }, available: false }), newID, 1000),
    "updated",
  );
  assert.equal(
    observeUpdate(
      parseUpdateInfo({
        ...base,
        last_result: {
          status: "rolled_back",
          from: curID,
          to: newID,
          error: "healthz timeout",
          finished_at: "2026-12-16T00:05:00Z",
        },
      }),
      newID,
      Date.parse("2026-12-16T00:04:00Z"),
    ),
    "rolled_back",
  );
  assert.equal(
    observeUpdate(
      parseUpdateInfo({
        ...base,
        last_result: {
          status: "failed",
          from: curID,
          to: newID,
          error: "old attempt",
          finished_at: "2026-12-15T00:00:00Z",
        },
      }),
      newID,
      Date.parse("2026-12-16T00:04:00Z"),
    ),
    "reconnecting",
  );
  assert.equal(formatBytes(7 * 1024 * 1024), "7.00 MB");
  console.log("PASS 3: observeUpdate handles active, updated, rolled_back, and stale results");
  console.log("ALL 3 UPDATE STATE CASES PASSED");
} finally {
  await server.close();
}
