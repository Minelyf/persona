import { t } from "../../i18n";
import { groupsByDirection } from "../../lib/direction-tree";
import { navigate } from "../../lib/router";
import type { Todo } from "../../lib/todos";
import { Button, cx, IconButton, Menu, useMenu } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Segmented } from "../../views/assistant/parts";
import { settingsHref } from "../../lib/settings-href";

import { filterLabel, kindFilterLabel, sectionSize } from "./list/list-labels";
import type { useTodoList } from "./list/useTodoList";
import type { useTodoProjection } from "./useTodoProjection";

export function TodoViewHeader({
  onToggleSidebar, todosV2, boardOn, calendarOn, todos, todosLoaded, todosError, repositoryManager,
  model, projection, showView, openNew,
}: {
  onToggleSidebar?: () => void;
  todosV2: boolean;
  boardOn: boolean;
  calendarOn: boolean;
  todos: Todo[];
  todosLoaded: boolean;
  todosError: string | null;
  repositoryManager: string;
  model: ReturnType<typeof useTodoList>;
  projection: ReturnType<typeof useTodoProjection>;
  showView: (next: "list" | "board" | "calendar") => void;
  openNew: () => void;
}) {
  const { headerNeedsYouCount, listFilter, effectiveKindFilter, activeBlocker, triageAll } = model;
  const { serverBoard, directionTree, leaderTitles } = projection;
  const hasTreeDirections = groupsByDirection(directionTree);
  const directionMenu = useMenu();

  return (
    <header className="flex h-14 shrink-0 items-center justify-between gap-2 border-b border-line bg-surface px-3 sm:px-4">
      <div className="flex min-w-0 items-center gap-2">
        {onToggleSidebar && <IconButton icon="sidebar" label={t("agents-agentsview.sidebar")} onClick={onToggleSidebar} className="lg:hidden" />}
        <div className={cx("flex min-w-0 gap-2", todosV2 ? "items-center" : "items-baseline")}>
          <h1 className="truncate text-[16px] font-semibold whitespace-nowrap text-ink">{t("todos.title")}</h1>
          {/* the counts once the list has its to-dos (audit item 83): not while it loads, nor after an empty failed read */}
          {(!boardOn || serverBoard) && (todosLoaded || todos.length > 0) && !(todos.length === 0 && todosError) && (
            todosV2 ? (
              headerNeedsYouCount > 0 ? (
                <span
                  data-testid="todos-header-attention"
                  data-count={headerNeedsYouCount}
                  className="inline-flex h-6 shrink-0 items-center gap-1.5 rounded-full bg-field px-2.5 text-submeta font-medium whitespace-nowrap text-attention tabular-nums shadow-hairline max-sm:hidden"
                >
                  <span className="size-1.5 shrink-0 rounded-full bg-attention" aria-hidden />
                  {t("todos.v2_header_needs_you", { count: headerNeedsYouCount })}
                </span>
              ) : null
            ) : (
              // a phone's header has the List | Calendar switch to fit (#2029): the counts stay on wider screens
              <span className="truncate text-[12px] whitespace-nowrap text-ink-3 max-sm:hidden" data-testid="todos-summary">
                {/* one count in every grouping (audit item 12): open as countsAsOpen counts it, section counts as their
                    titles do, with Cancelled always separate from Done (#11085, #5732) */}
                {t(listFilter === "all" && effectiveKindFilter === "all" && !activeBlocker ? "todos.summary_triage" : "todos.summary_filtered", {
                  filter: [effectiveKindFilter !== "all" ? kindFilterLabel(effectiveKindFilter) : "", listFilter !== "all" ? filterLabel(listFilter) : "", activeBlocker?.label ?? ""].filter(Boolean).join(" · "),
                  open: triageAll.open,
                  parked: sectionSize(triageAll, "parked"),
                  shelved: sectionSize(triageAll, "shelved"),
                  done: sectionSize(triageAll, "done"),
                  cancelled: sectionSize(triageAll, "cancelled"),
                })}
              </span>
            )
          )}
        </div>
      </div>
      <div className="flex min-w-0 shrink-0 items-center gap-1.5 sm:gap-2">
        {hasTreeDirections && (todosV2 ? (
          <button
            type="button"
            data-testid="todos-direction-details-trigger"
            aria-label={t("external-sources.direction_details")}
            aria-haspopup="menu"
            aria-expanded={Boolean(directionMenu.anchor)}
            title={t("external-sources.direction_details")}
            onClick={directionMenu.open}
            className={cx(
              "touch-hit inline-flex h-7 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border border-line bg-inset px-2 text-submeta font-medium text-ink-2 transition-colors hover:bg-hover hover:text-ink focus-visible:outline-2 focus-visible:outline-accent lg:px-2.5",
              Boolean(directionMenu.anchor) && "bg-hover text-ink",
            )}
          >
            <Icon name="target" size={12} stroke={2} className="shrink-0 text-ink-3" />
            <span className="hidden lg:inline">{t("todos.header_directions")}</span>
            <Icon name="chevron" size={10} stroke={2.2} className="hidden shrink-0 text-ink-3 lg:inline-block" />
          </button>
        ) : (
          <IconButton icon="target" label={t("external-sources.direction_details")}
            onClick={directionMenu.open} active={Boolean(directionMenu.anchor)} />
        ))}
        {hasTreeDirections && directionMenu.anchor && <Menu anchor={directionMenu.anchor} onClose={directionMenu.close} align="right"
          items={directionTree.directions.filter((direction) => !direction.secretary).map((direction) => ({
            key: direction.id,
            label: direction.name || leaderTitles?.find((row) => row.session_id === direction.id)?.title || t("external-sources.untitled"),
            onSelect: () => navigate({ name: "todos", direction: direction.id, manager: repositoryManager }, false, { fromTodos: true }),
          }))} />}
        {todosV2 && (
          <a
            href={settingsHref("labs", null, false)}
            data-testid="todos-v2-labs-link"
            title={t("todos.v2_labs_badge_hint")}
            onClick={(e) => {
              e.preventDefault();
              navigate(settingsHref("labs", null, false));
            }}
            className="touch-hit hidden h-7 shrink-0 items-center gap-1 whitespace-nowrap rounded-full border border-line bg-inset px-2.5 text-submeta font-medium text-ink-2 transition-colors hover:bg-hover hover:text-ink focus-visible:outline-2 focus-visible:outline-accent xl:inline-flex"
          >
            <Icon name="sparkles" size={12} className="shrink-0 text-accent-ink" />
            <span>{t("todos.v2_labs_badge")}</span>
          </a>
        )}
        <Segmented
          label={t("todos.view_label")}
          value={boardOn ? "board" : calendarOn ? "calendar" : "list"}
          options={[
            { v: "list", label: t("todos.view_list") },
            { v: "calendar", label: t("todos.view_calendar") },
            { v: "board", label: t("todos.view_board") },
          ]}
          onChange={showView}
          compact
        />
        {/* on a phone the plus alone, so the label never wraps beside the switch */}
        <IconButton icon="plus" label={t("todos.new_todo")} onClick={openNew} className="sm:hidden" />
        <Button tone="secondary" icon="plus" onClick={openNew} className="h-8 text-[12.5px] max-sm:hidden">
          {t("todos.new_todo")}
        </Button>
      </div>
    </header>
  );
}
