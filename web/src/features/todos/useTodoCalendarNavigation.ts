import { useCallback, useEffect, useLayoutEffect, useRef } from "react";
import type { Route } from "../../lib/router";
import { navigate } from "../../lib/router";
import { dayKey, type CalendarMode } from "../../lib/todo-calendar";
import { type Todo } from "../../lib/todos";

import { hasOpenOverlayModal, isEditableTarget } from "./keyboard";

/** The calendar's address: its mode, the day it shows, the to-do open beside it. */
export function calendarRoute(mode: CalendarMode, day: number, id?: string, manager?: string): Route {
  return { name: "todos", view: "calendar", mode, date: dayKey(day), ...(id ? { id, manager } : {}) };
}

export function useTodoCalendarNavigation({
  calendarOn, selectedId, selectedManager, selectedTodo, calendarMode, anchor, todosV2,
}: {
  calendarOn: boolean;
  selectedId?: string;
  selectedManager?: string;
  selectedTodo?: Todo;
  calendarMode: CalendarMode;
  anchor: number;
  todosV2: boolean;
}) {
  const calendarPaneRef = useRef<HTMLDivElement>(null);
  const calendarDetailRef = useRef<HTMLDivElement>(null);
  const pushedCalendarId = useRef<string | undefined>(undefined);
  const calendarReturnId = useRef<string | undefined>(undefined);
  const openFromCalendar = useCallback(
    (id: string) => {
      pushedCalendarId.current = id;
      calendarReturnId.current = id;
      navigate(calendarRoute(calendarMode, anchor, id, todosV2 ? selectedManager : undefined));
    },
    [calendarMode, anchor, todosV2, selectedManager],
  );
  const backToCalendar = useCallback(() => {
    if (selectedId && pushedCalendarId.current === selectedId) {
      pushedCalendarId.current = undefined;
      history.back();
    } else {
      navigate(calendarRoute(calendarMode, anchor, undefined, todosV2 ? selectedManager : undefined), true);
    }
  }, [selectedId, calendarMode, anchor, todosV2, selectedManager]);
  const backCalendarRef = useRef(backToCalendar);
  backCalendarRef.current = backToCalendar;
  useLayoutEffect(() => {
    if (!calendarOn) return;
    const pane = calendarPaneRef.current;
    if (!pane) return;
    if (selectedTodo) {
      const hidden = !pane.getClientRects().length;
      if (hidden) {
        calendarReturnId.current = selectedTodo.id;
        calendarDetailRef.current?.querySelector<HTMLElement>('[data-testid="todo-calendar-back"]')?.focus();
      }
      return;
    }
    const id = calendarReturnId.current;
    calendarReturnId.current = undefined;
    if (id) {
      const entry = [...pane.querySelectorAll<HTMLElement>('[data-testid="todo-calendar-entry"]')].find((el) => el.dataset.todoId === id);
      entry?.focus();
    }
  }, [calendarOn, selectedTodo]);
  useEffect(() => {
    if (!calendarOn || !selectedTodo) return;
    const onKey = (e: KeyboardEvent) => {
      const pane = calendarPaneRef.current;
      if (e.key !== "Escape" || e.defaultPrevented || e.isComposing || e.keyCode === 229 || !pane || pane.getClientRects().length) return;
      if (hasOpenOverlayModal() || isEditableTarget(e.target)) return;
      e.preventDefault();
      backCalendarRef.current();
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, [calendarOn, selectedTodo]);

  return { calendarPaneRef, calendarDetailRef, openFromCalendar, backToCalendar };
}
