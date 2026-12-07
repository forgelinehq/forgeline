// All chats (design note 062): every saved chat of yours, newest first, with search, rename and delete.
// They are private to you; nobody else, an administrator included, sees them.
import { h, icon, mount, pageHeader, relTime, absTime, emptyState, spinner, errorBox } from '../lib/dom.js';
import { get } from '../lib/api.js';
import { CHATS_EVENT } from '../lib/assistant.js';
import { chatPath } from '../lib/chats.js';
import { renameChat, deleteChat } from '../lib/chatactions.js';
import { searchRows } from '../lib/listfilter.js';

export async function chatsPage() {
  const el = h('div', {});
  mount(el, pageHeader('All chats', ''), spinner());
  let rows = [], q = '';
  const list = h('ul', { id: 'chat-list', class: 'card divide-y divide-slate-100 dark:divide-slate-800' });
  const none = h('p', { id: 'chat-none', class: 'muted hidden py-6 text-center text-sm' }, 'No chat matches that.');
  const search = h('input', { id: 'chat-search', type: 'search', class: 'input max-w-sm', placeholder: 'Search your chats', 'aria-label': 'Search your chats',
    oninput: (e) => { q = e.target.value; draw(); } });
  function draw() {
    const shown = searchRows(rows, q, c => c.title);
    none.textContent = rows.length ? 'No chat matches that.' : 'No chats left. Start one with New chat.';
    none.classList.toggle('hidden', shown.length > 0);
    mount(list, shown.map(c => h('li', { class: 'flex items-center gap-3 px-4 py-2.5', 'data-chat-row': c.id },
      h('a', { href: '#' + chatPath(c.id), class: 'min-w-0 flex-1' },
        h('div', { class: 'truncate text-sm font-medium' }, c.title || 'Untitled'),
        h('div', { class: 'muted text-xs', title: absTime(c.updated) }, relTime(c.updated) + ' · ' + c.messages + ' messages' + (c.refs && c.refs.length ? ' · filed ' + c.refs.length : ''))),
      h('button', { type: 'button', class: 'btn-ghost btn-sm', 'data-chat-rename': c.id, 'aria-label': 'Rename chat ' + c.title, onclick: () => renameChat(c) }, icon('edit', 'size-4'), 'Rename'),
      h('button', { type: 'button', class: 'btn-ghost btn-sm', 'data-chat-delete': c.id, 'aria-label': 'Delete chat ' + c.title, onclick: () => deleteChat(c) }, icon('trash', 'size-4'), 'Delete'))));
  }
  async function load() {
    const r = await get('/v1/assistant/conversations');
    rows = (Array.isArray(r) ? r : []).map(c => ({ ...c, title: String(c.title || '').trim() || 'Untitled' }));
    draw();
    return rows.length;
  }
  try { await load(); } catch (e) { return mount(el, pageHeader('All chats', ''), errorBox(e.message)); }
  const onChange = () => load().catch(() => { /* keep what is shown */ });
  addEventListener(CHATS_EVENT, onChange);
  el.cleanup = () => removeEventListener(CHATS_EVENT, onChange);
  mount(el, pageHeader('All chats', 'Your saved chats, newest first. They are private to you; nobody else, an administrator included, can read them.',
    h('a', { href: '#' + chatPath('new'), class: 'btn-primary' }, icon('plus', 'size-4'), 'New chat')),
    rows.length ? [h('div', { class: 'mb-3' }, search), list, none] : emptyState('ask', 'No chats yet', 'Start one with New chat. Chats are saved as you have them.'));
  return el;
}
