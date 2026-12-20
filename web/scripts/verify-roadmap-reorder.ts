import assert from "node:assert/strict";
import { createServer } from "vite";
import type { RoadmapChange, RoadmapItem } from "../src/types/domain.ts";
import type {
  ItemSlotRect,
  PhaseBoxRect,
  RoadmapDropTarget,
  RoadmapPhaseGroup,
} from "../src/roadmapReorder.ts";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
  logLevel: "silent",
  optimizeDeps: { noDiscovery: true, include: [] },
});

try {
  const mod = await server.ssrLoadModule("/src/roadmapReorder.ts");
  const activeRoadmapOrder = mod.activeRoadmapOrder as (
    items: readonly RoadmapItem[],
  ) => string[];
  const groupActiveRoadmapItems = mod.groupActiveRoadmapItems as (
    items: readonly RoadmapItem[],
  ) => RoadmapPhaseGroup[];
  const resolveDropTarget = mod.resolveDropTarget as (
    pointerY: number,
    draggedId: string,
    slots: readonly ItemSlotRect[],
    phases: readonly PhaseBoxRect[],
    groups?: readonly RoadmapPhaseGroup[],
  ) => RoadmapDropTarget | null;
  const buildMoveChange = mod.buildMoveChange as (
    items: readonly RoadmapItem[],
    draggedId: string,
    target: RoadmapDropTarget,
  ) => RoadmapChange | null;
  const computeKeyboardMove = mod.computeKeyboardMove as (
    items: readonly RoadmapItem[],
    itemId: string,
    direction: "up" | "down",
  ) => RoadmapChange | null;
  const computeAutoScrollDelta = mod.computeAutoScrollDelta as (
    pointerY: number,
    containerTop: number,
    containerBottom: number,
    edgePx?: number,
    maxStepPx?: number,
  ) => number;

  const mk = (id: string, phase: string, position: number, status: RoadmapItem["status"] = "pending"): RoadmapItem => ({
    id,
    phase,
    title: `Item ${id}`,
    status,
    position,
    updated_at: `2026-12-20T10:00:0${position}Z`,
  });

  const items: RoadmapItem[] = [
    mk("a1", "Phase 1", 1),
    mk("a2", "Phase 1", 2),
    mk("b1", "Phase 2", 3),
    mk("b2", "Phase 2", 4),
    mk("done1", "Phase 1", 5, "done"),
  ];

  // 1. groupActiveRoadmapItems & activeRoadmapOrder omit archived done items and preserve order.
  assert.deepEqual(activeRoadmapOrder(items), ["a1", "a2", "b1", "b2"]);
  const groups = groupActiveRoadmapItems(items);
  assert.deepEqual(
    groups.map((g) => [g.name, g.items.map((it) => it.id)]),
    [
      ["Phase 1", ["a1", "a2"]],
      ["Phase 2", ["b1", "b2"]],
    ],
  );
  console.log("PASS 1: groupActiveRoadmapItems and activeRoadmapOrder exclude done items and preserve order");

  // 2. resolveDropTarget handles within-phase, cross-phase, clamping, and no-op suppression.
  const phases: PhaseBoxRect[] = [
    { phaseName: "Phase 1", rawPhase: "Phase 1", top: 100, bottom: 220 },
    { phaseName: "Phase 2", rawPhase: "Phase 2", top: 240, bottom: 360 },
  ];
  const slots: ItemSlotRect[] = [
    { id: "a1", rawPhase: "Phase 1", top: 120, bottom: 160 },
    { id: "a2", rawPhase: "Phase 1", top: 160, bottom: 200 },
    { id: "b1", rawPhase: "Phase 2", top: 260, bottom: 300 },
    { id: "b2", rawPhase: "Phase 2", top: 300, bottom: 340 },
  ];

  assert.deepEqual(resolveDropTarget(125, "a2", slots, phases, groups), {
    phaseName: "Phase 1",
    rawPhase: "Phase 1",
    anchorId: "a1",
    placement: "before",
  });
  // Staying over dragged item's own slot or no-op position yields null.
  assert.equal(resolveDropTarget(180, "a2", slots, phases, groups), null);
  assert.equal(resolveDropTarget(155, "a2", slots, phases, groups), null);
  // Cross-phase above first item / below last item.
  assert.deepEqual(resolveDropTarget(40, "b2", slots, phases, groups), {
    phaseName: "Phase 1",
    rawPhase: "Phase 1",
    anchorId: "a1",
    placement: "before",
  });
  assert.deepEqual(resolveDropTarget(420, "a1", slots, phases, groups), {
    phaseName: "Phase 2",
    rawPhase: "Phase 2",
    anchorId: "b2",
    placement: "after",
  });
  console.log("PASS 2: resolveDropTarget handles intra-phase, cross-phase, edge clamping, and no-op drops");

  // 3. buildMoveChange emits canonical before_id ("" for end of phase) + expected_order + expected_updated_at.
  const moveChange = buildMoveChange(items, "b2", {
    phaseName: "Phase 1",
    rawPhase: "Phase 1",
    anchorId: "a1",
    placement: "before",
  });
  assert.deepEqual(moveChange, {
    op: "move",
    id: "b2",
    phase: "Phase 1",
    before_id: "a1",
    expected_updated_at: "2026-12-20T10:00:04Z",
    expected_order: ["a1", "a2", "b1", "b2"],
  });
  assert.deepEqual(
    buildMoveChange(items, "b2", {
      phaseName: "Phase 1",
      rawPhase: "Phase 1",
      anchorId: "a1",
      placement: "after",
    }),
    {
      op: "move",
      id: "b2",
      phase: "Phase 1",
      before_id: "a2",
      expected_updated_at: "2026-12-20T10:00:04Z",
      expected_order: ["a1", "a2", "b1", "b2"],
    },
  );
  assert.deepEqual(
    buildMoveChange(items, "a1", {
      phaseName: "Phase 2",
      rawPhase: "Phase 2",
      anchorId: "b2",
      placement: "after",
    }),
    {
      op: "move",
      id: "a1",
      phase: "Phase 2",
      before_id: "",
      expected_updated_at: "2026-12-20T10:00:01Z",
      expected_order: ["a1", "a2", "b1", "b2"],
    },
  );
  assert.equal(
    buildMoveChange(items, "a2", {
      phaseName: "Phase 1",
      rawPhase: "Phase 1",
      anchorId: "a1",
      placement: "after",
    }),
    null,
  );
  assert.equal(
    buildMoveChange(items, "done1", {
      phaseName: "Phase 2",
      rawPhase: "Phase 2",
      anchorId: "b1",
      placement: "before",
    }),
    null,
  );
  console.log("PASS 3: buildMoveChange emits canonical before_id/expected_order/expected_updated_at and rejects no-op/archived items");

  // 4. computeKeyboardMove emits canonical before_id + expected_order across phase boundaries and global edges.
  assert.equal(computeKeyboardMove(items, "a1", "up"), null);
  assert.deepEqual(computeKeyboardMove(items, "a1", "down"), {
    op: "move",
    id: "a1",
    phase: "Phase 1",
    before_id: "",
    expected_updated_at: "2026-12-20T10:00:01Z",
    expected_order: ["a1", "a2", "b1", "b2"],
  });
  assert.deepEqual(computeKeyboardMove(items, "a2", "down"), {
    op: "move",
    id: "a2",
    phase: "Phase 2",
    before_id: "b1",
    expected_updated_at: "2026-12-20T10:00:02Z",
    expected_order: ["a1", "a2", "b1", "b2"],
  });
  assert.deepEqual(computeKeyboardMove(items, "b1", "up"), {
    op: "move",
    id: "b1",
    phase: "Phase 1",
    before_id: "",
    expected_updated_at: "2026-12-20T10:00:03Z",
    expected_order: ["a1", "a2", "b1", "b2"],
  });
  const threeInPhase: RoadmapItem[] = [
    mk("x1", "Phase 1", 1),
    mk("x2", "Phase 1", 2),
    mk("x3", "Phase 1", 3),
  ];
  assert.deepEqual(computeKeyboardMove(threeInPhase, "x1", "down"), {
    op: "move",
    id: "x1",
    phase: "Phase 1",
    before_id: "x3",
    expected_updated_at: "2026-12-20T10:00:01Z",
    expected_order: ["x1", "x2", "x3"],
  });
  assert.equal(computeKeyboardMove(items, "b2", "down"), null);
  console.log("PASS 4: computeKeyboardMove uses canonical before_id/expected_order across phase boundaries and list ends");

  // 5. computeAutoScrollDelta scales near container edges and stays 0 in the middle.
  assert.ok(computeAutoScrollDelta(10, 0, 500) < 0);
  assert.equal(computeAutoScrollDelta(250, 0, 500), 0);
  assert.ok(computeAutoScrollDelta(490, 0, 500) > 0);
  assert.equal(computeAutoScrollDelta(-20, 0, 500, 56, 14), -14);
  assert.equal(computeAutoScrollDelta(520, 0, 500, 56, 14), 14);
  console.log("PASS 5: computeAutoScrollDelta scrolls smoothly near top and bottom edges");

  // 6. Empty phase "" and literal "General" stay distinct groups and preserve rawPhase on drag.
  const generalMix: RoadmapItem[] = [
    mk("g1", "", 1),
    mk("g2", "", 2),
    mk("lit1", "General", 3),
    mk("lit2", "General", 4),
  ];
  const mixGroups = groupActiveRoadmapItems(generalMix);
  assert.deepEqual(
    mixGroups.map((g) => [g.name, g.rawPhase, g.items.map((it) => it.id)]),
    [
      ["General", "", ["g1", "g2"]],
      ["General", "General", ["lit1", "lit2"]],
    ],
  );
  const mixPhases: PhaseBoxRect[] = [
    { phaseName: "General", rawPhase: "", top: 100, bottom: 220 },
    { phaseName: "General", rawPhase: "General", top: 240, bottom: 360 },
  ];
  const mixSlots: ItemSlotRect[] = [
    { id: "g1", rawPhase: "", top: 120, bottom: 160 },
    { id: "g2", rawPhase: "", top: 160, bottom: 200 },
    { id: "lit1", rawPhase: "General", top: 260, bottom: 300 },
    { id: "lit2", rawPhase: "General", top: 300, bottom: 340 },
  ];
  const emptyTarget = resolveDropTarget(125, "g2", mixSlots, mixPhases, mixGroups);
  assert.deepEqual(emptyTarget, { phaseName: "General", rawPhase: "", anchorId: "g1", placement: "before" });
  assert.equal(buildMoveChange(generalMix, "g2", emptyTarget!)?.phase, "");
  const litTarget = resolveDropTarget(265, "lit2", mixSlots, mixPhases, mixGroups);
  assert.deepEqual(litTarget, { phaseName: "General", rawPhase: "General", anchorId: "lit1", placement: "before" });
  assert.equal(buildMoveChange(generalMix, "lit2", litTarget!)?.phase, "General");
  console.log("PASS 6: empty phase '' and literal 'General' stay separate and preserve rawPhase");

  console.log("All 6 roadmap reorder verification cases passed.");
} finally {
  await server.close();
}
