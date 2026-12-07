// My activity (design note 062, slice 6): what you did, and what the assistant did as you, newest first. Read from the audit
// log, only your own events. There is no Undo here yet.
import { h, icon, mount, pageHeader, relTime, absTime, emptyState, spinner, errorBox } from '../lib/dom.js';
import { get } from '../lib/api.js';
import { describeAction, groupByDay } from '../lib/activity.js';

export async function activityPage() {
  const el = h('div', {});
  mount(el, pageHeader('My activity', ''), spinner());
  let events = [], next = '';
  const list = h('div', { id: 'activity-list', class: 'space-y-5' });
  const more = h('button', { type: 'button', class: 'btn-secondary hidden', id: 'activity-more' }, 'Show older');
  async function load(before) {
    const r = await get('/v1/activity?limit=50' + (before ? '&before=' + encodeURIComponent(before) : ''));
    events = events.concat(r.events); next = r.next;
    mount(list, groupByDay(events).map(d => h('section', { 'data-day': d.key },
      h('h2', { class: 'h-section mb-2' }, d.label),
      h('ul', { class: 'card divide-y divide-slate-100 dark:divide-slate-800' }, d.events.map(e => h('li', { class: 'flex items-start gap-3 px-4 py-2.5 text-sm', 'data-event': e.id },
        icon(e.allowed ? 'check' : 'alert', 'mt-0.5 size-4 shrink-0 ' + (e.allowed ? 'text-emerald-600' : 'text-rose-600')),
        h('div', { class: 'min-w-0 flex-1' }, h('div', { class: 'font-medium' }, describeAction(e.action)),
          h('div', { class: 'muted truncate text-xs' }, [e.target, e.detail].filter(Boolean).join(' · '))),
        h('span', { class: 'muted shrink-0 text-xs', title: absTime(e.time) }, relTime(e.time))))))));
    more.classList.toggle('hidden', !next);
  }
  more.onclick = async () => { more.disabled = true; try { await load(next); } finally { more.disabled = false; } };
  try { await load(''); } catch (e) { return mount(el, pageHeader('My activity', ''), errorBox(e.message)); }
  mount(el, pageHeader('My activity', 'What you did, and what the assistant did as you, newest first. Only your own events are here; an administrator reads everyone\'s in the audit log.'),
    events.length ? [list, h('div', { class: 'mt-4' }, more)] : emptyState('list', 'Nothing yet', 'What you and the assistant do is listed here.'));
  return el;
}
