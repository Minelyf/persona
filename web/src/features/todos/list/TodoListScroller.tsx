import { useCallback, useEffect, type ReactNode, type RefObject } from "react";
import { useScrollMemory } from "../../../lib/scroll-memory";
import { scrollBehavior } from "../../../ui/stream/motion";

import { hasOpenOverlayModal, isEditableTarget } from "../keyboard";

/** The list's scroller: restores scroll position on return (audit item 88) and provides roving keyboard triage
 *  (ArrowUp/ArrowDown/j/k + Enter) across visible todo rows (#18345). */
export function TodoListScroller({
  box,
  children,
  activeId,
  syncOnMove = false,
  enableKeyboardTriage = false,
  onNavigate,
  onFocusDetail,
}: {
  box: RefObject<HTMLDivElement | null>;
  children: ReactNode;
  activeId?: string;
  syncOnMove?: boolean;
  enableKeyboardTriage?: boolean;
  onNavigate?: (id: string) => void;
  onFocusDetail?: (id: string) => void;
}) {
  useScrollMemory(box, "/todos");

  const handleTriageKey = useCallback(
    (e: KeyboardEvent, allowGlobalBody: boolean) => {
      if (!enableKeyboardTriage) return;
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || e.isComposing || e.keyCode === 229) return;
      if (isEditableTarget(e.target) || hasOpenOverlayModal()) return;
      const container = box.current;
      if (!container) return;

      const key = e.key;
      const isNext = key === "ArrowDown" || key === "j" || key === "J";
      const isPrev = key === "ArrowUp" || key === "k" || key === "K";
      const isEnter = key === "Enter";
      if (!isNext && !isPrev && !isEnter) return;

      const targetEl = e.target instanceof HTMLElement ? e.target : null;
      const insideList = Boolean(targetEl && container.contains(targetEl));
      if (!insideList) {
        if (!allowGlobalBody) return;
        // Global j/k only when focus is not inside another interactive widget
        if (!(key === "j" || key === "J" || key === "k" || key === "K")) return;
        if (targetEl && targetEl !== document.body && targetEl !== document.documentElement) return;
      }

      if (isEnter) {
        if (!insideList || !syncOnMove || !onFocusDetail) return;
        const openBtn = targetEl?.closest<HTMLElement>('[data-testid="todo-row-open"]');
        const rowId = openBtn?.closest<HTMLElement>("[data-todo]")?.dataset.todo;
        if (!rowId) return;
        e.preventDefault();
        onFocusDetail(rowId);
        return;
      }

      const rowButtons = [...container.querySelectorAll<HTMLButtonElement>('[data-todo] [data-testid="todo-row-open"]')];
      if (rowButtons.length === 0) return;

      const focusedIdx = targetEl
        ? rowButtons.findIndex((btn) => btn === targetEl || btn.closest("[data-todo]") === targetEl.closest("[data-todo]"))
        : -1;
      const activeIdx =
        focusedIdx >= 0
          ? focusedIdx
          : activeId
            ? rowButtons.findIndex((btn) => btn.closest<HTMLElement>("[data-todo]")?.dataset.todo === activeId)
            : -1;

      const nextIdx = isNext
        ? activeIdx < 0
          ? 0
          : Math.min(rowButtons.length - 1, activeIdx + 1)
        : activeIdx < 0
          ? rowButtons.length - 1
          : Math.max(0, activeIdx - 1);

      const nextBtn = rowButtons[nextIdx];
      const nextId = nextBtn?.closest<HTMLElement>("[data-todo]")?.dataset.todo;
      if (!nextBtn || !nextId) return;

      e.preventDefault();
      nextBtn.focus();
      nextBtn.closest<HTMLElement>("[data-todo]")?.scrollIntoView?.({ behavior: scrollBehavior(), block: "nearest" });
      if (syncOnMove && onNavigate && nextId !== activeId) {
        onNavigate(nextId);
      }
    },
    [enableKeyboardTriage, box, activeId, syncOnMove, onNavigate, onFocusDetail],
  );

  useEffect(() => {
    if (!enableKeyboardTriage) return;
    const onWindowKey = (e: KeyboardEvent) => handleTriageKey(e, true);
    window.addEventListener("keydown", onWindowKey);
    return () => window.removeEventListener("keydown", onWindowKey);
  }, [enableKeyboardTriage, handleTriageKey]);

  return (
    <div
      ref={box}
      data-testid="todos-list-scroller"
      onKeyDown={(e) => handleTriageKey(e.nativeEvent, false)}
      className="min-h-0 flex-1 overflow-y-auto px-2 pb-4"
    >
      {children}
    </div>
  );
}
