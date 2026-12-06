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
	test := filepath.Join(tmp, "cases.mjs")
	if err := os.WriteFile(test, []byte(chatsCases), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, test).CombinedOutput(); err != nil {
		t.Fatalf("chats cases failed:\n%s", out)
	}
}
