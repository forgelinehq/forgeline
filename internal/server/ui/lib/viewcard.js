// Forgeline web console: draws a view the assistant answered with (design note 065). The server checked the spec and sent
// the rows; every value here becomes a text node through h(), and links are checked again by linkFor.
import { h, mount, icon } from './dom.js';
import {
  cellText, toneOf, filterRows, sortRows, groupRows, isDim, linkFor, chartBars, columnAs, kindOf, searchFields, sourceLabel, fmtNumber, timeOf,
} from './views.js';

const TONE_BADGE = {
  red: 'bg-rose-100 text-rose-800 dark:bg-rose-500/15 dark:text-rose-200',
  orange: 'bg-amber-100 text-amber-900 dark:bg-amber-500/15 dark:text-amber-200',
  green: 'bg-emerald-100 text-emerald-800 dark:bg-emerald-500/15 dark:text-emerald-200',
  blue: 'bg-sky-100 text-sky-800 dark:bg-sky-500/15 dark:text-sky-200',
  slate: 'bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300',
};
const TONE_DOT = { red: 'bg-rose-500', orange: 'bg-amber-500', green: 'bg-emerald-500', blue: 'bg-sky-500', slate: 'bg-slate-400' };

/** A link that opens in a new tab and shows where it goes. */
function outLink(href, children, cls) {
  let host = '';
  try { host = new URL(href).host; } catch { /* linkFor only returns parsed addresses */ }
  return h('a', { href, target: '_blank', rel: 'noopener noreferrer', title: 'Opens ' + host, class: cls }, children);
}

/** One cell of a list row or a table, drawn the way its column says. */
function cell(view, row, col, now, dim) {
  const as = columnAs(view, col);
  const v = row[col.field];
  const text = cellText(v, as, now);
  const href = linkFor(row, col);
  if (as === 'link') return href ? outLink(href, [icon('external', 'size-3.5'), h('span', { class: 'sr-only' }, 'Open')], 'inline-flex text-brand-700 hover:text-brand-900 dark:text-brand-300') : null;
  if (text === '') return h('span', { class: 'muted text-xs' }, '–');
  let node;
  switch (as) {
    case 'badge': node = h('span', { class: 'inline-block min-w-16 rounded-md px-1.5 py-0.5 text-center text-[11px] font-semibold ' + TONE_BADGE[toneOf(v)] }, text); break;
    case 'chip': node = h('span', { class: 'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border border-slate-200 px-2 py-0.5 text-xs dark:border-slate-700' }, h('span', { class: 'size-1.5 rounded-full ' + TONE_DOT[toneOf(v)], 'aria-hidden': 'true' }), text); break;
    case 'id': node = h('span', { class: 'whitespace-nowrap font-mono text-xs' }, text); break;
    case 'title': node = h('span', { class: 'font-medium' }, text); break;
    case 'age': node = h('span', { class: 'whitespace-nowrap text-xs ' + (dim ? 'text-rose-700 dark:text-rose-300' : 'muted'), title: String(v) }, text); break;
    case 'number': case 'money': node = h('span', { class: 'whitespace-nowrap tabular-nums' }, text); break;
    default: node = h('span', { class: 'muted text-xs' }, text);
  }
  return href ? outLink(href, node, 'hover:underline') : node;
}

function statsRow(view) {
  if (!view.stats || !view.stats.length) return null;
  // Whole class names, so the stylesheet generator finds them.
  const cols = ['grid-cols-1', 'grid-cols-2', 'grid-cols-2 sm:grid-cols-3', 'grid-cols-2 sm:grid-cols-4'][Math.min(view.stats.length, 4) - 1];
  return h('div', { class: 'grid gap-px border-b border-slate-200 bg-slate-200 dark:border-slate-700 dark:bg-slate-700 ' + cols, 'data-view-stats': '' },
    view.stats.map(s => h('div', { class: 'bg-white px-4 py-2.5 dark:bg-slate-900' },
      h('div', { class: 'text-xl font-bold tabular-nums' }, fmtNumber(s.value, s.as === 'money')),
      h('div', { class: 'muted text-xs' }, s.label))));
}

// Fixed widths for the columns that sit beside the title, so titles start in one line whatever the key's length.
const LIST_CELL = { title: 'min-w-0 flex-1 basis-48', id: 'w-28 shrink-0', badge: 'w-20 shrink-0', age: 'w-20 shrink-0 text-right', date: 'w-24 shrink-0 text-right' };

/** A list: rows in groups, each row its columns in one line that wraps on a narrow panel. */
function listBody(view, rows, st, now) {
  const order = st.group ? ((view.fields || []).find(f => f.name === st.group) || {}).values || [] : [];
  const groups = groupRows(rows, st.group, order);
  return h('div', { class: 'divide-y divide-slate-100 dark:divide-slate-800' }, groups.map(g => h('div', { 'data-view-group': g.name },
    g.name ? h('div', { class: 'flex items-center gap-2 px-4 pb-1 pt-3 text-[11px] font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400' },
      h('span', {}, g.name), h('span', { class: 'rounded-full bg-slate-100 px-2 text-slate-600 dark:bg-slate-800 dark:text-slate-300' }, String(g.rows.length))) : null,
    g.rows.map(r => {
      const dim = isDim(r, view.dim, now);
      return h('div', { class: 'flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2 hover:bg-slate-50 dark:hover:bg-slate-800/40' + (dim ? ' opacity-60' : ''), 'data-view-row': '' },
        view.columns.map(c => {
          const as = columnAs(view, c);
          return h('div', { class: LIST_CELL[as] || 'shrink-0' }, cell(view, r, c, now, dim));
        }));
    }))));
}

/** A table whose headings sort it. */
function tableBody(view, rows, st, now, redraw) {
  return h('div', { class: 'overflow-x-auto' }, h('table', { class: 'w-full border-collapse text-sm' },
    h('thead', { class: 'bg-slate-50 dark:bg-slate-800/60' }, h('tr', {}, view.columns.map(c => {
      const on = st.sort === c.field;
      const right = ['number', 'money'].includes(columnAs(view, c));
      return h('th', { scope: 'col', class: 'whitespace-nowrap px-3 py-2 text-xs font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400 ' + (right ? 'text-right' : 'text-left'), 'aria-sort': on ? (st.desc ? 'descending' : 'ascending') : 'none' },
        h('button', { type: 'button', class: 'inline-flex items-center gap-1 hover:text-slate-900 dark:hover:text-white', onclick: () => { st.desc = on ? !st.desc : false; st.sort = c.field; redraw(); } },
          c.label || c.field, on ? icon(st.desc ? 'down' : 'up', 'size-3') : null));
    }))),
    h('tbody', { class: 'divide-y divide-slate-100 dark:divide-slate-800' }, rows.map(r => {
      const dim = isDim(r, view.dim, now);
      return h('tr', { class: dim ? 'opacity-60' : '', 'data-view-row': '' }, view.columns.map(c =>
        h('td', { class: 'px-3 py-2 align-top ' + (['number', 'money'].includes(columnAs(view, c)) ? 'text-right' : '') }, cell(view, r, c, now, dim))));
    }))));
}

/** Rows in time order, oldest first, each with its time. */
function timelineBody(view, rows, now) {
  const sorted = sortRows(rows, view.time, false);
  const others = view.columns.filter(c => c.field !== view.time);
  return h('ol', { class: 'space-y-2.5 px-4 py-3' }, sorted.map(r => {
    const t = timeOf(r[view.time]);
    const when = Number.isNaN(t) ? String(r[view.time] ?? '') : new Date(t).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
    return h('li', { class: 'flex gap-3', 'data-view-row': '' },
      h('span', { class: 'mt-1.5 size-2 shrink-0 rounded-full bg-brand-500', 'aria-hidden': 'true' }),
      h('span', { class: 'w-28 shrink-0 font-mono text-xs muted' }, when),
      h('div', { class: 'flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1' }, others.map(c => cell(view, r, c, now, false))));
  }));
}

/** One record's fields as a list of names and values. */
function detailBody(view, now) {
  const r = (view.rows || [])[0] || {};
  return h('dl', { class: 'grid grid-cols-[minmax(0,10rem)_1fr] gap-x-4 gap-y-2 px-4 py-3 text-sm' }, view.columns.map(c => [
    h('dt', { class: 'muted text-xs' }, c.label || c.field),
    h('dd', { class: 'min-w-0 break-words' }, cell(view, r, c, now, false))]));
}

/** Horizontal bars. Each bar is a small SVG stretched to its row, so its length needs no inline style (the CSP allows none). */
function chartBody(view, rows) {
  const bars = chartBars(rows, view.chart);
  if (!bars.length) return h('p', { class: 'muted px-4 py-3 text-sm' }, 'Nothing to chart.');
  const top = Math.max(...bars.map(b => b.value), 0) || 1;
  const money = view.chart.as === 'money';
  return h('div', { class: 'grid grid-cols-[minmax(0,12rem)_1fr_auto] items-center gap-x-3 gap-y-1.5 px-4 py-3 text-sm', role: 'img', 'aria-label': (view.title || 'Chart') + ': ' + bars.map(b => b.label + ' ' + fmtNumber(b.value, money)).join(', ') },
    bars.map(b => [
      h('span', { class: 'truncate', title: b.label, 'aria-hidden': 'true' }, b.label),
      h('svg', { viewBox: '0 0 100 10', preserveAspectRatio: 'none', class: 'h-3 w-full', 'aria-hidden': 'true' },
        h('rect', { x: '0', y: '0', width: String(Math.max(0.5, (b.value / top) * 100)), height: '10', rx: '1', class: 'fill-brand-500' })),
      h('span', { class: 'muted text-right text-xs tabular-nums', 'aria-hidden': 'true' }, fmtNumber(b.value, money))]));
}

/** What a list can be grouped by: the fields the model named, then every other status-like column. */
function groupChoices(view) {
  const out = [...(view.groupBy || [])];
  for (const c of view.columns || []) if (kindOf(view, c.field) === 'enum' && !out.includes(c.field)) out.push(c.field);
  return out.slice(0, 5);
}

/**
 * A view as a card. `send(text)` sends an action's words as the person's next message. `now` is for tests.
 * A view the server refused is a short note; the answer's text is still there.
 */
export function viewCard(view, { send, now = Date.now() } = {}) {
  if (!view || view.error) {
    return h('p', { class: 'muted text-xs', 'data-view-error': '' }, 'This view could not be drawn' + (view && view.error ? ': ' + view.error : '.'));
  }
  const kind = view.view;
  const st = { group: (view.groupBy || [])[0] || '', q: '', hideDim: false, sort: view.sort ? view.sort.field : '', desc: !!(view.sort && view.sort.desc) };
  const body = h('div', {});
  const toolbar = h('div', {});
  const all = view.rows || [];
  const searchable = searchFields(view);

  function redraw() {
    let rows = filterRows(all, st.q, searchable);
    if (st.hideDim) rows = rows.filter(r => !isDim(r, view.dim, now));
    rows = sortRows(rows, st.sort, st.desc);
    let content;
    if (kind === 'list') content = listBody(view, rows, st, now);
    else if (kind === 'table') content = tableBody(view, rows, st, now, redraw);
    else if (kind === 'timeline') content = timelineBody(view, rows, now);
    else if (kind === 'detail') content = detailBody(view, now);
    else if (kind === 'chart') content = chartBody(view, rows);
    else content = null;
    const none = ['list', 'table', 'timeline'].includes(kind) && !rows.length && all.length;
    mount(body, none ? h('p', { class: 'muted px-4 py-3 text-sm' }, 'Nothing matches.') : content);
    drawToolbar();
  }

  function drawToolbar() {
    if (!['list', 'table', 'timeline'].includes(kind) || all.length < 2) { mount(toolbar); return; }
    const groups = kind === 'list' ? groupChoices(view) : [];
    const seg = (label, on, pick) => h('button', { type: 'button', class: 'rounded-md px-2.5 py-1 text-xs ' + (on ? 'bg-brand-600 text-white' : 'text-slate-600 hover:text-slate-900 dark:text-slate-300 dark:hover:text-white'), 'aria-pressed': on ? 'true' : 'false', onclick: pick }, label);
    const field = (f) => { const c = (view.columns || []).find(x => x.field === f); return (c && c.label) || f.charAt(0).toUpperCase() + f.slice(1); };
    mount(toolbar, h('div', { class: 'flex flex-wrap items-center gap-2 border-b border-slate-200 px-4 py-2 dark:border-slate-700', 'data-view-toolbar': '' },
      groups.length ? [h('span', { class: 'muted text-xs' }, 'Group by'),
        h('div', { class: 'flex rounded-lg border border-slate-200 p-0.5 dark:border-slate-700', role: 'group', 'aria-label': 'Group by' },
          groups.map(g => seg(field(g), st.group === g, () => { st.group = g; redraw(); })),
          seg('None', !st.group, () => { st.group = ''; redraw(); }))] : null,
      view.dim ? h('label', { class: 'flex items-center gap-1.5 text-xs' }, h('input', { type: 'checkbox', checked: st.hideDim, class: 'accent-brand-600', onchange: (e) => { st.hideDim = e.target.checked; redraw(); } }), 'Hide older than ' + view.dim.olderThanDays + ' days') : null,
      all.length > 6 ? h('input', { type: 'search', class: 'input ml-auto h-8 min-w-0 flex-1 basis-40 text-xs', placeholder: 'Filter…', 'aria-label': 'Filter rows', value: st.q, oninput: (e) => { st.q = e.target.value; const keep = e.target.selectionStart; redraw(); const again = toolbar.querySelector('input[type=search]'); if (again) { again.focus(); again.setSelectionRange(keep, keep); } } }) : null));
  }

  redraw();
  const shown = all.length;
  const sub = [sourceLabel(view.source), view.total ? view.total + (view.total === 1 ? ' row' : ' rows') : '', view.total > shown && shown ? 'showing ' + shown : ''].filter(Boolean).join(' · ');
  return h('section', { class: 'overflow-hidden rounded-xl border border-slate-200 bg-white dark:border-slate-700 dark:bg-slate-900', 'data-view': kind },
    h('div', { class: 'flex items-center gap-3 border-b border-slate-200 px-4 py-2.5 dark:border-slate-700' },
      h('span', { class: 'flex size-7 shrink-0 items-center justify-center rounded-lg bg-brand-50 text-brand-700 dark:bg-brand-500/15 dark:text-brand-200' }, icon(kind === 'chart' ? 'usage' : kind === 'timeline' ? 'clock' : kind === 'detail' ? 'info' : 'list', 'size-4')),
      h('div', { class: 'min-w-0' }, h('div', { class: 'truncate text-sm font-semibold' }, view.title || 'Results'), sub ? h('div', { class: 'muted truncate text-xs' }, sub) : null)),
    statsRow(view),
    toolbar,
    body,
    view.actions && view.actions.length && send ? h('div', { class: 'flex flex-wrap gap-2 border-t border-slate-200 bg-slate-50 px-4 py-2.5 dark:border-slate-700 dark:bg-slate-800/40', 'data-view-actions': '' },
      view.actions.map((a, i) => h('button', { type: 'button', class: i === 0 ? 'btn-primary btn-sm' : 'btn-secondary btn-sm', onclick: () => send(a) }, a))) : null);
}

/**
 * The codeBlock hook for an answer: its n-th ```forgeline-view block becomes the n-th view. A block with no view yet (the
 * answer is still arriving) shows that it is being drawn; other code blocks go to `fallback`.
 */
export function viewBlocks(views, fallback, { send, cache } = {}) {
  let n = 0;
  return (b) => {
    if (b.lang !== 'forgeline-view') return fallback ? fallback(b) : null;
    const i = n++;
    const v = (views || [])[i];
    if (!v) return h('p', { class: 'muted text-xs', 'data-view-pending': '' }, 'Drawing a view…');
    if (cache) {
      if (!cache.has(v)) cache.set(v, viewCard(v, { send }));
      return cache.get(v);
    }
    return viewCard(v, { send });
  };
}

