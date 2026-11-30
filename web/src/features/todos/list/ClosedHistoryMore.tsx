import { useEffect, useRef } from "react";
import { t } from "../../../i18n";

import type { ClosedHistory } from "./list-types";

/** Below an open Done or Cancelled section: cursor-loads older closed rows when it comes into view, with the same
 *  request behind its button where IntersectionObserver is unavailable or a failed page waits to be retried. */
export function ClosedHistoryMore({ active, hasMore, loading, error, onLoad }: ClosedHistory & { active: boolean }) {
  const end = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!active || !hasMore || loading || error) return;
    const el = end.current;
    if (!el || typeof IntersectionObserver === "undefined") return;
    let asked = false;
    const io = new IntersectionObserver((entries) => {
      if (asked || !entries.some((entry) => entry.isIntersecting)) return;
      asked = true;
      onLoad();
    }, { rootMargin: "160px" });
    io.observe(el);
    return () => io.disconnect();
  }, [active, hasMore, loading, error, onLoad]);
  if (!active || (!hasMore && !loading && !error)) return null;
  return (
    <div ref={end} className="flex flex-col items-center gap-1 px-2.5 py-2" data-testid="todos-closed-history">
      <button
        type="button"
        data-testid="todos-closed-history-more"
        disabled={loading}
        onClick={onLoad}
        className="touch-hit rounded-control px-3 py-1 text-label font-medium text-accent-ink transition-colors hover:bg-hover disabled:text-ink-3"
      >
        {loading ? t("todos.closed_loading") : error ? t("todos.closed_retry") : t("todos.closed_more")}
      </button>
      {error && <span className="max-w-full text-center text-submeta text-ink-3">{error}</span>}
    </div>
  );
}
