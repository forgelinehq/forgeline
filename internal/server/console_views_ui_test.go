package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The data side of the assistant's views (design note 065) runs under Node. Skipped where Node is not installed.
const viewsCases = `
import { ageText, cellText, toneOf, filterRows, sortRows, groupRows, isDim, linkFor, chartBars, columnAs, sourceLabel, fmtNumber } from './views.mjs';
import { applyEvent, newRun } from './runstate.mjs';

let failed = 0;
const eq = (name, got, want) => {
  const g = JSON.stringify(got), w = JSON.stringify(want);
  if (g !== w) { failed++; console.error('FAIL ' + name + '\n  got  ' + g + '\n  want ' + w); }
};
const now = Date.parse('2026-12-11T12:00:00Z');

eq('ages', ['2026-12-11T09:00:00Z', '2026-12-08T12:00:00.000+0000', '2026-08-01', '2024-11-01', 'not a date'].map(v => ageText(v, now)), ['today', '3d ago', '4mo ago', '2y ago', 'not a date']);
eq('cells', [cellText(1234.5, 'number'), cellText(12, 'money'), cellText(true, 'text'), cellText(null, 'text'), cellText('2026-12-01T10:00:00Z', 'date')], ['1,234.5', '$12.00', 'yes', '', '2026-12-01']);
eq('tones', ['Critical', 'major', 'In Progress', 'Done', 'ALARM', 'whatever', ''].map(toneOf), ['red', 'orange', 'blue', 'green', 'red', 'slate', 'slate']);
eq('number format', [fmtNumber(3), fmtNumber(1e6), fmtNumber('x')], ['3', '1,000,000', 'x']);

const rows = [
  { key: 'A-1', summary: 'Fix the deploy', status: 'To Do', updated: '2026-12-10T00:00:00Z', n: 3 },
  { key: 'A-2', summary: 'Rotate keys', status: 'Done', updated: '2026-06-01T00:00:00Z', n: 10 },
  { key: 'A-3', summary: 'Deploy docs', status: 'To Do', n: 1 },
];
eq('filter: every word, any field', filterRows(rows, 'DEPLOY fix', ['key', 'summary']).map(r => r.key), ['A-1']);
eq('filter: empty keeps all', filterRows(rows, '  ', ['key']).length, 3);
eq('sort numbers desc', sortRows(rows, 'n', true).map(r => r.key), ['A-2', 'A-1', 'A-3']);
eq('sort dates, missing last', sortRows(rows, 'updated').map(r => r.key), ['A-2', 'A-1', 'A-3']);
eq('sort leaves the input alone', rows.map(r => r.key), ['A-1', 'A-2', 'A-3']);
eq('groups follow the given order', groupRows(rows, 'status', ['Done', 'To Do']).map(g => [g.name, g.rows.length]), [['Done', 1], ['To Do', 2]]);
eq('rows with no value group last', groupRows([{ s: 'x' }, {}, { s: 'y' }], 's').map(g => g.name), ['x', 'y', '(none)']);
eq('no group field is one group', groupRows(rows, '').length, 1);
eq('dim', rows.map(r => isDim(r, { field: 'updated', olderThanDays: 90 }, now)), [false, true, false]);

// Links: the server checked the spec; the console checks the address again.
const row = { key: 'A-1', url: 'https://x.atlassian.net/browse/A-1', bad: 'javascript:alert(1)', plain: 'http://x.com', who: 'https://me:pw@x.com/', evil: '@evil.com/x' };
eq('template link', linkFor(row, { link: 'https://x.atlassian.net/browse/{key}' }), 'https://x.atlassian.net/browse/A-1');
eq('url field link', linkFor(row, { link: 'url' }), 'https://x.atlassian.net/browse/A-1');
eq('javascript field is refused', linkFor(row, { link: 'bad' }), '');
eq('http field is refused', linkFor(row, { link: 'plain' }), '');
eq('user part is refused', linkFor(row, { link: 'who' }), '');
eq('a value cannot move the host', linkFor(row, { link: 'https://x.com{evil}' }), '');
eq('a dot-value after the host cannot change it', linkFor({ s: '.evil.com' }, { link: 'https://x.com{s}' }), '');
eq('a value is escaped in the path', linkFor({ k: '../../a b' }, { link: 'https://x.com/i/{k}' }), 'https://x.com/i/..%2F..%2Fa%20b');
eq('no link', linkFor(row, {}), '');

eq('chart sums and orders', chartBars([{ s: 'EC2', c: 5 }, { s: 'S3', c: 1 }, { s: 'EC2', c: 2.5 }], { x: 's', y: 'c' }), [{ label: 'EC2', value: 7.5 }, { label: 'S3', value: 1 }]);
eq('chart counts', chartBars([{ s: 'a' }, { s: 'b' }, { s: 'a' }], { x: 's' }), [{ label: 'a', value: 2 }, { label: 'b', value: 1 }]);
const view = { fields: [{ name: 'key', kind: 'id' }, { name: 'status', kind: 'enum' }, { name: 'u', kind: 'url' }] };
eq('a column without as follows its kind', [columnAs(view, { field: 'key' }), columnAs(view, { field: 'status' }), columnAs(view, { field: 'u' }), columnAs(view, { field: 'key', as: 'badge' })], ['id', 'chip', 'link', 'badge']);
eq('source labels', [sourceLabel('mcp_atlassian_searchJira'), sourceLabel('call_aws')], ['atlassian · searchJira', 'call aws']);

const run = newRun();
applyEvent(run, { type: 'CUSTOM', name: 'forgeline.views', value: { items: [{ view: 'list' }, null, 'x'] } });
eq('the views event keeps objects only', run.views, [{ view: 'list' }]);

if (failed) process.exit(1);
console.log('ok');
`

func TestConsoleViews(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	tmp := t.TempDir()
	for _, name := range []string{"views", "runstate"} {
		b, err := uiFiles.ReadFile("ui/lib/" + name + ".js")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, name+".mjs"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	test := filepath.Join(tmp, "cases.mjs")
	if err := os.WriteFile(test, []byte(viewsCases), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, test).CombinedOutput(); err != nil {
		t.Fatalf("views cases failed:\n%s", out)
	}
}
