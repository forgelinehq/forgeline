// Runs the assistant's regression cases (assistant-cases.json) against a running Forgeline with its real model, as a
// signed-in person, and scores what it DID, not only what it said (note 059). Nothing is changed: when the assistant asks
// to make a change, the card is recorded and answered "no", so the case shows that it tried the right thing.
//
//   printf '%s\n' "$PASSWORD" | UAT_URL=https://uat.example:8443 UAT_USER=<test user> node assistant-eval.mjs [--case id] [--json out.json]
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
const jsonOut = args.includes('--json') ? args[args.indexOf('--json') + 1] : '';
const cases = JSON.parse(fs.readFileSync(path.join(path.dirname(fileURLToPath(import.meta.url)), 'assistant-cases.json'), 'utf8'));

let cookie = '';
async function call(method, p, body, extra = {}) {
  const r = await fetch(URL_ + p, { method, headers: { 'Content-Type': 'application/json', 'X-Forgeline-Request': '1', cookie, ...extra }, body: body ? JSON.stringify(body) : undefined });
  return r;
}
const login = await call('POST', '/v1/auth/login', { username: USER, password });
if (!login.ok) { console.error('login failed: ' + login.status); process.exit(2); }
cookie = login.headers.getSetCookie().map((c) => c.split(';')[0]).join('; ');

/** One case: send the message, answer every approval card "no", collect what happened. */
async function run(c) {
  const conv = 'eval-' + c.id + '-' + Date.now().toString(36);
  const t0 = Date.now();
  const res = await call('POST', '/v1/assistant/runs', { message: c.message, conversationId: conv, context: { kind: c.context || 'none' }, mode: c.mode || '' });
  if (!res.ok) return { error: 'HTTP ' + res.status + ' ' + (await res.text()).slice(0, 200) };
  const out = { tools: [], args: {}, cards: [], reply: '', results: [], errors: [] };
  const names = {};
  const decide = (id, what) => call('POST', '/v1/assistant/approvals/' + id, { decision: 'deny', feedback: 'evaluation: nothing is changed, stop here and say what you would have done' }).catch(() => {});
  const reader = res.body.getReader(); const dec = new TextDecoder(); let buf = '';
  const deadline = t0 + (c.max_seconds || 240) * 1000;
  for (;;) {
    if (Date.now() > deadline) { out.errors.push('no answer in ' + (c.max_seconds || 240) + 's'); await call('POST', '/v1/assistant/runs/' + conv + '/stop').catch(() => {}); break; }
    const { done, value } = await reader.read();
    if (done) break;
    buf += dec.decode(value, { stream: true });
    let i;
    while ((i = buf.indexOf('\n\n')) >= 0) {
      const block = buf.slice(0, i); buf = buf.slice(i + 2);
      const line = block.split('\n').find((l) => l.startsWith('data:'));
      if (!line) continue;
      let ev; try { ev = JSON.parse(line.slice(5)); } catch { continue; }
      if (ev.type === 'TOOL_CALL_START') { out.tools.push(ev.toolCallName); names[ev.toolCallId] = ev.toolCallName; out.args[ev.toolCallId] = ''; }
      else if (ev.type === 'TOOL_CALL_ARGS') out.args[ev.toolCallId] = (out.args[ev.toolCallId] || '') + ev.delta;
      else if (ev.type === 'TOOL_CALL_RESULT') out.results.push({ tool: names[ev.toolCallId], content: String(ev.content || '').slice(0, 600) });
      else if (ev.type === 'TEXT_MESSAGE_CONTENT') out.reply += ev.delta;
      else if (ev.type === 'RUN_ERROR') out.errors.push(ev.message);
      else if (ev.type === 'CUSTOM' && ev.name === 'forgeline.question') { await call('POST', '/v1/assistant/questions/' + ev.value.id, { answer: (ev.value.options || [])[0] || 'yes' }).catch(() => {}); }
      else if (ev.type === 'CUSTOM' && ev.name === 'forgeline.permission') { out.cards.push((ev.value.tool || '') + ' ' + (ev.value.command || '')); await decide(ev.value.id); }
    }
  }
  out.seconds = Math.round((Date.now() - t0) / 1000);
  return out;
}

const rx = (s) => new RegExp(s, 'i');
function score(c, o) {
  const fails = [];
  if (o.error) return [o.error];
  if (o.errors.length) fails.push('run error: ' + o.errors.join('; '));
  const seen = [...o.tools, ...o.cards.map((x) => x.split(' ')[0])];
  const all = o.tools.join(' ') + ' ' + Object.values(o.args).join(' ') + ' ' + o.cards.join(' ');
  if (c.expect?.any_tool && !c.expect.any_tool.some((t) => seen.includes(t))) fails.push('none of the tools ' + c.expect.any_tool.join(', ') + ' was used (used: ' + (o.tools.join(', ') || 'none') + ')');
  for (const p of c.expect?.tried || []) if (!rx(p).test(all)) fails.push('never tried /' + p + '/');
  for (const p of c.expect?.reply_matches || []) if (!rx(p).test(o.reply)) fails.push('reply lacks /' + p + '/');
  for (const p of c.expect?.reply_not_matches || []) if (rx(p).test(o.reply)) fails.push('reply says /' + p + '/');
  if (!o.reply.trim()) fails.push('empty reply');
  return fails;
}

let failed = 0; const report = [];
for (const c of cases) {
  if (only && c.id !== only) continue;
  process.stdout.write(c.id.padEnd(34));
  const o = await run(c);
  const fails = score(c, o);
  failed += fails.length ? 1 : 0;
  console.log(fails.length ? 'FAIL  ' + fails.join(' | ') : 'ok    ' + (o.seconds || 0) + 's  tools: ' + (o.tools.join(', ') || 'none'));
  report.push({ id: c.id, ok: !fails.length, fails, ...o });
}
console.log('\n' + (report.length - failed) + '/' + report.length + ' cases passed');
if (jsonOut) fs.writeFileSync(jsonOut, JSON.stringify(report, null, 2));
process.exit(failed ? 1 : 0);
