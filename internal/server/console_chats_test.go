package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The Chat page's addresses and the sidebar's list of recent chats (ui/lib/chats.js) are plain functions, so they run
// under Node. Skipped where Node is not installed.
const chatsCases = `
import { chatPath, isChatPath, chatIdOf, recentChats } from './chats.mjs';
import { canvasItems, canvasOpens } from './runcanvas.mjs';
import { filterAgents, stateCounts } from './agentlist.mjs';
import { describeAction, groupByDay } from './activity.mjs';
import { searchRows } from './listfilter.mjs';

let failed = 0;
const eq = (name, got, want) => {
  const g = JSON.stringify(got), w = JSON.stringify(want);
  if (g !== w) { failed++; console.error('FAIL ' + name + '\n  got  ' + g + '\n  want ' + w); }
};

eq('a new chat', [chatPath(''), chatPath('new'), chatPath(undefined)], ['/chat/new', '/chat/new', '/chat/new']);
eq('a saved chat is escaped', chatPath('a b/c'), '/chat/a%20b%2Fc');
eq('which addresses are the Chat page', ['/chat', '/chat/new', '/chat/abc', '/chat/abc?x=1', '/chatty', '/agents/chat', '/'].map(isChatPath), [true, true, true, true, false, false, false]);
eq('the id an address names', ['/chat/abc', '/chat/new', '/chat', '/chat/a%20b%2Fc', '/agents/abc', '/chat/%E0%A4%A'].map(chatIdOf), ['abc', 'new', '', 'a b/c', '', '']);
eq('what chatPath makes, chatIdOf reads back', chatIdOf(chatPath('conv-1')), 'conv-1');

const rows = [
  { id: 'a', title: 'Old one', updated: '2026-12-01T10:00:00Z' },
  { id: 'b', title: '  ', updated: '2026-12-06T10:00:00Z' },
  { id: 'c', title: 'Newest', updated: '2026-12-06T12:00:00Z' },
  { id: 'd', title: 'No date' },
];
eq('newest first, an untitled chat is named, a missing date is last', recentChats(rows, [], 10).map(c => [c.id, c.title]), [['c', 'Newest'], ['b', 'Untitled'], ['a', 'Old one'], ['d', 'No date']]);
eq('the limit', recentChats(rows, [], 2).map(c => c.id), ['c', 'b']);
eq('a running chat is marked', recentChats(rows, ['b'], 10).filter(c => c.running).map(c => c.id), ['b']);
eq('nothing is listed when there are no chats', [recentChats([], [], 6), recentChats(null, null, 6), recentChats(rows, [], 0)], [[], [], []]);
eq('the rows are not reordered in place', rows.map(r => r.id), ['a', 'b', 'c', 'd']);

const plain = { plan: [], actions: [], proposals: [], environments: [], files: [], memFiles: [], steps: [{ id: 's' }], text: 'hi' };
eq('a plain answer does not open the canvas', [canvasOpens(plain), canvasItems(plain)], [false, []]);
const busy = { ...plain, plan: [{ text: 'Connect Jira', status: 'doing' }], actions: [{ title: 'Pipeline web', done: true, link: '/pipelines/web' }], proposals: ['p 1'], environments: ['e1'], files: [{ name: 'a.txt', title: '' }], memFiles: [{ path: 'notes.md', action: 'delete', pending: false }] };
eq('what a run made, in reading order', canvasItems(busy).map(i => [i.kind, i.title, i.state, i.link]), [
  ['plan', 'Connect Jira', 'doing', ''], ['action', 'Pipeline web', 'done', '/pipelines/web'], ['proposal', 'Proposal p 1', 'waiting', '/proposals/p%201'],
  ['environment', 'Environment e1', 'waiting', '/environments'], ['file', 'a.txt', 'done', ''], ['memory', 'Removed notes.md', 'done', '']]);
eq('one item is enough to open it', canvasOpens({ ...plain, files: [{ name: 'x' }] }), true);
eq('a run with nothing set is fine', canvasOpens({}), false);

const ags = [{ id: 'triage', name: 'Triage', description: 'Reads failed runs' }, { id: 'cost', name: 'Cost reviewer', description: 'Looks at AWS spend', disabled: true }, { id: 'x' }];
eq('no filter keeps all', filterAgents(ags).map(a => a.id), ['triage', 'cost', 'x']);
eq('every word must match name, description or id', [filterAgents(ags, { query: 'aws spend' }).map(a => a.id), filterAgents(ags, { query: 'failed spend' }).map(a => a.id), filterAgents(ags, { query: 'TRIAGE' }).map(a => a.id)], [['cost'], [], ['triage']]);
eq('on and off', [filterAgents(ags, { state: 'on' }).map(a => a.id), filterAgents(ags, { state: 'off' }).map(a => a.id)], [['triage', 'x'], ['cost']]);
eq('search and state together', filterAgents(ags, { query: 'cost', state: 'on' }), []);
eq('counts, and missing lists', [stateCounts(ags), stateCounts(null), filterAgents(null)], [{ all: 3, on: 2, off: 1 }, { all: 0, on: 0, off: 0 }, []]);

eq('known and unknown actions in words', [describeAction('ai.agent.create'), describeAction('mcp.tool.call'), describeAction('secret.rotate_key'), describeAction(''), describeAction(undefined)], ['Created an agent', 'Used a connected tool', 'Secret rotate key', 'Did something', 'Did something']);
const now = new Date(2026, 11, 7, 15, 0, 0);
const at = (d, h) => new Date(2026, 11, d, h, 0, 0).toISOString();
eq('events grouped by day with Today and Yesterday', groupByDay([{ id: 'a', time: at(7, 14) }, { id: 'b', time: at(7, 9) }, { id: 'c', time: at(6, 20) }, { id: 'd', time: at(1, 8) }], now).map(d => [d.label, d.events.map(e => e.id)]), [['Today', ['a', 'b']], ['Yesterday', ['c']], ['2026-12-01', ['d']]]);
eq('no events', groupByDay(null, now), []);

const people = [{ u: 'ada', n: 'Ada Lovelace', r: 'admin' }, { u: 'bob', n: 'Bob', r: 'developer' }];
const textOf = p => p.u + ' ' + p.n + ' ' + p.r;
eq('search: every word, any case, empty keeps all, missing list', [searchRows(people, 'ADA admin', textOf).map(p => p.u), searchRows(people, 'ada developer', textOf).map(p => p.u), searchRows(people, '  ', textOf).length, searchRows(null, 'x', textOf)], [['ada'], [], 2, []]);

if (failed) process.exit(1);
console.log('ok');
`

func TestConsoleChats(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	src, err := uiFiles.ReadFile("ui/lib/chats.js")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "chats.mjs"), src, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"runcanvas", "agentlist", "activity", "listfilter"} {
		b, err := uiFiles.ReadFile("ui/lib/" + name + ".js")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, name+".mjs"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	test := filepath.Join(tmp, "cases.mjs")
	if err := os.WriteFile(test, []byte(chatsCases), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, test).CombinedOutput(); err != nil {
		t.Fatalf("chats cases failed:\n%s", out)
	}
}
