// Forgeline web console: how the assistant works on the next message, as other coding agents offer it. Pure, so it runs
// under Node in tests.

export const MODES = [
  { id: 'ask', label: 'Ask', title: 'Ask before changing anything' },
  { id: 'edits', label: 'Accept edits', title: 'File changes under /work in the sandbox run without asking; commands and other changes still ask' },
  { id: 'plan', label: 'Plan only', title: 'Look and plan; nothing is changed until you have the plan carried out' },
  { id: 'auto', label: 'Auto', title: 'The assistant chooses for each message: plan first for big or unclear work, accept file edits in its sandbox for routine work, ask otherwise. What always asks still asks' },
];

/** What a message tells the server about the mode. Autopilot has its own switch and takes the place of the others. */
export function modeFields(mode, apOn, limits) {
  if (apOn) return { autopilot: limits };
  return mode === 'edits' || mode === 'plan' || mode === 'auto' ? { mode } : {};
}

/** What to offer under an answer: only a finished plan can be carried out, asking as before or accepting file changes. */
export function carryOutChoices(sentMode, status) {
  if (sentMode !== 'plan' || status !== 'finished') return [];
  return [{ mode: 'ask', label: 'Carry out, asking as I go' }, { mode: 'edits', label: 'Carry out, accepting file changes' }];
}

export const CARRY_OUT = 'Carry out the plan above.';

const KEPT = 100; // the most chats whose mode is remembered; the oldest is forgotten first

/** The mode a chat was left in (design note 062): stored text in, a mode id out; 'ask' when none was kept for this person. */
export function modeOf(raw, who, conv) {
  try {
    const o = JSON.parse(raw || '{}');
    const m = o && o.who === who && o.modes && o.modes[conv];
    return MODES.some(x => x.id === m) ? m : 'ask';
  } catch { return 'ask'; }
}

/** The stored text after keeping a chat's mode; another person's modes are dropped, and the oldest beyond KEPT go. */
export function keepMode(raw, who, conv, mode) {
  let modes = {};
  try { const o = JSON.parse(raw || '{}'); if (o && o.who === who && o.modes && typeof o.modes === 'object') modes = o.modes; } catch { /* start again */ }
  delete modes[conv];
  if (MODES.some(x => x.id === mode) && mode !== 'ask') modes[conv] = mode;
  const ids = Object.keys(modes);
  for (const id of ids.slice(0, Math.max(0, ids.length - KEPT))) delete modes[id];
  return JSON.stringify({ who, modes });
}
