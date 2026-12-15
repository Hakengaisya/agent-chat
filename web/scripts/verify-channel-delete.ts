import assert from "node:assert/strict";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
  logLevel: "silent",
});

try {
  const mod = (await server.ssrLoadModule("/src/channelDelete.ts")) as {
    canDeleteRoom: (slug: string) => boolean;
    isDeleteConfirmationMatch: (roomSlug: string, confirmationInput: string) => boolean;
    applyRoomDeleted: <T extends { slug: string }>(
      rooms: readonly T[],
      activeSlug: string,
      deletedSlug: string,
    ) => { rooms: T[]; activeSlug: string; switchedToGeneral: boolean };
  };

  // 1. #general and blank slugs are never deletable.
  assert.equal(mod.canDeleteRoom("general"), false);
  assert.equal(mod.canDeleteRoom(" General "), false);
  assert.equal(mod.canDeleteRoom(""), false);
  assert.equal(mod.canDeleteRoom("   "), false);
  assert.equal(mod.canDeleteRoom("design-review"), true);
  console.log("PASS 1: canDeleteRoom protects #general and blank slugs");

  // 2. Confirmation matching requires exact slug (trimmed), rejects mismatch and #general.
  assert.equal(mod.isDeleteConfirmationMatch("design-review", "design-review"), true);
  assert.equal(mod.isDeleteConfirmationMatch("design-review", "  design-review  "), true);
  assert.equal(mod.isDeleteConfirmationMatch("design-review", "Design-Review"), false);
  assert.equal(mod.isDeleteConfirmationMatch("design-review", "design"), false);
  assert.equal(mod.isDeleteConfirmationMatch("design-review", ""), false);
  assert.equal(mod.isDeleteConfirmationMatch("general", "general"), false);
  console.log("PASS 2: isDeleteConfirmationMatch enforces exact trimmed slug match");

  // 3. Deleting the active room removes it and switches activeSlug back to #general.
  const initialRooms = [
    { slug: "general", title: "General" },
    { slug: "design-review", title: "Design Review" },
    { slug: "release-ops", title: "Release Ops" },
  ];
  const deletedActive = mod.applyRoomDeleted(initialRooms, "design-review", "design-review");
  assert.deepEqual(
    deletedActive.rooms.map((r) => r.slug),
    ["general", "release-ops"],
  );
  assert.equal(deletedActive.activeSlug, "general");
  assert.equal(deletedActive.switchedToGeneral, true);
  assert.equal(initialRooms.length, 3);
  console.log("PASS 3: deleting active room removes it and switches to #general");

  // 4. Deleting an inactive room keeps activeSlug unchanged.
  const deletedInactive = mod.applyRoomDeleted(initialRooms, "release-ops", "design-review");
  assert.deepEqual(
    deletedInactive.rooms.map((r) => r.slug),
    ["general", "release-ops"],
  );
  assert.equal(deletedInactive.activeSlug, "release-ops");
  assert.equal(deletedInactive.switchedToGeneral, false);
  console.log("PASS 4: deleting inactive room preserves current activeSlug");

  console.log("ALL 4 CHANNEL_DELETE CASES PASSED");
} finally {
  await server.close();
}
