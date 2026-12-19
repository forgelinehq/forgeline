import { h } from './dom.js';

/** The tab strip every agent screen shares: what the agent is, and a place to try it. */
export function agentTabs(id, active) {
  const tab = (key, label, href) => h('a', { href, role: 'tab', 'data-agent-tab': key, 'aria-selected': String(key === active),
    class: '-mb-px border-b-2 px-4 py-2 text-sm font-medium ' + (key === active ? 'border-brand-600 text-brand-700 dark:text-brand-300' : 'border-transparent text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-white') }, label);
  return h('nav', { class: 'mb-6 flex gap-1 border-b border-slate-200 dark:border-slate-800', role: 'tablist', 'aria-label': 'Agent' },
    tab('overview', 'Overview', '#/agents/' + encodeURIComponent(id)), tab('playground', 'Playground', '#/agents/' + encodeURIComponent(id) + '/playground'));
}
