// Playground history: the chats a person had with each agent while testing it. Kept in this browser only (localStorage),
// newest first, a few per agent, so nothing a person typed is sent anywhere it was not already going.
const KEY = (id) => 'forgeline.playground.' + id;
const KEEP = 20;

export function loadChats(agentId, store = globalThis.localStorage) {
  try { const v = JSON.parse(store.getItem(KEY(agentId)) || '[]'); return Array.isArray(v) ? v : []; } catch { return []; }
}

/** Save (or replace by id) one chat and return the list, newest first and cut to KEEP. */
export function saveChat(agentId, chat, store = globalThis.localStorage) {
  const rest = loadChats(agentId, store).filter(c => c.id !== chat.id);
  const next = [chat, ...rest].sort((a, b) => b.at - a.at).slice(0, KEEP);
  try { store.setItem(KEY(agentId), JSON.stringify(next)); } catch { /* full or blocked: the chat still works, it is just not kept */ }
  return next;
}

export function deleteChat(agentId, id, store = globalThis.localStorage) {
  const next = loadChats(agentId, store).filter(c => c.id !== id);
  try { store.setItem(KEY(agentId), JSON.stringify(next)); } catch { /* as above */ }
  return next;
}

/** A chat's title: its first question, cut short. */
export function chatTitle(messages) {
  const first = (messages.find(m => m.who === 'you')?.text || 'New chat').replace(/\s+/g, ' ').trim();
  return first.length > 40 ? first.slice(0, 39) + '…' : first;
}
