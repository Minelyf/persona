import { t } from "../../../i18n";
import type { OwnerNeed } from "../../../lib/todo-triage";
import type { Todo } from "../../../lib/todos";
import { Tag } from "../../../views/assistant/parts";

import type { TodoRowView } from "./todo-row-view";

/** On a row the sidebar's To-dos badge counts (lib/todo-owner-needs.ts): the badge's look (neutral surface with
 *  attention amber, matching SidebarParts BADGE_CLASS.attention) and its words, why it counts in the tooltip and said after them. */
export function OwnerMark({ need }: { need: OwnerNeed }) {
  const why = t(`todos.owner_why_${need}`);
  return (
    <span data-testid="todo-owner-mark" data-need={need} title={t("todos.owner_mark_title", { why })} className="inline-flex shrink-0">
      <Tag tone="attention">
        {t("todos.owner_mark")}
        <span className="sr-only">{t("todos.owner_mark_said", { why })}</span>
      </Tag>
    </span>
  );
}

/** On a folded heading (a status section, a folder, a pinned direction, "N related"): how many to-dos under it the badge
 *  counts, so none of them is out of sight (DESIGN_SYSTEM 3.4 "Sessions that need the user"). Nothing at none. */
export function OwnerMarkCount({ count }: { count: number }) {
  if (!count) return null;
  return (
    <span data-testid="todo-owner-count" data-count={count} className="inline-flex shrink-0">
      <Tag tone="attention">{t("todos.owner_mark_count", { count })}</Tag>
    </span>
  );
}

/** How many of these the badge counts (their views' `owner`). */
export function ownerCount(todos: readonly Todo[], views: ReadonlyMap<string, TodoRowView>): number {
  return todos.reduce((n, td) => n + (views.get(td.id)?.owner ? 1 : 0), 0);
}
