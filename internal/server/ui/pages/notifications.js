// Security › Notifications: changes people made that administrators need to know about, and where the alerts are sent
// (design note 056). A destructive change is written here before it runs.
import { h, mount, pageHeader, relTime, absTime, emptyState, spinner, errorBox, toast, confirmDialog } from '../lib/dom.js';
import { get, post, put, del } from '../lib/api.js';
import { session } from '../app.js';

const KIND = { destructive: ['pill-bad', 'Destructive'], notable: ['pill-wait', 'Worth knowing'], report: ['pill-idle', 'Report'] };
const STATE = { planned: 'Running', done: 'Done', failed: 'Failed', finished: 'Finished', stopped: 'Stopped' };
const DELIVERY = { sent: 'Sent to chat', undelivered: 'Not delivered', off: 'List only' };

function chatCard(st, reload) {
  const url = h('input', { id: 'notify-url', class: 'input w-full max-w-xl', type: 'url', autocomplete: 'off', placeholder: 'https://hooks.slack.com/services/…', 'aria-label': 'Chat address' });
  const save = h('button', { type: 'button', class: 'btn-secondary', id: 'notify-save', onclick: async () => {
    save.disabled = true;
    try { await put('/v1/notifications/webhook', { url: url.value.trim() }); toast('Alerts will be sent to that chat', 'ok'); reload(); }
    catch (e) { toast(e.message, 'error'); save.disabled = false; }
  } }, st.webhook ? 'Replace address' : 'Save address');
  const test = h('button', { type: 'button', class: 'btn-ghost', id: 'notify-test', onclick: async () => {
    test.disabled = true;
    try { await post('/v1/notifications/webhook/test'); toast('Test message sent', 'ok'); } catch (e) { toast(e.message, 'error'); }
    test.disabled = false;
  } }, 'Send a test');
  const remove = h('button', { type: 'button', class: 'btn-ghost', id: 'notify-remove', onclick: async () => {
    if (!await confirmDialog({ title: 'Stop sending alerts to chat?', danger: true, confirmLabel: 'Remove address', body: 'Changes are still listed here; only the chat messages stop.' })) return;
    try { await del('/v1/notifications/webhook'); reload(); } catch (e) { toast(e.message, 'error'); }
  } }, 'Remove');
  return h('section', { class: 'card card-pad', id: 'notify-chat' },
    h('h2', { class: 'text-base font-semibold' }, 'Chat'),
    h('p', { class: 'muted mt-1 text-sm' }, 'Paste the incoming-webhook address of a Slack or Microsoft Teams channel. A message says who, what, where and how serious; it never holds a secret or what a command printed. The address is kept in the vault and is not shown again.'),
    h('p', { class: 'mt-2 text-sm', id: 'notify-state' }, st.webhook ? 'An address is set.' : 'No address is set: alerts are only listed on this page.'),
    h('div', { class: 'mt-3 flex flex-wrap items-center gap-2' }, url, save, st.webhook && test, st.webhook && remove));
}

function table(list) {
  if (!list.length) return emptyState('audit', 'Nothing to report', 'When someone changes something an administrator should know about, it appears here first.');
  return h('div', { class: 'card overflow-x-auto' }, h('table', { class: 'tbl', id: 'notify-table' },
    h('thead', {}, h('tr', {}, ['When', 'Who', 'What', 'Where', 'Kind', 'Result', 'Chat'].map(x => h('th', {}, x)))),
    h('tbody', {}, list.map(n => {
      const [cls, label] = KIND[n.kind] || ['pill-idle', n.kind];
      return h('tr', { class: n.unread ? 'font-semibold' : '', 'data-unread': n.unread ? '1' : '0' },
        h('td', { class: 'whitespace-nowrap text-sm', title: absTime(n.time) }, relTime(n.time)),
        h('td', {}, n.who),
        h('td', { class: n.link ? 'text-sm' : 'font-mono text-xs break-all' }, n.link ? h('a', { class: 'hover:underline', href: '#' + n.link }, n.what) : n.what),
        h('td', { class: 'text-sm' }, n.account || '', n.region && h('span', { class: 'muted' }, ' · ' + n.region)),
        h('td', {}, h('span', { class: cls }, label)),
        h('td', { class: 'text-sm' }, STATE[n.status] || n.status),
        h('td', { class: 'text-sm', title: n.problem || '' }, DELIVERY[n.delivery] || n.delivery, n.delivery === 'undelivered' && n.problem && h('div', { class: 'muted text-xs' }, n.problem)));
    }))));
}

export async function notificationsPage() {
  const el = h('div', {});
  async function load() {
    let r;
    try { r = await get('/v1/notifications'); } catch (e) { return mount(el, errorBox(e.message)); }
    const list = r.notices.map(n => ({ ...n, unread: !(n.read_by || []).includes(session.name) }));
    mount(el,
      pageHeader('Notifications', 'What your scheduled teams and workflows found, and changes people made that you need to know about. Destructive changes are written here before they run.',
        r.unread > 0 && h('button', { type: 'button', class: 'btn-secondary', id: 'notify-read', onclick: async () => { await post('/v1/notifications/read'); load(); } }, 'Mark all as seen')),
      h('div', { class: 'space-y-6' }, chatCard(r, load), table(list)));
  }
  mount(el, spinner());
  load();
  return el;
}
