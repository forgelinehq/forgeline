import { h, icon, mount, pageHeader, pill, relTime, emptyState, spinner, errorBox, notice, toast, modal, confirmDialog, field } from '../lib/dom.js';
import { get, post, put, del, atLeast, mayDelete } from '../lib/api.js';
import { navigate } from '../lib/router.js';
import { session } from '../app.js';
import { definitionOf, formOf, starter, lines } from '../lib/tooldef.js';

// Written tools (design note 055): source in any language with its libraries, built into an image and tested with no
// network and no secrets. Once an administrator approves a tested version, the assistant and agents can call it.

const STATUS = { building: ['pill-wait', 'Building'], passed: ['pill-ok', 'Tests passed'], failed: ['pill-bad', 'Tests failed'] };
const statusPill = (s) => { const [cls, text] = STATUS[s] || ['pill-idle', 'Not tested']; return h('span', { class: cls, 'data-tool-status': s || 'none' }, text); };
const mono = 'input w-full font-mono text-xs';
const code = (text) => h('pre', { class: 'max-h-80 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-slate-50 p-3 font-mono text-xs dark:bg-slate-800/60' }, text);

export async function toolsPage() {
  const admin = atLeast(session.role, 'admin');
  const el = h('div', {});
  async function load() {
    let r;
    try { r = await get('/v1/ai/custom-tools'); } catch (e) { return mount(el, errorBox(e.message)); }
    const set = async (body, said) => { try { await put('/v1/ai/custom-tools/settings', body); toast(said, 'ok'); load(); } catch (e) { toast(e.message, 'error'); } };
    mount(el, pageHeader('Tools', 'Small programs that fill a gap in what the assistant can do, in any language with the libraries they need. A tool is built and its tests run in a container with no network and no secrets. The assistant and agents can call it once an administrator approves it.',
      admin && r.enabled && h('button', { class: 'btn-secondary btn-sm', type: 'button', id: 'tool-registries', onclick: () => registries(r.registries, set) }, 'Registries'),
      admin && r.enabled && h('button', { class: 'btn-ghost btn-sm', type: 'button', id: 'tools-off', onclick: () => set({ enabled: false, registries: r.registries }, 'Tools are off') }, 'Turn off'),
      r.enabled && h('button', { class: 'btn-primary', type: 'button', id: 'new-tool', onclick: () => toolForm(null, r.bases) }, icon('plus', 'size-4'), 'New tool')),
    !r.enabled && h('div', { class: 'mb-4' }, notice('info', 'Tools are off. Building one runs an install command and downloads its libraries, in containers on this server. ',
      admin ? h('button', { class: 'btn-primary btn-sm ml-2', type: 'button', id: 'tools-on', onclick: () => set({ enabled: true, registries: r.registries }, 'Tools are on') }, 'Turn on tools') : 'An administrator turns them on.')),
    r.tools.length ? h('div', { class: 'card overflow-x-auto' }, h('table', { class: 'tbl' }, h('thead', {}, h('tr', {}, ['Tool', 'What it does', 'Image', 'Version', 'Last check', 'Approved'].map(x => h('th', {}, x)))),
      h('tbody', {}, r.tools.map(t => h('tr', { class: 'row-link', tabindex: '0', 'data-custom-tool': t.id, onclick: () => navigate('/tools/' + t.id), onkeydown: (e) => { if (e.key === 'Enter') navigate('/tools/' + t.id); } },
        h('td', { class: 'font-medium' }, t.name), h('td', { class: 'muted max-w-lg truncate text-sm' }, t.description), h('td', { class: 'font-mono text-xs' }, t.base), h('td', { class: 'text-sm' }, 'v' + t.current), h('td', {}, statusPill(t.status)), h('td', { class: 'text-sm' }, t.approved ? h('span', { class: 'pill-ok' }, 'v' + t.approved) : h('span', { class: 'muted' }, 'no')))))))
      : emptyState('tool', 'No tools yet', r.enabled ? 'Write one: its code, the libraries it needs and at least one test.' : ''));
  }
  mount(el, spinner());
  await load();
  return el;
}

function registries(current, set) {
  modal('Registries a build may reach', (close) => {
    const box = h('textarea', { class: mono, rows: '8', id: 'tool-registry-list' }, current.join('\n'));
    return h('div', { class: 'space-y-4' }, field('One host per line', box, 'An install downloads libraries from these and can reach nothing else. Add :80 for plain HTTP.'),
      h('div', { class: 'flex justify-end gap-2' }, h('button', { class: 'btn-secondary', type: 'button', onclick: () => close() }, 'Cancel'),
        h('button', { class: 'btn-primary', type: 'button', onclick: async () => { await set({ enabled: true, registries: lines(box.value) }, 'Saved'); close(); } }, 'Save')));
  });
}

/** The form for a new tool, or a new version of one. */
function toolForm(tool, bases, after) {
  const last = tool?.versions.at(-1);
  const form = last ? formOf(last.definition) : starter();
  modal(tool ? 'New version of ' + tool.name : 'New tool', (close) => {
    const name = h('input', { class: 'input', id: 'tool-name', maxlength: '60', value: tool?.name || '', placeholder: 'Word count' });
    const desc = h('input', { class: 'input', id: 'tool-desc', maxlength: '300', value: tool?.description || '', placeholder: 'One line: what it does' });
    const base = h('input', { class: mono, id: 'tool-base', value: form.base, list: 'tool-bases' });
    const area = (id, value, rows) => h('textarea', { class: mono, id, rows: String(rows), spellcheck: 'false' }, value);
    const rows = (host, list, draw, add, empty) => {
      const render = () => mount(host, list.map((x, i) => h('div', { class: 'space-y-1 rounded-lg border border-slate-200 p-2 dark:border-slate-700' }, draw(x, i),
        h('button', { class: 'btn-ghost btn-sm', type: 'button', onclick: () => { list.splice(i, 1); render(); } }, 'Remove'))),
      h('button', { class: 'btn-secondary btn-sm', type: 'button', onclick: () => { list.push(empty()); render(); } }, icon('plus', 'size-3.5'), add));
      render();
    };
    const bind = (el, obj, key) => { el.addEventListener('input', () => { obj[key] = el.value; }); return el; };
    const files = h('div', { class: 'space-y-2' }), tests = h('div', { class: 'space-y-2' });
    rows(files, form.files, (f, i) => [bind(h('input', { class: mono, value: f.path, placeholder: 'main.py', 'aria-label': `File ${i + 1} path`, 'data-file-path': String(i) }), f, 'path'),
      bind(h('textarea', { class: mono, rows: '8', spellcheck: 'false', 'aria-label': `File ${i + 1} content`, 'data-file-content': String(i) }, f.content), f, 'content')], 'Add a file', () => ({ path: '', content: '' }));
    rows(tests, form.tests, (t, i) => [bind(h('input', { class: 'input text-sm', value: t.name, placeholder: 'What this test checks', 'aria-label': `Test ${i + 1} name` }), t, 'name'),
      bind(h('input', { class: mono, value: t.args, placeholder: '{"word": "hi"}', 'aria-label': `Test ${i + 1} arguments`, 'data-test-args': String(i) }), t, 'args'),
      bind(h('textarea', { class: mono, rows: '2', placeholder: 'Text the output must contain, one per line', 'aria-label': `Test ${i + 1} expected output` }, t.contains), t, 'contains')], 'Add a test', () => ({ name: '', args: '{}', contains: '' }));
    const install = area('tool-install', form.install, 2), run = area('tool-run', form.run, 2), args = area('tool-args', form.args, 3), hosts = area('tool-hosts', form.hosts, 2), secrets = area('tool-secrets', form.secrets, 2);
    const note = h('input', { class: 'input', id: 'tool-note', maxlength: '200', placeholder: 'What changed (optional)' });
    const problem = h('div', {});
    const save = h('button', { class: 'btn-primary', type: 'button', id: 'tool-save', onclick: async () => {
      save.disabled = true;
      try {
        const definition = definitionOf({ ...form, base: base.value, install: install.value, run: run.value, args: args.value, hosts: hosts.value, secrets: secrets.value });
        const body = { name: name.value, description: desc.value, definition, note: note.value };
        const saved = await post(tool ? '/v1/ai/custom-tools/' + tool.id + '/versions' : '/v1/ai/custom-tools', body);
        close();
        toast('Saved. Build and test it next.', 'ok');
        if (tool) after(); else navigate('/tools/' + saved.id);
      } catch (e) { mount(problem, errorBox(e.message)); save.disabled = false; }
    } }, 'Save');
    return h('div', { class: 'space-y-4' },
      field('Name', name), field('Description', desc),
      field('Base image', base, 'The language. ' + bases.join(', ') + '; another image is built by an administrator.'),
      h('datalist', { id: 'tool-bases' }, bases.map(b => h('option', { value: b }))),
      h('div', {}, h('div', { class: 'label' }, 'Source files'), files),
      field('Install command', install, 'Runs once, in the build, to get libraries. Give exact versions, such as: pip install --target . six==1.17.0'),
      field('Run command', run, 'The program and its arguments, one per line. A call gets one JSON object on standard input and answers on standard output.'),
      field('Arguments', args, 'One per line: name, string|number|boolean, required|optional, what it is'),
      field('Hosts it asks for', hosts, 'One per line. Nothing is reachable while it is tested.'),
      field('Secrets it asks for', secrets, 'Names, one per line. A test gets none.'),
      h('div', {}, h('div', { class: 'label' }, 'Tests'), tests),
      field('Note', note), problem,
      h('div', { class: 'flex justify-end gap-2' }, h('button', { class: 'btn-secondary', type: 'button', onclick: () => close() }, 'Cancel'), save));
  }, { wide: true });
}

export async function toolPage({ params, query }) {
  const el = h('div', {});
  let tool, bases = [], selected = Number(query?.version) || 0, timer;
  async function load(latest) {
    try {
      [tool, bases] = await Promise.all([get('/v1/ai/custom-tools/' + encodeURIComponent(params.id)), get('/v1/ai/custom-tools').then(r => r.bases)]);
    } catch (e) { return mount(el, errorBox(e.message)); }
    if (latest || !tool.versions.some(v => v.n === selected)) selected = tool.versions.at(-1).n;
    draw();
  }
  function draw() {
    const v = tool.versions.find(x => x.n === selected), d = v.definition, c = v.check;
    const row = (label, value) => h('div', { class: 'grid gap-1 sm:grid-cols-[9rem_1fr]' }, h('dt', { class: 'muted text-xs font-medium' }, label), h('dd', { class: 'min-w-0 break-words text-sm' }, value));
    const none = () => h('span', { class: 'muted' }, 'none'); // an element can be in one place only
    mount(el, pageHeader(tool.name, tool.description,
      h('a', { class: 'btn-secondary btn-sm', href: '#/tools' }, 'All tools'),
      h('button', { class: 'btn-primary btn-sm', type: 'button', id: 'tool-test', disabled: c?.status === 'building', onclick: async () => {
        try { await post('/v1/ai/custom-tools/' + tool.id + '/versions/' + v.n + '/test'); load(false); } catch (e) { toast(e.message, 'error'); }
      } }, icon('play', 'size-3.5'), 'Build and test'),
      h('button', { class: 'btn-secondary btn-sm', type: 'button', id: 'tool-new-version', onclick: () => toolForm(tool, bases, () => load(true)) }, icon('edit', 'size-3.5'), 'Edit'),
      mayDelete(session, tool.versions[0]?.by) && h('button', { class: 'btn-ghost btn-sm text-rose-600 dark:text-rose-400', type: 'button', onclick: async () => {
        if (!await confirmDialog({ title: 'Delete ' + tool.name + '?', body: 'Every version and its built image is removed.', confirmLabel: 'Delete', danger: true })) return;
        try { await del('/v1/ai/custom-tools/' + tool.id); toast('Deleted', 'ok'); navigate('/tools'); } catch (e) { toast(e.message, 'error'); }
      } }, icon('trash', 'size-3.5'), 'Delete')),
    h('div', { class: 'space-y-4' },
      approvalCard(v),
      h('section', { class: 'card card-pad space-y-3', id: 'tool-check' }, h('div', { class: 'flex flex-wrap items-center gap-2' }, h('h2', { class: 'h-section' }, 'Version ' + v.n + ': build and tests'), statusPill(c?.status),
        c && h('span', { class: 'muted text-xs' }, 'by ' + c.by + ', ' + relTime(c.at))),
      !c && h('p', { class: 'muted text-sm' }, 'Not built yet.'),
      c?.status === 'building' && h('p', { class: 'muted text-sm', role: 'status' }, 'Installing the libraries and running the tests. This can take a few minutes.'),
      c?.error && errorBox(c.error),
      c?.results?.map(r => h('div', { class: 'space-y-1', 'data-tool-test': r.ok ? 'passed' : 'failed' }, h('div', { class: 'flex items-center gap-2 text-sm' }, pill(r.ok ? 'succeeded' : 'failed', r.ok ? 'Passed' : 'Failed'), h('span', { class: 'font-medium' }, r.name)),
        r.error && h('p', { class: 'text-sm text-rose-700 dark:text-rose-400' }, r.error), r.output && code(r.output))),
      c?.log && h('details', { open: c.status === 'failed' }, h('summary', { class: 'cursor-pointer text-sm underline' }, 'Build log'), code(c.log)),
      c?.base && h('p', { class: 'muted break-all text-xs' }, 'Built from ' + c.base)),
      h('section', { class: 'card card-pad space-y-3' }, h('h2', { class: 'h-section' }, 'What it is'),
        h('dl', { class: 'space-y-2' },
          row('Image', h('code', { class: 'text-xs' }, d.base)),
          row('Install', d.install ? code(d.install) : none()),
          row('Run', h('code', { class: 'text-xs' }, d.run.join(' '))),
          row('Arguments', d.args?.length ? h('ul', {}, d.args.map(a => h('li', {}, h('code', { class: 'text-xs' }, a.name), ' ', a.type, a.required ? ', required' : '', ': ', a.description))) : none()),
          row('Hosts it asks for', d.hosts?.length ? d.hosts.join(', ') : none()),
          row('Secrets it asks for', d.secrets?.length ? d.secrets.join(', ') : none()),
          row('Fingerprint', h('code', { class: 'text-xs', title: v.hash }, v.hash.slice(0, 12))),
          row('Saved by', v.by + ' (' + v.by_role + '), ' + relTime(v.at) + (v.note ? ': ' + v.note : ''))),
        d.files.map(f => h('div', {}, h('div', { class: 'muted mb-1 font-mono text-xs' }, f.path), code(f.content))),
        h('div', {}, h('div', { class: 'muted mb-1 text-xs font-medium' }, 'Tests'), h('ul', { class: 'space-y-1 text-sm' }, d.tests.map(t => h('li', {}, t.name, ': ', h('code', { class: 'break-all text-xs' }, JSON.stringify(t.args)), ' must give ', t.contains.map(x => h('code', { class: 'mr-1 text-xs' }, x))))))),
      tool.versions.length > 1 && h('section', { class: 'card card-pad' }, h('h2', { class: 'h-section mb-2' }, 'History'),
        h('ul', { class: 'space-y-1' }, [...tool.versions].reverse().map(x => h('li', { class: 'flex flex-wrap items-center gap-2 text-sm' },
          h('button', { class: x.n === selected ? 'btn-primary btn-sm' : 'btn-secondary btn-sm', type: 'button', 'data-tool-version': String(x.n), onclick: () => { selected = x.n; draw(); } }, 'v' + x.n),
          statusPill(x.check?.status), h('span', { class: 'muted text-xs' }, x.by + ', ' + relTime(x.at) + (x.note ? ': ' + x.note : ''))))))));
    clearTimeout(timer);
    if (tool.versions.some(x => x.check?.status === 'building')) timer = setTimeout(() => { if (document.body.contains(el)) load(false); }, 3000);
  }
  /** Which version may be called, what it was granted, and for an administrator the buttons that change that. */
  function approvalCard(v) {
    const admin = atLeast(session.role, 'admin'), a = tool.approval;
    const ready = v.check?.status === 'passed' && !(a && a.version === v.n && a.image === v.check.image);
    return h('section', { class: 'card card-pad space-y-2', id: 'tool-approval' },
      h('div', { class: 'flex flex-wrap items-center gap-2' }, h('h2', { class: 'h-section' }, 'Approval'),
        a ? h('span', { class: 'pill-ok' }, 'v' + a.version + ' approved') : h('span', { class: 'pill-idle' }, 'Not approved'),
        a && h('span', { class: 'muted text-xs' }, 'by ' + a.by + ', ' + relTime(a.at))),
      a ? h('p', { class: 'text-sm' }, 'The assistant and agents call it as ', h('code', { class: 'text-xs' }, 'tool_' + tool.id.replace(/-/g, '_')), '. Network: ', a.hosts?.length ? a.hosts.join(', ') : 'none', '. Secrets: ', a.secrets?.length ? a.secrets.join(', ') : 'none', '.',
        (a.hosts?.length || a.secrets?.length) ? (a.unattended ? ' Agents may call it without asking.' : ' A person is asked before it runs.') : '')
        : h('p', { class: 'muted text-sm' }, 'Nothing can call this tool.'),
      admin && h('div', { class: 'flex flex-wrap gap-2' },
        ready && h('button', { class: 'btn-primary btn-sm', type: 'button', id: 'tool-approve', onclick: () => approve(v) }, icon('check', 'size-3.5'), 'Approve v' + v.n),
        a && h('button', { class: 'btn-ghost btn-sm', type: 'button', id: 'tool-withdraw', onclick: async () => {
          try { await del('/v1/ai/custom-tools/' + tool.id + '/approval'); toast('Withdrawn', 'ok'); load(false); } catch (e) { toast(e.message, 'error'); }
        } }, 'Withdraw')));
  }
  function approve(v) {
    const d = v.definition;
    modal('Approve ' + tool.name + ' v' + v.n, (close) => {
      const pick = (kind, names) => names.map(n => { const box = h('input', { type: 'checkbox', 'data-grant': kind, value: n }); return h('label', { class: 'flex items-center gap-2 text-sm' }, box, h('code', { class: 'text-xs' }, n)); });
      const unattended = h('input', { type: 'checkbox', id: 'tool-unattended' });
      const problem = h('div', {});
      const chosen = (form, kind) => [...form.querySelectorAll(`input[data-grant="${kind}"]`)].filter(x => x.checked).map(x => x.value);
      return h('div', { class: 'space-y-4' },
        notice('warn', 'Read the source, the libraries and the tests first. A host or secret you tick is given to the program and to every library it installed: it can change things there, not only read.'),
        d.hosts?.length ? h('div', { class: 'space-y-1' }, h('div', { class: 'label' }, 'Network it may reach'), pick('host', d.hosts)) : h('p', { class: 'muted text-sm' }, 'It asks for no network.'),
        d.secrets?.length ? h('div', { class: 'space-y-1' }, h('div', { class: 'label' }, 'Secrets it is given'), pick('secret', d.secrets)) : h('p', { class: 'muted text-sm' }, 'It asks for no secrets.'),
        (d.hosts?.length || d.secrets?.length) ? h('label', { class: 'flex items-start gap-2 text-sm' }, unattended, h('span', {}, 'Agents may call it without a person. Otherwise it runs only in a chat, after the person says yes.')) : null,
        problem,
        h('div', { class: 'flex justify-end gap-2' }, h('button', { class: 'btn-secondary', type: 'button', onclick: () => close() }, 'Cancel'),
          h('button', { class: 'btn-primary', type: 'button', id: 'tool-approve-go', onclick: async (e) => {
            const form = e.target.closest('form');
            try {
              await post('/v1/ai/custom-tools/' + tool.id + '/approval', { version: v.n, hash: v.hash, image: v.check.image, hosts: chosen(form, 'host'), secrets: chosen(form, 'secret'), unattended: unattended.checked });
              close(); toast('Approved', 'ok'); load(false);
            } catch (err) { mount(problem, errorBox(err.message)); }
          } }, 'Approve')));
    }, { wide: true });
  }
  mount(el, spinner());
  await load(false);
  el.cleanup = () => clearTimeout(timer);
  return el;
}
