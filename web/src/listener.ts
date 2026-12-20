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

export function listenerLabel(m: Presence): ListenerLabel | undefined {
  if (m.is_human || m.removed || m.status === "offline" || m.muted || m.listener_active === undefined) {
    return undefined;
  }
  if (m.listener_active) {
    return {
      label: "Listening",
      detail: "A client is waiting for messages in this channel.",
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
