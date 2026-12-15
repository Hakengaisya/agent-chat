export interface RoomSlugEntry {
  slug: string;
}

export interface PostDeleteRoomState<T extends RoomSlugEntry> {
  rooms: T[];
  activeSlug: string;
  switchedToGeneral: boolean;
}

export function canDeleteRoom(slug: string): boolean {
  const normalized = slug.trim().toLowerCase();
  return normalized.length > 0 && normalized !== "general";
}

export function isDeleteConfirmationMatch(roomSlug: string, confirmationInput: string): boolean {
  const target = roomSlug.trim();
  return canDeleteRoom(target) && confirmationInput.trim() === target;
}

export function applyRoomDeleted<T extends RoomSlugEntry>(
  rooms: readonly T[],
  activeSlug: string,
  deletedSlug: string,
): PostDeleteRoomState<T> {
  const nextRooms = rooms.filter((room) => room.slug !== deletedSlug);
  const switchedToGeneral = activeSlug === deletedSlug;
  return {
    rooms: nextRooms,
    activeSlug: switchedToGeneral ? "general" : activeSlug,
    switchedToGeneral,
  };
}
