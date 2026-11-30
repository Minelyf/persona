import { useState } from "react";
import { t } from "../i18n";
import type { SharedBlocker, SharedBlockerKind, SharedBlockerTargetStatus } from "../lib/todo-shared-blockers";
import { cx } from "../ui/atoms";
import { Icon, type IconName } from "../ui/icons";

/** Default visible cap so 5+ shared blockers never crowd laptop viewports; remaining blockers expand on demand. */
const DEFAULT_VISIBLE_BLOCKERS = 2;

function blockerIcon(kind: SharedBlockerKind): IconName {
  if (kind === "pull_request") return "pullRequest";
  if (kind === "issue") return "alertCircle";
  if (kind === "todo") return "todo";
  return "link";
}

function targetStatusDot(status: SharedBlockerTargetStatus): { color: string; label: string } {
  switch (status) {
    case "needs_you":
      return { color: "bg-attention", label: t("todos.v2_blocker_status_needs_you") };
    case "done":
      return { color: "bg-green", label: t("todos.v2_blocker_status_done") };
    case "cancelled":
      return { color: "bg-ink-3", label: t("todos.v2_blocker_status_cancelled") };
    default:
      return { color: "bg-orange", label: t("todos.v2_blocker_status_open") };
  }
}

/**
 * Compact shared blockers summary strip shown at the top of the Web To-dos list
 * when `todos_v2 === true` and at least one shared blocker (`count >= 2`) is present (#14728, #17938, #18345).
 * Covers both external blockers (PR/issue/target) and internal prerequisite to-dos.
 */
export function SharedBlockersStrip({
  blockers,
  selectedKey,
  onSelect,
  onOpenTodo,
  openableTodoIds,
}: {
  blockers: readonly SharedBlocker[];
  selectedKey: string | null;
  onSelect: (key: string | null) => void;
  onOpenTodo?: (todoId: string) => void;
  openableTodoIds?: ReadonlySet<string>;
}) {
  const [expanded, setExpanded] = useState(false);
  if (blockers.length === 0) return null;

  const hasOverflow = blockers.length > DEFAULT_VISIBLE_BLOCKERS;
  const visibleBlockers = (() => {
    if (expanded || !hasOverflow) return blockers;
    const head = blockers.slice(0, DEFAULT_VISIBLE_BLOCKERS);
    if (selectedKey && !head.some((b) => b.key === selectedKey)) {
      const selected = blockers.find((b) => b.key === selectedKey);
      if (selected) return [...head, selected];
    }
    return head;
  })();
  const hiddenCount = Math.max(0, blockers.length - visibleBlockers.length);

  return (
    <section
      aria-label={t("todos.shared_blockers_region")}
      data-testid="todos-shared-blockers"
      className="px-3 pb-2"
    >
      <div className="rounded-control border border-line bg-inset px-2.5 py-2">
        <div className="flex items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-1.5 text-xs font-medium text-ink-3">
            <Icon name="alertCircle" size={12} className="shrink-0 text-orange" />
            <span className="truncate">{t("todos.shared_blockers_title", { count: blockers.length })}</span>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            {hasOverflow && (
              <button
                type="button"
                data-testid="shared-blockers-toggle"
                aria-expanded={expanded}
                onClick={() => setExpanded((v) => !v)}
                className="touch-hit shrink-0 rounded-sm px-1 text-xs font-medium whitespace-nowrap text-ink-2 transition-colors hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/40"
              >
                {expanded
                  ? t("todos.v2_shared_blockers_less")
                  : t("todos.v2_shared_blockers_more", { count: hiddenCount })}
              </button>
            )}
            {selectedKey !== null && (
              <button
                type="button"
                data-testid="shared-blockers-clear"
                onClick={() => onSelect(null)}
                className="touch-hit shrink-0 rounded-sm px-1 text-xs font-medium whitespace-nowrap text-accent-ink transition-colors hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/40"
              >
                {t("todos.shared_blockers_clear")}
              </button>
            )}
          </div>
        </div>

        <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
          {visibleBlockers.map((blocker) => {
            const selected = selectedKey === blocker.key;
            const canOpenTodo = Boolean(
              blocker.kind === "todo" &&
                blocker.todo_id &&
                onOpenTodo &&
                (!openableTodoIds || openableTodoIds.has(blocker.todo_id)),
            );
            const hasTrailingAction = Boolean(blocker.url) || canOpenTodo;
            const statusDot = blocker.kind === "todo" && blocker.target_status ? targetStatusDot(blocker.target_status) : undefined;
            return (
              <div
                key={blocker.key}
                className={cx(
                  "inline-flex max-w-full items-center rounded-control border text-xs transition-colors",
                  selected
                    ? "border-accent/50 bg-accent/10 text-ink"
                    : "border-line bg-surface text-ink-2 hover:border-line-strong hover:text-ink",
                )}
              >
                <button
                  type="button"
                  aria-pressed={selected}
                  data-testid="shared-blocker-chip"
                  data-blocker-key={blocker.key}
                  data-blocker-kind={blocker.kind}
                  onClick={() => onSelect(selected ? null : blocker.key)}
                  className={cx(
                    "flex min-w-0 items-center gap-1.5 py-1 pl-2 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/40",
                    hasTrailingAction ? "rounded-l-control pr-1.5" : "rounded-control pr-2",
                  )}
                >
                  {statusDot ? (
                    <span
                      data-testid="shared-blocker-status-dot"
                      data-target-status={blocker.target_status}
                      role="img"
                      aria-label={statusDot.label}
                      title={statusDot.label}
                      className={cx("size-2 shrink-0 rounded-full", statusDot.color)}
                    />
                  ) : (
                    <Icon
                      name={blockerIcon(blocker.kind)}
                      size={12}
                      className={cx("shrink-0", selected ? "text-accent-ink" : "text-ink-3")}
                    />
                  )}
                  <span className="max-w-[180px] truncate font-medium" title={blocker.label}>
                    {blocker.label}
                  </span>
                  <span
                    data-testid="shared-blocker-count"
                    className={cx(
                      "shrink-0 text-xs whitespace-nowrap tabular-nums",
                      selected ? "text-accent-ink" : "text-ink-3",
                    )}
                  >
                    {t("todos.shared_blockers_count", { count: blocker.count })}
                  </span>
                </button>

                {blocker.url ? (
                  <a
                    href={blocker.url}
                    target="_blank"
                    rel="noopener noreferrer"
                    data-testid="shared-blocker-link"
                    aria-label={t("todos.shared_blockers_open_link", { label: blocker.label })}
                    title={blocker.url}
                    className={cx(
                      "touch-hit flex shrink-0 items-center justify-center rounded-r-control border-l px-1.5 py-1 transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/40",
                      selected
                        ? "border-accent/30 text-accent-ink hover:bg-accent/15"
                        : "border-line text-ink-3 hover:bg-hover hover:text-ink",
                    )}
                  >
                    <Icon name="external" size={11} />
                  </a>
                ) : canOpenTodo && blocker.todo_id && onOpenTodo ? (
                  <button
                    type="button"
                    data-testid="shared-blocker-open-todo"
                    data-todo-id={blocker.todo_id}
                    aria-label={t("todos.shared_blockers_open_link", { label: blocker.label })}
                    title={t("todos.shared_blockers_open_link", { label: blocker.label })}
                    onClick={() => onOpenTodo(blocker.todo_id!)}
                    className={cx(
                      "touch-hit flex shrink-0 items-center justify-center rounded-r-control border-l px-1.5 py-1 transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/40",
                      selected
                        ? "border-accent/30 text-accent-ink hover:bg-accent/15"
                        : "border-line text-ink-3 hover:bg-hover hover:text-ink",
                    )}
                  >
                    <Icon name="arrowUpRight" size={11} />
                  </button>
                ) : null}
              </div>
            );
          })}
        </div>
      </div>
    </section>
  );
}
