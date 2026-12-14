export const INITIAL_RENDER_WINDOW = 80;
export const RENDER_WINDOW_STEP = 80;

export interface MessageWindowResult<T> {
  renderedMessages: readonly T[];
  hiddenEarlierCount: number;
  startIndex: number;
}

/**
 * Slices a chronological message array starting at an anchored sequence number so
 * already-rendered top rows stay mounted as new live messages append, while initial
 * room loads still mount only the newest tail window.
 */
export function computeMessageWindow<T extends { seq: number }>(
  messages: readonly T[],
  startSeq: number | null,
  isFiltered: boolean,
): MessageWindowResult<T> {
  if (isFiltered || messages.length === 0) {
    return { renderedMessages: messages, hiddenEarlierCount: 0, startIndex: 0 };
  }
  let startIndex = -1;
  if (startSeq !== null) {
    startIndex = messages.findIndex((m) => m.seq >= startSeq);
  }
  if (startIndex < 0) {
    startIndex = Math.max(0, messages.length - INITIAL_RENDER_WINDOW);
  }
  return {
    renderedMessages: startIndex === 0 ? messages : messages.slice(startIndex),
    hiddenEarlierCount: startIndex,
    startIndex,
  };
}

export function expandWindowStartSeq<T extends { seq: number }>(
  messages: readonly T[],
  currentStartIndex: number,
  step = RENDER_WINDOW_STEP,
): number | null {
  if (messages.length === 0) return null;
  if (currentStartIndex <= 0) return messages[0]?.seq ?? null;
  const nextIndex = Math.max(0, currentStartIndex - step);
  return messages[nextIndex]?.seq ?? null;
}

export function windowStartSeqForTarget<T extends { seq: number }>(
  messages: readonly T[],
  targetSeq: number,
  currentStartIndex: number,
  padding = 10,
): number | null {
  const idx = messages.findIndex((m) => m.seq === targetSeq);
  if (idx < 0 || idx >= currentStartIndex) return null;
  const nextIndex = Math.max(0, idx - padding);
  return messages[nextIndex]?.seq ?? null;
}
