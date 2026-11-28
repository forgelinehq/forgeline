import { h, mount, errorBox, notice } from './dom.js';
import { post } from './api.js';
import { askRequest, MAX_ANSWER } from './runask.js';

/** The question a run waits at, with the buttons that answer it for someone who may. */
export function runAskView(ask) {
  const said = h('div', { 'aria-live': 'polite' });
  const box = h('div', { class: 'space-y-2', 'data-run-ask': '' });
  const send = async (answer) => {
    const controls = box.querySelectorAll('button, textarea');
    controls.forEach(c => { c.disabled = true; });
    const r = askRequest(ask, answer);
    try {
      await post(r.path, r.body);
      mount(box, h('div', { class: 'muted', role: 'status' }, ask.stage != null ? 'You released it.' : 'You answered: ' + answer));
    } catch (e) {
      controls.forEach(c => { c.disabled = false; });
      mount(said, errorBox(e.message));
    }
  };
  const button = (label, answer, cls) => h('button', { type: 'button', class: cls + ' btn-sm', 'data-run-answer': answer, onclick: () => send(answer) }, label);
  let how;
  if (!ask.may) how = h('div', {}, 'Waiting: ' + ask.who + '.');
  else if (ask.stage != null) how = h('div', { class: 'flex gap-2' }, button('Release this stage', 'release', 'btn-primary'));
  else if (ask.choices?.length) how = h('div', { class: 'flex flex-wrap gap-2' }, ask.choices.map(c => button(c, c, 'btn-secondary')));
  else {
    const text = h('textarea', { class: 'input w-full text-sm', rows: '2', maxlength: String(MAX_ANSWER), 'aria-label': 'Your answer' });
    how = h('div', { class: 'space-y-2' }, text, h('button', { type: 'button', class: 'btn-primary btn-sm', 'data-run-answer': '', onclick: () => { if (text.value.trim()) send(text.value.trim()); } }, 'Answer'));
  }
  mount(box, notice('warn', h('div', { class: 'space-y-2' }, h('div', { class: 'whitespace-pre-wrap break-words font-medium' }, ask.question), how, said)));
  return box;
}
