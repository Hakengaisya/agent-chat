import type { RoadmapChange, RoadmapItem } from "./types/domain";

export interface RoadmapPhaseGroup {
  name: string;
  rawPhase: string;
  items: RoadmapItem[];
}

export interface RoadmapDropTarget {
  phaseName: string;
  rawPhase: string;
  anchorId: string;
  placement: "before" | "after";
}

export interface ItemSlotRect {
  id: string;
  rawPhase: string;
  top: number;
  bottom: number;
}

export interface PhaseBoxRect {
  phaseName: string;
  rawPhase: string;
  top: number;
  bottom: number;
}

function isArchivedItem(item: RoadmapItem): boolean {
  return item.status === "done" || Boolean(item.archived_at);
}

export function activeRoadmapOrder(items: readonly RoadmapItem[]): string[] {
  return items.filter((it) => !isArchivedItem(it)).map((it) => it.id);
}

export function groupActiveRoadmapItems(items: readonly RoadmapItem[]): RoadmapPhaseGroup[] {
  const order: string[] = [];
  const groups = new Map<string, RoadmapItem[]>();
  for (const item of items) {
    if (isArchivedItem(item)) continue;
    const rawPhase = item.phase;
    let bucket = groups.get(rawPhase);
    if (!bucket) {
      bucket = [];
      groups.set(rawPhase, bucket);
      order.push(rawPhase);
    }
    bucket.push(item);
  }
  return order.map((rawPhase) => ({
    name: rawPhase || "General",
    rawPhase,
    items: groups.get(rawPhase)!,
  }));
}

export function isNoOpDrop(
  groups: readonly RoadmapPhaseGroup[],
  draggedId: string,
  target: RoadmapDropTarget,
): boolean {
  const sourceGroup = groups.find((g) => g.items.some((it) => it.id === draggedId));
  if (!sourceGroup) return true;
  if (sourceGroup.rawPhase !== target.rawPhase) return false;
  const remaining = sourceGroup.items.filter((it) => it.id !== draggedId);
  const currentIdx = sourceGroup.items.findIndex((it) => it.id === draggedId);
  const anchorIdx = remaining.findIndex((it) => it.id === target.anchorId);
  if (anchorIdx < 0) return true;
  const nextIdx = target.placement === "before" ? anchorIdx : anchorIdx + 1;
  return nextIdx === currentIdx;
}

export function resolveDropTarget(
  pointerY: number,
  draggedId: string,
  slots: readonly ItemSlotRect[],
  phases: readonly PhaseBoxRect[],
  groups?: readonly RoadmapPhaseGroup[],
): RoadmapDropTarget | null {
  if (phases.length === 0 || slots.length === 0) return null;

  let chosenPhase = phases.find((p) => pointerY >= p.top && pointerY <= p.bottom) ?? null;
  if (!chosenPhase) {
    let bestDist = Number.POSITIVE_INFINITY;
    for (const p of phases) {
      const dist = pointerY < p.top ? p.top - pointerY : pointerY - p.bottom;
      if (dist < bestDist) {
        bestDist = dist;
        chosenPhase = p;
      }
    }
  }
  if (!chosenPhase) return null;

  const phaseSlots = slots.filter((s) => s.rawPhase === chosenPhase.rawPhase);
  const draggedSlot = phaseSlots.find((s) => s.id === draggedId);
  const others = phaseSlots.filter((s) => s.id !== draggedId);
  if (others.length === 0) return null;

  // Stay idle while the pointer remains over the dragged item's own slot without crossing a neighbor midpoint.
  if (draggedSlot && pointerY >= draggedSlot.top && pointerY <= draggedSlot.bottom) {
    const crossedNeighbor = others.some((s) => {
      const mid = (s.top + s.bottom) / 2;
      const wasBelow = s.top >= draggedSlot.bottom;
      return wasBelow ? pointerY >= mid : pointerY <= mid;
    });
    if (!crossedNeighbor) return null;
  }

  let candidate: RoadmapDropTarget | null = null;
  for (const s of others) {
    const mid = (s.top + s.bottom) / 2;
    if (pointerY < mid) {
      candidate = {
        phaseName: chosenPhase.phaseName,
        rawPhase: chosenPhase.rawPhase,
        anchorId: s.id,
        placement: "before",
      };
      break;
    }
  }
  if (!candidate) {
    const last = others[others.length - 1]!;
    candidate = {
      phaseName: chosenPhase.phaseName,
      rawPhase: chosenPhase.rawPhase,
      anchorId: last.id,
      placement: "after",
    };
  }

  if (groups && isNoOpDrop(groups, draggedId, candidate)) {
    return null;
  }
  return candidate;
}

export function buildMoveChange(
  items: readonly RoadmapItem[],
  draggedId: string,
  target: RoadmapDropTarget,
): RoadmapChange | null {
  const dragged = items.find((it) => it.id === draggedId);
  if (!dragged || isArchivedItem(dragged)) return null;
  const groups = groupActiveRoadmapItems(items);
  if (isNoOpDrop(groups, draggedId, target)) return null;
  const targetGroup = groups.find((g) => g.rawPhase === target.rawPhase);
  let beforeId = "";
  if (target.placement === "before") {
    beforeId = target.anchorId;
  } else if (targetGroup) {
    const remainingInPhase = targetGroup.items.filter((it) => it.id !== draggedId);
    const anchorIdx = remainingInPhase.findIndex((it) => it.id === target.anchorId);
    if (anchorIdx >= 0 && anchorIdx + 1 < remainingInPhase.length) {
      beforeId = remainingInPhase[anchorIdx + 1]!.id;
    }
  }
  return {
    op: "move",
    id: dragged.id,
    phase: target.rawPhase,
    before_id: beforeId,
    expected_updated_at: dragged.updated_at,
    expected_order: activeRoadmapOrder(items),
  };
}

export function computeKeyboardMove(
  items: readonly RoadmapItem[],
  itemId: string,
  direction: "up" | "down",
): RoadmapChange | null {
  const groups = groupActiveRoadmapItems(items);
  const item = items.find((it) => it.id === itemId);
  if (!item || isArchivedItem(item)) return null;
  const expectedOrder = activeRoadmapOrder(items);

  for (let pi = 0; pi < groups.length; pi++) {
    const group = groups[pi]!;
    const idx = group.items.findIndex((it) => it.id === itemId);
    if (idx < 0) continue;

    if (direction === "up") {
      if (idx > 0) {
        return {
          op: "move",
          id: item.id,
          phase: group.rawPhase,
          before_id: group.items[idx - 1]!.id,
          expected_updated_at: item.updated_at,
          expected_order: expectedOrder,
        };
      }
      if (pi > 0) {
        const prevGroup = groups[pi - 1]!;
        if (prevGroup.items.length === 0) return null;
        return {
          op: "move",
          id: item.id,
          phase: prevGroup.rawPhase,
          before_id: "",
          expected_updated_at: item.updated_at,
          expected_order: expectedOrder,
        };
      }
      return null;
    }

    if (idx < group.items.length - 1) {
      return {
        op: "move",
        id: item.id,
        phase: group.rawPhase,
        before_id: idx + 2 < group.items.length ? group.items[idx + 2]!.id : "",
        expected_updated_at: item.updated_at,
        expected_order: expectedOrder,
      };
    }
    if (pi < groups.length - 1) {
      const nextGroup = groups[pi + 1]!;
      const anchor = nextGroup.items[0];
      if (!anchor) return null;
      return {
        op: "move",
        id: item.id,
        phase: nextGroup.rawPhase,
        before_id: anchor.id,
        expected_updated_at: item.updated_at,
        expected_order: expectedOrder,
      };
    }
    return null;
  }
  return null;
}

export function computeAutoScrollDelta(
  pointerY: number,
  containerTop: number,
  containerBottom: number,
  edgePx = 56,
  maxStepPx = 14,
): number {
  if (edgePx <= 0 || containerBottom <= containerTop) return 0;
  if (pointerY < containerTop + edgePx) {
    const ratio = Math.min(1, Math.max(0, (containerTop + edgePx - pointerY) / edgePx));
    return -Math.round(ratio * maxStepPx);
  }
  if (pointerY > containerBottom - edgePx) {
    const ratio = Math.min(1, Math.max(0, (pointerY - (containerBottom - edgePx)) / edgePx));
    return Math.round(ratio * maxStepPx);
  }
  return 0;
}
