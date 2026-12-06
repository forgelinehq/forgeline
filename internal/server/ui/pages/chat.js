// The Chat page (design note 062): the assistant as a whole page, with the conversation named by the address:
// #/chat/new starts one, #/chat/<id> opens a saved one. The conversation itself is the assistant panel in full-page
// mode (lib/assistant.js), so the Chat page and the side panel are one thing and share the same history.
import { h, notice } from '../lib/dom.js';
import { openChat, closeChat } from '../lib/assistant.js';

export async function chatPage({ params }) {
  if (!openChat(params.id || '')) return notice('info', 'The assistant is not available for your role.');
  const el = h('div', { id: 'chat-page', class: 'sr-only' }, 'Chat');
  el.cleanup = () => closeChat();
  return el;
}
