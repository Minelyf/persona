import { t } from "../../../i18n";
import type { Todo } from "../../../lib/todos";
import { cx } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";

import type { TodoReorganizeSelection } from "../dialogs/useTodoReorganize";
import { ClosedHistoryMore } from "./ClosedHistoryMore";
import type { TodoRowMenuOpener } from "./list-types";
import { TodoListItem } from "./TodoListItem";
import type { useTodoList } from "./useTodoList";

export function TodoListHistory({
  model, todosById, todosV2, activeId, reorganizeProps, openFromList, toggleDone, openRowMenu,
}: {
  model: ReturnType<typeof useTodoList>;
  todosById: ReadonlyMap<string, Todo>;
  todosV2: boolean;
  activeId?: string;
  reorganizeProps?: TodoReorganizeSelection;
  openFromList: (id: string) => void;
  toggleDone: (todo: Todo, open?: boolean) => void;
  openRowMenu: TodoRowMenuOpener;
}) {
  const {
    grouping, views, closedHistory, hasOlderClosed, hasCompleted, completedCount, cancelledCount,
    doneOpen, cancelledOpen, directionDoneFold, doneFoldRef, setDoneDirectionOpen, setShowDone, setShowCancelled,
    activeDoneDirection, completedDirectionBuckets, setDoneDirectionFilter, filteredCompleted, filteredCancelled,
  } = model;

  return (
    <>
      {/* Completed Fold */}
      {(hasCompleted || hasOlderClosed) && (
        <div ref={doneFoldRef} className="mt-2 border-t border-line/60 pt-2">
          <button
            type="button"
            data-testid="todos-done-fold"
            aria-expanded={doneOpen}
            onClick={() => {
              if (!doneOpen && closedHistory.hasMore) closedHistory.onLoad();
              if (directionDoneFold) setDoneDirectionOpen(doneOpen ? "0" : "1");
              else setShowDone((v) => !v);
            }}
            className="flex h-8 w-full items-center justify-between rounded-control px-2.5 text-[12px] whitespace-nowrap text-ink-3 transition-colors hover:bg-hover hover:text-ink-2"
          >
            <span>{t("todos.done_section", { count: completedCount })}</span>
            <Icon
              name="chevron"
              size={12}
              className={cx("transition-transform duration-200", doneOpen ? "rotate-180" : "")}
            />
          </button>
          {doneOpen && (
            <div className="flex flex-col gap-1 pt-1">
              {todosV2 && grouping === "direction" && completedDirectionBuckets.length > 0 ? (
                <>
                  <div
                    role="group"
                    aria-label={t("todos.done_direction_filter_label")}
                    data-testid="todos-done-direction-filters"
                    className="flex flex-wrap items-center gap-1 px-1 pb-1"
                  >
                    <button
                      type="button"
                      data-testid="todos-done-direction-chip"
                      data-direction-id="all"
                      aria-pressed={activeDoneDirection === null}
                      onClick={() => setDoneDirectionFilter(null)}
                      className={cx(
                        "touch-hit inline-flex h-6 max-w-full shrink-0 items-center gap-1 rounded-full px-2 text-submeta whitespace-nowrap tabular-nums transition-colors focus-visible:outline-2 focus-visible:outline-accent",
                        activeDoneDirection === null
                          ? "bg-ink font-medium text-surface"
                          : "bg-inset text-ink-2 hover:bg-hover hover:text-ink",
                      )}
                    >
                      <span>{t("todos.filter_all")}</span>
                      <span className={cx("shrink-0", activeDoneDirection === null ? "text-surface" : "text-ink-3")}>{" · "}{completedCount}</span>
                    </button>
                    {completedDirectionBuckets.map((bucket) => {
                      const selected = activeDoneDirection === bucket.id;
                      return (
                        <button
                          key={bucket.id}
                          type="button"
                          data-testid="todos-done-direction-chip"
                          data-direction-id={bucket.id}
                          aria-pressed={selected}
                          title={`${bucket.label} · ${bucket.count}`}
                          onClick={() => setDoneDirectionFilter(selected ? null : bucket.id)}
                          className={cx(
                            "touch-hit inline-flex h-6 max-w-36 shrink-0 items-center gap-1 rounded-full px-2 text-submeta whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-accent",
                            selected
                              ? "bg-ink font-medium text-surface"
                              : "bg-inset text-ink-2 hover:bg-hover hover:text-ink",
                          )}
                        >
                          <span className="truncate">{bucket.label}</span>
                          <span className={cx("shrink-0 tabular-nums", selected ? "text-surface" : "text-ink-3")}>{" · "}{bucket.count}</span>
                        </button>
                      );
                    })}
                  </div>
                  {activeDoneDirection === null ? (
                    completedDirectionBuckets.filter((bucket) => bucket.todos.length > 0).map((bucket) => (
                      <div
                        key={bucket.id}
                        data-testid="todos-done-direction-group"
                        data-direction-id={bucket.id}
                        className="flex flex-col gap-1 pt-1 first:pt-0"
                      >
                        <div className="flex items-center gap-1.5 px-2 pt-1 text-submeta font-medium text-ink-3">
                          <Icon
                            name={bucket.uncategorized ? "inbox" : "target"}
                            size={11}
                            stroke={2}
                            className="shrink-0"
                          />
                          <span className="min-w-0 flex-1 truncate">{bucket.label}</span>
                          <span className="shrink-0 tabular-nums">{bucket.count}</span>
                        </div>
                        {bucket.todos.map((todo) => (
                          <TodoListItem
                            key={todo.id}
                            todo={todo}
                            view={views.get(todo.id)!}
                            selected={activeId === todo.id}
                            reorganizeSelected={reorganizeProps?.selectedIds.has(todo.id)}
                            onToggleReorganize={reorganizeProps?.onToggle}
                            slim={todosV2}
                            hideDirectionBadge={todosV2}
                            parentGoalTitle={todo.part_of ? todosById.get(todo.part_of)?.title : undefined}
                            todosById={todosV2 && todo.wait != null ? todosById : undefined}
                            onSelect={openFromList}
                            onToggleDone={toggleDone}
                            onMenu={openRowMenu}
                          />
                        ))}
                      </div>
                    ))
                  ) : (
                    (() => {
                      const selectedBucket = completedDirectionBuckets.find((b) => b.id === activeDoneDirection);
                      if (!selectedBucket) return null;
                      return (
                        <div
                          data-testid="todos-done-direction-group"
                          data-direction-id={selectedBucket.id}
                          className="flex flex-col gap-1"
                        >
                          {selectedBucket.todos.map((todo) => (
                            <TodoListItem
                              key={todo.id}
                              todo={todo}
                              view={views.get(todo.id)!}
                              selected={activeId === todo.id}
                              reorganizeSelected={reorganizeProps?.selectedIds.has(todo.id)}
                              onToggleReorganize={reorganizeProps?.onToggle}
                              slim={todosV2}
                              hideDirectionBadge={todosV2}
                              parentGoalTitle={todo.part_of ? todosById.get(todo.part_of)?.title : undefined}
                              todosById={todosV2 && todo.wait != null ? todosById : undefined}
                              onSelect={openFromList}
                              onToggleDone={toggleDone}
                              onMenu={openRowMenu}
                            />
                          ))}
                        </div>
                      );
                    })()
                  )}
                </>
              ) : (
                filteredCompleted.map((todo) => (
                  <TodoListItem
                    key={todo.id}
                    todo={todo}
                    view={views.get(todo.id)!}
                    selected={activeId === todo.id}
                    reorganizeSelected={reorganizeProps?.selectedIds.has(todo.id)}
                    onToggleReorganize={reorganizeProps?.onToggle}
                    slim={todosV2}
                    parentGoalTitle={todosV2 && todo.part_of ? todosById.get(todo.part_of)?.title : undefined}
                    onSelect={openFromList}
                    onToggleDone={toggleDone}
                    onMenu={openRowMenu}
                  />
                ))
              )}
              <ClosedHistoryMore active={doneOpen} {...closedHistory} />
            </div>
          )}
        </div>
      )}
      {/* Cancelled Fold: its own outcome and reason, never inside Completed (#5732) */}
      {(cancelledCount > 0 || hasOlderClosed) && (
        <div className="mt-2 border-t border-line/60 pt-2">
          <button
            type="button"
            data-testid="todos-cancelled-fold"
            aria-expanded={cancelledOpen}
            onClick={() => {
              if (!cancelledOpen && closedHistory.hasMore) closedHistory.onLoad();
              setShowCancelled((v) => !v);
            }}
            className="flex h-8 w-full items-center justify-between rounded-control px-2.5 text-xs whitespace-nowrap text-ink-3 transition-colors hover:bg-hover hover:text-ink-2"
          >
            <span>{t("todos.cancelled_section", { count: cancelledCount })}</span>
            <Icon name="chevron" size={12} className={cx("transition-transform duration-200", cancelledOpen ? "rotate-180" : "")} />
          </button>
          {cancelledOpen && (
            <div className="flex flex-col gap-1 pt-1">
              {filteredCancelled.map((todo) => (
                <TodoListItem
                  key={todo.id}
                  todo={todo}
                  view={views.get(todo.id)!}
                  selected={activeId === todo.id}
                  reorganizeSelected={reorganizeProps?.selectedIds.has(todo.id)}
                  onToggleReorganize={reorganizeProps?.onToggle}
                  slim={todosV2}
                  parentGoalTitle={todosV2 && todo.part_of ? todosById.get(todo.part_of)?.title : undefined}
                  onSelect={openFromList}
                  onToggleDone={toggleDone}
                  onMenu={openRowMenu}
                />
              ))}
              <ClosedHistoryMore active={cancelledOpen} {...closedHistory} />
            </div>
          )}
        </div>
      )}
    </>
  );
}
