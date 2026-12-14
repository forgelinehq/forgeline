package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Which conversation a tab works in (the console's chatsession.js), run under Node. Skipped where Node is not installed.
const chatSessionCases = `
import { pickResume, pageIsStillIn } from './chatsession.mjs';
let failed = 0;
const eq = (name, got, want) => { const g = JSON.stringify(got), w = JSON.stringify(want); if (g !== w) { failed++; console.error('FAIL ' + name + '\n  got  ' + g + '\n  want ' + w); } };

// A reload goes back to this tab's own conversation, and rejoins its run.
eq('reload, own run working', pickResume({ own: 'a', last: 'b', active: [{ conversation: 'a' }, { conversation: 'b' }] }), { open: 'a', join: 'a' });
eq('reload, own run finished', pickResume({ own: 'a', last: 'b', active: [{ conversation: 'b' }] }), { open: 'a', join: '' });
// A new tab never takes over what another tab is working on: it starts a new chat.
eq('new tab, last one busy elsewhere', pickResume({ own: '', last: 'b', active: [{ conversation: 'b' }] }), { open: '', join: '' });
eq('new tab, someone else busy', pickResume({ own: '', last: '', active: [{ conversation: 'z' }] }), { open: '', join: '' });
eq('new tab, last one idle', pickResume({ own: '', last: 'b', active: [] }), { open: 'b', join: '' });
eq('nothing at all', pickResume({}), { open: '', join: '' });
// An answer that arrives after the page moved to another chat does not change the page.
eq('still in the chat', pageIsStillIn('a', 'a'), true);
eq('switched to another chat', pageIsStillIn('b', 'a'), false);
eq('a new chat just named', pageIsStillIn('', ''), true);
if (failed) process.exit(1);
console.log('ok');
`

func TestChatSession(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	tmp := t.TempDir()
	b, err := os.ReadFile(filepath.Join("ui", "lib", "chatsession.js"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "chatsession.mjs"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	test := filepath.Join(tmp, "cases.mjs")
	if err := os.WriteFile(test, []byte(chatSessionCases), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, test).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
