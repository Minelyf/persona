import { Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { pref, setPref } from "../features/todos/preferences";
import { t } from "../i18n";
import { credentialOwner, subscribeCredentialOwner } from "../lib/api";
import { scoped, useScope } from "../lib/current-assistant";
import { lazyPage } from "../lib/lazy-page";
import { sameManager, useShownManager } from "../lib/manager-choice";
import { navigate, type Route } from "../lib/router";
import { useStore } from "../lib/store";
import { dayKey, isCalendarMode, parseDayKey, startOfDay, type CalendarMode } from "../lib/todo-calendar";
import { useTodoBoard, useTodoLookup } from "../lib/todo-owner-needs";
import { checksAsOpen } from "../lib/todo-triage";
import type { Todo } from "../lib/todos";
import { ONE_PANE, useMedia } from "../lib/viewport";
import { Button, cx, IconButton, Loading, toast } from "../ui/atoms";
import { scrollBehavior } from "../ui/stream/motion";
import { OfflineState, useShownOffline } from "./ManagerParts";
import { PageBoundary } from "./PageBoundary";
import { TodoCalendar } from "./TodoCalendar";

import { TodoDetail } from "../features/todos/detail/TodoDetail";
import { TodoDialogs } from "../features/todos/dialogs/TodoDialogs";
import { useTodoDialogs } from "../features/todos/dialogs/useTodoDialogs";
import { applyDetailReorganize, useTodoReorganize } from "../features/todos/dialogs/useTodoReorganize";
import { TodoList } from "../features/todos/list/TodoList";
import { useTodoList } from "../features/todos/list/useTodoList";
import { moveTodo, useTodoCompletion } from "../features/todos/todo-actions";
import { TodoViewHeader } from "../features/todos/TodoViewHeader";
import { calendarRoute, useTodoCalendarNavigation } from "../features/todos/useTodoCalendarNavigation";
import { useTodoProjection } from "../features/todos/useTodoProjection";
import { useTodoSeen } from "../features/todos/useTodoSeen";

/** What this browser was last on (#2029): the list or the calendar, the calendar's mode, and whether it shows done ones. */
const VIEW_KEY = "persona.todos.view";
const MODE_KEY = "persona.todos.calendar.mode";
const DONE_KEY = "persona.todos.calendar.showDone";
const CALENDAR_DAY_KEY = "persona.todos.calendar.day";

function boardRoute(id?: string, manager?: string): Route {
  return { name: "todos", view: "board", ...(id ? { id, manager } : {}) };
}

type TodosViewProps = {
  selectedId?: string;
  /** The calendar (#2029) or read-only progress board (#12713) rather than the list; calendar mode/day from the address. */
  view?: "list" | "calendar" | "board";
  mode?: CalendarMode;
  date?: string;
  onToggleSidebar?: () => void;
  manager?: string;
};

const DirectionDetail = lazyPage(() => import("../features/external-sources/DirectionDetail").then((m) => m.DirectionDetail), { listed: false });

export function TodosView({ directionId, ...props }: TodosViewProps & { directionId?: string }) {
  return directionId
    ? <PageBoundary page="direction-detail">
        <Suspense fallback={<Loading />}>
          <DirectionDetail id={directionId} manager={props.manager} onToggleSidebar={props.onToggleSidebar} />
        </Suspense>
      </PageBoundary>
    : <TodosWorkspace {...props} />;
}

function TodosWorkspace({
  selectedId,
  manager: selectedManager,
  view,
  mode: routeMode,
  date,
  onToggleSidebar,
}: TodosViewProps) {
  const owner = useSyncExternalStore(subscribeCredentialOwner, credentialOwner, credentialOwner);
  const repositoryManager = useShownManager();
  // with several assistants, the current one's to-dos (docs/assistant/managers.md "Clients"); a link to another assistant's
  // to-do still opens it, without switching
  const everyTodo = useStore((s) => s.todos);
  const scope = useScope();
  const assistant = useStore((s) => s.assistant);
  const todosV2 = assistant?.todos_v2 === true && sameManager(assistant.manager ?? repositoryManager, repositoryManager);
  const serverBoard = useTodoBoard(scope);
  const ownTodos = useMemo(() => scoped(everyTodo, scope), [everyTodo, scope]);
  const todos = useMemo(() => {
    if (selectedId && selectedManager) {
      const chosen = everyTodo.find((td) => td.id === selectedId && sameManager(td.manager, selectedManager));
      if (chosen && ownTodos.includes(chosen)) return ownTodos;
      const others = ownTodos.filter((td) => td.id !== selectedId);
      return chosen ? [...others, chosen] : others;
    }
    const linked = selectedId && !ownTodos.some((x) => x.id === selectedId) ? everyTodo.filter((x) => x.id === selectedId) : [];
    return linked.length ? [...ownTodos, ...linked] : ownTodos;
  }, [everyTodo, ownTodos, selectedId, selectedManager]);
  const todosLoaded = useStore((s) => s.todosLoaded);
  const todosError = useStore((s) => s.todosError);
  const todosSupported = useStore((s) => s.todosSupported);
  // the current assistant offline (several assistants): the hub's merged list leaves it out, so none here means it
  // couldn't answer; the page says so instead of the empty one
  const offline = useShownOffline();
  const machines = useStore((s) => s.machines);
  const interactions = useStore((s) => s.interactions);
  // its to-dos' Agents as the sidebar's badge reads them (lib/todo-owner-needs.ts): an open task's Agent outside the list's
  // window too, and a card answered here stops its agent's "Needs you" at once, not at the hub's next push (#4186)
  const lookup = useTodoLookup();
  const [activeId, setActiveId] = useState<string | undefined>(selectedId);
  const [showReleased, setShowReleased] = useState(false);
  // The calendar (#2029): the address says which mode and day; a click on its empty axis opens New To-Do due there.
  const calendarOn = view === "calendar";
  // Direct view switches draw immediately; the address then becomes authoritative again (including browser Back).
  const [boardOverride, setBoardOverride] = useState<boolean>();
  const boardOn = view === "board" || (!view && boardOverride === true);
  useEffect(() => setBoardOverride(undefined), [view]);
  const storedMode = pref(MODE_KEY);
  const calendarMode: CalendarMode = routeMode ?? (isCalendarMode(storedMode) ? storedMode : "week");
  const preferredDay = (todosV2 ? parseDayKey(pref(CALENDAR_DAY_KEY) ?? undefined) : undefined) ?? startOfDay(Date.now());
  const anchor = parseDayKey(date) ?? preferredDay;
  const listRoute = useCallback((id?: string, manager?: string): Route => ({
    name: "todos", ...(todosV2 && { view: "list" }), ...(id && { id, manager }),
  }), [todosV2]);
  const [calendarDone, setCalendarDone] = useState(() => pref(DONE_KEY) !== "0");
  // /todos with no view: the one this browser was last on
  useEffect(() => {
    if (view || selectedId) return;
    const saved = pref(VIEW_KEY);
    if (saved === "calendar") navigate(calendarRoute(calendarMode, preferredDay), true);
    else if (saved === "board") {
      setBoardOverride(true);
      navigate(boardRoute(), true);
    } else if (todosV2) navigate(listRoute(), true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedId, todosV2]);
  const showView = (next: "list" | "calendar" | "board") => {
    setBoardOverride(next === "board");
    setPref(VIEW_KEY, next);
    const manager = todosV2 ? selectedManager : undefined;
    navigate(next === "calendar" ? calendarRoute(calendarMode, preferredDay, selectedId, manager) : next === "board" ? boardRoute(selectedId, manager) : listRoute(selectedId, manager));
  };

  // Sync selectedId from URL; on Board, browser Back also closes the wide detail beside it.
  useEffect(() => {
    if (selectedId) setActiveId(selectedId);
    else if (boardOn) setActiveId(undefined);
  }, [selectedId, boardOn]);
  // A link to a to-do the list doesn't have (deleted, or an old link): said once, and the address loses it, so another
  // to-do is not shown under it (web usability audit item 42). Not while the list can't tell: the current assistant
  // offline (the merged list leaves its to-dos out) or a hub without to-dos (an empty list); the link is kept for later.
  const linkGone = todosLoaded && !todosError && todosSupported && !offline && Boolean(selectedId) && !todos.some((td) => td.id === selectedId);
  useEffect(() => {
    if (!linkGone) return;
    toast(t("not-found.todo_gone"));
    navigate(boardOn ? boardRoute() : calendarOn ? calendarRoute(calendarMode, anchor) : listRoute(), true);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once per link that is gone
  }, [linkGone]);

  const projection = useTodoProjection({ todos, serverBoard, boardOn, todosV2, assistant, lookup, owner, repositoryManager });
  const list = useTodoList({ todos, todosLoaded, todosV2, selectedId, repositoryManager, lookup, interactions, projection });
  const { requestMode, defaultTodo, clearBlockerFor } = list;
  const reorganize = useTodoReorganize({ visibleTodoIds: list.visibleTodoIds, todosV2, calendarOn, requestMode });
  const seen = useTodoSeen({ owner, todos, lookup, selectedId, boardOn, projection });

  // List and detail side by side (md and up, Tailwind's max-md: below it they take turns, as on a phone)
  const split = !useMedia(ONE_PANE);
  // Active selected todo
  const activeTodo = useMemo(() => {
    // taking turns, the open to-do is the address's: one left by Back stays closed, and a link opens its own at once
    const id = split ? activeId : selectedId;
    if (id) {
      const found = todos.find((t) => t.id === id);
      if (found) return found;
    }
    // taking turns, nothing is open until a row is: no first row stands in, marked current with its detail loading unseen
    if (requestMode || boardOn || !split) return undefined;
    return defaultTodo();
  }, [activeId, selectedId, todos, requestMode, boardOn, split, defaultTodo]);

  // The to-do open beside the calendar: the address's, while it is there.
  const selectedTodo = calendarOn && selectedId ? todos.find((td) => td.id === selectedId) : undefined;
  const { calendarPaneRef, calendarDetailRef, openFromCalendar, backToCalendar } = useTodoCalendarNavigation({
    calendarOn, selectedId, selectedManager, selectedTodo, calendarMode, anchor, todosV2,
  });

  // Active agents of current selected todo
  const activeAgents = useMemo(() => {
    return (activeTodo?.agents ?? []).filter((a) => !a.released_at);
  }, [activeTodo]);

  const releasedAgents = useMemo(() => {
    return (activeTodo?.agents ?? []).filter((a) => a.released_at);
  }, [activeTodo]);

  // Narrow (< md): the list and a todo's detail take turns, as on a phone (iOS pushes TodoDetailView). The URL's ?id=
  // says a todo was opened; back goes to the list.
  const detailOnNarrow = Boolean(selectedId && todos.some((t) => t.id === selectedId));
  // The id a row click in this page pushed (/todos → /todos?id=…). Back from that detail pops the entry, as iOS pops
  // its NavigationStack, so the browser's Back does not return to the detail just left; a deep link replaces instead.
  const pushedId = useRef<string | undefined>(undefined);
  const listColumn = useRef<HTMLDivElement>(null);
  const listBox = useRef<HTMLDivElement>(null);
  const detailColumn = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (detailColumn.current) detailColumn.current.scrollTop = 0;
  }, [activeTodo?.id, activeTodo?.manager]);
  // The to-do a row opened and where the list was scrolled then: on a phone's width the list is hidden under the
  // detail, and the focus on its row goes with it (audit item 74).
  const fromList = useRef<{ id: string; top: number } | undefined>(undefined);
  // stable across pushes, so the memoized rows keep the same props
  const openFromList = useCallback(
    (id: string) => {
      setActiveId(id);
      if (id === selectedId) return; // already this entry (a deep link stays a deep link)
      pushedId.current = id;
      fromList.current = { id, top: listBox.current?.scrollTop ?? 0 };
      navigate(boardOn ? boardRoute(id) : listRoute(id));
    },
    [selectedId, boardOn, listRoute],
  );
  const scrollRowIntoView = useCallback((id: string) => {
    const run = () => {
      const box = listBox.current;
      if (!box) return;
      const target = [...box.querySelectorAll<HTMLElement>("[data-todo]")].find((el) => el.dataset.todo === id);
      target?.scrollIntoView?.({ behavior: scrollBehavior(), block: "nearest" });
    };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(run);
    else run();
  }, []);
  // Ensure deep-linked todos (e.g. from Overview into a folded child or folded group) scroll into view once expanded.
  useEffect(() => {
    if (!selectedId || calendarOn || boardOn || requestMode) return;
    if (pushedId.current === selectedId) return;
    scrollRowIntoView(selectedId);
  }, [selectedId, calendarOn, boardOn, requestMode, scrollRowIntoView]);
  const openPrerequisiteTodo = useCallback((todoId: string) => {
    clearBlockerFor(todoId);
    openFromList(todoId);
    scrollRowIntoView(todoId);
  }, [clearBlockerFor, openFromList, scrollRowIntoView]);
  const focusDetailPane = useCallback(
    (id: string) => {
      openFromList(id);
      const focusTarget = () => {
        const col = detailColumn.current;
        if (!col) return;
        const target =
          col.querySelector<HTMLElement>('[data-testid="todo-detail-title"]') ??
          col.querySelector<HTMLElement>('input[type="text"], textarea, button:not([disabled])');
        target?.focus();
      };
      if (typeof requestAnimationFrame === "function") requestAnimationFrame(focusTarget);
      else focusTarget();
    },
    [openFromList],
  );
  const backToList = () => {
    if (selectedId && pushedId.current === selectedId) {
      pushedId.current = undefined;
      history.back();
    } else navigate(boardOn ? boardRoute() : listRoute(), true);
  };
  const back = useRef(backToList);
  back.current = backToList;
  // On a phone's width a to-do opened from the list takes the focus to the detail's Back, as a page pushed on iOS
  // does; back on the list (Back, Esc, the browser's Back), the list is scrolled where it was and the focus is on that
  // to-do's row again. Side by side, the focus stays on the row and nothing moves.
  // A to-do shown over the hidden list, a deep link's too: back on the list, the focus goes to its row, not the page.
  const shownOverList = useRef<string | undefined>(undefined);
  useLayoutEffect(() => {
    const list = listColumn.current;
    if (!list) return;
    const from = fromList.current;
    if (detailOnNarrow) {
      const hidden = !list.getClientRects().length;
      shownOverList.current = hidden ? selectedId : undefined;
      if (!from || selectedId !== from.id) return;
      if (!hidden) fromList.current = undefined;
      else detailColumn.current?.querySelector<HTMLElement>("[data-testid=todos-back] button")?.focus();
      return;
    }
    const id = from?.id ?? shownOverList.current;
    fromList.current = undefined;
    shownOverList.current = undefined;
    if (from && listBox.current) listBox.current.scrollTop = from.top;
    if (id) {
      const row = [...list.querySelectorAll<HTMLElement>("[data-todo]")].find((el) => el.dataset.todo === id);
      (row?.querySelector<HTMLElement>("[data-testid=todo-row-open]") ?? row)?.focus();
    }
  }, [detailOnNarrow, selectedId]);
  // Esc on a phone's width goes back to the list, as Back does; a dialog or a menu over the page and a field being
  // edited keep it.
  useEffect(() => {
    if (!detailOnNarrow) return;
    const onKey = (e: KeyboardEvent) => {
      const list = listColumn.current;
      if (e.key !== "Escape" || e.defaultPrevented || e.isComposing || e.keyCode === 229 || !list || list.getClientRects().length) return;
      if ([...document.querySelectorAll("[role=menu],[role=dialog],[role=alertdialog]")].some((el) => !el.closest("[data-closing],[inert]")) || (e.target as Element | null)?.closest?.("input,textarea,select,[contenteditable=true]")) return;
      e.preventDefault();
      back.current();
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, [detailOnNarrow]);

  // "By request" and Board: the detail closes and the graph or board has the page again
  const closeDetail = () => {
    setActiveId(undefined);
    navigate(boardOn ? boardRoute() : listRoute(), true);
  };

  const dialogs = useTodoDialogs({
    todos, owner, activeTodo, todosV2, boardOn, calendarOn, requestMode,
    projectedNeeds: projection.projectedNeeds,
    todosById: projection.todosById,
    waiting: list.triageAll.sections.waiting,
    onDeleted: (id) => {
      // A row's menu can delete a different to-do while the open detail stays in view.
      if (id === activeTodo?.id || id === selectedId) {
        setActiveId(undefined);
        pushedId.current = undefined;
        // Replace the entry so Back doesn't reopen the deleted to-do.
        navigate(boardOn ? boardRoute() : calendarOn ? calendarRoute(calendarMode, anchor) : listRoute(), true);
      }
    },
  });
  const toggleDone = useTodoCompletion(owner, dialogs.setReportingConcern);
  const { sectionOf, todosById, resolveDirection, reorganizeDirections, mergeTrainByTodo } = projection;
  const openNew = () => dialogs.openNew(calendarOn ? { day: anchor } : undefined);

  function renderDetail(todo: Todo, onOpenTodo: (id: string) => void) {
    return (
      <TodoDetail
        key={`${owner}/${todo.manager}/${todo.id}`}
        owner={owner}
        todo={todo}
        activeAgents={calendarOn ? (todo.agents ?? []).filter((agent) => !agent.released_at) : activeAgents}
        releasedAgents={calendarOn ? (todo.agents ?? []).filter((agent) => agent.released_at) : releasedAgents}
        lookup={lookup}
        machines={machines}
        interactions={interactions}
        showReleased={showReleased}
        onToggleReleased={() => setShowReleased((v) => !v)}
        open={checksAsOpen(todo, sectionOf.get(todo.id))}
        onToggleDone={(open) => toggleDone(todo, open)}
        onToggleSubtaskDone={(child, open) => toggleDone(child, open)}
        onOpenHandover={() => dialogs.openHandover()}
        onOpenTodo={onOpenTodo}
        onDeleteClick={() => dialogs.askDelete(todo.id)}
        todosV2={todosV2}
        allTodos={todosV2 ? todos : undefined}
        parentTodo={todosV2 && todo.part_of ? todosById.get(todo.part_of) : undefined}
        childTodos={todosV2 ? todos.filter((td) => td.part_of === todo.id) : undefined}
        effectiveDirection={todosV2 ? resolveDirection?.(todo) : undefined}
        resolveChildDirection={resolveDirection}
        directions={todosV2 ? reorganizeDirections : undefined}
        onReorganizeDirection={todosV2 ? applyDetailReorganize : undefined}
        onUnseen={todosV2 ? seen.markDecidedUnseen : undefined}
        mergeTrainBadge={mergeTrainByTodo?.[todo.id]}
      />
    );
  }

  return (
    <div className="flex h-full flex-col bg-surface">
      <TodoViewHeader
        onToggleSidebar={onToggleSidebar}
        todosV2={todosV2}
        boardOn={boardOn}
        calendarOn={calendarOn}
        todos={todos}
        todosLoaded={todosLoaded}
        todosError={todosError}
        repositoryManager={repositoryManager}
        model={list}
        projection={projection}
        showView={showView}
        openNew={openNew}
      />
      {calendarOn && offline && todosLoaded && todos.length === 0 ? (
        <div className="flex min-h-0 flex-1 items-start justify-center bg-page">
          <OfflineState offline={offline} className="py-14" />
        </div>
      ) : calendarOn ? (
        <div className="@container relative flex min-h-0 flex-1">
          <div ref={calendarPaneRef} className={cx("flex min-h-0 min-w-0 flex-1 flex-col bg-page", selectedTodo && "@max-[60rem]:hidden")}>
            <TodoCalendar
              todos={list.calendarTodos}
              lookup={lookup}
              mode={calendarMode}
              anchor={anchor}
              showDone={calendarDone}
              todosV2={todosV2}
              selectedId={selectedId}
              onMode={(m, day) => {
                setPref(MODE_KEY, m);
                if (todosV2) setPref(CALENDAR_DAY_KEY, dayKey(day ?? anchor));
                navigate(calendarRoute(m, day ?? anchor, selectedId, todosV2 ? selectedManager : undefined));
              }}
              onAnchor={(day) => {
                if (todosV2) setPref(CALENDAR_DAY_KEY, dayKey(day));
                navigate(calendarRoute(calendarMode, day, selectedId, todosV2 ? selectedManager : undefined), true);
              }}
              onShowDone={(on) => {
                setPref(DONE_KEY, on ? "1" : "0");
                setCalendarDone(on);
              }}
              onOpen={openFromCalendar}
              onAdd={dialogs.openNew}
              onShowList={() => showView("list")}
              onMove={moveTodo}
            />
          </div>
          {selectedTodo && (
            <div ref={calendarDetailRef} data-testid="todo-calendar-detail" className="flex min-h-0 w-full flex-col overflow-y-auto border-line @min-[60rem]:w-[440px] @min-[60rem]:shrink-0 @min-[60rem]:border-l">
              <div className="flex shrink-0 items-center justify-between px-2 pt-2">
                <Button tone="quiet" icon="chevronLeft" testId="todo-calendar-back" onClick={backToCalendar} className="@min-[60rem]:hidden">
                  {t("todos.calendar_back")}
                </Button>
                <IconButton icon="x" label={t("todos.calendar_close")} onClick={() => navigate(calendarRoute(calendarMode, anchor, undefined, todosV2 ? selectedManager : undefined))} className="ml-auto hidden @min-[60rem]:inline-flex" />
              </div>
              {renderDetail(selectedTodo, openFromCalendar)}
            </div>
          )}
        </div>
      ) : (
        // Main Split Layout: Left List & Right Detail
        <div className={cx("flex min-h-0 flex-1", boardOn && "@container relative")}>
          {/* Left Column: Todo List */}
          <div
            ref={listColumn}
            data-testid="todos-list-column"
            data-narrow-hidden={detailOnNarrow || undefined}
            // the edge parts the list from the detail beside it; on a phone the list is the whole page and has none
            className={cx(
              "flex w-full flex-col border-line",
              boardOn
                ? cx("min-w-0 flex-1", activeTodo && "@max-[60rem]:hidden @min-[60rem]:border-r")
                : requestMode
                  ? cx("min-w-0 md:flex-1", activeTodo && "md:border-r")
                  : todosV2
                    ? "shrink-0 md:w-[clamp(280px,34%,368px)] md:border-r"
                    : "shrink-0 md:w-[380px] lg:w-[400px] md:border-r",
              !boardOn && detailOnNarrow && "max-md:hidden",
            )}
          >
            <TodoList
              model={list}
              projection={projection}
              reorganize={reorganize}
              seen={seen}
              todos={todos}
              todosLoaded={todosLoaded}
              todosError={todosError}
              todosV2={todosV2}
              offline={offline}
              boardOn={boardOn}
              calendarOn={calendarOn}
              split={split}
              activeId={activeTodo?.id}
              listBox={listBox}
              lookup={lookup}
              machines={machines}
              decisionQueueItems={dialogs.decisionQueueItems}
              setDecisionQueueOpen={dialogs.setDecisionQueueOpen}
              openFromList={openFromList}
              openPrerequisiteTodo={openPrerequisiteTodo}
              focusDetailPane={focusDetailPane}
              openRowMenu={dialogs.openRowMenu}
              toggleDone={toggleDone}
              onNew={() => dialogs.setNewOpen(true)}
            />
          </div>

          {/* Right Column: Todo Detail */}
          <div
            ref={detailColumn}
            data-testid="todos-detail-column"
            data-narrow-shown={detailOnNarrow || undefined}
            className={cx(
              "min-h-0 flex-1 flex-col overflow-y-auto",
              boardOn
                ? activeTodo
                  ? "flex w-full @min-[60rem]:w-[440px] @min-[60rem]:flex-none @min-[72rem]:w-[520px]"
                  : "hidden"
                : requestMode
                  ? cx(activeTodo ? "md:flex" : "md:hidden", "md:w-[440px] md:flex-none lg:w-[520px]", detailOnNarrow ? "flex" : "hidden")
                  : cx("md:flex", detailOnNarrow ? "flex" : "hidden"),
            )}
          >
            {boardOn && activeTodo && (
              <div className="flex shrink-0 items-center justify-between px-2 pt-2">
                <div className="@min-[60rem]:hidden" data-testid="todos-back">
                  <Button tone="quiet" icon="chevronLeft" onClick={backToList}>
                    {t("todos.back_to_list")}
                  </Button>
                </div>
                <IconButton icon="x" label={t("todos.calendar_close")} onClick={closeDetail} className="ml-auto hidden @min-[60rem]:inline-flex" />
              </div>
            )}
            {requestMode && (
              <div className="hidden shrink-0 justify-end px-2 pt-2 md:flex">
                <IconButton icon="x" label={t("todos.calendar_close")} onClick={closeDetail} />
              </div>
            )}
            {!boardOn && detailOnNarrow && (
              <div className="flex shrink-0 items-center px-2 pt-2 md:hidden" data-testid="todos-back">
                <Button tone="quiet" icon="chevronLeft" onClick={backToList}>
                  {t("todos.back_to_list")}
                </Button>
              </div>
            )}
            {/* taking turns, the detail is there only while shown: a to-do opened before and left keeps no hidden page */}
            {activeTodo && (split || detailOnNarrow) ? (
              renderDetail(activeTodo, openFromList)
            ) : (
              <div className="flex flex-1 items-center justify-center text-[13px] text-ink-3">
                {t("todos.pick_hint")}
              </div>
            )}
          </div>
        </div>
      )}
      <TodoDialogs
        dialogs={dialogs}
        owner={owner}
        repositoryManager={repositoryManager}
        todosV2={todosV2}
        todos={todos}
        machines={machines}
        projection={projection}
        seen={seen}
        openFromList={openFromList}
        toggleDone={toggleDone}
        onCreated={setActiveId}
      />
    </div>
  );
}

export { ReviewChecklist } from "./assistant/ReviewChecklist";
export { localParts, safeISO, validDay } from "../features/todos/date-fields";
export { HandoverDialog } from "../features/todos/dialogs/lazy-dialogs";
export { HeldForBriefing } from "../features/todos/detail/HeldForBriefing";
export { activeBlockerLink, validateExternalPRUrl } from "../features/todos/detail/blocker-links";
export { todoRowView, type TodoRowView } from "../features/todos/list/todo-row-view";
