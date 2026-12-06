// Forgeline web console: the Chat page and the list of recent chats in the sidebar (design note 062).
//
// No imports and no DOM, so it runs under Node in tests.

/** The address of a chat: a saved conversation, or `new` for one not started yet. */
export function chatPath(id) {
  return !id || id === 'new' ? '/chat/new' : '/chat/' + encodeURIComponent(id);
}

/** Is this address the Chat page (any chat)? A query string is ignored. */
export function isChatPath(path) {
  const p = String(path).split('?')[0];
  return p === '/chat' || p.startsWith('/chat/');
}

/** The conversation an address names: its id, `new`, or '' for `/chat` alone. */
export function chatIdOf(path) {
  const m = /^\/chat\/([^/?]+)/.exec(String(path));
  if (!m) return '';
  try { return decodeURIComponent(m[1]); } catch { return ''; }
}

/**
 * The chats to list in the sidebar, newest first: `{ id, title, updated, running }`. `rows` are the saved conversations
 * (`id`, `title`, `updated`), `running` the ids the assistant is working on now. A chat that is running but not saved yet
 * is not listed (the server saves it with its first answer).
 */
export function recentChats(rows, running = [], limit = 6) {
  const on = new Set(running);
  return (rows || []).slice()
    .sort((a, b) => String(b.updated || '').localeCompare(String(a.updated || '')))
    .slice(0, Math.max(0, limit))
    .map(c => ({ id: c.id, title: String(c.title || '').trim() || 'Untitled', updated: c.updated || '', running: on.has(c.id) }));
}
