// Claude Code's ultracode workflow mark on model pills, Agent rows and to-dos, the plan card's chip, and the line above
// the composer after a resume turned it off. New Agent and model-panel controls are in UltracodeControls.tsx; the rules
// and requests are lib/ultracode.ts.
import { t } from "../../i18n";
import { useStore } from "../../lib/store";
import type { Session } from "../../lib/types";
import { dismissUltracodeLost, lostShown, setUltracode, shownOn, useUltracodeAsk } from "../../lib/ultracode";
import { cx, IconButton, Spinner, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

/** The workflow mark (the same icon as a workflow's progress line) in the AI colour. It fades in with the state
 *  transition (at once with reduced motion) and has no motion of its own. `label`: read out and shown on hover. */
export function UltraMark({ size = 11, label = t("ultracode.on"), title = t("ultracode.icon_title"), className }: { size?: number; label?: string; title?: string; className?: string }) {
  return (
    <span role="img" aria-label={label} title={title} data-ultracode-mark className={cx("inline-flex shrink-0 items-center text-ai", className)} style={{ animation: "fade-in 200ms ease-out both" }}>
      <Icon name="layers" size={size} stroke={2.2} />
    </span>
  );
}

/** A plan task's ultracode on its card (#12), beside its computer, folder, model and permission chips: a toggle in the
 *  AI colour while on, quiet while off. `blocked`: why its computer can't start with it, grayed and said on hover. */
export function UltracodeChip({ on, onChange, blocked, usesDefault, disabled }: { on: boolean; onChange: (on: boolean) => void; blocked: string; usesDefault: boolean; disabled?: boolean }) {
  const shown = on && !blocked;
  const mode = shown ? "on" : usesDefault && !blocked ? "default" : "off";
  return (
    <button
      type="button"
      data-testid="plan-ultracode"
      aria-pressed={shown}
      disabled={disabled || Boolean(blocked)}
      title={blocked || (shown ? t("ultracode.plan_on") : t(mode === "default" ? "ultracode.plan_default" : "ultracode.plan_off"))}
      onClick={() => onChange(!shown)}
      className={cx(
        "inline-flex h-6 items-center gap-1 rounded-full px-2 text-[12px] whitespace-nowrap transition-colors disabled:cursor-not-allowed",
        shown ? "bg-ai-tint font-medium text-ai" : "bg-field text-ink-3 enabled:hover:text-ink-2",
        Boolean(blocked) && "opacity-60",
      )}
    >
      <Icon name="layers" size={12} stroke={2.2} className="shrink-0" />
      {t(`ultracode.plan_label_${mode}`)}
    </button>
  );
}

/** Over the composer after a resume turned it off (`ultracode_lost_at`): one line, "Turn back on" (one request; the
 *  node clears the line once it is on) and × to dismiss it. While the request waits for the turn: "Applies next turn". */
export function UltracodeLostNote({ session }: { session: Session }) {
  const features = useStore((s) => s.features);
  const ask = useUltracodeAsk(session);
  if (!lostShown(session, features)) return null;
  const waiting = shownOn(session, ask) && Boolean(session.ultracode_pending);
  const reopen = async () => {
    const r = await setUltracode(session, true);
    if (!r.ok) toast(t("ultracode.failed", { error: r.error }), "error");
  };
  const dismiss = async () => {
    const r = await dismissUltracodeLost(session);
    if (!r.ok) toast(t("ultracode.dismiss_failed", { error: r.error }), "error");
  };
  return (
    <div role="status" data-testid="ultracode-lost" className="flex h-9 shrink-0 items-center gap-2 rounded-[12px] bg-surface pr-1 pl-3 text-[12.5px] shadow-hairline" style={{ animation: "fade-up 200ms ease-out both" }}>
      <Icon name="layers" size={13} stroke={2.2} className="shrink-0 text-ai" />
      <span className="min-w-0 flex-1 truncate text-ink-2" title={t("ultracode.lost")}>{t("ultracode.lost")}</span>
      {waiting ? (
        <span className="shrink-0 whitespace-nowrap text-[12px] text-ink-3">{t("ultracode.pending")}</span>
      ) : (
        <button
          type="button"
          data-testid="ultracode-reopen"
          disabled={ask?.sending}
          onClick={() => void reopen()}
          className="flex shrink-0 items-center gap-1 whitespace-nowrap font-medium text-accent enabled:hover:underline disabled:opacity-50"
        >
          {ask?.sending ? <Spinner size={11} /> : <Icon name="retry" size={12} stroke={2.2} />}
          {t("ultracode.reopen")}
        </button>
      )}
      <IconButton icon="x" label={t("ultracode.dismiss")} onClick={() => void dismiss()} size={26} iconSize={13} />
    </div>
  );
}
