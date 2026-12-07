// Forgeline web console: My activity (design note 062, slice 6). No imports and no DOM, so it runs under Node.

const WORDS = {
  'ai.agent.create': 'Created an agent', 'ai.agent.version': 'Saved a new version of an agent', 'ai.agent.run': 'Ran an agent',
  'ai.agent.rollback': 'Rolled an agent back', 'ai.agent.archive': 'Archived an agent', 'ai.agent.restore': 'Restored an agent',
  'ai.workflow.create': 'Created a workflow', 'ai.workflow.run': 'Ran a workflow', 'ai.workflow.version': 'Saved a new version of a workflow',
  'ai.proposal.create': 'Proposed a change', 'ai.proposal.approve': 'Approved a proposal',
  'assistant.chat': 'Asked the assistant', 'assistant.lookup': 'The assistant looked something up for you',
  'assistant.action.confirm': 'Confirmed what the assistant prepared', 'assistant.action.dismiss': 'Dismissed what the assistant prepared',
  'mcp.tool.call': 'Used a connected tool', 'mcp.server.signin': 'Signed in to a connected service', 'mcp.server.signout': 'Disconnected a service',
  'mcp.server.tools': 'Changed which tools of a service are on', 'mcp.server.create': 'Added a connected service', 'mcp.server.discover': 'Read what a service offers',
  'access.denied': 'Was refused',
};

/** A person's words for an audit action: a known sentence, or the action turned into words. */
export function describeAction(action) {
  const a = String(action || '');
  if (WORDS[a]) return WORDS[a];
  const parts = a.split('.').filter(Boolean);
  if (!parts.length) return 'Did something';
  const text = parts.join(' ').replace(/[_-]/g, ' ');
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** The events grouped by calendar day (local time), newest day first, with a label for today and yesterday. */
export function groupByDay(events, now = new Date()) {
  const key = (d) => d.getFullYear() + '-' + String(d.getMonth() + 1).padStart(2, '0') + '-' + String(d.getDate()).padStart(2, '0');
  const today = key(now), yest = key(new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1));
  const days = [];
  for (const e of events || []) {
    const k = key(new Date(e.time));
    let d = days[days.length - 1];
    if (!d || d.key !== k) { d = { key: k, label: k === today ? 'Today' : k === yest ? 'Yesterday' : k, events: [] }; days.push(d); }
    d.events.push(e);
  }
  return days;
}
