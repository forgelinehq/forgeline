// Forgeline web console: what the assistant has made or is changing in a run, for the canvas beside a chat
// (design note 062, slice 4). No imports and no DOM, so it runs under Node in tests.

/**
 * The things a run produced or is working through, in the order a person reads them:
 * `{ kind, title, state, link }`. `kind` is plan, action, proposal, environment, file or memory; `state` is
 * todo, doing, done or waiting; `link` is a console address or ''.
 */
export function canvasItems(run) {
  const out = [];
  for (const p of run.plan || []) out.push({ kind: 'plan', title: p.text, state: p.status, link: '' });
  for (const a of run.actions || []) out.push({ kind: 'action', title: a.title || a.kind, state: a.done ? 'done' : 'waiting', link: a.link || '' });
  for (const id of run.proposals || []) out.push({ kind: 'proposal', title: 'Proposal ' + id, state: 'waiting', link: '/proposals/' + encodeURIComponent(id) });
  for (const id of run.environments || []) out.push({ kind: 'environment', title: 'Environment ' + id, state: 'waiting', link: '/environments' });
  for (const f of run.files || []) out.push({ kind: 'file', title: f.title || f.name, state: 'done', link: '' });
  for (const m of run.memFiles || []) out.push({ kind: 'memory', title: (m.action === 'delete' ? 'Removed ' : 'Wrote ') + m.path, state: m.pending ? 'waiting' : 'done', link: '' });
  return out;
}

/** Does the canvas open by itself? Only when there is something to show: a plain answer never opens it. */
export function canvasOpens(run) {
  return canvasItems(run).length > 0;
}
