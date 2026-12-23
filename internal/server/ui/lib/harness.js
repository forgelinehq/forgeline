// Forgeline web console: which harness and model a chat runs on (design note 070). Pure, so it runs under Node in tests.
// A choice is {harness, model}; {} means the administrator's setting.

const KEPT = 100;

/** The choice a chat was left on, or, for a chat without one, the last one this person picked. */
export function choiceOf(raw, who, conv) {
  try {
    const o = JSON.parse(raw || '{}');
    if (!o || o.who !== who) return {};
    return (conv && o.chats && o.chats[conv]) || (conv ? {} : o.last) || {};
  } catch { return {}; }
}

/** The stored text after keeping a choice for a chat (or only as the last one, with no chat yet). */
export function keepChoice(raw, who, conv, choice) {
  let chats = {}, last = {};
  try { const o = JSON.parse(raw || '{}'); if (o && o.who === who) { chats = { ...o.chats }; last = o.last || {}; } } catch { /* start again */ }
  const kept = choice.harness || choice.model ? { harness: choice.harness || '', model: choice.model || '' } : null;
  if (conv) { delete chats[conv]; if (kept) chats[conv] = kept; }
  last = kept || {};
  const ids = Object.keys(chats);
  for (const id of ids.slice(0, Math.max(0, ids.length - KEPT))) delete chats[id];
  return JSON.stringify({ who, last, chats });
}

/** The choice as it can be used with what the server offers now: what is gone falls back to the default. */
export function usable(choice, offered) {
  const h = offered.harnesses.find(x => x.id === (choice.harness || offered.default)) || offered.harnesses.find(x => x.id === offered.default) || offered.harnesses[0];
  if (!h) return { harness: '', model: '' };
  const model = choice.model && (h.custom_model || h.models.some(m => m.id === choice.model)) && h.id === (choice.harness || offered.default) ? choice.model : (h.models[0] ? h.models[0].id : '');
  return { harness: h.id, model };
}

/** What a message tells the server: nothing when it is the administrator's setting. */
export function choiceFields(choice, offered) {
  if (!offered || !choice.harness) return {};
  if (choice.harness === offered.default && !choice.model) return {};
  return { harness: choice.harness, ...(choice.model ? { model: choice.model } : {}) };
}
