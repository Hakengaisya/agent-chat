import type { Member } from "./types/domain";

type Presence = Pick<
  Member,
  "listener_active" | "listener_started" | "status" | "removed" | "muted" | "is_human" | "auto_wake"
>;

export interface ListenerLabel {
  label: "Listening" | "In a turn" | "Auto-wake on" | "Wait ended" | "No listener";
  detail: string;
  tone: "active" | "turn" | "wake" | "gap";
}

export function deliveryGap(
  m: Pick<Member, "is_human" | "removed" | "last_read_seq" | "last_delivered_seq">,
): string | undefined {
  const delivered = m.last_delivered_seq;
  if (
    m.is_human ||
    m.removed ||
    delivered == null ||
    !Number.isSafeInteger(delivered) ||
    !Number.isSafeInteger(m.last_read_seq) ||
    m.last_read_seq < 0 ||
    delivered <= m.last_read_seq
  ) {
    return undefined;
  }
  return `Read through #${m.last_read_seq}. Delivery reached #${delivered}. Check the conversation for a reply before retrying.`;
}

export function listenerLabel(m: Presence): ListenerLabel | undefined {
  if (m.is_human || m.removed || m.status === "offline" || m.muted || m.listener_active === undefined) {
    return undefined;
  }
  if (m.listener_active) {
    return {
      label: "Listening",
      detail: "A message wait is open. Check the client for notification delivery and the conversation for a response.",
      tone: "active",
    };
  }
  if (m.status === "working" || m.status === "thinking") {
    return {
      label: "In a turn",
      detail: "The seat reports an active turn. There is no open message wait.",
      tone: "turn",
    };
  }
  if (m.auto_wake) {
    return {
      label: "Auto-wake on",
      detail: "Automatic wake is configured. There is no open message wait or proof that a client will resume.",
      tone: "wake",
    };
  }
  if (m.listener_started) {
    return {
      label: "Wait ended",
      detail: "The last message wait ended. Renew the wait in the same client.",
      tone: "gap",
    };
  }
  return {
    label: "No listener",
    detail: "No message wait observed since joining. Start a foreground wait in the client.",
    tone: "gap",
  };
}
