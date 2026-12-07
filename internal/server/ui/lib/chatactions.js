// Renaming and deleting a chat, from the sidebar and from the All chats page. Both end by saying "the chats changed"
// (CHATS_EVENT) so every list redraws. A chat is private to its owner; the server refuses anyone else.
import { h, toast, modal, confirmDialog } from './dom.js';
import { patch, del } from './api.js';
import { CHATS_EVENT } from './assistant.js';
import { chatPath, isChatPath, chatIdOf } from './chats.js';
import { currentPath } from './router.js';

const changed = () => { try { dispatchEvent(new Event(CHATS_EVENT)); } catch { /* nothing is listening */ } };

/** Asks for a new name and saves it. Resolves the saved title, or '' when cancelled or refused. */
export function renameChat(c) {
  return modal('Rename chat', (close) => {
    const input = h('input', { class: 'input', id: 'chat-rename-input', maxlength: 80, value: c.title, 'aria-label': 'Chat name', autocomplete: 'off' });
    const save = h('button', { class: 'btn-primary', type: 'button', onclick: async () => {
      const title = input.value.trim();
      if (!title) { input.focus(); return; }
      save.disabled = true;
      try { const r = await patch('/v1/assistant/conversations/' + encodeURIComponent(c.id), { title }); changed(); close(r.title); }
      catch (e) { toast(e.message, 'error'); save.disabled = false; }
    } }, 'Save');
    return h('div', {}, input, h('div', { class: 'mt-5 flex justify-end gap-2' }, h('button', { class: 'btn-secondary', type: 'button', onclick: () => close('') }, 'Cancel'), save));
  }).then(v => v || '');
}

/** Asks, then deletes the chat. If it is the one on screen, goes to a new chat. Resolves true when deleted. */
export async function deleteChat(c) {
  const ok = await confirmDialog({ title: 'Delete this chat?', body: '"' + c.title + '" and its messages are removed for good. Anything it filed (proposals, requests) stays.', confirmLabel: 'Delete', danger: true });
  if (!ok) return false;
  try { await del('/v1/assistant/conversations/' + encodeURIComponent(c.id)); } catch (e) { toast(e.message, 'error'); return false; }
  const here = currentPath();
  if (isChatPath(here) && chatIdOf(here) === c.id) window.location.hash = chatPath('new');
  changed();
  return true;
}
