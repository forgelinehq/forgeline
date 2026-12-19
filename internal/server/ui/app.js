// Forgeline web console. See docs/design/006-console.md.
import { h, icon, mount, toast, spinner, errorBox } from './lib/dom.js';
import { get, post, atLeast, onSignedOut } from './lib/api.js';
import { openSearch, isSearchKey } from './lib/cmdk.js';
import { route, start, stop, currentPath } from './lib/router.js';
import { loginPage, setupPage } from './pages/auth.js';
import { overviewPage } from './pages/overview.js';
import { runPage } from './pages/run.js';
import { pipelinesPage } from './pages/pipelines.js';
import { pipelineEditorPage } from './pages/editor.js';
import { actionsPage } from './pages/actions.js';
import { proposalsPage } from './pages/proposals.js';
import { agentsPage, agentPage, skillPage } from './pages/agents.js';
import { agentBuilderPage } from './pages/agent_builder.js';
import { playgroundPage } from './pages/playground.js';
import { workflowPage, workflowRunPage, workflowsHomePage } from './pages/workflows.js';
import { guardPage } from './pages/guard.js';
import { kubernetesPage } from './pages/kubernetes.js';
import { environmentsPage } from './pages/environments.js';
import { graphEditorPage } from './pages/agent_canvas.js';
import { marketplacePage } from './pages/marketplace.js';
import { infraPage } from './pages/infra.js';
import { githubSettingsPage, claudeSettingsPage } from './pages/integrations.js';
import { integrationsHubPage } from './pages/integrations_hub.js';
import { secretsPage } from './pages/secrets.js';
import { peoplePage } from './pages/people.js';
import { auditPage } from './pages/audit.js';
import { notificationsPage } from './pages/notifications.js';
import { accountPage } from './pages/account.js';
import { memoryPage } from './pages/memory.js';
import { assistantButton, disposeAssistant, CHATS_EVENT } from './lib/assistant.js';
import { chatPage } from './pages/chat.js';
import { myConnectionsPage } from './pages/my_connections.js';
import { activityPage } from './pages/activity.js';
import { chatPath, isChatPath, chatIdOf, recentChats } from './lib/chats.js';
import { renameChat, deleteChat } from './lib/chatactions.js';
import { chatsPage } from './pages/chats.js';
import { isSettingsPath, activeItem, activeGroup, canOpenSettings } from './lib/settingsnav.js';
import { settingsPage } from './pages/settings.js';
import { ssoPage } from './pages/sso.js';
import { approvalRulesPage } from './pages/approval_rules.js';
import { policyPacksPage } from './pages/policy_packs.js';
import { resourceTypesPage } from './pages/resource_types.js';
import { teamPage, teamDetailPage } from './pages/team.js';
import { schedulesPage } from './pages/schedules.js';
import { mcpServersPage, mcpServerPage } from './pages/mcp_servers.js';
import { connectorsPage } from './pages/connectors.js';
import { registriesPage } from './pages/registries.js';
import { pushPage } from './pages/pushes.js';
import { tracesPage } from './pages/traces.js';
import { otelPage } from './pages/otel.js';
import { alarmIntakePage } from './pages/alarm_intake.js';
import { stepCapabilitiesPage } from './pages/step_capabilities.js';
import { assistantPermissionsPage } from './pages/assistant_permissions.js';
import { updatesPage } from './pages/updates.js';
import { evalsPage, suitePage, evalRunPage } from './pages/evals.js';
import { toolsPage, toolPage } from './pages/tools.js';
import { providersPage } from './pages/providers.js';
import { buildRulesPage } from './pages/build_rules.js';
import { watchMapPage } from './pages/watch_map.js';
import { servicesPage, servicePage } from './pages/services.js';
import { aiUsePage } from './pages/ai_use.js';
import { missionsPage, missionPage } from './pages/missions.js';
import { runbooksPage, runbookPage, runbookRunPage } from './pages/runbooks.js';
import { builtPage } from './pages/built.js';
import { setupPage as setupStepsPage } from './pages/setup.js';
import { blueprintsPage, blueprintPage } from './pages/blueprints.js';
import { designHomePage, designPage } from './pages/design.js';
import { spacesFor, activeSpace, tabsFor, tabMatches } from './lib/nav.js';

const root = document.getElementById('root');
export const session = { role: 'viewer', name: '', user: null };
let approvalsTimer = 0; // one poll of the approvals count, kept across sign-ins
let approvalsOnNav = null; // the hashchange listener that refreshes it, so it is added once
let chatsTimer = 0; // one poll of the recent chats, kept across sign-ins
let chatsOnChange = null; // the listener for 'a chat changed', added once
let checkNow = null; // asks the server something now: a session that ended while the tab was away shows the login page at once

// The polls skip a tab nobody is looking at, so coming back to it (another tab, a laptop that slept) asks at once, instead
// of showing a page from a session that has ended until the next poll.
document.addEventListener('visibilitychange', () => { if (!document.hidden && checkNow) checkNow(); });

function setTheme(dark) {
  document.documentElement.classList.toggle('dark', dark);
  try { localStorage.setItem('forgeline-theme', dark ? 'dark' : 'light'); } catch { /* storage blocked */ }
}


// The search box opens on ⌘K, Ctrl+K or /, anywhere in the console once signed in.
document.addEventListener('keydown', (e) => {
  if (session.name && document.querySelector('#search-button') && isSearchKey(e) && !document.querySelector('[role=dialog]')) { e.preventDefault(); openSearch(session.role); }
});

function shell() {
  const outlet = h('main', { id: 'main', tabindex: '-1', class: 'mx-auto w-full max-w-7xl flex-1 px-4 py-6 outline-none sm:px-6 lg:px-8 min-[1800px]:max-w-[96rem] min-[2300px]:max-w-[120rem]' });
  const nav = h('nav', { class: 'flex flex-col gap-0.5 px-3', 'aria-label': 'Main' });
  const gearSlot = h('div', { class: 'mt-auto' });
  // Chat (design note 062): a new chat and the recent ones, above the spaces, for developers and administrators.
  const chatBox = h('div', { class: 'mb-3 px-3', id: 'sidebar-chats' });
  let chatRows = [];
  const renderChats = () => {
    if (!atLeast(session.role, 'developer')) return mount(chatBox);
    const here = currentPath(), cur = isChatPath(here) ? chatIdOf(here) : '';
    mount(chatBox,
      h('a', { href: '#' + chatPath('new'), id: 'new-chat', onclick: () => sidebar.classList.add('hidden'),
        class: 'btn-primary mb-2 w-full justify-center' }, icon('plus', 'size-4'), 'New chat'),
      chatRows.length ? [
        h('div', { class: 'h-section mb-1 px-1' }, 'Chats'),
        h('ul', { class: 'space-y-0.5', 'aria-label': 'Recent chats' }, chatRows.map(c => h('li', { class: 'group relative' },
          h('a', { href: '#' + chatPath(c.id), 'data-chat': c.id, title: c.title, 'aria-current': c.id === cur ? 'page' : null, onclick: () => sidebar.classList.add('hidden'),
            class: 'flex items-center gap-2 rounded-lg py-1.5 pl-2 pr-14 text-sm transition-colors ' + (c.id === cur
              ? 'bg-white font-medium text-brand-700 shadow-sm ring-1 ring-slate-200 dark:bg-brand-500/15 dark:text-brand-200 dark:ring-0'
              : 'text-slate-600 hover:bg-slate-200/60 dark:text-slate-300 dark:hover:bg-slate-800') },
            c.running ? h('span', { class: 'size-2 shrink-0 animate-pulse rounded-full bg-brand-500', title: 'The assistant is working on it' }) : null,
            h('span', { class: 'truncate' }, c.title)),
          h('span', { class: 'absolute right-1 top-1/2 flex -translate-y-1/2 gap-0.5 opacity-0 transition-opacity focus-within:opacity-100 group-hover:opacity-100' },
            h('button', { type: 'button', class: 'rounded p-1 text-slate-500 hover:bg-slate-300/60 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-700', 'data-chat-rename': c.id, 'aria-label': 'Rename chat ' + c.title, title: 'Rename', onclick: () => renameChat(c) }, icon('edit', 'size-3.5')),
            h('button', { type: 'button', class: 'rounded p-1 text-slate-500 hover:bg-rose-100 hover:text-rose-700 dark:text-slate-400 dark:hover:bg-rose-500/20', 'data-chat-delete': c.id, 'aria-label': 'Delete chat ' + c.title, title: 'Delete', onclick: () => deleteChat(c) }, icon('trash', 'size-3.5')))))),
        h('a', { href: '#/chats', id: 'all-chats', onclick: () => sidebar.classList.add('hidden'), class: 'mt-1 flex items-center gap-2 rounded-lg px-2 py-1.5 text-xs font-medium text-slate-500 hover:bg-slate-200/60 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800' }, icon('list', 'size-3.5'), 'View all chats')] : null);
  };
  const loadChats = async () => {
    if (!atLeast(session.role, 'developer')) return;
    const [rows, act] = await Promise.all([get('/v1/assistant/conversations').catch(() => null), get('/v1/assistant/runs/active').catch(() => null)]);
    if (!Array.isArray(rows)) return;
    chatRows = recentChats(rows, ((act && act.runs) || []).map(r => r.conversation), 6);
    renderChats();
  };
  const tabBar = h('div', { id: 'space-tabs' });
  const spaceLink = (s, on) =>
    h('a', {
      href: '#' + s.path, onclick: () => sidebar.classList.add('hidden'), 'data-space': s.id,
      class: 'flex items-center gap-3 rounded-xl px-3 py-2.5 text-[15px] font-medium transition-colors ' + (on
        ? 'bg-white text-brand-700 shadow-sm ring-1 ring-slate-200 dark:bg-brand-500/15 dark:text-brand-200 dark:ring-0'
        : 'text-slate-600 hover:bg-slate-200/60 hover:text-slate-900 dark:text-slate-300 dark:hover:bg-slate-800'),
      'aria-current': on ? 'page' : null,
    }, icon(s.icon, 'size-[18px]'), s.label);
  // The tabs of the space the page belongs to, above the page. Settings has its own menu, so none there.
  const renderTabs = () => {
    const path = currentPath();
    const sp = activeSpace(path);
    const tabs = sp && !isSettingsPath(path) ? tabsFor(sp, session.role) : [];
    if (tabs.length < 2) return mount(tabBar);
    mount(tabBar, h('div', { class: 'border-b border-slate-200 bg-white/60 dark:border-slate-800 dark:bg-slate-900/40' },
      h('nav', { class: 'mx-auto flex w-full max-w-7xl items-center gap-1 overflow-x-auto px-4 sm:px-6 lg:px-8 min-[1800px]:max-w-[96rem]', 'aria-label': sp.label },
        h('span', { class: 'mr-3 hidden font-display text-base font-bold sm:block' }, sp.label),
        tabs.map(t => t.planned
          ? h('span', { class: 'flex items-center gap-1.5 whitespace-nowrap px-3 py-3 text-sm text-slate-400 dark:text-slate-600', title: 'Coming soon' }, t.label, h('span', { class: 'rounded bg-slate-100 px-1 font-mono text-[9px] uppercase tracking-wider dark:bg-slate-800' }, 'soon'))
          : h('a', { href: '#' + t.path, 'data-tab': t.path, 'aria-current': tabMatches(t, path) ? 'page' : null,
              class: 'flex items-center gap-1.5 whitespace-nowrap border-b-2 px-3 py-3 text-sm font-medium transition-colors ' + (tabMatches(t, path)
                ? 'border-brand-600 text-brand-700 dark:border-brand-400 dark:text-brand-200'
                : 'border-transparent text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-white') }, t.icon ? icon(t.icon, 'size-4 opacity-80') : null, t.label,
              t.path === '/proposals' ? approvalsBadge(true) : null)))));
  };
  const renderNav = () => {
    const sp = activeSpace(currentPath());
    mount(nav, spacesFor(session.role).map(s => spaceLink(s, !isSettingsPath(currentPath()) && sp && sp.id === s.id)));
    renderTabs();
    renderChats();
    mount(gearSlot, canOpenSettings(session.role) ? h('a', { href: '#/settings', 'aria-current': isSettingsPath(currentPath()) ? 'page' : null,
      class: 'mx-3 mb-2 flex items-center gap-3 rounded-lg px-3 py-2 text-sm font-medium transition-colors ' + (isSettingsPath(currentPath())
        ? 'bg-brand-50 text-brand-700 dark:bg-brand-500/15 dark:text-brand-200'
        : 'text-slate-600 hover:bg-slate-100 dark:text-slate-300 dark:hover:bg-slate-800') }, icon('gear', 'size-[18px]'), 'Settings') : null);
  };

  const sidebar = h('aside', { class: 'fixed inset-y-0 left-0 z-40 hidden w-64 flex-col overflow-y-auto border-r border-slate-200 bg-slate-100/80 pt-4 backdrop-blur lg:flex dark:border-slate-800 dark:bg-slate-900' },
    h('a', { href: '#/', class: 'mb-5 flex items-center gap-2.5 px-6' },
      h('img', { src: '/ui/favicon.svg', alt: '', class: 'size-8' }), h('span', { class: 'font-display text-xl font-bold tracking-tight' }, 'Forgeline')),
    chatBox, nav, gearSlot,
    h('div', { class: 'border-t border-slate-200 p-4 text-xs text-slate-500 dark:border-slate-800 dark:text-slate-400' }, h('div', { id: 'build-info' }, 'Delivery where AI agents run safely')));

  const dark = () => document.documentElement.classList.contains('dark');
  const themeBtn = h('button', { class: 'btn-ghost btn-sm', type: 'button', 'aria-label': 'Toggle dark mode', onclick: () => { setTheme(!dark()); themeBtn.replaceChildren(icon(dark() ? 'sun' : 'moon')); } }, icon(dark() ? 'sun' : 'moon'));

  const userMenu = h('div', { class: 'relative' });
  const renderUser = () => {
    const open = { v: false };
    const menu = h('div', { class: 'absolute right-0 top-full z-30 mt-2 hidden w-56 rounded-xl border border-slate-200 bg-white p-1.5 shadow-xl dark:border-slate-700 dark:bg-slate-900' },
      h('div', { class: 'px-3 py-2' }, h('div', { class: 'truncate text-sm font-medium' }, session.user?.name || session.name), h('div', { class: 'muted truncate text-xs' }, session.name + ' · ' + session.role)),
      h('hr', { class: 'my-1 border-slate-200 dark:border-slate-800' }),
      atLeast(session.role, 'developer') && h('a', { href: '#/activity', class: 'flex items-center gap-2 rounded-lg px-3 py-2 text-sm hover:bg-slate-100 dark:hover:bg-slate-800', onclick: () => menu.classList.add('hidden') }, icon('audit', 'size-4'), 'My activity'),
      atLeast(session.role, 'developer') && h('a', { href: '#/my-connections', class: 'flex items-center gap-2 rounded-lg px-3 py-2 text-sm hover:bg-slate-100 dark:hover:bg-slate-800', onclick: () => menu.classList.add('hidden') }, icon('plug', 'size-4'), 'My connections'),
      session.user && h('a', { href: '#/account', class: 'flex items-center gap-2 rounded-lg px-3 py-2 text-sm hover:bg-slate-100 dark:hover:bg-slate-800', onclick: () => menu.classList.add('hidden') }, icon('lock'), 'Account & password'),
      h('button', { type: 'button', class: 'flex w-full items-center gap-2 rounded-lg px-3 py-2 text-sm hover:bg-slate-100 dark:hover:bg-slate-800', onclick: signOut }, icon('logout'), 'Sign out'));
    const btn = h('button', { type: 'button', class: 'flex items-center gap-2 rounded-lg px-2 py-1.5 text-sm hover:bg-slate-100 dark:hover:bg-slate-800', 'aria-haspopup': 'menu', onclick: (e) => { e.stopPropagation(); menu.classList.toggle('hidden'); } },
      h('span', { class: 'flex size-7 items-center justify-center rounded-full bg-brand-600 text-xs font-semibold text-white' }, (session.name || '?').slice(0, 1).toUpperCase()),
      h('span', { class: 'hidden max-w-32 truncate sm:block' }, session.name), icon('chevron', 'size-3.5 rotate-90'));
    document.addEventListener('click', () => menu.classList.add('hidden'));
    mount(userMenu, btn, menu);
  };

  // Approvals waiting, in the header on every page (design note 029). Counts what is waiting; whether this
  // person may approve it is the server's decision, shown on the Approvals page.
  let waiting = 0;
  const approvalsBadge = (small) => waiting ? h('span', { class: (small ? 'ml-1.5 ' : '') + 'rounded-full bg-brand-600 px-1.5 text-[11px] font-semibold leading-5 text-white' }, String(waiting)) : null;
  const approvalsButton = h('a', { href: '#/proposals', class: 'btn-ghost btn-sm', id: 'approvals-button', title: 'Changes waiting for approval' });
  const renderApprovals = () => { mount(approvalsButton, icon('check', 'size-4'), h('span', { class: 'hidden sm:inline' }, 'Approvals'), approvalsBadge(false)); approvalsButton.setAttribute('aria-label', 'Approvals, ' + waiting + ' waiting'); };
  const loadApprovals = async () => {
    const dev = atLeast(session.role, 'developer'); // viewers cannot read agent pushes
    const [a, c, ps, rr] = await Promise.all([get('/v1/ai/proposals').catch(() => null), get('/v1/cloud/changes').catch(() => null), dev ? get('/v1/ai/pushes').catch(() => null) : null,
      dev ? get('/v1/runbook-runs').catch(() => null) : null]);
    const n = [...(a?.proposals || []), ...(c?.changes || []), ...(ps?.pushes || []), ...(rr?.runs || [])].filter(x => x.status === 'proposed').length;
    if (n !== waiting) { waiting = n; renderApprovals(); renderTabs(); }
  };
  renderApprovals(); loadApprovals();
  loadChats();
  clearInterval(chatsTimer);
  chatsTimer = setInterval(() => { if (!document.hidden) loadChats(); }, 20000);
  checkNow = atLeast(session.role, 'developer') ? loadChats : loadApprovals; // a viewer has no chats to ask for
  if (chatsOnChange) removeEventListener(CHATS_EVENT, chatsOnChange); // once, however many times someone signs in
  chatsOnChange = loadChats;
  addEventListener(CHATS_EVENT, chatsOnChange);
  clearInterval(approvalsTimer);
  approvalsTimer = setInterval(() => { if (!document.hidden) loadApprovals(); }, 60000);
  if (approvalsOnNav) removeEventListener('hashchange', approvalsOnNav); // once, however many times someone signs in
  approvalsOnNav = loadApprovals;
  addEventListener('hashchange', approvalsOnNav);

  const top = h('header', { class: 'sticky top-0 z-30 flex h-14 items-center gap-3 border-b border-slate-200 bg-white/85 px-4 backdrop-blur lg:pl-72 dark:border-slate-800 dark:bg-slate-900/85' },
    h('button', { class: 'btn-ghost btn-sm lg:hidden', type: 'button', 'aria-label': 'Open menu', onclick: () => { sidebar.classList.toggle('hidden'); sidebar.classList.toggle('flex'); } }, icon('menu', 'size-5')),
    h('div', { class: 'flex flex-1 justify-center px-2' }, h('button', { type: 'button', id: 'search-button', 'aria-label': 'Search (Ctrl+K)', onclick: () => openSearch(session.role),
      class: 'flex w-full max-w-md items-center gap-2 rounded-lg border border-slate-200 bg-white/70 px-3 py-1.5 text-sm text-slate-500 hover:border-slate-300 hover:text-slate-700 dark:border-slate-700 dark:bg-slate-900/60 dark:text-slate-400' },
      icon('search', 'size-4'), h('span', { class: 'hidden flex-1 text-left sm:block' }, 'Search pages, agents, workflows…'),
      h('kbd', { class: 'hidden rounded border border-slate-200 px-1.5 font-mono text-[10px] sm:block dark:border-slate-700' }, /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘K' : 'Ctrl K'))),
    approvalsButton, assistantButton(session.role, session.name), themeBtn, userMenu);

  renderUser(); renderNav();
  addEventListener('hashchange', renderNav);
  mount(root, sidebar, top, h('div', { class: 'flex min-h-[calc(100vh-3.5rem)] flex-col lg:pl-64 lg:pr-[var(--assistant-w,0px)]' }, tabBar, outlet));
  fetch('/healthz').catch(() => {});
  return outlet;
}

async function signOut() {
  stop(); // end this page's polling first, or it would hit the server with a dead session
  try { await post('/v1/auth/logout'); } catch { /* already signed out */ }
  boot();
}

function guard(min, page) {
  return (ctx) => atLeast(session.role, min) ? page(ctx) : forbidden();
}

/** One tab of a Settings page: a sibling in the same group, or a dimmed label when it is planned. */
function settingsTab(i, here) {
  if (i.planned) {
    return h('span', { class: 'flex items-center gap-1.5 whitespace-nowrap px-3 py-2.5 text-sm text-slate-400 dark:text-slate-600', title: i.note }, i.label, h('span', { class: 'rounded bg-slate-100 px-1 font-mono text-[9px] uppercase tracking-wider dark:bg-slate-800' }, 'soon'));
  }
  const on = here && here.path === i.path;
  const cls = on ? 'border-brand-600 text-brand-700 dark:border-brand-400 dark:text-brand-200' : 'border-transparent text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-white';
  return h('a', { href: '#' + i.path, 'aria-current': on ? 'page' : null, 'data-settings-tab': i.path, class: 'flex items-center gap-1.5 whitespace-nowrap border-b-2 px-3 py-2.5 text-sm font-medium transition-colors ' + cls },
    i.icon ? icon(i.icon, 'size-4 opacity-80') : null, i.label);
}

/** Setup pages show where they are (Settings › group › page) and the other pages of their group as tabs: one level of navigation, not a second menu (design note 062). */
function inSettings(page) {
  return async (ctx) => {
    const el = await page(ctx);
    if (!(el instanceof Node)) return el;
    const here = activeItem(currentPath());
    const group = activeGroup(currentPath(), session.role);
    const crumbs = h('nav', { 'aria-label': 'Breadcrumb', class: 'muted mb-2 flex flex-wrap items-center gap-1.5 text-sm' },
      h('a', { href: '#/settings', class: 'flex items-center gap-1.5 hover:underline' }, icon('gear', 'size-4'), 'Settings'),
      group ? [h('span', { 'aria-hidden': 'true' }, '›'), h('span', {}, group.title)] : null,
      here ? [h('span', { 'aria-hidden': 'true' }, '›'), h('span', { class: 'font-medium text-slate-900 dark:text-white' }, here.label)] : null);
    const tabs = group && group.items.length > 1
      ? h('nav', { 'aria-label': group.title, class: 'mb-6 flex gap-1 overflow-x-auto border-b border-slate-200 dark:border-slate-800' }, group.items.map(i => settingsTab(i, here)))
      : h('div', { class: 'mb-4' });
    const wrap = h('div', { class: 'min-w-0' }, crumbs, tabs, el);
    wrap.cleanup = el.cleanup;
    return wrap;
  };
}

function forbidden() {
  return h('div', { class: 'card card-pad mx-auto mt-10 max-w-md text-center' }, icon('lock', 'mx-auto size-8 text-slate-400'),
    h('h1', { class: 'mt-3 text-lg font-semibold' }, 'You do not have access to this page'),
    h('p', { class: 'muted mt-1 text-sm' }, 'Your role is ' + session.role + '. Ask an administrator if you need more.'),
    h('a', { href: '#/', class: 'btn-secondary mt-4' }, 'Back to the overview'));
}

function notFound(err) {
  return h('div', { class: 'card card-pad mx-auto mt-10 max-w-md text-center' }, icon('alert', 'mx-auto size-8 text-slate-400'),
    h('h1', { class: 'mt-3 text-lg font-semibold' }, err ? 'Something went wrong' : 'Page not found'),
    err && h('div', { class: 'mt-3 text-left' }, errorBox(err.message || String(err))),
    h('a', { href: '#/', class: 'btn-secondary mt-4' }, 'Back to the overview'));
}

let routesRegistered = false;
let signedOutHandled = false;

async function boot() {
  stop();
  // Signed out (or about to find out): nothing of the last session keeps polling the server.
  disposeAssistant(); // the panel is outside the page: the login page must not sit under it
  clearInterval(chatsTimer);
  chatsTimer = 0;
  checkNow = null;
  clearInterval(approvalsTimer);
  approvalsTimer = 0;
  if (approvalsOnNav) removeEventListener('hashchange', approvalsOnNav);
  approvalsOnNav = null;
  mount(root, spinner());
  let state;
  try { state = await get('/v1/auth/state'); } catch (e) {
    mount(root, h('div', { class: 'mx-auto mt-24 max-w-md p-4' }, errorBox(e.message))); return;
  }
  if (state.setup_needed) { setupPage(root, boot); return; }
  if (!state.authenticated) { loginPage(root, boot, state.sso); return; }
  session.role = state.role; session.name = state.actor; session.user = state.user;
  signedOutHandled = false;

  const outlet = shell();
  if (!routesRegistered) {
    routesRegistered = true;
    route('/', guard('viewer', overviewPage));
    route('/pipelines', guard('viewer', pipelinesPage));
    route('/pipelines/new', guard('developer', (c) => pipelineEditorPage({ ...c, params: { id: null } })));
    route('/pipelines/:id', guard('viewer', pipelineEditorPage));
    route('/runs/:id', guard('viewer', runPage));
    route('/actions', guard('developer', actionsPage));
    route('/environments', guard('developer', environmentsPage));
    route('/design', guard('developer', designHomePage));
    route('/design/:id', guard('developer', designPage));
    route('/blueprints', guard('developer', blueprintsPage));
    route('/blueprints/:id', guard('developer', blueprintPage));
    route('/library', guard('developer', marketplacePage));
    route('/marketplace', guard('developer', marketplacePage)); // the library's old name; links may still use it
    route('/kubernetes', guard('viewer', kubernetesPage));
    route('/kubernetes/:id', guard('viewer', kubernetesPage));
    route('/guard', guard('viewer', guardPage));
    route('/team', guard('developer', teamPage));
    route('/teams/:id', guard('developer', teamDetailPage));
    route('/agents', guard('developer', agentsPage));
    route('/agents/:id/build', guard('developer', agentBuilderPage));
    route('/agents/:id/playground', guard('developer', playgroundPage));
    route('/playground', guard('developer', playgroundPage));
    route('/agents/:id', guard('developer', agentPage));
    route('/skills/:id', guard('developer', skillPage));
    route('/workflows', guard('developer', workflowsHomePage));
    route('/workflows/:id/canvas', guard('developer', graphEditorPage));
    route('/workflows/:id', guard('developer', workflowPage));
    route('/workflow-runs/:id', guard('developer', workflowRunPage));
    route('/my-connections', guard('developer', myConnectionsPage));
    route('/activity', guard('developer', activityPage));
    route('/chats', guard('developer', chatsPage));
    route('/chat', guard('developer', chatPage));
    route('/chat/:id', guard('developer', chatPage));
    route('/proposals', guard('viewer', proposalsPage));
    route('/proposals/:id', guard('viewer', proposalsPage));
    route('/pushes/:id', guard('developer', pushPage));
    route('/traces', guard('developer', tracesPage));
    route('/traces/:id', guard('developer', tracesPage));
    route('/tools', guard('developer', toolsPage));
    route('/tools/:id', guard('developer', toolPage));
    route('/evals', guard('developer', evalsPage));
    route('/evals/:id', guard('developer', suitePage));
    route('/eval-runs/:id', guard('developer', evalRunPage));
    route('/map', guard('viewer', watchMapPage));
    route('/services', guard('viewer', servicesPage));
    route('/services/:id', guard('viewer', servicePage));
    route('/ai-use', guard('developer', aiUsePage));
    route('/missions', guard('developer', missionsPage));
    route('/runbooks', guard('developer', runbooksPage));
    route('/runbooks/:id', guard('developer', runbookPage));
    route('/runbook-runs/:id', guard('developer', runbookRunPage));
    route('/schedules', guard('developer', schedulesPage));
    route('/built', guard('developer', builtPage));
    route('/setup', guard('developer', setupStepsPage));
    route('/missions/:id', guard('developer', missionPage));
    route('/infrastructure', guard('viewer', infraPage));
    route('/settings', guard('developer', settingsPage));
    route('/integrations', guard('developer', inSettings(integrationsHubPage)));
    route('/connectors', guard('admin', inSettings(connectorsPage)));
    route('/mcp-servers', guard('admin', inSettings(mcpServersPage)));
    route('/mcp-servers/:id', guard('admin', inSettings(mcpServerPage)));
    route('/registries', guard('admin', inSettings(registriesPage)));
    route('/opentelemetry', guard('admin', inSettings(otelPage)));
    route('/alarm-intake', guard('admin', inSettings(alarmIntakePage)));
    route('/step-capabilities', guard('admin', inSettings(stepCapabilitiesPage)));
    route('/assistant-permissions', guard('developer', inSettings(assistantPermissionsPage)));
    route('/updates', guard('admin', inSettings(updatesPage)));
    route('/providers', guard('developer', inSettings(providersPage)));
    route('/image-builds', guard('admin', inSettings(buildRulesPage)));
    route('/integrations/github/settings', guard('developer', inSettings(githubSettingsPage)));
    route('/integrations/claude/settings', guard('developer', inSettings(claudeSettingsPage)));
    route('/integrations/:id', guard('developer', inSettings(integrationsHubPage))); // opens that integration's popup over the hub
    route('/secrets', guard('developer', inSettings(secretsPage)));
    route('/memory', guard('developer', inSettings(memoryPage)));
    route('/people', guard('admin', inSettings(peoplePage)));
    route('/sso', guard('admin', inSettings(ssoPage)));
    route('/approval-rules', guard('developer', approvalRulesPage));
    route('/resource-types', guard('developer', resourceTypesPage));
    route('/policy-packs', guard('developer', policyPacksPage));
    route('/notifications', guard('admin', notificationsPage));
    route('/audit', guard('admin', auditPage));
    route('/account', guard('viewer', accountPage));
  }
  start(outlet, notFound);
}

onSignedOut(() => {
  if (signedOutHandled) return;
  signedOutHandled = true;
  toast('Your session ended. Please sign in again.', 'error');
  boot();
});

boot();
