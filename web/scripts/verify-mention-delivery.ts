import assert from "node:assert/strict";
import { createServer } from "vite";
import type { Member, Message } from "../src/types/domain.ts";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
  logLevel: "silent",
  optimizeDeps: { noDiscovery: true, include: [] },
});

try {
  const mod = await server.ssrLoadModule("/src/mentionDelivery.ts");
  const deliveryLine = mod.deliveryLine as (
    msg: Message,
    seats: ReadonlyMap<string, Member>,
  ) => string | undefined;

  const mkSeat = (overrides: Partial<Member> & Pick<Member, "member_id" | "display_name">): Member => ({
    room_slug: "general",
    agent_id: overrides.member_id,
    is_human: false,
    role: "agent",
    client_type: "codex",
    status: "online",
    muted: false,
    auto_wake: false,
    removed: false,
    last_read_seq: 0,
    last_delivered_seq: 0,
    joined_at: "2026-12-19T00:00:00Z",
    last_seen_at: "2026-12-19T00:00:00Z",
    ...overrides,
  });

  const seats = new Map<string, Member>([
    ["m_muted", mkSeat({ member_id: "m_muted", display_name: "MutedBot", status: "offline", muted: true })],
    ["m_off", mkSeat({ member_id: "m_off", display_name: "OfflineBot", status: "offline" })],
    ["m_wait", mkSeat({ member_id: "m_wait", display_name: "LiveBot", status: "online" })],
    ["m_deliv", mkSeat({ member_id: "m_deliv", display_name: "DelivBot", status: "listening", last_delivered_seq: 10 })],
    ["m_read", mkSeat({ member_id: "m_read", display_name: "ReadBot", status: "online", last_read_seq: 10, last_delivered_seq: 10 })],
    ["m_human", mkSeat({ member_id: "m_human", display_name: "Owner", is_human: true })],
    ["m_other_room", mkSeat({ member_id: "m_other_room", display_name: "OtherRoom", room_slug: "other" })],
    ["m_e1", mkSeat({ member_id: "m_e1", display_name: "Extra1", status: "offline" })],
    ["m_e2", mkSeat({ member_id: "m_e2", display_name: "Extra2", status: "offline" })],
    ["m_e3", mkSeat({ member_id: "m_e3", display_name: "Extra3", status: "offline" })],
  ]);

  const baseMsg: Message = {
    seq: 10,
    room_slug: "general",
    member_id: "sender",
    author_name: "Owner",
    author_is_human: true,
    kind: "chat",
    content: "hi",
    mentions: ["m_read", "m_deliv", "m_wait", "m_off", "m_muted", "m_human", "m_other_room", "all"],
    is_decision: false,
    created_at: "2026-12-19T00:00:00Z",
  };

  assert.equal(
    deliveryLine(baseMsg, seats),
    "Offline, muted · MutedBot  /  Offline, delivery unconfirmed · OfflineBot  /  Unconfirmed · LiveBot  /  Delivered, unread · DelivBot  /  Read · ReadBot",
  );
  console.log("PASS: deliveryLine sorts muted/offline/unconfirmed/delivered/read and ignores humans/other rooms");

  assert.equal(
    deliveryLine({ ...baseMsg, mentions: ["m_off", "m_e1", "m_e2", "m_e3", "m_off"] }, seats),
    "Offline, delivery unconfirmed · OfflineBot, Extra1, Extra2 +1",
  );
  console.log("PASS: deliveryLine deduplicates mentions and truncates past 3 names");

  for (const skip of [
    { ...baseMsg, recalled_at: "2026-12-19T00:01:00Z" },
    { ...baseMsg, kind: "pass" as const },
    { ...baseMsg, kind: "system" as const },
    { ...baseMsg, question_id: "qst_1" },
    { ...baseMsg, timeline_hidden: true },
    { ...baseMsg, mentions: [] },
    { ...baseMsg, mentions: ["sender"] },
  ]) {
    assert.equal(deliveryLine(skip, seats), undefined);
  }
  console.log("PASS: deliveryLine omits recalled, pass, system, question, hidden, empty, and self-mentions");

  console.log("All 3 mention delivery verification cases passed.");
} finally {
  await server.close();
}
