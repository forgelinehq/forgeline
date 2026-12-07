// My connections (design note 062, slice 5): the servers an administrator lets people sign in to with their own account.
// A person's own sign-in is used when they ask the assistant, never by an agent, a schedule or a runbook, and is
// unreadable by others, administrators included. This page shows only whether you are connected: no account, no token.
import { h, icon, mount, pageHeader, relTime, emptyState, spinner, errorBox, notice, toast } from '../lib/dom.js';
import { get, post } from '../lib/api.js';

const RESULTS = {
  ok: ['ok', 'Connected. The assistant now acts as you on this service.'],
  expired: ['warn', 'That sign-in took too long or was already used. Press Connect to try again.'],
  refused: ['warn', 'The service refused the sign-in. Nothing was connected.'],
  failed: ['warn', 'The sign-in could not be finished. Nothing was connected.'],
};

export async function myConnectionsPage({ query } = {}) {
  const el = h('div', {});
  async function load() {
    mount(el, pageHeader('My connections', ''), spinner());
    let rows;
    try { rows = await get('/v1/my-connections'); } catch (e) { return mount(el, pageHeader('My connections', ''), errorBox(e.message)); }
    const result = RESULTS[query?.signin];
    mount(el,
      pageHeader('My connections', 'Sign in to a service with your own account. The assistant then sees and does only what you may, and it is shown as you there. Agents, schedules and runbooks never use it.'),
      result ? notice(result[0], result[1] + (query?.why ? ' Reason: ' + query.why : '')) : null,
      rows.length ? h('div', { class: 'card divide-y divide-slate-100 dark:divide-slate-800', id: 'my-connections' }, rows.map(c => h('div', { class: 'flex flex-wrap items-center gap-3 px-4 py-3', 'data-connection': c.id },
        h('div', { class: 'min-w-0 flex-1' }, h('div', { class: 'font-medium' }, c.name),
          h('div', { class: 'muted text-xs' }, c.linked ? 'Connected ' + relTime(c.linked_at) : c.identity === 'personal' ? 'Needs your own account to be used' : 'Optional: the shared connection is used until you connect yours')),
        c.linked ? h('span', { class: 'pill-ok' }, 'Connected') : h('span', { class: 'pill-wait' }, 'Not connected'),
        c.linked
          ? h('button', { class: 'btn-secondary btn-sm', type: 'button', 'data-disconnect': c.id, onclick: async () => {
            try { await post('/v1/mcp-servers/' + encodeURIComponent(c.id) + '/oauth/disconnect-mine'); toast('Disconnected', 'ok'); load(); } catch (e) { toast(e.message, 'error'); } } }, 'Disconnect')
          : h('button', { class: 'btn-primary btn-sm', type: 'button', 'data-connect': c.id, onclick: async () => {
            try { const r = await post('/v1/mcp-servers/' + encodeURIComponent(c.id) + '/oauth/start-mine'); location.href = r.url; } catch (e) { toast(e.message, 'error'); } } }, icon('plug', 'size-3.5'), 'Connect'))))
      : emptyState('plug', 'Nothing to connect yet', 'An administrator chooses which services people may sign in to with their own account, under Settings › Connectors.'));
  }
  await load();
  return el;
}
