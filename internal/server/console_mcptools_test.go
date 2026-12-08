package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// How an MCP server's tools are grouped, filtered and turned on (ui/lib/mcptools.js) is plain functions, so it runs
// under Node. Skipped where Node is not installed.
const mcpToolsCases = `
import { riskOf, canToggle, needsAttention, toolCounts, filterTools, groupByRisk, enabledAfterToggle, enabledAfterReads, enabledAfterSet, setChange } from './mcptools.mjs';

let failed = 0;
const eq = (name, got, want) => {
  const g = JSON.stringify(got), w = JSON.stringify(want);
  if (g !== w) { failed++; console.error('FAIL ' + name + '\n  got  ' + g + '\n  want ' + w); }
};
const tools = [
  { name: 'search_issues', description: 'Search Jira issues with JQL.', read_only: true, enabled: true },
  { name: 'get_issue', description: 'Read one issue.', read_only: true },
  { name: 'get_page', description: 'Read a page.', read_only: true, problem: 'it takes an argument shape Forgeline cannot send' },
  { name: 'update_issue', description: 'Change an issue.', writes: true, problem: 'its definition changed after you turned it on' },
  { name: 'create_issue', description: 'Create an issue.', writes: true },
  { name: 'delete_issue', description: 'Delete an issue for good.', destructive: true, enabled: true },
  { name: 'unknown_tool', description: '' },
];

// Risk: a tool that is not known to only read is not treated as one that does.
eq('reads, deletes and everything else', tools.map(riskOf), ['read', 'read', 'read', 'write', 'write', 'delete', 'write']);
eq('a tool marked both read-only and destructive is a delete only if it is not read-only', riskOf({ read_only: true, destructive: true }), 'read');
eq('a changed definition may be turned on again; another problem may not', [canToggle(tools[3]), canToggle(tools[2]), canToggle(tools[1])], [true, false, true]);

// Which servers need a person.
eq('not signed in', needsAttention({ oauth: true }), true);
eq('signed in', needsAttention({ oauth: true, signed_in_at: 'x' }), false);
eq('a broken sign-in', needsAttention({ oauth: true, signed_in_at: 'x', sign_in_problem: 'expired' }), true);
eq('a failed read', needsAttention({ error: 'timeout' }), true);
eq('a token server that works', needsAttention({ auth_secret: 'k' }), false);

// Counts for the chips and the summary.
eq('counts', toolCounts(tools), { all: 7, on: 2, read: 3, write: 3, delete: 1, changesOn: 1 });

// Filtering.
const names = (xs) => xs.map(t => t.name);
eq('no filter keeps all', names(filterTools(tools)).length, 7);
eq('on only', names(filterTools(tools, { filter: 'on' })), ['search_issues', 'delete_issue']);
eq('reads only', names(filterTools(tools, { filter: 'read' })), ['search_issues', 'get_issue', 'get_page']);
eq('deletes only', names(filterTools(tools, { filter: 'delete' })), ['delete_issue']);
eq('search by name', names(filterTools(tools, { query: 'issue' })), ['search_issues', 'get_issue', 'update_issue', 'create_issue', 'delete_issue']);
eq('search by description, case ignored', names(filterTools(tools, { query: 'JQL' })), ['search_issues']);
eq('every word must match', names(filterTools(tools, { query: 'issue jql' })), ['search_issues']);
eq('search and filter together', names(filterTools(tools, { query: 'issue', filter: 'read' })), ['search_issues', 'get_issue']);
eq('a tool with no description is found by name', names(filterTools(tools, { query: 'unknown' })), ['unknown_tool']);

// Groups: reads first, deletes last, an empty group left out.
eq('groups in order', groupByRisk(tools).map(g => [g.key, g.tools.length]), [['read', 3], ['write', 3], ['delete', 1]]);
eq('an empty group is left out', groupByRisk(tools.filter(t => t.read_only)).map(g => g.key), ['read']);

// What is sent when a switch changes.
eq('turning one on keeps what is on', enabledAfterToggle(tools, 'create_issue', true), ['search_issues', 'delete_issue', 'create_issue']);
eq('turning one off', enabledAfterToggle(tools, 'delete_issue', false), ['search_issues']);
eq('turning on a tool already on does not repeat it', enabledAfterToggle(tools, 'search_issues', true), ['delete_issue', 'search_issues']);
eq('all reads keeps what is on and skips reads with a problem and anything that is not a read', enabledAfterReads(tools), ['search_issues', 'get_issue', 'delete_issue']);

// Select all and clear, for a group or for whatever the search and filter show.
const reads = tools.filter(t => riskOf(t) === 'read');
eq('select all in a group keeps the rest and skips a tool with a problem', enabledAfterSet(tools, reads, true), ['search_issues', 'get_issue', 'delete_issue']);
eq('clear in a group leaves the other groups alone', enabledAfterSet(tools, reads, false), ['delete_issue']);
eq('select all takes a changed definition back on, by choice', enabledAfterSet(tools, tools.filter(t => riskOf(t) === 'write'), true), ['search_issues', 'update_issue', 'create_issue', 'delete_issue', 'unknown_tool']);
eq('select all of a search result', enabledAfterSet(tools, filterTools(tools, { query: 'issue' }), true), ['search_issues', 'get_issue', 'update_issue', 'create_issue', 'delete_issue']);
eq('clear everything shown', enabledAfterSet(tools, tools, false), []);
eq('how many change: on', setChange(reads, true), 1);
eq('how many change: off', setChange(reads, false), 1);
eq('nothing to turn off when none is on', setChange(tools.filter(t => riskOf(t) === 'write'), false), 0);

if (failed) process.exit(1);
console.log('ok');
`

func TestConsoleMCPTools(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	src, err := uiFiles.ReadFile("ui/lib/mcptools.js")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "mcptools.mjs"), src, 0o600); err != nil {
		t.Fatal(err)
	}
	test := filepath.Join(tmp, "cases.mjs")
	if err := os.WriteFile(test, []byte(mcpToolsCases), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, test).CombinedOutput(); err != nil {
		t.Fatalf("mcp tools cases failed:\n%s", out)
	}
}
