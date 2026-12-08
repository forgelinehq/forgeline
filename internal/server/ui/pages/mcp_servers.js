// Settings › MCP servers (design notes 042, 060 and 062): a short list of servers, and a page for each server with its
// tools, sign-in and settings on separate tabs. Remote servers over HTTPS, local ones as containers, and stdio servers run
// from a command. Tools are discovered, start off, and are turned on one by one, any of them. A tool whose definition
// changes after it was turned on is off again, with the reason shown.
import { h, icon, mount, pageHeader, spinner, errorBox, notice, toast, modal, field, emptyState, relTime, confirmDialog } from '../lib/dom.js';
import { get, post, put, del } from '../lib/api.js';
import { riskOf, canToggle, needsAttention, toolCounts, filterTools, groupByRisk, enabledAfterToggle, enabledAfterReads, enabledAfterSet, setChange } from '../lib/mcptools.js';

const kindLabel = (s) => s.kind === 'remote' ? 'remote' : s.kind === 'builtin' ? 'built in' : s.kind === 'stdio' ? (s.runner === 'host' ? 'command on this machine' : 'command in a container') : 'local container';
const whereOf = (s) => s.kind === 'remote' || s.kind === 'builtin' ? s.url : s.kind === 'stdio' ? s.command : s.image;
const TONE = { ok: 'pill-ok', warn: 'pill-wait', bad: 'pill-bad', idle: 'pill-idle' };

/** What the sign-in is like, in a word and a colour. */
function signIn(s) {
  if (s.oauth) {
    if (s.sign_in_problem) return { text: 'Sign-in broken', tone: 'bad' };
    if (!s.signed_in_at) return { text: 'Not signed in', tone: 'warn' };
    return { text: 'Signed in ' + relTime(s.signed_in_at), tone: 'ok' };
  }
  return s.auth_secret ? { text: s.kind === 'builtin' ? 'Login set' : 'Token set', tone: 'ok' } : { text: 'No sign-in', tone: 'idle' };
}

async function loadEnv() {
  const [servers, secrets] = await Promise.all([get('/v1/mcp-servers').then(r => r.servers), get('/v1/secrets').then(r => (r.secrets || []).map(s => s.name)).catch(() => [])]);
  const catalog = await get('/v1/mcp-catalog').then(r => r.connectors).catch(() => []);
  return { servers, secrets, catalog };
}

/** What can be done to a server, and the forms to add or change one. `env` has the secrets and the catalog, `reload` redraws the page, `afterRemove` leaves it. */
function actions(env) {
  const secrets = env.secrets, catalog = env.catalog, load = env.reload;
  async function discover(s) {
    try { await post('/v1/mcp-servers/' + encodeURIComponent(s.id) + '/discover'); toast('Read its tools', 'ok'); } catch (e) { toast(e.message, 'error'); }
    load();
  }

  // Signing in leaves this page for the vendor's and comes back to it.
  async function connect(s) {
    try { const r = await post('/v1/mcp-servers/' + encodeURIComponent(s.id) + '/oauth/start', {}); location.assign(r.url); } catch (e) { toast(e.message, 'error'); }
  }
  async function disconnect(s) {
    if (!await confirmDialog({ title: 'Disconnect ' + s.name + '?', body: 'Forgeline forgets the sign-in. Its tools stop working until someone signs in again. To revoke the app at the vendor, do it in the vendor\'s settings.', confirmLabel: 'Disconnect', danger: true })) return;
    try { await post('/v1/mcp-servers/' + encodeURIComponent(s.id) + '/oauth/disconnect', {}); toast('Disconnected', 'ok'); } catch (e) { toast(e.message, 'error'); }
    load();
  }

  async function remove(s) {
    if (!await confirmDialog({ title: 'Remove ' + s.name + '?', body: 'Agents that use its tools lose them. Their history is kept.', confirmLabel: 'Remove', danger: true })) return;
    try { await del('/v1/mcp-servers/' + encodeURIComponent(s.id)); toast('Removed', 'ok'); } catch (e) { toast(e.message, 'error'); return; }
    env.afterRemove();
  }

  // A built-in connector has an address and a login secret, nothing else.
  function builtinForm(s) {
    modal('Change ' + s.name, (close) => {
      const url = h('input', { id: 'mcp-url', class: 'input', value: s.url });
      const secret = h('select', { id: 'mcp-secret', class: 'input' }, secrets.map(n => h('option', { value: n, selected: s.auth_secret === n }, n)));
      const priv = h('input', { id: 'mcp-private', type: 'checkbox', class: 'size-4', checked: !!s.allow_private });
      const err = h('div', {});
      return h('div', { class: 'space-y-4' }, field('Address', url, 'Its address, with its path if it has one. Plain http only on your own network.'),
        field('Login (user:api-token)', secret, 'A secret holding the Jenkins user name, a colon and an API token.'),
        h('label', { class: 'flex items-center gap-2 text-sm', for: 'mcp-private' }, priv, 'It is on a private network'), err,
        h('div', { class: 'flex justify-end gap-2' }, h('button', { class: 'btn-secondary', type: 'button', onclick: () => close() }, 'Cancel'),
          h('button', { class: 'btn-primary', type: 'button', id: 'mcp-save', onclick: async () => {
            try { await put('/v1/mcp-servers/' + encodeURIComponent(s.id), { id: s.id, name: s.name, kind: 'builtin', builtin: s.builtin, url: url.value.trim(), auth_secret: secret.value, allow_private: priv.checked, for_assistant: !!s.for_assistant });
              close(); toast('Saved', 'ok'); load(); } catch (e) { mount(err, errorBox(e.message)); } } }, 'Save'))); });
  }

  function form(s) {
    if (s && s.kind === 'builtin') return builtinForm(s);
    modal(s ? 'Change ' + s.name : 'Add an MCP server', (close) => {
      let kind = s ? s.kind : 'remote';
      const v = (id, val, attrs = {}) => h('input', { id, class: 'input', value: val ?? '', ...attrs });
      const id = v('mcp-id', s?.id, { placeholder: 'weather', disabled: !!s });
      const name = v('mcp-name', s?.name, { placeholder: 'Weather' });
      const url = v('mcp-url', s?.url, { placeholder: 'https://mcp.example.com/mcp' });
      const secret = h('select', { id: 'mcp-secret', class: 'input' }, [h('option', { value: '' }, 'No token')].concat(secrets.map(n => h('option', { value: n, selected: s?.auth_secret === n }, n))));
      const how = h('select', { id: 'mcp-how', class: 'input' }, [['token', 'A token from Secrets, or none'], ['oauth', 'Sign in with OAuth (the vendor\'s own sign-in page)']].map(([k, l]) =>
        h('option', { value: k, selected: (s?.oauth ? 'oauth' : 'token') === k }, l)));
      const oClient = v('mcp-oauth-client', s?.oauth_client_id, { placeholder: 'Only if the vendor needs an app you create' });
      const oSecret = h('select', { id: 'mcp-oauth-secret', class: 'input' }, [h('option', { value: '' }, 'No client secret')].concat(secrets.map(n => h('option', { value: n, selected: s?.oauth_client_secret === n }, n))));
      const identity = h('select', { id: 'mcp-identity', class: 'input' }, [['org', 'One shared connection (an administrator signs in once)'], ['either', 'Each person can link their own; agents and unattended runs use the shared one'], ['personal', 'Each person signs in with their own account']].map(([k, l]) =>
        h('option', { value: k, selected: (s?.identity || 'org') === k }, l)));
      const oScopes = v('mcp-oauth-scopes', s?.oauth_scopes, { placeholder: 'Leave empty for what the server asks for' });
      const header = v('mcp-header', s?.auth_header || 'Authorization');
      const scheme = v('mcp-scheme', s ? s.auth_scheme : 'Bearer', { placeholder: 'Bearer' });
      const priv = h('input', { id: 'mcp-private', type: 'checkbox', class: 'size-4', checked: !!s?.allow_private });
      const image = v('mcp-image', s?.image, { placeholder: 'ghcr.io/owner/server@sha256:…' });
      const net = h('select', { id: 'mcp-net', class: 'input' }, [['none', 'None (a command still reaches its package registry)'], ['hosts', 'Only these hosts'], ['all', 'The whole network']].map(([k, l]) =>
        h('option', { value: k, selected: (s?.network ? 'all' : s?.hosts?.length ? 'hosts' : 'none') === k }, l)));
      const hosts = v('mcp-hosts', (s?.hosts || []).join(', '), { placeholder: 'api.example.com, *.example.org' });
      const command = v('mcp-command', s?.command, { placeholder: 'npx -y @scope/server@1.2.3   or   uvx server==1.2.3' });
      const runner = h('select', { id: 'mcp-runner', class: 'input' }, [['container', 'In a container (recommended)'], ['host', 'On this machine']].map(([k, l]) =>
        h('option', { value: k, selected: (s?.runner || 'container') === k }, l)));
      const scripts = h('input', { id: 'mcp-scripts', type: 'checkbox', class: 'size-4', checked: !!s?.allow_scripts });
      const imgUser = h('input', { id: 'mcp-image-user', type: 'checkbox', class: 'size-4', checked: !!s?.run_as_image_user });
      const envs = h('textarea', { id: 'mcp-env', class: 'input font-mono text-xs', rows: '2', placeholder: 'API_KEY=NAME_OF_A_SECRET' }, Object.entries(s?.secrets || {}).map(([k, n]) => k + '=' + n).join('\n'));
      const err = h('div', {});
      const tokenBox = h('div', { class: 'grid grid-cols-3 gap-2' }, field('Token (from Secrets)', secret), field('Header', header), field('Scheme', scheme));
      const oauthBox = h('div', { class: 'space-y-3' }, h('div', { class: 'grid grid-cols-2 gap-2' }, field('Client id', oClient, 'Most servers register Forgeline by themselves'), field('Client secret', oSecret)), field('Scopes', oScopes), field('Whose account', identity, 'A person\'s own sign-in is kept under them, used only when they ask the assistant, and never by an agent, a schedule or a runbook. People connect theirs under My connections.'),
        notice('info', 'After you add the server, press Connect on its card to sign in. Forgeline asks only for the scopes the server names, and each tool still starts off.'));
      const drawHow = () => { tokenBox.hidden = how.value === 'oauth'; oauthBox.hidden = how.value !== 'oauth'; };
      how.onchange = drawHow;
      const remoteBox = h('div', { class: 'space-y-3' }, field('Address', url, 'Its MCP endpoint over HTTPS. Plain HTTP only for this machine, or for a server on your own network when you tick private network below.'),
        field('How it signs in', how, 'OAuth keeps the tokens in the vault, never shown; an administrator signs in once for everyone.'),
        tokenBox, oauthBox,
        h('label', { class: 'flex items-center gap-2 text-sm', for: 'mcp-private' }, priv, 'It is on a private network (otherwise private and cloud-internal addresses are refused)'));
      const localBox = h('div', { class: 'space-y-3' }, field('Container image', image, 'Pinned by digest. It runs once per call, with the limits plugins have.'),
        h('label', { class: 'flex items-start gap-2 text-sm', for: 'mcp-image-user' }, imgUser,
          h('span', {}, "Run as the image's own user (often root). Only for images that cannot start as nobody; the file system stays read-only, with no extra privileges and the same network.")));
      const stdioBox = h('div', { class: 'space-y-3' }, field('Command', command, 'Run as written, without a shell. A package needs an exact version (name@1.2.3 for npx, name==1.2.3 for uvx).'),
        field('Where it runs', runner, 'A container has no access to this machine and reaches only the package registry and the hosts below. On this machine needs FORGELINE_MCP_HOST_RUNNER=1 when the server is started; it can read what the Forgeline user can read.'),
        h('label', { class: 'flex items-start gap-2 text-sm', for: 'mcp-scripts' }, scripts, h('span', {}, 'Let npm run the package\'s install scripts (off by default; they run code during the install)')));
      const shareBox = h('div', { class: 'space-y-3' },
        h('div', { class: 'grid grid-cols-2 gap-2' }, field('Network', net), field('Hosts', hosts, 'When only some hosts')),
        field('Secrets it gets', envs, 'One ENV_NAME=SECRET_NAME per line, from Settings › Secrets.'));
      const kindBtns = h('div', { class: 'inline-flex overflow-hidden rounded-lg border border-slate-300 text-sm dark:border-slate-700', role: 'group' });
      const drawKind = () => {
        mount(kindBtns, ...[['remote', 'Remote (HTTPS)'], ['stdio', 'Command (npx, uvx)'], ['local', 'Container image']].map(([k, l]) => h('button', { type: 'button', 'aria-pressed': String(kind === k), disabled: !!s,
          class: 'px-3 py-1.5 ' + (kind === k ? 'bg-brand-600 text-white' : 'text-slate-600 dark:text-slate-300'), onclick: () => { kind = k; drawKind(); } }, l)));
        remoteBox.hidden = kind !== 'remote'; localBox.hidden = kind !== 'local'; stdioBox.hidden = kind !== 'stdio'; shareBox.hidden = kind === 'remote';
      };
      drawKind(); drawHow();
      // The catalog only fills in the fields below; nothing is added or turned on until you press Add.
      const pick = (c) => {
        kind = c.kind; drawKind();
        id.value = c.id; name.value = c.name; url.value = c.url; priv.checked = !!c.allow_private;
        header.value = c.auth_header || 'Authorization'; scheme.value = c.auth_scheme ?? 'Bearer';
        how.value = c.auth === 'oauth' ? 'oauth' : 'token'; drawHow();
        mount(hint, c.auth === 'token' ? notice('info', c.token_help + ' Documentation: ' + c.docs) : c.auth === 'oauth' && c.token_help ? notice('info', c.token_help + ' Documentation: ' + c.docs) : h('span', {}));
      };
      const hint = h('div', {});
      const catalogBox = s || !catalog.length ? null : h('div', { class: 'space-y-2' },
        h('p', { class: 'text-sm font-medium' }, 'Start from a known server'),
        h('div', { class: 'grid grid-cols-2 gap-2', id: 'mcp-catalog' }, catalog.filter(c => c.kind !== 'builtin').map(c => h('button', { type: 'button', class: 'rounded-lg border border-slate-300 px-3 py-2 text-left text-sm disabled:opacity-50 dark:border-slate-700',
          'data-catalog': c.id, disabled: !c.available, title: c.available ? c.summary : 'Its address or sign-in has not been checked against the vendor\'s documentation yet',
          onclick: () => pick(c) }, h('span', { class: 'block font-medium' }, c.name), h('span', { class: 'muted block text-xs' }, c.available ? c.summary : 'Not checked against the vendor yet')))),
        hint);
      const save = h('button', { class: 'btn-primary', type: 'button', id: 'mcp-save', onclick: async () => {
        const secretsMap = {};
        for (const line of envs.value.split('\n')) { const i = line.indexOf('='); if (i > 0) secretsMap[line.slice(0, i).trim()] = line.slice(i + 1).trim(); }
        const body = { id: id.value.trim(), name: name.value.trim(), kind };
        if (kind === 'remote') {
          const oauth = how.value === 'oauth';
          Object.assign(body, { url: url.value.trim(), auth_secret: oauth ? '' : secret.value, auth_header: !oauth && secret.value ? header.value.trim() : '', auth_scheme: !oauth && secret.value ? scheme.value.trim() : '', allow_private: priv.checked,
            oauth, oauth_client_id: oauth ? oClient.value.trim() : '', oauth_client_secret: oauth ? oSecret.value : '', oauth_scopes: oauth ? oScopes.value.trim() : '', identity: oauth ? identity.value : '' });
        }
        else {
          Object.assign(body, { network: net.value === 'all', hosts: net.value === 'hosts' ? hosts.value.split(',').map(x => x.trim()).filter(Boolean) : [], secrets: secretsMap });
          if (kind === 'stdio') Object.assign(body, { command: command.value.trim(), runner: runner.value, allow_scripts: scripts.checked });
          else Object.assign(body, { image: image.value.trim(), run_as_image_user: imgUser.checked });
        }
        try {
          if (s) await put('/v1/mcp-servers/' + encodeURIComponent(s.id), body); else await post('/v1/mcp-servers', body);
          close(); toast(s ? 'Saved' : 'Added. Press Read its tools next.', 'ok'); load();
        } catch (e) { mount(err, errorBox(e.message)); }
      } }, s ? 'Save' : 'Add');
      return h('div', { class: 'space-y-4' }, catalogBox, kindBtns, h('div', { class: 'grid grid-cols-2 gap-2' }, field('Id', id, 'Used in tool names'), field('Name', name)),
        remoteBox, localBox, stdioBox, shareBox,
        notice('info', 'What a tool returns is treated as data, never as instructions. Every call is in the audit log.'), err,
        h('div', { class: 'flex justify-end gap-2' }, h('button', { class: 'btn-secondary', type: 'button', onclick: () => close() }, 'Cancel'), save));
    }, { wide: true });
  }

  return { discover, connect, disconnect, remove, form };
}

// ---- the list ----

/** The config file (design note 063): the servers written the way Claude Code and VS Code write them. Check says what would
 *  change; Apply saves it and asks each server for its tools. A credential is only ever `${secret:name}`. */
function configFileDialog(onDone) {
  return modal('MCP config file', (close) => {
    const text = h('textarea', { id: 'mcp-config-text', class: 'input h-72 w-full font-mono text-xs', spellcheck: 'false', 'aria-label': 'MCP config file' }, '');
    const out = h('div', { id: 'mcp-config-out', class: 'mt-3 space-y-1 text-sm', 'aria-live': 'polite' });
    get('/v1/mcp/config').then(r => { text.value = JSON.stringify({ mcpServers: r.mcpServers }, null, 2); if ((r.skipped || []).length) mount(out, h('p', { class: 'muted text-xs' }, 'Not in the file: ' + r.skipped.join('; '))); })
      .catch(e => mount(out, errorBox(e.message)));
    const show = (r) => mount(out, (r.servers || []).map(x => h('div', { class: 'flex flex-wrap items-center gap-2', 'data-config-result': x.id },
      h('code', { class: 'font-mono text-xs' }, x.id),
      h('span', { class: 'rounded bg-slate-100 px-1.5 py-0.5 text-xs dark:bg-slate-800' }, x.action),
      x.problem ? h('span', { class: 'text-rose-600' }, x.problem) : null,
      x.tested === true ? h('span', { class: 'text-emerald-600' }, 'answered: ' + x.tools + (x.tools === 1 ? ' tool' : ' tools') + ', all off') : null,
      x.tested === false ? h('span', { class: 'text-rose-600' }, x.error || 'did not answer') : null)),
      r.error ? h('p', { class: 'text-rose-600' }, r.error) : null);
    const run = async (btn, body, done) => {
      btn.disabled = true;
      try { const r = await post('/v1/mcp/config', { config: text.value, ...body }); show(r); if (done) { toast('Saved', 'ok'); onDone(); } }
      catch (e) { mount(out, errorBox(e.message)); }
      finally { btn.disabled = false; }
    };
    const check = h('button', { class: 'btn-secondary', type: 'button', id: 'mcp-config-check', onclick: () => run(check, { dry_run: true }, false) }, 'Check');
    const apply = h('button', { class: 'btn-primary', type: 'button', id: 'mcp-config-apply', onclick: () => run(apply, { test: true }, true) }, 'Apply and test');
    return h('div', {},
      h('p', { class: 'muted mb-2 text-sm' }, 'The same file Claude Code (.mcp.json) and VS Code (mcp.json) use. Servers in it are added or updated; none is removed. Write a credential as ${secret:name}, naming a secret from Settings › Secrets: a file never holds one. Every tool starts off.'),
      text, out, h('div', { class: 'mt-4 flex justify-end gap-2' }, h('button', { class: 'btn-ghost', type: 'button', onclick: () => close() }, 'Close'), check, apply));
  }, { wide: true });
}

export async function mcpServersPage() {
  const el = h('div', {});
  const view = { q: '', filter: 'all' };
  let env = null;
  const addBtn = () => h('button', { class: 'btn-primary', type: 'button', id: 'mcp-add', onclick: () => env.act.form(null) }, icon('plus', 'size-4'), 'Add MCP server');
  const sub = 'Connections that give agents and the assistant more tools. A tool is off until you turn it on; whatever you turn on, agents and the assistant can use.';

  async function load() {
    mount(el, pageHeader('MCP servers', 'Connections that give agents and the assistant more tools.'), spinner());
    let e;
    try { e = await loadEnv(); } catch (err) { mount(el, pageHeader('MCP servers', ''), errorBox(err.message)); return; }
    env = { ...e, reload: load, afterRemove: load };
    env.act = actions(env);
    draw();
  }

  const row = (s) => {
    const si = signIn(s);
    const on = s.tools.filter(t => t.enabled).length;
    const needs = s.oauth && (!s.signed_in_at || s.sign_in_problem);
    return h('div', { class: 'grid items-center gap-3 border-b border-slate-100 px-5 py-3 last:border-0 md:grid-cols-[minmax(0,2.4fr)_1fr_1.2fr_.8fr_1fr_9.5rem] dark:border-slate-800', 'data-mcp': s.id },
      h('div', { class: 'min-w-0' },
        h('a', { class: 'font-display text-base font-semibold hover:underline', href: '#/mcp-servers/' + encodeURIComponent(s.id) }, s.name),
        h('p', { class: 'muted truncate font-mono text-xs' }, whereOf(s))),
      h('div', {}, h('span', { class: 'pill-idle' }, kindLabel(s))),
      h('div', {}, h('span', { class: TONE[si.tone] }, si.text)),
      h('div', { class: 'muted text-sm' }, s.discovered_at ? `${on} of ${s.tools.length}` : 'Not read yet'),
      h('div', { class: 'muted text-sm' }, s.discovered_at ? relTime(s.discovered_at) : '—'),
      h('div', { class: 'flex gap-2 md:justify-end' },
        needs ? h('button', { class: 'btn-primary btn-sm', type: 'button', 'data-connect': s.id, onclick: () => env.act.connect(s) }, 'Connect') : null,
        h('a', { class: 'btn-secondary btn-sm', href: '#/mcp-servers/' + encodeURIComponent(s.id), 'data-open': s.id }, 'Open')));
  };

  function draw() {
    const list = env.servers;
    const attention = list.filter(needsAttention);
    const chip = (key, label, n) => h('button', { type: 'button', 'aria-pressed': String(view.filter === key), 'data-filter': key,
      class: 'rounded-full border px-3 py-1 text-sm ' + (view.filter === key ? 'border-brand-600 bg-brand-50 text-brand-700 dark:border-brand-400 dark:bg-brand-500/15 dark:text-brand-200' : 'border-slate-300 text-slate-600 dark:border-slate-700 dark:text-slate-300'),
      onclick: () => { view.filter = key; draw(); } }, label + ' ' + n);
    const search = h('input', { type: 'search', id: 'mcp-search', class: 'input w-full max-w-xs', placeholder: 'Filter servers', 'aria-label': 'Filter servers', autocomplete: 'off', value: view.q });
    search.addEventListener('input', () => { view.q = search.value; drawRows(); });
    const rows = h('div', { id: 'mcp-list' });
    const drawRows = () => {
      const sh = list.filter(s => (view.filter === 'all' || needsAttention(s)) && (s.name + ' ' + s.id + ' ' + whereOf(s)).toLowerCase().includes(view.q.trim().toLowerCase()));
      mount(rows, sh.length ? sh.map(row) : h('p', { class: 'muted px-5 py-4 text-sm' }, 'No server matches.'));
    };
    drawRows();
    mount(el, pageHeader('MCP servers', sub, h('button', { class: 'btn-secondary', type: 'button', id: 'mcp-config-open', onclick: () => configFileDialog(load) }, icon('code', 'size-4'), 'Config file'), addBtn()),
      list.length ? [
        attention.length ? notice('warn', `${attention.length} ${attention.length === 1 ? 'server needs' : 'servers need'} attention: sign in, or read its tools again. Nothing is turned on until you choose.`) : null,
        h('div', { class: 'my-4 flex flex-wrap items-center gap-2' }, search, chip('all', 'All', list.length), chip('attention', 'Needs attention', attention.length)),
        h('section', { class: 'card overflow-hidden' },
          h('div', { class: 'hidden gap-3 border-b border-slate-200 px-5 py-2 text-xs uppercase tracking-wide text-slate-500 md:grid md:grid-cols-[minmax(0,2.4fr)_1fr_1.2fr_.8fr_1fr_9.5rem] dark:border-slate-800' },
            h('span', {}, 'Server'), h('span', {}, 'Type'), h('span', {}, 'Sign-in'), h('span', {}, 'Tools on'), h('span', {}, 'Last read'), h('span', { class: 'w-28' })),
          rows)]
        : emptyState('plug', 'No MCP servers yet', 'Add a remote server by its HTTPS address, a command such as npx or uvx, or a container image. Agents get its tools only when you add them to an agent.'));
  }

  await load();
  return el;
}

// ---- one server ----

export async function mcpServerPage({ params, query }) {
  const el = h('div', {});
  const id = params.id;
  const TABS = [['tools', 'Tools'], ['signin', 'Sign-in'], ['settings', 'Settings']];
  const tab = TABS.some(([k]) => k === query.tab) ? query.tab : 'tools';
  const view = { q: '', filter: 'all' };
  let env = null, s = null;

  async function load() {
    let e;
    try { e = await loadEnv(); } catch (err) { mount(el, errorBox(err.message)); return; }
    s = e.servers.find(x => x.id === id);
    if (!s) { mount(el, pageHeader('MCP server not found', ''), h('p', { class: 'muted' }, 'There is no MCP server called "' + id + '". It may have been removed. '), h('a', { class: 'btn-secondary mt-3', href: '#/mcp-servers' }, 'Back to MCP servers')); return; }
    env = { ...e, reload: load, afterRemove: () => { location.hash = '#/mcp-servers'; } };
    env.act = actions(env);
    draw();
  }

  const tabHref = (k) => '#/mcp-servers/' + encodeURIComponent(id) + (k === 'tools' ? '' : '?tab=' + k);

  // The page is built again after each switch; it stays where it was, and so does the group that was open.
  function draw() {
    const y = window.scrollY, was = el.isConnected;
    drawNow();
    if (was) window.scrollTo(0, y);
  }

  function drawNow() {
    const si = signIn(s);
    const c = toolCounts(s.tools);
    const needs = s.oauth && (!s.signed_in_at || s.sign_in_problem);
    const stat = (label, value, hint, cls) => h('div', { class: 'card px-4 py-3' }, h('div', { class: 'muted text-xs' }, label), h('div', { class: 'mt-1 text-2xl font-semibold ' + (cls || '') }, value), hint ? h('div', { class: 'muted text-xs' }, hint) : null);
    mount(el,
      h('a', { class: 'muted mb-2 inline-flex items-center gap-1 text-sm hover:underline', href: '#/mcp-servers' }, '‹ MCP servers'),
      h('div', { class: 'flex flex-wrap items-start justify-between gap-3' },
        h('div', { class: 'min-w-0' },
          h('div', { class: 'flex flex-wrap items-center gap-2' }, h('h1', { class: 'font-display text-2xl font-bold' }, s.name), h('span', { class: 'pill-idle' }, kindLabel(s)), h('span', { class: TONE[si.tone], id: 'mcp-signin-state' }, si.text)),
          h('p', { class: 'muted mt-1 break-all font-mono text-xs' }, whereOf(s)),
          h('p', { class: 'muted mt-1 text-xs' }, s.discovered_at ? `Tools read ${relTime(s.discovered_at)}${s.protocol ? ' (' + (s.protocol === 'stdio' ? (s.kind === 'stdio' ? 'command' : 'container') : s.protocol === 'built-in' ? 'built in' : 'MCP ' + s.protocol) + ')' : ''}` : 'Tools not read yet')),
        h('div', { class: 'flex flex-wrap gap-2' },
          needs ? h('button', { class: 'btn-primary btn-sm', type: 'button', 'data-connect': s.id, onclick: () => env.act.connect(s) }, s.signed_in_at ? 'Sign in again' : 'Connect') : null,
          h('button', { class: 'btn-secondary btn-sm', type: 'button', 'data-discover': s.id, onclick: () => env.act.discover(s) }, icon('refresh', 'size-3.5'), 'Read its tools'),
          h('button', { class: 'btn-secondary btn-sm', type: 'button', onclick: () => env.act.form(s) }, icon('edit', 'size-3.5'), 'Change'),
          h('button', { class: 'btn-ghost btn-sm text-rose-600 dark:text-rose-400', type: 'button', 'aria-label': 'Remove ' + s.name, title: 'Remove', onclick: () => env.act.remove(s) }, icon('trash', 'size-3.5')))),
      s.sign_in_problem ? h('div', { class: 'mt-3' }, notice('warn', 'The sign-in no longer works: ' + s.sign_in_problem)) : null,
      s.error && !s.sign_in_problem ? h('div', { class: 'mt-3' }, errorBox('The last read failed: ' + s.error)) : null,
      h('div', { class: 'my-4 grid gap-3 sm:grid-cols-3' },
        stat('Tools on', h('span', {}, String(c.on), h('span', { class: 'muted text-sm font-normal' }, ' of ' + c.all)), null),
        stat('Can change things', h('span', {}, String(c.changesOn), h('span', { class: 'muted text-sm font-normal' }, ' on'))  , c.write + c.delete + ' of the tools can', c.changesOn ? 'text-amber-600 dark:text-amber-400' : ''),
        stat('Sign-in', si.text, s.oauth ? 'the vendor\'s own sign-in' : s.auth_secret ? 'secret ' + s.auth_secret : null)),
      h('nav', { 'aria-label': 'This server', class: 'mb-5 flex gap-1 border-b border-slate-200 dark:border-slate-800' }, TABS.map(([k, l]) =>
        h('a', { href: tabHref(k), 'aria-current': k === tab ? 'page' : null, 'data-tab': k,
          class: 'border-b-2 px-3 py-2.5 text-sm font-medium ' + (k === tab ? 'border-brand-600 text-brand-700 dark:border-brand-400 dark:text-brand-200' : 'border-transparent text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-white') },
          l, k === 'tools' ? h('span', { class: 'pill-idle ml-1.5' }, String(c.all)) : null))),
      tab === 'tools' ? toolsPanel() : tab === 'signin' ? signinPanel() : settingsPanel());
  }

  // ---- Tools ----
  function toolsPanel() {
    if (!s.tools.length) return h('p', { class: 'muted text-sm' }, 'Press Read its tools to see what it offers. Nothing is turned on until you choose.');
    const list = h('div', { class: 'space-y-3', id: 'mcp-tools-' + s.id });
    const chips = h('div', { class: 'flex flex-wrap items-center gap-2' });
    const search = h('input', { type: 'search', id: 'mcp-tool-search', class: 'input w-full max-w-xs', placeholder: 'Search ' + s.tools.length + ' tools', 'aria-label': 'Search tools', autocomplete: 'off', value: view.q });
    search.addEventListener('input', () => { view.q = search.value; drawList(); });

    const drawChips = () => {
      const c = toolCounts(s.tools);
      const chip = (key, label, n, tone) => h('button', { type: 'button', 'aria-pressed': String(view.filter === key), 'data-filter': key,
        class: 'rounded-full border px-3 py-1 text-sm ' + (view.filter === key ? 'border-brand-600 bg-brand-50 text-brand-700 dark:border-brand-400 dark:bg-brand-500/15 dark:text-brand-200' : 'border-slate-300 text-slate-600 dark:border-slate-700 dark:text-slate-300'),
        onclick: () => { view.filter = key; drawChips(); drawList(); } }, label + ' ' + n);
      mount(chips, chip('all', 'All', c.all), chip('on', 'On', c.on), chip('read', 'Reads', c.read), c.write ? chip('write', 'Changes things', c.write) : null, c.delete ? chip('delete', 'Can delete', c.delete) : null);
    };

    const toolRow = (t) => {
      const can = canToggle(t);
      const cb = h('input', { type: 'checkbox', class: 'mt-1 size-4', checked: !!t.enabled, disabled: !can && !t.enabled, 'aria-label': 'Turn on ' + t.name, onchange: () => setTools(enabledAfterToggle(s.tools, t.name, cb.checked), cb.checked ? 'Turned on' : 'Turned off') });
      return h('li', { class: 'flex items-start gap-3 px-5 py-3', 'data-tool': t.name },
        cb,
        h('div', { class: 'min-w-0 flex-1' },
          h('div', { class: 'flex flex-wrap items-center gap-2' }, h('code', { class: 'text-sm font-medium' }, t.name),
            t.read_only ? h('span', { class: 'pill-ok' }, 'reads only') : t.destructive ? h('span', { class: 'pill-bad' }, 'can delete') : t.writes ? h('span', { class: 'pill-bad' }, 'changes things') : h('span', { class: 'pill-wait' }, 'may change things'),
            t.enabled ? h('span', { class: 'muted text-xs' }, 'agents use it as ' + toolName(s.id, t.name)) : null),
          h('p', { class: 'muted mt-0.5 text-sm' }, t.description || 'No description.'),
          t.problem ? h('p', { class: 'mt-1 text-xs text-amber-700 dark:text-amber-400' }, t.problem) : null));
    };

    function drawList() {
      const shown = filterTools(s.tools, { query: view.q, filter: view.filter });
      const groups = groupByRisk(shown);
      mount(list, groups.length ? groups.map(g => {
        const on = g.tools.filter(t => t.enabled).length;
        const searching = view.q.trim() || view.filter !== 'all';
        return h('details', { class: 'card overflow-hidden', open: g.key === 'read' || on > 0 || !!searching, 'data-group': g.key },
          h('summary', { class: 'flex cursor-pointer items-center justify-between gap-2 bg-slate-50 px-5 py-2.5 text-sm font-semibold dark:bg-slate-900' },
            h('span', {}, g.title, h('span', { class: 'muted ml-2 font-normal' }, `${g.tools.length} ${g.tools.length === 1 ? 'tool' : 'tools'} · ${on} on`)),
            h('span', { class: 'flex gap-1.5 font-normal' }, setButtons(g.tools, 'data-group-' + g.key, g.title.toLowerCase()))),
          h('ul', { class: 'divide-y divide-slate-100 dark:divide-slate-800' }, g.tools.map(toolRow)));
      }) : h('p', { class: 'muted text-sm' }, 'No tool matches.'));
    }

    // Turn a whole set on or off in one go: a group, or everything the search and the filter show.
    function setButtons(tools, attr, what) {
      const mk = (on) => {
        const n = setChange(tools, on);
        return h('button', { class: 'btn-secondary btn-sm', type: 'button', [attr]: on ? 'on' : 'off', disabled: !n, 'aria-label': (on ? 'Turn on ' : 'Turn off ') + n + ' ' + what,
          onclick: (e) => { e.preventDefault(); e.stopPropagation(); setTools(enabledAfterSet(s.tools, tools, on), (on ? 'Turned on ' : 'Turned off ') + n + (n === 1 ? ' tool' : ' tools')); } }, on ? 'Select all' : 'Clear');
      };
      return [mk(true), mk(false)];
    }

    drawChips(); drawList();
    const reads = s.tools.filter(t => riskOf(t) === 'read' && !t.problem && !t.enabled).length;
    return h('div', { class: 'space-y-3' },
      h('div', { class: 'flex flex-wrap items-center justify-between gap-2' }, h('div', { class: 'flex flex-wrap items-center gap-2' }, search, chips),
        h('button', { class: 'btn-secondary btn-sm', type: 'button', id: 'mcp-turn-on-reads', disabled: !reads, onclick: () => setTools(enabledAfterReads(s.tools), 'Turned on ' + reads + (reads === 1 ? ' read tool' : ' read tools')) }, 'Turn on all reads')),
      list);
  }

  // The page is drawn again from the server's answer (a changed definition or a refused tool shows at once); the search and the filter are kept.
  async function setTools(enabled, ok) {
    try { await put('/v1/mcp-servers/' + encodeURIComponent(s.id) + '/tools', { enabled }); toast(ok, 'ok'); } catch (e) { toast(e.message, 'error'); }
    load();
  }

  // ---- Sign-in ----
  function signinPanel() {
    const si = signIn(s);
    return h('section', { class: 'card card-pad space-y-3 max-w-2xl' },
      h('div', { class: 'flex items-center gap-2' }, h('h2', { class: 'font-semibold' }, 'Sign-in'), h('span', { class: TONE[si.tone] }, si.text)),
      s.oauth ? h('p', { class: 'muted text-sm' }, 'This server asks people to sign in on the vendor\'s own page. Forgeline keeps the token in the vault and never shows it. An administrator signs in once for everyone.')
        : s.auth_secret ? h('p', { class: 'muted text-sm' }, (s.kind === 'builtin' ? 'The login' : 'The token') + ' comes from the secret ' + s.auth_secret + ' in Settings › Secrets.')
        : h('p', { class: 'muted text-sm' }, 'This server does not ask for a sign-in.'),
      s.oauth ? h('div', { class: 'flex gap-2' },
        h('button', { class: s.signed_in_at && !s.sign_in_problem ? 'btn-secondary btn-sm' : 'btn-primary btn-sm', type: 'button', 'data-connect': s.id, onclick: () => env.act.connect(s) }, s.signed_in_at ? 'Sign in again' : 'Connect'),
        s.signed_in_at ? h('button', { class: 'btn-secondary btn-sm', type: 'button', 'data-disconnect': s.id, onclick: () => env.act.disconnect(s) }, 'Disconnect') : null) : null);
  }

  // ---- Settings ----
  function settingsPanel() {
    const rows = [
      ['Id', s.id], ['Type', kindLabel(s)], [s.kind === 'stdio' ? 'Command' : s.kind === 'local' ? 'Image' : 'Address', whereOf(s)],
      s.oauth ? ['Sign-in', "the vendor's sign-in page" + (s.oauth_scopes ? ', scopes ' + s.oauth_scopes : '') + (s.identity === 'personal' ? '; each person uses their own account' : s.identity === 'either' ? '; people may link their own account' : '')] : ['Token secret', s.auth_secret || 'none'],
      s.allow_private ? ['Network', 'may reach a private network'] : null,
      s.run_as_image_user ? ['User', "runs as the image's own user"] : null,
      s.allow_scripts ? ['npm', 'install scripts allowed'] : null,
      s.network || (s.hosts && s.hosts.length) ? ['Network', s.network ? 'the whole network' : 'only ' + s.hosts.join(', ')] : null,
    ].filter(Boolean);
    return h('section', { class: 'card card-pad max-w-2xl space-y-3' },
      h('dl', { class: 'grid grid-cols-[8rem_minmax(0,1fr)] gap-x-4 gap-y-2 text-sm' }, rows.map(([k, v]) => [h('dt', { class: 'muted' }, k), h('dd', { class: 'break-all' }, v)])),
      h('div', { class: 'flex gap-2 pt-2' }, h('button', { class: 'btn-secondary btn-sm', type: 'button', onclick: () => env.act.form(s) }, icon('edit', 'size-3.5'), 'Change'),
        h('button', { class: 'btn-ghost btn-sm text-rose-600 dark:text-rose-400', type: 'button', onclick: () => env.act.remove(s) }, icon('trash', 'size-3.5'), 'Remove this server')));
  }

  mount(el, spinner());
  await load();
  return el;
}

function toolName(server, tool) {
  return 'mcp_' + server.replace(/-/g, '_') + '_' + tool.replace(/[-.]/g, '_');
}
