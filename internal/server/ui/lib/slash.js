// The / menu of the assistant's message box: agents, skills, MCP servers and commands, found by typing. Choosing one writes
// the words that ask the assistant to use it (it calls ask_agent and its other tools itself), so nothing is hidden: the
// person sees the sentence, finishes it and sends it. Pure functions; the menu itself is lib/slashmenu.js.

export const SLASH_TABS = [['all', 'All'], ['agent', 'Agents'], ['skill', 'Skills'], ['mcp', 'MCP'], ['command', 'Commands']];

export const slug = (s) => String(s || '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '');

const COMMANDS = [
  { id: 'new-agent', title: 'New agent', desc: 'Write an agent with me', insert: 'Help me write a new agent. It should ' },
  { id: 'new-skill', title: 'New skill', desc: 'Write a skill with me', insert: 'Help me write a new skill for ' },
  { id: 'new-workflow', title: 'New workflow', desc: 'Draw a workflow with me', insert: 'Help me draw a new workflow that ' },
];

/** What the menu can offer: agents that are on, skills, connected MCP servers, and a few commands. */
export function buildItems({ agents = [], skills = [], servers = [] } = {}) {
  const items = [];
  for (const a of agents) if (!a.disabled) items.push({ kind: 'agent', key: 'agent:' + a.id, id: a.id, label: '/' + slug(a.name || a.id), title: a.name || a.id, desc: a.description || 'Agent', insert: `Ask the ${a.name || a.id} agent to ` });
  for (const s of skills) items.push({ kind: 'skill', key: 'skill:' + s.id, id: s.id, label: '/' + slug(s.name || s.id), title: s.name || s.id, desc: s.description || 'Skill', insert: `Use the ${s.name || s.id} skill to ` });
  for (const m of servers) if (!m.disabled) items.push({ kind: 'mcp', key: 'mcp:' + m.id, id: m.id, label: '/' + slug(m.name || m.id), title: m.name || m.id, desc: 'MCP server', insert: `Using the ${m.name || m.id} MCP server, ` });
  for (const c of COMMANDS) items.push({ kind: 'command', key: 'command:' + c.id, id: c.id, label: '/' + c.id, title: c.title, desc: c.desc, insert: c.insert });
  return items;
}

/** The word being typed after a leading "/", or null when the menu should be closed (no slash first, or a space already typed). */
export function slashQuery(value) {
  const m = /^\/([^\s/]*)$/.exec(String(value));
  return m ? m[1].toLowerCase() : null;
}

/** Items for what was typed, best first: names that start with it, then names and descriptions that contain it. */
export function filterItems(items, query, tab = 'all') {
  const q = String(query || '').toLowerCase().replace(/^\//, '');
  const pool = tab === 'all' ? items : items.filter(i => i.kind === tab);
  if (!q) return pool;
  const rank = (i) => {
    const l = i.label.slice(1).toLowerCase(), t = i.title.toLowerCase();
    if (l.startsWith(q) || t.startsWith(q)) return 0;
    if (l.includes(q) || t.includes(q)) return 1;
    return i.desc.toLowerCase().includes(q) ? 2 : 3;
  };
  return pool.map((i, n) => [rank(i), n, i]).filter(x => x[0] < 3).sort((a, b) => a[0] - b[0] || a[1] - b[1]).map(x => x[2]);
}
