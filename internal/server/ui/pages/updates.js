// Settings › Workspace › Updates (design note 058): a server that updates itself from the project's releases. Off until an
// administrator chooses a channel; it waits until nothing is running; a version that cannot stay up is undone.
import { h, icon, mount, pageHeader, spinner, errorBox, notice, toast, relTime, absTime, pill, confirmDialog } from '../lib/dom.js';
import { get, put, post } from '../lib/api.js';
import { choiceCards } from '../lib/controls.js';

const CHANNELS = [
  { value: 'off', label: 'Off', icon: 'x', note: 'Never changes by itself. Update by hand with forgeline update, or install.sh again.' },
  { value: 'stable', label: 'Stable', icon: 'shield', note: 'Tagged releases only.' },
  { value: 'edge', label: 'Edge', icon: 'refresh', note: 'Every commit of main whose CI passed. The newest, and it changes often.' },
];

export async function updatesPage() {
  const el = h('div', {});
  async function load() {
    let v;
    try { v = await get('/v1/settings/updates'); } catch (e) { return mount(el, pageHeader('Updates', ''), errorBox(e.message)); }
    let channel = v.channel;
    const auto = h('input', { type: 'checkbox', id: 'update-auto', class: 'size-4 rounded', checked: !!v.auto, disabled: !v.supported });
    const save = h('button', { type: 'button', class: 'btn-primary btn-sm', id: 'update-save', onclick: async () => {
      try { await put('/v1/settings/updates', { channel, auto: auto.checked && channel !== 'off' }); toast('Saved.', 'ok'); } catch (e) { toast(e.message, 'error'); }
      load();
    } }, 'Save');
    const check = h('button', { type: 'button', class: 'btn-secondary btn-sm', id: 'update-check', disabled: v.channel === 'off', title: v.channel === 'off' ? 'Choose a channel and save first' : null, onclick: async () => {
      check.disabled = true;
      try { await post('/v1/settings/updates/check'); } catch (e) { toast(e.message, 'error'); }
      load();
    } }, icon('refresh', 'size-3.5'), 'Check now');
    const apply = async (force) => {
      try { await post('/v1/settings/updates/apply', { force }); } catch (e) {
        if (e.status === 409 && !force) {
          if (await confirmDialog({ title: 'Update while something is running?', danger: true, confirmLabel: 'Update and stop them', body: e.message + '. Runs that are working will fail.' })) return apply(true);
          return;
        }
        return toast(e.message, 'error');
      }
      toast('Updated. The server is restarting; this page reloads when it is back.', 'ok');
      const until = Date.now() + 90000;
      const poll = async () => {
        try { const r = await fetch('/healthz', { cache: 'no-store' }); if (r.ok && Date.now() > until - 85000) return location.reload(); } catch { /* still restarting */ }
        if (Date.now() < until) setTimeout(poll, 2000);
      };
      setTimeout(poll, 3000);
    };
    const now = h('button', { type: 'button', class: 'btn-primary btn-sm', id: 'update-now', onclick: () => apply(false) }, icon('download', 'size-3.5'), 'Update to ' + v.latest_version);
    mount(el,
      pageHeader('Updates', 'Let this server update itself from the project\'s releases. The download is checked against the release\'s SHA256SUMS, the old program is kept, and a version that cannot stay up is undone.'),
      h('section', { class: 'card card-pad', id: 'update-card' },
        h('div', { class: 'mb-3 flex flex-wrap items-center gap-2 text-sm' }, 'Running ', h('span', { class: 'font-mono', id: 'update-current' }, v.current),
          v.available ? pill('wait', 'update available') : (v.latest_version && v.channel !== 'off' ? pill('ok', 'up to date') : null)),
        !v.supported ? notice('info', 'This server cannot update itself: ' + v.why + '.') : null,
        v.verifying ? notice('info', 'Checking that ' + v.verifying.to + ' stays up (start ' + v.verifying.attempts + ' of 2). If it does not, the previous program comes back.') : null,
        v.restart_pending ? notice('info', 'Updated to ' + (v.applied && v.applied.to) + '; the server is restarting.') : null,
        h('h2', { class: 'h-section mt-3 mb-2' }, 'Channel'),
        choiceCards({ id: 'update-channel', value: channel, options: CHANNELS, onchange: (c) => { channel = c; } }),
        h('label', { class: 'mt-3 flex items-center gap-2 text-sm' }, auto, 'Update by itself, when nothing is running'),
        h('p', { class: 'hint mt-1' }, 'Off means you press Update now. Updating replaces the program this server runs, so it is off until you choose.'),
        h('div', { class: 'mt-3 flex flex-wrap items-center gap-2' }, save, check, v.available && v.supported ? now : null)),
      h('section', { class: 'card card-pad mt-4', id: 'update-status' },
        h('h2', { class: 'h-section mb-2' }, 'What the last check found'),
        v.channel === 'off' ? h('p', { class: 'muted text-sm' }, 'No channel is chosen, so nothing is checked.')
          : h('ul', { class: 'space-y-1 text-sm' },
            h('li', {}, 'Newest on ', v.channel, ': ', h('span', { class: 'font-mono' }, v.latest_version || 'not checked yet')),
            v.last_check && v.last_check !== '0001-01-01T00:00:00Z' ? h('li', { title: absTime(v.last_check) }, 'Checked ', relTime(v.last_check)) : null,
            v.last_error ? h('li', { class: 'text-rose-700 dark:text-rose-300' }, 'Problem: ' + v.last_error) : null,
            v.busy ? h('li', {}, v.busy + ' run(s) working now: an update by itself waits until they finish.') : h('li', {}, 'Nothing is running.'),
            v.applied ? h('li', {}, 'Last update: ' + v.applied.from + ' to ' + v.applied.to + ', ' + relTime(v.applied.at) + ' (' + v.applied.by + ')') : null,
            v.bad_versions && v.bad_versions.length ? h('li', {}, 'Not tried again, because they could not stay up: ' + v.bad_versions.join(', ')) : null)));
  }
  mount(el, spinner());
  await load();
  return el;
}
