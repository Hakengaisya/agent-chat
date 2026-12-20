import assert from "node:assert/strict";
import { createServer } from "vite";
import type { ListenerLabel } from "../src/listener.ts";
import type { Member, WSEvent } from "../src/types/domain.ts";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
  logLevel: "silent",
  optimizeDeps: { noDiscovery: true, include: [] },
});

try {
  const listenerMod = await server.ssrLoadModule("/src/listener.ts");
  const domainMod = await server.ssrLoadModule("/src/types/domain.ts");
  const listenerLabel = listenerMod.listenerLabel as (m: Partial<Member>) => ListenerLabel | undefined;
  const deliveryGap = listenerMod.deliveryGap as (
    m: Pick<Member, "is_human" | "removed" | "last_read_seq" | "last_delivered_seq">,
  ) => string | undefined;
  const parseWSEvent = domainMod.parseWSEvent as (raw: unknown) => WSEvent | null;

  assert.equal(listenerLabel({ is_human: true, status: "online", listener_active: false }), undefined);
  assert.equal(listenerLabel({ removed: true, status: "online", listener_active: false }), undefined);
  assert.equal(listenerLabel({ status: "offline", listener_active: false }), undefined);
  assert.equal(listenerLabel({ muted: true, status: "online", listener_active: true }), undefined);
  assert.equal(listenerLabel({ status: "listening" }), undefined);
  console.log("PASS: hidden listener labels for human, removed, offline, muted, or unobserved seats");

  assert.deepEqual(
    listenerLabel({ status: "listening", listener_active: true, listener_started: true }),
    {
      label: "Listening",
      detail: "A message wait is open. Check the client for notification delivery and the conversation for a response.",
      tone: "active",
    },
  );
  assert.deepEqual(
    listenerLabel({ status: "working", listener_active: false, listener_started: false }),
    {
      label: "In a turn",
      detail: "The seat reports an active turn. There is no open message wait.",
      tone: "turn",
    },
  );
  assert.equal(
    listenerLabel({ status: "thinking", listener_active: false, listener_started: true })?.label,
    "In a turn",
  );
  assert.equal(
    listenerLabel({ status: "online", auto_wake: true, listener_active: false, listener_started: false })?.label,
    "Auto-wake on",
  );
  assert.equal(
    listenerLabel({ status: "online", auto_wake: true, listener_active: false, listener_started: false })?.tone,
    "wake",
  );
  assert.equal(
    listenerLabel({ status: "listening", listener_active: false, listener_started: true })?.label,
    "Wait ended",
  );
  assert.equal(
    listenerLabel({ status: "listening", listener_active: false, listener_started: false })?.label,
    "No listener",
  );
  assert.equal(
    listenerLabel({ status: "idle", listener_active: false, listener_started: false })?.tone,
    "gap",
  );
  console.log("PASS: listenerLabel covers Listening, In a turn, Auto-wake on, Wait ended, and No listener");

  const validEvent = parseWSEvent({
    seq: 42,
    type: "member.listener",
    room_slug: "general",
    ts: "2026-12-20T10:00:00Z",
    payload: {
      member_id: "mem_123",
      listener_active: false,
      listener_started: true,
    },
  });
  assert.deepEqual(validEvent, {
    seq: 42,
    type: "member.listener",
    room_slug: "general",
    ts: "2026-12-20T10:00:00Z",
    payload: {
      member_id: "mem_123",
      listener_active: false,
      listener_started: true,
    },
  });

  const malformed = [
    { type: "member.listener", room_slug: "general", ts: "2026-12-20T10:00:00Z", payload: null },
    {
      type: "member.listener",
      room_slug: "general",
      ts: "2026-12-20T10:00:00Z",
      payload: { member_id: 1, listener_active: false, listener_started: true },
    },
    {
      type: "member.listener",
      room_slug: "general",
      ts: "2026-12-20T10:00:00Z",
      payload: { member_id: "mem_123", listener_active: "yes", listener_started: true },
    },
    {
      type: "member.listener",
      room_slug: "general",
      ts: "2026-12-20T10:00:00Z",
      payload: { member_id: "mem_123", listener_active: false },
    },
  ];
  for (const raw of malformed) {
    assert.equal(parseWSEvent(raw), null);
  }
  console.log("PASS: parseWSEvent accepts valid member.listener events and rejects malformed payloads");

  const baseMember = { is_human: false, removed: false, last_read_seq: 43, last_delivered_seq: 47 };
  assert.match(deliveryGap(baseMember) ?? "", /Read through #43\. Delivery reached #47\./);
  assert.equal(deliveryGap({ ...baseMember, last_delivered_seq: undefined }), undefined);
  assert.equal(deliveryGap({ ...baseMember, last_delivered_seq: 43 }), undefined);
  assert.equal(deliveryGap({ ...baseMember, last_read_seq: 48 }), undefined);
  assert.equal(deliveryGap({ ...baseMember, last_read_seq: -1 }), undefined);
  assert.equal(deliveryGap({ ...baseMember, removed: true }), undefined);
  assert.equal(deliveryGap({ ...baseMember, is_human: true }), undefined);
  console.log("PASS: deliveryGap flags only live non-human seats where delivery leads read cursor");

  console.log("All 4 listener verification cases passed.");
} finally {
  await server.close();
}
