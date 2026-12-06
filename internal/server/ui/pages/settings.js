// The Settings landing page: every setup page in one place, grouped by what it is for, with a search box and, where
// the hub already has the data, a state on the row (design notes 025 and 062). Daily work stays in the sidebar.
import { h, icon, mount, pageHeader } from '../lib/dom.js';
import { get } from '../lib/api.js';
import { session } from '../app.js';
import { visibleGroups, matchesSearch, settingState } from '../lib/settingsnav.js';

const TONE = { ok: 'pill-ok', warn: 'pill-wait', idle: 'pill-idle' };

/** A page that exists: a link with what it is for, and its state when known. */
function pageLink(i, data) {
  const st = settingState(i.path, data);
  return h('a', { href: '#' + i.path, class: 'flex items-start gap-3 rounded-lg px-3 py-2 hover:bg-slate-50 dark:hover:bg-slate-800', 'data-settings': i.path },
    i.icon ? h('span', { class: 'mt-0.5 rounded-lg bg-slate-100 p-1.5 text-slate-600 dark:bg-slate-800 dark:text-slate-300' }, icon(i.icon, 'size-4')) : null,
    h('div', { class: 'min-w-0 flex-1' },
      h('div', { class: 'flex flex-wrap items-center gap-2 text-sm font-medium' }, i.label, icon('chevron', 'size-3.5 text-slate-400'),
        st ? h('span', { class: TONE[st.tone] + ' ml-auto', 'data-state': st.tone }, st.text) : null),
      h('div', { class: 'muted text-xs' }, i.note)));
}

/** A page that is planned: shown dashed, with no link, so nothing looks clickable that is not. */
function plannedRow(i) {
  return h('div', { class: 'rounded-lg border border-dashed border-slate-300 px-3 py-2 dark:border-slate-700' },
    h('div', { class: 'flex items-center justify-between gap-2 text-sm font-medium text-slate-500' }, i.label, h('span', { class: 'pill-idle' }, 'Coming soon')),
    h('div', { class: 'muted text-xs' }, i.note));
}

function groupCard(g, data) {
  const rows = g.items.map(i => h('li', {}, i.planned ? plannedRow(i) : pageLink(i, data)));
  return h('section', { class: 'card card-pad', 'aria-label': g.title }, h('h2', { class: 'h-section mb-3' }, g.title), h('ul', { class: 'space-y-3' }, rows));
}

export async function settingsPage() {
  const data = { mcp: null, secrets: null };
  const groups = h('div', { class: 'grid gap-4 md:grid-cols-2 xl:grid-cols-3', id: 'settings-groups' });
  const search = h('input', { type: 'search', id: 'settings-search', class: 'input w-full max-w-md', placeholder: 'Search settings, for example slack or budget', 'aria-label': 'Search settings', autocomplete: 'off' });

  const draw = () => {
    const q = search.value;
    const shown = visibleGroups(session.role).map(g => ({ title: g.title, items: g.items.filter(i => matchesSearch(i, q)) })).filter(g => g.items.length);
    mount(groups, ...(shown.length ? shown.map(g => groupCard(g, data))
      : [h('p', { class: 'muted text-sm', id: 'settings-none' }, 'No setting matches "' + q.trim() + '". Try a shorter word.')]));
  };
  search.addEventListener('input', draw);
  draw();

  // The states fill in as they arrive; a role that may not read one just sees no state on that row.
  Promise.all([
    get('/v1/mcp-servers').then(r => { data.mcp = r.servers || []; }).catch(() => {}),
    get('/v1/secrets').then(r => { data.secrets = (r.secrets || []).length; }).catch(() => {}),
  ]).then(draw);

  return h('div', {},
    pageHeader('Settings', 'Set up what Forgeline connects to, who can use it and what is allowed. Day-to-day work is in the sidebar.'),
    h('div', { class: 'mb-4' }, search), groups);
}
