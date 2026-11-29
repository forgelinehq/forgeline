package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The Tools page turns its form into a definition and back; the starter it offers is one the server accepts.
const toolDefCases = `
import { definitionOf, formOf, starter, parseArgs, argsText } from './tooldef.mjs';

let failed = 0;
const eq = (name, got, want) => {
  const g = JSON.stringify(got), w = JSON.stringify(want);
  if (g !== w) { failed++; console.error('FAIL ' + name + '\n  got  ' + g + '\n  want ' + w); }
};
const refused = (name, f, say) => { try { f(); eq(name, 'accepted', 'refused'); } catch (e) { eq(name, e.message.includes(say), true); } };

eq('arguments', parseArgs('a, string, required, A word, or two\n\n b ,number,optional, N '), [{ name: 'a', type: 'string', description: 'A word, or two', required: true }, { name: 'b', type: 'number', description: 'N' }]);
eq('and back', argsText(parseArgs('a, boolean, optional, x')), 'a, boolean, optional, x');
refused('no description', () => parseArgs('a, string, required'), 'line 1');
refused('a bad type', () => parseArgs('ok, string, optional, d\na, text, required, d'), 'line 2');
refused('neither required nor optional', () => parseArgs('a, string, yes, d'), 'line 1');

const form = { base: ' python:3.14-slim ', files: [{ path: ' main.py ', content: '  x = 1\n' }, { path: '', content: '' }], install: '  ', run: 'python\n main.py \n', args: '', hosts: 'api.example.com\n\n', secrets: '',
  tests: [{ name: ' t ', args: '', contains: ' two  spaces \n\n' }, { name: '', args: '', contains: '' }] };
eq('a definition', definitionOf(form), { base: 'python:3.14-slim', files: [{ path: 'main.py', content: '  x = 1\n' }], run: ['python', 'main.py'], tests: [{ name: 't', args: {}, contains: [' two  spaces '] }], hosts: ['api.example.com'] });
refused('arguments that are not an object', () => definitionOf({ ...form, tests: [{ name: 't', args: '[1]', contains: 'x' }] }), 'Test 1');
refused('arguments that are not JSON', () => definitionOf({ ...form, tests: [{ name: 't', args: '{', contains: 'x' }] }), 'Test 1');
const def = definitionOf(starter());
eq('a definition survives the form', definitionOf(formOf(def)), def);
const full = { ...def, install: 'pip install x', hosts: ['a.example.com'], secrets: ['TOKEN'] };
eq('with everything', definitionOf(formOf(full)), { base: full.base, files: full.files, run: full.run, tests: full.tests, install: 'pip install x', args: full.args, hosts: full.hosts, secrets: full.secrets });
console.log(JSON.stringify(def));
if (failed) process.exit(1);
`

func TestToolFormDefinitions(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	src, err := uiFiles.ReadFile("ui/lib/tooldef.js")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "tooldef.mjs"), src, 0o600); err != nil {
		t.Fatal(err)
	}
	test := filepath.Join(tmp, "cases.mjs")
	if err := os.WriteFile(test, []byte(toolDefCases), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, test).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Fatalf("tool form cases failed:\n%s", ee.Stderr)
		}
		t.Fatal(err)
	}
	var def ToolDefinition
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&def); err != nil {
		t.Fatal(err)
	}
	if err := def.check(); err != nil {
		t.Errorf("the server refuses the starter: %v", err)
	}
}
