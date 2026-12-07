// Forgeline web console: the search box on a list page (design note 062). No imports and no DOM, so it runs under Node.

/** The items whose text contains every word of the query, ignoring case. `textOf` gives the words an item is found by. */
export function searchRows(items, query, textOf) {
  const words = String(query || '').toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return items || [];
  return (items || []).filter(it => { const t = String(textOf(it) || '').toLowerCase(); return words.every(w => t.includes(w)); });
}
