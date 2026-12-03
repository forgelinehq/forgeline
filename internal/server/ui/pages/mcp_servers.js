// Settings › MCP servers (design note 042): remote servers over HTTPS, local ones as containers, and stdio servers run from a command (note 060). Tools are discovered,
// start off, and are turned on one by one; only read-only tools can be. A tool whose definition changes after it was
// turned on is off again, with the reason shown.
import { h, icon, mount, pageHeader, spinner, errorBox, notice, toast, modal, field, emptyState, relTime, confirmDialog } from '../lib/dom.js';
import { get, post, put, del } from '../lib/api.js';

export async function mcpServersPage() {
  const el = h('div', {});
  let secrets = [];
  let catalog = [];
  async function load() {
    mount(el, pageHeader('MCP servers', 'Connections that give agents and the assistant more tools.'), spinner());
    let list;
    try {
      [list, secrets] = await Promise.all([get('/v1/mcp-servers').then(r => r.servers), get('/v1/secrets').then(r => (r.secrets || []).map(s => s.name)).catch(() => [])]);
      catalog = await get('/v1/mcp-catalog').then(r => r.connectors).catch(() => []);
    } catch (e) { mount(el, pageHeader('MCP servers', ''), errorBox(e.message)); return; }
    mount(el, pageHeader('MCP servers', 'Connections that give agents and the assistant more tools. A tool is off until you turn it on, and only tools that only read can be turned on.',
      h('button', { class: 'btn-primary', type: 'button', id: 'mcp-add', onclick: () => form(null) }, icon('plus', 'size-4'), 'Add MCP server')),
      list.length ? h('div', { class: 'space-y-4', id: 'mcp-list' }, list.map(card))
        : emptyState('plug', 'No MCP servers yet', 'Add a remote server by its HTTPS address, a command such as npx or uvx, or a container image. Agents get its tools only when you add them to an agent.'));
  }

  function card(s) {
    const on = s.tools.filter(t => t.enabled).length;
    const where = s.kind === 'remote' || s.kind === 'builtin' ? s.url : s.kind === 'stdio' ? s.command : s.image;
    return h('section', { class: 'card', 'data-mcp': s.id },
      h('div', { class: 'flex flex-wrap items-start justify-between gap-3 border-b border-slate-200 px-5 py-3 dark:border-slate-800' },
        h('div', { class: 'min-w-0' },
          h('h2', { class: 'font-display text-lg font-semibold' }, s.name, h('span', { class: 'pill-idle ml-2 align-middle' }, s.kind === 'remote' ? 'remote' : s.kind === 'builtin' ? 'built in' : s.kind === 'stdio' ? (s.runner === 'host' ? 'command on this machine' : 'command in a container') : 'local container')),
          h('p', { class: 'muted mt-0.5 break-all font-mono text-xs' }, where),
          h('p', { class: 'muted mt-1 text-xs' }, [
            s.discovered_at ? `Tools read ${relTime(s.discovered_at)}${s.protocol ? ' (' + (s.protocol === 'stdio' ? (s.kind === 'stdio' ? 'command' : 'container') : s.protocol === 'built-in' ? 'built in' : 'MCP ' + s.protocol) + ')' : ''}` : 'Tools not read yet',
            `${on} of ${s.tools.length} on`, s.for_assistant ? 'offered to the assistant' : 'agents only',
            s.auth_secret ? (s.kind === 'builtin' ? 'login from secret ' : 'token from secret ') + s.auth_secret : null, s.oauth ? (s.signed_in_at ? 'signed in ' + relTime(s.signed_in_at) : 'not signed in yet') : null, s.allow_private ? 'may reach a private network' : null,
            s.run_as_image_user ? "runs as the image's own user" : null, s.allow_scripts ? 'npm install scripts allowed' : null,
          ].filter(Boolean).join(' · '))),
        h('div', { class: 'flex flex-wrap gap-2' },
          s.oauth ? h('button', { class: s.signed_in_at && !s.sign_in_problem ? 'btn-secondary btn-sm' : 'btn-primary btn-sm', type: 'button', 'data-connect': s.id, onclick: () => connect(s) }, s.signed_in_at ? 'Sign in again' : 'Connect') : null,
          s.oauth && s.signed_in_at ? h('button', { class: 'btn-secondary btn-sm', type: 'button', 'data-disconnect': s.id, onclick: () => disconnect(s) }, 'Disconnect') : null,
          h('button', { class: 'btn-secondary btn-sm', type: 'button', 'data-discover': s.id, onclick: () => discover(s) }, icon('refresh', 'size-3.5'), 'Read its tools'),
          h('button', { class: 'btn-secondary btn-sm', type: 'button', onclick: () => form(s) }, icon('edit', 'size-3.5'), 'Change'),
          h('button', { class: 'btn-ghost btn-sm text-rose-600 dark:text-rose-400', type: 'button', 'aria-label': 'Remove ' + s.name, title: 'Remove', onclick: () => remove(s) }, icon('trash', 'size-3.5')))),
      s.sign_in_problem ? h('div', { class: 'px-5 pt-3' }, notice('warn', 'The sign-in no longer works: ' + s.sign_in_problem)) : null,
      s.error && !s.sign_in_problem ? h('div', { class: 'px-5 pt-3' }, errorBox('The last read failed: ' + s.error)) : null,
      s.tools.length ? h('ul', { class: 'divide-y divide-slate-100 dark:divide-slate-800', id: 'mcp-tools-' + s.id }, s.tools.map(t => tool(s, t)))
        : h('p', { class: 'muted px-5 py-4 text-sm' }, 'Press Read its tools to see what it offers. Nothing is turned on until you choose.'));
  }

  function tool(s, t) {
    const can = !t.problem || t.problem.startsWith('its definition changed') || t.markable;
    const cb = h('input', { type: 'checkbox', class: 'mt-1 size-4', checked: !!t.enabled, disabled: !can && !t.enabled, 'aria-label': 'Turn on ' + t.name,
      onchange: () => setTools(s, t, cb) });
    return h('li', { class: 'flex items-start gap-3 px-5 py-3', 'data-tool': t.name },
      cb,
      h('div', { class: 'min-w-0 flex-1' },
        h('div', { class: 'flex flex-wrap items-center gap-2' }, h('code', { class: 'text-sm font-medium' }, t.name),
          t.read_only ? h('span', { class: 'pill-ok' }, 'reads only')
            : t.marked_read_only_by ? h('span', { class: 'pill-ok' }, 'reads only, marked by ' + t.marked_read_only_by)
            : t.destructive ? h('span', { class: 'pill-bad' }, 'destructive')
            : t.writes ? h('span', { class: 'pill-bad' }, 'changes things') : h('span', { class: 'pill-wait' }, 'not marked by its server'),
          t.enabled ? h('span', { class: 'muted text-xs' }, 'agents use it as ' + toolName(s.id, t.name)) : null),
        h('p', { class: 'muted mt-0.5 text-sm' }, t.description || 'No description.'),
        t.problem ? h('p', { class: 'mt-1 text-xs text-amber-700 dark:text-amber-400' }, t.problem) : null));
  }

  async function setTools(s, tool, cb) {
    const on = cb.checked;
    // A tool its server does not call read-only is turned on only when the administrator says they checked it.
    if (on && !tool.read_only && tool.markable && !await confirmDialog({ title: 'Mark ' + tool.name + ' read-only?',
      body: 'Its server does not say this tool only reads. Turn it on only if you have checked that it changes nothing: ' +
        'a tool that changes things would bypass approvals. You are named as the one who marked it, in the audit log and on this page. ' +
        'If the server changes the tool, it turns off again.', confirmLabel: 'It only reads: turn it on' })) { cb.checked = false; return; }
    const others = s.tools.filter(t => t.enabled && t.name !== tool.name);
    const enabled = others.map(t => t.name).concat(on ? [tool.name] : []);
    const readOnly = others.filter(t => t.marked_read_only_by).map(t => t.name).concat(on && !tool.read_only ? [tool.name] : []);
    try { await put('/v1/mcp-servers/' + encodeURIComponent(s.id) + '/tools', { enabled, read_only: readOnly }); toast(on ? 'Turned on' : 'Turned off', 'ok'); } catch (e) { toast(e.message, 'error'); }
    load();
  }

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
    try { await del('/v1/mcp-servers/' + encodeURIComponent(s.id)); toast('Removed', 'ok'); } catch (e) { toast(e.message, 'error'); }
    load();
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
      const asst = h('input', { id: 'mcp-assistant', type: 'checkbox', class: 'size-4', checked: !!s?.for_assistant });
      const err = h('div', {});
      const tokenBox = h('div', { class: 'grid grid-cols-3 gap-2' }, field('Token (from Secrets)', secret), field('Header', header), field('Scheme', scheme));
      const oauthBox = h('div', { class: 'space-y-3' }, h('div', { class: 'grid grid-cols-2 gap-2' }, field('Client id', oClient, 'Most servers register Forgeline by themselves'), field('Client secret', oSecret)), field('Scopes', oScopes),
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
        const body = { id: id.value.trim(), name: name.value.trim(), kind, for_assistant: asst.checked };
        if (kind === 'remote') {
          const oauth = how.value === 'oauth';
          Object.assign(body, { url: url.value.trim(), auth_secret: oauth ? '' : secret.value, auth_header: !oauth && secret.value ? header.value.trim() : '', auth_scheme: !oauth && secret.value ? scheme.value.trim() : '', allow_private: priv.checked,
            oauth, oauth_client_id: oauth ? oClient.value.trim() : '', oauth_client_secret: oauth ? oSecret.value : '', oauth_scopes: oauth ? oScopes.value.trim() : '' });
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
        h('label', { class: 'flex items-center gap-2 text-sm', for: 'mcp-assistant' }, asst, 'Offer its turned-on tools to the assistant (agents get them only when you add them)'),
        notice('info', 'What a tool returns is treated as data, never as instructions. Every call is in the audit log.'), err,
        h('div', { class: 'flex justify-end gap-2' }, h('button', { class: 'btn-secondary', type: 'button', onclick: () => close() }, 'Cancel'), save));
    }, { wide: true });
  }

  await load();
  return el;
}

function toolName(server, tool) {
  return 'mcp_' + server.replace(/-/g, '_') + '_' + tool.replace(/[-.]/g, '_');
}
