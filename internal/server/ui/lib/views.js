// Forgeline web console: the data side of the views the assistant answers with (design note 065). No imports and no DOM,
// so it runs under Node in tests. Drawing is in viewcard.js.

const DAY = 86400000;

/** Milliseconds since the epoch for a date value, or NaN. */
export function timeOf(v) {
  if (typeof v !== 'string' || v.length < 10) return NaN;
  // Jira writes the zone as +0000; Date wants +00:00.
  const s = v.replace(/([+-]\d\d)(\d\d)$/, '$1:$2');
  return Date.parse(s);
}

/** Whole days since a date, or null. */
export function ageDays(v, now = Date.now()) {
  const t = timeOf(v);
  return Number.isNaN(t) ? null : Math.floor((now - t) / DAY);
}

/** "today", "3d ago", "4mo ago", "2y ago". */
export function ageText(v, now = Date.now()) {
  const d = ageDays(v, now);
  if (d === null) return String(v ?? '');
  if (d < 1) return 'today';
  if (d < 30) return d + 'd ago';
  if (d < 365) return Math.round(d / 30) + 'mo ago';
  return Math.round(d / 365) + 'y ago';
}

/** A number as people read it: 1,234 or 12.5; money with two places and a dollar sign. */
export function fmtNumber(v, money = false) {
  if (typeof v !== 'number' || !Number.isFinite(v)) return String(v ?? '');
  if (money) return '$' + v.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
  return v.toLocaleString('en-US', { maximumFractionDigits: 2 });
}

/** The text a cell shows for a value and its column kind. */
export function cellText(v, as, now = Date.now()) {
  if (v === undefined || v === null || v === '') return '';
  if (as === 'age') return ageText(v, now);
  if (as === 'date') { const t = timeOf(v); return Number.isNaN(t) ? String(v) : new Date(t).toISOString().slice(0, 10); }
  if (as === 'money') return fmtNumber(v, true);
  if (typeof v === 'number') return fmtNumber(v);
  if (typeof v === 'boolean') return v ? 'yes' : 'no';
  return String(v);
}

// Words that say how serious or how far along something is. The first list that matches wins.
const TONES = [
  ['red', /^(critical|blocker|highest|urgent|p0|sev ?1|fail(ed|ure)?|error|alarm|down|denied|rejected|unhealthy|stopped)$/],
  ['orange', /^(major|high|p1|sev ?2|warning|degraded|changes requested|insufficient_data|blocked)$/],
  ['green', /^(done|closed|resolved|merged|success(ful)?|succeeded|ok|passed|approved|running|available|active|healthy|completed?)$/],
  ['blue', /^(in progress|in review|ready for review|review|open|medium|p2|pending|queued|starting|creating|updating)$/],
];

/** red, orange, green, blue or slate for a status, a priority or a severity. */
export function toneOf(v) {
  const s = String(v ?? '').trim().toLowerCase();
  for (const [tone, re] of TONES) if (re.test(s)) return tone;
  return 'slate';
}

/** Rows whose text has every word of the query, in any of the given fields. */
export function filterRows(rows, q, fields) {
  const words = String(q || '').toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return rows;
  return rows.filter(r => {
    const text = fields.map(f => String(r[f] ?? '')).join(' ').toLowerCase();
    return words.every(w => text.includes(w));
  });
}

/** Rows sorted by a field: numbers and dates by value, text alphabetically. Missing values go last. */
export function sortRows(rows, field, desc = false) {
  if (!field) return rows;
  const key = (r) => {
    const v = r[field];
    if (typeof v === 'number') return v;
    const t = timeOf(v);
    return Number.isNaN(t) ? (v === undefined || v === null ? null : String(v).toLowerCase()) : t;
  };
  return rows.slice().sort((a, b) => {
    const x = key(a), y = key(b);
    if (x === null && y === null) return 0;
    if (x === null) return 1;
    if (y === null) return -1;
    const c = x < y ? -1 : x > y ? 1 : 0;
    return desc ? -c : c;
  });
}

/**
 * Rows in groups by a field's value: `[{ name, rows }]`, in the order the field lists its values (an enum's most common
 * first), then any other value, then rows with no value as "(none)".
 */
export function groupRows(rows, field, order = []) {
  if (!field) return [{ name: '', rows }];
  const by = new Map();
  for (const r of rows) {
    const k = r[field] === undefined || r[field] === null || r[field] === '' ? '(none)' : String(r[field]);
    if (!by.has(k)) by.set(k, []);
    by.get(k).push(r);
  }
  const names = [...order.filter(n => by.has(n)), ...[...by.keys()].filter(n => !order.includes(n) && n !== '(none)')];
  if (by.has('(none)')) names.push('(none)');
  return names.map(name => ({ name, rows: by.get(name) }));
}

/** Is a row older than the view's dim rule? */
export function isDim(row, dim, now = Date.now()) {
  if (!dim || !dim.field || !dim.olderThanDays) return false;
  const d = ageDays(row[dim.field], now);
  return d !== null && d > dim.olderThanDays;
}

/**
 * The address a cell links to, or ''. A column links to a url field or an https template with {field}s. The server
 * checked the spec; this checks the result again: https only, no user part, and the host is the template's own.
 */
export function linkFor(row, col) {
  if (!col || !col.link) return '';
  let href;
  if (/^https:\/\//.test(col.link)) {
    href = col.link.replace(/\{([A-Za-z0-9_.-]{1,40})\}/g, (_, f) => encodeURIComponent(String(row[f] ?? '')));
    let tpl, out;
    try { tpl = new URL(col.link.replace(/\{[^}]*\}/g, 'x')); out = new URL(href); } catch { return ''; }
    if (out.host !== tpl.host) return '';
  } else {
    href = String(row[col.link] ?? '');
  }
  let u;
  try { u = new URL(href); } catch { return ''; }
  if (u.protocol !== 'https:' || u.username || u.password) return '';
  return u.href;
}

/**
 * Bars for a chart: `[{ label, value }]`, biggest first, at most `max`. With no y field each bar counts rows; otherwise it
 * adds up y for each label.
 */
export function chartBars(rows, chart, max = 12) {
  if (!chart || !chart.x) return [];
  const sums = new Map();
  for (const r of rows) {
    const k = String(r[chart.x] ?? '(none)');
    const add = chart.y ? (typeof r[chart.y] === 'number' ? r[chart.y] : 0) : 1;
    sums.set(k, (sums.get(k) || 0) + add);
  }
  return [...sums].map(([label, value]) => ({ label, value: Math.round(value * 100) / 100 }))
    .sort((a, b) => b.value - a.value).slice(0, max);
}

/** The kind of a field, from the view's field list. */
export function kindOf(view, field) {
  const f = (view.fields || []).find(x => x.name === field);
  return f ? f.kind : '';
}

/** How a column shows its value when the model did not say: from the field's kind. */
export function columnAs(view, col) {
  if (col.as) return col.as;
  return { title: 'title', id: 'id', enum: 'chip', date: 'age', number: 'number', url: 'link', bool: 'text' }[kindOf(view, col.field)] || 'text';
}

/** The fields search looks in: every text-like column. */
export function searchFields(view) {
  return (view.columns || []).map(c => c.field).filter(f => !['number', 'bool'].includes(kindOf(view, f)));
}

/** A tool name as people read it: mcp_atlassian_searchJira becomes "atlassian · searchJira". */
export function sourceLabel(tool) {
  const t = String(tool || '');
  const m = /^mcp_([^_]+)_(.+)$/.exec(t);
  if (m) return m[1] + ' · ' + m[2];
  return t.replace(/_/g, ' ');
}
