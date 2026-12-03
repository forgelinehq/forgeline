// Presses Connect on the sign-in connectors of a running Forgeline and checks the browser lands on the vendor's own
// login or consent page. It never signs in and never enters a password for a vendor. Each press makes the server read the
// vendor's sign-in metadata and register Forgeline there (a client record at the vendor), then the page is left.
// For a built-in connector (Jenkins) give JENKINS_URL and the name of a secret that holds user:api-token (UAT_JENKINS_SECRET):
// the script connects it and reads its six tools.
//
//   cd scripts/uat && npm ci
//   printf '%s\n' "$PASSWORD" | UAT_URL=http://127.0.0.1:8080 UAT_USER=<admin> node connectors-reach.mjs
//
// The user must be an administrator. Servers it adds are removed again.
import fs from 'node:fs';
import { chromium } from 'playwright-core';

const URL_ = (process.env.UAT_URL || '').replace(/\/$/, '');
const USER = process.env.UAT_USER || '';
if (!URL_ || !USER) { console.error('set UAT_URL and UAT_USER; the password comes on stdin'); process.exit(2); }
const password = fs.readFileSync(0, 'utf8').split('\n')[0];
// Where each connector's sign-in must land. A vendor may send a not-signed-in browser to its login host first.
const LANDS = { atlassian: /(^|\.)atlassian\.com$/, notion: /(^|\.)notion\.(com|so)$/ };

const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 } });
const login = await ctx.request.post(URL_ + '/v1/auth/login', { headers: { 'X-Forgeline-Request': '1' }, data: { username: USER, password } });
if (!login.ok()) { console.error('login failed: ' + login.status()); process.exit(2); }
const api = (method, p, data) => ctx.request.fetch(URL_ + p, { method, headers: { 'X-Forgeline-Request': '1', Origin: URL_ }, data });
const page = await ctx.newPage();
let failed = 0;
const say = (ok, msg) => { console.log((ok ? 'PASS ' : 'FAIL ') + msg); if (!ok) failed++; };

const catalog = (await (await api('GET', '/v1/mcp-catalog')).json()).connectors;
const had = new Set((await (await api('GET', '/v1/mcp-servers')).json()).servers.map((s) => s.id));
for (const c of catalog.filter((x) => x.auth === 'oauth' && x.available && !x.needs_app && !had.has(x.id))) {
  await page.goto(URL_ + '/#/connectors');
  await page.locator(`[data-connect="${c.id}"]`).click();
  await page.waitForURL((u) => !u.href.startsWith(URL_), { timeout: 30000 }).catch(() => {});
  const host = new URL(page.url()).hostname;
  say(!page.url().startsWith(URL_) && (LANDS[c.id] || /./).test(host), `${c.name}: Connect led to ${host}`);
  await api('DELETE', '/v1/mcp-servers/' + c.id);
}
const sec = process.env.UAT_JENKINS_SECRET, jurl = process.env.JENKINS_URL;
if (sec && jurl && !had.has('jenkins')) {
  const add = await api('POST', '/v1/mcp-servers', { id: 'jenkins', name: 'Jenkins', kind: 'builtin', builtin: 'jenkins', url: jurl, auth_secret: sec, allow_private: true });
  say(add.ok(), 'Jenkins: added (' + add.status() + ')');
  const d = await api('POST', '/v1/mcp-servers/jenkins/discover');
  const body = await d.json();
  say(d.ok() && body.tools?.length === 6 && body.tools.every((t) => t.read_only && !t.enabled), `Jenkins: ${body.tools?.length} read-only tools, all off${body.error ? ' (' + body.error + ')' : ''}`);
  await api('DELETE', '/v1/mcp-servers/jenkins');
}
await browser.close();
process.exit(failed ? 1 : 0);
