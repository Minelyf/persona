import { t } from "../../i18n";
import { type MergeTrainTodoBadge } from "../../lib/todos";

function mergeTrainStateLabel(state: string): string {
  switch (state) {
    case "queued":
      return t("todos.mergetrain_state_queued");
    case "rebasing":
      return t("todos.mergetrain_state_rebasing");
    case "ci_running":
      return t("todos.mergetrain_state_ci_running");
    case "ready":
      return t("todos.mergetrain_state_ready");
    case "merging":
      return t("todos.mergetrain_state_merging");
    case "escalated":
      return t("todos.mergetrain_state_escalated");
    default:
      return state;
  }
}

export function mergeTrainBadgeText(badge: MergeTrainTodoBadge): string {
  const stateText = mergeTrainStateLabel(badge.state);
  return badge.position > 0
    ? t("todos.mergetrain_position_badge", { position: badge.position, state: stateText })
    : stateText;
}
