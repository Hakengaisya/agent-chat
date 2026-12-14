import assert from "node:assert/strict";
import { createServer } from "vite";

interface FakeTimerEntry {
  fn: () => void;
}

class FakeWebSocket {
  static instances: FakeWebSocket[] = [];
  readonly url: string;
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: unknown }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  closed = false;

  constructor(url: string) {
    this.url = url;
    FakeWebSocket.instances.push(this);
  }

  emitOpen(): void {
    this.onopen?.();
  }

  emitJSON(payload: unknown): void {
    this.onmessage?.({ data: JSON.stringify(payload) });
  }

  emitClose(): void {
    this.closed = true;
    this.onclose?.();
  }

  close(): void {
    this.closed = true;
  }
}

const pendingTimers: FakeTimerEntry[] = [];
const storage = new Map<string, string>();

Object.defineProperty(globalThis, "window", {
  configurable: true,
  value: {
    location: { protocol: "http:", host: "127.0.0.1:47291" },
    localStorage: {
      getItem: (k: string) => storage.get(k) ?? null,
      setItem: (k: string, v: string) => storage.set(k, v),
      removeItem: (k: string) => storage.delete(k),
    },
    setTimeout: (fn: () => void) => {
      pendingTimers.push({ fn });
      return pendingTimers.length;
    },
    clearTimeout: (id: number) => {
      const idx = id - 1;
      if (idx >= 0 && idx < pendingTimers.length) {
        pendingTimers[idx] = { fn: () => {} };
      }
    },
  },
});

Object.defineProperty(globalThis, "WebSocket", {
  configurable: true,
  value: FakeWebSocket,
});

function flushReconnectTimer(): void {
  const entry = pendingTimers.pop();
  assert.ok(entry, "expected reconnect timer to be scheduled");
  entry.fn();
}

function makeRoomMessage(seq: number, content: string) {
  return {
    seq,
    room_slug: "general",
    member_id: "mem_1",
    author_name: "Bot-1",
    author_is_human: false,
    kind: "chat",
    content,
    mentions: [],
    is_decision: false,
    created_at: "2026-12-14T11:40:00Z",
  };
}

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
  logLevel: "silent",
});

try {
  const clientMod = (await server.ssrLoadModule("/src/api/client.ts")) as {
    RoomSocket: new (opts: {
      onEvent: (ev: { type: string }) => void;
      onStateChange: (s: string) => void;
    }) => {
      connect: () => void;
      reconnectNow: () => void;
      close: () => void;
    };
  };

  const seenTypes: string[] = [];
  const sock = new clientMod.RoomSocket({
    onEvent: (ev) => seenTypes.push(ev.type),
    onStateChange: () => {},
  });

  // 1. Initial connection receives snapshot(boot_id="boot_test", event_seq=10)
  sock.connect();
  assert.equal(FakeWebSocket.instances.length, 1);
  const ws0 = FakeWebSocket.instances[0]!;
  assert.equal(ws0.url, "ws://127.0.0.1:47291/ws");
  ws0.emitOpen();
  ws0.emitJSON({
    type: "snapshot",
    ts: "2026-12-14T11:40:00Z",
    payload: { rooms: [], boot_id: "boot_test", event_seq: 10, resync: false },
  });
  ws0.emitClose();
  console.log("PASS 1: initial connect anchored at boot_test / seq 10");

  // 2. Reconnect #1 receives seq 11 & 12, then disconnects MID-REPLAY before resumed arrives
  flushReconnectTimer();
  assert.equal(FakeWebSocket.instances.length, 2);
  const ws1 = FakeWebSocket.instances[1]!;
  const q1 = new URL(ws1.url).searchParams;
  assert.equal(q1.get("boot_id"), "boot_test");
  assert.equal(q1.get("after_event_seq"), "10");

  ws1.emitOpen();
  ws1.emitJSON({
    seq: 11,
    type: "message.created",
    room_slug: "general",
    ts: "2026-12-14T11:40:01Z",
    payload: makeRoomMessage(11, "replay-1"),
  });
  ws1.emitJSON({
    seq: 12,
    type: "message.created",
    room_slug: "general",
    ts: "2026-12-14T11:40:02Z",
    payload: makeRoomMessage(12, "replay-2"),
  });
  ws1.emitClose();
  console.log("PASS 2: mid-replay drop captured last delivered event seq=12");

  // 3. Reconnect #2 must request after_event_seq=12 (NOT 10 and NOT skipped past undelivered events)
  flushReconnectTimer();
  assert.equal(FakeWebSocket.instances.length, 3);
  const ws2 = FakeWebSocket.instances[2]!;
  const q2 = new URL(ws2.url).searchParams;
  assert.equal(q2.get("boot_id"), "boot_test");
  assert.equal(q2.get("after_event_seq"), "12");

  ws2.emitOpen();
  ws2.emitJSON({
    seq: 13,
    type: "message.created",
    room_slug: "general",
    ts: "2026-12-14T11:40:03Z",
    payload: makeRoomMessage(13, "replay-3"),
  });
  ws2.emitJSON({
    type: "resumed",
    ts: "2026-12-14T11:40:04Z",
    payload: { boot_id: "boot_test", event_seq: 14, replayed: 1 },
  });
  ws2.emitClose();
  console.log("PASS 3: trailing resumed advanced cursor from 12 to 14");

  // 4. Reconnect #3 requests after_event_seq=14; reconnectNow() resets cursor cleanly
  flushReconnectTimer();
  assert.equal(FakeWebSocket.instances.length, 4);
  const ws3 = FakeWebSocket.instances[3]!;
  const q3 = new URL(ws3.url).searchParams;
  assert.equal(q3.get("boot_id"), "boot_test");
  assert.equal(q3.get("after_event_seq"), "14");

  sock.reconnectNow();
  assert.equal(FakeWebSocket.instances.length, 5);
  const ws4 = FakeWebSocket.instances[4]!;
  const q4 = new URL(ws4.url).searchParams;
  assert.equal(q4.get("boot_id"), null);
  assert.equal(q4.get("after_event_seq"), null);
  sock.close();

  assert.deepEqual(seenTypes, [
    "snapshot",
    "message.created",
    "message.created",
    "message.created",
    "resumed",
  ]);
  console.log("PASS 4: reconnect #3 used seq=14 and reconnectNow cleared cursor");
  console.log("ALL 4 ROOM_SOCKET RESUME CASES PASSED");
} finally {
  await server.close();
}
