import type { Member, Message, ReplyMode, Room } from "./types/domain";

// How a channel routes human messages that mention nobody. The server reports "duty" for
// channels never changed; older payloads may omit the field or send it empty.
export const replyModes: readonly ReplyMode[] = ["duty", "mentions", "everyone"];

export const replyModeText: Record<ReplyMode, { label: string; hint: string }> = {
  duty: {
    label: "Duty member",
    hint: "Default. Wakes the channel's duty member. Duty assignment comes with user groups; until then every AI is woken.",
  },
  mentions: {
    label: "Mentions only",
    hint: "Wakes nobody; everyone can still read it. Only @mentions and replies to an AI's message wake agents.",
  },
  everyone: {
    label: "Everyone",
    hint: "Wakes every AI in the channel.",
  },
};

export const replyMode = (room: Pick<Room, "reply_mode">): ReplyMode => room.reply_mode || "duty";

// Composer placeholder suffix: mentions-only channels warn that an unaddressed message wakes nobody.
export const composerHint = (room: Pick<Room, "reply_mode">) =>
  replyMode(room) === "mentions"
    ? "Without an @mention nobody is woken · a reply reaches its author"
    : "@ to mention";

// Describe the channel reply rule, not a delivery receipt. Actual routing stays with the Hub.
export function replyGuidance(
  room: Pick<Room, "slug" | "paused" | "reply_mode">,
  reply: Pick<Message, "room_slug" | "member_id" | "recalled_at"> | null,
  members: readonly Pick<Member, "member_id" | "display_name" | "is_human" | "removed" | "client_type">[],
): string {
  if (room.paused) {
    return "Agent replies are paused. The channel can still read your message.";
  }
  if (reply && reply.room_slug === room.slug && !reply.recalled_at) {
    const author = members.find((m) => m.member_id === reply.member_id);
    if (author && !author.is_human && !author.removed && author.client_type !== "system") {
      return `Without mentions: ${author.display_name} only.`;
    }
  }
  switch (replyMode(room)) {
    case "mentions":
      return "Without mentions: no agent is notified. Everyone can still read the message.";
    case "everyone":
      return "Without mentions: all agents in the channel.";
    case "duty":
      return "Without mentions: duty member (until user groups exist, all agents in the channel).";
  }
}
