// Settings › Connectors (design note 060): the services people work in, one card each, from a reviewed list. Connect adds the MCP
// server for that service and signs in; what it may do is still decided on Settings › MCP servers, where every tool starts off.
import { h, icon, mount, pageHeader, spinner, errorBox, notice, toast, modal, field, confirmDialog } from '../lib/dom.js';
import { get, post } from '../lib/api.js';

const RESULTS = {
  ok: ['ok', 'Signed in. Open Manage tools to read what it offers and turn on the tools you want.'],
  expired: ['warn', 'That sign-in took too long or was already used. Press Connect to try again.'],
  refused: ['warn', 'The service refused the sign-in. Nothing was connected.'],
  failed: ['warn', 'The sign-in could not be finished. Nothing was connected; try again, or check the service\'s side.'],
};

export async function connectorsPage({ query } = {}) {
  const el = h('div', {});
  let secrets = [];
  async function load() {
    mount(el, pageHeader('Connectors', 'Connect the services your team works in.'), spinner());
    let catalog, servers;
    try {
      [catalog, servers, secrets] = await Promise.all([get('/v1/mcp-catalog').then(r => r.connectors), get('/v1/mcp-servers').then(r => r.servers),
        get('/v1/secrets').then(r => (r.secrets || []).map(s => s.name)).catch(() => [])]);
    } catch (e) { mount(el, pageHeader('Connectors', ''), errorBox(e.message)); return; }
    const by = new Map(servers.map(s => [s.id, s]));
    const result = RESULTS[query?.signin];
    const mine = new Set(catalog.map(c => c.id));
    const other = servers.filter(s => !mine.has(s.id));
    mount(el,
      pageHeader('Connectors', 'Connect the services your team works in, so agents and the assistant can work in them. Connecting gives access to nothing by itself: you turn on each tool afterwards, the ones that change things too, and whatever you turn on they can use.',
        h('div', { class: 'flex flex-wrap gap-2' },
          h('button', { class: 'btn-primary', type: 'button', id: 'connectors-by-address', onclick: addByAddress }, icon('plus', 'size-4'), 'Add by address'),
          h('a', { class: 'btn-secondary', href: '#/mcp-servers', id: 'connectors-advanced' }, icon('plug', 'size-4'), 'MCP servers (advanced)'))),
      result ? notice(result[0], result[1] + (query?.why ? ' Reason: ' + query.why : '')) : null,
      h('div', { class: 'grid gap-4 sm:grid-cols-2 lg:grid-cols-3', id: 'connector-list' }, catalog.map(c => card(c, by.get(c.id)))),
      other.length ? h('p', { class: 'muted mt-4 text-sm' }, `${other.length} more server${other.length === 1 ? '' : 's'} you added by hand ${other.length === 1 ? 'is' : 'are'} under `, h('a', { class: 'underline', href: '#/mcp-servers' }, 'MCP servers'), '.') : null);
  }

  function card(c, s) {
    const on = s ? s.tools.filter(t => t.enabled).length : 0;
    const signedIn = s && (!s.oauth || (s.signed_in_at && !s.sign_in_problem));
    const status = !s ? null : s.sign_in_problem ? h('span', { class: 'pill-bad' }, 'sign in again') : !signedIn ? h('span', { class: 'pill-wait' }, 'not signed in') : h('span', { class: 'pill-ok' }, 'connected');
    return h('section', { class: 'card flex flex-col p-4', 'data-connector': c.id },
      h('div', { class: 'flex items-start justify-between gap-2' }, h('h2', { class: 'font-display text-base font-semibold' }, c.name), status),
      h('p', { class: 'muted mt-1 flex-1 text-sm' }, c.summary),
      c.untested && !s ? h('p', { class: 'mt-2 text-xs text-amber-700 dark:text-amber-400' }, 'Not yet tested end to end. It may need a fix.') : null,
      s ? h('p', { class: 'muted mt-2 text-xs' }, `${on} of ${s.tools.length} tools on`) : null,
      h('div', { class: 'mt-3 flex flex-wrap gap-2' },
        !s ? h('button', { class: 'btn-primary btn-sm', type: 'button', 'data-connect': c.id, disabled: !c.available, onclick: () => connect(c) }, c.available ? 'Connect' : 'Not available yet')
          : !signedIn ? h('button', { class: 'btn-primary btn-sm', type: 'button', 'data-connect': c.id, onclick: () => signIn(s) }, s.sign_in_problem ? 'Sign in again' : 'Sign in') : null,
        s ? h('a', { class: 'btn-secondary btn-sm', href: '#/mcp-servers/' + encodeURIComponent(s.id), 'data-manage': c.id }, 'Manage tools') : null,
        s && s.oauth && s.signed_in_at ? h('button', { class: 'btn-ghost btn-sm', type: 'button', 'data-disconnect': c.id, onclick: () => disconnect(s) }, 'Disconnect') : null,
        h('a', { class: 'btn-ghost btn-sm', href: c.docs, target: '_blank', rel: 'noopener noreferrer' }, 'Documentation')));
  }

  // Signing in leaves this page for the vendor's and comes back to it.
  async function signIn(s) {
    try { const r = await post('/v1/mcp-servers/' + encodeURIComponent(s.id) + '/oauth/start', {}); location.assign(r.url); } catch (e) { toast(e.message, 'error'); }
  }

  async function disconnect(s) {
    if (!await confirmDialog({ title: 'Disconnect ' + s.name + '?', body: 'Forgeline forgets the sign-in and its tools stop working until someone signs in again. To revoke the app at the service, do it in the service\'s own settings.', confirmLabel: 'Disconnect', danger: true })) return;
    try { await post('/v1/mcp-servers/' + encodeURIComponent(s.id) + '/oauth/disconnect', {}); toast('Disconnected', 'ok'); } catch (e) { toast(e.message, 'error'); }
    load();
  }

  async function add(c, extra) {
    const body = { id: c.id, name: c.name, kind: c.kind, url: c.url, allow_private: !!c.allow_private, oauth: c.auth === 'oauth' };
    if (c.scopes) body.oauth_scopes = c.scopes;
    if (c.kind === 'builtin') body.builtin = c.builtin;
    else if (c.auth === 'token') Object.assign(body, { auth_header: c.auth_header, auth_scheme: c.auth_scheme || '' });
    return post('/v1/mcp-servers', Object.assign(body, extra));
  }

  // Anything the service needs from you is asked here; nothing is added until you press the button.
  function connect(c) {
    const needsAsk = c.auth === 'token' || c.needs_app || c.allow_private;
    const run = async (extra, close, err) => {
      try {
        await add(c, extra);
        if (close) close();
        if (c.auth === 'oauth') { const r = await post('/v1/mcp-servers/' + encodeURIComponent(c.id) + '/oauth/start', {}); location.assign(r.url); return; }
        await post('/v1/mcp-servers/' + encodeURIComponent(c.id) + '/discover').catch(() => {});
        toast('Connected. Turn on the tools you want next.', 'ok');
        location.hash = '#/mcp-servers/' + encodeURIComponent(c.id);
      } catch (e) { if (err) mount(err, errorBox(e.message)); else toast(e.message, 'error'); load(); }
    };
    if (!needsAsk) { run({}); return; }
    modal('Connect ' + c.name, (close) => {
      const err = h('div', {});
      const url = c.allow_private ? h('input', { id: 'connector-url', class: 'input', value: c.url }) : null;
      const secret = h('select', { id: 'connector-secret', class: 'input' }, [h('option', { value: '' }, 'Choose a secret')].concat(secrets.map(n => h('option', { value: n }, n))));
      const appId = h('input', { id: 'connector-client', class: 'input', placeholder: 'Client id of your app' });
      const go = h('button', { class: 'btn-primary', type: 'button', id: 'connector-go', onclick: () => {
        const extra = {};
        if (url) extra.url = url.value.trim();
        if (c.auth === 'token') { if (!secret.value) { mount(err, errorBox('Choose the secret that holds the token.')); return; } extra.auth_secret = secret.value; }
        if (c.needs_app) { if (!appId.value.trim()) { mount(err, errorBox('Give the app\'s client id.')); return; } Object.assign(extra, { oauth_client_id: appId.value.trim() }); if (secret.value) extra.oauth_client_secret = secret.value; }
        run(extra, close, err);
      } }, c.auth === 'oauth' ? 'Connect and sign in' : 'Connect');
      return h('div', { class: 'space-y-4' },
        c.token_help ? notice('info', c.token_help) : null,
        url ? field('Address', url, c.kind === 'builtin' ? 'Your Jenkins address, with its path if it has one.' : 'Your own server\'s MCP address.') : null,
        c.needs_app ? field('Client id', appId) : null,
        c.auth === 'token' || c.needs_app ? field(c.needs_app ? 'Client secret (from Secrets, optional)' : c.kind === 'builtin' ? 'Login (from Secrets): user:api-token' : 'Token (from Secrets)', secret, secrets.length ? 'Add it first under Settings › Secrets if it is not listed.' : 'No secrets yet: add one under Settings › Secrets first.') : null,
        err, h('div', { class: 'flex justify-end gap-2' }, h('button', { class: 'btn-secondary', type: 'button', onclick: () => close() }, 'Cancel'), go));
    });
  }

  // Any remote MCP server: give its address and Forgeline finds out how it signs in, as other MCP clients do.
  function addByAddress() {
    modal('Add a server by its address', (close) => {
      const url = h('input', { id: 'address-url', class: 'input', placeholder: 'https://mcp.example.com/mcp', autofocus: true });
      const priv = h('input', { id: 'address-private', type: 'checkbox', class: 'size-4' });
      const out = h('div', { class: 'space-y-3' });
      const checkBtn = h('button', { class: 'btn-primary', type: 'button', id: 'address-check', onclick: () => check() }, 'Check the address');
      async function check() {
        mount(out, spinner());
        let r;
        try { r = await post('/v1/mcp/probe', { url: url.value.trim(), allow_private: priv.checked }); } catch (e) { mount(out, errorBox(e.message)); return; }
        const p = r.probe;
        const name = h('input', { id: 'address-name', class: 'input', value: r.name });
        const secret = h('select', { id: 'address-secret', class: 'input' }, [h('option', { value: '' }, 'Choose a secret')].concat(secrets.map(n => h('option', { value: n }, n))));
        const appId = h('input', { id: 'address-client', class: 'input', placeholder: 'Client id of your app' });
        const err = h('div', {});
        const what = p.auth === 'none' ? 'This server needs no sign-in.'
          : p.auth === 'oauth' ? 'This server signs people in at ' + p.authorization + '.' + (p.registration === 'automatic' ? ' Forgeline registers itself there; nothing else is needed.' : ' It does not register apps itself: create an app with the vendor and give its client id below.')
          : 'This server wants a ' + p.scheme + ' credential and has no sign-in page.';
        const go = h('button', { class: 'btn-primary', type: 'button', id: 'address-add', onclick: async () => {
          const body = { name: name.value.trim() || r.name, kind: 'remote', url: url.value.trim(), allow_private: priv.checked, oauth: p.auth === 'oauth' };
          if (p.auth === 'token') {
            if (!secret.value) { mount(err, errorBox('Choose the secret that holds the credential.')); return; }
            Object.assign(body, { auth_header: 'Authorization', auth_scheme: p.scheme === 'Basic' ? 'Basic' : 'Bearer', auth_secret: secret.value });
          }
          if (p.auth === 'oauth' && p.registration === 'client_id') {
            if (!appId.value.trim()) { mount(err, errorBox('Give the app\'s client id.')); return; }
            body.oauth_client_id = appId.value.trim();
            if (secret.value) body.oauth_client_secret = secret.value;
          }
          try {
            const taken = new Set((await get('/v1/mcp-servers')).servers.map(x => x.id));
            let id = r.id; for (let n = 2; taken.has(id); n++) id = r.id.slice(0, 26) + '-' + n;
            body.id = id;
            await post('/v1/mcp-servers', body);
            close();
            if (p.auth === 'oauth') { const st = await post('/v1/mcp-servers/' + encodeURIComponent(id) + '/oauth/start', {}); location.assign(st.url); return; }
            await post('/v1/mcp-servers/' + encodeURIComponent(id) + '/discover').catch(() => {});
            toast('Added. Turn on the tools you want next.', 'ok');
            location.hash = '#/mcp-servers/' + encodeURIComponent(id);
          } catch (e) { mount(err, errorBox(e.message)); }
        } }, p.auth === 'oauth' ? 'Add and sign in' : 'Add');
        mount(out, notice('info', what), p.note ? notice('warn', p.note) : null,
          field('Name', name),
          p.auth === 'oauth' && p.registration === 'client_id' ? field('Client id', appId) : null,
          p.auth === 'token' || p.auth === 'oauth' && p.registration === 'client_id'
            ? field(p.auth === 'token' ? (p.scheme === 'Basic' ? 'Credential (from Secrets): base64 of user:token' : 'Token (from Secrets)') : 'Client secret (from Secrets, optional)', secret,
              secrets.length ? 'Add it first under Settings › Secrets if it is not listed.' : 'No secrets yet: add one under Settings › Secrets first.') : null,
          err, h('div', { class: 'flex justify-end' }, go));
      }
      return h('div', { class: 'space-y-4' },
        field('Server address', url, 'The address of its MCP endpoint, usually ending in /mcp.'),
        h('label', { class: 'flex items-center gap-2 text-sm' }, priv, 'This server is on my own network (plain http is allowed there)'),
        h('div', { class: 'flex justify-end gap-2' }, h('button', { class: 'btn-secondary', type: 'button', onclick: () => close() }, 'Cancel'), checkBtn),
        out);
    });
  }

  await load();
  return el;
}
