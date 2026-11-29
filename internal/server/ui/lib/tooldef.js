// A written tool (design note 055) as the console's form holds it, and back. Pure functions, so they run under Node in
// tests; the server checks every definition again.

export const lines = (text) => String(text || '').split('\n').map(x => x.trim()).filter(Boolean);

/** Arguments, one per line: "name, type, required or optional, what it is". */
export function parseArgs(text) {
  return lines(text).map((line, i) => {
    const [name, type, need, ...rest] = line.split(',').map(x => x.trim());
    const description = rest.join(', ');
    if (!description || !['string', 'number', 'boolean'].includes(type) || !['required', 'optional'].includes(need)) {
      throw new Error(`Arguments, line ${i + 1}: write "name, string|number|boolean, required|optional, what it is"`);
    }
    return { name, type, description, ...(need === 'required' ? { required: true } : {}) };
  });
}

export const argsText = (args) => (args || []).map(a => [a.name, a.type, a.required ? 'required' : 'optional', a.description].join(', ')).join('\n');

function testOf(t, i) {
  let args;
  try { args = JSON.parse(String(t.args || '').trim() || '{}'); } catch { args = null; }
  if (!args || typeof args !== 'object' || Array.isArray(args)) throw new Error(`Test ${i + 1}: the arguments are a JSON object, such as {"word": "hi"}`);
  // What the output must contain is kept as typed: spaces inside it count.
  return { name: String(t.name || '').trim(), args, contains: String(t.contains || '').split('\n').filter(x => x.trim()) };
}

/** The definition to save. Source files keep their text exactly; empty rows are left out. */
export function definitionOf(form) {
  const def = {
    base: String(form.base || '').trim(),
    files: (form.files || []).filter(f => f.path.trim() || f.content).map(f => ({ path: f.path.trim(), content: f.content })),
    run: lines(form.run),
    tests: (form.tests || []).filter(t => t.name || t.contains || t.args).map(testOf),
  };
  if (String(form.install || '').trim()) def.install = form.install.trim();
  const args = parseArgs(form.args), hosts = lines(form.hosts), secrets = lines(form.secrets);
  if (args.length) def.args = args;
  if (hosts.length) def.hosts = hosts;
  if (secrets.length) def.secrets = secrets;
  return def;
}

export function formOf(def) {
  return {
    base: def.base, files: (def.files || []).map(f => ({ ...f })), install: def.install || '', run: (def.run || []).join('\n'),
    args: argsText(def.args), hosts: (def.hosts || []).join('\n'), secrets: (def.secrets || []).join('\n'),
    tests: (def.tests || []).map(t => ({ name: t.name, args: JSON.stringify(t.args || {}), contains: (t.contains || []).join('\n') })),
  };
}

/** What a new tool starts as: one that works as it stands. */
export function starter() {
  return {
    base: 'python:3.14-slim',
    files: [{ path: 'main.py', content: 'import json, sys\n\nargs = json.load(sys.stdin)\nprint(json.dumps({"words": len(args["text"].split())}))\n' }],
    install: '', run: 'python\nmain.py', args: 'text, string, required, The text to count', hosts: '', secrets: '',
    tests: [{ name: 'three words', args: '{"text": "one two three"}', contains: '"words": 3' }],
  };
}
