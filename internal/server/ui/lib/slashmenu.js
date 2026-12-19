import { h, mount } from './dom.js';
import { get, atLeast } from './api.js';
import { buildItems, filterItems, slashQuery, SLASH_TABS } from './slash.js';

const TILE = { agent: 'bg-violet-600', skill: 'bg-teal-700', mcp: 'bg-sky-700', command: 'bg-slate-600' };
const MARK = { agent: 'A', skill: 'S', mcp: 'M', command: '+' };

/**
 * Type "/" first in the message box and a menu opens above it: agents, skills, MCP servers and commands. Arrow keys move,
 * Tab or Enter writes the sentence that asks for it, Escape closes. What is on offer is read from the server when the menu
 * first opens, so it is what is configured now, never a fixed list.
 */
export function attachSlashMenu(input, form, role) {
  let items = null, loading = null, tab = 'all', sel = 0, shown = [];
  const box = h('div', { class: 'absolute inset-x-3 bottom-full z-20 mb-2 hidden overflow-hidden rounded-xl border border-slate-200 bg-white shadow-xl dark:border-slate-700 dark:bg-slate-900', id: 'slash-menu', role: 'listbox', 'aria-label': 'Agents, skills, MCP servers and commands' });
  form.classList.add('relative');
  form.append(box);

  const load = () => loading ||= Promise.all([
    get('/v1/ai/agents').then(r => r.agents).catch(() => []),
    get('/v1/ai/skills').then(r => r.skills).catch(() => []),
    atLeast(role, 'admin') ? get('/v1/mcp-servers').then(r => r.servers).catch(() => []) : [],
  ]).then(([agents, skills, servers]) => { items = buildItems({ agents, skills, servers }); });

  const open = () => !box.classList.contains('hidden');
  const close = () => { box.classList.add('hidden'); input.removeAttribute('aria-activedescendant'); };
  function choose(item) {
    input.value = item.insert; close();
    input.focus(); input.setSelectionRange(input.value.length, input.value.length);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  }
  function draw(query) {
    shown = filterItems(items, query, tab);
    sel = Math.min(sel, Math.max(shown.length - 1, 0));
    box.classList.remove('hidden');
    mount(box,
      h('div', { class: 'flex flex-wrap gap-1 border-b border-slate-100 p-2 dark:border-slate-800' }, SLASH_TABS.map(([id, label]) => h('button', { type: 'button', 'data-slash-tab': id, 'aria-pressed': String(tab === id),
        class: 'rounded-full px-2.5 py-0.5 text-xs ' + (tab === id ? 'bg-brand-50 font-semibold text-brand-700 dark:bg-brand-500/15 dark:text-brand-200' : 'muted hover:bg-slate-100 dark:hover:bg-slate-800'),
        onmousedown: (e) => { e.preventDefault(); tab = id; sel = 0; draw(query); } }, label))),
      shown.length ? h('div', { class: 'max-h-72 overflow-y-auto p-1.5' }, shown.map((it, n) => h('button', { type: 'button', role: 'option', id: 'slash-' + n, 'data-slash-item': it.key, 'aria-selected': String(n === sel),
        class: 'flex w-full items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-left ' + (n === sel ? 'bg-brand-50 dark:bg-brand-500/10' : 'hover:bg-slate-50 dark:hover:bg-slate-800'),
        onmousedown: (e) => { e.preventDefault(); choose(it); }, onmousemove: () => { if (sel !== n) { sel = n; draw(query); } } },
        h('span', { class: 'flex size-7 shrink-0 items-center justify-center rounded-lg text-xs font-bold text-white ' + TILE[it.kind], 'aria-hidden': 'true' }, it.kind === 'agent' ? it.title.split(/\s+/).slice(0, 2).map(w => w[0]).join('').toUpperCase() : MARK[it.kind]),
        h('span', { class: 'min-w-0 flex-1' }, h('span', { class: 'block truncate text-sm font-medium' }, it.label), h('span', { class: 'muted block truncate text-xs' }, it.desc)),
        h('span', { class: 'muted shrink-0 text-xs' }, SLASH_TABS.find(t => t[0] === it.kind)[1].replace(/s$/, ''))))) : h('p', { class: 'muted p-4 text-sm', id: 'slash-empty' }, query ? 'Nothing matches “/' + query + '”.' : 'Nothing here yet.'),
      h('div', { class: 'muted flex gap-3 border-t border-slate-100 px-3 py-1.5 text-[11px] dark:border-slate-800' }, h('span', {}, '↑ ↓ move'), h('span', {}, 'Tab or Enter choose'), h('span', {}, 'Esc close')));
    if (shown.length) input.setAttribute('aria-activedescendant', 'slash-' + sel);
    box.querySelector('[aria-selected=true]')?.scrollIntoView({ block: 'nearest' });
  }
  async function refresh() {
    const q = slashQuery(input.value);
    if (q === null) return close();
    await load();
    if (slashQuery(input.value) === q) draw(q);
  }
  input.addEventListener('input', refresh);
  input.addEventListener('blur', () => setTimeout(close, 100));
  // Registered before the message box's own Enter handler, so a choice is not sent as a question.
  input.addEventListener('keydown', (e) => {
    if (!open() || !items) return;
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); return close(); }
    if (!shown.length) return;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); sel = (sel + (e.key === 'ArrowDown' ? 1 : shown.length - 1)) % shown.length; draw(slashQuery(input.value) ?? ''); }
    else if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) { e.preventDefault(); e.stopImmediatePropagation(); choose(shown[sel]); }
  });
}
