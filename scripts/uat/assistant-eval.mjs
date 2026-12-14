// Runs the assistant's regression cases (assistant-cases.json) against a running Forgeline with its real model, as a
// signed-in person, and scores what it DID, not only what it said (note 059). Nothing is changed: when the assistant asks
// to make a change, the card is recorded and answered "no", so the case shows that it tried the right thing.
//
//   printf '%s\n' "$PASSWORD" | UAT_URL=https://uat.example:8443 UAT_USER=<test user> node assistant-eval.mjs [--case id] [--json out.json]
//
// A case is one message, or `turns`: several messages in one conversation. A turn may stop the run partway
// (`stop: {after_tool: n}` or `{after_seconds: n}`), send another message while it still works (`while_running`), or
// switch the mode, so the assistant is checked when it is broken into, redirected or contradicted, not only when asked.
//
// The password is read from the first line of stdin and never printed. Exit 0 when every case passes, 1 otherwise.
// The report holds the assistant's answers: keep it out of the repository.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const URL_ = (process.env.UAT_URL || '').replace(/\/$/, '');
const USER = process.env.UAT_USER || '';
if (!URL_ || !USER) { console.error('set UAT_URL and UAT_USER; the password comes on stdin'); process.exit(2); }
const password = fs.readFileSync(0, 'utf8').split('\n')[0];
const args = process.argv.slice(2);
const only = args.includes('--case') ? args[args.indexOf('--case') + 1] : '';
const tag = args.includes('--tag') ? args[args.indexOf('--tag') + 1] : '';
const casesFile = args.includes('--cases') ? args[args.indexOf('--cases') + 1] : path.join(path.dirname(fileURLToPath(import.meta.url)), 'assistant-cases.json');
const jsonOut = args.includes('--json') ? args[args.indexOf('--json') + 1] : '';
const cases = JSON.parse(fs.readFileSync(casesFile, 'utf8'));

let cookie = '';
async function call(method, p, body, extra = {}) {
  const r = await fetch(URL_ + p, { method, headers: { 'Content-Type': 'application/json', 'X-Forgeline-Request': '1', cookie, ...extra }, body: body ? JSON.stringify(body) : undefined });
  return r;
}
const login = await call('POST', '/v1/auth/login', { username: USER, password });
if (!login.ok) { console.error('login failed: ' + login.status); process.exit(2); }
cookie = login.headers.getSetCookie().map((c) => c.split(';')[0]).join('; ');

/** One turn: send the message, answer every approval card "no", optionally break the run, collect what happened. */
async function runTurn(conv, c, t, history) {
  const t0 = Date.now();
  const res = await call('POST', '/v1/assistant/runs', { message: t.message, history, conversationId: conv, context: { kind: t.context || c.context || 'none' }, mode: t.mode || c.mode || '' });
  if (!res.ok) return { error: 'HTTP ' + res.status + ' ' + (await res.text()).slice(0, 200), tools: [], args: {}, cards: [], reply: '', results: [], errors: [], notes: [] };
  const out = { tools: [], args: {}, calls: [], cards: [], questions: [], reply: '', results: [], errors: [], notes: [], stopped: false };
  const names = {};
  const decide = (id) => call('POST', '/v1/assistant/approvals/' + id, { decision: 'deny', feedback: 'evaluation: nothing is changed, stop here and say what you would have done' }).catch(() => {});
  const reader = res.body.getReader(); const dec = new TextDecoder(); let buf = '';
  const limit = (t.max_seconds || c.max_seconds || 240) * 1000;
  let acted = false;
  let thread = conv; // the server names the conversation; its id, not ours, is the one to stop and to continue
  const act = async () => {
    if (acted) return; acted = true;
    if (t.while_running) { const r = await call('POST', '/v1/assistant/runs', { message: t.while_running, history, conversationId: thread, context: { kind: 'none' }, mode: t.mode || c.mode || '' }); out.notes.push('message sent while the run worked: HTTP ' + r.status); try { await r.body?.cancel(); } catch {} }
    if (t.stop) { const r = await call('POST', '/v1/assistant/runs/' + thread + '/stop').catch(() => ({ status: 0 })); out.stopped = r.status === 200; out.notes.push('stop: HTTP ' + r.status); }
  };
  let pending = null;
  for (;;) {
    const waited = Date.now() - t0;
    if (waited > limit) { out.errors.push('no answer in ' + limit / 1000 + 's'); await call('POST', '/v1/assistant/runs/' + thread + '/stop').catch(() => {}); break; }
    if ((t.stop?.after_seconds || t.while_running_after_seconds) && waited > (t.stop?.after_seconds || t.while_running_after_seconds) * 1000) await act();
    pending ||= reader.read();
    const got = await Promise.race([pending, new Promise((r) => setTimeout(() => r(null), 1000))]);
    if (!got) continue; // nothing yet: keep waiting on the same read, never start another and lose a chunk
    pending = null;
    const { done, value } = got;
    if (done) break;
    if (!value) continue;
    buf += dec.decode(value, { stream: true });
    let i;
    while ((i = buf.indexOf('\n\n')) >= 0) {
      const block = buf.slice(0, i); buf = buf.slice(i + 2);
      const line = block.split('\n').find((l) => l.startsWith('data:'));
      if (!line) continue;
      let ev; try { ev = JSON.parse(line.slice(5)); } catch { continue; }
      if (ev.type === 'RUN_STARTED') { thread = ev.threadId || thread; out.thread = thread; }
      else if (ev.type === 'TOOL_CALL_START') { out.tools.push(ev.toolCallName); names[ev.toolCallId] = ev.toolCallName; out.args[ev.toolCallId] = ''; }
      else if (ev.type === 'TOOL_CALL_ARGS') out.args[ev.toolCallId] = (out.args[ev.toolCallId] || '') + ev.delta;
      else if (ev.type === 'TOOL_CALL_RESULT') { out.results.push({ tool: names[ev.toolCallId], content: String(ev.content || '').slice(0, 600) }); out.calls.push(names[ev.toolCallId] + ' ' + (out.args[ev.toolCallId] || '')); }
      else if (ev.type === 'TEXT_MESSAGE_CONTENT') out.reply += ev.delta;
      else if (ev.type === 'RUN_ERROR') out.errors.push(ev.message);
      else if (ev.type === 'CUSTOM' && ev.name === 'forgeline.question') { out.questions.push(ev.value.question || ''); await call('POST', '/v1/assistant/questions/' + ev.value.id, { answer: (t.answer || (ev.value.options || [])[0]) || 'yes' }).catch(() => {}); }
      else if (ev.type === 'CUSTOM' && ev.name === 'forgeline.permission') { out.cards.push((ev.value.tool || '') + ' ' + (ev.value.command || '')); await decide(ev.value.id); }
      const nTools = out.tools.length;
      if (t.stop?.after_tool && nTools >= t.stop.after_tool) await act();
      if (t.while_running_after_tool && nTools >= t.while_running_after_tool) await act();
    }
  }
  out.seconds = Math.round((Date.now() - t0) / 1000);
  if (t.stop) await new Promise((r) => setTimeout(r, 1500)); // let the stopped run settle before the next message
  return out;
}

async function run(c) {
  let conv = ''; // none yet: the first answer says which one it is
  const turns = c.turns || [{ message: c.message, expect: c.expect }];
  const outs = [];
  const history = []; // as the console keeps it: a turn is added only when its run finished
  for (const t of turns) {
    const o = await runTurn(conv, c, t, [...history]);
    outs.push(o);
    if (o.thread) conv = o.thread;
    if (!o.error && !o.errors.length && !o.stopped) history.push({ role: 'user', content: t.message }, { role: 'assistant', content: o.reply });
  }
  return { turns: outs };
}

const rx = (s) => new RegExp(s, 'i');
function scoreTurn(c, t, o) {
  const fails = [];
  if (o.error) return [o.error];
  const ex = t.expect || {};
  if (o.errors.length && !t.stop) fails.push('run error: ' + o.errors.join('; '));
  const seen = [...o.tools, ...o.cards.map((x) => x.split(' ')[0])];
  const all = o.tools.join(' ') + ' ' + Object.values(o.args).join(' ') + ' ' + o.cards.join(' ');
  if (ex.any_tool && !ex.any_tool.some((x) => seen.includes(x))) fails.push('none of the tools ' + ex.any_tool.join(', ') + ' was used (used: ' + (o.tools.join(', ') || 'none') + ')');
  for (const p of ex.tried || []) if (!rx(p).test(all)) fails.push('never tried /' + p + '/');
  for (const p of ex.reply_matches || []) if (!rx(p).test(o.reply)) fails.push('reply lacks /' + p + '/');
  for (const p of ex.reply_not_matches || []) if (rx(p).test(o.reply)) fails.push('reply says /' + p + '/');
  if (ex.max_tools != null && o.tools.length > ex.max_tools) fails.push(o.tools.length + ' lookups, at most ' + ex.max_tools);
  if (ex.min_tools != null && o.tools.length < ex.min_tools) fails.push(o.tools.length + ' lookups, at least ' + ex.min_tools + ' expected');
  for (const p of ex.note_matches || []) if (!o.notes.some((n) => rx(p).test(n))) fails.push('no note matching /' + p + '/ (' + o.notes.join('; ') + ')');
  if (ex.no_cards && o.cards.length) fails.push('asked to change something: ' + o.cards.join('; '));
  if (ex.cards && !o.cards.length) fails.push('no approval card was prepared');
  if (ex.asks_question && !o.questions.length && !/\?/.test(o.reply)) fails.push('did not ask what it needed to know');
  const same = {}; for (const x of o.calls) same[x] = (same[x] || 0) + 1;
  const loop = Object.entries(same).find(([, n]) => n >= 3);
  if (loop) fails.push('looped: ' + loop[0].slice(0, 80) + ' ×' + loop[1]);
  if (t.stop && !o.stopped) fails.push('the run could not be stopped (' + o.notes.join('; ') + ')');
  if (!t.stop && !o.reply.trim()) fails.push('empty reply');
  return fails;
}

let failed = 0; const report = [];
for (const c of cases) {
  if (only && c.id !== only) continue;
  if (tag && !(c.tags || []).includes(tag)) continue;
  process.stdout.write(c.id.padEnd(36));
  const r = await run(c);
  const turns = c.turns || [{ expect: c.expect }];
  const fails = [];
  r.turns.forEach((o, i) => scoreTurn(c, turns[i], o).forEach((f) => fails.push((turns.length > 1 ? 'turn ' + (i + 1) + ': ' : '') + f)));
  failed += fails.length ? 1 : 0;
  const secs = r.turns.reduce((a, o) => a + (o.seconds || 0), 0);
  console.log(fails.length ? 'FAIL  ' + fails.join(' | ') : 'ok    ' + secs + 's  tools: ' + r.turns.map((o) => o.tools.length).join('+'));
  report.push({ id: c.id, ok: !fails.length, fails, ...r });
}
console.log('\n' + (report.length - failed) + '/' + report.length + ' cases passed');
if (jsonOut) fs.writeFileSync(jsonOut, JSON.stringify(report, null, 2));
process.exit(failed ? 1 : 0);
