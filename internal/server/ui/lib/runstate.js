// Forgeline web console: what an assistant run looks like so far, built from its events.
// No imports and no DOM, so it runs under Node in tests. The events follow the AG-UI vocabulary
// (design note 024); anything not listed here is ignored, so a newer server cannot break the panel.

export function newRun() {
  return { status: 'running', context: '', steps: [], approvals: [], text: '', proposals: [], environments: [], memories: [], actions: [], plan: [], questions: [], permissions: [], autopilot: null, autoActions: [], memFiles: [], files: [], views: [], conversation: '', error: '' };
}

const step = (run, id) => run.steps.find(s => s.id === id);

// One item of a plan the person is asked to approve as a whole.
const planAction = (a) => ({ tool: String(a.tool || ''), command: String(a.command || ''), path: String(a.file_path || ''), content: String(a.content || ''), old: String(a.old_string || ''), new: String(a.new_string || ''), replaceAll: a.replace_all === true });

/** Returns the run after one more event. The run is changed in place and also returned. */
export function applyEvent(run, ev) {
  switch (ev.type) {
    case 'CUSTOM': {
      const v = ev.value || {};
      if (ev.name === 'forgeline.context') run.context = String(v.note || '');
      else if (ev.name === 'forgeline.views' && Array.isArray(v.items)) run.views = v.items.filter(x => x && typeof x === 'object'); // design note 065
      else if (ev.name === 'forgeline.tool_status') { const s = step(run, v.toolCallId); if (s) s.status = v.ok === false ? 'failed' : 'done'; }
      else if (ev.name === 'forgeline.approval' && v.id && !run.approvals.some(a => a.id === v.id)) {
        // The question belongs to the call that is open, which is the last one that is still running.
        const open = run.steps.filter(s => s.status === 'running');
        run.approvals.push({ id: String(v.id), tool: String(v.tool || ''), args: String(v.args || ''), integration: String(v.integration || ''), seconds: Number(v.expiresInSeconds) || 0, state: 'waiting', step: open.length ? open[open.length - 1].id : '' });
      } else if (ev.name === 'forgeline.approval_decided') { const a = run.approvals.find(x => x.id === v.id); if (a) a.state = ['approve', 'deny', 'expired'].includes(v.decision) ? v.decision : 'deny'; }
      else if (ev.name === 'forgeline.plan' && Array.isArray(v.items)) {
        // The assistant's checklist (design note 052). Each update replaces the whole list.
        run.plan = v.items.slice(0, 12).map(i => ({ text: String((i && i.text) || ''), status: ['todo', 'doing', 'done'].includes(i && i.status) ? i.status : 'todo' })).filter(i => i.text);
      } else if (ev.name === 'forgeline.question' && v.id && !run.questions.some(q => q.id === v.id)) {
        run.questions.push({ id: String(v.id), question: String(v.question || ''), options: Array.isArray(v.options) ? v.options.map(String).slice(0, 4) : [], seconds: Number(v.expiresInSeconds) || 0, state: 'waiting', answer: '' });
      } else if (ev.name === 'forgeline.question_answered') {
        const q = run.questions.find(x => x.id === v.id);
        if (q) { q.answer = String(v.answer || ''); q.state = q.answer ? 'answered' : 'expired'; }
      } else if (ev.name === 'forgeline.permission' && v.id && !run.permissions.some(x => x.id === v.id)) {
        // The assistant wants to change something and shows the exact command (design note 052, slice 2).
        run.permissions.push({ id: String(v.id), tool: String(v.tool || ''), command: String(v.command || ''), account: String(v.account || ''), why: String(v.why || ''), pattern: String(v.pattern || ''), scope: String(v.scope || ''), note: v.note === true, actions: (Array.isArray(v.actions) ? v.actions : []).map(planAction), seconds: Number(v.expiresInSeconds) || 0, state: 'waiting', decision: '' });
      } else if (ev.name === 'forgeline.permission_decided') {
        const x = run.permissions.find(p => p.id === v.id);
        if (x) { x.decision = String(v.decision || ''); x.state = ['approve', 'always', 'deny', 'expired'].includes(x.decision) ? x.decision : 'deny'; }
      } else if (ev.name === 'forgeline.memory_file' && v.path) {
        // A file the assistant wrote to or removed from its memory (design note 052, slice 5).
        run.memFiles.push({ path: String(v.path), action: ['create', 'edit', 'rename', 'delete'].includes(v.action) ? v.action : 'edit', pending: !!v.pending });
      } else if (ev.name === 'forgeline.file' && v.path && !run.files.some(f => f.path === v.path)) {
        // A file the assistant made in the sandbox and offered for download (design note 052).
        run.files.push({ path: String(v.path), name: String(v.name || v.path), size: Number(v.size) || 0, title: String(v.title || '') });
      } else if (ev.name === 'forgeline.autopilot') {
        // Autopilot (design note 052, slice 4): where the envelope stands, and each change that ran without a card.
        run.autopilot = { state: v.state === 'off' ? 'off' : 'on', used: Number(v.used) || 0, steps: Number(v.steps) || 0, untilMs: Number(v.untilMs) || 0 };
        if (v.action) run.autoActions.push({ command: String(v.action), account: String(v.account || '') });
      } else if (ev.name === 'forgeline.proposal' && v.id && !run.proposals.includes(v.id)) run.proposals.push(String(v.id));
      else if (ev.name === 'forgeline.action' && v.id && !run.actions.some(a => a.id === v.id)) run.actions.push({ id: String(v.id), kind: String(v.kind || ''), title: String(v.title || ''), effects: Array.isArray(v.effects) ? v.effects.map(String) : [], detail: String(v.detail || ''), pipeline: String(v.pipeline || ''), done: !!v.done, result: String(v.result || ''), link: String(v.link || '') });
      else if (ev.name === 'forgeline.memory' && v.id && !run.memories.some(m => m.id === v.id)) run.memories.push({ id: String(v.id), text: String(v.text || ''), about: v.about === 'system' ? 'system' : 'me', status: v.status === 'pending' ? 'pending' : 'active' });
      else if (ev.name === 'forgeline.environment' && v.id && !run.environments.includes(v.id)) run.environments.push(String(v.id));
      break;
    }
    case 'TOOL_CALL_START':
      if (!step(run, ev.toolCallId)) run.steps.push({ id: ev.toolCallId, name: String(ev.toolCallName || ''), args: '', result: '', status: 'running' });
      break;
    case 'TOOL_CALL_ARGS': { const s = step(run, ev.toolCallId); if (s) s.args += String(ev.delta || ''); break; }
    case 'TOOL_CALL_RESULT': { const s = step(run, ev.toolCallId); if (s) { s.result = String(ev.content || ''); if (s.status === 'running') s.status = 'done'; } break; }
    case 'TEXT_MESSAGE_CONTENT': run.text += String(ev.delta || ''); break;
    case 'RUN_STARTED': if (ev.threadId && ev.threadId !== 'assistant') run.conversation = String(ev.threadId); break;
    case 'RUN_FINISHED': run.status = 'finished'; break;
    case 'RUN_ERROR': run.status = 'error'; run.error = String(ev.message || 'The assistant failed.'); break;
  }
  return run;
}

/** What to tell the person while nothing has arrived yet. */
export function progressLabel(run) {
  if (run.status !== 'running') return '';
  if (run.approvals.some(a => a.state === 'waiting') || run.questions.some(q => q.state === 'waiting') || run.permissions.some(x => x.state === 'waiting')) return 'Waiting for your answer…';
  const open = run.steps.filter(s => s.status === 'running');
  if (open.length) return 'Looking up ' + open[open.length - 1].name + '…';
  return run.steps.length ? 'Writing the answer…' : 'Thinking…';
}

/** The run is over, however it ended: what it was still asking can no longer be answered. */
export function closeRun(run) {
  for (const x of [...run.questions, ...run.permissions, ...run.approvals]) if (x.state === 'waiting') x.state = 'expired';
}
