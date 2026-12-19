import type { ReplyMode, Room } from "./types/domain";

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
