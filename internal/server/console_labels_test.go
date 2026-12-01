package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
)

// The plain-words labels for assistant steps (ui/lib/steplabel.js) and agent tools (ui/lib/tools.js)
// are DOM-free, so they run under Node. Skipped where Node is not installed.
const labelCases = `
import { stepLabel, stepsSummary, permissionWording, planItems, permissionChoices } from './steplabel.mjs';
import { toolInfo, groupTools, plainHelp, TOOL_GROUPS, TIERS, tierTitle } from './tools.mjs';
import { NAMES } from './names.mjs';

let failed = 0;
const eq = (name, got, want) => {
  const g = JSON.stringify(got), w = JSON.stringify(want);
  if (g !== w) { failed++; console.error('FAIL ' + name + '\n  got  ' + g + '\n  want ' + w); }
};

// Steps read as sentences, with the useful arguments as a short note.
eq('done with details', stepLabel('aws_resources', '{"account":"primary","service":"sqs"}', 'done'), { text: 'Listed AWS resources', detail: 'primary · sqs' });
eq('running', stepLabel('aws_resources', '', 'running').text, 'Listing AWS resources');
eq('failed', stepLabel('aws_accounts', '{}', 'failed').text, 'Could not finish: checked which AWS accounts are connected');
eq('an API read says so', [stepLabel('forgeline_api', '{"method":"get","path":"/v1/ai/workflow-runs"}', 'done').text, stepLabel('forgeline_api', '{"method":"GET","path":"/v1/ai/teams"}', 'running').text], ['Read from Forgeline', 'Reading from Forgeline']);
eq('an API change says so', ['{"body":{},"method":"POST","path":"/v1/ai/teams"}', '{"body":{"name":"cut off', ''].map(x => stepLabel('forgeline_api', x, 'done').text), Array(3).fill('Changed something in Forgeline'));
eq('unknown tool', stepLabel('new_tool', '', 'done').text, 'Used new tool');
eq('bad args are ignored', stepLabel('get_run', 'not json', 'done').detail, '');
eq('long values are cut', stepLabel('github_files', JSON.stringify({ repo: 'x'.repeat(80) }), 'done').detail.length, 40);
eq('summary', [stepsSummary([{ status: 'done' }]), stepsSummary([{ status: 'done' }, { status: 'failed' }]), stepsSummary([{ status: 'running' }])],
  ['Looked at 1 thing', 'Looked at 2 things (1 could not finish)', 'Working']);

// A permission card is about what is asked. Only an AWS change talks about AWS; a command, a file change and a web request
// do not (they used to all say "run this on the primary AWS connection").
for (const [x, title, mustHave, mustNot] of [
  [{ tool: 'Bash', command: 'ls' }, 'Allow this command?', 'run this command', 'AWS'],
  [{ tool: 'Write' }, 'Allow this file change?', 'file', 'AWS'],
  [{ tool: 'Edit' }, 'Allow this file change?', 'file', 'AWS'],
  [{ tool: 'WebFetch' }, 'Allow this web request?', 'web', 'AWS'],
  [{ tool: 'call_aws', account: 'primary' }, 'Allow this change?', 'primary AWS connection', null],
  [{ tool: 'call_aws', account: '111122223333' }, 'Allow this change?', 'AWS account 111122223333', null],
  [{ tool: 'run_shell' }, 'Give secrets to this command?', 'secrets', 'AWS'],
  [{ tool: 'Mystery' }, 'Allow this?', 'Mystery', 'AWS'],
  [{ tool: 'approve_plan' }, 'Approve this plan?', 'every item', 'AWS'],
  [{ tool: 'sandbox_command' }, 'Allow this command?', 'sandbox', 'secrets'],
]) {
  const w = permissionWording(x);
  if (w.title !== title || !w.lead.includes(mustHave) || (mustNot && w.lead.includes(mustNot))) { failed++; console.error('FAIL card wording for ' + x.tool + ': ' + JSON.stringify(w)); }
}

// A plan shows each item whole.
const long = 'x'.repeat(5000);
eq('plan items', planItems([{ tool: 'Bash', command: long }, { tool: 'Write', path: '/work/a', content: 'one\ntwo' }, { tool: 'Edit', path: '/work/a', old: 'one', new: '1', replaceAll: true }, { tool: 'Edit', path: '/work/b', old: 'o', new: 'n' }]),
  [{ label: '1. Run a command', text: long }, { label: '2. Write /work/a', text: 'one\ntwo' }, { label: '3. Edit /work/a (every occurrence)', text: 'Replace:\none\n\nWith:\n1' }, { label: '4. Edit /work/b', text: 'Replace:\no\n\nWith:\nn' }]);

// What yes and always mean on a card.
const choices = (x) => { const c = permissionChoices(x); return [c.yes, c.always, c.code, c.allowed]; };
eq('once only', choices({ tool: 'Bash', pattern: '' }), ['Allow once', '', '', '']);
eq('for this chat', choices({ tool: 'Bash', pattern: 'npm test *', scope: 'chat' }), ['Allow once', 'Allow for this chat ', 'npm test *', 'Allowed for this chat']);
eq('an AWS rule', choices({ tool: 'call_aws', pattern: 'aws s3 mb *', scope: '' }), ['Allow once', 'Always allow ', 'aws s3 mb *', 'Allowed, and always for this kind']);
eq('a plan', choices({ tool: 'approve_plan', pattern: '', actions: [{}, {}] }), ['Approve all 2', '', '', '']);

// Every tool the server offers has a plain title and a real group (not Other).
for (const n of NAMES) {
  const i = toolInfo(n);
  if (i.group === 'other') { failed++; console.error('FAIL tool ' + n + ' has no group'); }
  const s = stepLabel(n, '', 'done').text;
  if (s.startsWith('Used ')) { failed++; console.error('FAIL tool ' + n + ' has no step sentence'); }
}
eq('tools that ask a person', ['propose_aws_change', 'request_environment', 'aws_resources'].map(n => toolInfo(n).asks), [true, true, false]);
const g = groupTools([{ name: 'aws_resources' }, { name: 'list_runs' }, { name: 'mystery' }, { name: 'call_aws' }]);
eq('groups in catalogue order, empty ones left out', g.map(x => x.id), ['delivery', 'aws', 'other']);
eq('server order kept inside a group', g[1].tools.map(t => t.name), ['aws_resources', 'call_aws']);
eq('fields kept', g[0].tools[0].title, 'See recent runs');
eq('every group has a title', TOOL_GROUPS.every(x => x.title), true);
eq('tiers in words', [tierTitle('T0'), tierTitle('T1'), tierTitle('nope')], ['Advises', 'Proposes', 'Advises']);
eq('two tiers', TIERS.map(t => t.id), ['T0', 'T1']);
eq('schema dropped', plainHelp('{"account":"optional"} the AWS summary'), 'the AWS summary');
eq('nested braces in a schema', plainHelp('{"code":"params={})\\nresult"} read-only calls'), 'read-only calls');
eq('plain help kept', plainHelp('see recent runs'), 'see recent runs');
eq('long help cut', plainHelp('x'.repeat(200)).length, 140);

if (failed) process.exit(1);
console.log('ok');
`

func TestConsoleStepAndToolLabels(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	tmp := t.TempDir()
	for _, f := range []string{"steplabel", "tools"} {
		src, err := uiFiles.ReadFile("ui/lib/" + f + ".js")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, f+".mjs"), src, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Every tool name the server can offer, so a new tool without words fails here.
	names := []string{}
	for _, l := range assistantLookups() {
		names = append(names, l.name)
	}
	names = append(names, toolProposeCloud)
	var b []byte
	b = append(b, "export const NAMES = ["...)
	for i, n := range names {
		if !regexp.MustCompile(`^[a-z0-9_]+$`).MatchString(n) {
			t.Fatalf("odd tool name %q", n)
		}
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '"')
		b = append(b, n...)
		b = append(b, '"')
	}
	b = append(b, "];\n"...)
	if err := os.WriteFile(filepath.Join(tmp, "names.mjs"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	test := filepath.Join(tmp, "cases.mjs")
	if err := os.WriteFile(test, []byte(labelCases), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, test).CombinedOutput(); err != nil {
		t.Fatalf("label cases failed:\n%s", out)
	}
}

// The words for a waiting change under approval rules (ui/lib/approval.js).
const approvalCases = `
import { approvalView } from './approval.mjs';
let failed = 0;
const eq = (name, got, want) => { const g = JSON.stringify(got), w = JSON.stringify(want); if (g !== w) { failed++; console.error('FAIL ' + name + '\n  got  ' + g + '\n  want ' + w); } };
const one = approvalView({ needed: 1, given: [] }, 'grace', 'dev');
eq('one approval: no extra line, approve and apply', [one.line, one.may, one.label, one.last], ['', true, 'Approve and apply', true]);
eq('no state is one approval', approvalView(null, 'grace', 'dev').label, 'Approve and apply');
const two = { needed: 2, given: [], rules: ['Prod'] };
eq('first of two', [approvalView(two, 'grace', 'dev').label, approvalView(two, 'grace', 'dev').last, approvalView(two, 'grace', 'dev').line], ['Approve (1 of 2)', false, 'Needs 2 approvals (Prod)']);
const half = { needed: 2, given: [{ by: 'grace' }], rules: ['Prod'] };
eq('second of two', [approvalView(half, 'lin', 'dev').label, approvalView(half, 'lin', 'dev').last], ['Approve and apply', true]);
eq('the same person again', [approvalView(half, 'grace', 'dev').may, approvalView(half, 'grace', 'dev').why], [false, 'You approved this. It needs another administrator.']);
eq('the proposer may approve like anyone else', approvalView(half, 'dev', 'dev').may, true);
eq('given line', approvalView(half, 'lin', 'dev').line, 'Needs 2 approvals · 1 given, by grace (Prod)');
const named = { needed: 1, given: [], approvers: ['lin'], rules: ['Leads'] };
eq('not named', [approvalView(named, 'grace', 'dev').may, approvalView(named, 'grace', 'dev').why], [false, 'Only lin may approve this change.']);
eq('named', approvalView(named, 'lin', 'dev').may, true);
eq('the rules leave nobody', [approvalView({ needed: 1, given: [], nobody: true }, 'lin', 'dev').may, approvalView({ needed: 1, given: [], nobody: true }, 'lin', 'dev').why], [false, 'The approval rules leave nobody who may approve this change.']);
eq('run word', approvalView(null, 'a', 'b', 'run').label, 'Approve and run');
if (failed) process.exit(1);
console.log('ok');
`

func TestConsoleApprovalWords(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	tmp := t.TempDir()
	src, err := uiFiles.ReadFile("ui/lib/approval.js")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(tmp, "approval.mjs"), src, 0o600)
	test := filepath.Join(tmp, "cases.mjs")
	os.WriteFile(test, []byte(approvalCases), 0o600)
	if out, err := exec.Command(node, test).CombinedOutput(); err != nil {
		t.Fatalf("approval cases failed:\n%s", out)
	}
}

// The team chart's words and shape (ui/lib/team.js).
const teamCases = `
import { buildTree, stateLine, factsLine, missionSteps, every } from './team.mjs';
let failed = 0;
const eq = (name, got, want) => { const g = JSON.stringify(got), w = JSON.stringify(want); if (g !== w) { failed++; console.error('FAIL ' + name + '\n  got  ' + g + '\n  want ' + w); } };
const shape = t => t.map(m => m.name + (m.reports.length ? '(' + shape(m.reports) + ')' : '')).join(',');
eq('tree', shape(buildTree([{ id: 'c', name: 'Cost', reports_to: 'l' }, { id: 'l', name: 'Lead' }, { id: 'g', name: 'Guard', reports_to: 'l' }, { id: 'd', name: 'Doc', reports_to: 'g' }, { id: 'z', name: 'Alone' }])), 'Alone,Lead(Cost,Guard(Doc))');
eq('unknown lead reports to people', shape(buildTree([{ id: 'a', name: 'A', reports_to: 'gone' }])), 'A');
eq('a loop is still shown, once each', shape(buildTree([{ id: 'a', name: 'A', reports_to: 'b' }, { id: 'b', name: 'B', reports_to: 'a' }])).split(/[(),]/).filter(Boolean).sort(), ['A', 'B']);
eq('empty', buildTree(null), []);
const now = new Date(2026, 10, 8, 10, 0).getTime();
eq('working', stateLine({ state: 'working', doing: 'Clean tables' }, now), { text: 'Working on Clean tables', tone: 'work' });
eq('waiting', stateLine({ state: 'waiting', doing: 'Release' }, now).text, 'Waiting for your OK in Release');
eq('asleep soon', stateLine({ state: 'scheduled', next_at: new Date(2026, 10, 8, 10, 14).toISOString(), every_minutes: 15 }, now).text, 'Asleep · wakes in 14 min (every 15 min)');
eq('asleep later today', stateLine({ state: 'scheduled', next_at: new Date(2026, 10, 8, 14, 5).toISOString(), every_minutes: 1440 }, now).text, 'Asleep · wakes at 14:05 (daily)');
eq('asleep now', stateLine({ state: 'scheduled', next_at: new Date(now).toISOString() }, now).text, 'Asleep · wakes any minute');
eq('off', stateLine({ state: 'off' }).tone, 'off');
eq('idle', stateLine({ state: 'idle' }).text, 'Waits to be asked');
eq('every', [every(15), every(60), every(120), every(1440), every(2880), every(0)], ['every 15 min', 'hourly', 'every 2 hours', 'daily', 'every 2 days', '']);
eq('facts', [factsLine({ mode: 'advises' }), factsLine({ mode: 'proposes', steps_week: 1 }), factsLine({ mode: 'advises', steps_week: 4, failed_week: 1 })], ['Advises', 'Proposes changes · 1 task this week', 'Advises · 4 tasks this week, 1 failed']);
eq('mission', missionSteps({ stages: [
  { name: 'Look', status: 'succeeded', steps: [{ status: 'succeeded' }, { status: 'succeeded' }] },
  { name: 'Plan', status: 'succeeded', steps: [{ status: 'failed' }, { status: 'succeeded' }] },
  { name: 'OK', gate: true, status: 'waiting', steps: [] },
  { name: 'Apply', status: 'pending', steps: [{}] },
  { name: 'Check', gate: true, status: 'pending', steps: [{}] }] }).map(s => s.state + ':' + s.note),
  ['done:2 done', 'failed:1 of 2 failed', 'wait:waiting for you', 'todo:', 'todo:needs your OK']);
eq('no run', missionSteps(null), []);
eq('a stopped budget is said', stateLine({ state: 'scheduled', next_at: '2026-01-01T00:00:00Z', budget: { level: 'stop' } }).text, 'Stopped: its monthly budget is used up');
eq('off stays off', stateLine({ state: 'off', budget: { level: 'stop' } }).text, 'Off');
if (failed) process.exit(1);
console.log('ok');
`

func TestConsoleTeamWords(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	tmp := t.TempDir()
	src, err := uiFiles.ReadFile("ui/lib/team.js")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(tmp, "team.mjs"), src, 0o600)
	test := filepath.Join(tmp, "cases.mjs")
	os.WriteFile(test, []byte(teamCases), 0o600)
	if out, err := exec.Command(node, test).CombinedOutput(); err != nil {
		t.Fatalf("team cases failed:\n%s", out)
	}
}
