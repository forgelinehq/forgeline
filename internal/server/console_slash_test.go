package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The / menu's choices come from what is configured now, an agent that is off is not offered, and typing narrows the list.
const slashCases = `
import { buildItems, filterItems, slashQuery, slug } from './slash.mjs';
let failed = false;
const eq = (name, got, want) => { const a = JSON.stringify(got), b = JSON.stringify(want); if (a !== b) { failed = true; console.log('FAIL', name, '\n  got ', a, '\n  want', b); } };

const items = buildItems({
  agents: [{ id: 'spend-checker', name: 'Spend checker', description: 'Finds AWS waste' }, { id: 'old', name: 'Old one', disabled: true }, { id: 'sec', name: 'Security review', description: 'Reviews IAM' }],
  skills: [{ id: 'review-spend', name: 'Review spend', description: 'Waste checklist' }],
  servers: [{ id: 'jira', name: 'Jira' }, { id: 'gh', name: 'GitHub', disabled: true }],
});
eq('what is offered', items.map(i => i.label), ['/spend-checker', '/security-review', '/review-spend', '/jira', '/new-agent', '/new-skill', '/new-workflow']);
eq('an agent writes the sentence that asks for it', items.find(i => i.kind === 'agent').insert, 'Ask the Spend checker agent to ');
eq('nothing configured still offers the commands', buildItems().map(i => i.kind), ['command', 'command', 'command']);

eq('slash first opens it', [slashQuery('/'), slashQuery('/Sp'), slashQuery('/spend-checker')], ['', 'sp', 'spend-checker']);
eq('no slash first, or a space typed, closes it', [slashQuery('hello /x'), slashQuery('/spend then'), slashQuery(''), slashQuery('/a/b')], [null, null, null, null]);

eq('names that start with it come first', filterItems(items, 'sp').map(i => i.label), ['/spend-checker', '/review-spend']);
eq('a word in the description finds it', filterItems(items, 'iam').map(i => i.label), ['/security-review']);
eq('a tab narrows to one kind', filterItems(items, '', 'skill').map(i => i.label), ['/review-spend']);
eq('nothing matches', filterItems(items, 'zzz'), []);
eq('slug', slug('  Spend  Checker! '), 'spend-checker');

if (failed) process.exit(1);
console.log('ok');
`

func TestConsoleSlashMenuItems(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	tmp := t.TempDir()
	src, err := uiFiles.ReadFile("ui/lib/slash.js")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "slash.mjs"), src, 0o600); err != nil {
		t.Fatal(err)
	}
	test := filepath.Join(tmp, "cases.mjs")
	if err := os.WriteFile(test, []byte(slashCases), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, test).CombinedOutput(); err != nil {
		t.Fatalf("slash cases failed:\n%s", out)
	}
}
