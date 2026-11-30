import { t } from "../../i18n";

/** A By status section's Clear seen (N) action: lets the rows read during this visit go. */
export default function ClearSeenButton({ count, onClear }: { count: number; onClear: () => void }) {
  const label = t("seen-rows.clear_seen", { count });
  const hint = t("seen-rows.clear_seen_hint");
  return (
    <button
      type="button"
      data-testid="agents-clear-seen"
      onClick={onClear}
      title={hint}
      aria-label={`${label}. ${hint}`}
      className="touch-hit relative z-10 shrink-0 whitespace-nowrap rounded-control px-1.5 py-0.5 text-submeta font-medium text-accent-ink transition-colors hover:bg-hover focus-visible:outline-2 focus-visible:outline-accent [@media(pointer:coarse)]:min-h-11"
    >
      {label}
    </button>
  );
}
