import assert from "node:assert/strict";
import { createServer } from "vite";
import type { Member, Message, ReplyMode, Room } from "../src/types/domain.ts";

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
  const replyGuidance = mod.replyGuidance as (
    room: Pick<Room, "slug" | "paused" | "reply_mode">,
    reply: Pick<Message, "room_slug" | "member_id" | "recalled_at"> | null,
    members: readonly Pick<Member, "member_id" | "display_name" | "is_human" | "removed" | "client_type">[],
  ) => string;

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

  const baseRoom = { slug: "dev", paused: false };
  assert.match(replyGuidance(baseRoom, null, []), /Without mentions: duty member.*all agents in the channel/);
  assert.match(
    replyGuidance({ ...baseRoom, reply_mode: "" }, null, []),
    /Without mentions: duty member.*all agents in the channel/,
  );
  assert.match(
    replyGuidance({ ...baseRoom, reply_mode: "duty" }, null, []),
    /Without mentions: duty member.*all agents in the channel/,
  );
  assert.match(
    replyGuidance({ ...baseRoom, reply_mode: "everyone" }, null, []),
    /Without mentions: all agents in the channel\./,
  );
  assert.match(
    replyGuidance({ ...baseRoom, reply_mode: "mentions" }, null, []),
    /Without mentions: no agent is notified.*still read/,
  );
  assert.match(
    replyGuidance({ ...baseRoom, paused: true, reply_mode: "everyone" }, null, []),
    /Agent replies are paused.*still read/,
  );
  console.log("PASS: replyGuidance explains duty, everyone, mentions, and paused rules");

  const mentionsRoom = { slug: "dev", paused: false, reply_mode: "mentions" as const };
  const reply = { room_slug: mentionsRoom.slug, member_id: "worker" };
  const member = {
    member_id: "worker",
    display_name: "Builder",
    is_human: false,
    removed: false,
    client_type: "cli",
  };
  assert.match(replyGuidance(mentionsRoom, reply, [member]), /Without mentions: Builder only\./);
  assert.match(replyGuidance({ ...mentionsRoom, paused: true }, reply, [member]), /paused/);
  for (const override of [
    { is_human: true },
    { removed: true },
    { client_type: "system" },
    { member_id: "different" },
  ]) {
    assert.match(replyGuidance(mentionsRoom, reply, [{ ...member, ...override }]), /no agent/);
  }
  assert.match(
    replyGuidance(mentionsRoom, { ...reply, recalled_at: "2026-12-20T00:00:00Z" }, [member]),
    /no agent/,
  );
  assert.match(replyGuidance({ ...mentionsRoom, slug: "elsewhere" }, reply, [member]), /no agent/);
  console.log("PASS: only a live same-room agent reply overrides default routing");

  console.log("All 5 reply mode verification cases passed.");
} finally {
  await server.close();
}
