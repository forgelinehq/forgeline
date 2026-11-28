// What a waiting run asks, answered from its card.

export const MAX_ANSWER = 1000;

/** Changes when the run asks something else, so a half-typed answer survives the card redrawing itself. */
export const askKey = (a) => a ? JSON.stringify([a.run, a.node || '', a.visit || 0, a.stage ?? -1, a.may]) : '';

/** The request that answers ask: it names the question or stage, so a late click cannot answer a later one. */
export function askRequest(ask, answer) {
  const run = '/v1/ai/workflow-runs/' + encodeURIComponent(ask.run);
  if (ask.stage != null) return { path: run + '/release?stage=' + ask.stage };
  return { path: run + '/answer', body: { answer, node: ask.node, visit: ask.visit } };
}
