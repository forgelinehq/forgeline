// Settings › AI › Assistant permissions (design note 052, slice 2): what the assistant may do as you. A read runs. A
// change shows you the exact command and waits. Here you set rules ahead of time (allow, ask, deny), and an
// administrator says which AWS accounts the assistant may change with a person's own approval; every other account is
// protected, so a change to it is a proposal that an administrator approves.
import { h, icon, mount, pageHeader, spinner, errorBox, notice, toast, field, relTime, pill, confirmDialog } from '../lib/dom.js';
import { get, post, put, del, atLeast } from '../lib/api.js';
import { choiceCards } from '../lib/controls.js';
import { session } from '../app.js';

const EFFECT = { allow: ['Allow', 'ok'], ask: ['Ask me', 'wait'], deny: ['Deny', 'bad'] };

export async function assistantPermissionsPage() {
  const el = h('div', {});
  async function load() {
    let d;
    try { d = await get('/v1/assistant/permissions'); } catch (e) { return mount(el, pageHeader('Assistant permissions', ''), errorBox(e.message)); }
    const admin = atLeast(session.role, 'admin');
    let sb = null;
    try { sb = await get('/v1/assistant/sandbox'); } catch { /* the page still works without it */ }
    let ap = null;
    try { ap = await get('/v1/assistant/autopilot'); } catch { /* the page still works without it */ }
    let fc = null;
    try { fc = await get('/v1/assistant/full-control'); } catch { /* the page still works without it */ }
    let hs = null;
    try { hs = await get('/v1/assistant/host-shell'); } catch { /* the page still works without it */ }
    mount(el,
      pageHeader('Assistant permissions', 'What the assistant may do as you. A read runs. A change shows you the exact command and waits for your answer.'),
      notice('info', 'Unless full control is on: only an administrator can have the assistant change AWS, only in the chat (never in a background run or by an agent), and only on an account marked below. Everything else about a change stays as it was: the service switches under Connections still apply.'),
      fc ? fullControlCard(fc, admin, load) : null,
      sb ? sandboxCard(sb, admin, load) : null,
      ap ? autopilotCard(ap, admin, load) : null,
      hs ? hostShellCard(hs, admin, load) : null,
      accountsCard(d.accounts, admin, load),
      rulesCard(d.rules, admin, load));
  }
  mount(el, spinner());
  await load();
  return el;
}

// Where the assistant works (design note 057): in its sandbox, which is guarded and has limited access, or on the server
// itself, as the user Forgeline runs as, with full access and, unless the administrator asks for it, nothing to approve.
function hostShellCard(hs, admin, reload) {
  let where = hs.enabled ? 'host' : 'sandbox';
  const devs = h('input', { class: 'input w-64 text-sm', id: 'hostshell-developers', value: (hs.developers || []).join(', '), placeholder: 'developers, by username', 'aria-label': 'Developers who work on the host too', spellcheck: 'false' });
  const ask = h('input', { type: 'checkbox', id: 'hostshell-ask', class: 'size-4 rounded', checked: !!hs.ask });
  // Offered ticked the first time the host is chosen: the maintainer wants aws, gh and git to work from Claude Code's tools.
  const env = h('input', { type: 'checkbox', id: 'hostshell-env', class: 'size-4 rounded', checked: hs.enabled ? !!hs.env : true });
  const names = () => devs.value.split(/[,\s]+/).filter(Boolean);
  const options = h('div', { class: 'mt-3 space-y-2' + (where === 'host' ? '' : ' hidden'), id: 'hostshell-options' },
    h('label', { class: 'flex items-center gap-2 text-sm' }, ask, 'Ask me before each command (off: nothing blocks the assistant on the host)'),
    h('label', { class: 'flex items-start gap-2 text-sm' }, env, h('span', {}, 'Claude Code works as ' + hs.user + ': that user\'s home and environment, so aws, gh, git and ssh find their credentials. Forgeline\'s own settings are not passed, but the model sees what its commands print, secrets included.')),
    h('div', { class: 'flex flex-wrap items-center gap-2 text-sm' }, h('span', { class: 'muted' }, 'Developers who also work on the host (administrators always do):'), devs));
  const choose = admin ? choiceCards({ id: 'hostshell-where', value: where, onchange: (v) => { where = v; options.classList.toggle('hidden', v !== 'host'); }, options: [
    { value: 'sandbox', label: 'Sandbox', icon: 'shield', note: 'A container with limited access: guarded, and the safe default.' },
    { value: 'host', label: 'Host', icon: 'terminal', note: 'This server itself, as ' + hs.user + ', with full access to what that user can reach.' }] }) : null;
  const save = h('button', { type: 'button', class: 'btn-primary btn-sm mt-3', id: 'hostshell-save', onclick: async () => {
    try { await put('/v1/assistant/host-shell', { enabled: where === 'host', ask: ask.checked, env: env.checked, developers: names() }); toast(where === 'host' ? 'The assistant now works on the host.' : 'The assistant works in its sandbox.', 'ok'); } catch (e) { toast(e.message, 'error'); }
    reload();
  } }, 'Save');
  return h('section', { class: 'card card-pad mt-4', id: 'perm-hostshell' },
    h('h2', { class: 'h-section mb-1' }, 'Where the assistant works'),
    h('p', { class: 'muted mb-3 text-sm' }, 'In its sandbox, or on this server. The host has no sandbox around it: the assistant can read and change what ' + hs.user + ' can, and with "ask" off it does so without stopping to ask. It is off unless you choose it, only for administrators and the developers you name, never for agents or background runs, and every command is in the audit log. Cloud accounts keep their own protection levels either way.'),
    h('div', { class: 'mb-2 flex items-center gap-2' }, pill(hs.enabled ? 'ok' : 'idle', hs.enabled ? 'host' : 'sandbox'), hs.enabled ? h('span', { class: 'muted text-xs' }, hs.ask ? 'asks before each command' : 'no approval needed') : null),
    admin ? choose : h('p', { class: 'text-sm' }, hs.enabled ? (hs.may_use ? 'The assistant works on the host for you.' : 'The assistant works on the host for others, and in the sandbox for you.') : 'The assistant works in its sandbox. An administrator can change that.'),
    admin ? options : null, admin ? save : null);
}

function accountsCard(accounts, admin, reload) {
  const level = a => a.open ? ['ok', 'open'] : a.own_approval ? ['ok', 'own approval'] : ['idle', 'protected'];
  const say = a => a.open
    ? 'Open: administrators' + (a.developers && a.developers.length ? ' and ' + a.developers.join(', ') : ' and any developer you grant') + ' change it without approval. Destructive changes need the resource name typed, and administrators are told.'
    : a.own_approval ? 'The assistant may change it after a person approves the exact command in the chat.' : 'Protected: changes are proposals.';
  const send = async (a, body, ok) => {
    try { await put('/v1/assistant/permissions/accounts/' + encodeURIComponent(a.id) + '/open', body); toast(ok, 'ok'); } catch (e) { toast(e.message, 'error'); }
    reload();
  };
  return h('section', { class: 'card card-pad mt-4', id: 'perm-accounts' },
    h('h2', { class: 'h-section mb-1' }, 'AWS accounts'),
    h('p', { class: 'muted mb-3 text-sm' }, 'Protected is the default: a change to the account is a proposal that an administrator approves. Mark an account for your own approval when it is yours to change (a sandbox, a personal account), and an administrator can then approve each change in the chat. Open an account when the people who work in it should not be held up: administrators, and developers you name, change it without approval; destructive changes need the resource name typed, and administrators see what happened under Security → Notifications. What the AWS role allows is still the limit, and a production account should stay protected.'),
    h('ul', { class: 'divide-y divide-slate-200 dark:divide-slate-800' }, accounts.map(a => {
      const devs = h('input', { class: 'input w-56 text-sm', 'data-developers': a.id, value: (a.developers || []).join(', '), placeholder: 'developers, by username', 'aria-label': 'Developers who may change ' + a.name, spellcheck: 'false' });
      const names = () => devs.value.split(/[,\s]+/).filter(Boolean);
      return h('li', { class: 'flex flex-wrap items-center justify-between gap-3 py-2.5', 'data-account': a.id },
        h('div', {}, h('div', { class: 'font-medium' }, a.name), h('div', { class: 'muted text-xs' }, say(a))),
        h('div', { class: 'flex flex-wrap items-center gap-2' }, pill(level(a)[0], level(a)[1]),
          admin && !a.open ? h('button', { type: 'button', class: 'btn-secondary btn-sm', 'data-toggle-account': a.id, onclick: async () => {
            try { await put('/v1/assistant/permissions/accounts/' + encodeURIComponent(a.id), { own_approval: !a.own_approval }); toast(a.own_approval ? 'Protected again.' : 'The assistant may now change it with your approval.', 'ok'); } catch (e) { toast(e.message, 'error'); }
            reload();
          } }, a.own_approval ? 'Protect it' : 'Allow my own approval') : null,
          admin ? devs : null,
          admin && !a.open ? h('button', { type: 'button', class: 'btn-secondary btn-sm', 'data-open-account': a.id, onclick: () => send(a, { open: true, developers: names() }, 'Open: changes there no longer wait for approval.') }, 'Open it') : null,
          admin && a.open ? h('button', { type: 'button', class: 'btn-secondary btn-sm', 'data-save-open': a.id, onclick: () => send(a, { open: true, developers: names() }, 'Saved.') }, 'Save developers') : null,
          admin && a.open ? h('button', { type: 'button', class: 'btn-secondary btn-sm', 'data-close-account': a.id, onclick: () => send(a, { open: false }, 'Protected again.') }, 'Protect it') : null));
    })));
}

function rulesCard(rules, admin, reload) {
  const scope = h('select', { id: 'perm-scope', class: 'input w-40', 'aria-label': 'Applies to' }, h('option', { value: 'person' }, 'Only me'), admin ? h('option', { value: 'org' }, 'Everyone') : null);
  const effect = h('select', { id: 'perm-effect', class: 'input w-32', 'aria-label': 'Effect' }, Object.entries(EFFECT).map(([v, [l]]) => h('option', { value: v }, l)));
  const pattern = h('input', { id: 'perm-pattern', class: 'input min-w-0 flex-1 font-mono text-sm', placeholder: 'aws ecs update-service *', spellcheck: 'false', maxlength: '200', 'aria-label': 'Command pattern' });
  const note = h('input', { id: 'perm-note', class: 'input min-w-0 flex-1 text-sm', placeholder: 'Why (optional)', maxlength: '200', 'aria-label': 'Note' });
  const out = h('div', {});
  const add = h('button', { type: 'button', class: 'btn-primary btn-sm', id: 'perm-add', onclick: async () => {
    add.disabled = true;
    try { await post('/v1/assistant/permissions/rules', { scope: scope.value, effect: effect.value, pattern: pattern.value.trim(), note: note.value.trim() }); toast('Rule added.', 'ok'); reload(); }
    catch (e) { mount(out, errorBox(e.message)); add.disabled = false; }
  } }, icon('plus', 'size-4'), 'Add rule');
  const row = (r) => h('tr', { 'data-rule': r.id },
    h('td', {}, pill(EFFECT[r.effect][1], EFFECT[r.effect][0])),
    h('td', { class: 'font-mono text-xs break-all' }, r.pattern, r.note ? h('div', { class: 'muted font-sans' }, r.note) : null),
    h('td', { class: 'text-sm' }, r.scope === 'org' ? 'Everyone' : 'Only you'),
    h('td', { class: 'muted text-sm' }, r.by),
    h('td', {}, (r.scope === 'person' || admin) ? h('button', { type: 'button', class: 'btn-ghost btn-sm', 'aria-label': 'Remove this rule', 'data-remove-rule': r.id, onclick: async () => {
      try { await del('/v1/assistant/permissions/rules/' + encodeURIComponent(r.id)); } catch (e) { toast(e.message, 'error'); }
      reload();
    } }, icon('trash', 'size-4')) : null));
  return h('section', { class: 'card mt-4 overflow-x-auto', id: 'perm-rules' },
    h('div', { class: 'border-b border-slate-200 px-5 py-3 dark:border-slate-800' }, h('h2', { class: 'h-section' }, 'Rules'),
      h('p', { class: 'muted text-xs' }, 'Matched against the command as Forgeline will run it; * stands for any characters. A deny always wins. An organisation "ask" cannot be skipped by your own allow. An allow names its service and operation, and never covers iam, organizations, account, ssm or sts: those always ask.')),
    rules.length ? h('table', { class: 'tbl' }, h('thead', {}, h('tr', {}, ['', 'Command', 'Applies to', 'By', ''].map(x => h('th', {}, x)))), h('tbody', {}, rules.map(row)))
      : h('p', { class: 'muted px-5 py-4 text-sm' }, 'No rules yet. Choosing "Always allow" on a change in the chat adds one here.'),
    h('div', { class: 'border-t border-slate-200 p-4 dark:border-slate-800' },
      h('div', { class: 'flex flex-wrap items-center gap-2' }, scope, effect, pattern),
      h('div', { class: 'mt-2 flex flex-wrap items-center gap-2' }, note, add), h('div', { class: 'mt-2' }, out)));
}

/** The sandbox: where the assistant runs commands and code. Off until an administrator turns it on. */
function sandboxCard(sb, admin, reload) {
  const set = async (body, msg) => { try { await put('/v1/assistant/sandbox', body); toast(msg, 'ok'); } catch (e) { toast(e.message, 'error'); } reload(); };
  const net = h('select', { id: 'sandbox-network', class: 'input w-full max-w-xs', 'aria-label': 'Network', disabled: !admin, onchange: (e) => set({ network: e.target.value }, 'Saved. A new sandbox uses it; reset yours to apply it now.') },
    h('option', { value: 'internet', selected: sb.network === 'internet' }, 'Internet (can install things)'), h('option', { value: 'none', selected: sb.network === 'none' }, 'No network'));
  return h('section', { class: 'card card-pad mt-4', id: 'perm-sandbox' },
    h('div', { class: 'mb-1 flex flex-wrap items-center justify-between gap-2' }, h('h2', { class: 'h-section' }, 'Sandbox'),
      h('div', { class: 'flex items-center gap-2' }, pill(sb.enabled ? 'ok' : 'idle', sb.enabled ? 'on' : 'off'),
        admin ? h('button', { type: 'button', class: 'btn-secondary btn-sm', id: 'sandbox-toggle', onclick: () => set({ enabled: !sb.enabled }, sb.enabled ? 'The sandbox is off.' : 'The sandbox is on.') }, sb.enabled ? 'Turn off' : 'Turn on') : null)),
    h('p', { class: 'muted mb-3 text-sm' }, 'A container Forgeline starts for you, where the assistant can run any command, install anything (apt, pip, npm, curl) and write and run code in any language. It keeps a /work folder between calls and is removed after ' + sb.idle_minutes + ' minutes unused. It cannot see this server\'s files or credentials, and gets a secret from your vault only when you approve a card that names it.'),
    h('dl', { class: 'mb-3 grid gap-x-4 gap-y-1 text-sm sm:grid-cols-[9rem_1fr]' },
      h('dt', { class: 'muted' }, 'Isolation'), h('dd', { id: 'sandbox-runtime', class: 'min-w-0 break-words' }, sb.runtime),
      h('dt', { class: 'muted' }, 'Network'), h('dd', { class: 'min-w-0' }, net, sb.network_note && sb.network_note !== sb.network ? h('span', { class: 'muted ml-2 text-xs' }, 'uses ' + sb.network_note) : null),
      h('dt', { class: 'muted' }, 'Docker'), h('dd', {}, sb.docker ? 'available' : 'not available on this server')),
    notice('warn', 'A container shares the host\'s kernel unless the host runs gVisor, and Forgeline cannot stop it from reaching other machines on the network without firewall rules on the host: a service that listens beyond this machine\'s loopback address may be reachable from it. Set FORGELINE_SANDBOX_NETWORK to a Docker network you have fenced, or choose No network.'),
    sb.containers.length ? h('ul', { class: 'mt-3 space-y-1 text-sm', id: 'sandbox-containers' }, sb.containers.map(c => h('li', {}, h('code', { class: 'font-mono text-xs' }, c.image), h('span', { class: 'muted ml-2' }, c.status)))) : null,
    h('div', { class: 'mt-3' }, h('button', { type: 'button', class: 'btn-ghost btn-sm', id: 'sandbox-reset', onclick: async () => {
      if (!await confirmDialog({ title: 'Reset your sandbox?', body: 'Your sandbox containers and everything in their /work folder are deleted.', confirmLabel: 'Reset' })) return;
      try { await post('/v1/assistant/sandbox/reset'); toast('Your sandbox was reset.', 'ok'); } catch (e) { toast(e.message, 'error'); }
      reload();
    } }, icon('trash', 'size-4'), 'Reset my sandbox')));
}

/** Full control: the assistant works for administrators without approval cards (design note 071). */
function fullControlCard(fc, admin, reload) {
  const set = async (enabled) => { try { await put('/v1/assistant/full-control', { enabled }); window.dispatchEvent(new Event('forgeline:full-control')); toast(enabled ? 'Full control is on.' : 'Full control is off.', 'ok'); } catch (e) { toast(e.message, 'error'); } reload(); };
  return h('section', { class: 'card card-pad mt-4', id: 'perm-full-control' },
    h('div', { class: 'mb-1 flex flex-wrap items-center justify-between gap-2' }, h('h2', { class: 'h-section' }, 'Full control'),
      h('div', { class: 'flex items-center gap-2' }, pill(fc.enabled ? 'warn' : 'idle', fc.enabled ? 'on' : 'off'),
        admin ? h('button', { type: 'button', class: 'btn-secondary btn-sm', id: 'full-control-toggle', onclick: () => set(!fc.enabled) }, fc.enabled ? 'Turn off' : 'Turn on') : null)),
    h('p', { class: 'muted text-sm' }, 'The assistant acts for administrators in their own chats like a personal assistant: no approval cards, any connected AWS account, and it may read secrets and data, which then reach the model and the chat history. What deletes or destroys still asks once, judged from the command as written. Your deny and ask rules still hold. It never applies to developers or agents.'));
}

/** Autopilot: an administrator can turn it off for everyone, or have new chats start without it. */
function autopilotCard(ap, admin, reload) {
  const set = async (allowed) => { try { await put('/v1/assistant/autopilot', { allowed }); toast(allowed ? 'Autopilot is allowed.' : 'Autopilot is off for everyone.', 'ok'); } catch (e) { toast(e.message, 'error'); } reload(); };
  const setDefault = async (on) => { try { await put('/v1/assistant/autopilot', { on_by_default: on }); toast(on ? 'New chats start on autopilot.' : 'New chats start on Ask.', 'ok'); } catch (e) { toast(e.message, 'error'); } reload(); };
  return h('section', { class: 'card card-pad mt-4', id: 'perm-autopilot' },
    h('div', { class: 'mb-1 flex flex-wrap items-center justify-between gap-2' }, h('h2', { class: 'h-section' }, 'Autopilot'),
      h('div', { class: 'flex items-center gap-2' }, pill(ap.allowed ? 'ok' : 'idle', ap.allowed ? 'allowed' : 'off'),
        admin ? h('button', { type: 'button', class: 'btn-secondary btn-sm', id: 'autopilot-toggle', onclick: () => set(!ap.allowed) }, ap.allowed ? 'Turn off for everyone' : 'Allow') : null)),
    h('p', { class: 'muted text-sm' }, 'With autopilot on in a conversation, the assistant keeps working without stopping to ask, until they stop it, with no limit unless they set one. A change that would only have asked runs without a card and is shown and audited. It never covers a protected account, IAM, Organizations, accounts, SSM or STS, a change a rule forbids or asks about, a secret given to the sandbox, or an agent. Stop ends it at once.'),
    ap.allowed ? h('div', { class: 'mt-3 flex flex-wrap items-center justify-between gap-2 text-sm' },
      h('span', {}, ap.on_by_default ? 'New chats start on autopilot.' : 'New chats start on Ask; a person switches autopilot on.'),
      admin ? h('button', { type: 'button', class: 'btn-secondary btn-sm', id: 'autopilot-default', onclick: () => setDefault(!ap.on_by_default) }, ap.on_by_default ? 'Start new chats on Ask' : 'Start new chats on autopilot') : null) : null);
}
