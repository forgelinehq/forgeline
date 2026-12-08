// Forgeline web console: how an MCP server's tools are grouped, filtered and turned on (design note 062).
//
// No imports and no DOM, so it runs under Node in tests.

/** How much a tool can do: it only reads, it changes things, or it can delete. */
export function riskOf(t) {
  return t.read_only ? 'read' : t.destructive ? 'delete' : 'write';
}

/** May this tool be switched? One whose definition changed may be turned on again by choice; any other problem blocks it. */
export function canToggle(t) {
  return !t.problem || t.problem.startsWith('its definition changed');
}

/** Does the server need a person? Its sign-in is missing or broken, or its last read failed. */
export function needsAttention(s) {
  return !!(s.sign_in_problem || s.error || (s.oauth && !s.signed_in_at));
}

/** Numbers for the filter chips and the summary: all, on, and each kind. */
export function toolCounts(tools) {
  const c = { all: tools.length, on: 0, read: 0, write: 0, delete: 0, changesOn: 0 };
  for (const t of tools) {
    const r = riskOf(t);
    c[r]++;
    if (t.enabled) { c.on++; if (r !== 'read') c.changesOn++; }
  }
  return c;
}

/** The tools that match the search words (name or description) and the chosen filter: all, on, read, write or delete. */
export function filterTools(tools, { query = '', filter = 'all' } = {}) {
  const words = String(query).toLowerCase().split(/\s+/).filter(Boolean);
  return tools.filter(t => {
    if (filter === 'on' && !t.enabled) return false;
    if ((filter === 'read' || filter === 'write' || filter === 'delete') && riskOf(t) !== filter) return false;
    const text = (t.name + ' ' + (t.description || '')).toLowerCase();
    return words.every(w => text.includes(w));
  });
}

const TITLES = { read: 'Reads', write: 'Changes things', delete: 'Can delete' };

/** Tools in groups, reads first and deletes last; a group with no tools is left out. */
export function groupByRisk(tools) {
  return ['read', 'write', 'delete'].map(key => ({ key, title: TITLES[key], tools: tools.filter(t => riskOf(t) === key) })).filter(g => g.tools.length);
}

/** The names to send when one tool is switched: everything already on, with this one added or taken out. */
export function enabledAfterToggle(tools, name, on) {
  const others = tools.filter(t => t.enabled && t.name !== name).map(t => t.name);
  return on ? others.concat([name]) : others;
}

/** The names to send for "turn on all reads": everything already on, plus each read tool that may be turned on. */
export function enabledAfterReads(tools) {
  return tools.filter(t => t.enabled || (riskOf(t) === 'read' && !t.problem)).map(t => t.name);
}

/**
 * The names to send for "turn on" or "turn off" a whole set (a group, or everything the search and filter show):
 * everything else keeps its state. Turning on skips a tool that may not be switched on (its problem blocks it).
 */
export function enabledAfterSet(tools, subset, on) {
  const names = new Set(subset.map(t => t.name));
  return tools.filter(t => names.has(t.name) ? (on ? t.enabled || canToggle(t) : false) : t.enabled).map(t => t.name);
}

/** How many tools would change if the set were turned on or off. */
export function setChange(subset, on) {
  return subset.filter(t => on ? !t.enabled && canToggle(t) : t.enabled).length;
}
