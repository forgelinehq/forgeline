// The assistant panel: a colleague that answers questions about the page you are on, looks things up, and changes
// things only after you approve the exact action (or inside an autopilot envelope you set).
import { h, append, icon, mount, errorBox, notice, copyButton, toast, pill, relTime, bytes } from './dom.js';
import { get, post, put, del, atLeast, streamPost, streamGet } from './api.js';
import { currentPath, navigate } from './router.js';
import { pickResume, pageIsStillIn } from './chatsession.js';
import { pageContext as contextOf } from './pagectx.js';
import { renderReply } from './mdview.js';
import { viewBlocks } from './viewcard.js';
import { newRun, applyEvent, progressLabel, closeRun } from './runstate.js';
import { dockWidth, wideDockWidth, floatRect, readPrefs } from './panelgeom.js';
import { isChatPath, chatPath } from './chats.js';
import { canvasItems, canvasOpens } from './runcanvas.js';
import { stepLabel, stepsSummary, permissionWording, planItems, permissionChoices } from './steplabel.js';
import { newQueue, queueView, decide, takeReply } from './cardqueue.js';
import { MODES, modeFields, carryOutChoices, CARRY_OUT, modeOf, keepMode } from './modes.js';
import { choiceOf, keepChoice, usable, choiceFields } from './harness.js';
import { RUN_KINDS, followRun, outcomeWords } from './runfollow.js';
import { runGraphView } from './rungraphview.js';
import { askKey } from './runask.js';
import { attachSlashMenu } from './slashmenu.js';
import { runAskView } from './runaskview.js';

// What the card's detail holds, by kind of action (note 028).
const DETAIL_LABEL = { save_skill: 'Show the steps', save_agent: 'Show the instructions', save_workflow: 'Show the stages', run_team: 'Show the goal', save_tool: 'Show the code and tests', save_blueprint: 'Show the blocks and links' };
const OPEN_LABEL = { save_tool: 'Open the tool', save_blueprint: 'Open the canvas' };

const DRAFT_KEY = 'forgeline-draft';

const pageContext = () => contextOf(currentPath());

const SUGGESTIONS = {
  run: ['Why did this run fail?', 'Summarise what happened in this run.'],
  pipeline: ['Review this pipeline for problems.', 'How could this run faster?'],
  infra: ['Summarise what is running in AWS.', 'Is anything here worth cleaning up?'],
  none: ['Give me the morning check: what needs me first?', 'Set up a pipeline that builds and tests one of my GitHub repositories.'],
  agent: ['What does this agent do, and what can it reach?', 'How could its instructions be clearer?'],
  team: ['Summarise what this team found last time.', 'Who in this team does what?'],
  mission: ['What is this mission, and what did it find?', 'What should I do about its findings?'],
  workflow: ['Explain this workflow step by step.', 'What could go wrong when it runs?'],
  workflow_run: ['What happened in this run?', 'Why did this run stop where it did?'],
  page: ['What is this page for?', 'What can I do here?'],
};

const PREF_KEY = 'forgeline-assistant';
const CONV_KEY = 'forgeline-assistant-conversation';
// The conversation this person was in, so a reload brings it back (the run itself carries on in the server).
const savedConversation = (who) => { try { const o = JSON.parse(localStorage.getItem(CONV_KEY) || '{}'); return o.who === who ? String(o.id || '') : ''; } catch { return ''; } };
// Each tab also keeps its own, so a second tab does not take over the first one's conversation.
const ownConversation = (who) => { try { const o = JSON.parse(sessionStorage.getItem(CONV_KEY) || '{}'); return o.who === who ? String(o.id || '') : ''; } catch { return ''; } };
const saveConversation = (who, id) => {
  try { if (id) sessionStorage.setItem(CONV_KEY, JSON.stringify({ who, id })); else sessionStorage.removeItem(CONV_KEY); } catch { /* storage may be blocked */ }
  try { if (id) localStorage.setItem(CONV_KEY, JSON.stringify({ who, id })); else localStorage.removeItem(CONV_KEY); } catch { /* storage may be blocked */ }
};
const MODE_KEY = 'forgeline-chat-modes';
const storedModes = () => { try { return localStorage.getItem(MODE_KEY) || ''; } catch { return ''; } };
const storeModes = (raw) => { try { localStorage.setItem(MODE_KEY, raw); } catch { /* storage may be blocked */ } };
// The harness and model each chat was left on, and the last one picked (lib/harness.js).
const CHOICE_KEY = 'forgeline.assistant.harness';
const storedChoices = () => { try { return localStorage.getItem(CHOICE_KEY) || ''; } catch { return ''; } };
const storeChoices = (raw) => { try { localStorage.setItem(CHOICE_KEY, raw); } catch { /* storage may be blocked */ } };
const OTHER = '__other__'; // the model list's "type a name" entry
// Whether this person left the assistant open, so it is there again after a reload. Only where there is room beside the page.
const OPEN_KEY = 'forgeline.assistant.open';
const keptOpen = (who) => { try { return localStorage.getItem(OPEN_KEY) === who; } catch { return false; } };
const keepOpen = (who, open) => { try { if (open) localStorage.setItem(OPEN_KEY, who); else localStorage.removeItem(OPEN_KEY); } catch { /* storage may be blocked */ } };
const roomBeside = () => matchMedia('(min-width: 1024px)').matches; // Tailwind's lg, where the panel docks
const loadPrefs = () => { try { return readPrefs(localStorage.getItem(PREF_KEY)); } catch { return readPrefs(''); } };
const savePrefs = (p) => { try { localStorage.setItem(PREF_KEY, JSON.stringify(p)); } catch { /* storage may be blocked */ } };

const DOCK_CLASS = 'fixed bottom-0 right-0 top-0 z-40 flex w-full flex-col overflow-hidden border-l border-slate-200 bg-white shadow-xl lg:top-14 lg:w-[var(--assistant-w)] dark:border-slate-700 dark:bg-slate-900';
// The whole page under the top bar, with the conversation in a readable column and the scrollbar at the edge.
const FULL_CLASS = 'fixed inset-0 z-40 flex flex-col overflow-hidden bg-white lg:left-64 lg:top-14 dark:bg-slate-900 [&>#assistant-thread]:px-[max(1rem,calc(50%-28rem))] [&>form]:px-[max(0.75rem,calc(50%-28rem))]';
const FLOAT_CLASS = 'fixed z-40 flex resize flex-col overflow-hidden rounded-xl border border-slate-300 bg-white shadow-2xl dark:border-slate-600 dark:bg-slate-900';

let opener = null; // set by the button that owns the panel
let chatApi = null; // set by the same button: opens and closes the panel as the Chat page (design note 062)

/** Fired when the list of chats changes (a new chat got its id, one was deleted), so the sidebar can read it again. */
export const CHATS_EVENT = 'forgeline:chats';
const chatsChanged = () => { try { dispatchEvent(new Event(CHATS_EVENT)); } catch { /* nothing is listening */ } };

/** Opens the assistant as the Chat page: the whole page, on one conversation (`new` starts one, '' carries on the last). False when there is none for this role. */
export function openChat(id) {
  if (!chatApi) return false;
  chatApi.open(id);
  return true;
}

/** Closes the Chat page's panel when the person has left the Chat page. */
export function closeChat() {
  if (chatApi) chatApi.close();
}

/** Opens the assistant and asks it a question, as if typed (Home's ask bar). False when there is none for this role. */
export function openAssistant(question) {
  if (!opener) return false;
  opener(question);
  return true;
}

let disposer = null; // removes the open panel, for a sign-out

/**
 * Takes the assistant off the screen at once, without going anywhere: the session ended or someone else signs in. The panel
 * is not part of the page, so the login page would otherwise sit under it. What the assistant is doing on the server goes on.
 */
export function disposeAssistant() {
  if (disposer) disposer();
  disposer = null; opener = null; chatApi = null;
}

export function assistantButton(role, who = '') {
  disposeAssistant();
  if (!atLeast(role, 'developer')) return null;
  let panel = null;
  disposer = () => { if (panel) { panel.dispose(); panel.remove(); panel = null; } };
  const btn = h('button', { class: 'btn-secondary btn-sm', type: 'button', id: 'assistant-open', 'aria-haspopup': 'dialog', onclick: () => toggle() }, icon('sparkle'), h('span', { class: 'hidden sm:inline' }, 'Assistant'));
  // Closing the Chat page's own panel goes back Home; closing the side panel puts the focus back on the button.
  const close = () => {
    if (!panel) return;
    const chat = panel.chatMode();
    panel.dispose(); panel.remove(); panel = null;
    keepOpen(who, false);
    if (chat && isChatPath(currentPath())) location.hash = '#/'; else btn.focus();
  };
  opener = (q) => { if (!panel) toggle(); if (q) panel.ask(q); };
  chatApi = {
    open: (id) => { if (!panel) toggle(); panel.showChat(id); },
    // Leaving the Chat page keeps the conversation beside the next page; a narrow screen has no beside, so it closes.
    close: () => {
      if (!panel || !panel.chatMode() || isChatPath(currentPath())) return;
      if (!roomBeside()) return close();
      panel.leaveChat();
      keepOpen(who, true);
    },
  };

  function show() {
    panel = build(close, role, who);
    document.body.append(panel);
    panel.layout();
  }
  function toggle() {
    if (panel) return close();
    show();
    keepOpen(who, true);
    panel.querySelector('textarea')?.focus();
  }
  // After a reload: put it back beside the page, without taking the focus. The Chat page opens it itself.
  if (keptOpen(who) && roomBeside() && !isChatPath(currentPath())) queueMicrotask(() => { if (!panel) show(); });
  return btn;
}

function build(close, role, who) {
  const history = []; // {role, content}
  let conversation = ''; // the saved conversation this panel continues; the server starts one on the first question
  const prefs = loadPrefs();
  const list = h('div', { class: 'min-h-0 flex-1 space-y-5 overflow-y-auto overflow-x-hidden break-words px-4 py-4', 'aria-live': 'polite', id: 'assistant-thread' });
  const ctxLabel = h('span', { class: 'font-medium' });
  const input = h('textarea', { id: 'assistant-input', class: 'block max-h-40 min-h-[2.5rem] flex-1 resize-none bg-transparent py-2 text-sm placeholder:text-slate-400 focus:outline-none', rows: '1', maxlength: '4000', placeholder: 'Ask anything, or tell me what to set up…', 'aria-label': 'Your question' });
  const sendBtn = h('button', { class: 'btn-primary size-9 shrink-0 rounded-xl p-0', type: 'submit', 'aria-label': 'Send', title: 'Send' }, icon('send'));
  let busy = false, ready = null;
  let liveCtl = null; // the stream being read now, dropped when the panel goes
  // Autopilot (design note 052, slice 4): on for this conversation only, with an envelope the server enforces.
  let apOn = false, apAllowed = true, apLeft = null, apDefault = false; // apDefault: a new chat starts with autopilot on
  // How to work on the next message (design note 053). Each chat keeps its own: coming back to a chat brings back its
  // mode (kept in this browser) and its autopilot (kept by the server while it runs); a new chat starts on autopilot, or on
  // Ask where an administrator has turned that off.
  let workMode = 'ask';
  const rememberMode = () => { if (conversation) storeModes(keepMode(storedModes(), who, conversation, workMode)); };

  const refreshCtx = () => { ctxLabel.textContent = pageContext().label; };
  refreshCtx();
  addEventListener('hashchange', refreshCtx);

  function userBubble(text) {
    return h('div', { class: 'flex justify-end' }, h('div', { class: 'max-w-[85%] whitespace-pre-wrap break-words rounded-2xl rounded-br-md bg-slate-900 px-3.5 py-2.5 text-sm text-white dark:bg-slate-700' }, text));
  }

  /** A code block with Copy, and for YAML a way to open it as a new pipeline. */
  function codeBlock(part) {
    const isYaml = part.lang === 'yaml' || part.lang === 'yml';
    return h('div', { class: 'overflow-hidden rounded-lg bg-slate-950' },
      h('pre', { class: 'max-h-80 overflow-auto p-3 font-mono text-xs text-slate-100' }, part.text),
      h('div', { class: 'flex flex-wrap gap-2 border-t border-slate-800 p-2' }, copyButton(part.text, 'Copy'),
        isYaml && h('button', { class: 'btn-secondary btn-sm', type: 'button', onclick: () => {
          try { sessionStorage.setItem(DRAFT_KEY, part.text); } catch { toast('Your browser blocked saving the draft. Copy it instead.', 'error'); return; }
          close(); navigate('/pipelines'); setTimeout(() => navigate('/pipelines/new'), 0);
        } }, icon('plus', 'size-3.5'), 'Open as a new pipeline')));
  }

  const amber = 'flex items-start gap-2 rounded-xl border border-amber-300 bg-amber-50 px-3 py-2.5 text-xs text-amber-900 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-200';

  const STEP_ICON = {
    running: () => h('span', { class: 'size-3.5 shrink-0 animate-spin rounded-full border-2 border-slate-300 border-t-brand-600', 'aria-hidden': 'true' }),
    done: () => icon('check', 'size-3.5 shrink-0 text-emerald-600 dark:text-emerald-400'),
    failed: () => icon('alert', 'size-3.5 shrink-0 text-rose-600 dark:text-rose-400'),
  };
  const STEP_WORD = { running: 'running', done: 'done', failed: 'failed' };

  /** One lookup in plain words; the tool's name, arguments and the cut of its result are one click away. */
  function stepCard(st, opened) {
    const l = stepLabel(st.name, st.args, st.status);
    return h('details', { class: 'group rounded-lg text-xs', 'data-step': st.name, 'data-status': st.status, open: opened.has(st.id),
      ontoggle: (e) => { if (e.target.open) opened.add(st.id); else opened.delete(st.id); } },
      h('summary', { class: 'flex cursor-pointer list-none items-center gap-2 rounded-lg px-2 py-1 hover:bg-slate-100 dark:hover:bg-slate-800' },
        STEP_ICON[st.status](), h('span', { class: 'sr-only' }, STEP_WORD[st.status]),
        h('span', { class: 'text-slate-700 dark:text-slate-300' }, l.text),
        l.detail ? h('span', { class: 'muted min-w-0 truncate' }, l.detail) : null,
        icon('chevron', 'ml-auto size-3 shrink-0 text-slate-400 transition-transform group-open:rotate-90')),
      h('div', { class: 'ml-6 mt-1 space-y-1 rounded-lg border border-slate-200 bg-slate-50 p-2.5 dark:border-slate-700 dark:bg-slate-800/60' },
        h('div', { class: 'font-mono text-[11px]' }, h('span', { class: 'font-semibold' }, st.name), st.args ? h('span', { class: 'muted' }, ' ' + st.args) : null),
        st.result ? h('pre', { class: 'max-h-60 overflow-auto whitespace-pre-wrap break-words font-mono text-[11px] leading-relaxed' }, st.result) : h('div', { class: 'muted' }, st.status === 'running' ? 'Waiting for the answer…' : 'No result.')));
  }

  /** The steps of one answer: open while it works, folded into one line once it is done. */
  function stepsBlock(run, opened) {
    if (!run.steps.length) return null;
    const working = run.steps.some(st => st.status === 'running') || run.status === 'running';
    const key = 'steps';
    const initial = working || opened.has(key);
    // A details element drawn open fires "toggle" by itself; only a change from how it was drawn is the person's.
    return h('details', { class: 'group/steps', open: initial, 'aria-label': 'What the assistant looked at',
      ontoggle: (e) => { if (e.target.open === initial) return; if (e.target.open) opened.add(key); else opened.delete(key); } },
      h('summary', { class: 'muted flex cursor-pointer list-none items-center gap-1.5 text-xs' }, icon('search', 'size-3.5'), stepsSummary(run.steps),
        icon('chevron', 'size-3 transition-transform group-open/steps:rotate-90')),
      h('div', { class: 'mt-1.5 space-y-0.5 border-l-2 border-slate-200 pl-2 dark:border-slate-700' }, run.steps.map(st => stepCard(st, opened))));
  }

  /**
   * A change the assistant filed, as a card that follows the proposal. It has no Approve button on
   * purpose: approval is given on the Proposals page, where the whole script is shown.
   */
  function proposalCard(id) {
    const box = h('div', { class: 'overflow-hidden rounded-xl border border-amber-300 bg-amber-50/60 dark:border-amber-500/40 dark:bg-amber-500/5', 'data-proposal': id }, h('div', { class: 'p-3 text-xs muted' }, 'Loading the proposal…'));
    let timer = null;
    async function load() {
      let p;
      try { p = await get('/v1/ai/proposals/' + encodeURIComponent(id)); } catch (e) { return mount(box, h('div', { class: 'p-3' }, errorBox(e.message))); }
      const calls = p.calls || [];
      const open = p.status === 'proposed' || p.status === 'applying';
      const who = p.account_name || p.target || 'the connected account';
      mount(box,
        h('div', { class: 'flex flex-wrap items-center gap-2 border-b border-amber-200 px-3 py-2 dark:border-amber-500/30' },
          icon('shield', 'size-4 shrink-0 text-amber-700 dark:text-amber-300'), h('span', { class: 'min-w-0 flex-1 text-sm font-semibold' }, p.title),
          pill(p.status), h('span', { class: 'pill-idle' }, 'risk ' + p.risk)),
        h('div', { class: 'space-y-2 p-3 text-xs' },
          h('p', { class: 'whitespace-pre-wrap text-slate-700 dark:text-slate-300' }, p.reason),
          calls.length ? h('ul', { class: 'space-y-0.5 font-mono' }, calls.slice(0, 6).map(c => h('li', { class: 'truncate' }, h('span', { class: 'font-semibold' }, c.service + ' ' + c.operation), c.args ? h('span', { class: 'muted' }, ' ' + c.args) : null)),
            calls.length > 6 ? h('li', { class: 'muted' }, `and ${calls.length - 6} more`) : null) : null,
          h('p', { class: 'muted' }, p.status === 'proposed'
            ? `Drafted for ${who}. Nothing has run. An administrator must approve it on the Proposals page.`
            : p.decided_by ? `${p.status === 'rejected' ? 'Rejected' : p.status === 'cancelled' ? 'Withdrawn' : 'Approved'} by ${p.decided_by}.` : `Status: ${p.status}.`),
          h('a', { href: '#/proposals/' + encodeURIComponent(id), class: 'inline-block font-semibold underline' }, 'Open the full proposal')));
      clearInterval(timer);
      if (open) timer = setInterval(() => { if (!box.isConnected) clearInterval(timer); else load(); }, 5000);
    }
    load();
    return box;
  }

  /**
   * A read the access policy wants a person to approve. It is the person's own session that answers, once; the
   * model cannot. Nothing runs until Approve, and no answer before the time is up counts as a denial.
   */
  function approvalCard(a) {
    const btn = (decision, label, cls) => h('button', { type: 'button', class: cls, 'data-approval': decision, onclick: async (e) => {
      const box = e.currentTarget.closest('[data-approval-id]');
      box.querySelectorAll('button').forEach(b => { b.disabled = true; });
      try { await post('/v1/assistant/approvals/' + encodeURIComponent(a.id), { decision }); } catch (err) { toast(err.message, 'error'); box.querySelectorAll('button').forEach(b => { b.disabled = false; }); }
    } }, label);
    return h('div', { class: amber + ' flex-col', 'data-approval-id': a.id, role: 'group', 'aria-label': 'Approve this lookup' },
      h('div', { class: 'flex items-center gap-2 font-semibold' }, icon('shield', 'size-4 shrink-0'), 'Approve this lookup?'),
      h('div', {}, 'The access policy for ', h('b', {}, a.integration || 'this connection'), ' asks you before ', h('code', { class: 'font-mono' }, a.tool), ' runs. It only reads. Nothing runs until you approve',
        a.seconds ? ` (it is a no after ${Math.round(a.seconds / 60) || 1} min)` : '', '.'),
      a.args ? h('pre', { class: 'max-h-24 w-full overflow-auto whitespace-pre-wrap break-words rounded-lg bg-white/70 p-2 font-mono text-[11px] dark:bg-slate-900/50' }, a.args) : null,
      h('div', { class: 'flex gap-2' }, btn('approve', 'Approve', 'btn-primary btn-sm'), btn('deny', 'Deny', 'btn-secondary btn-sm')));
  }

  /** What the assistant stopped to ask. The answer is yours: a choice, or your own words. Nothing continues until then. */
  function questionCard(q) {
    const send = async (box, answer) => {
      answer = String(answer || '').trim();
      if (!answer) return;
      box.querySelectorAll('button,input').forEach(b => { b.disabled = true; });
      try { await post('/v1/assistant/questions/' + encodeURIComponent(q.id), { answer }); }
      catch (err) { toast(err.message, 'error'); box.querySelectorAll('button,input').forEach(b => { b.disabled = false; }); }
    };
    const typed = h('input', { class: 'input min-w-0 flex-1 text-sm', type: 'text', maxlength: '1000', placeholder: q.options.length ? 'Or type your own answer' : 'Type your answer', 'aria-label': 'Your answer', 'data-question-input': q.id });
    const box = h('div', { class: amber + ' flex-col', 'data-question-id': q.id, role: 'group', 'aria-label': 'A question from the assistant' },
      h('div', { class: 'flex items-center gap-2 font-semibold' }, icon('ask', 'size-4 shrink-0'), 'The assistant needs an answer'),
      h('div', { class: 'text-sm' }, q.question),
      q.options.length ? h('div', { class: 'flex flex-wrap gap-2' }, q.options.map(o => h('button', { type: 'button', class: 'btn-secondary btn-sm', 'data-question-option': o, onclick: (e) => send(e.currentTarget.closest('[data-question-id]'), o) }, o))) : null,
      h('div', { class: 'flex gap-2' }, typed, h('button', { type: 'button', class: 'btn-primary btn-sm', 'data-question-send': q.id, onclick: (e) => send(e.currentTarget.closest('[data-question-id]'), typed.value) }, 'Send')));
    typed.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); send(box, typed.value); } });
    return box;
  }

  const shownText = 'w-full overflow-auto whitespace-pre-wrap break-words rounded-lg bg-white/70 p-2 font-mono text-[11px] dark:bg-slate-900/50';

  /**
   * A change the assistant wants to make, with the exact command or the file's content. Nothing runs until you answer:
   * once, for the rest of this chat or this kind of command (shown on the button), or no, with a note if you like.
   */
  function permissionCard(x) {
    const send = async (e, decision) => {
      const box = e.currentTarget.closest('[data-permission-id]');
      const controls = () => box.querySelectorAll('button,input');
      const feedback = decision === 'deny' ? (box.querySelector('input')?.value || '').trim() : '';
      controls().forEach(b => { b.disabled = true; });
      try { await post('/v1/assistant/approvals/' + encodeURIComponent(x.id), feedback ? { decision, feedback } : { decision }); }
      catch (err) { toast(err.message, 'error'); controls().forEach(b => { b.disabled = false; }); }
    };
    const plan = x.tool === 'approve_plan';
    const choices = permissionChoices(x);
    const note = x.note ? h('input', { class: 'input min-w-0 flex-1 text-sm', type: 'text', maxlength: '1000', placeholder: 'If not, say what to do instead (optional)', 'aria-label': 'What to do instead', 'data-permission-note': x.id }) : null;
    note?.addEventListener('keydown', (e) => { if (e.key === 'Enter' && note.value.trim()) { e.preventDefault(); send(e, 'deny'); } });
    return h('div', { class: amber + ' flex-col', 'data-permission-id': x.id, role: 'group', 'aria-label': 'Allow this change?' },
      h('div', { class: 'flex items-center gap-2 font-semibold' }, icon('shield', 'size-4 shrink-0'), permissionWording(x).title),
      h('div', { class: 'text-sm' }, permissionWording(x).lead),
      x.actions.length
        ? h('ol', { class: 'max-h-96 w-full space-y-2 overflow-auto', 'data-permission-plan': String(x.actions.length) },
          plan ? h('li', { class: 'text-sm font-semibold' }, x.command) : null,
          planItems(x.actions).map(i => h('li', { class: 'space-y-1' }, h('div', { class: 'break-all text-xs font-semibold' }, plan ? i.label : i.label.replace(/^1\. /, '')), h('pre', { class: shownText }, i.text))))
        : h('pre', { class: 'max-h-64 ' + shownText, 'data-permission-command': '' }, x.command),
      x.why ? h('div', { class: 'muted text-xs' }, x.why + '.') : null,
      h('div', { class: 'flex flex-wrap gap-2' },
        h('button', { type: 'button', class: 'btn-primary btn-sm', 'data-permission': 'approve', onclick: (e) => send(e, 'approve') }, choices.yes),
        choices.always ? h('button', { type: 'button', class: 'btn-secondary btn-sm', 'data-permission': 'always', title: choices.title, onclick: (e) => send(e, 'always') }, choices.always, h('code', { class: 'ml-1 break-all font-mono text-[11px]' }, choices.code)) : null,
        note ? null : h('button', { type: 'button', class: 'btn-ghost btn-sm', 'data-permission': 'deny', onclick: (e) => send(e, 'deny') }, 'Deny')),
      note ? h('div', { class: 'flex w-full gap-2' }, note, h('button', { type: 'button', class: 'btn-ghost btn-sm', 'data-permission': 'deny', onclick: (e) => send(e, 'deny') }, 'Deny')) : null);
  }

  /** The plan as a checklist: done, doing now, still to do. */
  function planBlock(plan) {
    if (!plan.length) return null;
    const done = plan.filter(i => i.status === 'done').length;
    return h('div', { class: 'rounded-xl border border-slate-200 p-3 dark:border-slate-700', 'data-plan': '' },
      h('div', { class: 'mb-1 flex items-center gap-2 text-xs font-semibold' }, icon('checklist', 'size-3.5'), 'Plan', h('span', { class: 'muted font-normal' }, done + ' of ' + plan.length + ' done')),
      h('ul', { class: 'space-y-1 text-sm' }, plan.map(i => h('li', { class: 'flex items-start gap-2', 'data-plan-item': i.status },
        h('span', { class: 'mt-0.5 shrink-0 ' + (i.status === 'done' ? 'text-emerald-600' : i.status === 'doing' ? 'text-brand-600' : 'text-slate-400') }, icon(i.status === 'done' ? 'check' : i.status === 'doing' ? 'play' : 'minus', 'size-3.5')),
        h('span', { class: i.status === 'done' ? 'muted line-through' : i.status === 'doing' ? 'font-medium' : '' }, i.text)))));
  }

  const RUN_WORD = { running: 'Running', waiting: 'Waiting for a person', succeeded: 'Succeeded', failed: 'Failed', cancelled: 'Cancelled' };
  const RUN_PILL = { running: 'pill-wait', waiting: 'pill-wait', succeeded: 'pill-ok', failed: 'pill-bad', cancelled: 'pill-idle' };
  const runStepIcon = (status) => status === 'running' ? STEP_ICON.running() : status === 'failed' ? STEP_ICON.failed()
    : status === 'succeeded' || status === 'cached' ? STEP_ICON.done() : icon(status === 'waiting' ? 'clock' : 'minus', 'size-3.5 shrink-0 text-slate-400');

  /**
   * The run a card started, live in the same place: its status, its steps and the end of what it produced. settled, when
   * given, hears once how it went; until then "Carry on" tells the assistant without waiting.
   */
  function showRun(box, a, started, link, settled) {
    box.className = 'space-y-2 rounded-xl border border-slate-200 p-3 text-xs dark:border-slate-700';
    box.setAttribute('data-run-card', '');
    const head = h('div', { class: 'flex flex-wrap items-center gap-2' });
    const body = h('div', { class: 'space-y-2' });
    // What the run asks has a place of its own, drawn again only when the question changes.
    const asking = h('div', {});
    let askedKey = '';
    const opened = new Set();
    const keptOpen = (name, forced) => ({ open: opened.has(name) || !!forced, ontoggle: (e) => { if (e.target.open) opened.add(name); else opened.delete(name); } });
    let waiting = !!settled, scrolled = [0, 0];
    const tell = (state, view) => { if (!waiting) return; waiting = false; skip?.remove(); settled(outcomeWords(state, view?.ask?.may)); };
    const skip = settled ? h('button', { type: 'button', class: 'btn-ghost btn-sm', 'data-run-skip': '', onclick: () => tell('running') }, 'Carry on without waiting') : null;
    mount(head, icon('play', 'size-4 shrink-0'), h('span', { class: 'min-w-0 flex-1 text-sm font-semibold' }, a.title || 'Run'));
    mount(box, head, body, asking, h('div', { class: 'flex flex-wrap items-center gap-2' }, h('a', { href: '#' + link, class: 'font-semibold underline', onclick: close }, OPEN_LABEL[a.kind] || 'Open the run'), skip));
    mount(body, h('div', { class: 'muted' }, started));
    followRun({
      read: () => get('/v1/assistant/actions/' + encodeURIComponent(a.id) + '/run'),
      show: (v) => {
        box.setAttribute('data-run-status', v.status);
        mount(head, icon('play', 'size-4 shrink-0'), h('span', { class: 'min-w-0 flex-1 text-sm font-semibold' }, v.title || a.title || 'Run'), h('span', { class: RUN_PILL[v.status] || 'pill-idle' }, RUN_WORD[v.status] || v.status));
        const steps = h('ul', { class: 'space-y-1' }, (v.steps || []).map(s => h('li', { class: 'flex items-center gap-2' }, runStepIcon(s.status), h('span', { class: 'min-w-0 flex-1 truncate' }, s.name), h('span', { class: 'muted' }, s.status))));
        // A redraw keeps the graph where the person scrolled it.
        const before = body.querySelector('[data-run-graph]');
        if (before) scrolled = [before.scrollLeft, before.scrollTop];
        const graph = v.graph?.nodes?.length ? runGraphView(v.graph) : null;
        mount(body,
          graph || steps,
          graph && v.steps?.length ? h('details', keptOpen('steps'), h('summary', { class: 'cursor-pointer underline' }, 'Steps in order'), h('div', { class: 'mt-1' }, steps)) : null,
          v.waiting && !v.ask ? h('div', { class: amber }, icon('ask', 'size-4 shrink-0'), h('span', {}, v.waiting)) : null,
          v.output ? h('details', keptOpen('output', v.status === 'failed'),
            h('summary', { class: 'cursor-pointer underline' }, v.status === 'failed' ? 'Why it failed' : 'What it produced'),
            h('pre', { class: 'mt-1 max-h-60 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-slate-50 p-2 font-mono text-[11px] dark:bg-slate-800/60' }, v.output)) : null);
        if (graph) [graph.scrollLeft, graph.scrollTop] = scrolled;
        if (askKey(v.ask) !== askedKey) { askedKey = askKey(v.ask); mount(asking, v.ask ? runAskView(v.ask) : null); }
      },
      settled: tell,
      alive: () => box.isConnected,
      sleep: (ms) => new Promise(r => setTimeout(r, ms)),
    });
  }

  /**
   * Something the assistant prepared inside Forgeline. Nothing has happened: the card lists the exact effects
   * (written by the server, not the model) and the file, and it only runs when you press Confirm.
   */
  function actionCard(a, decided) {
    const box = h('div', { class: amber + ' flex-col', 'data-action-id': a.id, 'data-kind': a.kind });
    const done = (text, link) => { box.replaceChildren(h('div', { class: 'flex items-center gap-2' }, icon('check', 'size-4 shrink-0'), h('span', {}, text),
      link ? h('a', { href: '#' + link, class: 'font-semibold underline', onclick: close }, 'Open') : null)); };
    const busy = (on) => box.querySelectorAll('button').forEach(b => { b.disabled = on; });
    const send = async (verb) => {
      busy(true);
      try {
        const r = await post('/v1/assistant/actions/' + encodeURIComponent(a.id) + '/' + verb);
        // A run card becomes the run: the assistant hears how it went, not only that it started.
        if (verb === 'confirm' && RUN_KINDS.has(a.kind)) return showRun(box, a, r.result || 'Started.', r.link, (outcome) => decided(verb, (r.result || '') + ' ' + outcome));
        verb === 'confirm' ? done(r.result || 'Done.', r.link) : done('Dismissed.');
        decided(verb, r.result);
      } catch (err) {
        toast(err.message, 'error');
        // The server refused it: the card is used up, so the cards behind it are not held back, and the assistant is told.
        if (err.status >= 400 && err.status < 500 && err.status !== 401) { mount(box, errorBox((a.title || 'This card') + ': ' + err.message)); decided('failed', err.message); }
        else busy(false);
      }
    };
    append(box, [
      h('div', { class: 'flex items-center gap-2 font-semibold' }, icon('bolt', 'size-4 shrink-0'), a.title || 'Waiting for you'),
      h('ul', { class: 'list-disc space-y-0.5 pl-5 text-xs' }, a.effects.map(e => h('li', {}, e))),
      a.detail ? h('details', {}, h('summary', { class: 'cursor-pointer text-xs underline' }, DETAIL_LABEL[a.kind] || 'Show the file'),
        h('pre', { class: 'mt-1 max-h-48 w-full overflow-auto whitespace-pre-wrap break-words rounded-lg bg-white/70 p-2 font-mono text-[11px] dark:bg-slate-900/50' }, a.detail)) : null,
      h('div', { class: 'flex gap-2' },
        h('button', { type: 'button', class: 'btn-primary btn-sm', 'data-action': 'confirm', onclick: () => send('confirm') }, 'Confirm'),
        h('button', { type: 'button', class: 'btn-secondary btn-sm', 'data-action': 'dismiss', onclick: () => send('dismiss') }, 'Dismiss'))]);
    if (a.done) { // autopilot already confirmed it
      if (RUN_KINDS.has(a.kind) && a.link) showRun(box, a, a.result || 'Started.', a.link); else done(a.result || 'Done.', a.link);
    }
    return box;
  }

  /**
   * The cards of one answer, one at a time: the next appears when you have decided the one before, and your answers go
   * back to the assistant as one message after the last, so it carries on and the conversation shows what you decided.
   */
  function cardQueue(run) {
    const queue = newQueue(), drawn = new Map();
    const rows = h('div', { class: 'space-y-3' }), foot = h('div', { class: 'muted px-1 text-xs', 'data-card-queue': '' });
    const node = h('div', { class: 'space-y-1.5' }, rows, foot);
    const update = () => {
      const v = queueView(run.actions, queue);
      for (const a of v.shown) {
        if (drawn.has(a.id)) continue;
        const card = actionCard(a, (verb, text) => { decide(queue, a, verb, text); update(); });
        drawn.set(a.id, card);
        rows.append(card);
      }
      foot.textContent = v.current && v.total > 1 ? `Card ${v.position} of ${v.total}` + (v.next.length ? ' · next: ' + v.next[0] : '') : '';
      const reply = takeReply(queue, run.actions, run.status === 'running');
      if (reply) follow(reply);
    };
    return { node, update };
  }

  /**
   * A note the assistant tried to keep. One it saved at once can be undone here; one it only suggested (because it
   * read data you did not type) is kept only if you say so. Either way the Memory page lists it.
   */
  function memoryCard(n) {
    const pending = n.status === 'pending';
    const act = async (e, fn) => {
      const box = e.currentTarget.closest('[data-memory-id]');
      box.querySelectorAll('button').forEach(b => { b.disabled = true; });
      try { await fn(); box.replaceChildren(h('span', { class: 'muted' }, 'Done.')); } catch (err) { toast(err.message, 'error'); box.querySelectorAll('button').forEach(b => { b.disabled = false; }); }
    };
    return h('div', { class: amber + ' flex-wrap items-center', 'data-memory-id': n.id, 'data-status': n.status },
      icon('sparkle', 'size-4 shrink-0'),
      h('div', { class: 'min-w-0 flex-1' }, h('b', {}, pending ? 'Keep this note? ' : 'Remembered: '), n.text,
        n.about === 'system' ? ' (about this system; an administrator confirms it)' : ''),
      pending && n.about !== 'system' ? h('button', { type: 'button', class: 'btn-primary btn-sm', 'data-memory': 'keep', onclick: (e) => act(e, () => post('/v1/assistant/memory/' + encodeURIComponent(n.id) + '/approve')) }, 'Keep') : null,
      n.about === 'system' && pending ? null : h('button', { type: 'button', class: 'btn-secondary btn-sm', 'data-memory': 'undo', onclick: (e) => act(e, () => del('/v1/assistant/memory/' + encodeURIComponent(n.id))) }, pending ? 'Discard' : 'Undo'));
  }

  /** A file the assistant made in your sandbox and offered: you fetch it as yourself, through the console. */
  function fileCard(f) {
    return h('div', { class: amber + ' flex-wrap items-center', 'data-file': f.path },
      icon('note', 'size-4 shrink-0'),
      h('div', { class: 'min-w-0 flex-1' }, h('b', {}, f.title || f.name), h('div', { class: 'muted text-xs break-all' }, f.name + ' · ' + bytes(f.size))),
      h('a', { class: 'btn-primary btn-sm', href: '/v1/assistant/files?path=' + encodeURIComponent(f.path), download: f.name, 'data-file-download': f.path }, icon('download', 'size-3.5'), 'Download'));
  }

  function actionsOf(run, cards) {
    if (!run.actions.length) return null;
    if (!cards.has('actions')) cards.set('actions', cardQueue(run));
    const q = cards.get('actions');
    q.update();
    return q.node;
  }

  /** The run so far: its lookups as cards, what it is doing, the answer as cards, and anything it filed. */
  function runNode(run, opened, cards, stop) {
    const cardFor = (id) => { if (!cards.has(id)) cards.set(id, proposalCard(id)); return cards.get(id); };
    const label = progressLabel(run);
    return h('div', { class: 'space-y-3' },
      planBlock(run.plan),
      stepsBlock(run, opened),
      run.questions.map(q => {
        if (q.state === 'waiting') { const k = 'question:' + q.id; if (!cards.has(k)) cards.set(k, questionCard(q)); return cards.get(k); }
        return h('div', { class: 'text-sm', 'data-question-done': q.id }, h('span', { class: 'muted' }, q.question + ' '), q.state === 'answered' ? h('b', {}, '→ ' + q.answer) : h('span', { class: 'muted' }, '(no answer; it went on with its best guess)'));
      }),
      run.permissions.map(x => {
        if (x.state === 'waiting') { const k = 'permission:' + x.id; if (!cards.has(k)) cards.set(k, permissionCard(x)); return cards.get(k); }
        const said = { approve: 'Allowed once', always: permissionChoices(x).allowed || 'Allowed', deny: 'Not allowed', expired: 'No answer, so it did not run' }[x.state] || x.state;
        if (x.actions.length && x.state === 'approve') return h('div', { class: 'text-sm', 'data-permission-done': x.id }, h('b', {}, 'Plan approved: '), x.command);
        return h('div', { class: 'text-sm', 'data-permission-done': x.id }, h('b', {}, said + ': '), h('code', { class: 'break-all font-mono text-[11px]' }, x.command));
      }),
      run.memFiles.map((f, i) => h('div', { class: 'text-sm', 'data-memory-file': String(i) }, icon('sparkle', 'mr-1 inline size-3.5 text-brand-600 dark:text-brand-300'),
        h('b', {}, { create: 'Saved to memory: ', edit: 'Updated in memory: ', rename: 'Renamed in memory: ', delete: 'Removed from memory: ' }[f.action] || 'Memory: '), h('code', { class: 'break-all font-mono text-[11px]' }, f.path),
        f.pending ? h('span', { class: 'muted' }, ' (waiting for you to keep it, on the Memory page)') : null)),
      run.autoActions.map((x, i) => h('div', { class: 'text-sm', 'data-autopilot-action': String(i) }, h('b', {}, 'Autopilot ran: '), h('code', { class: 'break-all font-mono text-[11px]' }, x.command), x.account ? h('span', { class: 'muted' }, ' (' + x.account + ')') : null)),
      run.approvals.filter(a => a.state === 'waiting').map(approvalCard),
      label ? h('div', { class: 'flex items-center gap-2 text-sm muted', role: 'status' }, h('span', { class: 'size-2 animate-pulse-dot rounded-full bg-brand-500' }), label,
        h('button', { class: 'btn-ghost btn-sm ml-auto', type: 'button', id: 'assistant-stop', onclick: stop }, icon('stop', 'size-3'), 'Stop')) : null,
      run.status === 'stopped' ? h('p', { class: 'muted text-xs' }, 'Stopped. Nothing more was looked up.') : null,
      run.text ? h('div', { class: 'text-sm leading-relaxed' }, renderReply(run.text, { codeBlock: viewBlocks(run.views, codeBlock, { send: follow, cache: viewCache(cards) }) })) : null,
      run.error ? errorBox(run.error) : null,
      run.proposals.map(cardFor),
      actionsOf(run, cards),
      run.files.map(f => { const k = 'file:' + f.path; if (!cards.has(k)) cards.set(k, fileCard(f)); return cards.get(k); }),
      run.memories.map(n => { const k = 'memory:' + n.id; if (!cards.has(k)) cards.set(k, memoryCard(n)); return cards.get(k); }),
      run.environments.length ? h('div', { class: amber, 'data-filed': 'environment' }, icon('server', 'mt-0.5 size-4 shrink-0'), h('div', {}, 'Environment requested. Nothing exists until an administrator approves: ',
        h('a', { href: '#/environments', class: 'font-semibold underline', onclick: close }, 'see Environments'))) : null,
      run.status === 'finished' && run.context ? h('div', { class: 'muted text-[11px]' }, 'Based on: ' + run.context) : null);
  }

  /** Each view is drawn once, so grouping and the filter survive the panel redrawing as the answer arrives. */
  function viewCache(cards) {
    if (!cards.has('views')) cards.set('views', new Map());
    return cards.get('views');
  }

  function empty() {
    const c = pageContext();
    const can = (ic, title, text) => h('li', { class: 'flex gap-3' },
      h('span', { class: 'mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-lg bg-brand-50 text-brand-700 dark:bg-brand-500/15 dark:text-brand-200' }, icon(ic, 'size-4')),
      h('div', {}, h('div', { class: 'font-medium' }, title), h('div', { class: 'muted text-xs' }, text)));
    mount(list, h('div', { class: 'space-y-5 text-sm', id: 'assistant-welcome' },
      h('div', {}, h('h3', { class: 'font-display text-lg font-bold' }, 'How can I help?'),
        h('p', { class: 'muted text-xs' }, 'I can see ' + c.label + ' and what your role can see. I never see secret values.')),
      h('ul', { class: 'space-y-3' },
        can('search', 'Explain', 'Why a run failed, what is running in your cloud, what needs attention.'),
        can('flow', 'Prepare', 'Pipelines, runs and environments. Nothing happens until you press Confirm.'),
        can('shield', 'Change', 'On an account you marked for it, I show you the exact command and wait for your yes. On every other account a change is a proposal that an administrator approves.')),
      h('div', {}, h('div', { class: 'h-section mb-2' }, 'Try asking'),
        h('div', { class: 'flex flex-col gap-2' }, (SUGGESTIONS[c.kind] || SUGGESTIONS.none).map(q =>
          h('button', { class: 'flex items-center gap-2 rounded-xl border border-slate-200 bg-white px-3 py-2 text-left text-sm transition-colors hover:border-brand-300 hover:bg-brand-50/50 dark:border-slate-700 dark:bg-slate-900 dark:hover:border-brand-500/50', type: 'button', onclick: () => ask(q) },
            icon('sparkle', 'size-3.5 shrink-0 text-brand-600 dark:text-brand-300'), h('span', {}, q)))))));
  }

  let queued = '';
  /** Sends your answers to cards as your next message, now or when the assistant has finished what it is saying. */
  function follow(text) { if (busy) queued = (queued ? queued + ' ' : '') + text; else ask(text); }

  async function ask(question, join) {
    const q = join ? join.question : (question ?? input.value).trim();
    if (!q || busy) return;
    if (!history.length) list.replaceChildren();
    list.querySelector('[data-carry-out]')?.remove();
    const sentMode = apOn ? 'autopilot' : workMode;
    const askedIn = conversation; // the page may move to another chat while this one works
    busy = true; sendBtn.disabled = true; input.value = '';
    const run = newRun(), opened = new Set(), cards = new Map(), ctl = new AbortController();
    liveCtl = ctl;
    const host = h('div', { 'data-turn': 'assistant' });
    list.append(userBubble(q), host);
    // Stopping is something you ask the server for: closing or reloading the page does not end what it is doing.
    const stop = async () => {
      const id = run.conversation || (join && join.conversation) || conversation;
      if (id) { try { await post('/v1/assistant/runs/' + encodeURIComponent(id) + '/stop'); } catch { /* it may have just finished */ } }
      ctl.abort();
    };
    const draw = () => {
      const near = list.scrollHeight - list.scrollTop - list.clientHeight < 120;
      mount(host, runNode(run, opened, cards, stop));
      drawCanvas(run);
      if (near) list.scrollTop = list.scrollHeight;
    };
    draw(); list.scrollTop = list.scrollHeight;
    const c = pageContext();
    try {
      const onEvent = (ev) => {
        applyEvent(run, ev);
        // The server names the conversation with its first event: the sidebar lists it and, on the Chat page, the address follows.
        if (run.conversation && run.conversation !== conversation && pageIsStillIn(conversation, askedIn)) {
          conversation = run.conversation; saveConversation(who, conversation); rememberMode(); if (offered) keep(); chatsChanged();
          if (chatMode && isChatPath(currentPath()) && location.hash !== '#' + chatPath(conversation)) window.history.replaceState(null, '', '#' + chatPath(conversation));
        } if (run.autopilot) { apLeft = run.autopilot; if (run.autopilot.state === 'off') apOn = false; drawAutopilot(); } draw(); };
      if (join) {
        await streamGet('/v1/assistant/runs/' + encodeURIComponent(join.conversation) + '/stream', onEvent, ctl.signal);
      } else {
        const body = { message: q, history: history.map(t => ({ role: t.role, content: t.content })), conversationId: conversation, context: { kind: c.kind, id: c.id, path: c.path, label: c.where } };
        Object.assign(body, modeFields(workMode, apOn, limitsBody()), choiceFields(choice, offered));
    readAllow();
        await streamPost('/v1/assistant/runs', body, onEvent, ctl.signal);
      }
      if (run.status === 'running') { run.status = 'error'; run.error = 'The connection closed before the assistant finished.'; }
    } catch (e) {
      if (e && e.name === 'AbortError') run.status = 'stopped';
      else { run.status = 'error'; run.error = e.message; if (apOn && /autopilot/i.test(e.message)) { apOn = false; apAllowed = false; drawAutopilot(); } }
    }
    closeRun(run);
    draw();
    const here = pageIsStillIn(conversation, askedIn) || conversation === run.conversation; // not a chat switched to meanwhile
    if (run.conversation && here) { conversation = run.conversation; saveConversation(who, conversation); chatsChanged(); }
    if (!here) { /* it is saved on the server; opening that chat shows it */ }
    else if (run.status === 'finished') history.push({ role: 'user', content: q }, { role: 'assistant', content: run.text, views: run.views });
    else if (run.status === 'stopped' || run.status === 'error') history.push({ role: 'user', content: q }, { role: 'assistant', content: ((run.text || '') + '\n\n(Interrupted: ' + (run.status === 'stopped' ? 'stopped by you' : 'it failed: ' + (run.error || 'no reason given')) + '.)').trim() }); // kept, so "continue" has something to continue
    busy = false; sendBtn.disabled = false; input.focus();
    const choices = carryOutChoices(sentMode, run.status);
    if (choices.length) {
      list.append(h('div', { class: 'flex flex-wrap gap-2', 'data-carry-out': '' }, choices.map(c => h('button', { type: 'button', class: c.mode === 'ask' ? 'btn-primary btn-sm' : 'btn-secondary btn-sm', 'data-carry-out-mode': c.mode, onclick: () => { setMode(c.mode); ask(CARRY_OUT); } }, c.label))));
      list.scrollTop = list.scrollHeight;
    }
    if (queued) { const q2 = queued; queued = ''; ask(q2); }
  }

  /** Your saved conversations: open one to carry on from it, or delete it. They are private to you. */
  async function showHistory() {
    if (busy) return;
    let rows;
    try { rows = await get('/v1/assistant/conversations'); } catch (e) { return mount(list, errorBox(e.message)); }
    const back = h('button', { class: 'btn-ghost btn-sm', type: 'button', onclick: () => (history.length ? restore() : empty()) }, 'Back');
    mount(list, h('div', { class: 'space-y-2', id: 'assistant-history-list' },
      h('div', { class: 'flex items-center justify-between' }, h('h3', { class: 'text-sm font-semibold' }, 'Your conversations'), back),
      rows.length ? rows.slice(0, 30).map(c => h('div', { class: 'flex items-center gap-1 rounded-lg border border-slate-200 dark:border-slate-700', 'data-conversation': c.id },
        h('button', { class: 'min-w-0 flex-1 px-3 py-2 text-left text-sm', type: 'button', onclick: () => openConversation(c.id) },
          h('div', { class: 'truncate font-medium' }, c.title || 'Untitled'),
          h('div', { class: 'muted text-xs' }, relTime(c.updated) + (c.refs && c.refs.length ? ' · filed ' + c.refs.length : ''))),
        h('button', { class: 'btn-ghost btn-sm', type: 'button', 'aria-label': 'Delete this conversation', onclick: async () => {
          try { await del('/v1/assistant/conversations/' + encodeURIComponent(c.id)); if (conversation === c.id) { history.length = 0; conversation = ''; saveConversation(who, ''); } chatsChanged(); showHistory(); } catch (e) { toast(e.message, 'error'); }
        } }, icon('trash', 'size-4')))) : h('p', { class: 'muted text-sm' }, 'Nothing yet. Conversations are saved as you have them.')));
  }

  /** Shows what is in `history` again, after the history list. */
  function restore() {
    list.replaceChildren();
    for (let i = 0; i < history.length; i++) {
      const t = history[i];
      list.append(t.role === 'user' ? userBubble(t.content) : h('div', { 'data-turn': 'assistant' }, renderReply(t.content, { codeBlock: viewBlocks(t.views, codeBlock, { send: follow }) })));
    }
    list.scrollTop = list.scrollHeight;
  }

  // Which harness and model the next message runs on (design note 070), picked under the message box.
  let offered = null, choice = {};
  const harnessSel = h('select', { class: 'input h-7 w-auto max-w-[11rem] px-2 py-0 text-xs', id: 'assistant-harness', 'aria-label': 'Harness', onchange: () => { choice = usable({ harness: harnessSel.value }, offered); keep(); drawHarness(); } });
  const modelSel = h('select', { class: 'input h-7 w-auto max-w-[16rem] px-2 py-0 text-xs', id: 'assistant-model', 'aria-label': 'Model', onchange: () => {
    if (modelSel.value === OTHER) { modelText.classList.remove('hidden'); modelText.focus(); return; }
    choice = { ...choice, model: modelSel.value }; keep(); drawHarness();
  } });
  const modelText = h('input', { class: 'input hidden h-7 w-40 px-2 text-xs', id: 'assistant-model-name', maxlength: '80', placeholder: 'model name', 'aria-label': 'Model name', onchange: () => { choice = { ...choice, model: modelText.value.trim() }; keep(); drawHarness(); } });
  const harnessBar = h('div', { class: 'flex hidden flex-wrap items-center gap-2', id: 'assistant-harness-bar' }, harnessSel, modelSel, modelText);
  const keep = () => storeChoices(keepChoice(storedChoices(), who, conversation, choice));
  /** The choice this chat was left on, or the last one for a new chat. */
  function loadChoice() { if (offered) { choice = usable(choiceOf(storedChoices(), who, conversation), offered); drawHarness(); } }
  function drawHarness() {
    const list = offered.harnesses;
    // Nothing to choose between: nothing to show.
    harnessBar.classList.toggle('hidden', !list.some(x => x.models.length > 1 || x.custom_model) && list.length < 2);
    const cur = list.find(x => x.id === choice.harness);
    if (!cur) return;
    mount(harnessSel, list.map(x => h('option', { value: x.id, title: x.note }, x.label)));
    harnessSel.value = cur.id; harnessSel.title = cur.note;
    const models = [...cur.models];
    if (choice.model && !models.some(m => m.id === choice.model)) models.push({ id: choice.model, label: choice.model });
    mount(modelSel, models.map(m => h('option', { value: m.id }, m.label)), cur.custom_model ? h('option', { value: OTHER }, 'Other model…') : null);
    modelSel.value = choice.model || '';
    modelText.classList.add('hidden'); modelText.value = '';
  }
  // Full control, the administrator's "allow all" (design note 071). Turning it on takes a second click.
  let allowAll = null, allowSure = false;
  const allowBtn = h('button', { type: 'button', class: 'btn-ghost btn-sm hidden', id: 'assistant-full-control', role: 'switch', onclick: async () => {
    if (!allowAll.enabled && !allowSure) { allowSure = true; drawAllow(); return; }
    try { allowAll = await put('/v1/assistant/full-control', { enabled: !allowAll.enabled }); } catch (e) { toast(e.message, 'error'); }
    allowSure = false; drawAllow();
  }, onblur: () => { if (allowSure) { allowSure = false; drawAllow(); } } });
  function drawAllow() {
    allowBtn.classList.toggle('hidden', !allowAll || !allowAll.may_switch);
    if (!allowAll) return;
    allowBtn.setAttribute('aria-checked', String(allowAll.enabled));
    allowBtn.title = 'Full control: no approval cards in administrators\u2019 chats; it may read secrets and data; deleting still asks';
    allowBtn.textContent = allowAll.enabled ? 'Allow all: on' : allowSure ? 'Click again to allow all' : 'Allow all: off';
    allowBtn.classList.toggle('text-amber-700', allowAll.enabled || allowSure);
  }
  // It is shown as it is now: read again after each message, and when the settings page changes it.
  const readAllow = () => get('/v1/assistant/full-control').then(r => { allowAll = r; drawAllow(); }).catch(() => { /* not shown */ });
  readAllow();
  window.addEventListener('forgeline:full-control', readAllow);
  const harnessKnown = get('/v1/assistant/harnesses').then(r => { offered = r; loadChoice(); }).catch(() => { /* the setting answers */ });

  /** Starts a conversation that is not saved yet; the server saves it with the first answer. */
  function startNew() { canvasShut = false; drawCanvas(null); history.length = 0; conversation = ''; saveConversation(who, ''); apOn = apDefault; apLeft = null; workMode = 'ask'; drawAutopilot(); loadChoice(); empty(); }

  async function openConversation(id, quiet) {
    let c;
    try { c = await get('/v1/assistant/conversations/' + encodeURIComponent(id)); } catch (e) { if (!quiet) toast(e.message, 'error'); return false; }
    canvasShut = false; drawCanvas(null);
    history.length = 0;
    for (const m of c.messages) history.push({ role: m.role, content: m.text, views: m.views || [] });
    conversation = c.id; saveConversation(who, c.id); apOn = false; apLeft = null; workMode = modeOf(storedModes(), who, c.id); drawAutopilot(); loadChoice();
    // Autopilot is still on if it was left on (and has not run out): the server says.
    get('/v1/assistant/autopilot?conversation=' + encodeURIComponent(c.id)).then(r => {
      if (r.on && conversation === c.id) { apOn = true; apLeft = { state: 'on', used: r.used || 0, steps: r.steps || 0, untilMs: r.untilMs || 0 }; drawAutopilot(); }
    }).catch(() => { /* shown as off; the next message says */ });
    restore();
    return true;
  }

  /** A reload, or closing and opening the panel, brings back the conversation, and joins what the assistant is still working on. */
  async function resume() {
    let active = [];
    try { active = (await get('/v1/assistant/runs/active')).runs || []; } catch { /* nothing to join */ }
    const pick = pickResume({ own: ownConversation(who), last: savedConversation(who), active });
    if (pick.join) {
      const run = active.find(r => r.conversation === pick.join);
      if (!await openConversation(run.conversation, true)) { history.length = 0; list.replaceChildren(); conversation = run.conversation; }
      return ask(null, { conversation: run.conversation, question: run.question });
    }
    if (pick.open && await openConversation(pick.open, true)) return;
    empty();
  }

  // Autopilot has no limit unless you set one here (minutes and/or steps). It can be switched on at any time, also while the
  // assistant is working: what it is waiting to ask is answered, and what it asks next runs.
  const apMin = h('input', { class: 'input h-7 w-20 px-2 text-xs', type: 'number', min: '1', placeholder: 'minutes', id: 'assistant-autopilot-minutes', 'aria-label': 'Optional time limit in minutes' });
  const apSteps = h('input', { class: 'input h-7 w-20 px-2 text-xs', type: 'number', min: '1', placeholder: 'steps', id: 'assistant-autopilot-steps', 'aria-label': 'Optional limit in steps' });
  const apLimits = h('span', { class: 'hidden items-center gap-1 text-xs', id: 'assistant-autopilot-limits' }, h('span', { class: 'muted' }, 'Optional limit:'), apMin, apSteps);
  const apLimitBtn = h('button', { class: 'btn-ghost btn-sm text-xs', type: 'button', id: 'assistant-autopilot-limit-btn', onclick: () => { apLimits.classList.toggle('hidden'); apLimits.classList.toggle('flex'); } }, 'Set a limit');
  const limitsBody = () => { const o = {}; if (Number(apMin.value) > 0) o.minutes = Number(apMin.value); if (Number(apSteps.value) > 0) o.steps = Number(apSteps.value); return o; };
  const apBtn = h('button', { class: 'btn-ghost btn-sm', type: 'button', id: 'assistant-autopilot', role: 'switch', 'aria-checked': 'false', title: 'Let the assistant keep working without stopping to ask, until you stop it. Inside the sandbox its commands run without a card; it still asks before anything on a protected account, IAM, or a rule that says no.', onclick: async () => {
    apOn = !apOn; apLeft = null; if (apOn) workMode = 'ask'; drawAutopilot();
    if (apOn && conversation) { // switched on mid-conversation, maybe mid-answer: tell the server now
      try { await post('/v1/assistant/autopilot/start', { conversation, ...limitsBody() }); } catch (e) { toast(e.message, 'error'); apOn = false; drawAutopilot(); }
    } else if (!apOn && conversation) { try { await post('/v1/assistant/autopilot/stop', { conversation }); } catch { /* it ends with the next message anyway */ } }
  } });
  const apStop = h('button', { class: 'btn-secondary btn-sm', type: 'button', id: 'assistant-autopilot-stop', onclick: async () => {
    apOn = false; drawAutopilot();
    try { await post('/v1/assistant/autopilot/stop', { conversation }); } catch (e) { toast(e.message, 'error'); }
  } }, icon('stop', 'size-3'), 'Stop autopilot');
  const apBar = h('div', { class: 'flex flex-wrap items-center gap-2', id: 'assistant-autopilot-bar' }, apBtn, apStop, apLimitBtn, apLimits);
  /** Choosing a mode switches autopilot off: only one way of working is on at a time. */
  function setMode(mode) {
    workMode = mode; rememberMode();
    if (apOn) { apOn = false; apLeft = null; if (conversation) post('/v1/assistant/autopilot/stop', { conversation }).catch(() => { /* it ends with the next message anyway */ }); }
    drawAutopilot();
  }
  const modeBtns = MODES.map(m => h('button', { type: 'button', role: 'radio', 'data-work-mode': m.id, title: m.title, onclick: () => setMode(m.id) }, m.label));
  const modeBar = h('div', { class: 'flex rounded-lg border border-slate-200 p-0.5 dark:border-slate-700', role: 'radiogroup', 'aria-label': 'How the assistant works' }, modeBtns);
  /** The switch, and while it is on, what is left of a limit if one was set. */
  function drawAutopilot() {
    for (const b of modeBtns) {
      const on = !apOn && b.getAttribute('data-work-mode') === workMode;
      b.setAttribute('aria-checked', String(on));
      b.className = 'rounded-md px-2 py-1 text-xs font-medium ' + (on ? 'bg-brand-50 text-brand-700 dark:bg-brand-500/15 dark:text-brand-200' : 'muted hover:bg-slate-100 dark:hover:bg-slate-800');
    }
    apBar.classList.toggle('hidden', !apAllowed);
    apBtn.setAttribute('aria-checked', String(apOn));
    apStop.classList.toggle('hidden', !apOn);
    let text = 'Autopilot off';
    if (apOn) {
      text = 'Autopilot on';
      const parts = [];
      if (apLeft && apLeft.steps) parts.push(apLeft.used + ' of ' + apLeft.steps + ' steps');
      if (apLeft && apLeft.untilMs) parts.push(Math.max(0, Math.ceil((apLeft.untilMs - Date.now()) / 60000)) + ' min left');
      const l = limitsBody();
      if (!parts.length && !(apLeft && apLeft.state) && (l.minutes || l.steps)) parts.push('limit: ' + [l.minutes && l.minutes + ' min', l.steps && l.steps + ' steps'].filter(Boolean).join(', '));
      text += ' · ' + (parts.length ? parts.join(' · ') : 'no limit');
    }
    mount(apBtn, icon('bolt', 'size-3.5'), text);
    apBtn.classList.toggle('text-amber-700', apOn); apBtn.classList.toggle('dark:text-amber-300', apOn);
  }
  const apKnown = get('/v1/assistant/autopilot').then(r => {
    apAllowed = r.allowed !== false; apDefault = !!r.on_by_default;
    if (!conversation && !history.length && workMode === 'ask') apOn = apDefault;
    drawAutopilot();
  }).catch(() => drawAutopilot());
  const form = h('form', { class: 'shrink-0 border-t border-slate-200 p-3 dark:border-slate-800', onsubmit: (e) => { e.preventDefault(); ask(); } },
    h('div', { class: 'flex items-end gap-2 rounded-2xl border border-slate-300 bg-white p-1.5 pl-3 shadow-sm focus-within:border-brand-500 focus-within:ring-2 focus-within:ring-brand-500/25 dark:border-slate-700 dark:bg-slate-900' }, input, sendBtn),
    h('div', { class: 'mt-1.5 flex flex-wrap items-center gap-2 px-1' }, harnessBar, modeBar, apBar, allowBtn),
    h('div', { class: 'muted mt-1.5 px-1 text-[11px]' }, 'Enter to send, Shift and Enter for a new line. Type / for agents, skills and MCP servers. Every answer is saved in your conversations.'));
  attachSlashMenu(input, form, role); // before the Enter handler below, so choosing from the menu is not sending
  input.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); form.requestSubmit(); } });

  const root = document.documentElement;
  const modeBtn = h('button', { class: 'btn-ghost btn-sm size-8 p-0', type: 'button', id: 'assistant-mode', onclick: () => { prefs.mode = prefs.mode === 'dock' ? 'float' : 'dock'; savePrefs(prefs); layout(); } });
  const wideBtn = h('button', { class: 'btn-ghost btn-sm size-8 p-0', type: 'button', id: 'assistant-wide', onclick: () => {
    prefs.dockW = dockWidth(prefs.dockW, innerWidth) >= wideDockWidth(innerWidth) ? 520 : wideDockWidth(innerWidth);
    savePrefs(prefs); layout();
  } });
  const handle = h('div', { class: 'absolute inset-y-0 -left-1.5 z-10 hidden w-3 cursor-col-resize touch-none after:absolute after:inset-y-0 after:left-1 after:w-0.5 after:bg-transparent hover:after:bg-brand-500 focus-visible:after:bg-brand-500', id: 'assistant-resize',
    role: 'separator', 'aria-orientation': 'vertical', 'aria-label': 'Resize the assistant. Use the left and right arrow keys.', tabindex: '0' });
  // Full page lasts until the person goes back or opens another page: it is not remembered. On the Chat page it is the page.
  let full = false;
  let chatMode = false;
  const fullBtn = h('button', { class: 'btn-ghost btn-sm hidden lg:inline-flex', type: 'button', id: 'assistant-full', onclick: () => { full = !full; layout(); fullBtn.focus(); } }); // focus inside, so Escape works
  const hdrBtn = (props, ic) => h('button', { class: 'btn-ghost btn-sm size-8 p-0', type: 'button', title: props['aria-label'], ...props }, icon(ic));
  const header = h('div', { class: 'flex shrink-0 items-center justify-between gap-2 border-b border-slate-200 px-4 py-3 dark:border-slate-800', id: 'assistant-header' },
    h('div', { class: 'flex min-w-0 items-center gap-2.5' },
      h('span', { class: 'flex size-8 shrink-0 items-center justify-center rounded-lg bg-brand-600 text-white' }, icon('sparkle', 'size-4')),
      h('div', { class: 'min-w-0' }, h('div', { class: 'font-display text-[15px] font-bold leading-tight' }, 'Assistant'), h('div', { class: 'muted truncate text-xs' }, 'Looking at ', ctxLabel))),
    h('div', { class: 'flex items-center gap-0.5' },
      h('button', { class: 'btn-ghost btn-sm', type: 'button', id: 'assistant-new', title: 'Start a new conversation', onclick: () => { if (chatMode) { location.hash = '#' + chatPath('new'); return; } startNew(); } }, icon('plus', 'size-3.5'), h('span', { class: 'hidden sm:inline' }, 'New')),
      hdrBtn({ id: 'assistant-history', 'aria-label': 'Your past conversations', onclick: showHistory }, 'history'),
      h('span', { class: 'mx-1 h-5 w-px bg-slate-200 dark:bg-slate-700', 'aria-hidden': 'true' }),
      fullBtn, wideBtn, modeBtn,
      hdrBtn({ 'aria-label': 'Close the assistant', onclick: close }, 'x')));
  // The canvas (design note 062, slice 4): on the Chat page it opens by itself beside the conversation when a run
  // has made or is changing something, and the person can close it. A plain answer never opens it.
  let canvasShut = false, canvasShown = false;
  const canvasPane = h('aside', { id: 'chat-canvas', 'aria-label': 'What the assistant is doing', class: 'absolute inset-y-0 right-0 hidden w-80 flex-col overflow-y-auto border-l border-slate-200 bg-slate-50 p-4 dark:border-slate-800 dark:bg-slate-950' });
  const DOT = { todo: 'bg-slate-300', doing: 'bg-brand-500 animate-pulse', done: 'bg-emerald-500', waiting: 'bg-amber-500' };
  function drawCanvas(run) {
    const items = run ? canvasItems(run) : [];
    const open = chatMode && full && !canvasShut && items.length > 0 && canvasOpens(run);
    canvasPane.classList.toggle('hidden', !open); canvasPane.classList.toggle('flex', open);
    panel.classList.toggle('lg:pr-80', open); canvasShown = open;
    if (!open) return;
    mount(canvasPane,
      h('div', { class: 'mb-3 flex items-center justify-between' }, h('h3', { class: 'text-sm font-semibold' }, 'What I am doing'),
        h('button', { class: 'btn-ghost btn-sm size-8 p-0', type: 'button', id: 'chat-canvas-close', 'aria-label': 'Close this panel', onclick: () => { canvasShut = true; drawCanvas(run); } }, icon('x'))),
      h('ul', { class: 'space-y-2' }, items.map(i => h('li', { class: 'rounded-lg border border-slate-200 bg-white p-2.5 text-sm dark:border-slate-700 dark:bg-slate-900', 'data-canvas-kind': i.kind, 'data-state': i.state },
        h('div', { class: 'flex items-start gap-2' }, h('span', { class: 'mt-1.5 size-2 shrink-0 rounded-full ' + DOT[i.state], 'aria-hidden': 'true' }),
          h('div', { class: 'min-w-0' }, h('div', { class: 'muted text-[11px] uppercase tracking-wide' }, i.kind + ' · ' + i.state),
            i.link ? h('a', { href: '#' + i.link, class: 'break-words font-medium underline' }, i.title) : h('div', { class: 'break-words font-medium' }, i.title)))))));
  }
  const panel = h('aside', { class: DOCK_CLASS, role: 'dialog', 'aria-label': 'Assistant', id: 'assistant-panel' }, handle, header, list, form, canvasPane);
  panel.addEventListener('keydown', (e) => { if (e.key !== 'Escape' || chatMode) return; if (full) { full = false; layout(); } else close(); });
  // A link followed from the conversation has to show its page.
  const leaveFull = () => { if (full && !chatMode) { full = false; layout(); } };
  addEventListener('hashchange', leaveFull);

  /** Applies the saved mode and size, kept inside the window. Docked: a width the page makes room for. Floating: a window. */
  function layout() {
    const vw = innerWidth, vh = innerHeight, docked = !full && prefs.mode === 'dock';
    panel.className = full ? FULL_CLASS : docked ? DOCK_CLASS : FLOAT_CLASS;
    if (canvasShown && full) panel.classList.add('lg:pr-80'); else if (!full) { canvasPane.classList.add('hidden'); canvasPane.classList.remove('flex'); canvasShown = false; }
    handle.classList.toggle('lg:block', docked);
    fullBtn.textContent = full ? 'Side panel' : 'Full page';
    fullBtn.title = full ? 'Show the page beside the assistant again' : 'Give the assistant the whole page';
    modeBtn.classList.toggle('hidden', full);
    if (full) {
      root.style.removeProperty('--assistant-w');
      panel.style.left = panel.style.top = panel.style.width = panel.style.height = '';
    } else if (docked) {
      prefs.dockW = dockWidth(prefs.dockW, vw);
      root.style.setProperty('--assistant-w', prefs.dockW + 'px');
      panel.style.left = panel.style.top = panel.style.width = panel.style.height = '';
      handle.setAttribute('aria-valuenow', String(prefs.dockW));
    } else {
      root.style.removeProperty('--assistant-w');
      const r = floatRect(prefs.float, vw, vh);
      prefs.float = r;
      panel.style.left = r.x + 'px'; panel.style.top = r.y + 'px'; panel.style.width = r.w + 'px'; panel.style.height = r.h + 'px';
    }
    const wide = docked && prefs.dockW >= wideDockWidth(vw);
    wideBtn.classList.toggle('hidden', !docked);
    wideBtn.replaceChildren(icon(wide ? 'shrink' : 'expand'));
    wideBtn.setAttribute('aria-label', wide ? 'Make the assistant narrower' : 'Make the assistant wider'); wideBtn.title = wideBtn.getAttribute('aria-label');
    modeBtn.replaceChildren(icon(docked ? 'window' : 'dock'));
    modeBtn.setAttribute('aria-label', docked ? 'Float the assistant as a window' : 'Dock the assistant to the side'); modeBtn.title = modeBtn.getAttribute('aria-label');
    header.classList.toggle('cursor-move', !docked && !full);
  }

  // Docked: drag the left edge, or use the arrow keys on it.
  handle.addEventListener('pointerdown', (e) => {
    handle.setPointerCapture(e.pointerId);
    const move = (ev) => { prefs.dockW = dockWidth(innerWidth - ev.clientX, innerWidth); layout(); };
    const up = () => { handle.removeEventListener('pointermove', move); handle.removeEventListener('pointerup', up); handle.removeEventListener('pointercancel', up); savePrefs(prefs); };
    handle.addEventListener('pointermove', move); handle.addEventListener('pointerup', up); handle.addEventListener('pointercancel', up);
  });
  handle.addEventListener('keydown', (e) => {
    const step = (e.shiftKey ? 96 : 24) * (e.key === 'ArrowLeft' ? 1 : e.key === 'ArrowRight' ? -1 : 0);
    if (!step) return;
    e.preventDefault(); e.stopPropagation();
    prefs.dockW = dockWidth(prefs.dockW + step, innerWidth); layout(); savePrefs(prefs);
  });

  // Floating: drag by the header; the browser's own corner handle resizes, and the size is remembered.
  header.addEventListener('pointerdown', (e) => {
    if (full || prefs.mode !== 'float' || e.target.closest('button')) return;
    header.setPointerCapture(e.pointerId);
    const start = { px: e.clientX, py: e.clientY, ...floatRect(prefs.float, innerWidth, innerHeight) };
    const move = (ev) => { prefs.float = { ...start, x: start.x + ev.clientX - start.px, y: start.y + ev.clientY - start.py }; layout(); };
    const up = () => { header.removeEventListener('pointermove', move); header.removeEventListener('pointerup', up); header.removeEventListener('pointercancel', up); savePrefs(prefs); };
    header.addEventListener('pointermove', move); header.addEventListener('pointerup', up); header.addEventListener('pointercancel', up);
  });
  const sizeWatch = typeof ResizeObserver === 'function' ? new ResizeObserver(() => {
    if (full || prefs.mode !== 'float') return;
    const b = panel.getBoundingClientRect();
    if (Math.abs(b.width - prefs.float.w) > 1 || Math.abs(b.height - prefs.float.h) > 1) { prefs.float = { ...prefs.float, w: b.width, h: b.height }; savePrefs(prefs); }
  }) : null;
  sizeWatch?.observe(panel);
  const onResize = () => layout();
  addEventListener('resize', onResize);
  panel.layout = layout;
  panel.dispose = () => { liveCtl?.abort(); removeEventListener('resize', onResize); removeEventListener('hashchange', refreshCtx); removeEventListener('hashchange', leaveFull); sizeWatch?.disconnect(); root.style.removeProperty('--assistant-w'); };

  // Say so up front if it is not set up, instead of failing on the first question.
  // A question handed in from outside (Home's ask bar) waits for this check, and the welcome is drawn
  // only while nothing has been asked, so it never replaces a conversation that has started.
  const checked = Promise.all([get('/v1/assistant'), apKnown, harnessKnown]).then(([cfg]) => {
    ready = cfg.ready;
    if (!cfg.ready) {
      form.classList.add('hidden');
      mount(list, notice('info', 'The assistant is not set up yet. ', atLeast(role, 'admin') ? h('a', { href: '#/integrations/claude/settings', class: 'underline', onclick: close }, 'Turn it on under Settings › Connections.') : 'Ask an administrator to turn it on.'));
    } else if (!history.length && !busy) return resume();
  }).catch(e => mount(list, errorBox(e.message)));
  panel.ask = (q) => checked.then(() => { if (ready) ask(q); });
  panel.chatMode = () => chatMode;
  // The Chat page: the panel is the page. `new` starts a conversation, an id opens that one, and '' (the bare /chat address) starts one too.
  panel.leaveChat = () => { chatMode = false; full = false; fullBtn.style.display = ''; layout(); };
  panel.showChat = (id) => {
    chatMode = true; full = true; fullBtn.style.display = 'none'; layout();
    checked.then(() => {
      if (!ready) return;
      if (!id || id === 'new') startNew();
      else if (id !== conversation) openConversation(id).then(ok => { if (!ok) location.hash = '#' + chatPath('new'); });
    });
  };
  return panel;
}

/** A draft handed over by the assistant, once. */
export function takeDraft() {
  try { const d = sessionStorage.getItem(DRAFT_KEY); if (d) sessionStorage.removeItem(DRAFT_KEY); return d; } catch { return null; }
}
