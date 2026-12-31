// PeerMessage and LoopTick: rare non-plain user messages (teammate messages and /loop ticks) kept in their own
// after-paint chunk so FoldedReport and their rendering code stay off the first screen.
import { lazyImport } from "../LazyPart";
import { Suspense } from "react";
import { t } from "../../i18n";
import { clock } from "../../lib/format";
import { withoutCutMark } from "../../lib/tool-detail-reads";
import { parseUserText, type UserMessage } from "../../lib/turns";
import { Icon } from "../../ui/icons";
import { MarkdownOnDemand } from "../../ui/MarkdownOnDemand";
import { FoldedReport, isHandbackText } from "./FoldedReport";
import { useFullText } from "./FullText";
import { hasSystemEventSummary } from "./system-event-summary";
import { keepLineBreaks } from "../shell/chat/Messages";

const SystemEventSummaryText = lazyImport(() => import("./SystemEventSummaryCard").then((m) => m.default));

// Its words are Markdown like an answer: agents write Markdown, and the hub turns a teammate's JSON status notes into it.
// A single line break stays one, as in the message it was (iOS: markdownSoftBreakMode(.lineBreak)).
// A subagent's report that a node from before #6381 handed on as a peer's message (Claude Code's hand-back frame at its
// start) starts folded like the other reports; another session's own message is shown as it was.
export function PeerMessage({ msg, mid, sid }: { msg: UserMessage; mid?: string; sid?: string }) {
  const full = useFullText(msg.rawInput?.find((item) => item.kind === "text" && item.full_size), mid, sid);
  const shown = full.loaded && full.text ? parseUserText(full.text).text : full.more ? withoutCutMark(msg.text) : msg.text;
  const words = hasSystemEventSummary(shown) ? (
    <Suspense fallback={<div className="h-16" aria-hidden="true" />}>
      <SystemEventSummaryText text={shown} mid={mid} />
    </Suspense>
  ) : (
    <MarkdownOnDemand text={keepLineBreaks(shown)} small />
  );
  return (
    <div className="flex min-w-0 flex-col gap-1.5 rounded-card bg-inset px-3.5 py-2.5 shadow-hairline sm:mr-[12%]" title={clock(msg.ts)}>
      <span className="flex items-center gap-1.5 text-label font-medium whitespace-nowrap text-ink-3">
        <Icon name="loop" size={12} />
        {t("chat-messages.from", { name: msg.from ?? "" })}
      </span>
      {isHandbackText(shown) ? (
        <FoldedReport id={`peer:${msg.id}`} text={shown} className="text-meta leading-relaxed">
          {words}
        </FoldedReport>
      ) : (
        words
      )}
      {full.more}
    </div>
  );
}

export function LoopTick({ msg }: { msg: UserMessage }) {
  const rest = msg.text.slice(5).trim();
  return (
    <div className="flex justify-end">
      <span className="flex max-w-full min-w-0 items-center gap-1.5 rounded-full bg-inset px-3 py-1 text-label text-ink-2 shadow-hairline">
        <Icon name="loop" size={12} className="shrink-0" />
        <span className="shrink-0 font-medium whitespace-nowrap">{t("chat-messages.loop_tick")}</span>
        {msg.ts && <span className="shrink-0 tabular-nums">{clock(msg.ts)}</span>}
        {rest && <span className="min-w-0 truncate text-ink-3">{rest}</span>}
      </span>
    </div>
  );
}
