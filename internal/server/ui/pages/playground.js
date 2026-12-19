// The playground: pick an agent, pick a version, talk to it, and come back to the chats you had (design note 067).
// It is its own screen so an agent's page stays about what the agent is. A chat here runs the agent as the person, with the
// agent's own tools, exactly like a real run; nothing here changes a cloud.
import { h, icon, mount, spinner, errorBox, notice, toast } from '../lib/dom.js';
import { get, post, atLeast } from '../lib/api.js';
import { session } from '../app.js';
import { renderReply } from '../lib/mdview.js';
import { toolInfo } from '../lib/tools.js';
import { avatar } from './agents.js';
import { loadChats, saveChat, deleteChat, chatTitle } from '../lib/playhistory.js';

const newId = () => Date.now().toString(36) + Math.random().toString(36).slice(2, 6);

/** #/playground (the first agent that is on) or #/agents/:id/playground. */
export async function playgroundPage({ params }) {
  const el = h('div', {});
  if (!atLeast(session.role, 'developer')) return mount(el, notice('info', 'Developers and administrators try agents.'));
  mount(el, spinner());
  let list, models;
  try { [list, models] = await Promise.all([get('/v1/ai/agents').then(r => r.agents), get('/v1/models').then(r => r.models).catch(() => [])]); } catch (e) { return mount(el, errorBox(e.message)); }
  const id = params.id || (list.find(a => !a.disabled) || list[0])?.id;
  if (!id) return mount(el, notice('info', 'There are no agents yet. Create one under Agents, then come back to try it.'));
  let ag;
  try { ag = await get('/v1/ai/agents/' + encodeURIComponent(id)); } catch (e) { return mount(el, errorBox(e.message)); }

  let version = ag.current, chats = loadChats(ag.id), chat = null, busy = false;
  const ver = () => ag.versions.find(v => v.n === version) || ag.versions[0];
  const modelOf = (v) => models.find(m => m.ref === v.model);
  const startChat = () => { chat = { id: newId(), at: Date.now(), version, messages: [], history: [] }; };
  startChat();

  const log = h('div', { class: 'min-h-[18rem] flex-1 space-y-4 overflow-y-auto p-5 text-sm', id: 'play-log', 'aria-live': 'polite' });
  const side = h('div', { class: 'space-y-4' });
  const details = h('aside', { class: 'space-y-3 text-sm', id: 'play-details' });
  const head = h('div', { class: 'flex flex-wrap items-center gap-2 border-b border-slate-200 px-5 py-3 dark:border-slate-800' });

  const bubble = (m) => m.who === 'you'
    ? h('div', { class: 'flex justify-end' }, h('div', { class: 'max-w-[85%] whitespace-pre-wrap rounded-2xl rounded-br-md bg-slate-900 px-3 py-2 text-white dark:bg-slate-700' }, m.text))
    : h('div', { class: 'flex gap-2' }, avatar(ag.name, ag.id, 'size-7 text-[10px]'), h('div', { class: 'min-w-0 flex-1 space-y-2' },
      ...(m.lookups || []).map(n => h('div', { class: 'inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-slate-50 px-2 py-1 text-xs font-mono mr-1.5 dark:border-slate-700 dark:bg-slate-800', 'data-step': n }, icon('check', 'size-3 text-emerald-600'), n)),
      m.error ? errorBox(m.text) : h('div', { class: 'break-words', 'data-reply': '' }, renderReply(m.text)),
      m.proposals?.length ? h('div', { class: 'text-xs' }, 'Filed: ', m.proposals.map(p => h('a', { class: 'underline', href: '#/proposals/' + p }, p + ' '))) : null,
      m.trace_id ? h('a', { class: 'muted inline-flex items-center gap-1 text-xs hover:underline', href: '#/traces/' + m.trace_id, 'data-trace-link': '' }, icon('trace', 'size-3.5'), 'See its trace') : null));

  function drawLog() {
    mount(log, chat.messages.length ? chat.messages.map(bubble) : h('p', { class: 'muted', id: 'play-empty' }, `Ask ${ag.name} something. It answers with ${version === ag.current ? 'the current version' : 'version ' + version} (v${version}), using only its own tools, as you.`));
    log.scrollTop = log.scrollHeight;
  }
  function drawHead() {
    const v = ver(), m = modelOf(v);
    mount(head, avatar(ag.name, ag.id, 'size-8 text-xs'), h('b', {}, ag.name),
      ag.disabled ? h('span', { class: 'pill-idle' }, 'Off') : h('span', { class: 'pill-ok' }, 'On'),
      h('span', { class: 'muted text-xs', id: 'play-model' }, m ? m.label + ' · ' + m.provider_name : v.model ? v.model + ' (not in Models and providers now)' : 'The assistant’s model'),
      h('div', { class: 'flex-1' }), h('a', { class: 'btn-ghost btn-sm', href: '#/agents/' + ag.id + '/build' }, icon('edit', 'size-3.5'), 'Edit agent'));
  }
  function drawSide() {
    mount(side,
      h('section', {}, h('h2', { class: 'h-section mb-2' }, 'Agent'),
        h('div', { class: 'card divide-y divide-slate-100 dark:divide-slate-800', id: 'play-agents' }, list.map(a => h('a', { href: '#/agents/' + a.id + '/playground', 'data-pick-agent': a.id, 'aria-current': a.id === ag.id ? 'true' : null,
          class: 'flex items-center gap-2.5 px-3 py-2 text-sm first:rounded-t-xl last:rounded-b-xl ' + (a.id === ag.id ? 'bg-brand-50 font-semibold dark:bg-brand-500/10' : 'hover:bg-slate-50 dark:hover:bg-slate-800/60') },
          avatar(a.name, a.id, 'size-7 text-[10px]'), h('span', { class: 'min-w-0 flex-1 truncate' }, a.name), a.disabled ? h('span', { class: 'pill-idle' }, 'Off') : h('span', { class: 'pill-ok' }, 'On'))))),
      h('section', {}, h('h2', { class: 'h-section mb-2' }, 'Version'),
        h('select', { class: 'input', id: 'play-version', 'aria-label': 'Version to talk to', onchange: (e) => { version = Number(e.target.value); startChat(); redraw(); } },
          ag.versions.slice().sort((a, b) => b.n - a.n).map(v => h('option', { value: String(v.n), selected: v.n === version }, 'v' + v.n + (v.n === ag.current ? ' (current)' : '') + (v.note ? ' · ' + v.note : ''))))),
      h('section', {}, h('div', { class: 'mb-2 flex items-center justify-between' }, h('h2', { class: 'h-section' }, 'History'),
          h('button', { type: 'button', class: 'btn-ghost btn-sm', id: 'play-new', onclick: () => { startChat(); redraw(); } }, icon('plus', 'size-3.5'), 'New chat')),
        chats.length ? h('ul', { class: 'space-y-1', id: 'play-history' }, chats.map(c => h('li', { class: 'group flex items-center gap-1' },
          h('button', { type: 'button', 'data-chat': c.id, class: 'min-w-0 flex-1 rounded-lg px-2.5 py-1.5 text-left text-sm ' + (c.id === chat.id ? 'bg-slate-100 font-medium dark:bg-slate-800' : 'hover:bg-slate-50 dark:hover:bg-slate-800/60'),
            onclick: () => { chat = c; version = ag.versions.some(v => v.n === c.version) ? c.version : version; redraw(); } },
            h('span', { class: 'block truncate' }, chatTitle(c.messages)), h('span', { class: 'muted block text-xs' }, new Date(c.at).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }) + ' · v' + c.version)),
          h('button', { type: 'button', class: 'btn-ghost btn-sm p-1 opacity-0 group-hover:opacity-100 focus:opacity-100', 'aria-label': 'Delete this chat', onclick: () => { chats = deleteChat(ag.id, c.id); if (c.id === chat.id) startChat(); redraw(); } }, icon('trash', 'size-3.5')))))
          : h('p', { class: 'muted text-xs', id: 'play-no-history' }, 'Chats you have here are listed here, kept in this browser.')));
  }
  function drawDetails() {
    const v = ver(), last = [...chat.messages].reverse().find(m => m.who === 'agent' && !m.error);
    const row = (k, val) => h('div', { class: 'flex justify-between gap-3 border-t border-slate-100 py-1.5 dark:border-slate-800' }, h('span', { class: 'muted' }, k), h('span', { class: 'text-right' }, val));
    mount(details, h('h2', { class: 'h-section' }, 'This chat'),
      row('Version', 'v' + v.n), row('Messages', String(chat.messages.filter(m => m.who === 'you').length)),
      last ? row('Last answer took', (last.ms / 1000).toFixed(1) + ' s') : null,
      last?.lookups?.length ? row('Looked at', last.lookups.map(n => toolInfo(n).title).join(', ')) : null,
      h('h2', { class: 'h-section pt-3' }, 'Tools it may use'),
      v.tools.length ? h('div', { class: 'flex flex-wrap gap-1.5' }, v.tools.map(n => h('span', { class: 'rounded-lg border border-slate-200 bg-slate-50 px-2 py-0.5 text-xs dark:border-slate-700 dark:bg-slate-800', title: n }, toolInfo(n).title))) : h('p', { class: 'muted text-xs' }, 'None: it answers only from what you tell it.'),
      h('p', { class: 'muted pt-2 text-xs' }, 'Runs as you, with your role. Nothing here changes your cloud without an approval.'));
  }
  function redraw() { drawHead(); drawSide(); drawLog(); drawDetails(); }

  const input = h('textarea', { id: 'play-input', class: 'block max-h-40 min-h-[2.5rem] flex-1 resize-none bg-transparent py-2 text-sm placeholder:text-slate-400 focus:outline-none', rows: '1', maxlength: '4000', placeholder: 'Ask ' + ag.name + '…', 'aria-label': 'Message to the agent',
    onkeydown: (e) => { if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); e.target.form.requestSubmit(); } } });
  const send = h('button', { class: 'btn-primary size-9 shrink-0 rounded-xl p-0', type: 'submit', id: 'play-send', 'aria-label': 'Send', title: 'Send' }, icon('send'));
  const form = h('form', { class: 'flex items-end gap-2 rounded-2xl border border-slate-300 bg-white p-1.5 pl-3 shadow-sm focus-within:border-brand-500 focus-within:ring-2 focus-within:ring-brand-500/25 dark:border-slate-700 dark:bg-slate-900', onsubmit: async (e) => {
    e.preventDefault();
    const text = input.value.trim();
    if (!text || busy) return;
    if (ag.disabled) return toast(ag.name + ' is off. Turn it on from its page to talk to it.', 'error');
    busy = true; send.disabled = true; input.value = '';
    const mine = chat;
    mine.messages.push({ who: 'you', text });
    const wait = h('div', { class: 'muted' }, 'Thinking…'); drawLog(); log.append(wait); log.scrollTop = log.scrollHeight;
    const t0 = Date.now();
    try {
      const r = await post('/v1/ai/agents/' + ag.id + '/chat', { message: text, history: mine.history, version: mine.version });
      mine.history.push({ role: 'user', content: text }, { role: 'assistant', content: r.reply });
      mine.messages.push({ who: 'agent', text: r.reply, lookups: r.lookups || [], proposals: r.proposals || [], trace_id: r.trace_id || '', ms: Date.now() - t0 });
    } catch (err) { mine.messages.push({ who: 'agent', text: err.message, error: true, ms: Date.now() - t0 }); }
    mine.at = Date.now();
    chats = saveChat(ag.id, mine);
    busy = false; send.disabled = false;
    if (chat === mine) { redraw(); input.focus(); }
  } }, input, send);

  redraw();
  mount(el,
    h('div', { class: 'mb-4' }, h('h1', { class: 'h-page' }, 'Playground'), h('p', { class: 'muted mt-1 text-sm' }, 'Try an agent before you turn it on. Pick the agent and the version, and come back to earlier chats.')),
    h('div', { class: 'grid gap-4 lg:grid-cols-[17rem_minmax(0,1fr)_15rem]' },
      side,
      h('section', { class: 'card flex min-h-[32rem] flex-col lg:h-[calc(100vh-14rem)]' }, head, log, h('div', { class: 'border-t border-slate-200 p-3 dark:border-slate-800' }, form)),
      details));
  return el;
}
