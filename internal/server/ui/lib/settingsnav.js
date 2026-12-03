// Forgeline web console: the Settings area's menu (design note 025).
//
// No imports and no DOM, so it runs under Node in tests. Setup pages live here, apart from the
// daily work in the sidebar. An entry with `planned: true` has no page yet: it is shown, dimmed and
// without a link, so the menu says what is coming without a button that does nothing.

export const SETTINGS = [
  { title: 'Workspace', items: [
    { path: '/setup', label: 'Setup', icon: 'setup', note: 'The first-run steps: what is set up, and what is left', min: 'developer' },
    { path: '/people', label: 'People and roles', icon: 'people', note: 'Who can sign in and what each person may do', min: 'admin' },
    { path: '/sso', label: 'Sign-in (SSO)', icon: 'sso', note: 'Let people sign in with the company login, with roles from their groups', min: 'admin' },
    { path: '/updates', label: 'Updates', icon: 'download', note: 'Let this server update itself from the project\'s releases, stable or edge', min: 'admin' },
  ] },
  { title: 'Connections', items: [
    { path: '/integrations', label: 'Connections', icon: 'connections', note: 'GitHub, AWS, Docker, Kubernetes, Claude, and what the AI may do with each', min: 'developer', also: ['/integrations/'] },
    { path: '/secrets', label: 'Secrets', icon: 'secret', note: 'Keys and tokens, stored encrypted and never shown again', min: 'developer' },
    { path: '/connectors', label: 'Connectors', icon: 'plug', note: 'Slack, Atlassian, Notion, GitHub, Jenkins and more: connect a service and sign in', min: 'admin' },
    { path: '/mcp-servers', label: 'MCP servers', icon: 'plug', note: 'Any remote, command or container MCP server, and which of its tools are on', min: 'admin' },
    { path: '/registries', label: 'Agent registries', icon: 'registry', note: 'Where agents may be pushed, so they run anywhere with docker agent run', min: 'admin' },
    { path: '/opentelemetry', label: 'OpenTelemetry', icon: 'trace', note: 'Send traces of agent and workflow runs to Grafana, Datadog, Honeycomb or any OTLP backend', min: 'admin' },
    { path: '/alarm-intake', label: 'Alarm intake', icon: 'alarm', note: 'Start a workflow when a CloudWatch alarm goes off, through an SQS queue Forgeline reads', min: 'admin' },
    { path: '/image-builds', label: 'Image builds', icon: 'image', note: 'Which repositories and branches may push built images, and where', min: 'admin' },
  ] },
  { title: 'AI', items: [
    { path: '/providers', label: 'Models and providers', icon: 'model', note: 'Providers whose models agents, workflows and the assistant use, with spend, limits and a log of calls', min: 'developer' },
    { path: '/integrations/claude/settings', label: 'Assistant model', icon: 'sparkle', note: 'Which model answers the assistant, and agents that have no model of their own', min: 'developer' },
    { path: '/assistant-permissions', label: 'Assistant permissions', icon: 'shield', note: 'What the assistant may change as you, rules for it, and which AWS accounts it may change with your approval', min: 'developer' },
    { path: '/step-capabilities', label: 'Step container limits', icon: 'shield', note: 'Which Linux capabilities pipeline steps keep: all dropped, or a small safe set', min: 'admin' },
    { path: '/memory', label: 'Memory', icon: 'memory', note: 'What the assistant remembers about you and this system, and your conversations', min: 'developer' },
  ] },
  { title: 'Developer', items: [
    { path: '/account', label: 'API tokens', icon: 'token', note: 'Personal tokens for AI tools that connect over MCP', min: 'viewer' },
  ] },
];

const RANK = { viewer: 1, developer: 2, admin: 3 };
const atLeast = (role, min) => (RANK[role] || 0) >= (RANK[min] || 99);

/** The menu a person sees: pages they may open, plus planned entries. A group with nothing in it is left out. */
export function visibleGroups(role) {
  return SETTINGS.map(g => ({ title: g.title, items: g.items.filter(i => i.planned || atLeast(role, i.min)) }))
    .filter(g => g.items.some(i => !i.planned));
}

/** Pages that belong to Settings, so the sidebar can highlight the gear and the pages can show the menu. */
export function isSettingsPath(path) {
  const p = String(path).split('?')[0];
  if (p === '/settings') return true;
  return SETTINGS.some(g => g.items.some(i => i.path && i.path !== '/account' && (p === i.path || p.startsWith(i.path + '/'))));
}

/** The menu entry for a path (the longest matching one), or null. */
export function activeItem(path) {
  const p = String(path).split('?')[0];
  let best = null;
  for (const g of SETTINGS) for (const i of g.items) {
    if (!i.path) continue;
    if (p === i.path || p.startsWith(i.path + '/')) { if (!best || i.path.length > best.path.length) best = i; }
  }
  return best;
}

/** Can this role open Settings at all? Viewers have nothing to set up. */
export function canOpenSettings(role) {
  return atLeast(role, 'developer');
}
