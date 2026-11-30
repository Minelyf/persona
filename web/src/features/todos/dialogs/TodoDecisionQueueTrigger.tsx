import { t } from "../../../i18n";
import type { Todo } from "../../../lib/todos";
import { Icon } from "../../../ui/icons";

export function TodoDecisionQueueTrigger({
  decisionQueueItems, setDecisionQueueOpen,
}: {
  decisionQueueItems: readonly Todo[];
  setDecisionQueueOpen: (open: boolean) => void;
}) {
  return (
    <div className="px-3 pb-2" data-testid="todos-decision-queue-strip">
      <button
        type="button"
        data-testid="todos-decision-queue-open"
        onClick={() => setDecisionQueueOpen(true)}
        className="touch-hit flex w-full items-center justify-between gap-2 rounded-control border border-attention/30 bg-field px-2.5 py-1.5 text-left text-submeta font-medium text-attention shadow-hairline transition-colors hover:bg-hover focus-visible:outline-2 focus-visible:outline-accent"
      >
        <span className="inline-flex min-w-0 items-center gap-1.5">
          <Icon name="hand" size={12} stroke={2.2} className="shrink-0" />
          <span className="truncate whitespace-nowrap">
            {t("todos.decision_queue_open", { count: decisionQueueItems.length })}
          </span>
        </span>
        <Icon name="chevron" size={11} className="shrink-0 -rotate-90" />
      </button>
    </div>
  );
}
