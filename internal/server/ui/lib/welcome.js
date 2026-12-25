// Forgeline web console: what the assistant's welcome panel promises. It has to be true for how the chat is set now, so it
// follows Full control (design note 071), autopilot (note 052) and plan mode. Pure, so it runs under Node in tests.

/** The note under the heading and the rows of the welcome panel: {note, rows: [[icon, title, text]]}. */
export function welcome({ label, full, autopilot, plan }) {
  const sees = 'I can see ' + label + ' and what your role can see.';
  const explain = ['search', 'Explain', 'Why a run failed, what is running in your cloud, what needs attention.'];
  const note = full
    ? sees + ' Allow all is on, so I can also read secrets and stored data. What I read goes to the model and stays in this chat.'
    : sees + ' I never see secret values.';
  if (plan) return { note, rows: [explain, ['flow', 'Plan', 'Plan only is on: I look and say what I would do, and change nothing.']] };
  if (full) {
    return { note, rows: [explain,
      ['flow', 'Do', 'I carry out the task without asking, including AWS changes on any connected account, protected ones too.'],
      ['shield', 'Still asks', 'Deleting or destroying asks you once, and your permission rules still apply.']] };
  }
  if (autopilot) {
    return { note, rows: [explain,
      ['flow', 'Prepare', 'Pipelines, runs and environments. Autopilot is on, so most of these run without waiting for you.'],
      ['shield', 'Change', 'On an account you marked for it, I make most changes without asking. On every other account a change is a proposal that an administrator approves.']] };
  }
  return { note, rows: [explain,
    ['flow', 'Prepare', 'Pipelines, runs and environments. Nothing happens until you press Confirm.'],
    ['shield', 'Change', 'On an account you marked for it, I show you the exact command and wait for your yes. On every other account a change is a proposal that an administrator approves.']] };
}
