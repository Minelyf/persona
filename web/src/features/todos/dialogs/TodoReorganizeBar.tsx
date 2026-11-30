import { BatchReorganizeBar } from "../../../components/BatchReorganizeBar";
import type { ReorganizeDirectionOption } from "../../../lib/todo-reorganize";
import type { Todo } from "../../../lib/todos";

import type { useTodoReorganize } from "./useTodoReorganize";

export function TodoReorganizeBar({
  todos, reorganizeDirections, reorganize,
}: {
  todos: Todo[];
  reorganizeDirections: readonly ReorganizeDirectionOption[];
  reorganize: ReturnType<typeof useTodoReorganize>;
}) {
  const {
    visibleReorganizeIds, reorganizeSelected, reorganizeSubmitting, reorganizeError, reorganizeFeedback,
    selectAllReorganize, clearReorganizeSelection, applyReorganize, exitReorganizeMode,
  } = reorganize;
  return (
    <BatchReorganizeBar
      todos={todos}
      visibleIds={visibleReorganizeIds}
      selectedIds={reorganizeSelected}
      directions={reorganizeDirections}
      submitting={reorganizeSubmitting}
      error={reorganizeError}
      feedback={reorganizeFeedback}
      onSelectAll={selectAllReorganize}
      onClearSelection={clearReorganizeSelection}
      onApply={applyReorganize}
      onExit={exitReorganizeMode}
    />
  );
}
