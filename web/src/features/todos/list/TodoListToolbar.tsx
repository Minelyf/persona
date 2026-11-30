import { t } from "../../../i18n";
import { TODO_LIST_FILTERS, TODO_LIST_SORTS, type TodoListFilter, type TodoListSort } from "../../../lib/todo-list-filter";
import { cx, IconButton, Menu, useMenu } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import type { MenuItem } from "../../../ui/menu-model";
import { SearchField } from "../../../ui/SearchField";
import { Segmented } from "../../../views/assistant/parts";
import { setPref } from "../preferences";

import type { useTodoReorganize } from "../dialogs/useTodoReorganize";
import { filterLabel, kindFilterLabel, sortLabel } from "./list-labels";
import type { TodoGrouping } from "./list-types";
import { GROUPING_KEY } from "./list-types";
import type { useTodoList } from "./useTodoList";

export function TodoListToolbar({
  model, todosV2, todosLoaded, reorganize,
}: {
  model: ReturnType<typeof useTodoList>;
  todosV2: boolean;
  todosLoaded: boolean;
  reorganize: Pick<ReturnType<typeof useTodoReorganize>, "reorganizeMode" | "toggleReorganizeMode">;
}) {
  const {
    requestMode, search, setSearch, listFilter, listSort, filterCounts, chooseFilter, chooseSort,
    effectiveKindFilter, setKindFilter, grouping, chosenGrouping, setGrouping, byDirection, directionPending, byRequest,
  } = model;
  const { reorganizeMode, toggleReorganizeMode } = reorganize;

  return todosV2 ? (
    <div className="flex flex-col gap-1.5 px-2.5 py-2" data-testid="todos-v2-toolbar">
      {!requestMode && (
        <div className="flex items-center gap-1.5">
          <div className="min-w-0 flex-1">
            <SearchField tone="inset" value={search} onChange={setSearch} placeholder={t("todos.search_placeholder")} />
          </div>
          <TodoListControls filter={listFilter} sort={listSort} counts={filterCounts} todosV2={todosV2} onFilter={chooseFilter} onSort={chooseSort} />
          <button
            type="button"
            aria-label={reorganizeMode ? t("todos.reorganize_done") : t("todos.reorganize_toggle")}
            title={reorganizeMode ? t("todos.reorganize_done") : t("todos.reorganize_toggle")}
            aria-pressed={reorganizeMode}
            data-testid="todos-reorganize-toggle"
            onClick={toggleReorganizeMode}
            className={cx(
              "touch-hit flex size-7 shrink-0 items-center justify-center rounded-control transition-colors focus-visible:outline-2 focus-visible:outline-accent",
              reorganizeMode
                ? "bg-accent-ink text-surface hover:brightness-105"
                : "text-ink-3 hover:bg-hover hover:text-ink",
            )}
          >
            <Icon name="layers" size={14} />
          </button>
        </div>
      )}
      <div className="flex flex-wrap items-center gap-1.5">
        {!requestMode && (
          <div
            role="radiogroup"
            aria-label={t("todos.kind_filter_label")}
            data-testid="todos-kind-filter"
            className="inline-flex h-8 shrink-0 items-center gap-0.5 rounded-control bg-inset p-0.5 shadow-hairline"
          >
            {(["all", "todos", "tasks"] as const).map((k, idx, arr) => {
              const active = effectiveKindFilter === k;
              return (
                <button
                  key={k}
                  type="button"
                  role="radio"
                  tabIndex={active ? 0 : -1}
                  aria-checked={active}
                  data-selected={active}
                  data-kind={k}
                  onClick={() => setKindFilter(k)}
                  onKeyDown={(e) => {
                    const key = e.key;
                    const nextIdx =
                      key === "ArrowRight" || key === "ArrowDown"
                        ? (idx + 1) % arr.length
                        : key === "ArrowLeft" || key === "ArrowUp"
                          ? (idx - 1 + arr.length) % arr.length
                          : key === "Home"
                            ? 0
                            : key === "End"
                              ? arr.length - 1
                              : -1;
                    if (nextIdx < 0) return;
                    e.preventDefault();
                    setKindFilter(arr[nextIdx]);
                    e.currentTarget.parentElement?.querySelectorAll<HTMLButtonElement>('[role="radio"]')[nextIdx]?.focus();
                  }}
                  className={cx(
                    "touch-hit h-7 rounded-chip px-2 text-submeta whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-accent",
                    active ? "bg-surface font-medium text-ink shadow-btn" : "text-ink-3 hover:text-ink-2",
                  )}
                >
                  {kindFilterLabel(k)}
                </button>
              );
            })}
          </div>
        )}
        <div className={cx("flex shrink-0 items-center", !requestMode && "ml-auto")}>
          <TodoGroupingMenu
            grouping={grouping}
            showDirection={byDirection || directionPending}
            showRequest={byRequest || (chosenGrouping === "request" && !todosLoaded)}
            onChange={(next) => {
              setPref(GROUPING_KEY, next);
              setGrouping(next);
            }}
          />
        </div>
      </div>
    </div>
  ) : (
    <div className="flex items-center gap-2 p-3">
      {/* the graph shows every request: a search or a due-date filter has nothing to narrow there */}
      {!requestMode && (
        <>
          <div className="min-w-0 flex-1">
            <SearchField tone="inset" value={search} onChange={setSearch} placeholder={t("todos.search_placeholder")} />
          </div>
          <TodoListControls filter={listFilter} sort={listSort} counts={filterCounts} todosV2={todosV2} onFilter={chooseFilter} onSort={chooseSort} />
        </>
      )}
      <Segmented
        label={t("todos.grouping_label")}
        value={grouping}
        options={[
          { v: "status", label: t("todos.grouping_status") },
          { v: "folder", label: t("todos.grouping_folder") },
          ...(byDirection || directionPending ? [{ v: "direction" as const, label: t("todos.grouping_direction") }] : []),
          ...(byRequest || chosenGrouping === "request" && !todosLoaded ? [{ v: "request" as const, label: t("todos.grouping_request") }] : []),
        ]}
        onChange={(next) => {
          setPref(GROUPING_KEY, next);
          setGrouping(next);
        }}
        compact
      />
    </div>
  );
}

/** Labeled grouping picker pill for the todos_v2 toolbar (#14830, #16939). */
function TodoGroupingMenu({
  grouping,
  showDirection,
  showRequest,
  onChange,
}: {
  grouping: TodoGrouping;
  showDirection: boolean;
  showRequest: boolean;
  onChange: (g: TodoGrouping) => void;
}) {
  const menu = useMenu();
  const options: { v: TodoGrouping; label: string }[] = [
    { v: "status", label: t("todos.grouping_v2_status") },
    ...(showDirection ? [{ v: "direction" as const, label: t("todos.grouping_v2_direction") }] : []),
    { v: "folder", label: t("todos.grouping_v2_folder") },
    ...(showRequest ? [{ v: "request" as const, label: t("todos.grouping_v2_request") }] : []),
  ];
  const activeLabel = options.find((o) => o.v === grouping)?.label ?? t("todos.grouping_v2_status");
  const items: MenuItem[] = [
    { key: "grouping-heading", label: t("todos.grouping_label"), heading: true, onSelect: () => {} },
    ...options.map((o): MenuItem => ({
      key: `grouping-${o.v}`,
      label: o.label,
      checked: o.v === grouping,
      radio: true,
      onSelect: () => onChange(o.v),
    })),
  ];
  return (
    <>
      <span data-testid="todos-grouping-menu" data-grouping={grouping} className="relative inline-flex shrink-0">
        <button
          type="button"
          data-testid="todos-grouping-trigger"
          aria-label={`${t("todos.grouping_label")}: ${activeLabel}`}
          aria-haspopup="menu"
          aria-expanded={Boolean(menu.anchor)}
          onClick={menu.open}
          className={cx(
            "touch-hit inline-flex h-8 shrink-0 items-center gap-1 rounded-control bg-inset px-2.5 text-submeta font-medium whitespace-nowrap shadow-hairline transition-colors focus-visible:outline-2 focus-visible:outline-accent",
            grouping !== "status" || Boolean(menu.anchor)
              ? "bg-surface text-ink"
              : "text-ink-2 hover:bg-hover hover:text-ink",
          )}
        >
          <Icon
            name={grouping === "direction" ? "target" : grouping === "folder" ? "folder" : "list"}
            size={12}
            stroke={2}
            className="shrink-0 text-ink-3"
          />
          <span data-testid="todos-grouping-label">{activeLabel}</span>
          <Icon name="chevron" size={10} stroke={2.4} className="shrink-0 opacity-60" />
        </button>
      </span>
      {menu.anchor && <Menu anchor={menu.anchor} onClose={menu.close} align="right" width={180} items={items} />}
    </>
  );
}

/** Beside the search field: the filter as a chip that clears it, and one button whose menu picks the filter (with how
 *  many each shows) and the order inside the sections. Both start as All and Recent activity, the list as it was. */
function TodoListControls({
  filter,
  sort,
  counts,
  todosV2,
  onFilter,
  onSort,
}: {
  filter: TodoListFilter;
  sort: TodoListSort;
  counts: Record<TodoListFilter, number>;
  todosV2?: boolean;
  onFilter: (f: TodoListFilter) => void;
  onSort: (s: TodoListSort) => void;
}) {
  const menu = useMenu();
  const items: MenuItem[] = [
    { key: "show", label: t("todos.filter_show"), heading: true, onSelect: () => {} },
    ...TODO_LIST_FILTERS.map((f): MenuItem => ({ key: `filter-${f}`, label: filterLabel(f), hint: String(counts[f]), checked: f === filter, radio: true, onSelect: () => onFilter(f) })),
    { key: "sort", label: t("todos.sort_by"), heading: true, divider: true, onSelect: () => {} },
    ...TODO_LIST_SORTS.map((s): MenuItem => ({ key: `sort-${s}`, label: sortLabel(s, todosV2), checked: s === sort, radio: true, onSelect: () => onSort(s) })),
  ];
  return (
    <>
      {filter !== "all" && (
        <button
          type="button"
          data-testid="todos-filter-chip"
          aria-label={t("todos.filter_clear", { filter: filterLabel(filter) })}
          onClick={() => onFilter("all")}
          className="touch-hit flex h-7 shrink-0 items-center gap-1 rounded-full bg-accent-tint px-2.5 text-[12px] font-medium whitespace-nowrap text-accent-ink hover:bg-accent-tint/70"
        >
          {filterLabel(filter)}
          <Icon name="x" size={10} stroke={2.4} />
        </button>
      )}
      {/* a dot while the filter or the order is not the default, as iOS fills its mark: the list is not as it was */}
      <span data-testid="todos-filter" data-filter={filter} data-sort={sort} className="relative inline-flex shrink-0">
        <IconButton icon="filter" label={t("todos.filter_label")} onClick={menu.open} active={Boolean(menu.anchor)} />
        {(filter !== "all" || sort !== "recent") && (
          <span data-testid="todos-filter-changed" aria-hidden className="pointer-events-none absolute top-0.5 right-0.5 size-1.5 rounded-full bg-accent" />
        )}
      </span>
      {menu.anchor && <Menu anchor={menu.anchor} onClose={menu.close} align="right" width={224} items={items} />}
    </>
  );
}

/** What waits on the user outside the active filters, over the sections: Needs you is filtered too, never silently. */
export function HiddenWaitingLine({ count, filterLabelText, onShowAll }: { count: number; filterLabelText: string; onShowAll: () => void }) {
  return (
    <div data-testid="todos-hidden-waiting" className="mx-1 mb-1 flex items-center gap-2 rounded-control bg-attention/10 px-2.5 py-2 text-[12px] text-ink-2">
      <span className="size-1.5 shrink-0 rounded-full bg-attention" aria-hidden />
      <span className="min-w-0 flex-1">{t("todos.filter_hidden_waiting", { count, filter: filterLabelText })}</span>
      <button type="button" onClick={onShowAll} className="shrink-0 font-medium whitespace-nowrap text-accent-ink hover:underline">
        {t("todos.filter_show_all")}
      </button>
    </div>
  );
}
