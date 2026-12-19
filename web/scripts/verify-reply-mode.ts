import assert from "node:assert/strict";
import { createServer } from "vite";
import type { ReplyMode, Room } from "../src/types/domain.ts";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
  logLevel: "silent",
  optimizeDeps: { noDiscovery: true, include: [] },
});

try {
  const mod = await server.ssrLoadModule("/src/replyMode.ts");
  const replyModes = mod.replyModes as readonly ReplyMode[];
  const replyModeText = mod.replyModeText as Record<ReplyMode, { label: string; hint: string }>;
  const replyMode = mod.replyMode as (room: Pick<Room, "reply_mode">) => ReplyMode;
  const composerHint = mod.composerHint as (room: Pick<Room, "reply_mode">) => string;

  assert.equal(replyMode({}), "duty");
  assert.equal(replyMode({ reply_mode: "" }), "duty");
  assert.equal(replyMode({ reply_mode: "mentions" }), "mentions");
  assert.equal(replyMode({ reply_mode: "everyone" }), "everyone");
  console.log("PASS: missing or empty reply mode defaults to duty");

  assert.deepEqual(replyModes, ["duty", "mentions", "everyone"]);
  assert.deepEqual(
    replyModes.map((mode) => replyModeText[mode].label),
    ["Duty member", "Mentions only", "Everyone"],
  );
  // Until duty members can be assigned, the default must not promise a single recipient.
  assert.match(replyModeText.duty.hint, /user groups/);
  assert.match(replyModeText.duty.hint, /every AI is woken/);
  assert.match(replyModeText.mentions.hint, /Wakes nobody/);
  console.log("PASS: reply mode options list default first and explain each routing");

  const warning = composerHint({ reply_mode: "mentions" });
  assert.match(warning, /Without an @mention nobody is woken/);
  assert.match(warning, /reply reaches its author/);
  for (const room of [{}, { reply_mode: "" as const }, { reply_mode: "duty" as const }, { reply_mode: "everyone" as const }]) {
    assert.equal(composerHint(room), "@ to mention");
  }
  console.log("PASS: only mentions-only channels warn that unaddressed messages wake nobody");

  console.log("All 3 reply mode verification cases passed.");
} finally {
  await server.close();
}
