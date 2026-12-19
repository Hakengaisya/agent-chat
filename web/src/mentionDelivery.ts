import type { Member, Message } from "./types/domain";

const PRIORITY = [
  "Offline, muted",
  "Offline, delivery unconfirmed",
  "Unconfirmed",
  "Delivered, unread",
  "Read",
] as const;

type DeliveryState = (typeof PRIORITY)[number];

export function deliveryLine(msg: Message, seats: ReadonlyMap<string, Member>): string | undefined {
  if (
    msg.recalled_at ||
    msg.question_id ||
    msg.timeline_hidden ||
    msg.kind === "system" ||
    msg.kind === "pass" ||
    !msg.mentions?.length
  ) {
    return undefined;
  }
  const groups = new Map<DeliveryState, string[]>();
  for (const id of new Set(msg.mentions)) {
    const seat = seats.get(id);
    if (!seat || seat.room_slug !== msg.room_slug || seat.removed || seat.is_human || id === msg.member_id) {
      continue;
    }
    const status: DeliveryState =
      seat.last_read_seq >= msg.seq
        ? "Read"
        : (seat.last_delivered_seq ?? 0) >= msg.seq
          ? "Delivered, unread"
          : seat.status === "offline"
            ? seat.muted
              ? "Offline, muted"
              : "Offline, delivery unconfirmed"
            : "Unconfirmed";
    const names = groups.get(status) ?? [];
    names.push(seat.display_name);
    groups.set(status, names);
  }
  if (!groups.size) return undefined;
  return Array.from(
    [...groups].sort(([a], [b]) => PRIORITY.indexOf(a) - PRIORITY.indexOf(b)),
    ([state, names]) =>
      `${state} · ${names.slice(0, 3).join(", ")}${names.length > 3 ? ` +${names.length - 3}` : ""}`,
  ).join("  /  ");
}
