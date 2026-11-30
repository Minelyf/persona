// Shared declarative setup guide trigger and dialog for unified Integrations (v2) and legacy Extensions settings.
import { t } from "../../i18n";
import type { SetupGuideSpec } from "../../lib/extensions";
import { safeWebURL } from "../../lib/format";
import { Button, Dialog } from "../../ui/atoms";

/** Validates an extension setup guide step link strictly as an absolute https:// URL with no whitespace or backslashes. */
export function safeSetupGuideUrl(raw?: string): string | undefined {
  if (!raw || /[\s\\]/.test(raw)) return undefined;
  return safeWebURL(raw, true);
}

/** Whether an extension detail carries a renderable setup guide with at least one step. */
export function hasSetupGuideSteps(guide?: SetupGuideSpec | null): guide is SetupGuideSpec {
  return Boolean(guide && Array.isArray(guide.steps) && guide.steps.length > 0);
}

/** Lightweight secondary trigger button shared by IntegrationDetail and legacy Extensions detail views. */
export function SetupGuideButton({ onClick }: { onClick: () => void }) {
  return (
    <Button
      tone="secondary"
      size="sm"
      icon="book"
      className="touch-hit whitespace-nowrap"
      testId="extension-setup-guide-trigger"
      onClick={onClick}
    >
      {t("settings-extensions.setup_guide_button")}
    </Button>
  );
}

/** Standard Design System dialog rendering an extension's plain-text setup guide and safe https:// links. */
export function ExtensionSetupGuideDialog({
  open,
  guide,
  onClose,
}: {
  open: boolean;
  guide: SetupGuideSpec;
  onClose: () => void;
}) {
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={guide.title.trim() || t("settings-extensions.setup_guide_button")}
      width={480}
      footer={
        <Button tone="secondary" onClick={onClose}>
          {t("common.close")}
        </Button>
      }
    >
      <div data-extension-setup-guide-dialog className="flex flex-col gap-3">
        {guide.summary?.trim() && (
          <p className="text-meta leading-relaxed whitespace-pre-line break-words text-ink-2">
            {guide.summary}
          </p>
        )}
        <ol className="flex flex-col gap-2.5">
          {guide.steps.map((step, index) => {
            const href = safeSetupGuideUrl(step.url);
            return (
              <li
                key={`${index}:${step.title}`}
                data-setup-guide-step={index + 1}
                className="flex items-start gap-3 rounded-control bg-inset px-3 py-2.5 shadow-hairline"
              >
                <span
                  aria-hidden
                  className="mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full bg-accent-tint text-label font-semibold tabular-nums text-accent-ink"
                >
                  {index + 1}
                </span>
                <div className="min-w-0 flex-1">
                  <div className="text-meta font-medium leading-snug break-words text-ink">
                    {step.title}
                  </div>
                  {step.description?.trim() && (
                    <p className="mt-1 text-label leading-relaxed whitespace-pre-line break-words text-ink-2">
                      {step.description}
                    </p>
                  )}
                  {href && (
                    <div className="mt-2">
                      <Button
                        tone="secondary"
                        size="sm"
                        icon="external"
                        href={href}
                        className="touch-hit max-w-full"
                      >
                        <span className="truncate">
                          {step.link_label?.trim() || t("settings-extensions.setup_guide_open_link")}
                        </span>
                      </Button>
                    </div>
                  )}
                </div>
              </li>
            );
          })}
        </ol>
      </div>
    </Dialog>
  );
}
