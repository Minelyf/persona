import { createContext, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { refreshDirectionTree } from "../../../lib/direction-tree";
import { refreshTodos } from "../../../lib/store";
import { reorganizeTodos, type TodoReorganizeRequest } from "../../../lib/todo-reorganize";
import { toast } from "../../../ui/atoms";

/** Tracks currently expanded & visibly mounted list row IDs while Batch Reorganize mode is active (#17696). */
interface ReorganizeVisibilityRegistry {
  register: (id: string) => () => void;
  currentIds: () => string[];
}

export const ReorganizeVisibilityContext = createContext<ReorganizeVisibilityRegistry | null>(null);

export interface TodoReorganizeSelection {
  selectedIds: ReadonlySet<string>;
  onToggle: (id: string) => void;
}

export function useTodoReorganize({
  visibleTodoIds, todosV2, calendarOn, requestMode,
}: {
  visibleTodoIds: ReadonlySet<string>;
  todosV2: boolean;
  calendarOn: boolean;
  requestMode: boolean;
}) {
  // Batch reorganize mode strictly gated behind todos_v2 (#14758); turning todos_v2 off or leaving list mode resets immediately.
  const [reorganizeMode, setReorganizeMode] = useState(false);
  const [reorganizeSelected, setReorganizeSelected] = useState<ReadonlySet<string>>(() => new Set());
  const [reorganizeSubmitting, setReorganizeSubmitting] = useState(false);
  const [reorganizeError, setReorganizeError] = useState<string | null>(null);
  const [reorganizeFeedback, setReorganizeFeedback] = useState<string | null>(null);

  const exitReorganizeMode = useCallback(() => {
    setReorganizeMode(false);
    setReorganizeSelected(new Set());
    setReorganizeError(null);
    setReorganizeFeedback(null);
  }, []);

  const toggleReorganizeMode = useCallback(() => {
    setReorganizeMode((on) => {
      if (on) {
        setReorganizeSelected(new Set());
        setReorganizeError(null);
        setReorganizeFeedback(null);
        return false;
      }
      setReorganizeError(null);
      setReorganizeFeedback(null);
      return true;
    });
  }, []);

  const toggleReorganizeSelect = useCallback((id: string) => {
    setReorganizeSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
    setReorganizeError(null);
  }, []);

  const clearReorganizeSelection = useCallback(() => {
    setReorganizeSelected(new Set());
    setReorganizeError(null);
  }, []);

  // Prune deleted to-dos from selection.
  useEffect(() => {
    if (reorganizeSelected.size === 0) return;
    let changed = false;
    const next = new Set<string>();
    for (const id of reorganizeSelected) {
      if (visibleTodoIds.has(id)) next.add(id);
      else changed = true;
    }
    if (changed) setReorganizeSelected(next);
  }, [reorganizeSelected, visibleTodoIds]);

  const applyReorganize = useCallback(async (req: TodoReorganizeRequest): Promise<boolean> => {
    setReorganizeSubmitting(true);
    setReorganizeError(null);
    setReorganizeFeedback(null);
    try {
      const res = await reorganizeTodos(req);
      await refreshTodos();
      if (req.direction_id !== undefined) {
        void refreshDirectionTree().catch(() => {});
      }
      setReorganizeSelected(new Set());
      const updatedCount = res.updated?.length ?? req.ids.length;
      const transferredCount = res.transferred_ids?.length ?? 0;
      setReorganizeFeedback(
        transferredCount > 0
          ? t("todos.reorganize_success_transferred", { count: updatedCount, transferred: transferredCount })
          : t("todos.reorganize_success", { count: updatedCount }),
      );
      return true;
    } catch (e) {
      setReorganizeError(errorText(e));
      return false;
    } finally {
      setReorganizeSubmitting(false);
    }
  }, []);

  const [renderedReorganizeIds, setRenderedReorganizeIds] = useState<string[]>([]);
  const mountedReorganizeCounts = useRef(new Map<string, number>());
  const reorganizeRegistry = useMemo<ReorganizeVisibilityRegistry | null>(() => {
    if (!reorganizeMode) return null;
    const sync = () => {
      const next = [...mountedReorganizeCounts.current.keys()];
      setRenderedReorganizeIds((prev) =>
        prev.length === next.length && prev.every((id, i) => id === next[i]) ? prev : next,
      );
    };
    return {
      register: (id: string) => {
        const counts = mountedReorganizeCounts.current;
        counts.set(id, (counts.get(id) ?? 0) + 1);
        sync();
        return () => {
          const n = (counts.get(id) ?? 0) - 1;
          if (n <= 0) counts.delete(id);
          else counts.set(id, n);
          sync();
        };
      },
      currentIds: () => [...mountedReorganizeCounts.current.keys()],
    };
  }, [reorganizeMode]);
  useEffect(() => {
    if (!reorganizeMode) {
      mountedReorganizeCounts.current.clear();
      setRenderedReorganizeIds((prev) => (prev.length === 0 ? prev : []));
    }
  }, [reorganizeMode]);
  const visibleReorganizeIds = reorganizeMode ? renderedReorganizeIds : [];
  const selectAllReorganize = useCallback(() => {
    const ids = reorganizeRegistry ? reorganizeRegistry.currentIds() : [];
    setReorganizeSelected(new Set(ids));
    setReorganizeError(null);
  }, [reorganizeRegistry]);

  // Immediately exit organize mode and clear selection if todos_v2 turns off or user leaves list view.
  useEffect(() => {
    if (reorganizeMode && (!todosV2 || calendarOn || requestMode)) {
      exitReorganizeMode();
    }
  }, [reorganizeMode, todosV2, calendarOn, requestMode, exitReorganizeMode]);

  const reorganizeProps = useMemo(
    () =>
      todosV2 && !calendarOn && !requestMode && reorganizeMode
        ? { selectedIds: reorganizeSelected, onToggle: toggleReorganizeSelect }
        : undefined,
    [todosV2, calendarOn, requestMode, reorganizeMode, reorganizeSelected, toggleReorganizeSelect],
  );

  return {
    reorganizeMode, toggleReorganizeMode, reorganizeRegistry, reorganizeProps,
    visibleReorganizeIds, reorganizeSelected, reorganizeSubmitting, reorganizeError, reorganizeFeedback,
    selectAllReorganize, clearReorganizeSelection, applyReorganize, exitReorganizeMode,
  };
}

// Single-item direction change from TodoDetail under todos_v2 (#15653).
export async function applyDetailReorganize(req: TodoReorganizeRequest): Promise<void> {
  const res = await reorganizeTodos(req);
  await refreshTodos();
  if (req.direction_id !== undefined) {
    void refreshDirectionTree().catch(() => {});
  }
  const updatedCount = res.updated?.length ?? req.ids.length;
  const transferredCount = res.transferred_ids?.length ?? 0;
  toast(
    transferredCount > 0
      ? t("todos.reorganize_success_transferred", { count: updatedCount, transferred: transferredCount })
      : t("todos.reorganize_success", { count: updatedCount }),
    "ok",
  );
}
