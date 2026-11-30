import { decisionDismissed } from "../../../lib/supervision";
import { openAsk, type Todo, type TodoAsk } from "../../../lib/todos";

export function decisionOptions(ask?: TodoAsk) {
  if (!Array.isArray(ask?.options)) return [];
  return ask.options.filter((option) => option && typeof option.label === "string" && option.label.trim());
}

/** Pending decision to-dos eligible for batch options or a shared reply. */
export function decisionQueueCandidates(todos: readonly Todo[]): Todo[] {
  return todos.filter((td) => {
    if (td.done_at || decisionDismissed(td)) return false;
    const ask = openAsk(td);
    return ask?.outcome === "decide" && !ask.questions?.length && decisionOptions(ask).length > 0;
  });
}
