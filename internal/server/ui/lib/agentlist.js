// Forgeline web console: filtering the Agents table (design note 062). No imports and no DOM, so it runs under Node.

/** The agents that match a search (name, description and id, every word) and a state: all, on or off. */
export function filterAgents(agents, { query = '', state = 'all' } = {}) {
  const words = String(query).toLowerCase().split(/\s+/).filter(Boolean);
  return (agents || []).filter(a => {
    if (state === 'on' && a.disabled) return false;
    if (state === 'off' && !a.disabled) return false;
    const text = ((a.name || '') + ' ' + (a.description || '') + ' ' + (a.id || '')).toLowerCase();
    return words.every(w => text.includes(w));
  });
}

/** How many agents are on and off, for the filter chips. */
export function stateCounts(agents) {
  const list = agents || [];
  const off = list.filter(a => a.disabled).length;
  return { all: list.length, on: list.length - off, off };
}
