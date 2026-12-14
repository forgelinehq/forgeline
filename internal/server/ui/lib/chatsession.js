// Which conversation a page works in, kept apart from the DOM so it can be tested. Two tabs (or the panel and the Chat
// page) of one person must never share a conversation by accident: each keeps its own, and what another is working on
// is not taken over.

/** What a page opens with. own: the conversation this tab was in (kept per tab); last: the last one used in any tab;
 *  active: the runs the server is still working on for this person, as {conversation}. */
export function pickResume({ own = '', last = '', active = [] }) {
  const running = new Set(active.map(r => r.conversation));
  if (own) return { open: own, join: running.has(own) ? own : '' }; // a reload goes back to this tab's own conversation
  // A new tab starts a new chat when the last conversation is busy elsewhere, so both can be worked on at once.
  if (last && !running.has(last)) return { open: last, join: '' };
  return { open: '', join: '' };
}

/** Whether an answer that arrives may change the page: only while the page is still in the conversation it was asked in.
 *  A chat that was switched to in the meantime keeps its own history, mode and address. */
export const pageIsStillIn = (current, askedIn) => current === askedIn;
