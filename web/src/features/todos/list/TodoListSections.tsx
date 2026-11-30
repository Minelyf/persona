import { t } from "../../../i18n";
import { sortTriageGroups } from "../../../lib/todo-list-filter";
import { sectionStartsFoldedV2 } from "../../../lib/todo-slim-row";
import { FOLDED_SECTIONS, sectionStartsFolded } from "../../../lib/todo-triage";
import type { Todo } from "../../../lib/todos";

import type { TodoReorganizeSelection } from "../dialogs/useTodoReorganize";
import type { useTodoProjection } from "../useTodoProjection";
import { sectionSize } from "./list-labels";
import type { TodoRowMenuOpener } from "./list-types";
import { DONE_UNCATEGORIZED_ID } from "./list-types";
import { TodoDirectionSection, TodoProjectSection } from "./TodoGroupSections";
import { TodoListHistory } from "./TodoListHistory";
import { HiddenWaitingLine } from "./TodoListToolbar";
import { TodoTriageSection } from "./TodoTriageSection";
import type { useTodoList } from "./useTodoList";

export function TodoListSections({
  model, projection, todosV2, activeId, reorganizeProps, openFromList, toggleDone, onSeen, openRowMenu,
}: {
  model: ReturnType<typeof useTodoList>;
  projection: ReturnType<typeof useTodoProjection>;
  todosV2: boolean;
  activeId?: string;
  reorganizeProps?: TodoReorganizeSelection;
  openFromList: (id: string) => void;
  toggleDone: (todo: Todo, open?: boolean) => void;
  onSeen?: (id: string) => void;
  openRowMenu: TodoRowMenuOpener;
}) {
  const {
    byStatus, grouping, hasSearch, hiddenWaitingCount, activeFilterSummary, clearAllFilters,
    statusSectionOrder, displayTriaged, hasOlderClosed, boardStatus, views, goalFold, onRestore, closedHistory,
    listSort, directionSections, directionRest, directionUnlisted, completedCountByDirection, reviewDirectionCompleted,
    projectGroups, sectionViews,
  } = model;
  const { serverBoard, fromView, tick, todosById, mergeTrainByTodo, sectionOf, foldChildren } = projection;

  return byStatus ? (
    <div className="flex flex-col gap-1" data-testid="todos-sections" data-todo-source={serverBoard ? "board" : fromView ? "view" : undefined}>
      {hiddenWaitingCount > 0 && <HiddenWaitingLine count={hiddenWaitingCount} filterLabelText={activeFilterSummary} onShowAll={clearAllFilters} />}
      {statusSectionOrder.map((sec) =>
        displayTriaged.sections[sec].length === 0 && !((sec === "done" || sec === "cancelled") && hasOlderClosed) ? null : (
          <TodoTriageSection
            key={sec}
            section={sec}
            // Under todos_v2 (#14830), low-noise sections (parked, shelved, done, cancelled) start compactly folded;
            // legacy mode keeps fresh outcomes open.
            folded={todosV2 ? sectionStartsFoldedV2(sec) : sectionStartsFolded(sec, displayTriaged.sections[sec], tick)}
            forceOpen={hasSearch}
            groups={sortTriageGroups(displayTriaged.sections[sec], listSort)}
            count={boardStatus ? boardStatus.sectionCounts[sec] : sectionSize(displayTriaged, sec)}
            views={views}
            goalFold={goalFold}
            todosById={todosV2 ? todosById : undefined}
            reorganize={reorganizeProps}
            slim={todosV2}
            mergeTrainByTodo={todosV2 ? mergeTrainByTodo : undefined}
            selectedId={activeId}
            onSelect={openFromList}
            onToggleDone={toggleDone}
            onRestore={onRestore}
            onSeen={onSeen}
            onMenu={openRowMenu}
            closedHistory={sec === "done" || sec === "cancelled" ? closedHistory : undefined}
          />
        ),
      )}
    </div>
    ) : (
    <div className="flex flex-col gap-1">
      {hiddenWaitingCount > 0 && <HiddenWaitingLine count={hiddenWaitingCount} filterLabelText={activeFilterSummary} onShowAll={clearAllFilters} />}
      {grouping === "direction" ? (
        <>
          {directionSections.map((g) => {
            const dirKey = g.d.secretary ? DONE_UNCATEGORIZED_ID : g.d.id;
            return (
              <TodoDirectionSection
                key={g.d.id}
                direction={g.d}
                title={g.title}
                todos={g.todos}
                views={views}
                allTodosById={todosV2 ? todosById : undefined}
                sectionOf={todosV2 ? sectionOf : undefined}
                reorganize={reorganizeProps}
                slim={todosV2}
                foldChildren={foldChildren}
                forceOpen={hasSearch}
                mergeTrainByTodo={todosV2 ? mergeTrainByTodo : undefined}
                completedCount={todosV2 ? (completedCountByDirection.get(dirKey) ?? 0) : 0}
                onReviewCompleted={todosV2 ? reviewDirectionCompleted : undefined}
                selectedId={activeId}
                onSelect={openFromList}
                onToggleDone={toggleDone}
                onSeen={onSeen}
                onMenu={openRowMenu}
              />
            );
          })}
          {directionUnlisted > 0 && (
            <p data-testid="todos-direction-unlisted" className="px-2 pt-1 text-[12px] text-ink-3">
              {t("todos.direction_unlisted", { count: directionUnlisted })}
            </p>
          )}
          {directionRest.map(({ sec, groups }) => (
            <TodoTriageSection
              key={sec}
              section={sec}
              folded={todosV2 ? sectionStartsFoldedV2(sec) : FOLDED_SECTIONS.has(sec)}
              forceOpen={hasSearch}
              groups={groups}
              count={groups.reduce((n, g) => n + g.members.length, 0)}
              views={views}
              todosById={todosV2 ? todosById : undefined}
              reorganize={reorganizeProps}
              slim={todosV2}
              mergeTrainByTodo={todosV2 ? mergeTrainByTodo : undefined}
              selectedId={activeId}
              onSelect={openFromList}
              onToggleDone={toggleDone}
              onRestore={onRestore}
              onSeen={onSeen}
              onMenu={openRowMenu}
            />
          ))}
        </>
      ) : projectGroups.map((g) => (
        <TodoProjectSection
          key={g.key}
          group={g}
          views={sectionViews.get(g.key)!}
          allTodosById={todosV2 ? todosById : undefined}
          sectionOf={todosV2 ? sectionOf : undefined}
          reorganize={reorganizeProps}
          slim={todosV2}
          foldChildren={foldChildren}
          forceOpen={hasSearch}
          mergeTrainByTodo={todosV2 ? mergeTrainByTodo : undefined}
          selectedId={activeId}
          hideUnsortedHeader={todosV2}
          onSelect={openFromList}
          onToggleDone={toggleDone}
          onSeen={onSeen}
          onMenu={openRowMenu}
        />
      ))}
      <TodoListHistory
        model={model}
        todosById={todosById}
        todosV2={todosV2}
        activeId={activeId}
        reorganizeProps={reorganizeProps}
        openFromList={openFromList}
        toggleDone={toggleDone}
        openRowMenu={openRowMenu}
      />
    </div>
  );
}
