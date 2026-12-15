export function moveRankItem(order: readonly string[], from: number, to: number): string[] {
  if (
    from === to ||
    from < 0 ||
    to < 0 ||
    from >= order.length ||
    to >= order.length
  ) {
    return order.slice();
  }
  const ids = order.slice();
  const [moved] = ids.splice(from, 1);
  if (moved === undefined) {
    return order.slice();
  }
  ids.splice(to, 0, moved);
  return ids;
}

export function isCompleteRanking(
  order: readonly string[],
  optionIds: readonly string[],
): boolean {
  if (optionIds.length < 2 || order.length !== optionIds.length) {
    return false;
  }
  const expected = new Set(optionIds);
  if (expected.size !== optionIds.length) {
    return false;
  }
  const seen = new Set<string>();
  for (const id of order) {
    if (!expected.has(id) || seen.has(id)) {
      return false;
    }
    seen.add(id);
  }
  return seen.size === expected.size;
}
